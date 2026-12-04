package routemonitor

import (
	"cmp"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const RegressionWindow = 15 * time.Minute

// Review these thresholds using shadow findings before enabling delivery.
const (
	regressionMinRequests = 100
	regressionMinExcess   = 10
	regressionMinRate     = 0.02
)

type RegressionObservation struct {
	BaselineDeploymentID string
	Route                api.RouteMonitorRoute
	Baseline             api.RouteMonitorRegressionWindow
	Current              api.RouteMonitorRegressionWindow
}

// RegressionWindowEnd returns the end of the latest complete, settled block.
func RegressionWindowEnd(now time.Time) time.Time {
	return now.UTC().Add(-api.RequestAnalyticsSettleLag).Truncate(RegressionWindow)
}

// CompareRegressionWindows judges the conservative bounds for the current
// window at its actual traffic volume against the same saved route budget.
func CompareRegressionWindows(baseline, current api.RouteMonitorRegressionWindow) (api.RouteRegressionImpact, string) {
	if baseline.Requests < regressionMinRequests || current.Requests < regressionMinRequests {
		return api.RouteRegressionImpact{}, "insufficient_requests"
	}
	scale := float64(current.Requests) / float64(baseline.Requests)
	expectedMin := min(float64(current.Requests), float64(baseline.BreachMin)*scale)
	expectedMax := min(float64(current.Requests), float64(baseline.BreachMax)*scale)
	impact := api.RouteRegressionImpact{
		ExpectedMin: expectedMin, ExpectedMax: expectedMax,
		ExcessMin: float64(current.BreachMin) - expectedMax,
		ExcessMax: float64(current.BreachMax) - expectedMin,
	}
	threshold := max(regressionMinExcess, regressionMinRate*float64(current.Requests))
	switch {
	case impact.ExcessMin >= threshold:
		return impact, "still_regressed"
	case impact.ExcessMax < threshold:
		return impact, "recovered"
	default:
		return impact, "uncertain_breach_count"
	}
}

// EvaluateRegressionShadow updates at most one incident per monitored route.
// It keeps the opening baseline for an open incident so a sustained slowdown
// cannot become its own baseline. Unknown observations preserve prior evidence.
func EvaluateRegressionShadow(prior api.RouteMonitorRegressionShadow, report api.RouteMonitorReport, until time.Time, status string, observations []RegressionObservation) api.RouteMonitorRegressionShadow {
	if prior.DeploymentID != report.DeploymentID || prior.Revision != report.Revision {
		prior = api.RouteMonitorRegressionShadow{}
	}
	if !until.After(prior.WindowUntil) {
		return prior
	}
	next := api.RouteMonitorRegressionShadow{
		DeploymentID: report.DeploymentID, Revision: report.Revision,
		EvaluatedAt: report.CheckedAt, WindowUntil: until, Status: status,
		Incidents: append([]api.RouteMonitorRegressionIncident{}, prior.Incidents...),
	}
	for _, observation := range observations {
		route := observation.Route
		index := slices.IndexFunc(next.Incidents, func(incident api.RouteMonitorRegressionIncident) bool {
			return incident.Method == route.Method && incident.Path == route.Path
		})
		open := index >= 0 && next.Incidents[index].Status == "open"
		baseline, current := observation.Baseline, observation.Current
		baselineDeployment := observation.BaselineDeploymentID
		if open {
			baseline = next.Incidents[index].Baseline
			baselineDeployment = next.Incidents[index].BaselineDeploymentID
		}
		impact, result := CompareRegressionWindows(baseline, current)
		if result == "insufficient_requests" {
			continue
		}
		next.ScoredRoutes++
		if !open && result != "still_regressed" {
			continue
		}
		incident := api.RouteMonitorRegressionIncident{
			Method: route.Method, Path: route.Path, BudgetMS: route.MaxP95MS,
			Status: "open", Baseline: baseline, Current: current, BaselineDeploymentID: baselineDeployment,
			ExpectedMin: impact.ExpectedMin, ExpectedMax: impact.ExpectedMax,
			ExcessMin: impact.ExcessMin, ExcessMax: impact.ExcessMax,
		}
		if open {
			incident.ID, incident.OpenedAt = next.Incidents[index].ID, next.Incidents[index].OpenedAt
			if result == "recovered" {
				incident.Status = "recovered"
			}
		} else {
			incident.ID, incident.OpenedAt = uuid.NewString(), report.CheckedAt
		}
		if index < 0 {
			next.Incidents = append(next.Incidents, incident)
		} else {
			next.Incidents[index] = incident
		}
	}
	slices.SortFunc(next.Incidents, func(a, b api.RouteMonitorRegressionIncident) int {
		return cmp.Or(cmp.Compare(a.Status, b.Status),
			cmp.Compare(b.ExcessMin, a.ExcessMin), cmp.Compare(a.Method, b.Method), cmp.Compare(a.Path, b.Path))
	})
	return next
}
