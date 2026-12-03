package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func releaseEventLossWatchLines(watch *api.ReleaseEventLossWatch) []string {
	if watch == nil {
		return nil
	}
	lines := []string{fmt.Sprintf("Event loss watch %s · %d lost of %d predecessor matches (budget %d, minimum sample %d)",
		watch.Status, watch.LostEventCount, watch.MatchedCount, watch.MaxEventLoss, watch.MinEvents)}
	lines = append(lines, fmt.Sprintf("  Cutover %s · deadline %s · %d receipts examined",
		watch.StartedAt.Format(time.RFC3339), watch.DeadlineAt.Format(time.RFC3339), watch.ExaminedCount))
	if watch.Status == api.ReleaseEventLossWatchInconclusive {
		lines = append(lines, "  "+strings.ReplaceAll(watch.Reason, "_", " "))
	}
	if watch.Incomplete {
		lines = append(lines, fmt.Sprintf("  Evidence incomplete · %d receipts could not be verified", watch.UnknownCount))
	}
	for _, receipt := range watch.Examples {
		lines = append(lines, "  Event receipt "+receipt.ReceiptURL)
	}
	lines = appendEventWatchRollbackLines(lines, "Event loss rollback", watch.Rollback)
	if watch.RecoveryURL != "" {
		lines = append(lines, "  Recovery preview  gregale release event-recovery preview "+watch.DeploymentID)
	}
	return lines
}

func appendEventWatchRollbackLines(lines []string, label string, r *api.ReleaseEventLossRollback) []string {
	if r == nil {
		return lines
	}
	line := "  " + label + " " + r.Status
	if r.Code != "" {
		line += " (" + r.Code + ")"
	}
	lines = append(lines, line)
	if r.OperationID != "" {
		lines = append(lines, "  Rollback operation "+r.OperationID)
	}
	return lines
}
