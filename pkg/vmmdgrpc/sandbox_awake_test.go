// adr: 20261227143703 amendment 1 — a keep_awake command counts as a call in
// flight until the guest says otherwise, across the call that started it; it
// never refuses a pause; a restored session is asked again.

package vmmdgrpc_test

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// awakeVMM's guest runs a keep_awake command until asleep closes.
type awakeVMM struct {
	*pausingVMM
	method fcvm.WakeMethod
	asleep chan struct{}
	sleep  sync.Once
}

func newAwakeVMM(method fcvm.WakeMethod) *awakeVMM {
	return &awakeVMM{pausingVMM: &pausingVMM{sandboxRunVMM: newSandboxRunVMM()}, method: method, asleep: make(chan struct{})}
}

func (v *awakeVMM) end() { v.sleep.Do(func() { close(v.asleep) }) }

func (v *awakeVMM) WakeSandbox(ctx context.Context, req fcvm.SandboxWakeRequest) (*fcvm.Instance, error) {
	inst, err := v.pausingVMM.WakeSandbox(ctx, req)
	if err == nil {
		inst.Method = v.method
	}
	return inst, err
}

func (v *awakeVMM) DialSandboxSession(ctx context.Context, instance, sandboxID string) (net.Conn, error) {
	if instance != "sbx-vm" || sandboxID != "sbx-1" {
		return nil, fcvm.ErrSandboxNotFound
	}
	host, guest := net.Pipe()
	go func() {
		_ = sandboxproto.Serve(context.WithoutCancel(ctx), guest, func(ctx context.Context, req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
			if req.Op != sandboxproto.OpAwakeWait {
				return echoSandbox(ctx, req, call)
			}
			select {
			case <-v.asleep:
				return sandboxproto.AwakeResult{}, nil
			case <-call.Inbound():
				return nil, context.Canceled
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})
	}()
	return host, nil
}

func keepAwakeCall(t *testing.T, cli vmmdpb.VmmdClient) {
	t.Helper()
	frames, err := sandboxCall(t, cli, sandboxStart(t, "sbx-1", sandboxproto.Request{Op: sandboxproto.OpExec, Argv: []string{"claude"},
		Background: true, KeepAwake: true, TimeoutMillis: sandboxproto.MaxKeepAwakeMillis, MaxOutputBytes: 1024}))
	if err != nil || len(frames) == 0 || frames[len(frames)-1].GetType() != sandboxproto.FrameResult {
		t.Fatalf("call = %v, %v", frames, err)
	}
}

func recvActivity(t *testing.T, stream vmmdpb.Vmmd_RunSandboxClient, calls int32) {
	t.Helper()
	recvUntil(t, stream, func(ev *vmmdpb.RunSandboxEvent) bool {
		return ev.GetActivity() != nil && ev.GetActivity().GetCallsInFlight() == calls
	})
}

func TestKeepAwakeOutlivesItsCall(t *testing.T) {
	v := newAwakeVMM(fcvm.WakeColdBoot)
	defer v.end()
	cli := newSandboxRunClient(t, v, true)
	stream := bootSandbox(t, cli)
	keepAwakeCall(t, cli)
	recvActivity(t, stream, 1)
	// Another call comes and goes; the command still counts.
	runSandboxCall(t, cli)
	recvActivity(t, stream, 1)
	v.end()
	recvActivity(t, stream, 0)
}

func TestKeepAwakeDoesNotRefuseAPause(t *testing.T) {
	v := newAwakeVMM(fcvm.WakeColdBoot)
	defer v.end()
	v.fail, v.keep = true, true
	cli := newSandboxRunClient(t, v, true)
	stream := bootSandbox(t, cli)
	keepAwakeCall(t, cli)
	recvActivity(t, stream, 1)
	pause := func() {
		if err := stream.Send(&vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Pause{Pause: &vmmdpb.RunSandboxPause{CaptureId: testCaptureID}}}); err != nil {
			t.Fatal(err)
		}
	}
	// A capture that fails and keeps the VM leaves the hold in place.
	pause()
	recvUntil(t, stream, func(ev *vmmdpb.RunSandboxEvent) bool { return ev.GetPauseRefused() != nil })
	recvActivity(t, stream, 1)
	v.mu.Lock()
	v.fail = false
	v.mu.Unlock()
	pause()
	recvUntil(t, stream, func(ev *vmmdpb.RunSandboxEvent) bool { return ev.GetPaused() != nil })
}

func TestKeepAwakeIsAskedAfterARestore(t *testing.T) {
	v := newAwakeVMM(fcvm.WakeRestore)
	defer v.end()
	stream := bootSandbox(t, newSandboxRunClient(t, v, true))
	recvActivity(t, stream, 1)
	time.AfterFunc(20*time.Millisecond, v.end)
	recvActivity(t, stream, 0)
}
