package state_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cursor"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/routehealth"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func TestPgRouteReleaseMarkersKeepActiveProjectGraph(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	account, err := store.CreateAccount(ctx, "graph-release-marker@example.com", api.PlanPro)
	check(err)
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "graph-release-marker"})
	check(err)
	env, err := store.ProjectEnvironmentBySlug(ctx, account.ID, project.ID, "production")
	check(err)
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: project.ID, Slug: "graph-release-marker",
		Status: state.AppActive, Manifest: state.AppManifest{RevisionPinTTLSeconds: 3600}})
	check(err)
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage,
		Scope: env.Slug, ImageDigest: "sha256:graph", TrafficPercentExplicit: true})
	check(err)
	check(store.SetDeploymentRootfs(ctx, dep.ID, "/test/rootfs", "test/"+dep.ID, 4096))
	check(store.MarkDeploymentLiveDark(ctx, dep.ID))
	_, err = store.PublishProjectReleaseSet(ctx, account.ID, project.ID, env.Slug, 1800,
		[]state.ProjectReleaseMember{{AppID: app.ID, DeploymentID: dep.ID}})
	check(err)
	events, err := store.ListProjectReleaseActivationEvents(ctx, account.ID, project.ID, env.Slug, cursor.Key{}, 1)
	check(err)
	if len(events) != 1 {
		t.Fatalf("activation = %+v", events)
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO deployments (app_id, revision, image_digest, status, traffic_percent, traffic_percent_explicit, rollout_state, created_at)
		SELECT $1, n, 'sha256:dark', 'live', 0, true, 'complete', $2 FROM generate_series(2, 52) n`, app.ID, events[0].RecordedAt.Add(time.Second))
	check(err)
	rows, err := store.ListRouteTrafficReleases(ctx, sqlc.ListRouteTrafficReleasesParams{
		AccountID: mustPgUUID(t, account.ID), AppID: mustPgUUID(t, app.ID), EnvironmentID: mustPgUUID(t, env.ID),
		Scope: env.Slug, WindowUntil: state.NewPgtypeTime(events[0].RecordedAt.Add(time.Minute)),
	})
	check(err)
	if len(rows) != 51 || rows[0].ID != dep.ID || rows[0].MarkerKind != "promoted" || !rows[0].MarkerAt.Time.Equal(events[0].RecordedAt) {
		t.Fatalf("first route release among %d results = %+v", len(rows), rows[:min(1, len(rows))])
	}
	accountID, appID, deploymentID := mustPgUUID(t, account.ID), mustPgUUID(t, app.ID), mustPgUUID(t, dep.ID)
	receivedAt := events[0].RecordedAt.Add(time.Second)
	check(sqlc.New().InsertRequestTelemetry(ctx, pool, sqlc.InsertRequestTelemetryParams{
		AccountID: accountID, AppID: appID, DeploymentID: deploymentID, Route: "GET /checkout", Method: "GET",
		Status: 200, Count: 12, LatencyMs: 10, ReceivedAt: state.NewPgtypeTime(receivedAt),
		UaFamily: "__unknown__", ReferrerHost: "__none__", Country: "__unknown__", GuestRuntime: "__unknown__", GuestOutcome: "missing", FlagEvidenceJson: "[]",
	}))
	args := sqlc.ReadRouteTrafficParams{
		AccountID: accountID, AppID: appID, DeploymentID: deploymentID, Scope: env.Slug, EnvironmentID: env.ID,
		Method: "GET", Path: "/checkout", WindowFrom: state.NewPgtypeTime(events[0].RecordedAt),
		WindowUntil: state.NewPgtypeTime(receivedAt.Add(time.Minute)),
	}
	traffic, err := store.ReadRouteTraffic(ctx, args)
	check(err)
	if traffic.AmbiguousScope || traffic.Requests != 12 {
		t.Fatalf("legacy graph telemetry = %+v", traffic)
	}
	args.EnvironmentID = uuid.NewString()
	traffic, err = store.ReadRouteTraffic(ctx, args)
	check(err)
	if !traffic.AmbiguousScope || traffic.Requests != 0 {
		t.Fatalf("graph telemetry for a different environment = %+v", traffic)
	}
	// The production environment spans both deployment lanes across a cutover.
	// An explicitly requested default scope still reads just the legacy lane.
	legacyRequestAt := events[0].RecordedAt.Add(-time.Second)
	_, err = pool.Exec(ctx, `
		WITH legacy AS (
			INSERT INTO deployments (app_id, revision, image_digest, status, traffic_percent, traffic_percent_explicit, rollout_state, created_at)
			VALUES ($2, 53, 'sha256:legacy', 'superseded', 0, true, 'complete', $3::timestamptz - interval '1 minute')
			RETURNING id
		)
		INSERT INTO request_telemetry (account_id, app_id, deployment_id, route, method, status, latency_ms, count, received_at)
		SELECT $1, $2, id, 'GET /checkout', 'GET', 200, 10, 37, $3 FROM legacy`, accountID, appID, legacyRequestAt)
	check(err)
	args.EnvironmentID = env.ID
	args.DeploymentID = pgtype.UUID{}
	args.WindowFrom = state.NewPgtypeTime(legacyRequestAt.Add(-time.Second))
	throughCutover := args.WindowUntil
	args.WindowUntil = state.NewPgtypeTime(events[0].RecordedAt)
	traffic, err = store.ReadRouteTraffic(ctx, args)
	check(err)
	if traffic.AmbiguousScope || traffic.Requests != 37 {
		t.Fatalf("legacy window for the production environment = %+v", traffic)
	}
	args.WindowUntil = throughCutover
	traffic, err = store.ReadRouteTraffic(ctx, args)
	check(err)
	if traffic.AmbiguousScope || traffic.Requests != 49 {
		t.Fatalf("production window across the cutover = %+v", traffic)
	}
	args.Scope, args.EnvironmentID = api.DefaultEnvScope, ""
	traffic, err = store.ReadRouteTraffic(ctx, args)
	check(err)
	if traffic.AmbiguousScope || traffic.Requests != 37 {
		t.Fatalf("explicit default lane = %+v", traffic)
	}
}

func TestPgRouteReleaseMarkersSurviveRepromotion(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	account, app, recorded, legacy := healthFixture(t, store)
	start := time.Now().UTC().Truncate(time.Minute).Add(-time.Hour)
	created, firstTraffic := start.Add(-time.Minute), start
	until, repromoted := start.Add(15*time.Minute), start.Add(30*time.Minute)
	if _, err := pool.Exec(ctx, `
		UPDATE deployments
		SET created_at=$1, rollout_started_at=NULL, promoted_at=$2
		WHERE id IN ($3, $4)`, created, firstTraffic, recorded.ID, legacy.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO deployment_first_traffic (deployment_id, recorded_at, serving_before, entered_at_full_traffic)
		VALUES ($1, $2, '[]'::jsonb, true)
		ON CONFLICT (deployment_id) DO UPDATE
		SET recorded_at=excluded.recorded_at, entered_at_full_traffic=true`, recorded.ID, firstTraffic); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "DELETE FROM deployment_first_traffic WHERE deployment_id=$1", legacy.ID); err != nil {
		t.Fatal(err)
	}
	args := sqlc.ListRouteTrafficReleasesParams{
		AccountID: mustPgUUID(t, account.ID), AppID: mustPgUUID(t, app.ID),
		Scope: api.DefaultEnvScope, WindowUntil: state.NewPgtypeTime(until),
	}
	readMarkers := func() []sqlc.ListRouteTrafficReleasesRow {
		t.Helper()
		rows, err := store.ListRouteTrafficReleases(ctx, args)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	checkMarker := func(rows []sqlc.ListRouteTrafficReleasesRow, id, kind string, at time.Time) {
		t.Helper()
		index := slices.IndexFunc(rows, func(row sqlc.ListRouteTrafficReleasesRow) bool { return row.ID == id })
		if index < 0 {
			t.Fatalf("release %s missing from historical window: %+v", id, rows)
		}
		row := rows[index]
		if row.MarkerKind != kind || !row.MarkerAt.Time.Equal(at) {
			t.Fatalf("release %s marker = %s at %s, want %s at %s", id, row.MarkerKind, row.MarkerAt.Time, kind, at)
		}
	}
	before := readMarkers()
	checkMarker(before, recorded.ID, "promoted", firstTraffic)
	checkMarker(before, legacy.ID, "promoted", firstTraffic)
	if _, err := pool.Exec(ctx, `
		UPDATE deployments
		SET status='superseded', traffic_percent=0, promoted_at=$1
		WHERE id IN ($2, $3)`, repromoted, recorded.ID, legacy.ID); err != nil {
		t.Fatal(err)
	}
	after := readMarkers()
	checkMarker(after, recorded.ID, "promoted", firstTraffic)
	checkMarker(after, legacy.ID, "created", created)

	if _, err := pool.Exec(ctx, `UPDATE deployments
		SET status='failed', traffic_percent=0, rollout_state='aborted',
		    rollout_aborted_at=clock_timestamp(), stage_state='{}',
		    promoted_at=NULL, rollout_started_at=NULL
		WHERE id=$1`, recorded.ID); err != nil {
		t.Fatal(err)
	}
	checkMarker(readMarkers(), recorded.ID, "promoted", firstTraffic)
	args.BaselineID = mustPgUUID(t, recorded.ID)
	args.CandidateID = mustPgUUID(t, legacy.ID)
	checkMarker(readMarkers(), recorded.ID, "promoted", firstTraffic)
}

func TestPgRouteReleaseOverlapSurvivesRollbackPreparation(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	account, app, baseline, candidate := healthFixture(t, store)
	from := time.Now().UTC().Truncate(time.Minute).Add(-10 * time.Minute)
	until := from.Add(6 * time.Minute)
	if _, err := pool.Exec(ctx, `
		UPDATE deployments SET created_at=$1, rollout_started_at=$1
		WHERE id IN ($2, $3)`, from.Add(-time.Minute), baseline.ID, candidate.ID); err != nil {
		t.Fatal(err)
	}
	q := sqlc.New()
	args := sqlc.ReadRouteReleaseOverlapParams{
		AccountID: mustPgUUID(t, account.ID), AppID: mustPgUUID(t, app.ID),
		BaselineID: mustPgUUID(t, baseline.ID), CandidateID: mustPgUUID(t, candidate.ID),
		Scope: api.DefaultEnvScope, Methods: []string{"GET"}, Paths: []string{"/checkout"},
		WindowFrom: state.NewPgtypeTime(from), WindowUntil: state.NewPgtypeTime(until),
		CompletionUntil: state.NewPgtypeTime(until.Add(api.CustomerRequestEnvelopeTimeout)),
	}
	for at := from; at.Before(until); at = at.Add(time.Minute) {
		for _, deployment := range []pgtype.UUID{args.BaselineID, args.CandidateID} {
			if err := q.InsertRequestTelemetry(ctx, pool, sqlc.InsertRequestTelemetryParams{
				AccountID: args.AccountID, AppID: args.AppID, DeploymentID: deployment,
				Route: "GET /checkout", Method: "GET", Status: 200, Count: 100, LatencyMs: 100,
				ReceivedAt: state.NewPgtypeTime(at.Add(time.Second)), AdmittedMinute: state.NewPgtypeTime(at),
				UaFamily: "__unknown__", ReferrerHost: "__none__",
				Country: "__unknown__", GuestRuntime: "__unknown__", GuestOutcome: "missing", FlagEvidenceJson: "[]",
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	assertOverlap := func(unattributed bool) {
		t.Helper()
		rows, err := store.ReadRouteReleaseOverlap(ctx, args)
		if err != nil || len(rows) != 2 {
			t.Fatalf("overlap = %+v, %v, want both deployments", rows, err)
		}
		for _, row := range rows {
			if row.SharedMinutes != 6 || row.Requests != 600 || row.Unattributed != unattributed {
				t.Fatalf("overlap = %+v, want six shared minutes with 600 requests each and unattributed=%t", row, unattributed)
			}
		}
	}
	assertOverlap(false)
	if _, err := pool.Exec(ctx, `UPDATE deployments SET rollout_started_at=clock_timestamp() WHERE id=$1`, baseline.ID); err != nil {
		t.Fatal(err)
	}
	assertOverlap(false)
	other, err := store.CreateDeployment(ctx, state.Deployment{Kind: state.DeploymentKindImage, Status: state.DeployPending,
		AppID: app.ID, Scope: api.DefaultEnvScope, ImageDigest: "sha256:other"})
	if err != nil {
		t.Fatal(err)
	}
	insertOther := func(deploymentID string, admittedAt time.Time) {
		t.Helper()
		_, err := pool.Exec(ctx, `INSERT INTO request_telemetry
			(account_id,app_id,deployment_id,route,method,status,latency_ms,count,received_at,admitted_minute)
			VALUES($1,$2,$3,'GET /checkout','GET',503,900,250,$4,$5)`,
			account.ID, app.ID, deploymentID, admittedAt.Add(time.Second), admittedAt)
		if err != nil {
			t.Fatal(err)
		}
	}
	insertOther(other.ID, from)
	insertOther(uuid.Nil.String(), until)
	assertOverlap(false)
	insertOther(uuid.Nil.String(), from)
	assertOverlap(true)
}

func TestPgRouteInvestigationExactWindowsWeightedExamplesAndCustomerScope(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	s := state.NewPgStore(pool)
	a, app, stable, candidate := healthFixture(t, s)
	zero := int64(0)
	_, err := s.SetRouteHealthGate(t.Context(), a.ID, app.ID, api.SetRouteHealthGateRequest{Mode: "enforce", ExpectedRevision: &zero, Routes: []api.RouteHealthRoute{{Method: "POST", Path: "/checkout", WatchStatuses: []int{403, 422}, CheckLatency: true}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), "UPDATE route_health_gates SET updated_at=clock_timestamp()-interval '1 hour' WHERE app_id=$1", app.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), "UPDATE deployments SET canary_step_started_at=clock_timestamp()-interval '1 hour',rollout_state='rolling_out' WHERE id=$1", candidate.ID); err != nil {
		t.Fatal(err)
	}
	tenant, _, err := s.CreatePlatformTenant(t.Context(), a.ID, "historical", "Historical", 30)
	if err != nil {
		t.Fatal(err)
	}
	current, _, err := s.CreatePlatformTenant(t.Context(), a.ID, "current", "Current", 30)
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.CreateAPIConsumer(t.Context(), a.ID, app.ID, "consumer", "Consumer")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.LinkPlatformTenantConsumer(t.Context(), a.ID, current.ID, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RevokeAPIConsumer(t.Context(), a.ID, c.ID); err != nil {
		t.Fatal(err)
	}
	windows := routehealth.Windows(time.Now())
	q := &sqlc.Queries{}
	insert := func(dep, tenantID, consumerID, method, path string, status, count int32, at time.Time, trace string) {
		t.Helper()
		p := sqlc.InsertRequestTelemetryParams{AccountID: mustPgUUID(t, a.ID), AppID: mustPgUUID(t, app.ID), DeploymentID: mustPgUUID(t, dep), Route: method + " " + path, Method: method, Status: status, Count: count, LatencyMs: 100, ReceivedAt: state.NewPgtypeTime(at), TraceID: pgtype.Text{String: trace, Valid: trace != ""}, UaFamily: "__unknown__", ReferrerHost: "__none__", Country: "__unknown__", GuestRuntime: "__unknown__", GuestOutcome: "missing", FlagEvidenceJson: "[]"}
		if tenantID != "" {
			p.PlatformTenantID = mustPgUUID(t, tenantID)
		}
		if consumerID != "" {
			p.ConsumerID = mustPgUUID(t, consumerID)
		}
		if err := q.InsertRequestTelemetry(t.Context(), pool, p); err != nil {
			t.Fatal(err)
		}
	}
	for _, w := range windows {
		insert(candidate.ID, tenant.ID, c.ID, "POST", "/checkout", 200, 80, w.Start, "")
		insert(stable.ID, tenant.ID, c.ID, "POST", "/checkout", 200, 99, w.Start, "")
		insert(stable.ID, tenant.ID, c.ID, "POST", "/checkout", 403, 1, w.Start, "")
		for i := 0; i < 4; i++ {
			trace := ""
			if i == 0 {
				trace = "4bf92f3577b34da6a3ce929d0e0e4736"
			}
			insert(candidate.ID, tenant.ID, c.ID, "POST", "/checkout", 403, 5, w.Start.Add(time.Duration(i)*time.Second), trace)
		}
		for _, dep := range []string{candidate.ID, stable.ID} {
			insert(dep, "", "", "POST", "/checkout", 200, 10000, w.Start, "")
			insert(dep, tenant.ID, c.ID, "GET", "/checkout", 403, 999, w.Start, "")
			insert(dep, tenant.ID, c.ID, "POST", "/checkout/123", 403, 999, w.Start, "")
			insert(dep, tenant.ID, c.ID, "POST", "/checkout", 403, 999, windows[1].End, "")
		}
	}
	// Candidate 5xx priority puts the affected 4xx cohort outside the usual cap.
	for i := 0; i < 22; i++ {
		tenant, _, err := s.CreatePlatformTenant(t.Context(), a.ID, fmt.Sprintf("other-%d", i), "Other", 30)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range windows {
			insert(candidate.ID, tenant.ID, "", "POST", "/checkout", 500, 1, w.Start, "")
			insert(stable.ID, tenant.ID, "", "POST", "/checkout", 200, 1, w.Start, "")
		}
	}
	other, err := s.CreateDeployment(t.Context(), state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:other", TrafficPercent: 1, CanaryPreset: "balanced", CanaryTotalSteps: 4, RolloutState: "pending"})
	if err != nil {
		t.Fatal(err)
	}
	insert(other.ID, tenant.ID, c.ID, "POST", "/checkout", 403, 999, windows[0].Start, "")
	capped, err := s.GetRouteHealthReportWithCustomers(t.Context(), a.ID, app.ID, candidate.ID, "tenant", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, cohort := range capped.Customers.Routes[0].Customers {
		if cohort.CustomerID == tenant.ID {
			t.Fatal("fixture did not place target outside cohort cap")
		}
	}
	opts := api.RouteHealthInvestigationOptions{Method: "POST", Path: "/checkout", StatusCode: 403, CustomerID: tenant.ID}
	r, err := s.GetRouteHealthInvestigation(t.Context(), a.ID, app.ID, candidate.ID, opts)
	if err != nil {
		t.Fatal(err)
	}
	if r.Report.Status != "healthy" || r.Status != "regressed" || r.Finding.Status != "healthy" || r.Selection.CustomerGroupBy != "tenant" || r.Report.Customers != nil || r.EvidenceStatus != "observed" {
		t.Fatalf("scope and signal: %+v", r)
	}
	if err := routehealth.ValidateInvestigation(r, opts, app.Slug); err != nil {
		t.Fatal(err)
	}
	for _, w := range r.Windows {
		if w.Candidate.MatchingRequests != 20 || w.Candidate.ObservedRows != 4 || !w.Candidate.ExamplesTruncated || len(w.Candidate.Examples) != 3 || w.Candidate.Examples[0].TraceID == "" || w.Stable.MatchingRequests != 1 || w.Stable.ExamplesTruncated {
			t.Fatalf("weighted bounded examples: %+v", w)
		}
	}
	if r.Finding.Windows[0].Candidate.Requests != 100 || r.Finding.Windows[0].Candidate.P95LatencyMS == nil || *r.Finding.Windows[0].Candidate.P95LatencyMS != 100 {
		t.Fatal("customer denominator or optional latency evidence lost")
	}
	opts.CustomerGroupBy, opts.CustomerID = "consumer", c.ID
	consumer, err := s.GetRouteHealthInvestigation(t.Context(), a.ID, app.ID, candidate.ID, opts)
	if err != nil || consumer.Status != "regressed" || routehealth.ValidateInvestigation(consumer, opts, app.Slug) != nil {
		t.Fatalf("revoked consumer: %v", err)
	}
	opts.CustomerGroupBy, opts.CustomerID = "tenant", current.ID
	missing, err := s.GetRouteHealthInvestigation(t.Context(), a.ID, app.ID, candidate.ID, opts)
	if err != nil || missing.Status != "unknown" || missing.Windows[0].Candidate.MatchingRequests != 0 {
		t.Fatal("current tenant link rewrote historical attribution")
	}
	opts.CustomerGroupBy, opts.CustomerID, opts.StatusCode = "", "", 0
	failures, err := s.GetRouteHealthInvestigation(t.Context(), a.ID, app.ID, candidate.ID, opts)
	if err != nil || failures.Windows[0].Candidate.MatchingRequests != 22 || failures.Windows[0].Candidate.ObservedRows != 22 || failures.Windows[0].Stable.MatchingRequests != 0 || routehealth.ValidateInvestigation(failures, opts, app.Slug) != nil {
		t.Fatalf("5xx selection: %+v %v", failures, err)
	}
	for _, invalid := range []api.RouteHealthInvestigationOptions{{Method: "GET", Path: "/checkout"}, {Method: "POST", Path: "/checkout", StatusCode: 404}, {Method: "POST", Path: "/checkout", CustomerID: uuid.NewString()}, {Method: "POST", Path: "/checkout", CustomerGroupBy: "tenant"}} {
		if _, err := s.GetRouteHealthInvestigation(t.Context(), a.ID, app.ID, candidate.ID, invalid); err == nil {
			t.Fatal("invalid selection accepted")
		}
	}
	if _, err := s.GetRouteHealthInvestigation(t.Context(), uuid.NewString(), app.ID, candidate.ID, opts); !errors.Is(err, state.ErrNotFound) {
		t.Fatal("cross-account read")
	}
	foreign, err := s.CreateAccount(t.Context(), uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	foreignTenant, _, err := s.CreatePlatformTenant(t.Context(), foreign.ID, "foreign", "Foreign", 10)
	if err != nil {
		t.Fatal(err)
	}
	opts.CustomerID = foreignTenant.ID
	if _, err := s.GetRouteHealthInvestigation(t.Context(), a.ID, app.ID, candidate.ID, opts); !errors.Is(err, state.ErrNotFound) {
		t.Fatal("foreign tenant accepted")
	}
	opts.CustomerID = ""
	history, err := s.ListRouteHealthHistory(t.Context(), a.ID, app.ID, candidate.ID, 5, "")
	if err != nil || len(history.Entries) != 0 {
		t.Fatal("read persisted decision state")
	}
	d, err := s.DeploymentByID(t.Context(), candidate.ID)
	if err != nil || d.TrafficPercent != 1 || d.CanaryStep != 0 {
		t.Fatal("read changed canary traffic")
	}
	if err := s.MarkDeploymentLive(t.Context(), other.ID); err != nil {
		t.Fatal(err)
	}
	ambiguous, err := s.GetRouteHealthInvestigation(t.Context(), a.ID, app.ID, candidate.ID, opts)
	if err != nil || ambiguous.EvidenceStatus != "unavailable" || ambiguous.Report.StableDeploymentID != "" || ambiguous.Windows[0].Candidate.MatchingRequests != 0 || routehealth.ValidateInvestigation(ambiguous, opts, app.Slug) != nil {
		t.Fatalf("ambiguous comparison invented examples: %+v %v", ambiguous, err)
	}
	if _, err := pool.Exec(t.Context(), "UPDATE accounts SET plan='free' WHERE id=$1", a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetRouteHealthInvestigation(t.Context(), a.ID, app.ID, candidate.ID, opts); !errors.Is(err, state.ErrRouteInvestigationPlan) {
		t.Fatal("request telemetry entitlement bypassed")
	}
}
