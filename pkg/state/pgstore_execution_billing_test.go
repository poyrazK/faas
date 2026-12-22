//go:build !no_pg

package state_test

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 171
// ADR-171 amendment 1: a finished code run bills (memory_mb + 8) MB per
// running second, whole seconds rounded up, as one usage_minutes row
// (meter_kind 'execution') written with its ledger row; a run cancelled
// before it reached a VM bills nothing, and a repeated terminal write adds
// nothing.
func TestPgStoreExecutionBillsLikeJobs(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	account := pgExecutionAccount(t, store, ctx, "billing")
	base := time.Now().UTC().Add(time.Second)

	params := pgExecutionParams(t, account.ID, base, 0, "sealed-billing-payload")
	memoryMB := params.Request.Limits.MemoryMB
	created, err := store.CreateExecution(ctx, params)
	if err != nil {
		t.Fatalf("CreateExecution: %v", err)
	}
	claim, err := store.ClaimExecution(ctx, "schedd-billing", base.Add(time.Millisecond), time.Minute)
	if err != nil || claim.ID != created.ID {
		t.Fatalf("ClaimExecution = %#v, %v", claim, err)
	}
	if _, err := store.MarkExecutionRunning(ctx, created.ID, *claim.LeaseToken, base.Add(2*time.Millisecond)); err != nil {
		t.Fatalf("MarkExecutionRunning: %v", err)
	}
	exitCode := 0
	finished := base.Add(2600 * time.Millisecond)
	if _, err := store.CompleteExecution(ctx, state.CompleteExecutionParams{
		ID: created.ID, LeaseToken: *claim.LeaseToken, Status: api.ExecutionStatusSucceeded,
		Result: []byte(`{"ok":true}`), ExitCode: &exitCode,
		Usage:      api.ExecutionUsage{WallTimeMS: 2500, CPUTimeMS: 40, PeakMemoryMB: 30},
		FinishedAt: finished,
	}); err != nil {
		t.Fatalf("CompleteExecution: %v", err)
	}

	var rows int
	var mbSeconds, cpuUsec int64
	var kind string
	var ledgerMemory *int32
	if err := pool.QueryRow(ctx, `select count(*), coalesce(sum(mb_seconds), 0), coalesce(sum(cpu_usec), 0), coalesce(min(meter_kind), '')
		from usage_minutes where execution_id = $1::uuid and instance_id = $1::uuid and app_id is null and job_id is null`,
		created.ID).Scan(&rows, &mbSeconds, &cpuUsec, &kind); err != nil {
		t.Fatalf("read billed usage: %v", err)
	}
	if want := int64(memoryMB+api.PerVMOverheadMB) * 3; rows != 1 || kind != "execution" || mbSeconds != want || cpuUsec != 40_000 {
		t.Fatalf("billed usage = %d rows, kind %q, %d MB-s, %d cpu_usec; want 1 execution row, %d MB-s, 40000", rows, kind, mbSeconds, cpuUsec, want)
	}
	if err := pool.QueryRow(ctx, `select memory_mb from execution_usage_ledger where execution_id = $1::uuid`, created.ID).Scan(&ledgerMemory); err != nil {
		t.Fatalf("read ledger: %v", err)
	}
	if ledgerMemory == nil || int(*ledgerMemory) != memoryMB {
		t.Fatalf("ledger memory_mb = %v, want %d", ledgerMemory, memoryMB)
	}

	// A sweep that sees the terminal run again records nothing new.
	if _, err := store.SweepExecutions(ctx, finished.Add(time.Minute), 100); err != nil {
		t.Fatalf("SweepExecutions: %v", err)
	}
	if err := pool.QueryRow(ctx, `select count(*) from usage_minutes where execution_id = $1::uuid`, created.ID).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("billed rows after sweep = %d, %v; want 1", rows, err)
	}

	// Cancelled while queued: no VM, no bill.
	queued, err := store.CreateExecution(ctx, pgExecutionParams(t, account.ID, base.Add(time.Minute), 0, "sealed-queued-payload"))
	if err != nil {
		t.Fatalf("CreateExecution queued: %v", err)
	}
	if _, err := store.RequestExecutionCancellation(ctx, account.ID, queued.ID, base.Add(time.Minute+time.Millisecond)); err != nil {
		t.Fatalf("RequestExecutionCancellation: %v", err)
	}
	if err := pool.QueryRow(ctx, `select count(*) from usage_minutes where execution_id = $1::uuid`, queued.ID).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("queued cancel billed %d rows, %v; want 0", rows, err)
	}
}

// adr: 171
// ADR-171 amendment 1: a finished run's output is kept for the plan's log
// archive window, then cleared with its stdout/stderr replay events; the run,
// its status and its billed usage stay.
func TestPgStoreExecutionOutputRetention(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	account := pgExecutionAccount(t, store, ctx, "retention") // Pro: 30 days
	finish := func(payload string, at time.Time) string {
		t.Helper()
		created, err := store.CreateExecution(ctx, pgExecutionParams(t, account.ID, at, 0, payload))
		if err != nil {
			t.Fatalf("CreateExecution: %v", err)
		}
		claim, err := store.ClaimExecution(ctx, "schedd-retention", at.Add(time.Millisecond), time.Minute)
		if err != nil || claim.ID != created.ID {
			t.Fatalf("ClaimExecution = %#v, %v", claim, err)
		}
		if _, err := store.MarkExecutionRunning(ctx, created.ID, *claim.LeaseToken, at.Add(2*time.Millisecond)); err != nil {
			t.Fatalf("MarkExecutionRunning: %v", err)
		}
		exitCode := 0
		if _, err := store.CompleteExecution(ctx, state.CompleteExecutionParams{
			ID: created.ID, LeaseToken: *claim.LeaseToken, Status: api.ExecutionStatusSucceeded,
			Result: []byte(`{"kept":"until the window"}`), Stdout: "hello\n", ExitCode: &exitCode,
			Usage:      api.ExecutionUsage{WallTimeMS: 1000, CPUTimeMS: 5, PeakMemoryMB: 20},
			FinishedAt: at.Add(1500 * time.Millisecond),
		}); err != nil {
			t.Fatalf("CompleteExecution: %v", err)
		}
		return created.ID
	}
	now := time.Now().UTC()
	// The first run finished 40 days ago, past Pro's 30-day window.
	old := finish("sealed-old", now.Add(-40*24*time.Hour))
	fresh := finish("sealed-fresh", now.Add(time.Second))
	// The terminal-immutability guard still refuses any other edit.
	if _, err := pool.Exec(ctx, `update executions set stdout = '' where id = $1::uuid`, fresh); err == nil {
		t.Fatal("database allowed clearing a finished run's output without expiring it")
	}
	if _, err := pool.Exec(ctx, `update executions set stdout = '', result = null, result_bytes = 0, output_expired_at = now(), exit_code = 1 where id = $1::uuid`, fresh); err == nil {
		t.Fatal("database allowed an expiry that also rewrote the exit code")
	}

	got, err := store.ClearExpiredExecutionOutput(ctx, state.JobLogRetentionBatch{
		Windows: []state.JobLogRetentionWindow{{Plan: api.PlanPro, Days: 30}}, FloorDays: 1, MaxRuns: 100,
	})
	if err != nil {
		t.Fatalf("ClearExpiredExecutionOutput: %v", err)
	}
	if got.Runs != 1 || got.More {
		t.Fatalf("cleared = %+v, want one run", got)
	}
	var stdout, status string
	var resultNull, expired bool
	var outputEvents, billed int
	if err := pool.QueryRow(ctx, `select stdout, status, result is null, output_expired_at is not null,
		(select count(*) from execution_events where execution_id = e.id and event_type in ('stdout','stderr')),
		(select count(*) from usage_minutes where execution_id = e.id)
		from executions e where id = $1::uuid`, old).Scan(&stdout, &status, &resultNull, &expired, &outputEvents, &billed); err != nil {
		t.Fatalf("read old run: %v", err)
	}
	if stdout != "" || !resultNull || !expired || status != "succeeded" || outputEvents != 0 || billed != 1 {
		t.Fatalf("old run: stdout=%q result_null=%t expired=%t status=%s output_events=%d billed=%d", stdout, resultNull, expired, status, outputEvents, billed)
	}
	if err := pool.QueryRow(ctx, `select stdout, output_expired_at is not null from executions where id = $1::uuid`, fresh).Scan(&stdout, &expired); err != nil {
		t.Fatalf("read fresh run: %v", err)
	}
	if stdout != "hello\n" || expired {
		t.Fatalf("fresh run lost its output inside the window: stdout=%q expired=%t", stdout, expired)
	}
	// The API reads the expiry through the store row (output_expired_at).
	if row, err := store.ExecutionByID(ctx, account.ID, old); err != nil || row.OutputExpiredAt == nil {
		t.Fatalf("old run row: OutputExpiredAt=%v err=%v", row.OutputExpiredAt, err)
	}
	if row, err := store.ExecutionByID(ctx, account.ID, fresh); err != nil || row.OutputExpiredAt != nil {
		t.Fatalf("fresh run row: OutputExpiredAt=%v err=%v", row.OutputExpiredAt, err)
	}
}

// adr: 171
// ADR-171 amendment 8: production recorded 0 ms for every timed-out and
// cancelled run, so none of them were billed.
func TestPgStoreInterruptedRunsBillTheirTime(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	account := pgExecutionAccount(t, store, ctx, "interrupted")
	var memoryMB int
	checkInterruptedRunsBillTheirTime(t, store, func(at time.Time) state.CreateExecutionParams {
		params := pgExecutionParams(t, account.ID, at, 5000, "sealed-interrupted-payload")
		memoryMB = params.Request.Limits.MemoryMB
		return params
	})
	// 4000 + 1500 + 500 ms, each rounded up to whole seconds; the run whose
	// scheduler died has no row.
	var rows int
	var mbSeconds int64
	if err := pool.QueryRow(ctx, `select count(*), coalesce(sum(mb_seconds), 0) from usage_minutes where account_id = $1::uuid and meter_kind = 'execution'`, account.ID).Scan(&rows, &mbSeconds); err != nil {
		t.Fatal(err)
	}
	if want := int64(memoryMB+api.PerVMOverheadMB) * 7; rows != 3 || mbSeconds != want {
		t.Fatalf("billed %d rows, %d MB-s; want 3 rows, %d MB-s", rows, mbSeconds, want)
	}
}
