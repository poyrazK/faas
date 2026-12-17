package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"os/signal"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func setCutoverWithin(seconds **int32, value string) error {
	duration, err := time.ParseDuration(value)
	if *seconds != nil || err != nil || duration <= 0 || duration%time.Second != 0 || duration/time.Second > math.MaxInt32 {
		return errors.New("--cutover-within requires one positive duration in whole seconds, for example 5m")
	}
	n := int32(duration / time.Second)
	*seconds = &n
	return nil
}

func checkCutoverDeadline(op api.RollbackOperation, seconds *int32) error {
	if seconds != nil && (op.CutoverDeadline == nil || op.CutoverDeadline.Sub(op.CreatedAt) != time.Duration(*seconds)*time.Second) {
		return fmt.Errorf("server did not confirm the requested cutover deadline for rollback %s. Inspect its status before retrying", op.ID)
	}
	return nil
}

func cmdRollbackCancel(args []string) int {
	const usage = "usage: gregale rollback cancel <slug> --operation UUID [--json]"
	if hasHelpFlag(args) {
		PrintUsage(osStdout, usage, "rollback")
		return 0
	}
	fs := newFlagSet("rollback cancel", flag.ContinueOnError)
	operation := fs.String("operation", "", "pending checked rollback UUID")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	id, err := uuid.Parse(*operation)
	if err != nil || id == uuid.Nil || fs.NArg() != 1 || !validCLISlug(fs.Arg(0)) {
		PrintUsage(osStderr, usage, "rollback")
		return 1
	}
	slug := fs.Arg(0)
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	app, err := client.GetApp(ctx, slug)
	if err != nil {
		return checkedRollbackCLIError(ctx, "Read app failed", err)
	}
	op, err := client.CancelCheckedRollback(ctx, slug, id.String())
	if err != nil {
		return checkedRollbackCLIError(ctx, "Cannot cancel rollback", err)
	}
	pendingRestore := op.Status == "blocked" && op.ActiveRollbackStage() != nil
	if app.ID == "" || op.AppID != app.ID || !sameBindingDeployment(op.ID, id.String()) || (op.Status != "failed" && !pendingRestore) || op.Code != api.CodeRollbackCancelled || op.CancelledBy == "" || op.StoppedAt == nil || op.StoppedAt.IsZero() || op.AuditID != "" || op.CompletedAt != nil || op.TargetDeploymentID == "" || op.CurrentDeploymentID == "" {
		return printErr("Invalid cancellation receipt", errors.New("server did not confirm cancellation of the selected rollback. Inspect its status before retrying"))
	}
	if pendingRestore {
		if !jsonOutput {
			_, _ = fmt.Fprintln(osStderr, "Cancellation recorded. Gregale will retry restoring the previous deployment.")
		}
		return outputRollbackOperation(op)
	}
	if op.Progressive && len(op.Stages) > 0 && op.Stages[len(op.Stages)-1].RestoredAt == nil && op.Restoration == nil {
		return printErr("Invalid cancellation receipt", errors.New("server did not confirm that the previous deployment regained all traffic. Check the current split"))
	}
	return outputRollbackOperation(op)
}
