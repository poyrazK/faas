package routemonitor

import (
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// RegressionState persists a compact healthy reference for each latency
// budget alongside the customer-facing shadow evaluation. References are
// indexed by monitor route order, which is fixed within a saved revision.
type RegressionState struct {
	api.RouteMonitorRegressionShadow
	HealthyWindows []RegressionHealthyWindow `json:"healthy_windows,omitempty"`
}

type RegressionHealthyWindow struct {
	RouteIndex int                              `json:"route_index"`
	BudgetMS   int64                            `json:"budget_ms"`
	Window     api.RouteMonitorRegressionWindow `json:"window"`
}

const promotionReferenceMaxAge = time.Hour

// FirstSettledRegressionWindow returns the end of the first full block after anchor.
func FirstSettledRegressionWindow(anchor time.Time) time.Time {
	start := anchor.UTC().Truncate(RegressionWindow)
	if start.Before(anchor) {
		start = start.Add(RegressionWindow)
	}
	return start.Add(RegressionWindow)
}

// UpdateRegressionState uses the most recent healthy production sample of the
// same route budget for the first full window after a serving release change.
// Subsequent windows retain an incident's opening reference until recovery.
func UpdateRegressionState(prior RegressionState, report api.RouteMonitorReport, until time.Time, status string, observations []RegressionObservation) RegressionState {
	sameRevision := prior.Revision == report.Revision
	sameScope := sameRevision && prior.DeploymentID == report.DeploymentID
	if sameScope && !until.After(prior.WindowUntil) {
		return prior
	}

	indexes := make(map[[2]string]int, len(report.Routes))
	for i, finding := range report.Routes {
		indexes[[2]string{finding.Route.Method, finding.Route.Path}] = i
	}
	anchor := report.ObservationAnchor
	afterPromotion := !sameScope && sameRevision && prior.DeploymentID != "" && anchor != nil &&
		until.Equal(FirstSettledRegressionWindow(*anchor))
	if afterPromotion {
		observations = slices.Clone(observations)
		references := make(map[int]RegressionHealthyWindow, len(prior.HealthyWindows))
		for _, saved := range prior.HealthyWindows {
			if !saved.Window.Until.After(*anchor) && !saved.Window.Until.Before(anchor.Add(-promotionReferenceMaxAge)) {
				references[saved.RouteIndex] = saved
			}
		}
		for i, observation := range observations {
			index, ok := indexes[[2]string{observation.Route.Method, observation.Route.Path}]
			saved, exists := references[index]
			if ok && exists && saved.BudgetMS == observation.Route.MaxP95MS {
				observations[i].Baseline = saved.Window
				observations[i].BaselineDeploymentID = prior.DeploymentID
			}
		}
	}

	next := RegressionState{
		RouteMonitorRegressionShadow: EvaluateRegressionShadow(prior.RouteMonitorRegressionShadow, report, until, status, observations),
	}
	if sameScope {
		next.HealthyWindows = slices.Clone(prior.HealthyWindows)
	}
	for _, observation := range observations {
		if observation.Current.Requests < regressionMinRequests || observation.Current.BreachMax > observation.Current.Requests/20 {
			continue
		}
		route := observation.Route
		index, ok := indexes[[2]string{route.Method, route.Path}]
		if !ok || slices.ContainsFunc(next.Incidents, func(i api.RouteMonitorRegressionIncident) bool {
			return i.Method == route.Method && i.Path == route.Path && i.Status == "open"
		}) {
			continue
		}
		saved := RegressionHealthyWindow{RouteIndex: index, BudgetMS: route.MaxP95MS, Window: observation.Current}
		position := slices.IndexFunc(next.HealthyWindows, func(s RegressionHealthyWindow) bool { return s.RouteIndex == index })
		if position < 0 {
			next.HealthyWindows = append(next.HealthyWindows, saved)
		} else {
			next.HealthyWindows[position] = saved
		}
	}
	return next
}
