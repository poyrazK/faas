package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func cmdRollbackUndo(args []string) int {
	const usage = "usage: gregale rollback undo <slug> --operation UUID [--dry-run] [--cutover-within DURATION] [--verify [--verify-before-cutover]] [--wait] [--timeout 10m] [--poll-interval 2s] [--json]"
	if hasHelpFlag(args) {
		PrintUsage(osStdout, usage, "rollback")
		return 0
	}
	fs := newFlagSet("rollback undo", flag.ContinueOnError)
	var cutoverWithin *int32
	fs.Func("cutover-within", "server-side routing deadline", func(v string) error { return setCutoverWithin(&cutoverWithin, v) })
	id := fs.String("operation", "", "original checked rollback UUID")
	dry := fs.Bool("dry-run", false, "preview without changing traffic")
	verify := fs.Bool("verify", false, "verify production after undo")
	before := fs.Bool("verify-before-cutover", false, "probe the prepared revision at zero traffic")
	wait := fs.Bool("wait", false, "wait for the undo operation")
	timeout := fs.Duration("timeout", 10*time.Minute, "request and wait deadline")
	interval := fs.Duration("poll-interval", 2*time.Second, "status poll interval")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	original, err := uuid.Parse(*id)
	if err != nil || original == uuid.Nil || fs.NArg() != 1 || !validCLISlug(fs.Arg(0)) || *interval <= 0 || *timeout <= 0 || *dry && *wait || *before && !*verify {
		PrintUsage(osStderr, usage, "rollback")
		return 1
	}
	slug := fs.Arg(0)
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(signalCtx, *timeout)
	defer cancel()
	app, err := client.GetApp(ctx, slug)
	if err != nil {
		return checkedRollbackCLIError(signalCtx, "Read app failed", err)
	}
	source, err := client.GetRollbackOperation(ctx, slug, original.String())
	if err != nil {
		return checkedRollbackCLIError(signalCtx, "Read original rollback failed", err)
	}
	if app.ID == "" || source.AppID != app.ID || !sameBindingDeployment(source.ID, original.String()) {
		return printErr("Invalid rollback", errors.New("server returned a different app or operation"))
	}
	p, err := client.PreviewAppRollbackUndo(ctx, slug, original.String())
	if err != nil {
		return checkedRollbackCLIError(signalCtx, "Undo preview failed", err)
	}
	if p.AppID != app.ID || !sameBindingDeployment(p.OperationID, source.ID) || !sameBindingDeployment(p.TargetDeploymentID, source.CurrentDeploymentID) || !sameBindingDeployment(p.CurrentDeploymentID, source.TargetDeploymentID) || sameBindingDeployment(p.TargetDeploymentID, p.CurrentDeploymentID) || p.AuditID != source.AuditID {
		return printErr("Invalid undo preview", errors.New("server did not confirm the reverse of the selected rollback"))
	}
	if p.Ready && (p.BlockerCode != "" || p.Blocker != "" || source.Scope != api.DefaultEnvScope || source.Status != "complete" || source.CompletedAt == nil || p.AuditID == "" || source.UndoOf != "" || source.UndoOperationID != "" || p.UndoOperationID != "" || p.UndoUntil == nil || source.UndoUntil == nil || !source.UndoUntil.Equal(*p.UndoUntil) || !time.Now().Before(*p.UndoUntil) || p.LayerBytes <= 0) {
		return printErr("Invalid undo preview", errors.New("no matching active undo window for this committed rollback"))
	}
	if *dry || !p.Ready {
		if jsonOutput {
			if code := jsonOut(writeJSON(p)); code != 0 {
				return code
			}
		} else {
			revision := func(n int, id string) string {
				if n > 0 {
					return fmt.Sprintf("v%d (%s)", n, id)
				}
				return id
			}
			_, _ = fmt.Fprintf(osStdout, "Undo rollback %s on %s\n  %s -> %s\n", source.ID, slug, revision(p.CurrentRevision, p.CurrentDeploymentID), revision(p.TargetRevision, p.TargetDeploymentID))
			if p.LayerBytes > 0 {
				_, _ = fmt.Fprintf(osStdout, "  %d layer bytes\n", p.LayerBytes)
			}
			_, _ = fmt.Fprintln(osStdout, "  Databases stay unchanged.")
			if p.UndoUntil != nil {
				_, _ = fmt.Fprintln(osStdout, "  Undo deadline", p.UndoUntil.UTC().Format(time.RFC3339))
			}
			for _, warning := range p.Warnings {
				_, _ = fmt.Fprintln(osStdout, " ", warning.Message)
			}
			if p.Ready {
				_, _ = fmt.Fprintln(osStdout, "Ready for checked rollback. No changes made.")
			} else {
				_, _ = fmt.Fprintf(osStdout, "Blocked [%s] %s\n", p.BlockerCode, p.Blocker)
			}
		}
		if !p.Ready {
			return 1
		}
		return 0
	}
	op, err := client.UndoAppRollback(ctx, slug, original.String(), api.AppRollbackUndoRequest{ExpectedAuditID: p.AuditID, Verify: *verify, VerifyBeforeCutover: *before, CutoverWithinSeconds: cutoverWithin})
	if err != nil {
		return checkedRollbackCLIError(signalCtx, "Rollback undo failed", err)
	}
	child, err := uuid.Parse(op.ID)
	if err != nil || child == uuid.Nil || child == original || op.AppID != app.ID || op.Scope != api.DefaultEnvScope || !sameBindingDeployment(op.UndoOf, source.ID) || !sameBindingDeployment(op.TargetDeploymentID, p.TargetDeploymentID) || !sameBindingDeployment(op.CurrentDeploymentID, p.CurrentDeploymentID) || !freshRollbackReceiptStatus(op.Status) || op.CreatedAt.IsZero() || op.UpdatedAt.IsZero() {
		return printErr("Invalid undo receipt", errors.New("server did not confirm the linked reverse operation. Inspect the original rollback before retrying"))
	}
	if err := checkCutoverDeadline(op, cutoverWithin); err != nil {
		return printErr("Invalid undo receipt", err)
	}
	var policy *api.DatabaseSwitchHealthPolicy
	if *verify {
		v := api.DefaultDatabaseSwitchHealthPolicy()
		policy = &v
	}
	return finishCheckedRollbackCLI(ctx, signalCtx, client, slug, &op, *before, policy, rollbackWaitOptions{wait: *wait, interval: *interval})
}
