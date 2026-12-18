package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	githubdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/githubd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidsource"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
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

	// A different durable delivery must wait for the owner's actual reset.
	if err := store.UpsertAppSecretInScope(ctx, acct.ID, app.ID, api.DefaultEnvScope, "NPM_TOKEN", []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	limit := acct.Plan.DeploysPerHour()
	rate, err := store.ReserveAccountDeployRate(ctx, acct.ResourceOwnerID(), limit, limit-1, time.Now())
	if err != nil || rate.Remaining != 0 {
		t.Fatalf("fill quota: %+v, %v", rate, err)
	}
	req.DeliveryId = "next-delivery"
	req.CommitSha = strings.Repeat("b", 40)
	before := time.Now()
	_, err = bridge.EnqueueBuild(ctx, req)
	delay := githubdgrpc.DeliveryRetryDelay(err)
	if status.Code(err) != codes.ResourceExhausted || delay < time.Until(rate.WindowResetsAt) || delay > rate.WindowResetsAt.Sub(before) {
		t.Fatalf("quota refusal = %v, delay = %v, reset = %v", err, delay, rate.WindowResetsAt)
	}
}

func TestProjectApplyDiscardsRejectedBuildArchive(t *testing.T) {
	s, store, acct, key := projectSecretsTestServer(t, api.ScopesAdminOnly)
	compose := "services:\n  back:\n    build: {context: ./back, secrets: [npm_token]}\n    ports: ['8080:8080']\nsecrets:\n  npm_token:\n    environment: NPM_TOKEN\n"
	rec := projectSecretsRequestCompose(t, s, key, "/v1/projects", "", nil, compose)
	var out api.ApplyResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || len(out.Builds) != 1 ||
		out.Builds[0].DeploymentID != "" || !strings.Contains(out.Builds[0].Error, "NPM_TOKEN") {
		t.Fatalf("expected refused project build, got %d %s", rec.Code, rec.Body.String())
	}
	if rate, err := store.MemStore.ReadAccountDeployRate(t.Context(), acct.ID, acct.Plan.DeploysPerHour(), time.Now()); err != nil || rate.Used != 0 {
		t.Fatalf("rejected project build charged quota: %+v, %v", rate, err)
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

type deliveryCreateFailure struct {
	MemStore *state.MemStore
	err      error
}

func (s *deliveryCreateFailure) CreateDeployment(context.Context, state.Deployment) (state.Deployment, error) {
	return state.Deployment{}, s.err
}

func TestEnqueueBuild_SettingsOnCreateFailure(t *testing.T) {
	t.Setenv("FAAS_STORAGE_BACKEND", "local")
	for _, tc := range []struct {
		name     string
		err      error
		preserve bool
	}{
		{"rejected", api.ErrStoredWorkflowDefinitionsQuota(api.PlanPro, 1, 2), false},
		{"unknown", errors.New("lost commit acknowledgement"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			store := statetest.NewMem(&deliveryCreateFailure{MemStore: state.NewMemStore(), err: tc.err})
			acct, err := store.CreateAccount(ctx, "settings@example.com", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "settings", Type: state.AppTypeApp, Status: state.AppActive})
			if err != nil {
				t.Fatal(err)
			}
			bridge := newBridge(t, store, &bridgeStubNotifier{})
			var staged, undone bool
			bridge.applySettings = func(_ context.Context, _ state.Account, app state.App, _ *gregalemanifest.Manifest, _ sourcePush) (state.App, func(context.Context), *api.Problem) {
				staged = true
				return app, func(context.Context) { undone = true }, nil
			}
			path, _ := stageFixtureFile(t, bridge.stagingRoot, "repo", []byte("x"))
			size := writeBridgeSourceArchive(t, path, map[string]string{
				"index.js":     "x",
				"gregale.yaml": "workflows:\n  - name: process_order\n    steps:\n      - name: charge\n        run: charge_order\n",
			})
			_, err = bridge.EnqueueBuild(ctx, &githubdpb.EnqueueBuildRequest{
				AccountId: acct.ID, AppId: app.ID, CommitSha: strings.Repeat("a", 40), DeliveryId: "push",
				SourcePath: path, SourceUrl: "https://codeload.example.com/repo/tar.gz/abc123", SourceBytes: size,
				Branch: "main", Pusher: "octocat", EventKind: githubdpb.EnqueueBuildEventKind_EVENT_KIND_PUSH,
			})
			if err == nil || !staged || undone == tc.preserve {
				t.Fatalf("staged=%v undone=%v err=%v", staged, undone, err)
			}
			files, err := filepath.Glob(filepath.Join(bridge.spool, "*.tar.gz"))
			if err != nil || (tc.preserve && len(files) != 1) || (!tc.preserve && len(files) != 0) {
				t.Fatalf("spool files = %v, %v", files, err)
			}
		})
	}
}

func TestProjectBuildSecretBatchQuota(t *testing.T) {
	s, store, acct, key := projectSecretsTestServer(t, api.ScopesAdminOnly)
	compose := "services:\n  back:\n    build: {context: ./back, secrets: [npm_token]}\n    ports: ['8080:8080']\n  worker:\n    build: ./worker\n    ports: ['8081:8080']\nsecrets:\n  npm_token:\n    environment: NPM_TOKEN\n"
	rec := projectSecretsRequestCompose(t, s, key, "/v1/projects", "", nil, compose)
	var out api.ApplyResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || len(out.Builds) != 2 {
		t.Fatalf("project apply = %d %s", rec.Code, rec.Body.String())
	}
	var accepted, refused int
	for _, b := range out.Builds {
		if b.DeploymentID != "" {
			accepted++
		}
		if strings.Contains(b.Error, "NPM_TOKEN") {
			refused++
		}
	}
	rate, err := store.MemStore.ReadAccountDeployRate(t.Context(), acct.ID, acct.Plan.DeploysPerHour(), time.Now())
	if accepted != 1 || refused != 1 || err != nil || rate.Used != 1 {
		t.Fatalf("builds=%+v rate=%+v err=%v", out.Builds, rate, err)
	}
}

func TestOperationRateHeadersAndReplay(t *testing.T) {
	t.Setenv("FAAS_STORAGE_BACKEND", "local")
	ctx := t.Context()
	s, store, acct, _ := projectSecretsTestServer(t, api.ScopesAdminOnly)
	app, err := store.MemStore.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "actions-quota", Type: state.AppTypeApp, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	path, _ := stageFixtureFile(t, t.TempDir(), "repo", []byte("x"))
	size := writeBridgeSourceArchive(t, path, map[string]string{"index.js": "console.log('ok')"})
	headers := make(http.Header)
	p := apidsource.EnqueueParams{AppID: app.ID, Kind: state.DeploymentKindGitHub, SourcePath: path, SourceBytes: size,
		Log: discLog(), LogSpool: t.TempDir(), OperationID: "push-run", AdmitDelivery: s.admitSourceDeploy(headers, acct)}
	p.DeliveryRate = operationDeployRate(acct, p.OperationID)
	p.DeliveryRate.Limit = 1
	for range 2 {
		if _, err := apidsource.Enqueue(ctx, store.MemStore, &bridgeStubNotifier{}, p); err != nil {
			t.Fatal(err)
		}
	}
	if r, err := store.MemStore.ReadAccountDeployRate(ctx, acct.ID, 1, p.DeliveryRate.Now); err != nil || r.Used != 1 || headers.Get("RateLimit-Remaining") != "0" {
		t.Fatalf("actions charge: %+v %v %v", r, headers, err)
	}
	p.OperationID = "another-run"
	_, err = apidsource.Enqueue(ctx, store.MemStore, &bridgeStubNotifier{}, p)
	rec := httptest.NewRecorder()
	s.writeDeploymentCreateError(rec, err)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("RateLimit-Remaining") != "0" || rec.Header().Get("RateLimit-Reset") == "" {
		t.Fatalf("rate refusal: %d %v %v", rec.Code, rec.Header(), err)
	}
}

func TestSourceDeployMetadataFailureDoesNotCharge(t *testing.T) {
	t.Setenv("FAAS_STORAGE_BACKEND", "local")
	ctx := t.Context()
	s, store, acct, _ := projectSecretsTestServer(t, api.ScopesAdminOnly)
	app, err := store.MemStore.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "metadata-outage", Type: state.AppTypeApp, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	path, _ := stageFixtureFile(t, t.TempDir(), "repo", []byte("x"))
	size := writeBridgeSourceArchive(t, path, map[string]string{"Dockerfile": "FROM alpine\n"})
	headers := make(http.Header)
	// The narrow store can load the app but has no secret metadata reader.
	_, err = apidsource.Enqueue(ctx, &bridgeStubStore{app: app, account: acct}, &bridgeStubNotifier{}, apidsource.EnqueueParams{
		AppID: app.ID, Kind: state.DeploymentKindDockerfile, SourcePath: path, SourceBytes: size,
		Log: discLog(), LogSpool: t.TempDir(), AdmitDelivery: s.admitSourceDeploy(headers, acct),
		DockerfileBuild: &api.DockerfileBuildOptions{Secrets: []api.DockerfileBuildSecret{{ID: "npm", Secret: "NPM_TOKEN"}}},
	})
	if problem := api.AsProblem(err); problem == nil || problem.Status != http.StatusServiceUnavailable || problem.Code != "build_secret_check_unavailable" {
		t.Fatalf("expected retryable metadata failure, got %v", err)
	}
	if rate, err := store.MemStore.ReadAccountDeployRate(ctx, acct.ID, acct.Plan.DeploysPerHour(), time.Now()); err != nil || rate.Used != 0 || len(headers) != 0 {
		t.Fatalf("metadata failure charged quota: %+v, %v, %v", rate, err, headers)
	}
}

func TestProjectRefusalsBeforeRateReservation(t *testing.T) {
	dependent := func(id, dependency string) state.App {
		return state.App{ID: id, WorkloadName: id, Manifest: state.AppManifest{
			ProjectDependencyConditions: map[string]string{dependency: api.ComposeDependencyHealthy},
		}}
	}
	apps := []state.App{dependent("web", "api"), dependent("api", "db"), {ID: "db", WorkloadName: "DB"}, dependent("worker", "external")}
	image := func(id, dependency string) state.App {
		return state.App{ID: id, WorkloadName: id, Manifest: state.AppManifest{
			DockerfileBuild: &api.DockerfileBuildOptions{Contexts: []api.DockerfileBuildContext{{Service: dependency}}},
		}}
	}
	apps = append(apps, image("ui", "assets"), image("assets", "DB"), dependent("cdn", "ui"))
	refused := map[string]string{"db": "missing secret"}
	selected := map[string]bool{"api": true, "web": true, "db": true, "worker": true, "assets": true, "ui": true, "cdn": true}
	propagateProjectRefusals(apps, selected, refused)
	if len(apps)-len(refused) != 1 || refused["db"] != "missing secret" || refused["worker"] != "" ||
		!strings.Contains(refused["api"], "db") || !strings.Contains(refused["web"], "api") ||
		!strings.Contains(refused["ui"], "assets") || !strings.Contains(refused["cdn"], "ui") {
		t.Fatalf("only worker should consume quota, refusals = %v", refused)
	}
}

func TestBuildSecretAdmissionUsesEnvironmentWorkload(t *testing.T) {
	t.Setenv("FAAS_STORAGE_BACKEND", "local")
	for _, tc := range []struct {
		name                      string
		production, staging, push bool
	}{
		{"source inherits staging", false, true, false},
		{"source clears production", true, false, false},
		{"push inherits staging", false, true, true},
		{"push clears production", true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			store := state.NewMemStore()
			acct, err := store.CreateAccount(ctx, "stage@example.test", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "spec-app"})
			if err != nil {
				t.Fatal(err)
			}
			options := &api.DockerfileBuildOptions{Secrets: []api.DockerfileBuildSecret{{ID: "npm", Secret: "NPM_TOKEN"}}}
			app := state.App{AccountID: acct.ID, ProjectID: project.ID, Slug: "spec-server", Type: state.AppTypeApp,
				Status: state.AppActive, WorkloadClass: state.WorkloadClassHTTP, RAMMB: 256, MaxConcurrency: 4}
			if tc.production {
				app.Manifest.DockerfileBuild = options
			}
			app, err = store.CreateApp(ctx, app)
			if err != nil {
				t.Fatal(err)
			}
			const scope = "staging"
			if _, err = store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: acct.ID, ProjectID: project.ID, Slug: scope}); err != nil {
				t.Fatal(err)
			}
			settings, err := state.WorkloadSettingsFromApp(app)
			if err != nil {
				t.Fatal(err)
			}
			settings.Manifest.DockerfileBuild = nil
			if tc.staging {
				settings.Manifest.DockerfileBuild = options
			}
			if _, err = store.PutProjectEnvironmentWorkloadSpec(ctx, acct.ID, project.ID, scope, app.ID, 0, settings); err != nil {
				t.Fatal(err)
			}
			notif := &bridgeStubNotifier{}
			bridge := newBridge(t, store, notif)
			path, _ := stageFixtureFile(t, bridge.stagingRoot, "repo", []byte("x"))
			size := writeBridgeSourceArchive(t, path, map[string]string{"Dockerfile": "FROM alpine\nCMD [\"sleep\", \"10\"]\n"})
			if tc.push {
				_, err = bridge.EnqueueBuild(ctx, &githubdpb.EnqueueBuildRequest{
					AccountId: acct.ID, AppId: app.ID, DeploymentScope: scope, CommitSha: strings.Repeat("a", 40),
					SourcePath: path, SourceBytes: size, SourceUrl: "github://octo/repo@main", Branch: scope,
					EventKind: githubdpb.EnqueueBuildEventKind_EVENT_KIND_PUSH,
				})
				if tc.staging && (status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "required build secret")) {
					t.Fatalf("expected secret refusal: %v", err)
				}
			} else {
				_, err = apidsource.Enqueue(ctx, store, notif, apidsource.EnqueueParams{AppID: app.ID, Scope: scope,
					Kind: state.DeploymentKindTarball, SourcePath: path, SourceBytes: size, Log: discLog(), LogSpool: t.TempDir()})
				if p := api.AsProblem(err); tc.staging && (p == nil || p.Code != "build_secret_unavailable") {
					t.Fatalf("expected secret refusal: %v", err)
				}
			}
			if !tc.staging && err != nil {
				t.Fatalf("staging should clear the production secret: %v", err)
			}
			if _, err = store.LatestDeployment(ctx, app.ID); tc.staging && !errors.Is(err, state.ErrNotFound) || !tc.staging && err != nil {
				t.Fatalf("unexpected deployment result: %v", err)
			}
		})
	}
}

func TestProjectReleaseGuardsBeforeReservation(t *testing.T) {
	t.Setenv("FAAS_STORAGE_BACKEND", "local")
	t.Setenv("FAAS_SPOOL_ROOT", t.TempDir())
	e := setup(t, api.PlanScale)
	ctx := t.Context()
	project, err := e.store.CreateProject(ctx, state.Project{AccountID: e.acct.ID, Slug: "release-guards"})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	var apps []state.App
	var workloads []reposcan.Workload
	for _, name := range []string{"frozen", "approval", "eligible"} {
		app, err := e.store.CreateApp(ctx, state.App{AccountID: e.acct.ID, ProjectID: project.ID, Slug: name,
			Type: state.AppTypeApp, Status: state.AppActive, WorkloadName: name, WorkloadClass: state.WorkloadClassHTTP,
			RootDir: name, RAMMB: 256, MaxConcurrency: 4})
		if err != nil {
			t.Fatal(err)
		}
		apps = append(apps, app)
		workloads = append(workloads, reposcan.Workload{Name: name, RootDir: name, Class: reposcan.ClassHTTP})
		if err := os.Mkdir(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name, "Dockerfile"), []byte("FROM alpine\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	if _, err := e.store.CreateReleaseFreeze(ctx, state.ReleaseFreeze{AccountID: e.acct.ID, AppID: apps[0].ID,
		Kind: state.ReleaseFreezeWindow, StartsAt: &now, Reason: "launch week", CreatedBy: "ops"}, api.ReleaseFreezesMax, now); err != nil {
		t.Fatal(err)
	}
	live, err := e.store.CreateDeployment(ctx, state.Deployment{AppID: apps[1].ID, Scope: api.DefaultEnvScope, Kind: state.DeploymentKindImage, ImageDigest: "sha256:guard"})
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []state.DeploymentStatus{state.DeployBuilding, state.DeployImaging, state.DeploySnapshotting} {
		if err := e.store.UpdateDeploymentStatus(ctx, live.ID, status, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.store.SetDeploymentRootfs(ctx, live.ID, "/tmp/r.ext4", "apps/"+apps[1].ID+"/"+live.ID+".ext4", 4096); err != nil {
		t.Fatal(err)
	}
	if err := e.store.MarkDeploymentLive(ctx, live.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.SetReleaseApprovalPolicy(ctx, state.ReleaseApprovalPolicy{AppID: apps[1].ID, AccountID: e.acct.ID,
		RequiredApprovals: 1, AfterStage: 1, TimeoutMinutes: 60, Approvers: state.ReleaseApproversAdmin}, now); err != nil {
		t.Fatal(err)
	}
	limit := e.acct.Plan.DeploysPerHour()
	if _, err := e.store.ReserveAccountDeployRate(ctx, e.acct.ResourceOwnerID(), limit, limit-1, now); err != nil {
		t.Fatal(err)
	}
	builds := e.s.applyBuildsForAddedChangedOrdered(ctx, httptest.NewRequest("POST", "/v1/projects", nil), e.acct, project,
		root, workloads, nil, nil, apps, "production", "", false, nil)
	if len(builds) != 3 {
		t.Fatalf("expected three services: %+v", builds)
	}
	for _, b := range builds {
		if b.AppID == apps[2].ID {
			if b.DeploymentID == "" || b.Error != "" {
				t.Fatalf("eligible service should get the last slot: %+v", b)
			}
		} else if b.DeploymentID != "" || b.Error == "" || strings.Contains(b.Error, "deploys for its services") {
			t.Fatalf("expected release refusal, got %+v", b)
		}
	}
	if rate, err := e.store.ReadAccountDeployRate(ctx, e.acct.ResourceOwnerID(), limit, time.Now()); err != nil || rate.Used != limit {
		t.Fatalf("expected one charge: %+v, %v", rate, err)
	}
}

func TestHTTPSourceBuildUsesScopedInlineDockerfile(t *testing.T) {
	t.Setenv("FAAS_STORAGE_BACKEND", "local")
	t.Setenv("FAAS_SPOOL_ROOT", t.TempDir())
	ctx := t.Context()
	e := setup(t, api.PlanPro)
	project, err := e.store.CreateProject(ctx, state.Project{AccountID: e.acct.ID, Slug: "inline-project"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := e.store.CreateApp(ctx, state.App{AccountID: e.acct.ID, ProjectID: project.ID, Slug: "inline-web",
		Type: state.AppTypeApp, WorkloadClass: state.WorkloadClassHTTP, Status: state.AppActive, RAMMB: 256, MaxConcurrency: 4,
		Manifest: state.AppManifest{DockerfileBuild: &api.DockerfileBuildOptions{Inline: "FROM node:22\n",
			Secrets: []api.DockerfileBuildSecret{{ID: "npm", Secret: "PROD_TOKEN"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{ProjectID: project.ID, AccountID: e.acct.ID, Slug: "staging"}); err != nil {
		t.Fatal(err)
	}
	settings, err := state.WorkloadSettingsFromApp(app)
	if err != nil {
		t.Fatal(err)
	}
	const inline = "FROM node:24\nCMD [\"node\", \"index.js\"]\n"
	settings.Manifest.DockerfileBuild = &api.DockerfileBuildOptions{Inline: inline}
	if _, err := e.store.PutProjectEnvironmentWorkloadSpec(ctx, e.acct.ID, project.ID, "staging", app.ID, 0, settings); err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{"/source-tarball", ""} {
		files := map[string]multipartPart{
			"source":      {filename: "src.tar.gz", body: buildSourceRefTarGzWithManifest(t, "schema_version: 1\n")},
			"environment": {body: []byte("staging")},
		}
		if route != "" {
			files = map[string]multipartPart{"tarball": files["source"], "sidecar": {body: []byte("{\"environment\":\"staging\"}")}}
		}
		body, ct := multipartUpload(t, files)
		req := httptest.NewRequest("POST", "/v1/apps/"+app.Slug+"/deployments"+route, body)
		req.Header.Set("Content-Type", ct)
		req.Header.Set("Authorization", "Bearer "+e.key)
		req.Header.Set("Idempotency-Key", "scoped-inline-"+strings.TrimPrefix(route, "/"))
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("%s returned %d: %s", req.URL.Path, rec.Code, rec.Body)
		}
		var out api.DeploymentResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		d, err := e.store.DeploymentByID(ctx, out.ID)
		var profile frameworkprofile.Profile
		if err != nil || d.Scope != "staging" || json.Unmarshal(d.InferredProfile, &profile) != nil ||
			profile.DockerfileBuild.InlineDockerfile() != inline || len(profile.DockerfileBuild.SecretNames()) != 0 {
			t.Fatalf("%s got scope %q profile %s, %v", req.URL.Path, d.Scope, d.InferredProfile, err)
		}
	}
}
