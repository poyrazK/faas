package apidserver

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestStagedProductionResponseGuardsTraffic(t *testing.T) {
	ctx := t.Context()
	e := newSourceRefTestServer(t, api.PlanPro, "legacy-source", 7777)
	app, err := e.store.CreateApp(ctx, state.App{AccountID: e.acctID, Slug: "reviewed-source", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	e.appID = app.ID
	const repo = "onebox-faas/hello"
	if err := e.store.UpsertGithubInstallBinding(ctx, state.GitHubBinding{AppID: app.ID, AccountID: e.acctID, BindingID: "fixture", InstallID: 7777, RepoFullName: repo, ProductionBranch: "main"}); err != nil {
		t.Fatal(err)
	}
	e.gh.reposByInstall[7777] = []Repo{{ID: 987, FullName: repo, DefaultBranch: "main"}}
	e.gh.branchSHA, e.gh.branchFound = strings.Repeat("a", 40), true
	base, err := e.store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, Scope: api.DefaultEnvScope, ImageDigest: "sha256:base"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.MarkDeploymentLive(ctx, base.ID); err != nil {
		t.Fatal(err)
	}
	ci := e
	token, hash, err := api.GenerateDeployToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.CreateDeployToken(ctx, app.AccountID, app.ID, hash, "github-ci", []string{api.ScopeDeployWrite}, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	ci.key = token
	review := sourceReviewForTest(t, ci, "")
	request := sourceRequestForTest(review, "")
	request.SourceBranch, request.StageVerificationPath = "main", "/healthz"
	request.StageGitHubCheck = ".github/workflows/ci.yml:tests"
	request.StageVerificationWorkflow = true
	restoreBinding := installProductionPreflightPostgres(t, e, app)
	archive := buildSourceRefTarGzWithEntries(t, map[string]string{
		"gregale-source-main/index.js":                       "exports.handler = () => 1;\n",
		"gregale-source-main/.gregale/required-secrets.json": `["API_TOKEN"]`,
		"gregale-source-main/gregale.yaml":                   "databases:\n  - database: orders\n    env: DATABASE_URL\n",
	})
	resetArchive := func() {
		e.gh.streamBody = nopReadCloser{bytes.NewReader(archive)}
		e.gh.streamSHA, e.gh.streamBytes = review.CommitSHA, int64(len(archive))
	}
	readConfiguration := func() api.SourceConfigurationPreflight {
		t.Helper()
		resetArchive()
		rec := ci.post(t, "/v1/apps/reviewed-source/source-review", api.SourceReviewRequest{Repo: repo, Ref: review.CommitSHA, CheckConfiguration: true})
		var observed api.SourceReviewResponse
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &observed) != nil ||
			observed.ConfigurationPreflight == nil || !observed.ConfigurationPreflight.Matches(app.Slug, app.ID, review.CommitSHA) ||
			strings.Contains(rec.Body.String(), "fixture-secret-value") {
			t.Fatalf("configuration review = %d %s", rec.Code, rec.Body.String())
		}
		request.ExpectedSource = &observed
		return *observed.ConfigurationPreflight
	}
	missing := readConfiguration()
	if missing.Status != api.SourceConfigurationBlocked || len(missing.Checks) != 2 ||
		missing.Checks[0].Key != "API_TOKEN" || missing.Checks[0].Status != "missing" ||
		missing.Checks[1].Key != "DATABASE_URL" || missing.Checks[1].Status != "missing" {
		t.Fatalf("missing production configuration = %+v", missing)
	}
	resetArchive()
	blocked := ci.postWithIdempotency(t, "/v1/apps/reviewed-source/deployments/source-ref", request, "blocked-production-configuration")
	var refusal api.Problem
	if blocked.Code != http.StatusConflict || json.Unmarshal(blocked.Body.Bytes(), &refusal) != nil ||
		refusal.ConfigurationPreflight == nil || len(refusal.ConfigurationPreflight.Checks) != 2 {
		t.Fatalf("staged deploy bypassed preflight = %d %s", blocked.Code, blocked.Body.String())
	}
	if deployments, err := e.store.ListDeploymentsForApp(ctx, app.ID, 10, 0); err != nil || len(deployments) != 1 || deployments[0].ID != base.ID {
		t.Fatalf("preflight enqueued a deployment: %+v, %v", deployments, err)
	}
	if err := e.store.UpsertAppSecret(ctx, app.AccountID, app.ID, "API_TOKEN", []byte("fixture-secret-value")); err != nil {
		t.Fatal(err)
	}
	if observed := readConfiguration(); observed.Status != api.SourceConfigurationBlocked ||
		observed.Checks[0].Status != "present" || observed.Checks[1].Status != "missing" {
		t.Fatalf("restoring a secret incorrectly satisfied the database check: %+v", observed)
	}
	restoreBinding()
	if observed := readConfiguration(); observed.Status != api.SourceConfigurationReady {
		t.Fatalf("restored configuration = %+v", observed)
	}
	e.gh.streamStatsErr = errors.New("source stream ended after delivering its archive")
	if observed := readConfiguration(); observed.Status != api.SourceConfigurationUnknown {
		t.Fatalf("configuration relied on a failed source stream: %+v", observed)
	}
	e.gh.streamStatsErr = nil
	if observed := readConfiguration(); observed.Status != api.SourceConfigurationReady {
		t.Fatalf("configuration retry = %+v", observed)
	}
	resetArchive()
	response := ci.postWithIdempotency(t, "/v1/apps/reviewed-source/deployments/source-ref", request, "verified-production-stage")
	var candidate api.DeploymentResponse
	if response.Code != http.StatusAccepted || json.Unmarshal(response.Body.Bytes(), &candidate) != nil {
		t.Fatalf("stage = %d %s", response.Code, response.Body.String())
	}
	if staged := apihostingreceipt.StagedDeploymentResponse(candidate); staged == nil || staged.PredecessorDeploymentID != base.ID || staged.Status != "pending" || candidate.TrafficPercent != 0 {
		t.Fatalf("candidate did not retain its staging intent: %+v", candidate)
	}
	deployment, err := e.store.DeploymentByID(ctx, candidate.ID)
	var stage state.StageState
	if err != nil || json.Unmarshal(deployment.StageState, &stage) != nil || !stage.StagedVerificationWorkflow {
		t.Fatalf("staged workflow opt-in did not survive admission: %s (%v)", deployment.StageState, err)
	}
	if check := deployment.StagedGitHubRequirement(); err != nil || check == nil || *check != (state.StagedGitHubCheck{
		Selector: request.StageGitHubCheck, Repository: repo, RepositoryID: review.RepositoryID, InstallationID: 7777, Branch: "main",
	}) {
		t.Fatalf("the source request did not pin the required job to its reviewed repository: %+v (%v)", check, err)
	}
	e.srv.githubd = releaseJobFixture{GithubdClient: e.gh, get: func(target githubdgrpc.ReleaseJobTarget) (githubdgrpc.ReleaseJob, error) {
		if target.CommitSHA != review.CommitSHA {
			t.Fatalf("passed the wrong reviewed commit to GitHub: %+v", target)
		}
		return githubdgrpc.ReleaseJob{RunID: 7, Attempt: 1, Status: api.GitHubReleaseCheckPassed}, nil
	}}
	if err := e.store.MarkDeploymentLive(ctx, candidate.ID); err != nil {
		t.Fatal(err)
	}
	promote := func() *httptest.ResponseRecorder {
		body, _ := json.Marshal(api.UpdateDeploymentTrafficRequest{TrafficPercent: 100, ExpectedServingDeploymentID: &base.ID})
		req := httptest.NewRequest(http.MethodPatch, "/v1/deployments/"+candidate.ID+"/traffic", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+e.key)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		return rec
	}
	if rec := promote(); rec.Code != http.StatusConflict || bodyCode(t, rec) != "staged_response_not_verified" {
		t.Fatalf("promotion without exact evidence = %d %s", rec.Code, rec.Body.String())
	}
	receipt := apihostingreceipt.Receipt{SchemaVersion: apihostingreceipt.SchemaVersion, AppID: app.ID, DeploymentID: candidate.ID,
		Profile: frameworkprofile.Profile{Version: frameworkprofile.Version},
		Smoke: apihostingreceipt.SmokeResult{Status: apihostingreceipt.SmokeFailed, Path: "/healthz", DeploymentID: candidate.ID, StatusCode: http.StatusServiceUnavailable,
			Verification: apihostingreceipt.VerificationHTTPHealth, Authentication: apihostingreceipt.AuthenticationPlatformChallenge}}
	writeReceipt := func() {
		t.Helper()
		raw, err := apihostingreceipt.Encode(receipt)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.store.UpsertDeploymentHostingReceipt(ctx, candidate.ID, raw); err != nil {
			t.Fatal(err)
		}
	}
	writeReceipt()
	if rec := promote(); rec.Code != http.StatusConflict || bodyCode(t, rec) != "staged_response_not_verified" {
		t.Fatalf("promotion after HTTP 503 = %d %s", rec.Code, rec.Body.String())
	}
	if current, err := e.store.LiveDeploymentForScope(ctx, app.ID, api.DefaultEnvScope); err != nil || current.ID != base.ID || current.TrafficPercent != 100 {
		t.Fatalf("serving release changed after failed checks: %+v, %v", current, err)
	}
	receipt.Smoke.Status, receipt.Smoke.StatusCode = apihostingreceipt.SmokeVerified, http.StatusOK
	writeReceipt()
	if rec := promote(); rec.Code != http.StatusOK {
		t.Fatalf("promotion after exact HTTP 200 = %d %s", rec.Code, rec.Body.String())
	}
	if current, err := e.store.LiveDeploymentForScope(ctx, app.ID, api.DefaultEnvScope); err != nil || current.ID != candidate.ID || current.TrafficPercent != 100 {
		t.Fatalf("wrong candidate promoted: %+v, %v", current, err)
	}
}

func TestStagedProductionBrowserCheckBlocksThePromotionAPI(t *testing.T) {
	ctx := t.Context()
	e := newSourceRefTestServer(t, api.PlanPro, "staged-browser", 7777)
	base, err := e.store.CreateDeployment(ctx, state.Deployment{AppID: e.appID, Kind: state.DeploymentKindImage,
		Scope: api.DefaultEnvScope, ImageDigest: "sha256:base"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.MarkDeploymentLive(ctx, base.ID); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(state.StageState{StagedResponsePath: "/healthz", StagedPredecessorID: base.ID,
		StagedBrowserCheckSpec: "tests/production.spec.ts"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := e.store.CreateDeployment(ctx, state.Deployment{AppID: e.appID, Kind: state.DeploymentKindGitHub,
		Scope: api.DefaultEnvScope, ImageDigest: "sha256:staged", CommitSHA: strings.Repeat("a", 40),
		StageState: raw, TrafficPercentExplicit: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.MarkDeploymentLive(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	receipt, err := apihostingreceipt.Encode(apihostingreceipt.Receipt{SchemaVersion: apihostingreceipt.SchemaVersion,
		AppID: e.appID, DeploymentID: d.ID, Profile: frameworkprofile.Profile{Version: frameworkprofile.Version},
		Smoke: apihostingreceipt.SmokeResult{Status: apihostingreceipt.SmokeVerified, Path: "/healthz",
			DeploymentID: d.ID, StatusCode: http.StatusOK, Verification: apihostingreceipt.VerificationHTTPHealth,
			Authentication: apihostingreceipt.AuthenticationPlatformChallenge}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.UpsertDeploymentHostingReceipt(ctx, d.ID, receipt); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(api.UpdateDeploymentTrafficRequest{TrafficPercent: 100, ExpectedServingDeploymentID: &base.ID})
	r := httptest.NewRequest(http.MethodPatch, "/v1/deployments/"+d.ID+"/traffic", bytes.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+e.key)
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, r)
	if rec.Code != http.StatusConflict || bodyCode(t, rec) != "staged_browser_check_required" {
		t.Fatalf("promotion with only HTTP evidence = %d %s", rec.Code, rec.Body.String())
	}
}

func installProductionPreflightPostgres(t *testing.T, e sourceRefTestEnv, app state.App) func() {
	t.Helper()
	provider := &environmentClonePostgresProvider{}
	registry, err := managedpostgres.NewRegistry(managedpostgres.Config{DefaultRegion: "eu", Defaults: map[string]string{"eu": "test"}, MaxDatabasesPerAccount: 3,
		Backends: []managedpostgres.BackendConfig{{ID: "test", Driver: "test", Region: "eu", Namespace: "production-preflight"}}},
		func(string) string { return "" }, map[string]managedpostgres.Factory{
			"test": func(managedpostgres.BackendConfig, func(string) string) (managedpostgres.Provider, error) {
				return provider, nil
			},
		})
	if err != nil {
		t.Fatal(err)
	}
	catalog := managedpostgres.NewMemoryStore()
	service, err := managedpostgres.NewService(registry, catalog, managedpostgres.ServiceOptions{ProvisioningEnabled: func() bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	sink, err := newAppSecretCredentialSink(e.store, func() *agekey.Recipient { return identity.Recipient() }, func() []byte {
		return []byte("0123456789abcdef0123456789abcdef")
	})
	if err != nil {
		t.Fatal(err)
	}
	bindings, err := managedpostgres.NewBindingService(registry, catalog, catalog, sink, managedpostgres.BindingServiceOptions{ProvisioningEnabled: func() bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	e.srv.WithManagedPostgres(service, nil, bindings, nil, nil, nil)
	db, err := service.Create(t.Context(), managedpostgres.CreateRequest{AccountID: app.AccountID, Name: "orders", Spec: managedpostgres.Spec{
		Region: "eu", PostgresMajor: 17, Class: managedpostgres.ClassDevelopment, Availability: managedpostgres.AvailabilitySingleZone,
		ScaleToZero: true, StorageLimitBytes: 1 << 30, RestoreWindowSeconds: 3600,
	}})
	if err != nil {
		t.Fatal(err)
	}
	return func() {
		if _, err := bindings.Create(t.Context(), managedpostgres.CreateBindingRequest{AccountID: app.AccountID, DatabaseID: db.ID,
			AppID: app.ID, Scope: api.DefaultEnvScope, EnvironmentKey: "DATABASE_URL", Access: managedpostgres.CredentialReadWrite}); err != nil {
			t.Fatal(err)
		}
	}
}
