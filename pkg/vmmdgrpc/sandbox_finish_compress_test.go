// adr: 20261205174347 amendment 7 — a sandbox freeze that ran out of reclaim
// budget is finished by further passes while the session stays frozen, up to
// a bound; a freeze that finished gets none.

package vmmdgrpc_test

import (
	"context"
	"testing"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
	"github.com/onebox-faas/faas/pkg/wire"
)

// finishingVMM is a sandbox VMM whose freeze may stop unfinished and whose
// memory takes a number of further passes to compress.
type finishingVMM struct {
	*sandboxRunVMM
	unfinishedFreeze bool
	needs            int
	passes           chan int
	ran              int
}

func (v *finishingVMM) Freeze(ctx context.Context, instance string, opts fcvm.FreezeOptions) (fcvm.FreezeReport, error) {
	rep, err := v.sandboxRunVMM.Freeze(ctx, instance, opts)
	rep.Unfinished = v.unfinishedFreeze
	return rep, err
}

func (v *finishingVMM) CompressFrozen(context.Context, string) (fcvm.FreezeReport, bool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.frozen {
		return fcvm.FreezeReport{}, false, nil
	}
	v.ran++
	v.passes <- v.ran
	return fcvm.FreezeReport{Unfinished: v.ran < v.needs}, true, nil
}

func TestSandboxFreezeIsFinishedByFurtherPasses(t *testing.T) {
	restore := vmmdgrpc.SetSandboxFinishCompressEvery(5 * time.Millisecond)
	t.Cleanup(restore)
	for _, tc := range []struct {
		name       string
		unfinished bool
		needs      int
		want       int
	}{
		{"a finished freeze gets no pass", false, 3, 0},
		{"passes run until one finishes", true, 2, 2},
		{"memory that never finishes stops at the bound", true, 1000, vmmdgrpc.SandboxCompressPasses},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vmm := &finishingVMM{sandboxRunVMM: newSandboxRunVMM(), unfinishedFreeze: tc.unfinished, needs: tc.needs, passes: make(chan int, 100)}
			cli := sandboxRunClientFor(t, vmmdgrpc.New(vmm, wire.NewOpsMetrics("vmmd_sandbox_finish_test"), "1.0.0", nil).WithAgentRuns(true).WithSandboxFreezeReclaim(true))
			stream := bootSandbox(t, cli)
			if err := stream.Send(&vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Freeze{Freeze: &vmmdpb.RunSandboxFreeze{}}}); err != nil {
				t.Fatal(err)
			}
			recvUntil(t, stream, func(ev *vmmdpb.RunSandboxEvent) bool { return ev.GetFrozen() != nil })
			for i := range tc.want {
				select {
				case <-vmm.passes:
				case <-time.After(5 * time.Second):
					t.Fatalf("pass %d never ran", i+1)
				}
			}
			select {
			case n := <-vmm.passes:
				t.Fatalf("pass %d ran, want %d", n, tc.want)
			case <-time.After(100 * time.Millisecond):
			}
		})
	}
}
