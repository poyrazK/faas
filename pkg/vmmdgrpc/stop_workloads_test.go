package vmmdgrpc_test

// adr: 171 amendment 16 — the order in which a stopping vmmd lets go of its
// code runs and its sandbox sessions.

import (
	"context"
	"sync/atomic"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/executionproto"
)

// runsAndSandboxesVMM hosts an adoptable session beside a run.
type runsAndSandboxesVMM struct {
	*adoptingVMM
	runs blockingRuns
}

func (v *runsAndSandboxesVMM) ExecuteExecution(ctx context.Context, instance string, req executionproto.Request) (executionproto.Result, error) {
	return v.runs.ExecuteExecution(ctx, instance, req)
}

// A handed-off session has no stream until the successor serves, so a stopping
// vmmd that waits for a run must still serve it meanwhile.
func TestAdoptableSandboxIsServedWhileARunEnds(t *testing.T) {
	vmm := &runsAndSandboxesVMM{adoptingVMM: newAdoptingVMM(), runs: newBlockingRuns()}
	cli, impl := serveAdopting(t, vmm)
	stream, _, ev, err := openSandbox(t, cli, detachableStart())
	if err != nil || ev.GetBooted() == nil {
		t.Fatalf("boot = %v %v", ev, err)
	}
	waitUntil(t, func() bool { _, ok := vmm.record("sbx-vm"); return ok })
	ended := make(chan error, 1)
	go func() {
		for {
			ev, err := stream.Recv()
			if err != nil {
				ended <- err
				return
			}
			if ev.GetEvacuate() != nil {
				t.Error("an adoptable session was asked to leave")
			}
		}
	}()
	ran := executeRun(impl)
	<-vmm.runs.started

	var notices atomic.Int32
	settled := make(chan struct{})
	go func() {
		defer close(settled)
		impl.SettleBeforeStop(context.Background(), func() { notices.Add(1) }, nil)
	}()
	stillWaiting(t, ended, "while a run was open")
	if notices.Load() == 0 {
		t.Fatal("no restart notice before the wait")
	}
	close(vmm.runs.finish)
	if err := <-ran; err != nil {
		t.Fatal(err)
	}
	if err := <-ended; status.Code(err) != codes.Unavailable {
		t.Fatalf("stream ended %v, want Unavailable (handed off)", err)
	}
	<-settled
}

// A session no successor can adopt is asked to leave at once, so its capture
// runs beside the wait for the runs.
func TestUnadoptableSandboxLeavesWhileARunEnds(t *testing.T) {
	vmm := &runsAndSandboxesVMM{adoptingVMM: newAdoptingVMM(), runs: newBlockingRuns()}
	cli, impl := serveAdopting(t, vmm)
	stream := bootSandbox(t, cli)
	ran := executeRun(impl)
	<-vmm.runs.started
	settled := make(chan struct{})
	go func() {
		defer close(settled)
		impl.SettleBeforeStop(context.Background(), func() {}, nil)
	}()
	recvUntil(t, stream, func(ev *vmmdpb.RunSandboxEvent) bool { return ev.GetEvacuate() != nil })
	if err := stream.Send(&vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Close{Close: &vmmdpb.RunSandboxClose{}}}); err != nil {
		t.Fatal(err)
	}
	stillWaiting(t, settled, "with a run open")
	close(vmm.runs.finish)
	if err := <-ran; err != nil {
		t.Fatal(err)
	}
	<-settled
}
