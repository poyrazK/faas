// adr: 20261227143703 amendment 1 — a keep_awake command counts as a call in
// flight until the guest says otherwise, across the call that started it; it
// never refuses a pause; a restored session is asked again.

package vmmdgrpc_test

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// awakeVMM's guest runs a keep_awake command until asleep closes.
type awakeVMM struct {
	*pausingVMM
	method fcvm.WakeMethod
	asleep chan struct{}
	sleep  sync.Once
	// refusals are the guest errors its next questions get; dialFails is how
	// many dials fail before them.
	refusals  []*sandboxproto.GuestError
	dialFails int
	asked     int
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
	v.mu.Lock()
	fail := v.asked > 0 && v.dialFails > 0
	if fail {
		v.dialFails--
	}
	v.mu.Unlock()
	if fail {
		return nil, errors.New("vsock: connection reset")
	}
	host, guest := net.Pipe()
	go func() {
		_ = sandboxproto.Serve(context.WithoutCancel(ctx), guest, func(ctx context.Context, req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
			if req.Op != sandboxproto.OpAwakeWait {
				return echoSandbox(ctx, req, call)
			}
			v.mu.Lock()
			v.asked++
			var refusal *sandboxproto.GuestError
			if len(v.refusals) > 0 {
				refusal, v.refusals = v.refusals[0], v.refusals[1:]
			}
			v.mu.Unlock()
			if refusal != nil {
				return nil, refusal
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

// A busy guest and a dropped connection say nothing about the command, so
// the hold outlasts them; a guest-init from before awake_wait has none.
func TestKeepAwakeOutlastsAGuestThatDoesNotAnswer(t *testing.T) {
	v := newAwakeVMM(fcvm.WakeColdBoot)
	defer v.end()
	v.refusals = []*sandboxproto.GuestError{{Code: sandboxproto.CodeLimit, Message: "the session runs at most 64 operations at once"},
		{Code: sandboxproto.CodeInternal}}
	v.dialFails = 5
	cli := newSandboxRunClient(t, v, true)
	stream := bootSandbox(t, cli)
	keepAwakeCall(t, cli)
	recvActivity(t, stream, 1)
	deadline := time.Now().Add(20 * time.Second)
	for {
		v.mu.Lock()
		asked := v.asked
		v.mu.Unlock()
		if asked >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("asked %d times", asked)
		}
		time.Sleep(10 * time.Millisecond)
	}
	runSandboxCall(t, cli)
	recvActivity(t, stream, 1)
	v.end()
	recvActivity(t, stream, 0)
}

func TestKeepAwakeEndsOnAnOldGuest(t *testing.T) {
	v := newAwakeVMM(fcvm.WakeRestore)
	defer v.end()
	v.refusals = []*sandboxproto.GuestError{{Code: sandboxproto.CodeInvalidRequest, Message: `unknown op "awake_wait"`}}
	stream := bootSandbox(t, newSandboxRunClient(t, v, true))
	recvActivity(t, stream, 0)
}

// A fork's copy of the command is not asked about, whatever its guest would
// answer: every fork is billed on its own.
func TestKeepAwakeIsNotAskedOfAFork(t *testing.T) {
	v := newAwakeVMM(fcvm.WakeRestore)
	defer v.end()
	cli := newSandboxRunClient(t, v, true)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	stream, err := cli.RunSandbox(ctx)
	if err != nil {
		t.Fatal(err)
	}
	start := sandboxRunStart()
	key := state.SnapshotCaptureMemKey(storagekey.SandboxSessionSnapshotNamespace("acct-1"), "", testCaptureID)
	start.GetStart().SessionCapture, start.GetStart().ForkedFrom = true, "sbx-src"
	start.GetStart().Snapshot = &vmmdpb.AgentRunSnapshot{StorageKey: key, VmstateStorageKey: state.SnapshotVMStateKey(state.Snapshot{StorageKey: key}),
		FcVersion: "1.10.0", MemBytes: 1 << 30}
	if err := stream.Send(start); err != nil {
		t.Fatal(err)
	}
	if ev, err := stream.Recv(); err != nil || ev.GetBooted() == nil {
		t.Fatalf("start = %v, %v", ev, err)
	}
	// An ordinary call ends with nothing in flight, and nobody asked.
	runSandboxCall(t, cli)
	recvActivity(t, stream, 0)
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.asked != 0 {
		t.Fatalf("the fork was asked %d times", v.asked)
	}
}
