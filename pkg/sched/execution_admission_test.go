package sched

// adr: 171 — amendment 8.

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type ledgerExecutionAdmitter struct {
	ledger    *NodeLedger
	ceilingMB int
	refused   atomic.Int32
}

func (a *ledgerExecutionAdmitter) AdmitExecution(_ context.Context, r ExecutionRestoreRequest) (func(), error) {
	if err := a.ledger.Admit(Request{Instance: r.ID, Plan: api.PlanPro, Kind: KindExecution, RAMMB: 128, VCPU: 1, NodeID: "n", NodeCeilingMB: a.ceilingMB}); err != nil {
		a.refused.Add(1)
		return nil, err
	}
	return func() { a.ledger.Release(r.ID) }, nil
}

func succeedingExecutionBackend(during func()) ExecutionBackend {
	return executionBackendFunc(func(context.Context, ExecutionRestoreRequest) (ExecutionSession, error) {
		return executionSessionFuncs{
			execute: func(context.Context, ExecutionPayload) (ExecutionOutcome, error) {
				during()
				return ExecutionOutcome{Status: api.ExecutionStatusSucceeded, Result: []byte(`null`)}, nil
			},
			destroy: func(context.Context) error { return nil },
		}, nil
	})
}

func TestExecutionReservesNodeMemoryWhileItsVMLives(t *testing.T) {
	store, _, _, _ := newExecutionCoordinatorFixture(t, 1, 5000)
	ledger := NewNodeLedger()
	var during int
	c := NewExecutionCoordinator(store, succeedingExecutionBackend(func() { during = ledger.ResidentRAMForNode("n") }), executionCoordinatorTestConfig(), nil).
		WithAdmission(&ledgerExecutionAdmitter{ledger: ledger, ceilingMB: 1000})
	if processed, err := c.ProcessNext(context.Background()); err != nil || !processed {
		t.Fatalf("ProcessNext = %v, %v", processed, err)
	}
	if want := 128 + api.PerVMOverheadMB; during != want {
		t.Fatalf("reserved while running = %d MB, want %d", during, want)
	}
	if after := ledger.ResidentRAMForNode("n"); after != 0 {
		t.Fatalf("reserved after teardown = %d MB, want 0", after)
	}
}

func TestExecutionWaitsForNodeMemory(t *testing.T) {
	store, account, runs, _ := newExecutionCoordinatorFixture(t, 1, 5000)
	ledger := NewNodeLedger()
	if err := ledger.Admit(Request{Instance: "tenant", AppID: "a", Plan: api.PlanPro, RAMMB: 512, VCPU: 1, MaxConcurrency: 1, NodeID: "n", NodeCeilingMB: 600}); err != nil {
		t.Fatal(err)
	}
	admitter := &ledgerExecutionAdmitter{ledger: ledger, ceilingMB: 600}
	c := NewExecutionCoordinator(store, succeedingExecutionBackend(func() {}), executionCoordinatorTestConfig(), nil).WithAdmission(admitter)
	done := make(chan error, 1)
	go func() { _, err := c.ProcessNext(context.Background()); done <- err }()
	eventually(t, 2*time.Second, func() bool { return admitter.refused.Load() > 0 })
	ledger.Release("tenant")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	row, err := store.ExecutionByID(context.Background(), account.ID, runs[0].ID)
	if err != nil || row.Status != api.ExecutionStatusSucceeded {
		t.Fatalf("run = %s, %v; want it to start once memory freed up", row.Status, err)
	}
}

func TestExecutionWithoutNodeMemoryTimesOutUnbilled(t *testing.T) {
	store, account, runs, _ := newExecutionCoordinatorFixture(t, 1, 400)
	c := NewExecutionCoordinator(store, succeedingExecutionBackend(func() { t.Error("run started without a reservation") }), executionCoordinatorTestConfig(), nil).
		WithAdmission(&ledgerExecutionAdmitter{ledger: NewNodeLedger(), ceilingMB: 64})
	if _, err := c.ProcessNext(context.Background()); err != nil {
		t.Fatal(err)
	}
	row, err := store.ExecutionByID(context.Background(), account.ID, runs[0].ID)
	if err != nil || row.Status != api.ExecutionStatusTimedOut || row.Usage.WallTimeMS != 0 {
		t.Fatalf("run = %s, wall %d ms, %v; want timed_out and unbilled", row.Status, row.Usage.WallTimeMS, err)
	}
}

// Measurements sum instances rows, which code runs do not have.
func TestMeasuredAdmissionChargesCodeRuns(t *testing.T) {
	ledger := NewNodeLedger()
	if err := ledger.Admit(Request{Instance: "run", Plan: api.PlanPro, Kind: KindExecution, RAMMB: 512, VCPU: 1, NodeID: "n", NodeCeilingMB: 2000}); err != nil {
		t.Fatal(err)
	}
	ledger.EnableMeasuredAdmission(func(string) (int, time.Time, bool) { return 100, time.Now().Add(time.Hour), true })
	if got, want := ledger.AdmissionUsedMB("n"), 100+512+api.PerVMOverheadMB; got != want {
		t.Fatalf("admission used = %d MB, want %d", got, want)
	}
}

type pollCountingExecutionStore struct {
	state.ExecutionStore
	polling, overlapped atomic.Int32
}

func (s *pollCountingExecutionStore) ClaimExecution(ctx context.Context, owner string, at time.Time, ttl time.Duration) (state.ExecutionClaim, error) {
	if s.polling.Add(1) > 1 {
		s.overlapped.Add(1)
	}
	defer s.polling.Add(-1)
	time.Sleep(2 * time.Millisecond)
	return s.ExecutionStore.ClaimExecution(ctx, owner, at, ttl)
}

func TestIdleExecutionWorkersPollOneAtATime(t *testing.T) {
	inner, _, _, _ := newExecutionCoordinatorFixture(t, 0, 1000)
	store := &pollCountingExecutionStore{ExecutionStore: inner}
	config := executionCoordinatorTestConfig()
	config.Enabled, config.MaxConcurrent = true, 16
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if err := NewExecutionCoordinator(store, succeedingExecutionBackend(func() {}), config, nil).Run(ctx); err != nil {
		t.Fatal(err)
	}
	if n := store.overlapped.Load(); n != 0 {
		t.Fatalf("%d queue polls overlapped, want one idle poller", n)
	}
}
