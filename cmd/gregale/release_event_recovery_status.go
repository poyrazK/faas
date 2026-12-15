package main

import (
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
)

func releaseEventRecoveryLines(deployment string, status *api.ReleaseEventRecoveryStatus) []string {
	if status == nil {
		return nil
	}
	lines := make([]string, 0, 4*len(status.Jobs)+1)
	for _, job := range status.Jobs {
		lines = append(lines,
			fmt.Sprintf("Event recovery backfill %s · %d selected · routing %s", job.JobID, job.SelectedCount, job.State),
			fmt.Sprintf("  Routing pending %d · failed %d · skipped %d · cancelled %d", job.RoutingPending, job.RoutingFailed, job.RoutingSkipped, job.RoutingCancelled),
			"  "+backfillExecutionLine(job.Execution),
			"  Details  gregale event backfill items "+job.JobID,
		)
	}
	if status.Truncated {
		lines = append(lines, "Showing the newest retained event recovery backfills for this release.")
	}
	for _, job := range status.ExecutionJobs {
		lines = append(lines, fmt.Sprintf("Release handler recovery %s · %s · %d selected · %d pending · %d skipped · %d cancelled",
			job.ID, job.State, job.SelectedCount, job.PendingCount, job.SkippedCount, job.CancelledCount))
		if job.Execution != nil {
			lines = append(lines, "  "+backfillExecutionLine(*job.Execution))
		}
		lines = append(lines, "  Details  gregale release event-recovery items "+deployment+" --job "+job.ID)
	}
	if status.ExecutionsTruncated {
		lines = append(lines, "Showing the newest retained handler recovery jobs for this release.")
	}
	return lines
}

func backfillExecutionLine(execution api.EventRecoveryExecutionSummary) string {
	pending := execution.Queued + execution.Running + execution.Retrying
	return fmt.Sprintf("Handlers · %d admitted · %d pending · %d succeeded · %d failed · %d dead-lettered · %d expired · %d cancelled · %d superseded · %d unknown",
		execution.TrackedCount, pending, execution.Succeeded, execution.Failed, execution.DeadLettered,
		execution.Expired, execution.Cancelled, execution.Superseded, execution.Unknown)
}
