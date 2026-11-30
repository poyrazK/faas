//go:build !no_pg

package analyticsrollup_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/analyticsrollup"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/requestanalytics"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func TestRegressionImpactRanksSettledHourlyRollups(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	owner, err := store.CreateAccount(ctx, "impact-owner@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	until := time.Now().UTC().Truncate(time.Hour).Add(-time.Hour)
	previous, current := analyticsrollup.ExecutionPathComparisonStarts(until)
	proofStart := previous.Add(-3 * time.Minute)
	seedApp := func(slug string) uuid.UUID {
		t.Helper()
		app, err := store.CreateApp(ctx, state.App{AccountID: owner.ID, Slug: slug})
		if err != nil {
			t.Fatal(err)
		}
		return uuid.MustParse(app.ID)
	}
	app, lost, hidden := seedApp("impact-app"), seedApp("impact-lost"), seedApp("impact-hidden")
	account := uuid.MustParse(owner.ID)
	agg := requestanalytics.NewAggregator(2000)
	add := func(id uuid.UUID, hour time.Time, route string, latency, count int, path string) {
		t.Helper()
		if agg.Add(requestanalytics.Row{
			AccountID: account, AppID: id, ReceivedAt: hour.Add(time.Minute),
			Route: route, Method: "GET", Status: 200, LatencyMS: latency, Count: count, ExecutionPath: path,
		}) != requestanalytics.Added {
			t.Fatalf("rollup dropped for %s", route)
		}
	}
	window := func(id uuid.UUID, hour time.Time, route string, requests, breached int) {
		t.Helper()
		add(id, hour, route, 100, requests-breached, "warm")
		add(id, hour, route, 650, breached, "snapshot_restore")
	}
	window(app, previous, "/checkout", 100_000, 500)
	window(app, current, "/checkout", 100_000, 800)
	window(app, previous, "/reports", 100, 10)
	window(app, current, "/reports", 100, 20)
	window(app, previous, "/doubled-traffic", 1_000, 20)
	window(app, current, "/doubled-traffic", 2_000, 40)
	window(app, previous, "/uncertain", 100, 10)
	window(app, current, "/uncertain", 80, 8)
	add(app, current, "/uncertain", 590, 20, "fresh_boot")
	window(app, current, "/new-route", 100, 60)
	window(app, previous, "/missing-path", 100, 10)
	window(app, current, "/missing-path", 80, 10)
	add(app, current.Add(time.Hour), "/missing-path", 100, 20, "")
	window(lost, previous, "/lost-telemetry", 100, 10)
	window(lost, current, "/lost-telemetry", 100, 30)
	window(hidden, previous, "/hidden-route", 100_000, 100)
	window(hidden, current, "/hidden-route", 100_000, 90_000)
	if err := store.AddRequestAnalyticsRollups(ctx, agg.Take(0, true), []state.RequestAnalyticsCoverage{
		{AppID: app, CoveredSince: proofStart},
		{AppID: lost, CoveredSince: proofStart},
		{AppID: hidden, CoveredSince: proofStart},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO request_analytics_coverage_intervals
		(node_name, source_kind, covered_since, covered_until)
		VALUES ('impact-gateway', 'analytics', $1, $2)`, proofStart, until); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordRequestAnalyticsRollupGaps(ctx, []state.RequestAnalyticsGap{
		{AppID: lost, Minute: current.Add(time.Minute)},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE request_analytics_hours
		SET latency_hist_int4 = latency_hist::int[], latency_hist = NULL
		WHERE app_id = $1 AND dimension = '/checkout' AND bucket_start = $2`, app, previous); err != nil {
		t.Fatal(err)
	}

	known, ambiguous := analyticsrollup.ExecutionPathBudgetBuckets(550)
	rows, err := store.RequestAnalyticsRegressionImpact(ctx, sqlc.RequestAnalyticsRegressionImpactParams{
		// A mismatched owner pair may not expose another app's ranking.
		AppIds:     []pgtype.UUID{state.NewPgtypeUUID(app), state.NewPgtypeUUID(lost), state.NewPgtypeUUID(hidden)},
		AccountIds: []pgtype.UUID{state.NewPgtypeUUID(account), state.NewPgtypeUUID(account), state.NewPgtypeUUID(uuid.New())},
		WindowFrom: state.NewPgtypeTime(previous), CurrentFrom: state.NewPgtypeTime(current), WindowUntil: state.NewPgtypeTime(until),
		BudgetMs: 550, KnownFrom: int32(known), AmbiguousBucket: int32(ambiguous),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 6 || rows[0].Route != "/checkout" || rows[1].Route != "/reports" ||
		rows[2].Route != "/uncertain" || rows[2].Status != "uncertain" || rows[2].CurrentMin != 8 || rows[2].CurrentMax != 28 {
		t.Fatalf("unexpected ranking: %+v", rows)
	}
	if rows[0].ComparedRoutes != 4 || rows[0].InsufficientBaselines != 1 || rows[0].IncompleteTelemetry != 2 {
		t.Fatalf("unexpected coverage totals: %+v", rows[0])
	}
	status := map[string]string{}
	for _, row := range rows {
		status[row.Route] = row.Status
	}
	if status["/new-route"] != "insufficient_baseline" || status["/missing-path"] != "incomplete_telemetry" ||
		status["/lost-telemetry"] != "incomplete_telemetry" || status["/doubled-traffic"] != "" || status["/hidden-route"] != "" {
		t.Fatalf("incorrect route statuses: %v", status)
	}

	read, err := store.ReadExecutionPathHistory(ctx, sqlc.RequestAnalyticsExecutionPathHoursParams{
		AppID: state.NewPgtypeUUID(app), AccountID: state.NewPgtypeUUID(account),
		Route: "/checkout", Method: "GET", WindowFrom: state.NewPgtypeTime(previous), WindowUntil: state.NewPgtypeTime(until),
	}, previous, current)
	if err != nil {
		t.Fatal(err)
	}
	detail := analyticsrollup.ExecutionPathHistory(read.Hours, previous, until, 550)
	if !read.PreviousCovered || !read.CurrentCovered ||
		rows[0].PreviousMin != detail.Previous.Total.OverBudgetMin || rows[0].PreviousMax != detail.Previous.Total.OverBudgetMax ||
		rows[0].CurrentMin != detail.Current.Total.OverBudgetMin || rows[0].CurrentMax != detail.Current.Total.OverBudgetMax {
		t.Fatalf("workspace and popup must agree: row=%+v previous=%+v current=%+v", rows[0], detail.Previous, detail.Current)
	}
}
