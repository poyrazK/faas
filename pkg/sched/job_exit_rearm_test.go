// adr: 521 — a job-backed Operation settles only from its native task's exit.
package sched

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

// lostJobExitWaiter stands in for the supervisor of a schedd that dies: it
// waits until its lifecycle context ends and reports nothing.
type lostJobExitWaiter struct{ started chan struct{} }

func (w *lostJobExitWaiter) WaitJobExit(ctx context.Context, _ JobExitSpec) (JobExitResult, error) {
	close(w.started)
	<-ctx.Done()
	return JobExitResult{}, ctx.Err()
}

// heldJobExitWaiter answers with a success once released and counts calls.
type heldJobExitWaiter struct {
	calls   atomic.Int32
	release chan struct{}
	spec    atomic.Pointer[JobExitSpec]
}

func (w *heldJobExitWaiter) WaitJobExit(_ context.Context, spec JobExitSpec) (JobExitResult, error) {
	w.calls.Add(1)
	w.spec.Store(&spec)
	<-w.release
	return JobExitResult{ExitCode: 0, ErrorClass: "succeeded", LeaseToken: spec.LeaseToken}, nil
}

// A schedd restart loses the dispatch-time exit supervisor. The successor's
// reaper tick must supervise the still-claimed attempt again, exactly once,
// so the task settles instead of waiting forever on a lease vmmd keeps fresh.
func TestRearmJobExitWatchesSettlesTaskAfterSchedulerRestart(t *testing.T) {
	store := state.NewMemStore()
	acct, job, run := seedJobRun(t, store, json.RawMessage(`{}`), json.RawMessage(`{}`))
	lease := AdaptJobLeaser(NewMemLeaser(nil))
	ctx := context.Background()

	firstCtx, stopFirst := context.WithCancel(ctx)
	lost := &lostJobExitWaiter{started: make(chan struct{})}
	first := newEngine(t, store, &fakeVMM{}, &fakeNotifier{}, "1.10.0").
		WithJobLeaser(lease).WithJobVmmClient(&recordingJobVMM{}).WithJobExitWaiter(lost)
	first.jobContext = firstCtx
	woke, err := first.WakeJob(ctx, acct.ID, run.ID, 0)
	if err != nil {
		t.Fatalf("WakeJob: %v", err)
	}
	select {
	case <-lost.started:
	case <-time.After(time.Second):
		t.Fatal("dispatch did not start exit supervision")
	}
	stopFirst() // the first schedd dies with its supervisor

	held := &heldJobExitWaiter{release: make(chan struct{})}
	second := newEngine(t, store, &fakeVMM{}, &fakeNotifier{}, "1.10.0").
		WithJobLeaser(lease).WithJobVmmClient(&recordingJobVMM{}).WithJobExitWaiter(held)
	got, err := second.RearmJobExitWatches(ctx, 64)
	if err != nil || got != 1 {
		t.Fatalf("RearmJobExitWatches = %d, %v; want 1, nil", got, err)
	}
	if again, err := second.RearmJobExitWatches(ctx, 64); err != nil || again != 0 {
		t.Fatalf("second RearmJobExitWatches = %d, %v; want 0 while supervised", again, err)
	}
	waitRearm(t, func() bool { return held.calls.Load() == 1 })
	spec := held.spec.Load()
	if spec.AccountID != job.AccountID || spec.InstanceID != woke.InstanceID || spec.LeaseToken != string(woke.LeaseToken) || spec.Deadline < jobExitRearmFloor {
		t.Fatalf("re-armed spec = %+v, want account %s instance %s token %s and a deadline >= %s",
			*spec, job.AccountID, woke.InstanceID, woke.LeaseToken, jobExitRearmFloor)
	}
	// The wait goes to the vmmd that runs the VM, the node dispatch used,
	// never to the lease owner recorded in last_lease_node.
	if want := second.nodeForRoute(woke.NodeID); spec.NodeID != want {
		t.Fatalf("re-armed spec node = %q, want the task VM's node %q", spec.NodeID, want)
	}

	close(held.release)
	waitRearm(t, func() bool {
		task, err := store.JobTaskGet(ctx, run.ID, 0)
		return err == nil && task.Status == "succeeded"
	})
	if held.calls.Load() != 1 {
		t.Fatalf("exit waits = %d, want 1", held.calls.Load())
	}
	if got, err := second.RearmJobExitWatches(ctx, 64); err != nil || got != 0 {
		t.Fatalf("RearmJobExitWatches after settle = %d, %v; want 0", got, err)
	}
}

// Dispatch still owns an attempt whose instance has not finished booting:
// vmmd may not have prepared its exit listener, so re-arming would fail it.
func TestRearmJobExitWatchesSkipsInstancesStillBooting(t *testing.T) {
	store := state.NewMemStore()
	acct, _, run := seedJobRun(t, store, json.RawMessage(`{}`), json.RawMessage(`{}`))
	lease := AdaptJobLeaser(NewMemLeaser(nil))
	ctx := context.Background()
	firstCtx, stopFirst := context.WithCancel(ctx)
	defer stopFirst()
	lost := &lostJobExitWaiter{started: make(chan struct{})}
	first := newEngine(t, store, &fakeVMM{}, &fakeNotifier{}, "1.10.0").
		WithJobLeaser(lease).WithJobVmmClient(&recordingJobVMM{}).WithJobExitWaiter(lost)
	first.jobContext = firstCtx
	woke, err := first.WakeJob(ctx, acct.ID, run.ID, 0)
	if err != nil {
		t.Fatalf("WakeJob: %v", err)
	}
	if err := store.UpdateInstanceState(ctx, woke.InstanceID, string(state.StateColdBooting)); err != nil {
		t.Fatalf("mark booting: %v", err)
	}
	held := &heldJobExitWaiter{release: make(chan struct{})}
	defer close(held.release)
	second := newEngine(t, store, &fakeVMM{}, &fakeNotifier{}, "1.10.0").
		WithJobLeaser(lease).WithJobVmmClient(&recordingJobVMM{}).WithJobExitWaiter(held)
	if got, err := second.RearmJobExitWatches(ctx, 64); err != nil || got != 0 {
		t.Fatalf("RearmJobExitWatches = %d, %v; want 0 for a booting instance", got, err)
	}
}

func TestRearmedJobExitDeadlineKeepsRemainingTimeWithFloor(t *testing.T) {
	now := time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)
	timeout := 60
	job := state.Job{TaskTimeoutS: 600}
	run := state.JobRun{TaskTimeoutS: &timeout}
	started := now.Add(-10 * time.Second)
	got := rearmedJobExitDeadline(state.JobTask{StartedAt: &started}, job, run, now)
	if got <= jobExitRearmFloor || got > time.Hour {
		t.Fatalf("remaining deadline = %s, want the run override's remainder", got)
	}
	long := now.Add(-24 * time.Hour)
	if got := rearmedJobExitDeadline(state.JobTask{StartedAt: &long}, job, run, now); got != jobExitRearmFloor {
		t.Fatalf("expired deadline = %s, want floor %s", got, jobExitRearmFloor)
	}
}

func waitRearm(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not met within 2s")
}
