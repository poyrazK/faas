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
	// Promotion carries the previous release's references across a release
	// change until each route's first scored window, so a gap in that first
	// window cannot turn the comparison into the new release against itself.
	Promotion *RegressionPromotion `json:"promotion,omitempty"`
}

type RegressionHealthyWindow struct {
	RouteIndex int                              `json:"route_index"`
	BudgetMS   int64                            `json:"budget_ms"`
	Window     api.RouteMonitorRegressionWindow `json:"window"`
	// DeploymentID names the release a carried reference came from when it
	// is older than the promotion's DeploymentID (two releases within the hour).
	DeploymentID string `json:"deployment_id,omitempty"`
}

// RegressionPromotion is the previous release's healthy references still
// waiting for a scored window of the new release.
type RegressionPromotion struct {
	DeploymentID string                    `json:"deployment_id"`
	Anchor       time.Time                 `json:"anchor"`
	Windows      []RegressionHealthyWindow `json:"windows"`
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
// same route budget for each route's first scored full window after a serving
// release change, within promotionReferenceMaxAge of the change. Subsequent
// windows retain an incident's opening reference until recovery.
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
	promotion := carryPromotion(prior, report, until, sameScope, sameRevision)
	if promotion != nil && !until.Before(FirstSettledRegressionWindow(promotion.Anchor)) {
		observations = applyPromotion(promotion, indexes, observations)
		if len(promotion.Windows) == 0 {
			promotion = nil
		}
	}

	next := RegressionState{
		RouteMonitorRegressionShadow: EvaluateRegressionShadow(prior.RouteMonitorRegressionShadow, report, until, status, observations),
		Promotion:                    promotion,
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

// carryPromotion returns the previous release's references that may still be
// compared with the new release at this evaluation, or nil. They are captured
// when the serving deployment changes under the same monitor revision and
// expire promotionReferenceMaxAge after the change.
func carryPromotion(prior RegressionState, report api.RouteMonitorReport, until time.Time, sameScope, sameRevision bool) *RegressionPromotion {
	var promotion *RegressionPromotion
	switch {
	case sameScope && prior.Promotion != nil:
		promotion = &RegressionPromotion{
			DeploymentID: prior.Promotion.DeploymentID,
			Anchor:       prior.Promotion.Anchor,
			Windows:      slices.Clone(prior.Promotion.Windows),
		}
	case !sameScope && sameRevision && prior.DeploymentID != "" && report.ObservationAnchor != nil:
		anchor := *report.ObservationAnchor
		promotion = &RegressionPromotion{DeploymentID: prior.DeploymentID, Anchor: anchor}
		eligible := func(saved RegressionHealthyWindow) bool {
			return !saved.Window.Until.After(anchor) && !saved.Window.Until.Before(anchor.Add(-promotionReferenceMaxAge))
		}
		// A release replaced before its own routes were scored hands on the
		// references it was still waiting to use, attributed to their release.
		var inherited []RegressionHealthyWindow
		if prior.Promotion != nil {
			for _, saved := range prior.Promotion.Windows {
				if eligible(saved) {
					inherited = append(inherited, saved)
				}
			}
		}
		for _, saved := range prior.HealthyWindows {
			if eligible(saved) {
				promotion.Windows = append(promotion.Windows, saved)
			}
		}
		// The middle release's own healthy window, when it has one, is newer.
		for _, saved := range inherited {
			if !slices.ContainsFunc(promotion.Windows, func(s RegressionHealthyWindow) bool { return s.RouteIndex == saved.RouteIndex }) {
				if saved.DeploymentID == "" {
					saved.DeploymentID = prior.Promotion.DeploymentID
				}
				promotion.Windows = append(promotion.Windows, saved)
			}
		}
	}
	if promotion == nil || len(promotion.Windows) == 0 || until.After(promotion.Anchor.Add(promotionReferenceMaxAge)) {
		return nil
	}
	return promotion
}

// applyPromotion compares each matching route with the previous release's
// reference. A route's reference is used up once its window has enough
// requests to be scored; a sparse window keeps it for the next one.
func applyPromotion(promotion *RegressionPromotion, indexes map[[2]string]int, observations []RegressionObservation) []RegressionObservation {
	observations = slices.Clone(observations)
	for i, observation := range observations {
		index, ok := indexes[[2]string{observation.Route.Method, observation.Route.Path}]
		position := slices.IndexFunc(promotion.Windows, func(s RegressionHealthyWindow) bool { return s.RouteIndex == index })
		if !ok || position < 0 || promotion.Windows[position].BudgetMS != observation.Route.MaxP95MS {
			continue
		}
		saved := promotion.Windows[position]
		observations[i].Baseline = saved.Window
		observations[i].BaselineDeploymentID = promotion.DeploymentID
		if saved.DeploymentID != "" {
			observations[i].BaselineDeploymentID = saved.DeploymentID
		}
		if observation.Current.Requests >= regressionMinRequests {
			promotion.Windows = slices.Delete(promotion.Windows, position, position+1)
		}
	}
	return observations
}
