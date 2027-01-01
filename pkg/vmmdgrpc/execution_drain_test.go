package vmmdgrpc_test

// adr: 171 amendment 16 — a stopping vmmd serves its code runs to their end.

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executionproto"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
	"github.com/onebox-faas/faas/pkg/wire"
)

// blockingRuns makes ExecuteExecution last until finish is closed.
type blockingRuns struct{ started, finish chan struct{} }

func newBlockingRuns() blockingRuns {
	return blockingRuns{started: make(chan struct{}), finish: make(chan struct{})}
}

func (r blockingRuns) ExecuteExecution(context.Context, string, executionproto.Request) (executionproto.Result, error) {
	close(r.started)
	<-r.finish
	return executionproto.Result{Status: api.ExecutionStatusSucceeded, Result: json.RawMessage(`1`)}, nil
}

type runsVMM struct {
	*fakeVMM
	blockingRuns
}

func (v *runsVMM) ExecuteExecution(ctx context.Context, instance string, req executionproto.Request) (executionproto.Result, error) {
	return v.blockingRuns.ExecuteExecution(ctx, instance, req)
}

// executeRun sends one run's code and reports how the call ended.
func executeRun(impl *vmmdgrpc.Server) <-chan error {
	ran := make(chan error, 1)
	go func() {
		_, err := impl.ExecuteExecution(context.Background(), &vmmdpb.ExecuteExecutionRequest{
			Instance: "exec-vm-1", Version: uint32(executionproto.Version), ExecutionId: "exec-1",
			Runtime: string(api.ExecutionRuntimeNode22), Source: "1", Input: []byte(`1`),
			TimeoutMs: 1000, MaxOutputBytes: 1024, NetworkMode: string(api.ExecutionNetworkNone),
		})
		ran <- err
	}()
	return ran
}

// restoreRun restores a VM for a run whose deadline is in left.
func restoreRun(impl *vmmdgrpc.Server, instance string, left time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), left)
	defer cancel()
	_, err := impl.RestoreExecution(ctx, &vmmdpb.RestoreExecutionRequest{
		Instance: instance, AccountId: "acct-1", Plan: string(api.PlanPro),
		Runtime: string(api.ExecutionRuntimeNode22), KernelKey: "kernel/node22",
		BaseKey: "base/node22", LayerKey: "layer/execution", VcpuCount: 2, MemSizeMib: 256, CpuMillicores: 500,
	})
	return err
}

func drained(t *testing.T, done <-chan int, want int) {
	t.Helper()
	select {
	case left := <-done:
		if left != want {
			t.Fatalf("%d runs left, want %d", left, want)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the wait did not end")
	}
}

func stillWaiting[T any](t *testing.T, done <-chan T, why string) {
	t.Helper()
	select {
	case got := <-done:
		t.Fatalf("ended (%v) %s", got, why)
	case <-time.After(400 * time.Millisecond):
	}
}

func TestDrainExecutionsWaitsForRuns(t *testing.T) {
	ctx := context.Background()
	vmm := &runsVMM{fakeVMM: &fakeVMM{}, blockingRuns: newBlockingRuns()}
	impl := vmmdgrpc.New(vmm, wire.NewOpsMetrics("vmmd_execution_drain_test"), "1.0.0", nil)
	if left := impl.DrainExecutions(ctx, 5*time.Second, false, nil); left != 0 {
		t.Fatalf("an idle vmmd: %d left", left)
	}

	// A restored VM counts before its code arrives: schedd writes a row in
	// between, which can take longer than any poll.
	if err := restoreRun(impl, "exec-vm-1", time.Minute); err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() { done <- impl.DrainExecutions(ctx, 30*time.Second, true, nil) }()
	stillWaiting(t, done, "before the restored VM got its code")

	ran := executeRun(impl)
	<-vmm.started
	stillWaiting(t, done, "with a run open")

	// Meanwhile only a run that ends within the wait is taken.
	if err := restoreRun(impl, "exec-vm-long", time.Minute); status.Code(err) != codes.Unavailable {
		t.Fatalf("a run that can outlast the wait = %v, want Unavailable", err)
	}
	if err := restoreRun(impl, "exec-vm-short", 2*time.Second); err != nil {
		t.Fatalf("a run that ends within the wait = %v", err)
	}
	if _, err := impl.Destroy(ctx, &vmmdpb.DestroyRequest{Instance: "exec-vm-short"}); err != nil {
		t.Logf("destroy: %v", err)
	}
	close(vmm.finish)
	if err := <-ran; err != nil {
		t.Fatalf("the run = %v", err)
	}
	drained(t, done, 0)

	// After the wait nothing starts: the sandboxes may still take a minute to
	// leave, and the stop would cut the run.
	if err := restoreRun(impl, "exec-vm-late", time.Second); status.Code(err) != codes.Unavailable {
		t.Fatalf("a restore after the wait = %v, want Unavailable", err)
	}
}

func TestDrainExecutionsIsBounded(t *testing.T) {
	vmm := &runsVMM{fakeVMM: &fakeVMM{}, blockingRuns: newBlockingRuns()}
	impl := vmmdgrpc.New(vmm, wire.NewOpsMetrics("vmmd_execution_drain_bound_test"), "1.0.0", nil)
	ran := executeRun(impl)
	<-vmm.started
	if left := impl.DrainExecutions(context.Background(), 300*time.Millisecond, false, nil); left != 1 {
		t.Fatalf("a run that outlasts the wait: %d left, want 1", left)
	}
	// Without a notice schedd would not repeat a refused restore.
	if err := restoreRun(impl, "exec-vm-2", time.Second); err != nil {
		t.Fatalf("a restore without a notice = %v", err)
	}
	close(vmm.finish)
	if err := <-ran; err != nil {
		t.Fatal(err)
	}
}
