package state_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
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
	now := time.Now().UTC()
	// Add more neighboring route names than the route page permits.
	for i := 0; i < api.RouteMetricsPerAppCap+2; i++ {
		productionMonitorExec(t, pool, "INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at) VALUES($1,$2,$3,$4,'GET',200,1,$5)", acct.ID, app.ID, serving.ID, "/neighbor-"+uuid.NewString(), now)
	}
	other, err := s.CreateDeployment(ctx, state.Deployment{Kind: state.DeploymentKindImage, Status: state.DeployPending, AppID: app.ID, Scope: "staging", ImageDigest: "sha256:stage"})
	if err != nil {
		t.Fatal(err)
	}
	productionMonitorExec(t, pool, "INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at) VALUES($1,$2,$3,'/stage','GET',200,1,$4)", acct.ID, app.ID, other.ID, now)
	productionMonitorExec(t, pool, "INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at) VALUES($1,$2,$3,'GET /stage','GET',200,1,$4)", acct.ID, app.ID, other.ID, now)
	productionMonitorExec(t, pool, "INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at) VALUES($1,$2,$3,'__route_other__','GET',504,1,$4)", acct.ID, app.ID, other.ID, now)
	routes, err := s.ListScopedObservedRoutes(ctx, acct.ID, app.ID, "staging", now.Add(-time.Minute), now.Add(time.Minute))
	if err != nil || len(routes) != 2 || routes[0] != "__route_other__" || routes[1] != "GET /stage" {
		t.Fatalf("scope filtered after limiting: %v %v", routes, err)
	}
	if _, err := s.ListScopedObservedRoutes(ctx, uuid.NewString(), app.ID, "staging", now.Add(-time.Minute), now); !errors.Is(err, state.ErrNotFound) {
		t.Fatal("route ownership not checked")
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

func TestRouteTrafficProductionCutoverPG(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	account, err := store.CreateAccount(ctx, "production-route-cutover@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "route-cutover"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{
		AccountID: account.ID, ProjectID: project.ID, Slug: "route-cutover", Type: state.AppTypeApp,
		RAMMB: 256, MaxConcurrency: 1, Status: state.AppActive,
	})
	if err != nil {
		t.Fatal(err)
	}
	env, err := store.ProjectEnvironmentBySlug(ctx, account.ID, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	settings, err := state.WorkloadSettingsFromApp(app)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.PutProjectEnvironmentWorkloadSpec(ctx, account.ID, project.ID, env.Slug, app.ID, 0, settings); err != nil {
		t.Fatal(err)
	}
	create := func(scope string) state.Deployment {
		t.Helper()
		deployment, err := store.CreateDeployment(ctx, state.Deployment{
			AppID: app.ID, Scope: scope, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + uuid.NewString(),
		})
		if err != nil {
			t.Fatal(err)
		}
		return deployment
	}
	legacy, named := create("default"), create(env.Slug)
	cutover := time.Now().UTC().Truncate(time.Minute).Add(-10 * time.Minute)
	from, until := cutover.Add(-time.Minute), cutover.Add(time.Minute)
	productionMonitorExec(t, pool, "UPDATE deployments SET created_at=$2, promoted_at=$3, serving_ended_at=$3 WHERE id=$1", legacy.ID, from.Add(30*time.Second), cutover)
	for _, sample := range []struct {
		deployment string
		at         time.Time
		count      int
	}{{legacy.ID, from, 12}, {named.ID, cutover, 20}, {legacy.ID, cutover, 100}} {
		productionMonitorExec(t, pool, `INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at,count)
			VALUES($1,$2,$3,'/orders','GET',200,10,$4,$5)`, account.ID, app.ID, sample.deployment, sample.at, sample.count)
	}
	for _, window := range []struct {
		from, until time.Time
		count       int64
	}{{from, cutover, 12}, {cutover, until, 20}, {from, until, 32}} {
		row, err := store.ReadRouteTraffic(ctx, sqlc.ReadRouteTrafficParams{
			AccountID: state.NewPgtypeUUID(uuid.MustParse(account.ID)),
			AppID:     state.NewPgtypeUUID(uuid.MustParse(app.ID)), EnvironmentID: env.ID,
			Scope: "production", Method: "GET", Path: "/orders",
			WindowFrom:  pgtype.Timestamptz{Time: window.from, Valid: true},
			WindowUntil: pgtype.Timestamptz{Time: window.until, Valid: true},
		})
		if err != nil || row.AmbiguousScope || row.Requests != window.count {
			t.Fatalf("production traffic %s to %s = %+v (%v), want %d attributed requests",
				window.from, window.until, row, err, window.count)
		}
	}

	// The first named Production release has no same-scope predecessor.
	// Its selection must outrank all 51 older legacy markers.
	productionMonitorExec(t, pool, "UPDATE deployments SET promoted_at=$2 WHERE id=$1", named.ID, cutover)
	productionMonitorExec(t, pool, `INSERT INTO deployments(app_id,image_digest,status,traffic_percent,created_at,revision)
		SELECT $1,'sha256:legacy','superseded',0,$2,1000+n FROM generate_series(1,51) n`, app.ID, from)
	releases, err := store.ListRouteTrafficReleases(ctx, sqlc.ListRouteTrafficReleasesParams{
		AccountID: state.NewPgtypeUUID(uuid.MustParse(account.ID)), AppID: state.NewPgtypeUUID(uuid.MustParse(app.ID)),
		Scope: env.Slug, EnvironmentID: state.NewPgtypeUUID(uuid.MustParse(env.ID)),
		CandidateID: state.NewPgtypeUUID(uuid.MustParse(named.ID)), WindowUntil: pgtype.Timestamptz{Time: until, Valid: true},
	})
	if err != nil || len(releases) != 51 || releases[0].ID != named.ID {
		t.Fatalf("selected candidate missing from release page: %+v (%v)", releases, err)
	}
}
