package state

import (
	"context"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// The deadline is fixed by the first verification. An outage or a reclaimed
// lease must not give an old failure a fresh opportunity to change traffic.
func RollbackAutoUndoDeadline(r api.RollbackOperation) time.Time {
	v := r.Verification
	if v == nil || v.Current == nil || v.Current.FinishedAt == nil || r.UndoUntil == nil {
		return time.Time{}
	}
	end := v.Current.StartedAt.Add(time.Duration(v.Policy.TimeoutSeconds) * time.Second)
	if g := r.LiveTraffic; (v.Current.Code == "live_traffic_violated" || rollbackLatencyUndoTriggered(r)) && g != nil && g.Deadline != nil {
		end = *g.Deadline
	}
	if v.Current.FinishedAt.Before(end) {
		end = *v.Current.FinishedAt
	}
	deadline := end.Add(5 * time.Minute)
	if r.UndoUntil.Before(deadline) {
		return *r.UndoUntil
	}
	return deadline
}

// Only the last round can trigger recovery. LastFailure can be an older
// observation retained after a later success or an inconclusive probe.
func rollbackAutoUndoEvidence(r api.RollbackOperation) bool {
	v := r.Verification
	if !standaloneCodeRollback(r) || v == nil || v.Current == nil || len(v.History) != 0 {
		return false
	}
	run := v.Current
	if run.ID != r.ID || run.Status != "failed" || run.Rounds < 1 || len(run.Probes) == 0 || run.FinishedAt == nil {
		return false
	}
	if run.Code == "live_traffic_violated" {
		g := r.LiveTraffic
		return r.UndoOnLiveTrafficFailure && g.HasSettledWindows() && g.Status == "failed" && g.Reason == "5xx_budget_exceeded" && !g.ObserveAfter.Before(run.StartedAt) &&
			g.Method != "" && g.Path != "" && g.Max5xxRateBPS != nil && len(g.Requests) == api.RouteHealthWindows && len(g.ServerErrors) == api.RouteHealthWindows
	}
	if run.Code == rollbackLatencyFailureCode {
		return rollbackLatencyUndoEvidence(r)
	}
	if !r.UndoOnHealthFailure || run.Code != "health_http_error" {
		return false
	}
	p := run.Probes[len(run.Probes)-1]
	return p.Status == api.PromotionServingFailed && p.HTTPStatus >= 500 && p.HTTPStatus <= 599 &&
		p.ObservedDeploymentID == r.TargetDeploymentID && slices.Contains(r.VerificationPaths, p.Path) &&
		!p.CheckedAt.Before(run.StartedAt) && !p.CheckedAt.After(*run.FinishedAt)
}

func scheduleRollbackAutoUndo(r *api.RollbackOperation, now time.Time) *time.Time {
	r.AutoUndoStatus = "skipped"
	switch {
	case r.UndoOperationID != "":
		r.AutoUndoCode = "manual_undo_started"
	case !rollbackAutoUndoEvidence(*r):
		r.AutoUndoCode = "no_confirmed_5xx"
		if r.UndoOnLatencyFailure {
			r.AutoUndoCode = "no_confirmed_latency_breach"
		}
	case r.UndoUntil == nil:
		r.AutoUndoCode = "undo_unprotected"
	case !now.Before(RollbackAutoUndoDeadline(*r)):
		r.AutoUndoCode = "auto_undo_expired"
	default:
		if rollbackLatencyUndoTriggered(*r) {
			// The first opportunity to include another complete window is
			// one window plus the ingestion lag after the saved window end.
			confirmAfter := r.LiveTraffic.WindowEnd.Add(api.RouteHealthWindow + api.RouteHealthIngestionLag)
			if now.Before(confirmAfter) {
				now = confirmAfter
			}
			if !now.Before(RollbackAutoUndoDeadline(*r)) {
				r.AutoUndoCode = "auto_undo_latency_confirmation_expired"
				return nil
			}
			r.AutoUndoCode = "awaiting_new_latency_window"
			r.AutoUndoNextCheckAt = &now
			r.AutoUndoDeadline = new(RollbackAutoUndoDeadline(*r))
		}
		r.AutoUndoStatus = "pending"
		return &now
	}
	return nil
}

func (s *PgStore) StopRollbackAutoUndo(ctx context.Context, c RollbackHealthClaim, code string) error {
	_, err := s.writeRollbackHealth(ctx, c.AccountID, c.Operation.AppID, c.Operation.ID, rollbackHealthWrite{claim: &c, stopAutoUndo: code})
	return err
}

func (m *MemStore) StopRollbackAutoUndo(ctx context.Context, c RollbackHealthClaim, code string) error {
	_, err := m.writeRollbackHealth(ctx, c.AccountID, c.Operation.AppID, c.Operation.ID, rollbackHealthWrite{claim: &c, stopAutoUndo: code})
	return err
}

// WithAutomaticRollbackUndo requires the worker to own the pending decision
// as well as meeting every condition for a normal, protected undo.
func WithAutomaticRollbackUndo(ctx context.Context, c RollbackHealthClaim, verified []ProjectRollbackProtectionArtifact) context.Context {
	return context.WithValue(ctx, appRollbackUndoKey{}, appRollbackUndo{operation: c.Operation.ID, audit: c.Operation.AuditID, verified: slices.Clone(verified), lease: &c.LeaseUntil})
}

// WithRollbackTrafficConfirmation carries the second read to admission.
// It cannot turn a manual undo into an automatic one.
func WithRollbackTrafficConfirmation(ctx context.Context, o RollbackTrafficObservation) context.Context {
	req, ok := ctx.Value(appRollbackUndoKey{}).(appRollbackUndo)
	if !ok || req.lease == nil {
		return ctx
	}
	req.confirmation = &o
	return context.WithValue(ctx, appRollbackUndoKey{}, req)
}

func (req appRollbackUndo) checkAutomatic(source api.RollbackOperation, child *api.RollbackOperation, due, now time.Time) error {
	if req.lease == nil {
		return nil
	}
	deadline := RollbackAutoUndoDeadline(source)
	if source.AutoUndoStatus != "pending" || !due.Equal(*req.lease) || !due.After(now) ||
		!deadline.After(now) || !rollbackAutoUndoEvidence(source) || child.UndoOnHealthFailure || child.UndoOnLiveTrafficFailure || child.UndoOnLatencyFailure ||
		child.PreCutoverHealth == nil || child.Verification == nil || child.Verification.Policy != source.Verification.Policy ||
		!slices.Equal(child.VerificationPaths, source.VerificationPaths) {
		return ErrAppRollbackUndoChanged
	}
	// Inherit only the monitor policy. The undo must get a new gateway
	// generation and collect its own windows after restoring production.
	if (source.LiveTraffic == nil) != (child.LiveTraffic == nil) ||
		source.LiveTraffic != nil && (source.LiveTraffic.MonitorRevision != child.LiveTraffic.MonitorRevision ||
			source.LiveTraffic.VerifyLatency != child.LiveTraffic.VerifyLatency) {
		return ErrAppRollbackUndoChanged
	}
	if (source.Verification.Current.Code == "live_traffic_violated" || rollbackLatencyUndoTriggered(source)) &&
		(req.confirmation == nil || !ConfirmRollbackTrafficFailure(source, *req.confirmation, now)) {
		return ErrAppRollbackUndoChanged
	}
	child.CutoverDeadline = &deadline
	return nil
}

func linkRollbackUndo(ctx context.Context, source *api.RollbackOperation, child string) {
	source.UndoOperationID, source.UpdatedAt = child, time.Now().UTC()
	if source.AutoUndoStatus == "pending" {
		source.AutoUndoNextCheckAt = nil
		req, _ := ctx.Value(appRollbackUndoKey{}).(appRollbackUndo)
		if req.lease != nil {
			source.AutoUndoStatus, source.AutoUndoCode = "started", ""
		} else {
			source.AutoUndoStatus, source.AutoUndoCode = "skipped", "manual_undo_started"
		}
	}
}
