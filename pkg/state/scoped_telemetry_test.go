package state_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func TestScopedWorkerObservationMem(t *testing.T) {
	scopedWorkerObservationSuite(t, state.NewMemStore(), state.DefaultLocalNodeName)
}
func TestScopedWorkerObservationPG(t *testing.T) {
	s, _, ctx := pgStoreWithPool(t)
	scopedWorkerObservationSuite(t, s, resolveDefaultLocal(t, ctx, s))
}
func scopedWorkerObservationSuite(t *testing.T, s state.Store, node string) {
	t.Helper()
	ctx := t.Context()
	acct, err := s.CreateAccount(ctx, "scoped-observation@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := s.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "scoped-observation", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 5, Status: state.AppActive, Manifest: state.AppManifest{ExecutionMode: api.ExecutionModeWorker}})
	if err != nil {
		t.Fatal(err)
	}
	seed := func(scope string) state.Deployment {
		d, err := s.CreateDeployment(ctx, state.Deployment{Kind: state.DeploymentKindImage, Status: state.DeployPending, AppID: app.ID, Scope: scope, ImageDigest: "sha256:" + uuid.NewString()})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.MarkDeploymentLive(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
		return d
	}
	base := seed("default")
	old, err := s.CreateInstanceWithMode(ctx, app.ID, base.ID, "draining", 256, node, uuid.NewString(), "worker")
	if err != nil {
		t.Fatal(err)
	}
	target := seed("default")
	if _, err := s.CreateInstanceWithMode(ctx, app.ID, target.ID, "running", 256, node, uuid.NewString(), "worker"); err != nil {
		t.Fatal(err)
	}
	neighbor := seed("staging")
	if _, err := s.CreateInstanceWithMode(ctx, app.ID, neighbor.ID, "running", 256, node, uuid.NewString(), "worker"); err != nil {
		t.Fatal(err)
	}
	reader := s.(state.WorkerRolloutObservationStore)
	observation, err := reader.ReadWorkerRolloutObservation(ctx, acct.ID, app.ID, target.ID)
	if err != nil || observation.SelectedDeploymentID != target.ID || observation.RetiredResidents != 1 || observation.Running != 1 || observation.GenerationConverged {
		t.Fatalf("mixed scope/residency: %+v %v", observation, err)
	}
	if err := s.UpdateInstanceState(ctx, old.ID, "stopped"); err != nil {
		t.Fatal(err)
	}
	observation, err = reader.ReadWorkerRolloutObservation(ctx, acct.ID, app.ID, target.ID)
	if err != nil || !observation.GenerationConverged || observation.QueueProcessingConfirmed {
		t.Fatalf("convergence/drain claim: %+v %v", observation, err)
	}
	if _, err := reader.ReadWorkerRolloutObservation(ctx, uuid.NewString(), app.ID, target.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatal("cross-account observation accepted")
	}
}

func TestScopedTelemetryPGFiltersBeforeLimitAndExcludesUnattributed(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	acct, app, target, serving := checkedRollbackFixture(t, s, false)
	project, err := s.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "scoped-telemetry"})
	if err != nil {
		t.Fatal(err)
	}
	scopedApp, err := s.CreateApp(ctx, state.App{AccountID: acct.ID, ProjectID: project.ID, Slug: "scoped-telemetry-app",
		Type: state.AppTypeApp, RAMMB: 128})
	if err != nil {
		t.Fatal(err)
	}
	createStage := func() state.ProjectEnvironment {
		t.Helper()
		stage, err := s.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: acct.ID, ProjectID: project.ID, Slug: "staging"})
		if err != nil {
			t.Fatal(err)
		}
		return stage
	}
	createDeployment := func(scope string) state.Deployment {
		t.Helper()
		deployment, err := s.CreateDeployment(ctx, state.Deployment{
			Kind: state.DeploymentKindImage, Status: state.DeployPending, AppID: scopedApp.ID,
			Scope: scope, ImageDigest: "sha256:scoped",
		})
		if err != nil {
			t.Fatal(err)
		}
		return deployment
	}
	retiredStage := createStage()
	retired := createDeployment("staging")
	productionMonitorExec(t, pool, "INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at) VALUES($1,$2,$3,'/retired-stage','GET',200,1,$4)", acct.ID, scopedApp.ID, retired.ID, time.Now().UTC())
	productionMonitorExec(t, pool, "INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at) VALUES($1,$2,$3,'GET /stage','GET',500,999,$4)", acct.ID, scopedApp.ID, retired.ID, time.Now().UTC())
	if err := s.UpdateDeploymentStatus(ctx, retired.ID, state.DeployCancelled, "retired stage"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteProjectEnvironment(ctx, acct.ID, project.ID, retiredStage.Slug); err != nil {
		t.Fatal(err)
	}
	stage := createStage()
	neighbor := createDeployment(api.DefaultEnvScope)
	active := createDeployment(stage.Slug)
	if err := s.SetDeploymentRootfs(ctx, active.ID, "/test/rootfs", "test/"+active.ID, 4096); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkDeploymentLive(ctx, active.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProjectEnvironmentWorkloadSpecForDeployment(ctx, acct.ID, project.ID, active.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("expected a legacy stage deployment without a workload pin: %v", err)
	}
	runtime, err := s.RuntimeAppEnvForDeployment(ctx, acct.ID, scopedApp.ID, active.ID)
	if err != nil || runtime.EnvironmentID != stage.ID {
		t.Fatalf("legacy deployment runtime environment: %+v, %v", runtime, err)
	}
	now := time.Now().UTC()
	// Add more neighboring route names than the route page permits.
	for i := 0; i < api.RouteMetricsPerAppCap+2; i++ {
		productionMonitorExec(t, pool, "INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at) VALUES($1,$2,$3,$4,'GET',200,1,$5)", acct.ID, scopedApp.ID, neighbor.ID, "/neighbor-"+uuid.NewString(), now)
	}
	productionMonitorExec(t, pool, "INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at) VALUES($1,$2,$3,'/stage','GET',200,1,$4)", acct.ID, scopedApp.ID, active.ID, now)
	productionMonitorExec(t, pool, "INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at) VALUES($1,$2,$3,'GET /stage','GET',200,1,$4)", acct.ID, scopedApp.ID, active.ID, now)
	productionMonitorExec(t, pool, "INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at) VALUES($1,$2,$3,'__route_other__','GET',504,1,$4)", acct.ID, scopedApp.ID, active.ID, now)
	routes, err := s.ListScopedObservedRoutes(ctx, acct.ID, scopedApp.ID, stage.Slug, stage.ID, retiredStage.CreatedAt, now.Add(time.Minute))
	if err != nil || len(routes) != 2 || routes[0] != "__route_other__" || routes[1] != "GET /stage" {
		t.Fatalf("scoped route labels and overflow: %v %v", routes, err)
	}
	if routes, err := s.ListScopedObservedRoutes(ctx, acct.ID, scopedApp.ID, stage.Slug, retiredStage.ID, retiredStage.CreatedAt, now); err != nil || len(routes) != 0 {
		t.Fatalf("retired environment returned routes: %v %v", routes, err)
	}
	if _, err := s.ListScopedObservedRoutes(ctx, uuid.NewString(), scopedApp.ID, stage.Slug, stage.ID, now.Add(-time.Minute), now); !errors.Is(err, state.ErrNotFound) {
		t.Fatal("route ownership not checked")
	}
	trafficQuery := sqlc.ReadRouteTrafficParams{
		AccountID: mustPgUUID(t, acct.ID), AppID: mustPgUUID(t, scopedApp.ID), Scope: stage.Slug, EnvironmentID: stage.ID,
		Method: "GET", Path: "/stage", WindowFrom: state.NewPgtypeTime(retiredStage.CreatedAt), WindowUntil: state.NewPgtypeTime(now.Add(time.Minute)),
	}
	traffic, err := s.ReadRouteTraffic(ctx, trafficQuery)
	if err != nil || traffic.AmbiguousScope || traffic.Requests != 2 || traffic.ErrorRequests != 0 || traffic.P95Ms != 1 {
		t.Fatalf("current stage route metrics: %+v, %v", traffic, err)
	}
	markers, err := s.ListRouteTrafficReleases(ctx, sqlc.ListRouteTrafficReleasesParams{
		AccountID: trafficQuery.AccountID, AppID: trafficQuery.AppID, Scope: stage.Slug, EnvironmentID: mustPgUUID(t, stage.ID),
		WindowUntil: trafficQuery.WindowUntil,
	})
	if err != nil || len(markers) != 1 || markers[0].ID != active.ID {
		t.Fatalf("legacy stage release markers: %+v, %v", markers, err)
	}
	productionMonitorExec(t, pool, "INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at) VALUES($1,$2,$3,'GET /stage','GET',200,1,$4)", acct.ID, scopedApp.ID, uuid.NewString(), now)
	traffic, err = s.ReadRouteTraffic(ctx, trafficQuery)
	if err != nil || !traffic.AmbiguousScope {
		t.Fatalf("current unattributed telemetry must remain ambiguous: %+v, %v", traffic, err)
	}
	operation, err := s.CreateCheckedRollback(ctx, acct.ID, app.ID, target.ID, serving.ID, "checked")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.ListScopedPendingRollbacks(ctx, acct.ID, app.ID, "staging")
	if err != nil || len(rows) != 0 {
		t.Fatal("default recovery leaked into staging")
	}
	rows, err = s.ListScopedPendingRollbacks(ctx, acct.ID, app.ID, "default")
	if err != nil || len(rows) != 1 || rows[0].ID != operation.ID {
		t.Fatal("scoped recovery missing")
	}
	seed := func(wake, scope, status string) {
		payload := `{"app_id":"` + app.ID + `","wake_id":"` + wake + `"`
		if scope != "" {
			payload += `,"scope":"` + scope + `"`
		}
		payload += `}`
		productionMonitorExec(t, pool, "INSERT INTO notification_outbox(channel,payload,state,last_error) VALUES('runtime_config_restart',$1,$2,'PRIVATE reason=requests_active')", payload, status)
	}
	wake := uuid.NewString()
	seed(wake, "staging", "pending")
	seed(wake, "", "delivered")
	expected := uuid.NewString()
	seed(expected, "staging", "pending")
	seed(uuid.NewString(), "default", "pending")
	seed(uuid.NewString(), "", "pending")
	restarts, err := s.ListScopedPendingRestarts(ctx, acct.ID, app.ID, "staging")
	if err != nil || len(restarts) != 1 || restarts[0].WakeID != expected || strings.Contains(restarts[0].FailureReason, "PRIVATE") {
		t.Fatalf("latest handoff or scope/redaction lost: %+v %v", restarts, err)
	}
}
