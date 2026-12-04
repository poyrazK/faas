package mcpmanagement

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// RecoveryWindowExtension describes why a sparse route observation could not be extended.
type RecoveryWindowExtension struct {
	StopReason             RecoveryWindowStopReason `json:"stop_reason"`
	AttemptedWindowSeconds int                      `json:"attempted_window_seconds,omitempty"`
	NextWindowSeconds      int                      `json:"next_window_seconds,omitempty"`
	NextEligibleAt         *time.Time               `json:"next_eligible_at,omitempty"`
}

type RecoveryWindowStopReason string

const (
	RecoveryWindowStopChangeBoundary      RecoveryWindowStopReason = "change_boundary"
	RecoveryWindowStopTelemetryIncomplete RecoveryWindowStopReason = "telemetry_incomplete"
	RecoveryWindowStopAttribution         RecoveryWindowStopReason = "route_attribution_incomplete"
	RecoveryWindowStopServingPeriod       RecoveryWindowStopReason = "serving_period_unconfirmed"
	RecoveryWindowStopServingRelease      RecoveryWindowStopReason = "serving_release_mismatch"
	RecoveryWindowStopSplitTraffic        RecoveryWindowStopReason = "split_traffic"
	RecoveryWindowStopRetentionLimit      RecoveryWindowStopReason = "retention_limit"
	RecoveryWindowStopLongerWindowMissing RecoveryWindowStopReason = "longer_window_unavailable"
	RecoveryWindowStopEvidenceUnavailable RecoveryWindowStopReason = "evidence_unavailable"
	RecoveryWindowStopEvidenceMismatch    RecoveryWindowStopReason = "evidence_mismatch"
	RecoveryWindowStopInconsistentCounts  RecoveryWindowStopReason = "inconsistent_counts"
	RecoveryWindowStopLimit               RecoveryWindowStopReason = "window_limit"
)

func routeRecoveryWindowEligibleAt(after time.Time, span time.Duration) time.Time {
	end := after.UTC().Add(span)
	closed := end.Truncate(time.Minute)
	if closed.Before(end) {
		closed = closed.Add(time.Minute)
	}
	return closed.Add(api.DebugRouteClientWindowDelay)
}

// Expand the same closed interval by adjacent five-minute windows. Keep the
// latest verified counts whenever an older slice cannot be included.
func (m *management) extendRouteRecoveryWindow(ctx context.Context, out *RecoveryVerification, environment string,
	evidence api.DebugRouteRecoveryEvidence, options api.DebugRouteRecoveryOptions,
	check func(extended, latest api.DebugRouteRecoveryEvidence) (bool, RecoveryWindowStopReason)) (api.DebugRouteRecoveryEvidence, error) {
	until := evidence.WindowEnd
	ctx, cancel := context.WithTimeout(ctx, api.MCPIncidentSectionTimeout)
	defer cancel()
	for span := 2 * api.AppHealthMetricsWindow; span <= api.DebugRouteRecoveryMaxWindow; span += api.AppHealthMetricsWindow {
		if until.Add(-span).Before(out.Change.At) {
			eligible := routeRecoveryWindowEligibleAt(out.Change.At, span)
			extension := &RecoveryWindowExtension{StopReason: RecoveryWindowStopChangeBoundary,
				NextWindowSeconds: int(span / time.Second), NextEligibleAt: &eligible}
			if span > 2*api.AppHealthMetricsWindow {
				extension.AttemptedWindowSeconds = int((span - api.AppHealthMetricsWindow) / time.Second)
			}
			out.WindowExtension = extension
			return evidence, nil
		}
		attempt := &RecoveryWindowExtension{AttemptedWindowSeconds: int(span / time.Second)}
		options.WindowMinutes = int(span / time.Minute)
		extended, err := m.client.GetAppDebugRouteRecoveryWithOptions(ctx, out.App, environment, *out.Route, until, options)
		if err != nil {
			var native *api.APIError
			if errors.As(err, &native) && native.Problem.Status != http.StatusBadRequest && recoveryReadBlocked(err) {
				return evidence, err
			}
			attempt.StopReason = RecoveryWindowStopEvidenceUnavailable
			if native != nil && native.Problem.LimitKind == "debug_route_retention_seconds" {
				attempt.StopReason = RecoveryWindowStopRetentionLimit
			}
			if api.TransientReadError(err) {
				out.keepLaterRetry(api.RetryAfterAt(err, time.Now()))
			}
			out.WindowExtension = attempt
			return evidence, nil
		}
		stop := out.checkRouteWindowExtension(extended, evidence, span)
		var enough bool
		if stop == "" {
			enough, stop = check(extended, evidence)
		}
		if stop != "" {
			attempt.StopReason = stop
			out.WindowExtension = attempt
			return evidence, nil
		}
		evidence = extended
		if enough {
			return evidence, nil
		}
	}
	out.WindowExtension = &RecoveryWindowExtension{StopReason: RecoveryWindowStopLimit, AttemptedWindowSeconds: int(api.DebugRouteRecoveryMaxWindow / time.Second)}
	return evidence, nil
}

func (out *RecoveryVerification) checkRouteWindowExtension(extended, latest api.DebugRouteRecoveryEvidence, span time.Duration) RecoveryWindowStopReason {
	until := latest.WindowEnd
	if !routeEvidenceTargetsWindow(extended, out.AppID, out.Scope, out.ProjectID, out.EnvironmentID, *out.Route, until, span) {
		// Older APIs can ignore window_minutes and return the default five-minute interval.
		if routeEvidenceMatches(extended, out.AppID, out.Scope, out.ProjectID, out.EnvironmentID, *out.Route, until, latest.ServingDeploymentIDs) {
			return RecoveryWindowStopLongerWindowMissing
		}
		return RecoveryWindowStopEvidenceMismatch
	}
	if extended.Coverage != "observed_only" || extended.Reason != "" {
		switch reason := RecoveryWindowStopReason(extended.Reason); reason {
		case RecoveryWindowStopTelemetryIncomplete, RecoveryWindowStopAttribution, RecoveryWindowStopServingPeriod,
			RecoveryWindowStopServingRelease, RecoveryWindowStopSplitTraffic:
			return reason
		default:
			return RecoveryWindowStopEvidenceUnavailable
		}
	}
	if !slices.Equal(extended.ServingDeploymentIDs, latest.ServingDeploymentIDs) {
		return RecoveryWindowStopServingRelease
	}
	if extended.ServerErrors < latest.ServerErrors || extended.ServerErrors > extended.RequestCount ||
		extended.RequestCount-extended.ServerErrors < latest.RequestCount-latest.ServerErrors {
		return RecoveryWindowStopInconsistentCounts
	}
	return ""
}
