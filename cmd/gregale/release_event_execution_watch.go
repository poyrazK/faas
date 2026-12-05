package main

import (
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
)

func releaseEventExecutionWatchLines(watch *api.ReleaseEventExecutionWatch) []string {
	if watch == nil {
		return nil
	}
	lines := []string{
		fmt.Sprintf("Event execution watch %s (%s)", watch.Status, watch.Reason),
		fmt.Sprintf("  Confirmed events %d (minimum %d), failed events %d (budget %d)", watch.ConfirmedEvents, watch.MinEvents, watch.FailedEvents, watch.MaxFailedEvents),
		fmt.Sprintf("  %d succeeded, %d retried, %d failed, %d dead-lettered, %d pending, %d unknown", watch.Succeeded, watch.Retried, watch.Failed, watch.DeadLettered, watch.Pending, watch.Unknown),
	}
	if watch.MaxTerminalFailedEvents != nil {
		lines = append(lines, fmt.Sprintf("  Confirmed terminal events %d, terminal failures %d (rollback budget %d)",
			watch.ConfirmedTerminalEvents, watch.TerminalFailedEvents, *watch.MaxTerminalFailedEvents))
	}
	if watch.Truncated {
		lines = append(lines, "  Sample limit reached")
	}
	for _, example := range watch.Examples {
		lines = append(lines, "  Event receipt "+example.ReceiptURL)
	}
	return appendEventWatchRollbackLines(lines, "Event handler rollback", watch.Rollback)
}
