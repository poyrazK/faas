package state

import (
	"context"
	"errors"
	"math"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routehealth"
)

const rollbackLatencyFailureCode = "live_latency_violated"

func rollbackLatencyUndoTriggered(r api.RollbackOperation) bool {
	return r.UndoOnLatencyFailure && r.Verification != nil && r.Verification.Current != nil &&
		r.Verification.Current.Code == rollbackLatencyFailureCode
}

func hasRollbackLatencyBreach(g *api.RollbackLiveTraffic) bool {
	if !g.HasSettledWindows() || !g.VerifyLatency || g.Status != "failed" || g.Reason != "latency_budget_exceeded" ||
		g.Method == "" || g.Path == "" || g.MaxP95MS <= 0 || g.MaxP95MS > api.RouteHealthMaxP95BudgetMS ||
		len(g.P95LatencyMS) != api.RouteHealthWindows || len(g.LatencyRequests) != api.RouteHealthWindows {
		return false
	}
	for i, p95 := range g.P95LatencyMS {
		if g.LatencyRequests[i] < api.RouteHealthMinLatencyRequests || p95 <= float64(g.MaxP95MS) || math.IsNaN(p95) || math.IsInf(p95, 0) {
			return false
		}
	}
	return true
}

func rollbackLatencyUndoEvidence(r api.RollbackOperation) bool {
	g, run := r.LiveTraffic, r.Verification.Current
	// A new acknowledgement can move the traffic anchor beyond the initial
	// routing receipt. The writer and undo admission lock the current anchor.
	return r.UndoOnLatencyFailure && r.GuardRegressions && r.PassedRollbackStages() && r.Routing.Confirmed() &&
		hasRollbackLatencyBreach(g) && g.RouteGeneration == r.Routing.Generation &&
		!g.ObserveAfter.Before(rollbackTrafficAnchor(run.StartedAt, *r.Routing.AppliedAt)) &&
		run.StableSince != nil && !run.StableSince.Before(*g.ObserveAfter)
}

func rollbackTrafficAnchor(start, applied time.Time) time.Time {
	if applied.After(start) {
		return applied
	}
	return start
}

// An empty code confirms the breach. A nonzero retry time means the current
// observation is inconclusive and the lease can be released for another read.
func assessRollbackLatencyConfirmation(source api.RollbackOperation, o RollbackTrafficObservation, readErr error, now time.Time) (code string, retryAt time.Time) {
	saved := source.LiveTraffic
	deadline := RollbackAutoUndoDeadline(source)
	switch {
	case !now.Before(deadline):
		return "auto_undo_expired", time.Time{}
	case errors.Is(readErr, ErrRollbackMonitorChanged):
		return "rollback_monitor_changed", time.Time{}
	case errors.Is(readErr, ErrNotFound), errors.Is(readErr, ErrCheckedRollbackChanged):
		return "rollback_deployment_changed", time.Time{}
	case errors.Is(readErr, ErrInvalidArgument):
		return "auto_undo_latency_confirmation_invalid", time.Time{}
	case readErr != nil:
		return "auto_undo_latency_read_failed", now.Add(15 * time.Second)
	case o.Generation == 0:
		return "latency_evidence_unavailable", now.Add(15 * time.Second)
	case o.Generation != saved.RouteGeneration:
		return "rollback_deployment_changed", time.Time{}
	}

	report := o.Report
	if report.ObservationAnchor == nil {
		return "awaiting_gateways", now.Add(15 * time.Second)
	}
	if report.AppID != source.AppID || report.DeploymentID != source.TargetDeploymentID || !report.ObservationAnchor.Equal(*saved.ObserveAfter) {
		return "rollback_deployment_changed", time.Time{}
	}
	if !report.Enabled || report.Revision != saved.MonitorRevision {
		return "rollback_monitor_changed", time.Time{}
	}
	if report.CheckedAt.After(now) || now.Sub(report.CheckedAt) > 45*time.Second {
		return "auto_undo_latency_read_stale", now.Add(15 * time.Second)
	}
	switch report.Reason {
	case "telemetry_not_entitled", "account_ineligible":
		if report.Status == "unknown" {
			return report.Reason, time.Time{}
		}
	}

	windows := routehealth.Windows(now)
	nextWindow := windows[len(windows)-1].End.Add(api.RouteHealthWindow + api.RouteHealthIngestionLag)
	if !report.CheckedAt.After(*saved.CheckedAt) || !routehealth.Windows(report.CheckedAt)[api.RouteHealthWindows-1].End.After(*saved.WindowEnd) {
		return "awaiting_new_latency_window", nextWindow
	}

	// Keep the original report intact for the monitor revision and route-policy
	// check under lock. Evaluate only the recorded route's p95 for confirmation.
	for _, finding := range report.Routes {
		route := finding.Route
		if route.Method != saved.Method || route.Path != saved.Path || route.MaxP95MS != saved.MaxP95MS {
			continue
		}
		finding.Route.Max5xxRateBPS = nil
		finding.Windows = slices.Clone(finding.Windows)
		o.Report.Routes = []api.RouteMonitorFinding{finding}
		o.Report.Customers = nil
		gate := *saved
		gate.Deadline = &deadline
		source.LiveTraffic = &gate
		next := rollbackTrafficResult(source, o, now)
		if hasRollbackLatencyBreach(&next) {
			return "", time.Time{}
		}
		if next.Status == "passed" && next.HasSettledWindows() {
			return "auto_undo_latency_recovered", time.Time{}
		}
		switch next.Reason {
		case "insufficient_latency_requests", "latency_evidence_unavailable":
			return next.Reason, nextWindow
		default:
			if next.HasSettledWindows() {
				return "latency_breach_not_sustained", nextWindow
			}
			return "latency_evidence_unavailable", nextWindow
		}
	}
	return "rollback_monitor_changed", time.Time{}
}

type rollbackLatencyConfirmationWrite struct {
	observation RollbackTrafficObservation
	readErr     error
	confirmed   bool
}

func (s *PgStore) FinishRollbackLatencyConfirmation(ctx context.Context, claim RollbackHealthClaim, o RollbackTrafficObservation, readErr error) (api.RollbackOperation, bool, error) {
	c := rollbackLatencyConfirmationWrite{observation: o, readErr: readErr}
	r, err := s.writeRollbackHealth(ctx, claim.AccountID, claim.Operation.AppID, claim.Operation.ID, rollbackHealthWrite{claim: &claim, latencyConfirmation: &c})
	return r, c.confirmed, err
}

func (m *MemStore) FinishRollbackLatencyConfirmation(ctx context.Context, claim RollbackHealthClaim, o RollbackTrafficObservation, readErr error) (api.RollbackOperation, bool, error) {
	c := rollbackLatencyConfirmationWrite{observation: o, readErr: readErr}
	r, err := m.writeRollbackHealth(ctx, claim.AccountID, claim.Operation.AppID, claim.Operation.ID, rollbackHealthWrite{claim: &claim, latencyConfirmation: &c})
	return r, c.confirmed, err
}

func (w rollbackHealthWrite) applyLatencyConfirmation(r *api.RollbackOperation, live bool, now time.Time) (*time.Time, error) {
	if !rollbackLatencyUndoTriggered(*r) || !rollbackAutoUndoEvidence(*r) {
		return nil, ErrConflict
	}
	c := w.latencyConfirmation
	var code string
	var next time.Time
	switch {
	case !live || w.trafficChanged:
		code = "rollback_deployment_changed"
	case w.monitorChanged:
		code = "rollback_monitor_changed"
	default:
		code, next = assessRollbackLatencyConfirmation(*r, c.observation, c.readErr, now)
	}
	if code == "" {
		c.confirmed = true
		return nil, nil
	}
	deadline := RollbackAutoUndoDeadline(*r)
	r.AutoUndoCode, r.UpdatedAt, r.AutoUndoDeadline = code, now, &deadline
	if !next.IsZero() {
		if next.After(deadline) {
			next = deadline
		}
		r.AutoUndoNextCheckAt = &next
		return &next, nil
	}
	r.AutoUndoNextCheckAt = nil
	r.AutoUndoStatus = "blocked"
	if code == "auto_undo_latency_recovered" {
		r.AutoUndoStatus = "skipped"
	}
	return nil, nil
}

// The comparison stored for the accepted 50% split is tied to its exact
// route acknowledgement, monitor revision and two window boundaries.
func rollbackLatencyPredecessorBlocker(r api.RollbackOperation, comparison *api.RollbackStageComparison) string {
	const unavailable = "auto_undo_latency_predecessor_unavailable"
	if !r.PassedRollbackStages() || comparison == nil ||
		(comparison.Status != "observed" && !(comparison.Status == "insufficient_evidence" && comparison.Reason == "insufficient_samples")) {
		return unavailable
	}
	stage, g := r.Stages[1], r.LiveTraffic
	if !stage.Routing.Confirmed() || comparison.RouteGeneration != stage.Routing.Generation ||
		!comparison.ObserveAfter.Equal(*stage.Routing.AppliedAt) {
		return unavailable
	}
	for _, route := range comparison.Routes {
		if route.Method != g.Method || route.Path != g.Path {
			continue
		}
		if len(route.Windows) != api.RouteHealthWindows {
			return unavailable
		}
		start, duration := *stage.Traffic.WindowStart, stage.TrafficWindowDuration()
		var slow bool
		for _, w := range route.Windows {
			p := w.Predecessor
			end := start.Add(duration)
			if !w.Start.Equal(start) || !w.End.Equal(end) || w.LatencyStatus != "observed" ||
				p.LatencyRequests < api.RouteHealthMinLatencyRequests || p.LatencyRequests > p.Requests ||
				p.P95LatencyMS == nil || *p.P95LatencyMS < 0 || math.IsNaN(*p.P95LatencyMS) || math.IsInf(*p.P95LatencyMS, 0) {
				return unavailable
			}
			slow = slow || *p.P95LatencyMS > float64(g.MaxP95MS)
			start = end
		}
		if slow {
			return "auto_undo_latency_predecessor_slow"
		}
		return ""
	}
	return unavailable
}

func rollbackLatencyPredecessorBlockerTx(ctx context.Context, tx pgx.Tx, r api.RollbackOperation) (string, error) {
	var comparison *api.RollbackStageComparison
	err := tx.QueryRow(ctx, `select progressive_route_comparisons->'50' from deployment_rollback_operations where id=$1`, r.ID).Scan(&comparison)
	if err != nil {
		return "", err
	}
	return rollbackLatencyPredecessorBlocker(r, comparison), nil
}
