//go:build !no_pg

package state_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	apidpb "github.com/onebox-faas/faas/api/proto/onebox/faas/apid/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/receivers"
	"github.com/onebox-faas/faas/pkg/routemonitor"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func TestRouteMonitorRegressionReplayPostgres(t *testing.T) {
	t.Setenv("FAAS_ROUTE_MONITOR_REGRESSION_SHADOW", "1")
	ctx := t.Context()
	pool, store, account, app, candidate, stable := productionMonitorPG(t)
	start := time.Now().UTC().Truncate(routemonitor.RegressionWindow).Add(-2 * time.Hour)
	baselineUntil := start.Add(routemonitor.RegressionWindow)
	promotedAt := baselineUntil.Add(3 * time.Minute)
	promotionFrom := start.Add(2 * routemonitor.RegressionWindow)
	promotionUntil := promotionFrom.Add(routemonitor.RegressionWindow)
	gapUntil := promotionUntil.Add(routemonitor.RegressionWindow)
	recoveryUntil := gapUntil.Add(routemonitor.RegressionWindow)

	cfg, err := store.GetRouteMonitor(ctx, account.ID, app.ID)
	if err != nil {
		t.Fatal(err)
	}
	var routes []api.RouteMonitorRoute
	for _, path := range []string{"/checkout", "/cart", "/volume", "/preview", "/sparse"} {
		routes = append(routes, api.RouteMonitorRoute{Method: "POST", Path: path, MaxP95MS: 300})
	}
	if _, err := store.SetRouteMonitor(ctx, account.ID, app.ID, api.SetRouteMonitorRequest{
		Enabled: true, ExpectedRevision: &cfg.Revision, Routes: routes,
	}); err != nil {
		t.Fatal(err)
	}

	// The fixture supplies historical serving and delivery evidence. Request
	// rows still go through the same receiver and database writer as live data.
	promote := func(deployment string, at time.Time) {
		t.Helper()
		productionMonitorExec(t, pool, `UPDATE deployments SET
			traffic_percent = CASE WHEN id = $1 THEN 100 ELSE 0 END,
			status = CASE WHEN id = $1 THEN 'live' ELSE status END,
			canary_step = canary_total_steps, rollout_state = 'complete',
			created_at = $3, promoted_at = $4, canary_step_started_at = $4, rollout_completed_at = $4
			WHERE app_id = $2`, deployment, app.ID, start.Add(-time.Hour), at)
	}
	promote(stable.ID, start.Add(-time.Minute))
	productionMonitorExec(t, pool, "UPDATE route_monitors SET updated_at=$2, next_check_at=$2 WHERE app_id=$1", app.ID, start.Add(-time.Minute))
	productionMonitorExec(t, pool, `INSERT INTO request_analytics_coverage_intervals
		(node_name, source_kind, covered_since, covered_until)
		VALUES ('regression-replay', 'raw', $1, $2)`, start.Add(-time.Minute), recoveryUntil.Add(api.RequestAnalyticsSettleLag))

	receiver := receivers.NewRequestTelemetryReceiver(store, nil, nil, true)
	write := func(deployment, path string, from time.Time, count, latency int32, pinned bool) {
		t.Helper()
		req := &apidpb.IncrementRequestTelemetryRequest{
			AccountId: account.ID, AppId: app.ID, DeploymentId: deployment,
			Method: "POST", RouteTemplate: "POST " + path, HttpStatus: 200, Count: count, LatencyMs: latency,
			ReceivedAtUnixMs: from.Add(time.Minute).UnixMilli(), EventId: uuid.NewString(),
			UsageOutboxed: true, AnalyticsCounted: true, DeploymentPinned: pinned,
			ExecutionPath: "warm", GuestRuntime: "node22", GuestOutcome: "ok", GuestDurationMs: latency,
		}
		if latency > 300 && !pinned {
			req.ExecutionPath, req.ExecutionWakeId, req.WakeWaitMs, req.GuestDurationMs = "snapshot_restore", uuid.NewString(), latency-100, 100
		}
		if out := receiver.HandleOne(ctx, req); out.GetOutcome() != receivers.RtOutcomeInserted {
			t.Fatalf("ingest %s at %s: %s", path, from, out.GetOutcome())
		}
	}

	read := func(deployment string) *api.RouteMonitorRegressionShadow {
		t.Helper()
		report, err := store.GetRouteMonitorReport(ctx, account.ID, app.ID)
		if err != nil || report.RegressionShadow == nil || report.RegressionShadow.DeploymentID != deployment {
			t.Fatalf("read %s monitor replay: %+v (%v)", deployment, report, err)
		}
		return report.RegressionShadow
	}
	evaluate := func(end time.Time) {
		t.Helper()
		at := end.Add(api.RequestAnalyticsSettleLag)
		done, err := store.EvaluateRouteMonitorAtForTest(ctx, account.ID, app.ID, at)
		if err != nil || !done {
			t.Fatalf("evaluate %s: done=%t err=%v", at, done, err)
		}
	}
	rank := func(since time.Time) []sqlc.ListWorkspaceRouteRegressionsRow {
		t.Helper()
		rows, err := store.ListWorkspaceRouteRegressions(ctx, sqlc.ListWorkspaceRouteRegressionsParams{
			AppIds: []pgtype.UUID{mustPgUUID(t, app.ID)}, AccountIds: []pgtype.UUID{mustPgUUID(t, account.ID)},
			Since: state.NewPgtypeTime(since),
		})
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}

	write(stable.ID, "/checkout", start, 192, 100, false)
	write(stable.ID, "/checkout", start, 8, 650, false)
	write(stable.ID, "/cart", start, 95, 100, false)
	write(stable.ID, "/cart", start, 5, 650, false)
	write(stable.ID, "/volume", start, 190, 100, false)
	write(stable.ID, "/volume", start, 10, 650, false)
	write(stable.ID, "/preview", start, 200, 100, false)
	write(stable.ID, "/sparse", start, 200, 100, false)
	evaluate(baselineUntil)
	if shadow := read(stable.ID); shadow.Status != "available" || len(shadow.Incidents) != 0 {
		t.Fatalf("healthy reference produced a finding: %+v", shadow)
	}

	promote(candidate.ID, promotedAt)
	write(candidate.ID, "/checkout", promotionFrom, 220, 100, false)
	write(candidate.ID, "/checkout", promotionFrom, 80, 650, false)
	write(candidate.ID, "/checkout", promotionFrom, 300, 900, true)
	write(candidate.ID, "/cart", promotionFrom, 170, 100, false)
	write(candidate.ID, "/cart", promotionFrom, 30, 650, false)
	write(candidate.ID, "/volume", promotionFrom, 570, 100, false)
	write(candidate.ID, "/volume", promotionFrom, 30, 650, false)
	write(candidate.ID, "/preview", promotionFrom, 250, 100, false)
	write(candidate.ID, "/preview", promotionFrom, 300, 900, true)
	write(candidate.ID, "/sparse", promotionFrom, 99, 650, false)
	evaluate(promotionUntil)
	opened := read(candidate.ID)
	if opened.Status != "available" || !opened.WindowUntil.Equal(promotionUntil) || opened.ScoredRoutes != 4 || len(opened.Incidents) != 2 {
		t.Fatalf("expected exactly two release regressions and quiet controls: %+v", opened)
	}
	checkout, cart := opened.Incidents[0], opened.Incidents[1]
	if checkout.Path != "/checkout" || checkout.ExcessMin != 68 || checkout.ExpectedMax != 12 ||
		checkout.Current.Requests != 300 || checkout.Current.BreachMin != 80 ||
		checkout.BaselineDeploymentID != stable.ID || checkout.Baseline.Requests != 200 ||
		cart.Path != "/cart" || cart.ExcessMin != 20 {
		t.Fatalf("wrong observed, expected, or ranked release impact: %+v", opened.Incidents)
	}
	rows := rank(promotionFrom)
	if len(rows) != 2 {
		t.Fatalf("workspace should show the two open findings: %+v", rows)
	}
	for i, want := range opened.Incidents {
		var got api.RouteMonitorRegressionIncident
		if err := json.Unmarshal(rows[i].Incident, &got); err != nil || got.ID != want.ID ||
			rows[i].AppID != app.ID || rows[i].DeploymentID != candidate.ID {
			t.Fatalf("workspace rank %d should retain incident and release identity: %+v (%v)", i, rows[i], err)
		}
	}

	for _, side := range []struct {
		release  string
		window   api.RouteMonitorRegressionWindow
		restores int64
	}{{stable.ID, checkout.Baseline, 8}, {candidate.ID, checkout.Current, 80}} {
		var minutes []pgtype.Timestamptz
		for minute := side.window.From; minute.Before(side.window.Until); minute = minute.Add(time.Minute) {
			minutes = append(minutes, state.NewPgtypeTime(minute))
		}
		timing, err := store.RequestTelemetryExecutionPaths(ctx, sqlc.RequestTelemetryExecutionPathsParams{
			AppID: mustPgUUID(t, app.ID), AccountID: mustPgUUID(t, account.ID), DeploymentID: mustPgUUID(t, side.release),
			ReceivedFrom: state.NewPgtypeTime(side.window.From), ReceivedUntil: state.NewPgtypeTime(side.window.Until),
			Method: "POST", Route: "POST /checkout", BudgetMs: 300, MatchedMinutes: minutes,
		})
		var requests, restores int64
		for _, row := range timing {
			requests += row.Requests
			if row.Path == "snapshot_restore" {
				restores += row.Requests
			}
		}
		if err != nil || requests != side.window.Requests || restores != side.restores {
			t.Fatalf("timing should read the same requests on %s: %+v (%v)", side.release, timing, err)
		}
	}
	evaluate(promotionUntil.Add(api.RouteMonitorEvaluationInterval))
	if retry := read(candidate.ID); !retry.EvaluatedAt.Equal(opened.EvaluatedAt) ||
		len(retry.Incidents) != 2 || retry.Incidents[0].ID != checkout.ID {
		t.Fatalf("retry duplicated or re-scored the same window: %+v", retry)
	}

	write(candidate.ID, "/checkout", promotionUntil, 200, 100, false)
	productionMonitorExec(t, pool, `INSERT INTO request_analytics_coverage_gaps
		(node_name, source_kind, app_id, gap_from, gap_until)
		VALUES ('regression-replay', 'raw', $1, $2, $3)`, app.ID, promotionUntil, gapUntil.Add(-time.Second))
	evaluate(gapUntil)
	gapped := read(candidate.ID)
	if gapped.Status != "incomplete_telemetry" || gapped.ScoredRoutes != 0 || len(gapped.Incidents) != 2 ||
		gapped.Incidents[0].ID != checkout.ID || gapped.Incidents[0].Status != "open" ||
		!gapped.Incidents[0].Current.Until.Equal(promotionUntil) {
		t.Fatalf("incomplete evidence rewrote or recovered the open incident: %+v", gapped)
	}

	write(candidate.ID, "/checkout", gapUntil, 192, 100, false)
	write(candidate.ID, "/checkout", gapUntil, 8, 650, false)
	write(candidate.ID, "/cart", gapUntil, 95, 100, false)
	write(candidate.ID, "/cart", gapUntil, 5, 650, false)
	evaluate(recoveryUntil)
	recovered := read(candidate.ID)
	if recovered.Status != "available" || len(recovered.Incidents) != 2 {
		t.Fatalf("complete current evidence should recover both findings: %+v", recovered)
	}
	wantIDs := map[string]string{checkout.Path: checkout.ID, cart.Path: cart.ID}
	for _, incident := range recovered.Incidents {
		if incident.ID != wantIDs[incident.Path] || incident.Status != "recovered" ||
			incident.BaselineDeploymentID != stable.ID || !incident.Current.Until.Equal(recoveryUntil) {
			t.Fatalf("recovery lost the opening identity or baseline: %+v", incident)
		}
	}
	if rows := rank(gapUntil); len(rows) != 0 {
		t.Fatalf("recent recovered findings still appear open in the workspace: %+v", rows)
	}
}
