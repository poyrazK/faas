//go:build !no_pg

package state_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func TestWorkspaceRouteRegressionsRankRecentAuthorizedFindings(t *testing.T) {
	t.Setenv("FAAS_ROUTE_MONITOR_REGRESSION_SHADOW", "1")
	ctx := t.Context()
	pool, store, account, app, prior, serving := productionMonitorPG(t)
	cfg, err := store.GetRouteMonitor(ctx, account.ID, app.ID)
	if err != nil {
		t.Fatal(err)
	}
	end := time.Now().UTC().Truncate(15 * time.Minute)
	finding := func(id, status string, until time.Time, excess float64) api.RouteMonitorRegressionIncident {
		return api.RouteMonitorRegressionIncident{
			ID: id, Status: status, ExcessMin: excess, Current: api.RouteMonitorRegressionWindow{Until: until},
		}
	}
	body, err := json.Marshal(api.RouteMonitorRegressionShadow{
		Revision: cfg.Revision, DeploymentID: serving.ID,
		Incidents: []api.RouteMonitorRegressionIncident{
			finding("low", "open", end, 12), finding("high", "open", end, 62),
			finding("stale", "open", end.Add(-30*time.Minute), 95),
			finding("recovered", "recovered", end, 70),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	productionMonitorExec(t, pool, "UPDATE route_monitors SET last_deployment_id=$2, regression_shadow=$3::jsonb WHERE app_id=$1", app.ID, serving.ID, body)
	arg := sqlc.ListWorkspaceRouteRegressionsParams{
		AppIds: []pgtype.UUID{mustPgUUID(t, app.ID)}, AccountIds: []pgtype.UUID{mustPgUUID(t, account.ID)},
		Since: state.NewPgtypeTime(end.Add(-15 * time.Minute)),
	}
	rows, err := store.ListWorkspaceRouteRegressions(ctx, arg)
	if err != nil || len(rows) != 2 {
		t.Fatalf("expected two open findings: %+v %v", rows, err)
	}
	for i, id := range []string{"high", "low"} {
		var parsed api.RouteMonitorRegressionIncident
		if err := json.Unmarshal(rows[i].Incident, &parsed); err != nil || parsed.ID != id || rows[i].DeploymentID != serving.ID {
			t.Fatalf("rank %d = %+v (%v), want %s", i, parsed, err, id)
		}
	}
	wrongAccount := arg
	wrongAccount.AccountIds = []pgtype.UUID{mustPgUUID(t, prior.ID)}
	if rows, err := store.ListWorkspaceRouteRegressions(ctx, wrongAccount); err != nil || len(rows) != 0 {
		t.Fatalf("unexpected findings outside the authorized app/account pair: %+v %v", rows, err)
	}
	productionMonitorExec(t, pool, "UPDATE route_monitors SET revision=revision+1 WHERE app_id=$1", app.ID)
	if rows, err := store.ListWorkspaceRouteRegressions(ctx, arg); err != nil || len(rows) != 0 {
		t.Fatalf("unexpected findings from an earlier monitor revision: %+v %v", rows, err)
	}
}
