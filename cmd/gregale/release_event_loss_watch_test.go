package main

import (
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestReleaseEventLossWatchLines(t *testing.T) {
	now := time.Date(2026, 11, 30, 13, 0, 0, 0, time.UTC)
	watch := &api.ReleaseEventLossWatch{
		DeploymentID: "watched-id", Status: api.ReleaseEventLossWatchExceeded, StartedAt: now,
		DeadlineAt: now.Add(time.Minute), ExaminedCount: 3, MatchedCount: 2, LostEventCount: 1, MinEvents: 2,
		Examples:    []api.ReleaseEventRecoveryReceipt{{ReceiptURL: api.EventReceiptURL("billing.us", "invoice-150")}},
		RecoveryURL: "/v1/deployments/watched-id/event-recovery",
		Rollback: &api.ReleaseEventLossRollback{
			Status: api.ReleaseEventLossRollbackVerified, OperationID: "rollback-id",
		},
	}
	if len(releaseEventLossWatchLines(nil)) != 0 {
		t.Fatal("missing watch should render no lines")
	}
	got := strings.Join(releaseEventLossWatchLines(watch), "\n")
	for _, want := range []string{"exceeded", "1 lost of 2", "2026-11-30T13:01:00Z", "invoice-150",
		"Event loss rollback verified", "Rollback operation rollback-id",
		"gregale release event-recovery preview watched-id"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
}
