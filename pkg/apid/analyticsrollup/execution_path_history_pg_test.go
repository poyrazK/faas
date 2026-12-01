//go:build !no_pg

package analyticsrollup_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/analyticsrollup"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/requestanalytics"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func TestExecutionPathHistoryUsesRetainedHourlyRollups(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	account, err := store.CreateAccount(ctx, "path-history@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "path-history"})
	if err != nil {
		t.Fatal(err)
	}
	accountID, appID := uuid.MustParse(account.ID), uuid.MustParse(app.ID)
	until := time.Now().UTC().Truncate(time.Hour)
	from := until.Add(-7 * 24 * time.Hour)
	hour := until.Add(-4 * 24 * time.Hour)
	agg := requestanalytics.NewAggregator(100)
	row := requestanalytics.Row{
		AppID: appID, AccountID: accountID, DeploymentID: uuid.New(),
		ReceivedAt: hour.Add(12 * time.Minute), Route: "/orders", Method: "GET",
		ColdBoot: true, Status: 200, LatencyMS: 600, Count: 80, ExecutionPath: "snapshot_restore",
	}
	if agg.Add(row) != requestanalytics.Added {
		t.Fatal("add restore")
	}
	// Another method and another route in the same app must stay out.
	row.Method, row.ExecutionPath, row.Count = "POST", "warm", 5
	if agg.Add(row) != requestanalytics.Added {
		t.Fatal("add other method")
	}
	row.Route, row.Method = "/other", "GET"
	if agg.Add(row) != requestanalytics.Added {
		t.Fatal("add other route")
	}
	if err := store.AddRequestAnalyticsRollups(ctx, agg.Take(0, true), nil); err != nil {
		t.Fatal(err)
	}
	var pathMinutes int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM request_analytics_minutes WHERE app_id = $1 AND dimension_kind LIKE 'route_path_%'", appID).Scan(&pathMinutes); err != nil || pathMinutes != 0 {
		t.Fatalf("execution path rows are hourly only, minutes=%d err=%v", pathMinutes, err)
	}
	rows, err := store.RequestAnalyticsExecutionPathHours(ctx, sqlc.RequestAnalyticsExecutionPathHoursParams{
		AppID: state.NewPgtypeUUID(appID), AccountID: state.NewPgtypeUUID(accountID), Route: "/orders",
		Method: "GET", WindowFrom: state.NewPgtypeTime(from), WindowUntil: state.NewPgtypeTime(until),
	})
	if err != nil {
		t.Fatal(err)
	}
	history := analyticsrollup.ExecutionPathHistory(rows, from, until, 500)
	point := history.Hours[int(hour.Sub(from)/time.Hour)]
	if len(rows) != 2 || point.Total.Requests != 80 || point.PathRequests != 80 ||
		!point.PathCoverageComplete || point.Total.OverBudgetMin != 80 || point.Paths[1].Requests != 80 {
		t.Fatalf("hourly path history = %+v from %d groups", point, len(rows))
	}
}
