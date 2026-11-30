//go:build !no_pg

package state_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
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
	start := time.Now().UTC().Truncate(routemonitor.RegressionWindow).Add(-3 * time.Hour)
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
		Enabled: true, ExpectedRevision: &cfg.Revision, Routes: routes, CustomerGroupBy: "tenant",
	}); err != nil {
		t.Fatal(err)
	}

	// The fixture supplies historical serving and delivery evidence. Request
	// rows still go through the same receiver and database writer as live data.
	promote := func(deployment string, at time.Time) {
		t.Helper()
		// Drain the other deployments first: deployments_app_scope_live_uniq
		// is checked per row, so one UPDATE could briefly hold two live rows.
		productionMonitorExec(t, pool, `UPDATE deployments SET traffic_percent = 0
			WHERE app_id = $2 AND id <> $1`, deployment, app.ID)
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

	type taggedCustomer struct{ tenantID, consumerID string }
	createCustomer := func(name string) taggedCustomer {
		t.Helper()
		tenant, _, err := store.CreatePlatformTenant(ctx, account.ID, name, name, 10)
		if err != nil {
			t.Fatal(err)
		}
		consumer, err := store.CreateAPIConsumer(ctx, account.ID, app.ID, name, name)
		if err != nil {
			t.Fatal(err)
		}
		return taggedCustomer{tenant.ID, consumer.ID}
	}
	slowTenant, controlTenant := createCustomer("regression-slow"), createCustomer("regression-control")
	receiver := receivers.NewRequestTelemetryReceiver(store, nil, nil, true)
	write := func(deployment, path string, from time.Time, count, latency int32, pinned bool, customers ...taggedCustomer) {
		t.Helper()
		req := &apidpb.IncrementRequestTelemetryRequest{
			AccountId: account.ID, AppId: app.ID, DeploymentId: deployment,
			Method: "POST", RouteTemplate: "POST " + path, HttpStatus: 200, Count: count, LatencyMs: latency,
			ReceivedAtUnixMs: from.Add(time.Minute).UnixMilli(), EventId: uuid.NewString(),
			UsageOutboxed: true, AnalyticsCounted: true, DeploymentPinned: pinned,
			ExecutionPath: "warm", GuestRuntime: "node22", GuestOutcome: "ok", GuestDurationMs: latency,
		}
		if len(customers) > 0 {
			req.PlatformTenantId, req.ConsumerId = customers[0].tenantID, customers[0].consumerID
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
	readSaved := func() api.RouteRegressionEvidence {
		t.Helper()
		got, err := store.GetRouteRegressionEvidence(ctx, account.ID, app.ID, checkout.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	first := readSaved()
	if first.DeploymentID != candidate.ID || first.First.Incident.ID != checkout.ID ||
		!reflect.DeepEqual(first.First.Incident, checkout) || len(first.Updates) != 0 ||
		len(first.First.BaselinePaths) != 2 || len(first.First.CurrentPaths) != 2 ||
		first.First.BaselinePaths[0] != (api.RouteRegressionPathSample{Path: "snapshot_restore", Requests: 8, OverBudget: 8}) ||
		first.First.CurrentPaths[0] != (api.RouteRegressionPathSample{Path: "snapshot_restore", Requests: 80, OverBudget: 80}) {
		t.Fatalf("opening evidence did not preserve the release windows and path counts: %+v", first)
	}
	for _, scope := range [][2]string{{uuid.NewString(), app.ID}, {account.ID, uuid.NewString()}} {
		if _, err := store.GetRouteRegressionEvidence(ctx, scope[0], scope[1], checkout.ID); !errors.Is(err, state.ErrNotFound) {
			t.Fatalf("saved incident visible outside both scopes: %v", err)
		}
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

	if got := readSaved(); !reflect.DeepEqual(got, first) {
		t.Fatalf("incomplete evidence changed the archived opening: %+v", got)
	}

	write(candidate.ID, "/checkout", gapUntil, 92, 100, false, slowTenant)
	write(candidate.ID, "/checkout", gapUntil, 8, 650, false, slowTenant)
	write(candidate.ID, "/checkout", gapUntil, 100, 100, false, controlTenant)
	write(candidate.ID, "/checkout", gapUntil, 50, 100, false)
	write(candidate.ID, "/cart", gapUntil, 95, 100, false)
	write(candidate.ID, "/cart", gapUntil, 5, 650, false)
	write(candidate.ID, "/sparse", gapUntil, 100, 100, false)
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
	history := readSaved()
	if !reflect.DeepEqual(history.First, first.First) || len(history.Updates) != 1 ||
		history.Updates[0].Incident.ID != checkout.ID || history.Updates[0].Incident.Status != "recovered" ||
		len(history.Updates[0].CurrentPaths) != 2 ||
		history.Updates[0].CurrentPaths[0] != (api.RouteRegressionPathSample{Path: "snapshot_restore", Requests: 8, OverBudget: 8}) {
		t.Fatalf("recovery changed the opening or failed to preserve its own evidence: %+v", history)
	}
	if rows := rank(gapUntil); len(rows) != 0 {
		t.Fatalf("recent recovered findings still appear open in the workspace: %+v", rows)
	}

	// Open fresh regressions, then verify the first full window after a
	// recorded rollback. The previous receipt stays independently readable.
	slowUntil := recoveryUntil.Add(routemonitor.RegressionWindow)
	cutover := slowUntil.Add(3 * time.Minute)
	postUntil := slowUntil.Add(2 * routemonitor.RegressionWindow)
	postFrom := postUntil.Add(-routemonitor.RegressionWindow)
	followUpUntil := postUntil.Add(routemonitor.RegressionWindow)
	gapCheckUntil := followUpUntil.Add(routemonitor.RegressionWindow)
	productionMonitorExec(t, pool, "UPDATE request_analytics_coverage_intervals SET covered_until=$1 WHERE node_name='regression-replay'", gapCheckUntil.Add(api.RequestAnalyticsSettleLag))
	write(candidate.ID, "/checkout", recoveryUntil, 20, 100, false, slowTenant)
	write(candidate.ID, "/checkout", recoveryUntil, 80, 650, false, slowTenant)
	write(candidate.ID, "/checkout", recoveryUntil, 100, 100, false, controlTenant)
	write(candidate.ID, "/checkout", recoveryUntil, 50, 100, false)
	write(candidate.ID, "/cart", recoveryUntil, 60, 100, false)
	write(candidate.ID, "/cart", recoveryUntil, 40, 650, false)
	write(candidate.ID, "/sparse", recoveryUntil, 60, 100, false)
	write(candidate.ID, "/sparse", recoveryUntil, 40, 650, false)
	workspaceHistory := func(filter sqlc.ListWorkspaceRouteRegressionHistoryParams) []sqlc.ListWorkspaceRouteRegressionHistoryRow {
		t.Helper()
		filter.AppIds = []pgtype.UUID{mustPgUUID(t, app.ID)}
		filter.AccountIds = []pgtype.UUID{mustPgUUID(t, account.ID)}
		rows, err := store.ListWorkspaceRouteRegressionHistory(ctx, filter)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	findWorkspaceOutcome := func(id, outcome string, options sqlc.ListWorkspaceRouteRegressionHistoryParams) {
		t.Helper()
		rows := workspaceHistory(options)
		for _, row := range rows {
			var incident api.RouteMonitorRegressionIncident
			if err := json.Unmarshal(row.Incident, &incident); err != nil {
				t.Fatal(err)
			}
			if incident.ID == id && row.Outcome == outcome && row.AppID == app.ID && row.DeploymentID == candidate.ID {
				if incident.Path == "/checkout" {
					var summary api.RouteRegressionCustomerSummary
					if err := json.Unmarshal(row.CustomerImpact, &summary); err != nil || summary.AffectedCustomers != 1 ||
						strings.Contains(string(row.CustomerImpact), slowTenant.tenantID) || strings.Contains(string(row.CustomerImpact), "customer_id") {
						t.Fatalf("workspace lost the customer counts or exposed identities: %s (%v)", row.CustomerImpact, err)
					}
				}
				return
			}
		}
		t.Fatalf("workspace could not find incident %s with outcome %s in %+v", id, outcome, rows)
	}
	evaluate(slowUntil)
	slowed := read(candidate.ID)
	if len(slowed.Incidents) != 3 {
		t.Fatalf("fixture should open three new regressions: %+v", slowed)
	}
	for _, regression := range slowed.Incidents {
		if regression.Status != "open" {
			t.Fatalf("regression should open on the serving release: %+v", regression)
		}
		findWorkspaceOutcome(regression.ID, "open", sqlc.ListWorkspaceRouteRegressionHistoryParams{
			RouteSearch: regression.Method + " " + regression.Path, ReleasePrefix: candidate.ID[:8], OutcomeFilter: "open",
		})
	}
	operation := uuid.NewString()
	promote(stable.ID, cutover)
	productionMonitorExec(t, pool, `WITH audit AS (
		INSERT INTO deployment_audit (deployment_id, account_id, kind, actor, at, data)
		VALUES ($3, $1, 'deploy.rolled_back', 'synthetic-replay', $5::timestamptz, '{}'::jsonb) RETURNING id
	)
	INSERT INTO deployment_rollbacks (id, account_id, app_id, scope, target_deployment_id, from_deployment_id, trigger, status, requested_at, finished_at, recovery_ms, audit_id)
	SELECT $6, $1, $2, d.scope, d.id, $4, 'manual', 'complete', $5::timestamptz - interval '1 minute', $5, 60000, audit.id
	FROM audit CROSS JOIN deployments d WHERE d.id=$3`, account.ID, app.ID, stable.ID, candidate.ID, cutover, operation)
	readRollback := func(id string) api.RouteRegressionEvidence {
		t.Helper()
		got, err := store.GetRouteRegressionEvidence(ctx, account.ID, app.ID, id)
		if err != nil || got.Rollback == nil || got.Rollback.OperationID != operation ||
			got.Rollback.DeploymentID != stable.ID || !got.Rollback.From.Equal(postFrom) {
			t.Fatalf("missing rollback evidence for %s: %+v (%v)", id, got, err)
		}
		return got
	}
	evaluate(slowUntil.Add(5 * time.Minute))
	for _, regression := range slowed.Incidents {
		findWorkspaceOutcome(regression.ID, "waiting", sqlc.ListWorkspaceRouteRegressionHistoryParams{
			ReleasePrefix: stable.ID[:8], OutcomeFilter: "waiting",
		})
		got := readRollback(regression.ID)
		if got.Rollback.Status != "waiting" || got.Rollback.Comparison != nil || !got.Rollback.Until.Equal(postUntil) {
			t.Fatalf("expected the rollback to wait for settled telemetry: %+v", got.Rollback)
		}
	}

	write(stable.ID, "/checkout", postFrom, 42, 100, false, slowTenant)
	write(stable.ID, "/checkout", postFrom, 100, 100, false, controlTenant)
	write(stable.ID, "/checkout", postFrom, 100, 100, false)
	write(stable.ID, "/checkout", postFrom, 8, 650, false)
	write(stable.ID, "/checkout", postFrom, 200, 900, true, slowTenant)
	write(stable.ID, "/cart", postFrom, 60, 100, false)
	write(stable.ID, "/cart", postFrom, 40, 650, false)
	write(stable.ID, "/sparse", postFrom, 42, 100, false)
	evaluate(postUntil)
	verified := make(map[string]api.RouteRegressionEvidence, len(slowed.Incidents))
	for _, regression := range slowed.Incidents {
		got := readRollback(regression.ID)
		if regression.Path == "/sparse" {
			if got.Rollback.Status != "waiting" || !got.Rollback.FollowUpPending ||
				got.Rollback.Comparison == nil || got.Rollback.Comparison.Window.Requests != 42 {
				t.Fatalf("quiet route should wait for more samples: %+v", got.Rollback)
			}
			continue
		}
		wantStatus, count := "still_regressed", int64(100)
		if regression.Path == "/checkout" {
			wantStatus, count = "recovered", 250
			impact := got.CustomerImpact
			coverage := api.RouteRegressionIdentityCoverage{Requests: 250, AttributedRequests: 200}
			if impact == nil || impact.GroupBy != "tenant" || impact.Status != "available" ||
				impact.ComparableCustomers != 2 || impact.AffectedCustomers != 1 || len(impact.Customers) != 1 ||
				impact.Customers[0].CustomerID != slowTenant.tenantID || impact.Customers[0].RollbackStatus != "unverified" ||
				impact.Affected == nil || *impact.Affected != coverage || impact.Recovery == nil ||
				impact.Recovery.Recovered != 0 || impact.Recovery.Unverified != 1 ||
				impact.Recovery.Coverage == nil || impact.Recovery.Coverage.AttributedRequests != 142 ||
				!got.Rollback.FollowUpPending || len(got.Rollback.Checks) != 1 {
				t.Fatalf("saved customer evidence did not verify the original affected tenant: %+v", impact)
			}
		}
		comparison := got.Rollback.Comparison
		if got.First.Incident.ID != regression.ID || got.Rollback.Status != wantStatus ||
			comparison == nil || comparison.Impact == nil || comparison.Window.Requests != count ||
			len(comparison.Paths) != 2 || got.Rollback.CheckedAt == nil {
			t.Fatalf("rollback should preserve the opening and show %s: %+v", wantStatus, got.Rollback)
		}
		findWorkspaceOutcome(regression.ID, wantStatus, sqlc.ListWorkspaceRouteRegressionHistoryParams{
			RouteSearch: regression.Path, ReleasePrefix: stable.ID[:8], OutcomeFilter: wantStatus,
		})
		verified[regression.ID] = got
	}
	write(stable.ID, "/checkout", postUntil, 76, 100, false, slowTenant)
	evaluate(followUpUntil)
	for _, regression := range slowed.Incidents {
		if regression.Path != "/checkout" {
			continue
		}
		got := readRollback(regression.ID)
		firstCheck := verified[regression.ID]
		if got.Rollback.FollowUpPending || len(got.Rollback.Checks) != 2 ||
			!reflect.DeepEqual(got.Rollback.Comparison, firstCheck.Rollback.Comparison) {
			t.Fatalf("customer follow-up did not preserve confirmed route evidence: %+v", got.Rollback)
		}
		impact := got.CustomerImpact
		if impact.Recovery.Recovered != 1 || impact.Recovery.Unverified != 0 ||
			impact.Customers[0].Rollback.Requests != 118 || impact.Customers[0].RollbackUntil == nil ||
			!impact.Customers[0].RollbackUntil.Equal(followUpUntil) ||
			got.Rollback.Checks[1].Requests == nil || *got.Rollback.Checks[1].Requests != 326 ||
			got.Rollback.Checks[1].CustomerRecovery == nil || got.Rollback.Checks[1].CustomerRecovery.Recovered != 1 {
			t.Fatalf("quiet tenant was not verified across both windows: %+v", got)
		}
		verified[regression.ID] = got
	}
	productionMonitorExec(t, pool, `INSERT INTO request_analytics_coverage_gaps
		(node_name, source_kind, app_id, gap_from, gap_until)
		VALUES ('regression-replay', 'raw', $1, $2, $3)`, app.ID, followUpUntil, gapCheckUntil.Add(-time.Second))
	evaluate(gapCheckUntil)
	for _, regression := range slowed.Incidents {
		if regression.Path != "/sparse" {
			continue
		}
		got := readRollback(regression.ID)
		if got.Rollback.Status != "inconclusive" || got.Rollback.Reason != "incomplete_telemetry" ||
			got.Rollback.FollowUpPending || len(got.Rollback.Checks) != 3 ||
			got.Rollback.Checks[2].Requests != nil || got.Rollback.Comparison.Window.Requests != 42 {
			t.Fatalf("telemetry gap should preserve measured samples and stop verification: %+v", got.Rollback)
		}
		verified[regression.ID] = got
	}

	candidateHistory := workspaceHistory(sqlc.ListWorkspaceRouteRegressionHistoryParams{AffectedRelease: candidate.ID})
	if len(candidateHistory) < len(slowed.Incidents) {
		t.Fatalf("missing retained regressions on the affected release: %+v", candidateHistory)
	}
	for _, row := range candidateHistory {
		if row.DeploymentID != candidate.ID {
			t.Fatalf("affected-release filter included a different release: %+v", row)
		}
	}
	if got := workspaceHistory(sqlc.ListWorkspaceRouteRegressionHistoryParams{AffectedRelease: uuid.NewString()}); len(got) != 0 {
		t.Fatalf("unrelated release returned history: %+v", got)
	}
	historyPage := workspaceHistory(sqlc.ListWorkspaceRouteRegressionHistoryParams{})
	pageAfterFirst := workspaceHistory(sqlc.ListWorkspaceRouteRegressionHistoryParams{RowOffset: 1})
	if len(historyPage) < 3 || len(pageAfterFirst) != len(historyPage)-1 ||
		string(historyPage[1].Incident) != string(pageAfterFirst[0].Incident) {
		t.Fatalf("workspace history is missing a stable page order: first=%d next=%d", len(historyPage), len(pageAfterFirst))
	}
	seenResolved := false
	for _, row := range historyPage {
		switch row.Outcome {
		case "open", "waiting", "still_regressed":
			if seenResolved {
				t.Fatal("unresolved workspace incident ranked after a resolved one")
			}
		default:
			seenResolved = true
		}
	}
	if rows, err := store.ListWorkspaceRouteRegressionHistory(ctx, sqlc.ListWorkspaceRouteRegressionHistoryParams{
		AppIds: []pgtype.UUID{mustPgUUID(t, app.ID)}, AccountIds: []pgtype.UUID{mustPgUUID(t, uuid.NewString())},
	}); err != nil || len(rows) != 0 {
		t.Fatalf("history crossed the authorized app/account pair: %+v (%v)", rows, err)
	}

	productionMonitorClear(t, pool, app.ID)
	if got := readSaved(); !reflect.DeepEqual(got, history) {
		t.Fatalf("expiring request telemetry changed the old investigation: %+v", got)
	}
	for incident, want := range verified {
		if got := readRollback(incident); !reflect.DeepEqual(got, want) {
			t.Fatalf("expiring request telemetry changed the rollback verdict: %+v", got.Rollback)
		}
	}
}
