package main

import (
	"context"
	"testing"
	"time"
)

func TestWaitForPostgresRecoveryCIHandoff(t *testing.T) {
	t.Run("time for the first read counts", func(t *testing.T) {
		decision, stats := waitForPostgresRecoveryCIHandoff(150*time.Millisecond, func(ctx context.Context) postgresRecoveryCILiveDecision {
			<-ctx.Done()
			return postgresRecoveryCILiveDecision{Outcome: "retry", RetryWindow: "open"}
		})
		if decision.Outcome != "error" || decision.Code != "wait_budget_exhausted" ||
			stats.StopReason != "wait_budget_exhausted" || stats.Reads != 1 {
			t.Fatalf("decision %+v polling %+v", decision, stats)
		}
	})

	t.Run("server closes its window during a read", func(t *testing.T) {
		reads := 0
		var pending postgresRecoveryCILiveDecision
		decision, stats := waitForPostgresRecoveryCIHandoff(5*time.Second, func(ctx context.Context) postgresRecoveryCILiveDecision {
			reads++
			if reads == 1 {
				now := time.Now()
				until := now.Add(500 * time.Millisecond)
				pending = postgresRecoveryCILiveDecision{
					Outcome: "wait", Code: "backup_schedule_recovery_in_progress", CheckedAt: now,
					Next:         postgresRecoveryCINext{Action: "poll", PollUntil: &until},
					pollInterval: time.Millisecond, pollUntil: until,
				}
				return pending
			}
			if deadline, ok := ctx.Deadline(); !ok || !deadline.Equal(pending.pollUntil) {
				t.Errorf("read uses deadline %v, want %v", deadline, pending.pollUntil)
			}
			<-ctx.Done()
			return postgresRecoveryCILiveDecision{Outcome: "retry", RetryWindow: "open"}
		})
		if decision.Outcome != "wait" || decision.Code != pending.Code || decision.Next.Action != "wait" || !decision.CheckedAt.Equal(pending.CheckedAt) ||
			stats.StopReason != "poll_window_closed" || stats.Reads != 2 {
			t.Fatalf("decision %+v polling %+v", decision, stats)
		}
	})

	t.Run("server omits its polling window", func(t *testing.T) {
		decision, stats := waitForPostgresRecoveryCIHandoff(time.Second, func(context.Context) postgresRecoveryCILiveDecision {
			return postgresRecoveryCILiveDecision{Outcome: "wait", Next: postgresRecoveryCINext{Action: "wait"}}
		})
		if decision.Outcome != "wait" || stats.StopReason != "polling_unavailable" || stats.Reads != 1 {
			t.Fatalf("decision %+v polling %+v", decision, stats)
		}
	})
}
