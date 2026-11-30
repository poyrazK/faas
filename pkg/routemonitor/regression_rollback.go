package routemonitor

import (
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const RegressionRollbackWindowLimit = 4

// RegressionRollbackWindow selects the longest settled prefix of the fixed
// post-cutover range. A delayed worker can evaluate that prefix in one read.
func RegressionRollbackWindow(rollback *api.RouteRegressionRollback, settledUntil time.Time) (until time.Time, ready, final bool) {
	horizon := rollback.From.Add(RegressionRollbackWindowLimit * RegressionWindow)
	until = settledUntil
	if until.After(horizon) {
		until = horizon
	}
	last := rollback.From
	if i := len(rollback.Checks); i > 0 && rollback.Checks[i-1].Until != nil {
		last = *rollback.Checks[i-1].Until
	}
	return until, until.After(last), until.Equal(horizon)
}

// ApplyRegressionRollbackWindow records a measured route comparison while it
// is unresolved. Once a comparison proves a verdict, customer follow-ups
// can continue without changing the route's decision or evidence.
func ApplyRegressionRollbackWindow(rollback *api.RouteRegressionRollback, baseline, current api.RouteMonitorRegressionWindow, checkedAt time.Time, final bool) string {
	if rollback.Status != "waiting" {
		return ""
	}
	impact, outcome := CompareRegressionWindows(baseline, current)
	comparison := &api.RouteRegressionRollbackComparison{Window: current}
	if outcome != "insufficient_requests" {
		comparison.Impact = &impact
	}
	rollback.Until = current.Until
	rollback.CheckedAt = &checkedAt
	rollback.Comparison = comparison
	switch outcome {
	case "recovered", "still_regressed":
		rollback.Status, rollback.Reason = outcome, ""
	default:
		if final {
			rollback.Status = "inconclusive"
		}
		rollback.Reason = outcome
	}
	return rollback.Reason
}

func StopRegressionRollback(rollback *api.RouteRegressionRollback, checkedAt time.Time, reason string) {
	if rollback.Status == "waiting" {
		rollback.Status, rollback.Reason, rollback.CheckedAt = "inconclusive", reason, &checkedAt
	}
	rollback.FollowUpPending = false
}
