//go:build !no_pg

package analyticsrollup_test

import (
	"math"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func TestCanaryImpactMatchesProductionMinutesAndWeightsStableRates(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	account, app, canary, stable := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	start := time.Now().UTC().Truncate(time.Hour).Add(-time.Hour)
	insert := func(deployment uuid.UUID, minute int, route, method string, count, latency int, pinned, refused, longLived bool) {
		t.Helper()
		_, err := pool.Exec(ctx, `INSERT INTO request_telemetry
			(account_id, app_id, deployment_id, route, method, status, count, latency_ms, received_at,
			 deployment_pinned, platform_refusal, long_lived)
			VALUES ($1,$2,$3,$4,$5,200,$6,$7,$8,$9,$10,$11)`,
			account, app, deployment, route, method, count, latency, start.Add(time.Duration(minute)*time.Minute),
			pinned, refused, longLived)
		if err != nil {
			t.Fatal(err)
		}
	}
	add := func(deployment uuid.UUID, minute, count, latency int) {
		t.Helper()
		insert(deployment, minute, "POST /checkout", "POST", count, latency, false, false, false)
	}
	add(stable, 0, 980, 100)
	add(stable, 0, 20, 650)
	add(canary, 0, 95, 100)
	add(canary, 0, 5, 650)
	add(stable, 2, 1980, 100)
	add(stable, 2, 20, 650)
	add(canary, 2, 1845, 100)
	add(canary, 2, 50, 650)
	add(canary, 2, 5, 560)    // a retained bucket can straddle a 555 ms budget
	add(canary, 1, 100, 1000) // canary-only minute inside the two matched minutes
	add(stable, 3, 900, 1000) // stable-only minute
	insert(canary, 2, "POST /checkout", "POST", 2000, 1000, true, false, false)
	insert(canary, 2, "POST /checkout", "POST", 2000, 1000, false, true, false)
	insert(stable, 2, "POST /checkout", "POST", 2000, 1000, false, false, true)
	insert(canary, 0, "/countries", "GET", 40, 650, false, false, false)
	insert(stable, 0, "/countries", "HEAD", 40, 100, false, false, false)

	arg := sqlc.RequestTelemetryCanaryImpactParams{
		AppID: state.NewPgtypeUUID(app), AccountID: state.NewPgtypeUUID(account),
		CanaryID: state.NewPgtypeUUID(canary), StableID: state.NewPgtypeUUID(stable),
		WindowFrom: state.NewPgtypeTime(start), WindowUntil: state.NewPgtypeTime(start.Add(4 * time.Minute)),
		BudgetMs: 555, AmbiguousUpper: int32(api.RequestTelemetryLatencyBucketUpperBound(555)),
		MinRequests: api.RouteHealthMinRequests,
	}
	q := sqlc.New()
	rows, err := q.RequestTelemetryCanaryImpact(ctx, pool, arg)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Route != "POST /checkout" || rows[0].Status != "increase" ||
		rows[1].Status != "insufficient_samples" || rows[1].CanaryRequests != 0 {
		t.Fatalf("unexpected comparison rows: %+v", rows)
	}
	first := rows[0]
	if first.ObservedCanaryRequests != 2100 || first.CanaryRequests != 2000 || first.StableRequests != 3000 ||
		first.CanaryMin != 55 || first.CanaryMax != 60 || len(first.MatchedMinutes) != 2 ||
		math.Abs(first.ExpectedMin-21) > 1e-9 || math.Abs(first.ExpectedMax-21) > 1e-9 ||
		math.Abs(first.ImpactMin-34) > 1e-9 || math.Abs(first.ImpactMax-39) > 1e-9 {
		t.Fatalf("wrong matched-minute impact: %+v", first)
	}

	for _, side := range []struct {
		id       pgtype.UUID
		requests int64
	}{{arg.CanaryID, 2000}, {arg.StableID, 3000}} {
		timings, err := q.RequestTelemetryExecutionPaths(ctx, pool, sqlc.RequestTelemetryExecutionPathsParams{
			AppID: arg.AppID, AccountID: arg.AccountID, DeploymentID: side.id, BudgetMs: arg.BudgetMs,
			Route: first.Route, Method: first.Method, ReceivedFrom: arg.WindowFrom, ReceivedUntil: arg.WindowUntil,
			MatchedMinutes: first.MatchedMinutes,
		})
		if err != nil || len(timings) != 1 || timings[0].Requests != side.requests {
			t.Fatalf("timing drill-down should cover the exact matched minutes: %+v %v", timings, err)
		}
	}
}
