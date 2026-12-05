package main

import (
	"context"
	"crypto/sha256"
	"flag"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdReleaseEventRecovery(args []string) int {
	if len(args) == 0 {
		return releaseEventRecoveryUsage()
	}
	switch args[0] {
	case "preview":
		return cmdReleaseEventRecoveryPreview(args[1:])
	case "apply":
		return cmdReleaseEventRecoveryApply(args[1:])
	case "items":
		return cmdReleaseEventRecoveryItems(args[1:])
	default:
		return releaseEventRecoveryUsage()
	}
}

func releaseEventRecoveryUsage() int {
	PrintUsage(os.Stderr, "usage: gregale release event-recovery list <id|vN> [--subscription-id UUID | --executions] [--limit N] [--after CURSOR] | gregale release event-recovery apply <id|vN> [--executions] --selection TOKEN --yes [--idempotency-key KEY] | gregale release event-recovery items <id|vN> --job ID", "deployment")
	return 1
}

func cmdReleaseEventRecoveryPreview(args []string) int {
	fs := newFlagSet("release event-recovery preview", flag.ContinueOnError)
	app := fs.String("app", "", "app slug for release revisions")
	sub := fs.String("subscription-id", "", "restored subscription UUID")
	executions := fs.Bool("executions", false, "preview confirmed terminal handler failures")
	after := fs.String("after", "", "continuation cursor")
	limit := fs.Int("limit", api.EventReplayPreviewPageDefault, "receipts to examine per page")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || *executions && *sub != "" || validateCLILimit("limit", *limit, api.EventReplayPreviewPageMax) != nil {
		return releaseEventRecoveryUsage()
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	id, err := resolveDeploymentArg(ctx, client, *app, fs.Arg(0))
	if err != nil {
		return printErr("Could not resolve the deployment", err)
	}
	if *executions {
		preview, err := client.PreviewReleaseEventExecutionRecovery(ctx, id, *after, *limit)
		if err != nil {
			return printErr("Could not preview release handler recovery", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(preview))
		}
		writeReleaseExecutionRecoveryPreview(preview)
		return 0
	}
	preview, err := client.PreviewReleaseEventRecovery(ctx, id, api.ReleaseEventRecoveryPreviewOptions{SubscriptionID: *sub, After: *after, Limit: *limit})
	if err != nil {
		return printErr("Could not preview release event recovery", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(preview))
	}
	writeReleaseEventRecoveryPreview(preview)
	return 0
}

func writeReleaseEventRecoveryPreview(p api.ReleaseEventRecoveryPreview) {
	_, _ = fmt.Fprintf(osStdout, "Event recovery for release %s\n", p.DeploymentID)
	_, _ = fmt.Fprintf(osStdout, "Cutover %s · rollback %s · restored %s\n", p.CutoverAt.Format(time.RFC3339Nano), p.RollbackAt.Format(time.RFC3339Nano), p.RestoredDeploymentID)
	if p.RetentionGap {
		_, _ = fmt.Fprintln(osStdout, "Some receipts in this window may be outside retained history.")
	}
	if p.SubscriptionID == "" {
		if len(p.Targets) == 0 {
			_, _ = fmt.Fprintln(osStdout, "No eligible ordinary subscriptions are enabled.")
			return
		}
		_, _ = fmt.Fprintln(osStdout, "Choose a restored subscription with --subscription-id.")
		for _, target := range p.Targets {
			_, _ = fmt.Fprintf(osStdout, "  %s  %s  %s\n", target.SubscriptionID, oneLine(target.Source), oneLine(target.Type))
		}
		return
	}
	_, _ = fmt.Fprintf(osStdout, "%d confirmed receipts out of %d examined\n", len(p.Receipts), p.ExaminedCount)
	for _, receipt := range p.Receipts {
		_, _ = fmt.Fprintf(osStdout, "  %s  %s\n", receipt.AcceptedAt.Format(time.RFC3339Nano), receipt.ReceiptURL)
	}
	for _, reason := range slices.Sorted(maps.Keys(p.Skipped)) {
		_, _ = fmt.Fprintf(osStdout, "  %s %d\n", reason, p.Skipped[reason])
	}
	if p.Selection != "" {
		_, _ = fmt.Fprintf(osStdout, "Selection %s\n", p.Selection)
	}
	if p.NextCursor != "" {
		_, _ = fmt.Fprintf(osStdout, "Next page --after %s\n", p.NextCursor)
	}
}

func writeReleaseExecutionRecoveryPreview(p api.ReleaseEventExecutionRecoveryPreview) {
	_, _ = fmt.Fprintf(osStdout, "Handler recovery for release %s · restored %s\n", p.DeploymentID, p.RestoredDeploymentID)
	_, _ = fmt.Fprintf(osStdout, "%d confirmed terminal failures out of %d examined\n", len(p.Executions), p.ExaminedCount)
	for _, item := range p.Executions {
		_, _ = fmt.Fprintf(osStdout, "  %s · %s · invocation %s · %s\n", item.FailedAt.Format(time.RFC3339Nano), item.FailureCode,
			item.InvocationID, api.EventReceiptURL(item.EventSource, item.EventID))
	}
	for _, reason := range slices.Sorted(maps.Keys(p.Skipped)) {
		_, _ = fmt.Fprintf(osStdout, "  %s %d\n", reason, p.Skipped[reason])
	}
	if p.Selection != "" {
		_, _ = fmt.Fprintf(osStdout, "Selection %s\n", p.Selection)
	}
	if p.NextCursor != "" {
		_, _ = fmt.Fprintf(osStdout, "Next page --after %s\n", p.NextCursor)
	}
}

func cmdReleaseEventRecoveryApply(args []string) int {
	fs := newFlagSet("release event-recovery apply", flag.ContinueOnError)
	app := fs.String("app", "", "app slug for release revisions")
	selection := fs.String("selection", "", "selection from the recovery preview")
	yes := fs.Bool("yes", false, "approve the selected recovery")
	executions := fs.Bool("executions", false, "replay the selected confirmed terminal handler failures")
	key := fs.String("idempotency-key", "", "key for a separate approval of the same selection")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || !*yes || *selection == "" {
		return releaseEventRecoveryUsage()
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	id, err := resolveDeploymentArg(ctx, client, *app, fs.Arg(0))
	if err != nil {
		return printErr("Could not resolve the deployment", err)
	}
	requestKey := strings.TrimSpace(*key)
	if requestKey == "" {
		digest := sha256.Sum256([]byte(id + "\x00" + *selection))
		requestKey = fmt.Sprintf("release-event-recovery-%x", digest)
	}
	ctx = api.ContextWithIdempotencyKey(ctx, requestKey)
	if *executions {
		job, err := client.ApplyReleaseEventExecutionRecovery(ctx, id, *selection)
		if err != nil {
			return printErr("Could not approve release handler recovery", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(job))
		}
		writeEventRecoveryJob(job)
		return 0
	}
	job, err := client.ApplyReleaseEventRecovery(ctx, id, *selection)
	if err != nil {
		return printErr("Could not create release event recovery backfill", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(job))
	}
	writeEventBackfillJob(job)
	return 0
}

func cmdReleaseEventRecoveryItems(args []string) int {
	fs := newFlagSet("release event-recovery items", flag.ContinueOnError)
	app := fs.String("app", "", "app slug for release revisions")
	job := fs.String("job", "", "handler recovery job ID")
	after := fs.Int64("after", 0, "return items after this position")
	limit := fs.Int("limit", api.EventRecoveryItemsPageMax, "items per page")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || *job == "" || *after < 0 || validateCLILimit("limit", *limit, api.EventRecoveryItemsPageMax) != nil {
		return releaseEventRecoveryUsage()
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	id, err := resolveDeploymentArg(ctx, client, *app, fs.Arg(0))
	if err != nil {
		return printErr("Could not resolve the deployment", err)
	}
	page, err := client.ListReleaseEventExecutionRecoveryItems(ctx, id, *job, *after, *limit)
	if err != nil {
		return printErr("Could not load release handler recovery items", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(page))
	}
	writeEventRecoveryItems(page.Items)
	if page.NextAfter > 0 {
		_, _ = fmt.Fprintf(osStdout, "Next page --after %d\n", page.NextAfter)
	}
	return 0
}
