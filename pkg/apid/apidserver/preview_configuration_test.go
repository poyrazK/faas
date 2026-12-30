package apidserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	githubdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/githubd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
	"github.com/onebox-faas/faas/pkg/verifycontract"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type previewRetryFixtureStore struct {
	MemStore  *state.MemStore
	requested []state.PRPreviewSet
}

func (s *previewRetryFixtureStore) RequestPRPreviewConfigurationRetry(ctx context.Context, accountID, _ string, set state.PRPreviewSet) error {
	env, err := s.MemStore.PRPreviewEnvironmentByRoot(ctx, set.RootAppID)
	if err != nil {
		return err
	}
	if err := s.MemStore.RecordPRPreviewConfiguration(ctx, accountID, set, env.Set.Configuration, ""); err != nil {
		return err
	}
	s.requested = append(s.requested, set)
	return nil
}

type previewRetryFixtureGitHub struct {
	*sourceRefFake
	head string
}

func (g *previewRetryFixtureGitHub) GetCIPullRequest(_ context.Context, _ string, _ int64, repo string, number int64) (githubdgrpc.CIPullRequest, error) {
	return githubdgrpc.CIPullRequest{Number: number, State: "open", HeadSHA: g.head, BaseBranch: "main",
		HeadRepository: repo, BaseRepository: repo, HeadRepositoryID: 987, BaseRepositoryID: 987}, nil
}

func TestSingleAppPreviewConfigurationRepairAndExactVerification(t *testing.T) {
	ctx := t.Context()
	e := newSourceRefTestServer(t, api.PlanPro, "shop-api", 77)
	parent, err := e.store.AppByID(ctx, e.appID)
	if err != nil {
		t.Fatal(err)
	}
	const repo = "onebox-faas/hello"
	if err := e.store.UpsertGithubInstallBinding(ctx, state.GitHubBinding{AppID: parent.ID, AccountID: parent.AccountID,
		BindingID: "test-preview", InstallID: 77, RepoFullName: repo, ProductionBranch: "main"}); err != nil {
		t.Fatal(err)
	}
	preview, err := e.store.CreateApp(ctx, state.App{AccountID: parent.AccountID, Slug: "pr-42-shop-api", Type: state.AppTypeApp,
		Status: state.AppActive, RAMMB: 256, MaxConcurrency: 1, RequireAuthn: true,
		PreviewOfSlug: parent.Slug, PreviewPrNumber: 42, PreviewPrState: state.PreviewPrStateOpen})
	if err != nil {
		t.Fatal(err)
	}
	head := strings.Repeat("a", 40)
	recorded := state.PRPreviewSet{InstallationID: 77, RepoFullName: repo, PRNumber: 42, CommitSHA: head,
		RootAppID: preview.ID, MemberAppIDs: []string{preview.ID}}
	if err := e.store.PutPRPreviewSet(ctx, recorded); err != nil {
		t.Fatal(err)
	}
	queue := &previewRetryFixtureStore{MemStore: e.store}
	github := &previewRetryFixtureGitHub{sourceRefFake: e.gh, head: head}
	store := statetest.NewMem(queue)
	e.srv.store, e.srv.githubd = store, github
	attach := installProductionPreflightPostgres(t, e, parent)
	if err := e.store.UpsertAppSecret(ctx, parent.AccountID, parent.ID, "API_TOKEN", []byte("production-secret-fixture")); err != nil {
		t.Fatal(err)
	}
	const verificationSource = "version: 1\npreview_response_check: health\nchecks:\n  - name: health\n    http: {path: /healthz}\n"
	contract, err := verifycontract.ParseYAML([]byte(verificationSource))
	if err != nil {
		t.Fatal(err)
	}
	canonical, digest, err := contract.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.PutAppVerificationContract(ctx, state.VerificationContract{
		AppID: preview.ID, AccountID: parent.AccountID, CheckCount: 1, SHA256: digest, Contract: canonical,
	}, nil); err != nil {
		t.Fatal(err)
	}
	archive := buildSourceRefTarGzWithEntries(t, map[string]string{
		"repo/main.py":                        "from fastapi import FastAPI\napp = FastAPI()\n",
		"repo/requirements.txt":               "fastapi\nuvicorn\n",
		"repo/.gregale/required-secrets.json": `["API_TOKEN"]`,
		"repo/gregale.yaml":                   "databases:\n  - database: orders\n    env: DATABASE_URL\n",
		"repo/gregale.verify.yaml":            verificationSource,
	})
	dir := t.TempDir()
	path := filepath.Join(dir, "source.tar.gz")
	if err := os.WriteFile(path, archive, 0o600); err != nil {
		t.Fatal(err)
	}
	bridge := githubdBridge{store: store, notif: noopNotifier{}, log: e.srv.log, stagingRoot: dir,
		spool: spoolRoot(), previewConfiguration: e.srv.preparePreviewConfiguration}
	build := &githubdpb.EnqueueBuildRequest{AccountId: e.acctID, AppId: preview.ID, DeliveryId: uuid.NewString(),
		CommitSha: head, RepoFullName: repo, SourcePath: path, SourceBytes: int64(len(archive)),
		SourceUrl: "https://codeload.github.com/" + repo + "/tar.gz/" + head, Branch: "feature",
		PullRequestNumber: 42, EventKind: githubdpb.EnqueueBuildEventKind_EVENT_KIND_PULL_REQUEST}
	if _, err := bridge.EnqueueBuild(ctx, build); status.Code(err) != codes.FailedPrecondition ||
		!strings.Contains(err.Error(), "API_TOKEN missing") || !strings.Contains(err.Error(), "DATABASE_URL missing") {
		t.Fatalf("configuration refusal = %v", err)
	}
	if deployments, err := e.store.ListDeploymentsForApp(ctx, preview.ID, 10, 0); err != nil || len(deployments) != 0 {
		t.Fatalf("blocked preview queued a build: %v, %v", deployments, err)
	}
	route := "/v1/preview/" + preview.Slug
	req := httptest.NewRequest(http.MethodGet, route+"/environment", nil)
	req.Header.Set("Authorization", "Bearer "+e.key)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	var diagnosis api.PreviewEnvironmentStatusResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &diagnosis) != nil || diagnosis.Diagnosis == nil ||
		diagnosis.Diagnosis.Configuration == nil || len(diagnosis.Diagnosis.Configuration.Checks) != 2 ||
		strings.Contains(rec.Body.String(), "production-secret-fixture") {
		t.Fatalf("preview diagnosis = %d %s", rec.Code, rec.Body.String())
	}
	if plan := diagnosis.LocalReproduction(); plan == nil || plan.SourceRoot != "." || plan.CommitSHA != head || plan.DeploymentID != "" ||
		!plan.RequirementsKnown || strings.Join(plan.RequiredKeys, ",") != "API_TOKEN,DATABASE_URL" ||
		!strings.HasSuffix(plan.Command, "--offline --postgres --env-file .env.dev") {
		t.Fatalf("blocked preview reproduction = %+v", plan)
	}
	github.head = strings.Repeat("b", 40)
	retry := api.PreviewConfigurationRetryRequest{CommitSHA: head, ParentApp: parent.Slug}
	if stale := e.post(t, route+"/configuration/retry", retry); stale.Code != http.StatusConflict || len(queue.requested) != 0 {
		t.Fatalf("stale retry = %d %s", stale.Code, stale.Body.String())
	}
	github.head = head
	if err := e.store.UpsertAppSecretInScope(ctx, parent.AccountID, parent.ID, api.PreviewEnvScope, "API_TOKEN", []byte("private-preview-fixture")); err != nil {
		t.Fatal(err)
	}
	attach()
	db, err := e.srv.managedPostgres.FindByName(ctx, parent.AccountID, "orders")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.srv.managedPostgres.SetPreviews(ctx, parent.AccountID, db.ID, managedpostgres.PreviewsEmpty); err != nil {
		t.Fatal(err)
	}
	rec = e.post(t, route+"/configuration/retry", retry)
	if rec.Code != http.StatusAccepted || len(queue.requested) != 1 || queue.requested[0].CommitSHA != head {
		t.Fatalf("retry request = %d %s", rec.Code, rec.Body.String())
	}
	env, err := e.store.PRPreviewEnvironmentByRoot(ctx, preview.ID)
	if err != nil || env.Set.SetupError != "" || env.Set.CommitSHA != head {
		t.Fatalf("retry left the preview failed: %+v, %v", env.Set, err)
	}
	build.DeliveryId = "preview-configuration:" + preview.ID + ":" + head
	first, err := bridge.EnqueueBuild(ctx, build)
	if err != nil || first.GetBuildId() == "" || first.GetDeploymentId() == "" {
		t.Fatalf("repair at the same commit did not queue: %+v, %v", first, err)
	}
	again, err := bridge.EnqueueBuild(ctx, build)
	if err != nil || again.GetBuildId() != first.GetBuildId() {
		t.Fatalf("retry did not preserve the accepted build: %+v, %v", again, err)
	}
	if deployments, err := e.store.ListDeploymentsForApp(ctx, preview.ID, 10, 0); err != nil || len(deployments) != 1 ||
		deployments[0].ID != first.GetDeploymentId() || deployments[0].CommitSHA != head || deployments[0].PreviewResponseContractSHA() != digest {
		t.Fatalf("retry deployments = %v, %v", deployments, err)
	}
	if err := e.store.MarkDeploymentLive(ctx, first.GetDeploymentId()); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &diagnosis) != nil {
		t.Fatalf("ready preview environment = %d %s", rec.Code, rec.Body.String())
	}
	if plan := diagnosis.LocalReproduction(); plan == nil || plan.DeploymentID != first.GetDeploymentId() || !plan.RequirementsKnown {
		t.Fatalf("ready preview reproduction = %+v", plan)
	}
	if other := e.post(t, route+"/verify", api.PreviewVerificationRequest{CommitSHA: head, DeploymentID: uuid.NewString(), Path: "/healthz"}); other.Code != http.StatusConflict {
		t.Fatalf("verification accepted another deployment: %d %s", other.Code, other.Body.String())
	}
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input api.DeploymentResponseCheckRequest
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.Path != "/healthz" || input.AppID != preview.ID ||
			r.URL.Query().Get("deployment_id") != first.GetDeploymentId() {
			t.Errorf("unexpected response check: %v %+v", r.URL, input)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body := head
		if origin := os.Getenv("GREGALE_TEST_PREVIEW_FASTAPI_URL"); origin != "" {
			req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, origin+"/releases/"+head+"/healthz", nil)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			req.Header.Set("X-Fixture-Authorization", "private-preview")
			response, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			defer response.Body.Close()
			data, err := io.ReadAll(io.LimitReader(response.Body, api.DeploymentResponseCheckMaxBodyBytes))
			if err != nil || response.StatusCode != http.StatusOK || !strings.Contains(string(data), head) {
				t.Errorf("private FastAPI = %d %q (%v)", response.StatusCode, data, err)
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			body = string(data)
		}
		_ = json.NewEncoder(w).Encode(api.DeploymentResponseCheckResult{AppID: preview.ID, DeploymentID: first.GetDeploymentId(),
			Scope: api.DefaultEnvScope, InstanceID: uuid.NewString(), HTTPStatus: http.StatusOK, Body: body})
	}))
	defer gateway.Close()
	e.srv.WithGatewaydControlURL(gateway.URL)
	rec = e.post(t, route+"/verify", api.PreviewVerificationRequest{CommitSHA: head, DeploymentID: first.GetDeploymentId(), Path: "/healthz"})
	var proof api.PreviewVerificationResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &proof) != nil ||
		!proof.Matches(preview.Slug, head, first.GetDeploymentId()) || !proof.Verified || proof.ReviewURL == "" {
		t.Fatalf("exact private preview response = %d %s", rec.Code, rec.Body.String())
	}
}
