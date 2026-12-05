package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func cmdEventsBackfill(args []string) int {
	flags, positional := splitArgsForFlags(args, "yes", "allow-expired")
	fs := newFlagSet("events backfill", flag.ContinueOnError)
	subscription := fs.String("subscription-id", "", "target ordinary application subscription UUID")
	from := fs.String("from", "", "inclusive acceptance timestamp (RFC3339)")
	until := fs.String("until", "", "exclusive acceptance timestamp (RFC3339)")
	allowExpired := fs.Bool("allow-expired", false, "explicitly bypass delivery age for this historical backfill")
	yes := fs.Bool("yes", false, "confirm that matching historical events may invoke this consumer")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	start, startErr := time.Parse(time.RFC3339Nano, *from)
	end, endErr := time.Parse(time.RFC3339Nano, *until)
	subID, subErr := uuid.Parse(*subscription)
	req := api.EventReplayBackfillRequest{AllowExpired: *allowExpired, From: start, Until: end}
	if len(positional) != 1 || rejectUnexpectedFlagArgs(fs) || !*yes || startErr != nil || endErr != nil || subErr != nil || req.Validate() != nil {
		PrintUsage(os.Stderr, "usage: gregale event backfill create <app> --subscription-id UUID --since RFC3339 --until RFC3339 --yes", "events")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	job, err := client.CreateEventReplayBackfill(context.Background(), positional[0], subID.String(), req)
	if err != nil {
		return printErr("Event backfill creation failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(job))
	}
	writeEventBackfillJob(job)
	return 0
}

func cmdEventsBackfillStatus(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("events backfill-status", flag.ContinueOnError)
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if len(positional) != 1 || rejectUnexpectedFlagArgs(fs) {
		PrintUsage(os.Stderr, "usage: gregale event backfill get <job-id>", "events")
		return 1
	}
	if _, err := uuid.Parse(positional[0]); err != nil {
		PrintUsage(os.Stderr, "usage: gregale event backfill get <job-id>", "events")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	job, err := client.GetEventReplayBackfill(context.Background(), positional[0])
	if err != nil {
		return printErr("Event backfill status failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(job))
	}
	writeEventBackfillJob(job)
	return 0
}

func cmdEventsBackfillItems(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("events backfill-items", flag.ContinueOnError)
	stateFilter := fs.String("state", "", "filter by a routing outcome state")
	after := fs.String("after", "", "opaque continuation cursor from the previous page")
	limit := fs.Int("limit", api.EventReplayBackfillItemsPageDefault, "items per page (1..100; default 50)")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if len(positional) != 1 || rejectUnexpectedFlagArgs(fs) || validateCLILimit("limit", *limit, api.EventReplayBackfillItemsPageMax) != nil {
		PrintUsage(os.Stderr, "usage: gregale event backfill items <job-id> [--state STATE] [--limit N] [--cursor CURSOR]", "events")
		return 1
	}
	if _, err := uuid.Parse(positional[0]); err != nil {
		PrintUsage(os.Stderr, "usage: gregale event backfill items <job-id> [--state STATE] [--limit N] [--cursor CURSOR]", "events")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	page, err := client.ListEventReplayBackfillItems(context.Background(), positional[0], *stateFilter, *after, *limit)
	if err != nil {
		return printErr("Event backfill item read failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(page))
	}
	if len(page.Items) == 0 {
		_, _ = fmt.Fprintf(osStdout, "No backfill items on this page for job %s.\n", page.JobID)
	}
	for _, item := range page.Items {
		_, _ = fmt.Fprintf(osStdout, "%s %s %s %s attempts=%d retryable=%t", item.AcceptedAt.Format(time.RFC3339Nano), oneLine(item.EventSource), oneLine(item.EventID), item.State, item.Attempts, item.Retryable)
		if item.FailureCode != "" {
			_, _ = fmt.Fprintf(osStdout, " failure=%s", oneLine(item.FailureCode))
		}
		if item.LastError != "" {
			_, _ = fmt.Fprintf(osStdout, " error=%s", oneLine(item.LastError))
			if item.DetailsTruncated {
				_, _ = fmt.Fprint(osStdout, " [truncated]")
			}
		}
		_, _ = fmt.Fprintln(osStdout)
		if item.Execution != nil {
			_, _ = fmt.Fprintf(osStdout, "  Handler %s · %d attempts · %s\n", item.Execution.State, item.Execution.Attempts, item.Execution.Source)
		}
		if item.InvocationID != "" && item.ReplayGeneration != nil {
			_, _ = fmt.Fprintf(osStdout, "  Invocation %s · generation %d\n", item.InvocationID, *item.ReplayGeneration)
		}
		if item.WorkflowRunID != "" {
			_, _ = fmt.Fprintf(osStdout, "  Workflow run: %s", item.WorkflowRunID)
			if item.WorkflowRunStatus != "" {
				_, _ = fmt.Fprintf(osStdout, " (%s)", oneLine(item.WorkflowRunStatus))
			}
			_, _ = fmt.Fprintln(osStdout)
		}
		if item.ReceiptURL != "" {
			_, _ = fmt.Fprintf(osStdout, "  Delivery inspection: %s\n", oneLine(item.ReceiptURL))
		}
		if item.AttemptHistoryURL != "" {
			_, _ = fmt.Fprintf(osStdout, "  Handler attempts: %s\n", oneLine(item.AttemptHistoryURL))
		}
	}
	if page.NextAfter != "" {
		_, _ = fmt.Fprintf(osStdout, "Next page: gregale event backfill items %s --limit %d", page.JobID, *limit)
		if *stateFilter != "" {
			_, _ = fmt.Fprintf(osStdout, " --state %s", *stateFilter)
		}
		_, _ = fmt.Fprintf(osStdout, " --after %s\n", page.NextAfter)
	}
	return 0
}

func cmdEventsBackfillRetry(args []string) int {
	flags, positional := splitArgsForFlags(args, "yes")
	fs := newFlagSet("events backfill-retry", flag.ContinueOnError)
	limit := fs.Int("limit", api.EventReplayBackfillRetryMax, "failed routing recipients to requeue (1..100)")
	yes := fs.Bool("yes", false, "confirm requeueing failed event deliveries")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if len(positional) != 1 || rejectUnexpectedFlagArgs(fs) || !*yes || validateCLILimit("limit", *limit, api.EventReplayBackfillRetryMax) != nil {
		PrintUsage(os.Stderr, "usage: gregale event backfill retry <job-id> [--limit N] --yes", "events")
		return 1
	}
	if _, err := uuid.Parse(positional[0]); err != nil {
		PrintUsage(os.Stderr, "usage: gregale event backfill retry <job-id> [--limit N] --yes", "events")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	result, err := client.RetryFailedEventReplayBackfill(context.Background(), positional[0], *limit)
	if err != nil {
		return printErr("Event backfill retry failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	_, _ = fmt.Fprintf(osStdout, "Requeued %d failed routing deliveries; %d remain retryable.\n", result.RetriedCount, result.RemainingRetryableCount)
	writeEventBackfillJob(result.Job)
	return 0
}

// cmdEventsBackfillCancel ends a running backfill (ADR-20261028095548).
func cmdEventsBackfillCancel(args []string) int {
	const usage = "usage: gregale event backfill cancel <job-id> --yes"
	flags, positional := splitArgsForFlags(args, "yes")
	fs := newFlagSet("events backfill-cancel", flag.ContinueOnError)
	yes := fs.Bool("yes", false, "confirm dropping the job's undelivered events")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if len(positional) != 1 || rejectUnexpectedFlagArgs(fs) || !*yes {
		PrintUsage(os.Stderr, usage, "events")
		return 1
	}
	if _, err := uuid.Parse(positional[0]); err != nil {
		PrintUsage(os.Stderr, usage, "events")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	job, err := client.CancelEventReplayBackfill(context.Background(), positional[0])
	if err != nil {
		return printErr("Event backfill cancel failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(job))
	}
	writeEventBackfillJob(job)
	return 0
}

func writeEventBackfillJob(job api.EventReplayBackfillJobResponse) {
	target := job.SubscriptionID
	if job.ConsumerKind == "workflow" {
		target = "workflow/" + job.WorkflowName
	}
	_, _ = fmt.Fprintf(osStdout, "Backfill %s for %s / %s: %s\n", job.ID, oneLine(job.AppSlug), oneLine(target), job.State)
	if job.LastFailure != "" {
		_, _ = fmt.Fprintf(osStdout, "Last processing failure: %s\n", job.LastFailure)
	}
	if job.WorkflowRevision != "" {
		_, _ = fmt.Fprintf(osStdout, "Captured workflow revision: %s\n", job.WorkflowRevision)
	}
	_, _ = fmt.Fprintf(osStdout, "Acceptance window: [%s, %s) | cutoff: %s | scan complete: %t\n", job.From.Format(time.RFC3339Nano), job.Until.Format(time.RFC3339Nano), job.CutoffAt.Format(time.RFC3339Nano), job.ScanComplete)
	_, _ = fmt.Fprintf(osStdout, "Scanned %d | matched %d | filtered %d | pending %d | processing %d | enqueued %d | failed %d\n", job.Progress.Scanned, job.Progress.Matched, job.Progress.Filtered, job.Progress.Pending, job.Progress.Processing, job.Progress.Enqueued, job.Progress.Failed)
	_, _ = fmt.Fprintf(osStdout, "Retryable failed: %d\n", job.Progress.RetryableFailed)
	_, _ = fmt.Fprintf(osStdout, "Skipped: captured %d | unknown membership %d | existing target %d | unsettled receipt %d\n", job.Progress.SkippedCaptured, job.Progress.SkippedUnknown, job.Progress.SkippedExisting, job.Progress.SkippedUnsettled)
	if job.Progress.Cancelled > 0 {
		_, _ = fmt.Fprintf(osStdout, "Cancelled undelivered: %d\n", job.Progress.Cancelled)
	}
	if job.Execution != nil {
		_, _ = fmt.Fprintln(osStdout, backfillExecutionLine(*job.Execution))
		return
	}
	_, _ = fmt.Fprintln(osStdout, "Routing enqueued handler invocations; it does not mean the handler completed. Retained history is not a complete archive.")
}
