package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const rollbackRecoveryTimeout = 20 * time.Minute

// Recovery is a view over the two durable receipts. No client-side state,
// extra mutation or second timeout is needed to resume it.
type rollbackRecoveryReport struct {
	Rollback   api.RollbackOperation  `json:"rollback"`
	Undo       *api.RollbackOperation `json:"undo,omitempty"`
	Status     string                 `json:"recovery_status"`
	RecoveryMS *int64                 `json:"recovery_ms,omitempty"`
}

func waitRollbackRecovery(ctx, signalCtx context.Context, client rollbackOperationClient, slug string, pin api.RollbackOperation, interval time.Duration) int {
	if pin.Scope != api.DefaultEnvScope || pin.UndoOf != "" || pin.ProjectRollbackID != "" || pin.Trigger != "" ||
		pin.Verification == nil || pin.LiveTraffic == nil || pin.LiveTraffic.MonitorRevision <= 0 ||
		!pin.UndoOnLiveTrafficFailure && !pin.UndoOnHealthFailure && !pin.UndoOnLatencyFailure {
		return printErr("Cannot follow recovery", errors.New("use the original checked rollback with live traffic verification and automatic undo enabled"))
	}
	last, err := pollRollbackOperation(ctx, client, slug, pin, true, interval)
	if last.ID == "" {
		last = pin
	}
	report := rollbackRecoveryReport{Rollback: last, Status: "unconfirmed"}
	if !jsonOutput {
		_ = outputRollbackOperation(last)
	}
	switch {
	case ctx.Err() != nil:
		err = ctx.Err()
	case err == nil && last.VerifiedProduction() && last.UndoOperationID == "":
		report.Status = "not_needed"
	case last.AutoUndoStatus == "started":
		err = report.followUndo(ctx, client, slug, interval)
	case last.AutoUndoStatus == "blocked" || last.AutoUndoStatus == "skipped":
		report.Status = last.AutoUndoStatus
	}
	if ctx.Err() != nil {
		report.Status = "unconfirmed"
		report.RecoveryMS = nil
		err = fmt.Errorf("%w. Resume with gregale rollback status %s --operation %s --wait-for-recovery", ctx.Err(), slug, pin.ID)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(report)); code != 0 {
			return code
		}
	} else {
		if report.Undo != nil {
			_ = outputRollbackOperation(*report.Undo)
		}
		switch report.Status {
		case "verified":
			_, _ = fmt.Fprintf(osStdout, "Recovery verified in %s after the original failure\n", time.Duration(*report.RecoveryMS)*time.Millisecond)
		case "insufficient_evidence":
			_, _ = fmt.Fprintln(osStdout, "Recovery unconfirmed. Insufficient production traffic evidence.")
		case "not_needed":
			_, _ = fmt.Fprintln(osStdout, "Recovery was not needed.")
		default:
			_, _ = fmt.Fprintln(osStdout, "Recovery", report.Status)
		}
	}
	if report.Status == "not_needed" {
		return 0
	}
	if err == nil {
		err = errors.New("the original rollback could not be verified")
	}
	return checkedRollbackCLIError(signalCtx, "Rollback failed", err)
}

func (r *rollbackRecoveryReport) followUndo(ctx context.Context, client rollbackOperationClient, slug string, interval time.Duration) error {
	source := r.Rollback
	run := source.Verification.Current
	id, err := uuid.Parse(source.UndoOperationID)
	if err != nil || id == uuid.Nil || sameBindingDeployment(source.ID, id.String()) ||
		source.Status != "complete" || source.CompletedAt == nil || source.AuditID == "" ||
		run == nil || run.ID != source.ID || run.Status != "failed" || run.FinishedAt == nil ||
		((!source.UndoOnLiveTrafficFailure || run.Code != "live_traffic_violated") &&
			(!source.UndoOnHealthFailure || run.Code != "health_http_error") &&
			(!source.UndoOnLatencyFailure || !source.Progressive || !source.GuardRegressions || run.Code != "live_latency_violated")) {
		return errors.New("missing or inconsistent automatic undo decision")
	}
	pin, err := readRollbackOperation(ctx, client, slug, id.String(), true, interval)
	if err != nil {
		return fmt.Errorf("read automatic undo %s: %w", id, err)
	}
	if !matchesRecoveryUndo(source, pin) {
		return errors.New("automatic undo does not match the failed rollback and its verification policy")
	}
	r.Undo = &pin
	last, err := pollRollbackOperation(ctx, client, slug, pin, true, interval)
	if last.ID != "" && matchesRecoveryUndo(source, last) {
		r.Undo = &last
	} else if err == nil {
		return errors.New("automatic undo receipt changed during recovery")
	}
	if err != nil {
		if last.Status == "failed" {
			r.Status = "failed"
		} else if last.Verification != nil && last.Verification.Current != nil && last.Verification.Current.Status == "failed" {
			switch last.Verification.Current.Code {
			case "live_traffic_timeout", "live_traffic_unavailable":
				r.Status = "insufficient_evidence"
			default:
				r.Status = "failed"
			}
		}
		return fmt.Errorf("automatic undo %s: %w", id, err)
	}
	if !last.VerifiedProduction() || last.LiveTraffic.RouteGeneration <= source.LiveTraffic.RouteGeneration ||
		last.LiveTraffic.CheckedAt.Before(*run.FinishedAt) {
		return errors.New("automatic undo has no fresh production traffic evidence")
	}
	elapsed := last.LiveTraffic.CheckedAt.Sub(*run.FinishedAt).Milliseconds()
	r.Status, r.RecoveryMS = "verified", &elapsed
	// Verification of the requested rollback still failed. CI must see it.
	return fmt.Errorf("original verification failed (%s). Production recovered through undo %s", run.Code, id)
}

func matchesRecoveryUndo(source, undo api.RollbackOperation) bool {
	return sameBindingDeployment(undo.ID, source.UndoOperationID) && undo.UndoOf == source.ID &&
		undo.AppID == source.AppID && undo.Scope == source.Scope && undo.ProjectRollbackID == "" && undo.Trigger == "" &&
		sameBindingDeployment(undo.TargetDeploymentID, source.CurrentDeploymentID) &&
		sameBindingDeployment(undo.CurrentDeploymentID, source.TargetDeploymentID) &&
		!undo.UndoOnHealthFailure && !undo.UndoOnLiveTrafficFailure && !undo.UndoOnLatencyFailure && undo.UndoOperationID == "" && undo.AutoUndoStatus == "" &&
		undo.PreCutoverHealth != nil && undo.Verification != nil && undo.Verification.Policy == source.Verification.Policy &&
		slices.Equal(undo.VerificationPaths, source.VerificationPaths) &&
		(undo.Verification.Current == nil || undo.Verification.Current.ID == undo.ID) &&
		undo.LiveTraffic != nil && undo.LiveTraffic.MonitorRevision == source.LiveTraffic.MonitorRevision &&
		undo.LiveTraffic.VerifyLatency == source.LiveTraffic.VerifyLatency &&
		!undo.CreatedAt.Before(*source.Verification.Current.FinishedAt)
}
