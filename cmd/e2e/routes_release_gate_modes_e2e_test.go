//go:build !no_pg

package e2e_test

import (
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/e2etest"
	"github.com/onebox-faas/faas/pkg/state"
)

// Replay a settled staging canary through the real API and CLI. The default
// lane gateway test covers collection of live traffic separately.
func TestE2E_Routes_StagingReleaseGateModes(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	if pool == nil {
		return
	}
	if err := dbMigrateUp(t, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	cli := buildGregaleCLI(t)
	h := e2etest.Start(t, pool, e2etest.APID)
	const slug = "routes-gate-modes"
	ctx := t.Context()
	key := h.SeedAccount(ctx, api.PlanPro, slug)
	store := state.NewPgStore(pool)
	owner, err := store.AccountByEmail(ctx, "e2e+pro+"+slug+"@test.example")
	if err != nil {
		t.Fatalf("load seeded account: %v", err)
	}
	project, err := store.CreateProject(ctx, state.Project{
		AccountID: owner.ID, Slug: slug, ProductionBranch: "main", ScanSource: state.ProjectScanSourceConvention,
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	app := createPromotionApp(t, store, owner.ID, project.ID, slug)
	client := api.NewClient(h.APIDURL, key)
	staging, err := client.CreateProjectEnvironment(ctx, project.Slug, api.CreateProjectEnvironmentRequest{Slug: "staging"})
	if err != nil {
		t.Fatalf("create staging: %v", err)
	}
	settings, err := state.WorkloadSettingsFromApp(app)
	if err != nil {
		t.Fatalf("load staging workload settings: %v", err)
	}
	if _, err := store.PutProjectEnvironmentWorkloadSpec(ctx, owner.ID, project.ID, staging.Slug, app.ID, 0, settings); err != nil {
		t.Fatalf("pin staging workload settings: %v", err)
	}
	stable := createPromotionDeployment(t, store, app.ID, staging.Slug, strings.Repeat("1", 64), "1", "/artifacts/staging-baseline.ext4")
	candidate, err := store.CreateDeployment(ctx, state.Deployment{
		AppID: app.ID, Scope: staging.Slug, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + strings.Repeat("2", 64),
		CanaryPreset: "balanced", CanaryStep: 2, CanaryTotalSteps: 4, TrafficPercent: 50,
	})
	if err != nil {
		t.Fatalf("create staging canary: %v", err)
	}
	if err := store.SetDeploymentRootfs(ctx, candidate.ID, "/artifacts/"+candidate.ID+".ext4", "/artifacts/staging-candidate.ext4", 4096); err != nil {
		t.Fatalf("set staging canary artifact: %v", err)
	}
	if err := store.MarkDeploymentLive(ctx, candidate.ID); err != nil {
		t.Fatalf("start staging canary: %v", err)
	}
	canary := routeHealthCanary{slug: app.Slug, appID: app.ID, stable: stable, candidate: candidate}

	budget := int64(100)
	zero := int64(0)
	if _, err := client.SetEnvironmentRouteBudgets(ctx, app.Slug, staging.Slug, api.SetEnvironmentRouteBudgetsRequest{
		AppID: app.ID, ProjectID: project.ID, EnvironmentID: staging.ID,
		RequestID: uuid.NewString(), ExpectedRevision: &zero, ExpectedAppRevision: &zero, Enabled: true,
		Routes: []api.RouteMonitorRoute{
			{Method: http.MethodGet, Path: "/checkout", Max5xxRateBPS: &budget},
			{Method: http.MethodGet, Path: "/health", Max5xxRateBPS: &budget},
			{Method: http.MethodGet, Path: "/sparse", Max5xxRateBPS: &budget},
		},
	}); err != nil {
		t.Fatalf("set staging budgets: %v", err)
	}

	duration := api.RouteHealthWindows * time.Minute
	secondUntil := time.Now().UTC().Truncate(time.Minute).Add(-api.RequestAnalyticsSettleLag - time.Minute)
	firstFrom := secondUntil.Add(-2 * duration)
	firstUntil := firstFrom.Add(duration)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatalf("seed settled canary: %v", err)
		}
	}
	// Both deployments were serving throughout the recorded windows.
	for i, dep := range []state.Deployment{stable, candidate} {
		started := firstFrom.Add(-time.Duration(2-i) * time.Minute)
		exec(`UPDATE deployments SET created_at=$2,promoted_at=$2,rollout_started_at=$2 WHERE id=$1`, dep.ID, started)
	}
	exec(`INSERT INTO request_analytics_coverage_intervals(node_name,source_kind,covered_since,covered_until)
		SELECT name,'raw',$1::timestamptz,$2::timestamptz FROM compute_nodes WHERE active AND created_at < $2
		UNION ALL SELECT 'staging-gateway-fixture','raw',$1,$2`, firstFrom, secondUntil)
	exec(`INSERT INTO request_telemetry(account_id,app_id,deployment_id,method,route,status,latency_ms,count,received_at)
		SELECT $1,$2,d.id,'GET',r.path,
		       CASE WHEN d.id=$4 AND r.path='/checkout' AND at<$6 THEN 500 ELSE 200 END,
		       10,CASE WHEN r.path='/sparse' THEN 1 ELSE $8 END,at
		FROM (VALUES ($3::uuid),($4::uuid)) d(id)
		CROSS JOIN (VALUES ('/checkout'),('/health'),('/sparse')) r(path)
		CROSS JOIN generate_series($5::timestamptz+interval '5 seconds',$7::timestamptz,interval '1 minute') AS buckets(at)`,
		owner.ID, app.ID, stable.ID, candidate.ID, firstFrom, firstUntil, secondUntil, api.RouteHealthMinRequests)
	if gaps, err := store.RequestTelemetryCompleteness(ctx, app.ID, firstFrom, secondUntil); err != nil || len(gaps) != 0 {
		t.Fatalf("settled fixture coverage = %v, err = %v", gaps, err)
	}

	var snapshots []api.RouteReleaseReviewSnapshot
	for _, window := range []struct {
		name, checkout string
		from, until    time.Time
		regressionExit int
	}{
		{"confirmed regression", "Regressed", firstFrom, firstUntil, 1},
		{"insufficient samples only", "Within policy", firstUntil, secondUntil, 0},
	} {
		t.Run(window.name, func(t *testing.T) {
			var first api.RouteReleaseReviewSnapshot
			for _, mode := range []struct {
				name string
				exit int
			}{{"report-only", 0}, {"regression-only", window.regressionExit}, {"strict", 1}} {
				snapshot := runRouteReleaseReviewAction(t, h.APIDURL, key, cli, canary, routeReviewActionCase{
					environment: staging.Slug, mode: mode.name, wantExit: mode.exit,
					from: window.from.Format(time.RFC3339), until: window.until.Format(time.RFC3339),
					wantRows: []string{"GET /checkout | " + window.checkout + " |", "GET /health | Within policy |",
						"GET /sparse | Unknown | insufficient requests"},
				})
				if snapshot.Evidence.Scope != staging.Slug || snapshot.Evidence.EnvironmentID != staging.ID ||
					!snapshot.Evidence.From.Equal(window.from) || !snapshot.Evidence.Until.Equal(window.until) {
					t.Fatalf("%s returned evidence for another environment or window: %+v", mode.name, snapshot)
				}
				if first.EvidenceSHA256 == "" {
					first = snapshot
				} else if !reflect.DeepEqual(first, snapshot) {
					t.Fatalf("%s changed the saved review: got %+v, want %+v", mode.name, snapshot, first)
				}
			}
			snapshots = append(snapshots, first)
		})
	}
	saved, err := client.ListAppRouteReleaseReviews(ctx, app.Slug, candidate.ID, staging.Slug, "", "")
	if err != nil || len(saved.Items) != 2 || saved.NextBefore != "" {
		t.Fatalf("staging candidate should have one review per window: %+v, err = %v", saved, err)
	}
	for _, snapshot := range snapshots {
		if !slices.ContainsFunc(saved.Items, func(got api.RouteReleaseReviewSnapshot) bool { return reflect.DeepEqual(got, snapshot) }) {
			t.Fatalf("staging release is missing Action evidence %+v", snapshot)
		}
	}
}
