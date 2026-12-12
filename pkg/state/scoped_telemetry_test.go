package state_test

import (
	"errors"
	"slices"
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
	project, err := s.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "scoped-routes"})
	if err != nil {
		t.Fatal(err)
	}
	scopedApp, err := s.CreateApp(ctx, state.App{AccountID: acct.ID, ProjectID: project.ID,
		Slug: "scoped-routes", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	env, err := s.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: acct.ID, ProjectID: project.ID, Slug: "staging"})
	if err != nil {
		t.Fatal(err)
	}
	settings, err := state.WorkloadSettingsFromApp(scopedApp)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutProjectEnvironmentWorkloadSpec(ctx, acct.ID, project.ID, env.Slug, scopedApp.ID, 0, settings); err != nil {
		t.Fatal(err)
	}
	neighbor, err := s.CreateDeployment(ctx, state.Deployment{Kind: state.DeploymentKindImage, AppID: scopedApp.ID, ImageDigest: "sha256:neighbor"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	// Add more neighboring route names than the route page permits.
	for i := 0; i < api.RouteMetricsPerAppCap+2; i++ {
		productionMonitorExec(t, pool, "INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at) VALUES($1,$2,$3,$4,'GET',200,1,$5)", acct.ID, scopedApp.ID, neighbor.ID, "/neighbor-"+uuid.NewString(), now)
	}
	other, err := s.CreateDeployment(ctx, state.Deployment{Kind: state.DeploymentKindImage, Status: state.DeployPending, AppID: scopedApp.ID, Scope: env.Slug, ImageDigest: "sha256:stage"})
	if err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{"/stage", "GET /stage", "__route_other__", "GET __route_other__"} {
		productionMonitorExec(t, pool, "INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at) VALUES($1,$2,$3,$4,'GET',200,1,$5)", acct.ID, scopedApp.ID, other.ID, label, now)
	}
	// An app-wide route label can carry over into staging even when only
	// the neighboring deployment serves that route.
	productionMonitorExec(t, pool, `INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at)
		SELECT account_id,app_id,$3,route,method,404,latency_ms,received_at FROM request_telemetry
		WHERE account_id=$1 AND app_id=$2 AND deployment_id=$4`, acct.ID, scopedApp.ID, other.ID, neighbor.ID)
	productionMonitorExec(t, pool, `INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at,platform_refusal)
		VALUES ($1,$2,$3,'/refused','GET',503,1,$4,true), ($1,$2,$3,'/stage','GET',404,1,$4,false),
		       ($1,$2,$3,'/app-error','GET',500,1,$4,false)`, acct.ID, scopedApp.ID, other.ID, now)
	routes, err := s.ListScopedObservedRoutes(ctx, acct.ID, scopedApp.ID, env.Slug, env.ID, now.Add(-time.Minute), now.Add(time.Minute))
	if err != nil || !slices.Equal(routes, []string{"GET /app-error", "GET /stage"}) {
		t.Fatalf("scoped inventory should contain only routes established in staging: %v %v", routes, err)
	}
	productionMonitorExec(t, pool, `INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at)
		SELECT $1,$2,$3,'/stage-' || n,'GET',200,1,$4 FROM generate_series(1,$5::int) AS n`,
		acct.ID, scopedApp.ID, other.ID, now, api.RouteMetricsPerAppCap)
	routes, err = s.ListScopedObservedRoutes(ctx, acct.ID, scopedApp.ID, env.Slug, env.ID, now.Add(-time.Minute), now.Add(time.Minute))
	if err != nil || len(routes) != api.RouteMetricsPerAppCap+1 || slices.Contains(routes, "__route_other__") {
		t.Fatalf("scoped inventory should return one extra named route for truncation detection: %v %v", routes, err)
	}
	if _, err := s.ListScopedObservedRoutes(ctx, uuid.NewString(), scopedApp.ID, env.Slug, env.ID, now.Add(-time.Minute), now); !errors.Is(err, state.ErrNotFound) {
		t.Fatal("route ownership not checked")
	}
	productionMonitorExec(t, pool, `INSERT INTO app_environment_route_budgets(account_id,app_id,scope,project_id,environment_id,inherit,enabled,revision,routes)
		VALUES($1,$2,$3,$4,$5,false,true,1,'[{"method":"GET","path":"/stage","max_p95_ms":150}]')`,
		acct.ID, scopedApp.ID, env.Slug, project.ID, env.ID)
	pins, err := s.RouteLabelPins(ctx, scopedApp.ID, env.Slug)
	if err != nil || !slices.Equal(pins, []state.RouteLabelPin{{Label: "GET /stage"}}) {
		t.Fatalf("staging budgets should be preferred telemetry labels: %v (%v)", pins, err)
	}
	if pins, err := s.RouteLabelPins(ctx, scopedApp.ID, api.DefaultEnvScope); err != nil || len(pins) != 0 {
		t.Fatalf("default route pins included a staging budget: %v (%v)", pins, err)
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

func TestRouteTrafficPGSeparatesRecreatedEnvironment(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	account, err := store.CreateAccount(ctx, "recreated-staging@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "recreated-staging"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{
		AccountID: account.ID, ProjectID: project.ID, Slug: "recreated-staging", Type: state.AppTypeApp,
		RAMMB: 256, MaxConcurrency: 1, Status: state.AppActive,
	})
	if err != nil {
		t.Fatal(err)
	}
	settings, err := state.WorkloadSettingsFromApp(app)
	if err != nil {
		t.Fatal(err)
	}
	const scope = "staging"
	createEnvironment := func() state.ProjectEnvironment {
		t.Helper()
		env, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: account.ID, ProjectID: project.ID, Slug: scope})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.PutProjectEnvironmentWorkloadSpec(ctx, account.ID, project.ID, scope, app.ID, 0, settings); err != nil {
			t.Fatal(err)
		}
		return env
	}
	createDeployment := func(createdAt time.Time) state.Deployment {
		t.Helper()
		deployment, err := store.CreateDeployment(ctx, state.Deployment{
			AppID: app.ID, Scope: scope, Kind: state.DeploymentKindImage, Status: state.DeployPending, ImageDigest: "sha256:" + uuid.NewString(),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, "UPDATE deployments SET created_at=$2 WHERE id=$1", deployment.ID, createdAt); err != nil {
			t.Fatal(err)
		}
		return deployment
	}
	recreatedAt := time.Now().UTC().Truncate(time.Minute).Add(-5 * time.Minute)
	from, until := recreatedAt.Add(-time.Minute), recreatedAt.Add(time.Minute)
	insertRequest := func(deployment state.Deployment, status int, admittedAt, receivedAt time.Time) {
		t.Helper()
		productionMonitorExec(t, pool, `INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,admitted_minute,received_at)
			VALUES($1,$2,$3,'/orders','GET',$4,10,$5,$6)`, account.ID, app.ID, deployment.ID, status, admittedAt, receivedAt)
	}
	oldEnv := createEnvironment()
	oldDeployment := createDeployment(from.Add(-time.Minute))
	if err := store.MarkDeploymentSuperseded(ctx, oldDeployment.ID); err != nil {
		t.Fatal(err)
	}
	// The old environment's request completes after recreation.
	insertRequest(oldDeployment, 500, from, recreatedAt.Add(10*time.Second))
	if err := store.DeleteProjectEnvironment(ctx, account.ID, project.ID, scope); err != nil {
		t.Fatal(err)
	}
	currentEnv := createEnvironment()
	if currentEnv.ID == oldEnv.ID {
		t.Fatal("recreated environment reused the old ID")
	}
	productionMonitorExec(t, pool, "UPDATE project_environments SET created_at=$2 WHERE id=$1", currentEnv.ID, recreatedAt)
	currentDeployment := createDeployment(recreatedAt.Add(time.Second))
	insertRequest(currentDeployment, 200, recreatedAt, recreatedAt.Add(20*time.Second))

	params := sqlc.ReadRouteTrafficParams{
		AccountID: state.NewPgtypeUUID(uuid.MustParse(account.ID)), AppID: state.NewPgtypeUUID(uuid.MustParse(app.ID)),
		Scope: scope, EnvironmentID: currentEnv.ID, Method: "GET", Path: "/orders",
		WindowFrom: state.NewPgtypeTime(from), WindowUntil: state.NewPgtypeTime(until),
		CohortCompletedUntil: state.NewPgtypeTime(until.Add(api.CustomerRequestEnvelopeTimeout)),
	}
	row, err := store.ReadRouteTraffic(ctx, params)
	if err != nil || row.AmbiguousScope || row.Requests != 1 || row.ErrorRequests != 0 {
		t.Fatalf("recreated staging traffic = %+v (%v), want one confirmed current request", row, err)
	}
	appWide := params
	appWide.Scope, appWide.EnvironmentID = "", ""
	row, err = store.ReadRouteTraffic(ctx, appWide)
	if err != nil || row.AmbiguousScope || row.Requests != 2 || row.ErrorRequests != 1 {
		t.Fatalf("app-wide traffic = %+v (%v), want requests from both environment incarnations", row, err)
	}
	unknownDeployment := createDeployment(recreatedAt.Add(2 * time.Second))
	productionMonitorExec(t, pool, "DELETE FROM project_environment_workload_deployment_specs WHERE deployment_id=$1", unknownDeployment.ID)
	insertRequest(unknownDeployment, 500, recreatedAt, recreatedAt.Add(30*time.Second))
	row, err = store.ReadRouteTraffic(ctx, params)
	if err != nil || !row.AmbiguousScope || row.Requests != 1 || row.ErrorRequests != 0 {
		t.Fatalf("recreated staging with a newer unbound deployment = %+v (%v), want ambiguous scope", row, err)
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
	// Replay traffic under the same environment identity at its historical cutoff.
	productionMonitorExec(t, pool, "UPDATE project_environments SET created_at=$2 WHERE id=$1", env.ID, from.Add(-time.Minute))
	productionMonitorExec(t, pool, "UPDATE deployments SET created_at=$2 WHERE id=$1", named.ID, from)
	productionMonitorExec(t, pool, "UPDATE deployments SET created_at=$2, promoted_at=$3, serving_ended_at=$3 WHERE id=$1", legacy.ID, from.Add(30*time.Second), cutover)
	for _, sample := range []struct {
		deployment string
		at         time.Time
		count      int
		admitted   pgtype.Timestamptz
	}{
		{deployment: legacy.ID, at: from, count: 12, admitted: state.NewPgtypeTime(from)},
		{deployment: named.ID, at: cutover, count: 20},
		{deployment: legacy.ID, at: cutover, count: 100, admitted: state.NewPgtypeTime(cutover)},
	} {
		productionMonitorExec(t, pool, `INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at,count,admitted_minute)
			VALUES($1,$2,$3,'/orders','GET',200,10,$4,$5,$6)`, account.ID, app.ID, sample.deployment, sample.at, sample.count, sample.admitted)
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

	// The selected legacy baseline keeps the Production cutover filter.
	// A request admitted before cutover still counts when it completes late.
	productionMonitorExec(t, pool, `INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at,admitted_minute,count)
		VALUES($1,$2,$3,'/orders','GET',200,120000,$4,$5,4)`, account.ID, app.ID, legacy.ID, until, from)
	baselineTraffic, err := store.ReadRouteTraffic(ctx, sqlc.ReadRouteTrafficParams{
		AccountID: state.NewPgtypeUUID(uuid.MustParse(account.ID)), AppID: state.NewPgtypeUUID(uuid.MustParse(app.ID)),
		Scope: env.Slug, EnvironmentID: env.ID, DeploymentID: state.NewPgtypeUUID(uuid.MustParse(legacy.ID)),
		Method: "GET", Path: "/orders", WindowFrom: state.NewPgtypeTime(from), WindowUntil: state.NewPgtypeTime(until),
		CohortCompletedUntil: state.NewPgtypeTime(until.Add(api.CustomerRequestEnvelopeTimeout)),
	})
	if err != nil || baselineTraffic.AmbiguousScope || baselineTraffic.AdmissionUnknown || baselineTraffic.Requests != 16 {
		t.Fatalf("production release baseline = %+v (%v), want 16 pre-cutover requests", baselineTraffic, err)
	}

	for _, sample := range []struct {
		deployment, path string
		at               time.Time
	}{{legacy.ID, "/legacy", from}, {named.ID, "/named", cutover}, {legacy.ID, "/late", cutover}} {
		productionMonitorExec(t, pool, `INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at)
			VALUES($1,$2,$3,$4,'GET',200,10,$5)`, account.ID, app.ID, sample.deployment, sample.path, sample.at)
	}
	routes, err := store.ListScopedObservedRoutes(ctx, account.ID, app.ID, env.Slug, env.ID, from, until)
	if err != nil || !slices.Equal(routes, []string{"GET /legacy", "GET /named", "GET /orders"}) {
		t.Fatalf("production inventory mixed or lost route history: %v (%v)", routes, err)
	}
	routes, err = store.ListScopedObservedRoutes(ctx, account.ID, app.ID, env.Slug, uuid.NewString(), cutover, until)
	if err != nil || len(routes) != 0 {
		t.Fatalf("inventory included traffic from a different environment identity: %v (%v)", routes, err)
	}

	// Requests in flight at cutover finish in the next completion window.
	// A whole admission minute can be attributed even though receipt is late.
	productionMonitorExec(t, pool, "UPDATE deployments SET serving_ended_at=$2 WHERE id=$1", legacy.ID, cutover.Add(30*time.Second))
	for _, sample := range []struct {
		path, note string
		admitted   pgtype.Timestamptz
		requests   int64
		ambiguous  bool
	}{
		{path: "/inflight", note: "admitted before cutover", admitted: state.NewPgtypeTime(from), requests: 20},
		{path: "/boundary", note: "cutover split its admission minute", admitted: state.NewPgtypeTime(cutover), ambiguous: true},
		{path: "/older-gateway", note: "missing admission minute", ambiguous: true},
	} {
		productionMonitorExec(t, pool, `INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at,admitted_minute,count)
			VALUES($1,$2,$3,$4,'GET',200,120000,$5,$6,20)`,
			account.ID, app.ID, legacy.ID, sample.path, cutover.Add(40*time.Second), sample.admitted)
		row, err := store.ReadRouteTraffic(ctx, sqlc.ReadRouteTrafficParams{
			AccountID: state.NewPgtypeUUID(uuid.MustParse(account.ID)), AppID: state.NewPgtypeUUID(uuid.MustParse(app.ID)),
			EnvironmentID: env.ID, Scope: env.Slug, Method: "GET", Path: sample.path,
			WindowFrom: state.NewPgtypeTime(cutover), WindowUntil: state.NewPgtypeTime(until),
		})
		if err != nil || row.Requests != sample.requests || row.AmbiguousScope != sample.ambiguous {
			t.Fatalf("production traffic %s = %+v (%v)", sample.note, row, err)
		}
	}
	routes, err = store.ListScopedObservedRoutes(ctx, account.ID, app.ID, env.Slug, env.ID, cutover, until)
	if err != nil || !slices.Contains(routes, "GET /inflight") || slices.Contains(routes, "GET /boundary") || slices.Contains(routes, "GET /older-gateway") {
		t.Fatalf("production inventory should include only proven late completions: %v (%v)", routes, err)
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

	// Two settled minutes may support a verdict, but completions from the
	// cutover minute still leave scope uncertain. Later admissions are excluded.
	gateFrom, gateUntil := from.Add(-time.Minute), until.Add(time.Minute)
	productionMonitorExec(t, pool, "UPDATE deployments SET created_at=$3 WHERE id IN ($1,$2)", legacy.ID, named.ID, gateFrom)
	for _, bucket := range []time.Time{gateFrom, from, cutover, until} {
		for _, deployment := range []string{legacy.ID, named.ID} {
			productionMonitorExec(t, pool, `INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at,admitted_minute,count)
				VALUES($1,$2,$3,'/gate','GET',200,10,$4,$5,100)`, account.ID, app.ID, deployment, bucket.Add(40*time.Second), bucket)
		}
	}
	gate := sqlc.ReadRouteReleaseOverlapParams{
		AccountID: state.NewPgtypeUUID(uuid.MustParse(account.ID)), AppID: state.NewPgtypeUUID(uuid.MustParse(app.ID)),
		Scope: env.Slug, BaselineID: state.NewPgtypeUUID(uuid.MustParse(legacy.ID)), CandidateID: state.NewPgtypeUUID(uuid.MustParse(named.ID)),
		Methods: []string{"GET"}, Paths: []string{"/gate"}, WindowFrom: state.NewPgtypeTime(gateFrom), WindowUntil: state.NewPgtypeTime(gateUntil),
		CompletionUntil: state.NewPgtypeTime(gateUntil.Add(api.CustomerRequestEnvelopeTimeout)),
	}
	checkGate := func(phase string) {
		t.Helper()
		overlap, err := store.ReadRouteReleaseOverlap(ctx, gate)
		if err != nil || len(overlap) != 2 {
			t.Fatalf("%s: production gate overlap = %+v (%v)", phase, overlap, err)
		}
		for _, row := range overlap {
			if row.Requests != 200 || row.SharedMinutes != 2 || !row.AmbiguousScope || !row.LatencyAmbiguousScope {
				t.Fatalf("%s: cutover traffic was treated as proven gate evidence: %+v", phase, row)
			}
		}
	}
	checkGate("exact completion")
	productionMonitorExec(t, pool, `UPDATE request_telemetry SET received_at=date_bin('1 minute',received_at,'epoch'::timestamptz)
		WHERE deployment_id=$1 AND route='/gate' AND admitted_minute=$2`, legacy.ID, cutover)
	checkGate("collapsed completion")
	productionMonitorExec(t, pool, "UPDATE deployments SET status='live', traffic_percent=100 WHERE id=$1", legacy.ID)
	checkGate("after reactivation")

	resumed := time.Now().UTC().Truncate(time.Minute).Add(time.Minute)
	productionMonitorExec(t, pool, `INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at,admitted_minute,count)
		VALUES($1,$2,$3,'/resumed','GET',200,10,$4,$4,10)`, account.ID, app.ID, legacy.ID, resumed)
	resumedTraffic, err := store.ReadRouteTraffic(ctx, sqlc.ReadRouteTrafficParams{
		AccountID: gate.AccountID, AppID: gate.AppID, Scope: env.Slug, EnvironmentID: env.ID, DeploymentID: gate.BaselineID,
		Method: "GET", Path: "/resumed", WindowFrom: state.NewPgtypeTime(resumed), WindowUntil: state.NewPgtypeTime(resumed.Add(time.Minute)),
	})
	if err != nil || resumedTraffic.Requests != 10 || resumedTraffic.AmbiguousScope {
		t.Fatalf("traffic after reactivation = %+v (%v), want 10 attributable requests", resumedTraffic, err)
	}

	productionMonitorExec(t, pool, `INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at,admitted_minute,count)
		VALUES($1,$2,$3,'GET __route_other__','GET',200,10,$4,$4,10)`, account.ID, app.ID, legacy.ID, from)
	fallback, err := store.ReadRouteTraffic(ctx, sqlc.ReadRouteTrafficParams{
		AccountID: state.NewPgtypeUUID(uuid.MustParse(account.ID)), AppID: state.NewPgtypeUUID(uuid.MustParse(app.ID)),
		Scope: env.Slug, EnvironmentID: env.ID, Method: "GET", Path: "/label-cap", WindowFrom: state.NewPgtypeTime(from), WindowUntil: state.NewPgtypeTime(until),
	})
	if err != nil || fallback.Requests != 0 || !fallback.RouteUnknown {
		t.Fatalf("fallback traffic was treated as proven zero requests: %+v (%v)", fallback, err)
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	var beforeStop, stoppedAt, afterStop time.Time
	// Separate transaction start from the traffic update using the database clock.
	if err := tx.QueryRow(ctx, "SELECT clock_timestamp() FROM pg_sleep(0.01)").Scan(&beforeStop); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `UPDATE deployments SET status='superseded', traffic_percent=0
		WHERE id=$1 RETURNING serving_ended_at`, legacy.ID).Scan(&stoppedAt); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&afterStop); err != nil {
		t.Fatal(err)
	}
	if stoppedAt.Before(beforeStop) || stoppedAt.After(afterStop) {
		t.Fatalf("serving stopped at %s, outside update interval %s through %s", stoppedAt, beforeStop, afterStop)
	}
}

func TestRouteReleaseSnapshotsRequireCurrentEvidencePG(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	acct, app, baseline, candidate := checkedRollbackFixture(t, s, false)
	seedHealthyRouteCoverage(t, pool, ctx)
	from := time.Now().UTC().Truncate(time.Minute).Add(-time.Hour)
	until := from.Add(5 * time.Minute)
	config, err := s.SetRouteMonitor(ctx, acct.ID, app.ID, api.SetRouteMonitorRequest{
		Enabled: true, ExpectedRevision: new(int64),
		Routes: []api.RouteMonitorRoute{{Method: "GET", Path: "/checkout", Max5xxRateBPS: new(int64(1000))}},
	})
	if err != nil {
		t.Fatal(err)
	}
	verdict := api.RouteReleaseVerdict{BudgetSource: "app_policy", BudgetRevision: &config.Revision}
	reviewEvidence := api.RouteReleaseReviewEvidence{
		AppID: app.ID, Scope: api.DefaultEnvScope, BaselineDeployment: baseline.ID, CandidateDeployment: candidate.ID, From: from, Until: until,
		Routes: []api.RouteReleaseReviewRow{{Method: "GET", Path: "/checkout", Verdict: verdict}},
	}
	verdictEvidence := api.RouteReleaseVerdictEvidence{
		AppID: app.ID, Scope: api.DefaultEnvScope, Method: "GET", Path: "/checkout", From: from, Until: until,
		Comparison: api.RouteReleaseComparison{BaselineDeployment: baseline.ID, CandidateDeployment: candidate.ID, Verdict: &verdict},
	}
	digest := strings.Repeat("a", 64)
	review, err := s.SaveRouteReleaseReviewSnapshot(ctx, acct.ID, digest, reviewEvidence, true, state.RouteReleaseMeasurements{})
	if err != nil {
		t.Fatalf("save review under current policy: %v", err)
	}
	exact, err := s.SaveRouteReleaseVerdictSnapshot(ctx, acct.ID, digest, verdictEvidence, true, state.RouteReleaseMeasurements{})
	if err != nil {
		t.Fatalf("save verdict under current policy: %v", err)
	}
	// Simulate the coverage writer reporting a loss after the review read
	// its evidence and before the gated write runs.
	productionMonitorExec(t, pool, `INSERT INTO request_analytics_coverage_gaps(node_name,app_id,gap_from,gap_until)
		VALUES($1,$2,$3,$4)`, state.DefaultLocalNodeName, app.ID, from.Add(time.Minute), until)
	for _, key := range []string{digest, strings.Repeat("b", 64)} {
		if _, err := s.SaveRouteReleaseReviewSnapshot(ctx, acct.ID, key, reviewEvidence, true, state.RouteReleaseMeasurements{}); !errors.Is(err, state.ErrRouteReleaseCoverageChanged) {
			t.Fatalf("gated review accepted stale coverage for %s: %v", key, err)
		}
		if _, err := s.SaveRouteReleaseVerdictSnapshot(ctx, acct.ID, key, verdictEvidence, true, state.RouteReleaseMeasurements{}); !errors.Is(err, state.ErrRouteReleaseCoverageChanged) {
			t.Fatalf("gated verdict accepted stale coverage for %s: %v", key, err)
		}
	}
	gappedReview := reviewEvidence
	gappedReview.Routes = slices.Clone(gappedReview.Routes)
	gappedReview.Routes[0].Verdict.TelemetryGaps = []string{"telemetry_window_incomplete"}
	gappedVerdict := verdictEvidence
	gappedVerdict.Comparison.Baseline.TelemetryGaps = gappedReview.Routes[0].Verdict.TelemetryGaps
	if _, err := s.SaveRouteReleaseReviewSnapshot(ctx, acct.ID, strings.Repeat("c", 64), gappedReview, true, state.RouteReleaseMeasurements{}); err != nil {
		t.Fatalf("save review with current incomplete coverage: %v", err)
	}
	if _, err := s.SaveRouteReleaseVerdictSnapshot(ctx, acct.ID, strings.Repeat("c", 64), gappedVerdict, true, state.RouteReleaseMeasurements{}); err != nil {
		t.Fatalf("save verdict with current incomplete coverage: %v", err)
	}
	if _, err := s.SetRouteMonitor(ctx, acct.ID, app.ID, api.SetRouteMonitorRequest{
		Enabled: true, ExpectedRevision: &config.Revision,
		Routes: []api.RouteMonitorRoute{{Method: "GET", Path: "/checkout", Max5xxRateBPS: new(int64(200))}},
	}); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{digest, strings.Repeat("b", 64)} {
		if _, err := s.SaveRouteReleaseReviewSnapshot(ctx, acct.ID, key, reviewEvidence, true, state.RouteReleaseMeasurements{}); !errors.Is(err, state.ErrRouteHealthRevision) {
			t.Fatalf("gated review accepted the old policy for %s: %v", key, err)
		}
		if _, err := s.SaveRouteReleaseVerdictSnapshot(ctx, acct.ID, key, verdictEvidence, true, state.RouteReleaseMeasurements{}); !errors.Is(err, state.ErrRouteHealthRevision) {
			t.Fatalf("gated verdict accepted the old policy for %s: %v", key, err)
		}
	}
	originalReview, err := s.SaveRouteReleaseReviewSnapshot(ctx, acct.ID, digest, reviewEvidence, false, state.RouteReleaseMeasurements{})
	if err != nil || !originalReview.SavedAt.Equal(review.SavedAt) {
		t.Fatalf("historical review replay changed: %+v (%v)", originalReview, err)
	}
	originalVerdict, err := s.SaveRouteReleaseVerdictSnapshot(ctx, acct.ID, digest, verdictEvidence, false, state.RouteReleaseMeasurements{})
	if err != nil || !originalVerdict.SavedAt.Equal(exact.SavedAt) {
		t.Fatalf("historical verdict replay changed: %+v (%v)", originalVerdict, err)
	}
}

func TestRouteReleaseSnapshotsRejectClearedCandidatePG(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	acct, app, candidate, baseline := checkedRollbackFixture(t, store, false)
	seedHealthyRouteCoverage(t, pool, ctx)
	productionMonitorExec(t, pool, "UPDATE deployments SET status='superseded', traffic_percent=0 WHERE id=$1", candidate.ID)
	config, err := store.SetRouteMonitor(ctx, acct.ID, app.ID, api.SetRouteMonitorRequest{
		Enabled: true, ExpectedRevision: new(int64),
		Routes: []api.RouteMonitorRoute{{Method: "GET", Path: "/checkout", Max5xxRateBPS: new(int64(1000))}},
	})
	if err != nil {
		t.Fatal(err)
	}
	from := time.Now().UTC().Truncate(time.Minute).Add(-time.Hour)
	until := from.Add(5 * time.Minute)
	verdict := api.RouteReleaseVerdict{BudgetSource: "app_policy", BudgetRevision: &config.Revision}
	review := api.RouteReleaseReviewEvidence{
		AppID: app.ID, Scope: api.DefaultEnvScope, BaselineDeployment: baseline.ID, CandidateDeployment: candidate.ID, From: from, Until: until,
		Routes: []api.RouteReleaseReviewRow{{Method: "GET", Path: "/checkout", Verdict: verdict}},
	}
	exact := api.RouteReleaseVerdictEvidence{
		AppID: app.ID, Scope: api.DefaultEnvScope, Method: "GET", Path: "/checkout", From: from, Until: until,
		Comparison: api.RouteReleaseComparison{BaselineDeployment: baseline.ID, CandidateDeployment: candidate.ID, Verdict: &verdict},
	}
	measurements := state.RouteReleaseMeasurements{}
	digest := strings.Repeat("a", 64)
	savedReview, err := store.SaveRouteReleaseReviewSnapshot(ctx, acct.ID, digest, review, true, measurements)
	if err != nil {
		t.Fatalf("save current review: %v", err)
	}
	savedVerdict, err := store.SaveRouteReleaseVerdictSnapshot(ctx, acct.ID, digest, exact, true, measurements)
	if err != nil {
		t.Fatalf("save current verdict: %v", err)
	}
	// Clear the candidate after measuring the evidence and before retrying the save.
	if err := store.ClearDeployment(ctx, candidate.ID, "route-test"); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{digest, strings.Repeat("b", 64)} {
		if _, err := store.SaveRouteReleaseReviewSnapshot(ctx, acct.ID, key, review, true, measurements); !errors.Is(err, state.ErrNotFound) {
			t.Fatalf("gated review accepted cleared candidate for %s: %v", key, err)
		}
		if _, err := store.SaveRouteReleaseVerdictSnapshot(ctx, acct.ID, key, exact, true, measurements); !errors.Is(err, state.ErrNotFound) {
			t.Fatalf("gated verdict accepted cleared candidate for %s: %v", key, err)
		}
	}
	replayedReview, err := store.SaveRouteReleaseReviewSnapshot(ctx, acct.ID, digest, review, false, measurements)
	if err != nil || !replayedReview.SavedAt.Equal(savedReview.SavedAt) {
		t.Fatalf("historical review changed after clear: %+v (%v)", replayedReview, err)
	}
	replayedVerdict, err := store.SaveRouteReleaseVerdictSnapshot(ctx, acct.ID, digest, exact, false, measurements)
	if err != nil || !replayedVerdict.SavedAt.Equal(savedVerdict.SavedAt) {
		t.Fatalf("historical verdict changed after clear: %+v (%v)", replayedVerdict, err)
	}
}

func TestRouteReleaseSnapshotsRejectRemovedMeasurementsPG(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	acct, app, baseline, candidate := checkedRollbackFixture(t, store, false)
	seedHealthyRouteCoverage(t, pool, ctx)
	config, err := store.SetRouteMonitor(ctx, acct.ID, app.ID, api.SetRouteMonitorRequest{
		Enabled: true, ExpectedRevision: new(int64),
		Routes: []api.RouteMonitorRoute{{Method: "GET", Path: "/checkout", Max5xxRateBPS: new(int64(1000))}},
	})
	if err != nil {
		t.Fatal(err)
	}
	from := time.Now().UTC().Truncate(time.Minute).Add(-time.Hour)
	until := from.Add(3 * time.Minute)
	productionMonitorExec(t, pool, "UPDATE deployments SET created_at=$3 WHERE id IN ($1,$2)", baseline.ID, candidate.ID, from)
	productionMonitorExec(t, pool, `INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at,admitted_minute,count)
		SELECT $1,$2,d.id,'/checkout','GET',200,20,s.minute,s.minute,100
		FROM deployments d CROSS JOIN generate_series($5::timestamptz,$6::timestamptz,interval '1 minute') AS s(minute)
		WHERE d.id IN ($3,$4)`, acct.ID, app.ID, baseline.ID, candidate.ID, from, until.Add(-time.Minute))

	accountID, appID := state.NewPgtypeUUID(uuid.MustParse(acct.ID)), state.NewPgtypeUUID(uuid.MustParse(app.ID))
	baselineID, candidateID := state.NewPgtypeUUID(uuid.MustParse(baseline.ID)), state.NewPgtypeUUID(uuid.MustParse(candidate.ID))
	params := sqlc.ReadRouteReleaseOverlapParams{
		AccountID: accountID, AppID: appID, BaselineID: baselineID, CandidateID: candidateID, Scope: api.DefaultEnvScope,
		WindowFrom: state.NewPgtypeTime(from), WindowUntil: state.NewPgtypeTime(until),
		CompletionUntil: state.NewPgtypeTime(until.Add(api.CustomerRequestEnvelopeTimeout)),
		Methods:         []string{"GET"}, Paths: []string{"/checkout"},
	}
	rows, err := store.ReadRouteReleaseOverlap(ctx, params)
	if err != nil || len(rows) != 2 || rows[0].SharedMinutes != 3 || rows[0].MeasurementFingerprint == "" ||
		rows[0].MeasurementFingerprint != rows[1].MeasurementFingerprint {
		t.Fatalf("initial overlap rows = %+v (%v)", rows, err)
	}
	readTraffic := func(deploymentID pgtype.UUID) string {
		t.Helper()
		row, err := store.ReadRouteTraffic(ctx, sqlc.ReadRouteTrafficParams{
			AccountID: accountID, AppID: appID, DeploymentID: deploymentID, Scope: params.Scope,
			Method: params.Methods[0], Path: params.Paths[0], WindowFrom: params.WindowFrom, WindowUntil: params.WindowUntil,
			CohortCompletedUntil: params.CompletionUntil,
		})
		if err != nil || row.MeasurementFingerprint == "" {
			t.Fatalf("read exact traffic measurements: %+v (%v)", row, err)
		}
		return row.MeasurementFingerprint
	}
	overlap := state.RouteReleaseMeasurements{Overlap: &state.RouteReleaseOverlapMeasurement{
		Methods: params.Methods, Paths: params.Paths, Fingerprint: rows[0].MeasurementFingerprint,
	}}
	traffic := state.RouteReleaseMeasurements{Traffic: &state.RouteReleaseTrafficMeasurement{
		Method: "GET", Path: "/checkout", Baseline: readTraffic(baselineID), Candidate: readTraffic(candidateID),
	}}
	verdict := api.RouteReleaseVerdict{BudgetSource: "app_policy", BudgetRevision: &config.Revision}
	review := api.RouteReleaseReviewEvidence{
		AppID: app.ID, Scope: api.DefaultEnvScope, BaselineDeployment: baseline.ID, CandidateDeployment: candidate.ID, From: from, Until: until,
		Routes: []api.RouteReleaseReviewRow{{Method: "GET", Path: "/checkout", Verdict: verdict}},
	}
	exact := api.RouteReleaseVerdictEvidence{
		AppID: app.ID, Scope: api.DefaultEnvScope, Method: "GET", Path: "/checkout", From: from, Until: until,
		Comparison: api.RouteReleaseComparison{BaselineDeployment: baseline.ID, CandidateDeployment: candidate.ID, Verdict: &verdict},
	}
	digest := strings.Repeat("a", 64)
	if _, err := store.SaveRouteReleaseReviewSnapshot(ctx, acct.ID, digest, review, true, overlap); err != nil {
		t.Fatalf("save review with current measurements: %v", err)
	}
	if _, err := store.SaveRouteReleaseVerdictSnapshot(ctx, acct.ID, digest, exact, true, traffic); err != nil {
		t.Fatalf("save verdict with current measurements: %v", err)
	}
	// Retention can remove a complete minute without recording a coverage gap.
	productionMonitorExec(t, pool, `DELETE FROM request_telemetry WHERE app_id=$1 AND admitted_minute=$2`, app.ID, from)
	for _, key := range []string{digest, strings.Repeat("b", 64)} {
		if _, err := store.SaveRouteReleaseReviewSnapshot(ctx, acct.ID, key, review, true, overlap); !errors.Is(err, state.ErrRouteReleaseMeasurementsChanged) {
			t.Fatalf("gated review accepted old overlap measurements for %s: %v", key, err)
		}
		if _, err := store.SaveRouteReleaseVerdictSnapshot(ctx, acct.ID, key, exact, true, traffic); !errors.Is(err, state.ErrRouteReleaseMeasurementsChanged) {
			t.Fatalf("gated verdict accepted old per-release measurements for %s: %v", key, err)
		}
	}
}

func TestRouteReleaseOverlapMatchesMinuteTrafficPG(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	acct, app, baseline, candidate := checkedRollbackFixture(t, store, false)
	from := time.Now().UTC().Truncate(time.Minute).Add(-10 * time.Minute)
	until := from.Add(2 * time.Minute)
	productionMonitorExec(t, pool, "UPDATE deployments SET created_at=$3 WHERE id IN ($1,$2)", baseline.ID, candidate.ID, from)
	for i, path := range []string{"/same", "/worse", "/sparse-minute"} {
		for _, sample := range []struct {
			deployment string
			minute     int
			requests   [3]int
			errors     [3]int
		}{
			{baseline.ID, 0, [3]int{900, 900, 100}, [3]int{0, 90, 0}},
			{candidate.ID, 0, [3]int{100, 100, 1}, [3]int{0, 12, 1}},
			{baseline.ID, 1, [3]int{500, 500, 500}, [3]int{50, 0, 0}},
			{candidate.ID, 1, [3]int{500, 500, 500}, [3]int{50, 10, 0}},
		} {
			at := from.Add(time.Duration(sample.minute) * time.Minute)
			productionMonitorExec(t, pool, `INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at,admitted_minute,count)
				SELECT $1,$2,$3,$4,'GET',status,latency,$5,$5,requests
				FROM (VALUES (200,20,$6::int),(500,300,$7::int)) AS sample(status,latency,requests)
				WHERE requests>0`,
				acct.ID, app.ID, sample.deployment, path, at, sample.requests[i]-sample.errors[i], sample.errors[i])
		}
	}
	rows, err := store.ReadRouteReleaseOverlap(ctx, sqlc.ReadRouteReleaseOverlapParams{
		AccountID: state.NewPgtypeUUID(uuid.MustParse(acct.ID)), AppID: state.NewPgtypeUUID(uuid.MustParse(app.ID)),
		BaselineID: state.NewPgtypeUUID(uuid.MustParse(baseline.ID)), CandidateID: state.NewPgtypeUUID(uuid.MustParse(candidate.ID)),
		WindowFrom: state.NewPgtypeTime(from), WindowUntil: state.NewPgtypeTime(until),
		CompletionUntil: state.NewPgtypeTime(until.Add(api.CustomerRequestEnvelopeTimeout)),
		Methods:         []string{"GET", "GET", "GET"}, Paths: []string{"/same", "/worse", "/sparse-minute"},
	})
	if err != nil || len(rows) != 6 {
		t.Fatalf("overlap rows = %+v (%v)", rows, err)
	}
	for _, row := range rows {
		requests, supported, rate, p95 := int64(1400), int64(1000), 5.0, int32(20)
		if row.RouteOrdinal == 3 {
			requests, supported, rate = 600, 550, 0
		}
		if row.DeploymentID == candidate.ID {
			requests, supported = 600, 200
			if row.RouteOrdinal == 2 {
				rate, p95 = 7, 300
			}
			if row.RouteOrdinal == 3 {
				requests, supported, rate, p95 = 501, 10, 9.173478655767, 300
			}
		}
		if row.Requests != requests || row.WeightedSampleRequests != supported || row.ServerErrorRatePct != rate || row.P95Ms != p95 || row.SharedMinutes != 2 {
			t.Errorf("overlap row = %+v, want %d requests, %d with weighted support, %.2f%% 5xx and p95 %dms", row, requests, supported, rate, p95)
		}
	}
	params := sqlc.ReadRouteReleaseWindowParams{
		AccountID: state.NewPgtypeUUID(uuid.MustParse(acct.ID)), AppID: state.NewPgtypeUUID(uuid.MustParse(app.ID)),
		CandidateID: state.NewPgtypeUUID(uuid.MustParse(candidate.ID)), Scope: api.DefaultEnvScope,
		WindowFrom: state.NewPgtypeTime(from), WindowUntil: state.NewPgtypeTime(until),
		CompletionUntil: state.NewPgtypeTime(until.Add(api.CustomerRequestEnvelopeTimeout)),
	}
	bases, err := store.ReadRouteReleaseWindow(ctx, params)
	if err != nil || len(bases) != 1 || bases[0].BaselineID != baseline.ID || bases[0].SharedMinutes != 2 ||
		!bases[0].WindowFrom.Time.Equal(from) || !bases[0].WindowUntil.Time.Equal(until) {
		t.Fatalf("serving baseline = %+v (%v), want %s sharing both minutes", bases, err, baseline.ID)
	}
	older, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: baseline.Kind, ImageDigest: baseline.ImageDigest, Scope: api.DefaultEnvScope})
	if err != nil {
		t.Fatal(err)
	}
	productionMonitorExec(t, pool, "UPDATE deployments SET created_at=$2 WHERE id=$1", older.ID, from.Add(-time.Hour))
	productionMonitorExec(t, pool, `INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at,count)
		VALUES($1,$2,$3,'/same','GET',200,120000,$4,1)`, acct.ID, app.ID, older.ID, from.Add(30*time.Second))
	bases, err = store.ReadRouteReleaseWindow(ctx, params)
	if err != nil || len(bases) != 1 || bases[0].BaselineID != baseline.ID || bases[0].SharedMinutes != 2 {
		t.Fatalf("completion without an admission minute interfered with baseline lookup: %+v (%v)", bases, err)
	}
	productionMonitorExec(t, pool, `INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at,admitted_minute,count)
		SELECT account_id,app_id,$2,route,method,status,latency_ms,received_at,admitted_minute,count
		FROM request_telemetry WHERE app_id=$1 AND deployment_id=$3`, app.ID, older.ID, baseline.ID)
	bases, err = store.ReadRouteReleaseWindow(ctx, params)
	if err != nil || len(bases) != 2 {
		t.Fatalf("unrestricted baseline lookup did not see both deployments: %+v (%v)", bases, err)
	}

	productionMonitorExec(t, pool, "UPDATE deployments SET status='superseded' WHERE id=$1", baseline.ID)
	if err := store.ClearDeployment(ctx, baseline.ID, "test"); err != nil {
		t.Fatal(err)
	}
	bases, err = store.ReadRouteReleaseWindow(ctx, params)
	if err != nil || len(bases) != 2 {
		t.Fatalf("clearing an overlapping release should preserve baseline ambiguity: %+v (%v)", bases, err)
	}
	releasesParams := sqlc.ListRouteTrafficReleasesParams{
		AccountID: params.AccountID, AppID: params.AppID, Scope: params.Scope, WindowUntil: params.WindowUntil,
		CandidateID: params.CandidateID,
	}
	releases, err := store.ListRouteTrafficReleases(ctx, releasesParams)
	if err != nil || slices.ContainsFunc(releases, func(row sqlc.ListRouteTrafficReleasesRow) bool { return row.ID == baseline.ID }) {
		t.Fatalf("ordinary release history included the cleared baseline: %+v (%v)", releases, err)
	}
	params.BaselineID = state.NewPgtypeUUID(uuid.MustParse(baseline.ID))
	releasesParams.BaselineID = params.BaselineID
	releases, err = store.ListRouteTrafficReleases(ctx, releasesParams)
	if err != nil || len(releases) != 2 || !slices.ContainsFunc(releases, func(row sqlc.ListRouteTrafficReleasesRow) bool { return row.ID == baseline.ID }) {
		t.Fatalf("explicit release history lost the cleared baseline: %+v (%v)", releases, err)
	}
	bases, err = store.ReadRouteReleaseWindow(ctx, params)
	if err != nil || len(bases) != 1 || bases[0].BaselineID != baseline.ID {
		t.Fatalf("project baseline lookup returned other deployments: %+v (%v)", bases, err)
	}

	productionMonitorExec(t, pool, "DELETE FROM request_telemetry WHERE app_id=$1 AND deployment_id=$2", app.ID, baseline.ID)
	bases, err = store.ReadRouteReleaseWindow(ctx, params)
	if err != nil || len(bases) != 0 {
		t.Fatalf("missing project baseline substituted another deployment: %+v (%v)", bases, err)
	}
	productionMonitorExec(t, pool, `UPDATE request_telemetry SET admitted_minute=NULL WHERE app_id=$1 AND deployment_id=$2`, app.ID, candidate.ID)
	params.BaselineID = pgtype.UUID{}
	bases, err = store.ReadRouteReleaseWindow(ctx, params)
	if err != nil || len(bases) != 0 {
		t.Fatalf("candidate completions without admission minutes established overlap: %+v (%v)", bases, err)
	}
}

func TestRouteReleaseOverlapIncludesLateCompletionsPG(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	acct, app, baseline, candidate := checkedRollbackFixture(t, store, false)
	from := time.Now().UTC().Truncate(time.Minute).Add(-time.Hour)
	until := from.Add(2 * time.Minute)
	productionMonitorExec(t, pool, "UPDATE deployments SET created_at=$3 WHERE id IN ($1,$2)", baseline.ID, candidate.ID, from)
	productionMonitorExec(t, pool, `INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at,admitted_minute,count)
		SELECT $1::uuid,$2::uuid,d.id,'/checkout','GET',200,20,at,at,200
		FROM (VALUES ($3::uuid),($4::uuid)) d(id)
		CROSS JOIN generate_series($5::timestamptz,$6::timestamptz - interval '1 minute',interval '1 minute') a(at)
		UNION ALL SELECT $1::uuid,$2::uuid,$4::uuid,'/checkout','GET',500,20000,$6::timestamptz + interval '10 seconds',$6::timestamptz - interval '1 minute',100`,
		acct.ID, app.ID, baseline.ID, candidate.ID, from, until)
	params := sqlc.ReadRouteReleaseOverlapParams{
		AccountID: state.NewPgtypeUUID(uuid.MustParse(acct.ID)), AppID: state.NewPgtypeUUID(uuid.MustParse(app.ID)),
		BaselineID: state.NewPgtypeUUID(uuid.MustParse(baseline.ID)), CandidateID: state.NewPgtypeUUID(uuid.MustParse(candidate.ID)),
		WindowFrom: state.NewPgtypeTime(from), WindowUntil: state.NewPgtypeTime(until), CompletionUntil: state.NewPgtypeTime(until.Add(api.CustomerRequestEnvelopeTimeout)),
		Methods: []string{"GET"}, Paths: []string{"/checkout"},
	}
	rows, err := store.ReadRouteReleaseOverlap(ctx, params)
	if err != nil || len(rows) != 2 {
		t.Fatalf("overlap rows = %+v (%v)", rows, err)
	}
	for _, row := range rows {
		if row.DeploymentID == candidate.ID && (row.Requests != 500 || row.ServerErrorRatePct <= 10 || row.P95Ms != 20000 || row.AdmissionUnknown) {
			t.Fatalf("late canary failures were lost: %+v", row)
		}
	}
	productionMonitorExec(t, pool, "UPDATE request_telemetry SET long_lived=true WHERE app_id=$1 AND status=500", app.ID)
	rows, err = store.ReadRouteReleaseOverlap(ctx, params)
	if err != nil || len(rows) != 2 {
		t.Fatalf("stream outcomes removed the shared route: %+v (%v)", rows, err)
	}
	for _, row := range rows {
		if row.LatencyRequests != 400 || row.P95Ms != 20 || row.LatencySharedMinutes != 2 ||
			row.DeploymentID == candidate.ID && (row.Requests != 500 || row.ServerErrorRatePct <= 10) {
			t.Fatalf("stream failures should count only toward reliability: %+v", row)
		}
	}
	traffic, err := store.ReadRouteTraffic(ctx, sqlc.ReadRouteTrafficParams{
		AccountID: params.AccountID, AppID: params.AppID, DeploymentID: params.CandidateID, Scope: "default",
		WindowFrom: params.WindowFrom, WindowUntil: params.WindowUntil, CohortCompletedUntil: params.CompletionUntil,
		Method: "GET", Path: "/checkout",
	})
	if err != nil || traffic.Requests != 500 || traffic.LatencyRequests != 400 ||
		traffic.ErrorRequests != 100 || traffic.P95Ms != 20 || traffic.AdmissionUnknown || traffic.AmbiguousScope {
		t.Fatalf("unexpected release traffic with session outcomes: %+v (%v)", traffic, err)
	}
	productionMonitorExec(t, pool, "UPDATE request_telemetry SET long_lived=true WHERE app_id=$1 AND deployment_id=$2 AND admitted_minute=$3",
		app.ID, candidate.ID, from)
	rows, err = store.ReadRouteReleaseOverlap(ctx, params)
	if err != nil || len(rows) != 2 {
		t.Fatalf("a streams-only minute removed the comparison: %+v (%v)", rows, err)
	}
	for _, row := range rows {
		if row.LatencyRequests != 200 || row.WeightedLatencySampleRequests != 200 || row.LatencySharedMinutes != 1 || row.SharedMinutes != 2 {
			t.Fatalf("latency should use only minutes with latency samples on both deployments: %+v", row)
		}
	}
	productionMonitorExec(t, pool, "UPDATE request_telemetry SET long_lived=false WHERE app_id=$1", app.ID)
	productionMonitorExec(t, pool, `UPDATE request_telemetry SET admitted_minute=NULL WHERE app_id=$1 AND status=500`, app.ID)
	rows, err = store.ReadRouteReleaseOverlap(ctx, params)
	if err != nil || len(rows) != 2 || !rows[0].AdmissionUnknown || !rows[1].AdmissionUnknown {
		t.Fatalf("legacy traffic in the completion tail must make admission timing unknown: %+v (%v)", rows, err)
	}
	productionMonitorExec(t, pool, `UPDATE request_telemetry SET deployment_id=$2 WHERE app_id=$1 AND status=500`, app.ID, uuid.Nil.String())
	rows, err = store.ReadRouteReleaseOverlap(ctx, params)
	if err != nil || len(rows) != 2 || !rows[0].AdmissionUnknown || !rows[1].AdmissionUnknown {
		t.Fatalf("a late row with neither timestamp nor deployment must also make admission timing unknown: %+v (%v)", rows, err)
	}
	productionMonitorExec(t, pool, `UPDATE request_telemetry SET admitted_minute=$2 WHERE app_id=$1 AND status=500`, app.ID, from)
	rows, err = store.ReadRouteReleaseOverlap(ctx, params)
	if err != nil || len(rows) != 2 || !rows[0].Unattributed || !rows[1].Unattributed || rows[0].AdmissionUnknown || rows[1].AdmissionUnknown {
		t.Fatalf("a late row with a known admission and unknown deployment must make attribution incomplete: %+v (%v)", rows, err)
	}
	for _, sample := range []struct {
		label  string
		status int
	}{
		{label: "__route_other__", status: 500},
		{label: "GET __route_other__", status: 200},
	} {
		productionMonitorExec(t, pool, `UPDATE request_telemetry SET deployment_id=$2,route=$3,status=$4 WHERE app_id=$1 AND latency_ms=20000`,
			app.ID, candidate.ID, sample.label, sample.status)
		rows, err = store.ReadRouteReleaseOverlap(ctx, params)
		if err != nil || len(rows) != 2 || !rows[0].RouteUnknown || !rows[1].RouteUnknown || rows[0].Requests != 400 || rows[1].Requests != 400 {
			t.Fatalf("unclassified status %d must invalidate the route comparison without joining either release's samples: %+v (%v)", sample.status, rows, err)
		}
	}

	productionMonitorExec(t, pool, `UPDATE request_telemetry SET long_lived=true WHERE app_id=$1 AND latency_ms=20000`, app.ID)
	rows, err = store.ReadRouteReleaseOverlap(ctx, params)
	if err != nil || len(rows) != 2 || !rows[0].RouteUnknown || !rows[1].RouteUnknown ||
		rows[0].LatencyRouteUnknown || rows[1].LatencyRouteUnknown || rows[0].LatencySharedMinutes != 2 {
		t.Fatalf("session-only fallback affected latency coverage: %+v (%v)", rows, err)
	}
	productionMonitorExec(t, pool, `UPDATE request_telemetry SET long_lived=false WHERE app_id=$1 AND latency_ms=20000`, app.ID)

	// The fallback moved to a minute with no eligible traffic on the other
	// release. A named request on that release makes the minute ambiguous again.
	productionMonitorExec(t, pool, `UPDATE request_telemetry SET admitted_minute=$2,status=404 WHERE app_id=$1 AND latency_ms=20000`, app.ID, until)
	params.WindowUntil = state.NewPgtypeTime(until.Add(time.Minute))
	params.CompletionUntil = state.NewPgtypeTime(params.WindowUntil.Time.Add(api.CustomerRequestEnvelopeTimeout))
	rows, err = store.ReadRouteReleaseOverlap(ctx, params)
	if err != nil || len(rows) != 2 || rows[0].RouteUnknown || rows[1].RouteUnknown {
		t.Fatalf("fallback traffic without a possible shared minute invalidated the comparison: %+v (%v)", rows, err)
	}
	productionMonitorExec(t, pool, `INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at,admitted_minute,count,long_lived)
		VALUES($1,$2,$3,'GET __route_other__','GET',200,20,$4,$4,1,true)`, acct.ID, app.ID, baseline.ID, until)
	rows, err = store.ReadRouteReleaseOverlap(ctx, params)
	if err != nil || len(rows) != 2 || !rows[0].RouteUnknown || !rows[1].RouteUnknown ||
		rows[0].LatencyRouteUnknown || rows[1].LatencyRouteUnknown {
		t.Fatalf("unclassified traffic on both releases should invalidate only the signal with samples on both: %+v (%v)", rows, err)
	}
	productionMonitorExec(t, pool, `DELETE FROM request_telemetry WHERE app_id=$1 AND deployment_id=$2 AND admitted_minute=$3 AND route='GET __route_other__'`,
		app.ID, baseline.ID, until)
	productionMonitorExec(t, pool, `INSERT INTO request_telemetry(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at,admitted_minute,count)
		VALUES($1,$2,$3,'/checkout','GET',200,20,$4,$4,1)`, acct.ID, app.ID, baseline.ID, until)
	rows, err = store.ReadRouteReleaseOverlap(ctx, params)
	if err != nil || len(rows) != 2 || !rows[0].RouteUnknown || !rows[1].RouteUnknown || rows[0].SharedMinutes != 2 || rows[1].SharedMinutes != 2 {
		t.Fatalf("fallback traffic that could add a shared minute failed to invalidate the comparison: %+v (%v)", rows, err)
	}

	productionMonitorExec(t, pool, `UPDATE request_telemetry SET route='/checkout',deployment_id=$2,status=500 WHERE app_id=$1 AND latency_ms=20000`,
		app.ID, uuid.Nil.String())
	rows, err = store.ReadRouteReleaseOverlap(ctx, params)
	if err != nil || len(rows) != 2 || !rows[0].Unattributed || !rows[1].Unattributed || rows[0].RouteUnknown || rows[1].RouteUnknown {
		t.Fatalf("named failures missing a deployment in a potentially shared minute must invalidate attribution: %+v (%v)", rows, err)
	}
	productionMonitorExec(t, pool, `DELETE FROM request_telemetry WHERE app_id=$1 AND deployment_id=$2 AND admitted_minute=$3`, app.ID, baseline.ID, until)
	productionMonitorExec(t, pool, `UPDATE request_telemetry SET count=1 WHERE app_id=$1 AND latency_ms=20000`, app.ID)
	rows, err = store.ReadRouteReleaseOverlap(ctx, params)
	if err != nil || len(rows) != 2 || rows[0].Unattributed || rows[1].Unattributed {
		t.Fatalf("one unidentified request with no counterpart cannot create a shared minute: %+v (%v)", rows, err)
	}
	productionMonitorExec(t, pool, `UPDATE request_telemetry SET count=2 WHERE app_id=$1 AND latency_ms=20000`, app.ID)
	rows, err = store.ReadRouteReleaseOverlap(ctx, params)
	if err != nil || len(rows) != 2 || !rows[0].Unattributed || !rows[1].Unattributed {
		t.Fatalf("multiple unidentified requests could include both releases in an additional minute: %+v (%v)", rows, err)
	}
}

func TestScopedTelemetryPGLegacyEnvironmentAttribution(t *testing.T) {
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
	if err != nil || !slices.Equal(routes, []string{"GET /stage"}) {
		t.Fatalf("scoped inventory should contain only the named staging route: %v %v", routes, err)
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
	if err != nil || traffic.AmbiguousScope || !traffic.RouteUnknown || traffic.Requests != 2 || traffic.ErrorRequests != 0 || traffic.P95Ms != 1 {
		t.Fatalf("current stage route metrics: %+v, %v", traffic, err)
	}
	markers, err := s.ListRouteTrafficReleases(ctx, sqlc.ListRouteTrafficReleasesParams{
		AccountID: trafficQuery.AccountID, AppID: trafficQuery.AppID, Scope: stage.Slug, EnvironmentID: mustPgUUID(t, stage.ID),
		WindowUntil: trafficQuery.WindowUntil,
	})
	if err != nil || len(markers) != 1 || markers[0].ID != active.ID {
		t.Fatalf("legacy stage release markers: %+v, %v", markers, err)
	}

	candidate := sqlc.RouteReleaseCandidateInEnvironmentParams{AppID: trafficQuery.AppID, DeploymentID: mustPgUUID(t, active.ID),
		EnvironmentID: mustPgUUID(t, stage.ID), Scope: stage.Slug}
	if eligible, err := s.RouteReleaseCandidateInEnvironment(ctx, candidate); err != nil || !eligible {
		t.Fatalf("legacy staging candidate was listed but cannot be reviewed: %t %v", eligible, err)
	}
	candidate.DeploymentID = mustPgUUID(t, retired.ID)
	if eligible, err := s.RouteReleaseCandidateInEnvironment(ctx, candidate); err != nil || eligible {
		t.Fatalf("retired staging candidate was accepted in the replacement environment: %t %v", eligible, err)
	}
	candidate.DeploymentID = mustPgUUID(t, active.ID)
	candidate.EnvironmentID = mustPgUUID(t, retiredStage.ID)
	if eligible, err := s.RouteReleaseCandidateInEnvironment(ctx, candidate); err != nil || eligible {
		t.Fatalf("current staging candidate was accepted under the retired environment ID: %t %v", eligible, err)
	}

	peer := createDeployment(stage.Slug)
	admitted := time.Now().UTC().Add(time.Minute).Truncate(time.Minute)
	for _, deployment := range []state.Deployment{active, peer, retired} {
		productionMonitorExec(t, pool, `INSERT INTO request_telemetry
			(account_id,app_id,deployment_id,route,method,status,latency_ms,received_at,admitted_minute)
			VALUES($1,$2,$3,'GET /cohort','GET',200,10,$4,$5)`, acct.ID, scopedApp.ID, deployment.ID, admitted.Add(time.Second), admitted)
	}
	windowParams := sqlc.ReadRouteReleaseWindowParams{
		AccountID: trafficQuery.AccountID, AppID: trafficQuery.AppID, CandidateID: mustPgUUID(t, active.ID),
		Scope: stage.Slug, EnvironmentID: stage.ID, WindowFrom: state.NewPgtypeTime(admitted),
		WindowUntil: state.NewPgtypeTime(admitted.Add(time.Minute)), CompletionUntil: state.NewPgtypeTime(admitted.Add(time.Minute)),
	}
	shared, err := s.ReadRouteReleaseWindow(ctx, windowParams)
	if err != nil || len(shared) != 1 || shared[0].BaselineID != peer.ID || shared[0].SharedMinutes != 1 {
		t.Fatalf("named comparison did not use the same environment attribution for both releases: %+v, %v", shared, err)
	}
	windowParams.CandidateID = mustPgUUID(t, retired.ID)
	if shared, err := s.ReadRouteReleaseWindow(ctx, windowParams); err != nil || len(shared) != 0 {
		t.Fatalf("retired candidate contributed shared minutes in the replacement environment: %+v, %v", shared, err)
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
