package state_test

// adr: 171 — amendment 8.

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type interruptedRunStore interface {
	CreateExecution(context.Context, state.CreateExecutionParams) (state.Execution, error)
	ClaimExecution(context.Context, string, time.Time, time.Duration) (state.ExecutionClaim, error)
	MarkExecutionRunning(context.Context, string, string, time.Time) (state.Execution, error)
	RequestExecutionCancellation(context.Context, string, string, time.Time) (state.Execution, error)
	CompleteExecution(context.Context, state.CompleteExecutionParams) (state.Execution, error)
	SweepExecutions(context.Context, time.Time, int) (state.ExecutionSweepResult, error)
	ExecutionByID(context.Context, string, string) (state.Execution, error)
}

// checkInterruptedRunsBillTheirTime runs the same cases against MemStore and
// PgStore. Every run has a 5 s deadline and starts 1 s after it is created.
func checkInterruptedRunsBillTheirTime(t *testing.T, store interruptedRunStore, newRun func(at time.Time) state.CreateExecutionParams) {
	ctx := context.Background()
	base := time.Now().UTC().Add(time.Second).Truncate(time.Millisecond)
	for i, tc := range []struct {
		name      string
		lease     time.Duration
		cancelAt  time.Duration // 0: never
		completed time.Duration // 0: the sweeper ends it
		sweepAt   time.Duration
		status    api.ExecutionStatus
		wantMS    int64
	}{
		{"timed out", time.Minute, 0, 0, 6 * time.Second, api.ExecutionStatusTimedOut, 4000},
		{"cancelled, acknowledged later", time.Minute, 2500 * time.Millisecond, 4 * time.Second, 0, api.ExecutionStatusCancelled, 1500},
		{"cancelled, swept", 2 * time.Second, 1500 * time.Millisecond, 0, 4 * time.Second, api.ExecutionStatusCancelled, 500},
		{"scheduler died", 2 * time.Second, 0, 0, 4 * time.Second, api.ExecutionStatusFailed, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			at := base.Add(time.Duration(i) * time.Hour)
			params := newRun(at)
			params.DeadlineAt = at.Add(5 * time.Second)
			run, err := store.CreateExecution(ctx, params)
			if err != nil {
				t.Fatal(err)
			}
			claim, err := store.ClaimExecution(ctx, "schedd", at.Add(time.Millisecond), tc.lease)
			if err != nil || claim.ID != run.ID {
				t.Fatalf("claim = %s, %v", claim.ID, err)
			}
			if _, err := store.MarkExecutionRunning(ctx, run.ID, *claim.LeaseToken, at.Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			if tc.cancelAt != 0 {
				if _, err := store.RequestExecutionCancellation(ctx, run.AccountID, run.ID, at.Add(tc.cancelAt)); err != nil {
					t.Fatal(err)
				}
			}
			if tc.completed != 0 {
				_, err = store.CompleteExecution(ctx, state.CompleteExecutionParams{ID: run.ID, LeaseToken: *claim.LeaseToken, Status: tc.status, FinishedAt: at.Add(tc.completed)})
			} else {
				_, err = store.SweepExecutions(ctx, at.Add(tc.sweepAt), 10)
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := store.ExecutionByID(ctx, run.AccountID, run.ID)
			if err != nil || got.Status != tc.status || got.Usage.WallTimeMS != tc.wantMS {
				t.Fatalf("run = %s, wall %d ms, %v; want %s, %d ms", got.Status, got.Usage.WallTimeMS, err, tc.status, tc.wantMS)
			}
		})
	}
}

func TestMemStoreInterruptedRunsBillTheirTime(t *testing.T) {
	store := state.NewMemStore()
	account := executionTestAccount(t, store, "interrupted")
	checkInterruptedRunsBillTheirTime(t, store, func(at time.Time) state.CreateExecutionParams {
		return executionTestParams(t, account.ID, at, 5000, "interrupted")
	})
}
