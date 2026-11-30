package state

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routemonitor"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type routeRegressionIdentityWindow struct {
	routeRegressionEvidenceWindow
	AmbiguousUpper int `json:"ambiguous_upper"`
}

func regressionIdentityWindow(incident api.RouteMonitorRegressionIncident, deployment string, window api.RouteMonitorRegressionWindow, key int) routeRegressionIdentityWindow {
	return routeRegressionIdentityWindow{
		routeRegressionEvidenceWindow: routeRegressionEvidenceWindow{
			Key: int32(key), DeploymentID: deployment, From: window.From, Until: window.Until,
			Route: incident.Method + " " + incident.Path, Method: incident.Method, Budget: incident.BudgetMS,
		},
		AmbiguousUpper: api.RequestTelemetryLatencyBucketUpperBound(int(incident.BudgetMS)),
	}
}

type routeRegressionIdentitySamples map[string]api.RouteRegressionCustomerSample

func (samples routeRegressionIdentitySamples) coverage(window api.RouteMonitorRegressionWindow) (api.RouteRegressionIdentityCoverage, bool) {
	var result api.RouteRegressionIdentityCoverage
	var low, high int64
	for id, sample := range samples {
		result.Requests += sample.Requests
		low += sample.BreachMin
		high += sample.BreachMax
		if id != "" {
			result.AttributedRequests += sample.Requests
		}
	}
	return result, result.Requests == window.Requests && low == window.BreachMin && high == window.BreachMax
}

func readRegressionIdentitySamples(ctx context.Context, db sqlc.DBTX, accountID, appID pgtype.UUID, groupBy string, windows []routeRegressionIdentityWindow) ([]routeRegressionIdentitySamples, error) {
	body, err := json.Marshal(windows)
	if err != nil {
		return nil, err
	}
	rows, err := sqlc.New().RouteRegressionCustomerSamples(ctx, db, sqlc.RouteRegressionCustomerSamplesParams{
		Windows: body, GroupBy: groupBy, AccountID: accountID, AppID: appID,
	})
	if err != nil {
		return nil, err
	}
	out := make([]routeRegressionIdentitySamples, len(windows))
	for _, row := range rows {
		if out[row.WindowKey] == nil {
			out[row.WindowKey] = make(routeRegressionIdentitySamples)
		}
		out[row.WindowKey][row.CustomerID] = api.RouteRegressionCustomerSample{
			Requests: row.Requests, BreachMin: row.BreachMin, BreachMax: row.BreachMax,
		}
	}
	return out, nil
}

func captureOpeningRegressionCustomers(ctx context.Context, db sqlc.DBTX, accountID, appID pgtype.UUID, groupBy string, opening []*api.RouteRegressionEvidence) error {
	if len(opening) == 0 || groupBy != "tenant" && groupBy != "consumer" {
		return nil
	}
	windows := make([]routeRegressionIdentityWindow, 0, len(opening)*2)
	for _, saved := range opening {
		incident := saved.First.Incident
		baseline := incident.BaselineDeploymentID
		if baseline == "" {
			baseline = saved.DeploymentID
		}
		key := len(windows)
		windows = append(windows, regressionIdentityWindow(incident, baseline, incident.Baseline, key),
			regressionIdentityWindow(incident, saved.DeploymentID, incident.Current, key+1))
	}
	samples, err := readRegressionIdentitySamples(ctx, db, accountID, appID, groupBy, windows)
	if err != nil {
		return err
	}
	for i, saved := range opening {
		baseline, affected := samples[i*2], samples[i*2+1]
		incident := saved.First.Incident
		baselineCoverage, baselineOK := baseline.coverage(incident.Baseline)
		affectedCoverage, affectedOK := affected.coverage(incident.Current)
		if baselineOK && affectedOK {
			saved.CustomerImpact = routemonitor.RegressionCustomerImpact(groupBy, baseline, affected, baselineCoverage, affectedCoverage)
		} else {
			saved.CustomerImpact = &api.RouteRegressionCustomerImpact{RouteRegressionCustomerSummary: api.RouteRegressionCustomerSummary{
				GroupBy: groupBy, Status: "unavailable",
			}}
		}
	}
	return nil
}

type rollbackCustomerCheck struct {
	evidence *api.RouteRegressionEvidence
	window   api.RouteMonitorRegressionWindow
	final    bool
}

func captureRollbackRegressionCustomers(ctx context.Context, db sqlc.DBTX, accountID, appID pgtype.UUID, groupBy string, checks []rollbackCustomerCheck) error {
	var tracked []rollbackCustomerCheck
	var windows []routeRegressionIdentityWindow
	for _, check := range checks {
		saved := check.evidence
		impact := saved.CustomerImpact
		if impact == nil || impact.Status != "available" || impact.Recovery != nil && !routemonitor.RegressionCustomersPending(impact) {
			continue
		}
		if impact.GroupBy != groupBy {
			routemonitor.VerifyRegressionCustomers(impact, nil, nil, nil, "grouping_changed")
			continue
		}
		tracked = append(tracked, check)
		windows = append(windows, regressionIdentityWindow(saved.First.Incident, saved.Rollback.DeploymentID, check.window, len(windows)))
	}
	if len(tracked) == 0 {
		return nil
	}
	samples, err := readRegressionIdentitySamples(ctx, db, accountID, appID, groupBy, windows)
	if err != nil {
		return err
	}
	for i, check := range tracked {
		coverage, ok := samples[i].coverage(check.window)
		if ok {
			routemonitor.VerifyRegressionCustomers(check.evidence.CustomerImpact, samples[i], &coverage, &check.window.Until, "")
		} else {
			routemonitor.VerifyRegressionCustomers(check.evidence.CustomerImpact, nil, nil, nil, "window_unavailable")
		}
	}
	return nil
}
