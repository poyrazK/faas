package mcpmanagement

import (
	"context"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Freshness concerns a live recommendation only. A retained observation can
// still be the correct historical baseline for a later verification.
type incidentFreshness struct {
	Status           string     `json:"status"`
	FreshUntil       time.Time  `json:"fresh_until"`
	RemainingSeconds int64      `json:"remaining_seconds"`
	RefreshedFrom    *time.Time `json:"refreshed_from,omitempty"`
}

func incidentWindowFreshness(end, now time.Time) *incidentFreshness {
	f := &incidentFreshness{Status: "current", FreshUntil: end.UTC().Add(api.AppHealthEvidenceMaxAge)}
	switch {
	case end.IsZero() || now.Before(end):
		f.Status = "invalid"
	case now.After(f.FreshUntil):
		f.Status = "expired"
	default:
		f.RemainingSeconds = int64(f.FreshUntil.Sub(now) / time.Second)
	}
	return f
}

// An explicit current read pins the closed minute and serving set together.
// When refreshing a finding, only the minute may advance. Avoid reading any
// request samples if the selected app, environment or release has changed.
func (m *management) currentIncidentWindow(ctx context.Context, out *scopedIncidentBundle, args scopedIncidentArgs, previous time.Time) (RouteFindingWindow, *api.AppHealthResponse, time.Time, error) {
	var empty RouteFindingWindow
	if !m.requestReadAllowed(args.App, out.AppID) {
		return empty, nil, time.Time{}, invalid("request_access_denied", "current route capture requires request diagnostic consent")
	}
	if (args.ExpectedAppID != "" && args.ExpectedAppID != out.AppID) || (args.EnvironmentID != "" && args.EnvironmentID != out.EnvironmentID) {
		return empty, nil, time.Time{}, invalid("identity_changed", "the original incident target changed")
	}
	environmentID := out.EnvironmentID
	health := m.readScopedIncidentHealth(ctx, out, args.Environment)
	now := time.Now().UTC()
	if !health.Current(now) || !validServingDeploymentIDs(health.ServingDeploymentIDs) || health.EnvironmentID != environmentID ||
		health.ProjectID != "" && health.ProjectID != out.ProjectID {
		return empty, nil, time.Time{}, invalid("scoped_health_unavailable", "current scoped health and serving releases are required")
	}
	serving := sortedDeploymentIDs(health.ServingDeploymentIDs)
	if !previous.IsZero() && !slices.Equal(serving, sortedDeploymentIDs(args.ServingDeploymentIDs)) {
		return empty, nil, time.Time{}, invalid(routeServingReleasesChanged, "serving releases changed since the original finding. Scan again")
	}
	end := api.DebugRouteClientWindowEnd(now)
	if end.Before(previous) {
		return empty, nil, time.Time{}, invalid("invalid_argument", "the selected finding is newer than the latest closed client window")
	}
	return RouteFindingWindow{WindowEnd: end.Format(time.RFC3339), ServingDeploymentIDs: serving, EnvironmentID: out.EnvironmentID}, &health, end, nil
}

func (b *scopedIncidentBundle) currentRouteCapture(a appArgs, compact bool) *Recovery {
	r, baseline := b.Route, b.VerificationBaseline
	if r == nil || baseline == nil || b.RequestWindow == nil || !r.Selector.Valid() {
		return nil
	}
	window := RouteFindingWindow{WindowEnd: b.RequestWindow.End.UTC().Format(time.RFC3339), EnvironmentID: b.EnvironmentID}
	switch {
	case r.Latency != nil && baseline.Latency != nil:
		window.ServingDeploymentIDs = []string{baseline.Latency.Regressed.DeploymentID}
	case baseline.Route != nil && baseline.Observation != nil:
		window.ServingDeploymentIDs = sortedDeploymentIDs(baseline.Observation.ServingDeploymentIDs)
	default:
		return nil
	}
	if !validServingDeploymentIDs(window.ServingDeploymentIDs) || (a.Environment != "" && window.EnvironmentID == "") {
		return nil
	}
	capture := captureRouteFinding(a, r.Selector, window)
	capture.Arguments["current"] = true
	capture.Arguments["expected_app_id"] = b.AppID
	if compact {
		capture.Arguments["compact"] = true
	}
	if r.Latency != nil {
		capture.Arguments["signal"] = "latency"
		if group := r.Latency.StartupGroup; group != "" {
			capture.Arguments["startup_group"] = group
		}
	}
	return capture
}
