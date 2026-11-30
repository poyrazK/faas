//go:build !no_pg

package state

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func TestRouteMonitorRegressionObservationsCompareEligibleWindows(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	app, account, release, otherRelease := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	until := time.Now().UTC().Truncate(15 * time.Minute)
	currentFrom := until.Add(-15 * time.Minute)
	baselineFrom := currentFrom.Add(-15 * time.Minute)
	insert := func(deployment uuid.UUID, method string, at time.Time, count, latency int, pinned, refused, longLived bool) {
		t.Helper()
		_, err := pool.Exec(ctx, `INSERT INTO request_telemetry
		  (account_id, app_id, deployment_id, route, method, status, count, latency_ms, received_at,
		   deployment_pinned, platform_refusal, long_lived)
		  VALUES ($1,$2,$3,'POST /checkout',$4,200,$5,$6,$7,$8,$9,$10)`,
			account, app, deployment, method, count, latency, at, pinned, refused, longLived)
		if err != nil {
			t.Fatal(err)
		}
	}
	insert(release, "POST", baselineFrom, 90, 100, false, false, false)
	insert(release, "POST", baselineFrom, 10, 650, false, false, false)
	insert(release, "POST", currentFrom, 150, 100, false, false, false)
	insert(release, "POST", currentFrom, 45, 650, false, false, false)
	insert(release, "POST", currentFrom, 5, 560, false, false, false)
	insert(release, "POST", currentFrom, 200, 650, true, false, false)
	insert(release, "POST", currentFrom, 200, 650, false, true, false)
	insert(release, "POST", currentFrom, 200, 650, false, false, true)
	insert(otherRelease, "POST", currentFrom, 200, 650, false, false, false)
	insert(release, "GET", currentFrom, 200, 650, false, false, false)
	insert(release, "POST", until, 200, 650, false, false, false)

	rows, err := sqlc.New().RouteMonitorRegressionObservations(ctx, pool, sqlc.RouteMonitorRegressionObservationsParams{
		AppID: app.String(), AccountID: account.String(), DeploymentID: release.String(),
		Routes:       []byte(`[{"method":"POST","path":"/checkout","budget_ms":555,"ambiguous_upper":560}]`),
		BaselineFrom: NewPgtypeTime(baselineFrom), CurrentFrom: NewPgtypeTime(currentFrom), WindowUntil: NewPgtypeTime(until),
	})
	if err != nil || len(rows) != 1 {
		t.Fatalf("unexpected observations: %+v (%v)", rows, err)
	}
	got := rows[0]
	if got.Truncated || got.BaselineRequests != 100 || got.BaselineMin != 10 || got.BaselineMax != 10 ||
		got.CurrentRequests != 200 || got.CurrentMin != 45 || got.CurrentMax != 50 {
		t.Fatalf("window population or ambiguous histogram bucket was wrong: %+v", got)
	}
}
