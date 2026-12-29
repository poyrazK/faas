package vmmdgrpc_test

// adr: 171 amendment 15 — a stopping vmmd serves its code runs to their end.

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executionproto"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
	"github.com/onebox-faas/faas/pkg/wire"
)

// blockingExecutionVMM runs code until finish is closed.
type blockingExecutionVMM struct {
	*fakeVMM
	started, finish chan struct{}
}

func (v *blockingExecutionVMM) ExecuteExecution(context.Context, string, executionproto.Request) (executionproto.Result, error) {
	close(v.started)
	<-v.finish
	return executionproto.Result{Status: api.ExecutionStatusSucceeded, Result: json.RawMessage(`1`)}, nil
}

func TestDrainExecutionsWaitsForRuns(t *testing.T) {
	ctx := context.Background()
	vmm := &blockingExecutionVMM{fakeVMM: &fakeVMM{}, started: make(chan struct{}), finish: make(chan struct{})}
	impl := vmmdgrpc.New(vmm, wire.NewOpsMetrics("vmmd_execution_drain_test"), "1.0.0", nil)
	if left := impl.DrainExecutions(ctx, 5*time.Second, nil); left != 0 {
		t.Fatalf("an idle vmmd: %d left", left)
	}

	ran := make(chan error, 1)
	go func() {
		_, err := impl.ExecuteExecution(ctx, &vmmdpb.ExecuteExecutionRequest{
			Instance: "exec-vm-1", Version: uint32(executionproto.Version), ExecutionId: "exec-1",
			Runtime: string(api.ExecutionRuntimeNode22), Source: "1", Input: []byte(`1`),
			TimeoutMs: 1000, MaxOutputBytes: 1024, NetworkMode: string(api.ExecutionNetworkNone),
		})
		ran <- err
	}()
	<-vmm.started
	if left := impl.DrainExecutions(ctx, 300*time.Millisecond, nil); left != 1 {
		t.Fatalf("a run that outlasts the wait: %d left, want 1", left)
	}

	done := make(chan int, 1)
	go func() { done <- impl.DrainExecutions(ctx, 20*time.Second, nil) }()
	select {
	case left := <-done:
		t.Fatalf("the wait ended with a run open: %d left", left)
	case <-time.After(500 * time.Millisecond):
	}
	close(vmm.finish)
	if err := <-ran; err != nil {
		t.Fatalf("the run = %v", err)
	}
	select {
	case left := <-done:
		if left != 0 {
			t.Fatalf("%d left after the run ended", left)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the wait did not end with the run")
	}
}
