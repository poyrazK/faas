//go:build !no_pg

package e2e_test

import (
	"errors"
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

// Replay a settled staging canary through the real API and CLI with an
// organization administrator's credential. The default-lane gateway test
// covers collection of live traffic separately.
func TestE2E_RouteReleaseGateModes_Staging(t *testing.T) {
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
	h.SeedAccount(ctx, api.PlanPro, slug)
	store := state.NewPgStore(pool)
	owner, err := store.AccountByEmail(ctx, "e2e+pro+"+slug+"@test.example")
	if err != nil {
		t.Fatalf("load seeded account: %v", err)
	}
	org, err := store.CreateOrg(ctx, state.Org{
		Slug: slug, Name: "Route review organization", Plan: api.PlanPro, Status: state.OrgStatusActive,
	})
	if err != nil {
		t.Fatalf("create organization: %v", err)
	}
	if err := store.AddOrgMember(ctx, org.ID, owner.ID, state.OrgRoleOwner, nil); err != nil {
		t.Fatalf("add organization owner: %v", err)
	}
	project, err := store.CreateProject(ctx, state.Project{
		AccountID: owner.ID, OrgID: org.ID, Slug: slug, ProductionBranch: "main", ScanSource: state.ProjectScanSourceConvention,
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	app, err := store.CreateApp(ctx, state.App{
		AccountID: owner.ID, OrgID: org.ID, ProjectID: project.ID, Slug: slug,
		Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1, Status: state.AppActive, WorkloadName: slug,
	})
	if err != nil {
		t.Fatalf("create staging app: %v", err)
	}
	staging, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{
		AccountID: owner.ID, ProjectID: project.ID, Slug: "staging",
	})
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

	admin, err := store.CreateAccount(ctx, "routes-gate-admin@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddOrgMember(ctx, org.ID, admin.ID, state.OrgRoleAdmin, nil); err != nil {
		t.Fatal(err)
	}
	key, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateOrgAPIKey(ctx, org.ID, admin.ID, hash, "route review", []string{api.ScopeAppsRead, api.ScopeDeployWrite}, nil); err != nil {
		t.Fatal(err)
	}
	client := api.NewClient(h.APIDURL, key)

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
	secondUntil := time.Now().UTC().Add(-api.RouteReleaseEvidenceSettleLag - 2*time.Minute).Truncate(time.Minute)
	firstFrom := secondUntil.Add(-2 * duration)
	firstUntil := firstFrom.Add(duration)
	rolloutFrom := firstFrom.Add(-time.Minute)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatalf("seed settled canary: %v", err)
		}
	}
	// The named environment and both deployments must predate the replayed traffic.
	exec(`UPDATE project_environments SET created_at=$2 WHERE id=$1`, staging.ID, rolloutFrom.Add(-time.Minute))
	for i, dep := range []state.Deployment{stable, candidate} {
		started := firstFrom.Add(-time.Duration(2-i) * time.Minute)
		exec(`UPDATE deployments SET created_at=$2,promoted_at=$2,rollout_started_at=$2 WHERE id=$1`, dep.ID, started)
	}
	checkWindow := func(want string) api.RouteReleaseReviewWindow {
		t.Helper()
		window, err := client.GetAppRouteReleaseReviewWindow(ctx, app.Slug, candidate.ID, staging.Slug, "")
		if err != nil || window.Status != want || window.Scope != staging.Slug ||
			window.EnvironmentID != staging.ID || window.CandidateDeployment != candidate.ID {
			t.Fatalf("staging review window = %+v, err = %v, want %s", window, err, want)
		}
		if want != api.RouteReleaseWindowReady && (window.BaselineDeployment != "" || window.From != nil || window.Until != nil) {
			t.Fatalf("unready window included comparison inputs: %+v", window)
		}
		return window
	}
	checkWindow(api.RouteReleaseWindowOpen)
	exec(`UPDATE deployments SET rollout_completed_at=$2 WHERE id=$1`, candidate.ID, secondUntil)
	if _, err := client.GetAppRouteReleaseReviewWindow(ctx, app.Slug, candidate.ID, "", "default"); err == nil {
		t.Fatal("the default lane accepted a staging candidate")
	}

	exec(`INSERT INTO request_analytics_coverage_intervals(node_name,source_kind,covered_since,covered_until)
		SELECT name,'raw',$1::timestamptz,$2::timestamptz FROM compute_nodes WHERE active AND created_at < $2
		UNION ALL SELECT 'staging-gateway-fixture','raw',$1,$2`, rolloutFrom, secondUntil.Add(api.CustomerRequestEnvelopeTimeout))
	checkWindow(api.RouteReleaseWindowMissingBaseline)
	exec(`INSERT INTO request_telemetry(account_id,app_id,deployment_id,method,route,status,latency_ms,count,received_at,admitted_minute)
		SELECT $1,$2,d.id,'GET',r.path,
		       200,
		       10,$7,at,date_bin('1 minute',at,'epoch'::timestamptz)
		FROM (VALUES ($3::uuid),($4::uuid)) d(id)
		CROSS JOIN (VALUES ('/checkout'),('/health'),('/sparse')) r(path)
		CROSS JOIN generate_series($5::timestamptz+interval '5 seconds',$6::timestamptz,interval '1 minute') AS buckets(at)
		WHERE r.path<>'/sparse' OR at<$5::timestamptz+interval '1 minute'`,
		owner.ID, app.ID, stable.ID, candidate.ID, firstFrom, secondUntil, api.RouteHealthMinRequests)
	// Smoke tests and platform refusals are excluded from both signals.
	// Successful sessions count for 5xx, and failed sessions on the
	// candidate contribute to the checkout regression.
	exec(`INSERT INTO request_telemetry(account_id,app_id,deployment_id,method,route,status,latency_ms,count,received_at,admitted_minute,deployment_pinned,platform_refusal,long_lived)
		SELECT $1,$2,$3,'GET',path,status,500,100,at,date_bin('1 minute',at,'epoch'::timestamptz),pinned,refused,long_lived
		FROM generate_series($4::timestamptz+interval '10 seconds',$5::timestamptz,interval '1 minute') AS buckets(at)
		CROSS JOIN (VALUES ('/health',503,true,false,false),('/health',503,false,true,false),('/health',200,false,false,true),
		                  ('/checkout',503,false,false,true)) flags(path,status,pinned,refused,long_lived)
		WHERE path='/health' OR at<$6`,
		owner.ID, app.ID, candidate.ID, firstFrom, secondUntil, firstUntil)
	if gaps, err := store.RequestTelemetryCompleteness(ctx, app.ID, firstFrom, secondUntil); err != nil || len(gaps) != 0 {
		t.Fatalf("settled fixture coverage = %v, err = %v", gaps, err)
	}

	// The matched minutes cannot prove completeness if the rollout
	// continued past the last minute of retained gateway coverage.
	rolloutUntil := secondUntil.Add(time.Minute)
	exec(`UPDATE deployments SET rollout_completed_at=$2 WHERE id=$1`, candidate.ID, rolloutUntil)
	checkWindow(api.RouteReleaseWindowUnavailable)
	exec(`UPDATE request_analytics_coverage_intervals SET covered_until=$3
		WHERE source_kind='raw' AND covered_since=$1 AND covered_until=$2`, rolloutFrom,
		secondUntil.Add(api.CustomerRequestEnvelopeTimeout), rolloutUntil.Add(api.CustomerRequestEnvelopeTimeout))

	// Rollback can move the baseline's rollout timestamps past the closed
	// canary. Rows recorded when it served must still support the review.
	exec(`UPDATE deployments SET rollout_started_at=$2,promoted_at=$2 WHERE id=$1`, stable.ID, rolloutUntil.Add(time.Minute))

	prepared := checkWindow(api.RouteReleaseWindowReady)
	if prepared.BaselineDeployment != stable.ID || prepared.From == nil || prepared.Until == nil ||
		!prepared.From.Equal(rolloutFrom) || !prepared.Until.Equal(rolloutUntil) {
		t.Fatalf("staging preparation picked different releases or bounds: %+v", prepared)
	}
	compactID := strings.ReplaceAll(candidate.ID, "-", "")
	prepareCmd, outputPath, summaryPath := routeReviewActionCommand(t, h.APIDURL, key, cli, app.Slug, staging.Slug, compactID, "--prepare")
	if output, err := prepareCmd.CombinedOutput(); err != nil {
		t.Fatalf("prepare the staging canary: %v\n%s\n%s", err, output, readRouteReviewActionFile(t, summaryPath))
	}
	outputs := readRouteReviewActionOutputs(t, outputPath)
	if outputs["status"] != "ready" || outputs["baseline"] != stable.ID || outputs["candidate"] != candidate.ID ||
		outputs["from"] != rolloutFrom.Format(time.RFC3339) || outputs["until"] != rolloutUntil.Format(time.RFC3339) {
		t.Fatalf("prepare Action emitted wrong staged review inputs: %v", outputs)
	}
	preparedSnapshot := runRouteReleaseReviewAction(t, h.APIDURL, key, cli, canary, routeReviewActionCase{
		environment: staging.Slug, mode: "report-only", from: outputs["from"], until: outputs["until"],
		wantRows: []string{"GET /checkout | Regressed |", "GET /health | Within policy |", "GET /sparse | Unknown | insufficient shared minutes"},
	})
	snapshots := []api.RouteReleaseReviewSnapshot{preparedSnapshot}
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
						"GET /sparse | Unknown | insufficient shared minutes"},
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
	if err != nil || len(saved.Items) != len(snapshots) || saved.NextBefore != "" {
		t.Fatalf("staging candidate should have one review per window: %+v, err = %v", saved, err)
	}
	for _, snapshot := range snapshots {
		if !slices.ContainsFunc(saved.Items, func(got api.RouteReleaseReviewSnapshot) bool { return reflect.DeepEqual(got, snapshot) }) {
			t.Fatalf("staging release is missing Action evidence %+v", snapshot)
		}
	}

	// A completion from another release needs a proven admission minute
	// before it can make the baseline ambiguous.
	other := createPromotionDeployment(t, store, app.ID, staging.Slug, strings.Repeat("3", 64), "3", "/artifacts/staging-other.ext4")
	exec(`UPDATE deployments SET created_at=$2,promoted_at=$2,rollout_started_at=$2 WHERE id=$1`, other.ID, firstFrom.Add(-time.Minute))
	exec(`INSERT INTO request_telemetry(account_id,app_id,deployment_id,method,route,status,latency_ms,count,received_at)
		VALUES($1,$2,$3,'GET','/health',200,10,10,$4)`, owner.ID, app.ID, other.ID, firstFrom.Add(5*time.Second))
	if window := checkWindow(api.RouteReleaseWindowReady); window.BaselineDeployment != stable.ID {
		t.Fatalf("completion without admission changed the staging baseline: %+v", window)
	}
	exec(`UPDATE request_telemetry SET admitted_minute=$3 WHERE app_id=$1 AND deployment_id=$2`, app.ID, other.ID, firstFrom)
	checkWindow(api.RouteReleaseWindowAmbiguousBaseline)

	exec(`UPDATE deployments SET deleted_at=now() WHERE id=$1`, candidate.ID)
	archived, err := client.ListAppRouteReleaseReviews(ctx, app.Slug, candidate.ID, staging.Slug, "", "")
	if err != nil || !reflect.DeepEqual(archived, saved) {
		t.Fatalf("soft-clearing the deployment changed saved review access: %+v (%v)", archived, err)
	}
	_, err = client.GetAppRouteReleaseReview(ctx, app.Slug, candidate.ID, api.RouteReleaseReviewOptions{Environment: staging.Slug})
	var problem *api.APIError
	if !errors.As(err, &problem) || problem.Problem.Status != http.StatusNotFound {
		t.Fatalf("live review accepted a cleared deployment: %v", err)
	}
}
