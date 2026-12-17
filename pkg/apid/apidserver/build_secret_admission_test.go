package apidserver

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	githubdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/githubd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestEnqueueBuild_SecretAdmissionAndDeliveryQuota(t *testing.T) {
	t.Setenv("FAAS_STORAGE_BACKEND", "local")
	ctx := t.Context()
	store := state.NewMemStore()
	acct, err := store.CreateAccount(ctx, "delivery-rate@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "delivery-rate", Type: state.AppTypeApp, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	notify := &bridgeStubNotifier{}
	bridge := newBridge(t, store, notify)
	path, _ := stageFixtureFile(t, bridge.stagingRoot, "repo", []byte("x"))
	size := writeBridgeSourceArchive(t, path, map[string]string{
		"Dockerfile":   "FROM node:24\nCMD [\"node\", \"index.js\"]\n",
		"index.js":     "console.log('ok')\n",
		"gregale.yaml": "build:\n  dockerfile: Dockerfile\n  secrets:\n    - {id: npmrc, secret: NPM_TOKEN}\n",
	})
	req := &githubdpb.EnqueueBuildRequest{
		AccountId: acct.ID, AppId: app.ID, CommitSha: strings.Repeat("a", 40),
		SourcePath: path, SourceUrl: "https://codeload.example.com/repo/tar.gz/abc123", SourceBytes: size,
		Branch: "main", Pusher: "octocat", EventKind: githubdpb.EnqueueBuildEventKind_EVENT_KIND_PUSH,
	}
	check := func(want int) {
		t.Helper()
		rate, err := store.ReadAccountDeployRate(ctx, acct.ID, acct.Plan.DeploysPerHour(), time.Now().UTC())
		if err != nil || rate.Used != want || len(notify.channels) != want {
			t.Fatalf("rate=%+v err=%v notifications=%d, want %d", rate, err, len(notify.channels), want)
		}
		archives, err := filepath.Glob(filepath.Join(bridge.spool, "*.tar.gz"))
		if err != nil || len(archives) != want {
			t.Fatalf("source copies=%v, err=%v, want %d", archives, err, want)
		}
	}
	// A bridge without the metadata reader reports a retryable failure.
	unavailable := &bridgeStubStore{app: app, account: acct}
	bridge.store = unavailable
	_, err = bridge.EnqueueBuild(ctx, req)
	if _, terminal := githubdgrpc.SourceRejection(err); terminal || status.Code(err) != codes.Unavailable || unavailable.deployRateSubject != "" {
		t.Fatalf("metadata outage should retry without charging: %v", err)
	}
	check(0)
	bridge.store = store
	req.DeliveryId = "delivery"
	_, err = bridge.EnqueueBuild(ctx, req)
	if reason, terminal := githubdgrpc.SourceRejection(err); !terminal || !strings.Contains(reason, "build secret") || strings.Contains(reason, "NPM_TOKEN") {
		t.Fatalf("missing key should stop retries with a safe reason: %v", err)
	}
	check(0)
	if err := store.UpsertAppSecretInScope(ctx, acct.ID, app.ID, api.DefaultEnvScope, "NPM_TOKEN", []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	first, err := bridge.EnqueueBuild(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	check(1)
	if err := store.DeleteAppSecretInScope(ctx, acct.ID, app.ID, api.DefaultEnvScope, "NPM_TOKEN"); err != nil {
		t.Fatal(err)
	}
	again, err := bridge.EnqueueBuild(ctx, req)
	if err != nil || again.GetBuildId() != first.GetBuildId() || again.GetDeploymentId() != first.GetDeploymentId() {
		t.Fatalf("redelivery = %v, %v", again, err)
	}
	check(1)
}

func TestProjectApplyDiscardsRejectedBuildArchive(t *testing.T) {
	s, _, _, key := projectSecretsTestServer(t, api.ScopesAdminOnly)
	compose := "services:\n  back:\n    build: {context: ./back, secrets: [npm_token]}\n    ports: ['8080:8080']\nsecrets:\n  npm_token:\n    environment: NPM_TOKEN\n"
	rec := projectSecretsRequestCompose(t, s, key, "/v1/projects", "", nil, compose)
	var out api.ApplyResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || len(out.Builds) != 1 ||
		out.Builds[0].DeploymentID != "" || !strings.Contains(out.Builds[0].Error, "NPM_TOKEN") {
		t.Fatalf("expected refused project build, got %d %s", rec.Code, rec.Body.String())
	}
	dir := filepath.Join(spoolRoot(), "projects", "*", out.ProjectID)
	archives, err := filepath.Glob(filepath.Join(dir, "*.tar.gz"))
	if err != nil || len(archives) != 0 {
		t.Fatalf("rejected source retained: %v, %v", archives, err)
	}
	dirs, err := filepath.Glob(dir)
	if err != nil || len(dirs) != 1 {
		t.Fatalf("expected a project spool: %v, %v", dirs, err)
	}
}
