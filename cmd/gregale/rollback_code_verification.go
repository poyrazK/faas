package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func codeRollbackVerification(ctx context.Context, client *api.Client, action, slug, id string, interval time.Duration) int {
	app, err := client.GetApp(ctx, slug)
	if err != nil {
		return printErr("Read app failed", err)
	}
	op, err := client.GetRollbackOperation(ctx, slug, id)
	if err != nil {
		return printErr("Read rollback failed", err)
	}
	if !sameBindingDeployment(op.ID, id) || op.AppID == "" || op.AppID != app.ID || op.TargetDeploymentID == "" || op.CurrentDeploymentID == "" {
		return printErr("Invalid rollback receipt", errors.New("server returned a different operation or app"))
	}
	if action == "diagnose" {
		if code := outputRollbackOperation(op); code != 0 {
			return code
		}
		if !jsonOutput {
			switch {
			case op.ActiveRollbackStage() != nil && op.Status == "blocked":
				_, _ = fmt.Fprintln(osStdout, "The stage stopped. Gregale is retrying the return to the previous deployment.")
			case op.ActiveRollbackStage() != nil:
				_, _ = fmt.Fprintf(osStdout, "Follow the traffic split with gregale rollback status %s --operation %s --wait\n", slug, id)
			case op.UndoOperationID != "":
				_, _ = fmt.Fprintf(osStdout, "Follow the undo with gregale rollback status %s --operation %s --wait\n", slug, op.UndoOperationID)
			case op.AutoUndoStatus == "pending":
				_, _ = fmt.Fprintf(osStdout, "Wait for the automatic undo decision with gregale rollback status %s --operation %s --wait\n", slug, id)
			case op.LiveTraffic != nil && op.LiveTraffic.Status == "checking":
				_, _ = fmt.Fprintf(osStdout, "Wait for traffic verification with gregale rollback status %s --operation %s --wait\n", slug, id)
			case op.Verification == nil:
				_, _ = fmt.Fprintln(osStdout, "This operation did not request sustained production verification.")
			case op.Verification.Current == nil:
				_, _ = fmt.Fprintln(osStdout, "No post-rollback checks have started.")
			case op.Verification.Current.Status == "failed":
				_, _ = fmt.Fprintf(osStdout, "After resolving the failure, run gregale rollback verify %s --operation %s\n", slug, id)
			}
		}
		return 0
	}
	if op.PreCutoverHealth != nil && !op.PassedPreCutover() || op.Scope != api.DefaultEnvScope || op.Status != "complete" || op.CompletedAt == nil || op.AuditID == "" || op.Verification == nil || op.Verification.Current == nil || len(op.VerificationPaths) == 0 {
		return printErr("Cannot recheck", errors.New("select a completed code rollback that requested --verify"))
	}
	if op.UndoOperationID != "" || op.AutoUndoStatus == "pending" {
		return printErr("Cannot recheck", fmt.Errorf("an undo is pending or already accepted. Run gregale rollback diagnose %s --operation %s", slug, id))
	}
	previous := op.Verification.Current
	if previous.Status == "failed" {
		if _, err := uuid.Parse(previous.ID); err != nil {
			return printErr("Invalid failed verification", err)
		}
		next, err := client.RecheckRollbackHealth(ctx, slug, id, previous.ID)
		if err != nil {
			return printErr("Could not start verification", err)
		}
		if !rollbackReceiptMatches(next, op) || next.Status != "complete" || next.Verification == nil || next.Verification.Current == nil ||
			next.Verification.Current.Status != "checking" || next.Verification.Current.ID == "" || next.Verification.Current.ID == previous.ID ||
			len(next.Verification.History) == 0 || next.Verification.History[len(next.Verification.History)-1].ID != previous.ID {
			return printErr("Invalid recheck receipt", errors.New("server did not confirm the requested verification attempt"))
		}
		op = next
	} else if len(op.Verification.History) == 0 || previous.Status != "checking" && (op.LiveTraffic == nil || op.LiveTraffic.Status != "checking") {
		return printErr("Cannot recheck", errors.New("only failed verification can be retried"))
	}
	if !jsonOutput {
		_, _ = fmt.Fprintf(osStdout, "Rechecking %s without changing traffic.\n", op.TargetDeploymentID)
	}
	last, err := pollRollbackOperation(ctx, client, slug, op, true, interval)
	if last.ID == "" {
		last = op
	}
	if code := outputRollbackOperation(last); code != 0 {
		return code
	}
	if err != nil {
		return printErr("Rollback verification failed", err)
	}
	return 0
}

func checkedHealthResult(slug string, op api.RollbackOperation) error {
	if op.VerifiedProduction() {
		return nil
	}
	code := "missing or invalid evidence"
	if op.Verification != nil && op.Verification.Current != nil && op.Verification.Current.Code != "" {
		code = op.Verification.Current.Code
	}
	if op.UndoOperationID != "" {
		return fmt.Errorf("production verification failed (%s). Follow the undo with gregale rollback status %s --operation %s --wait", code, slug, op.UndoOperationID)
	}
	return fmt.Errorf("traffic switched but production health is unconfirmed (%s). Run gregale rollback diagnose %s --operation %s", code, slug, op.ID)
}
