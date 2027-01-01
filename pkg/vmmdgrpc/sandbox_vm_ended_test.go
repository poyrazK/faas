// adr: 20261116191801 amendment "headroom scales with RAM" — a session whose
// VM process exits by itself ends at once and says so: its stream ends
// NotFound after its last usage, no reattach waits for it, and calls are not
// told to retry.
package vmmdgrpc_test

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// endingVMM is a sandboxRunVMM whose VM can exit by itself.
type endingVMM struct {
	*sandboxRunVMM
	ended chan struct{}
	// guests are the connections a dying VM breaks; hang leaves calls
	// unanswered.
	guestMu sync.Mutex
	guests  []net.Conn
	hang    bool
	dialErr error
	dialed  chan struct{}
}

func newEndingVMM() *endingVMM {
	return &endingVMM{sandboxRunVMM: newSandboxRunVMM(), ended: make(chan struct{}), dialed: make(chan struct{}, 8)}
}

func (v *endingVMM) SandboxVMEnded(string) <-chan struct{} { return v.ended }

func (v *endingVMM) MeterSandbox(string) fcvm.SandboxUsageMeter { return &fakeSandboxMeter{} }

func (v *endingVMM) DialSandboxSession(ctx context.Context, instance, sandboxID string) (net.Conn, error) {
	if v.dialErr != nil {
		v.dialed <- struct{}{}
		return nil, v.dialErr
	}
	if !v.hang {
		return v.sandboxRunVMM.DialSandboxSession(ctx, instance, sandboxID)
	}
	host, guest := net.Pipe()
	v.guestMu.Lock()
	v.guests = append(v.guests, guest)
	v.guestMu.Unlock()
	go func() { // Reads the request and never answers it.
		buf := make([]byte, 4096)
		for {
			if _, err := guest.Read(buf); err != nil {
				return
			}
			select {
			case v.dialed <- struct{}{}:
			default:
			}
		}
	}()
	return host, nil
}

// die breaks the guest's connections, then reports the exit a moment later,
// as the host sees them.
func (v *endingVMM) die() {
	v.guestMu.Lock()
	for _, g := range v.guests {
		_ = g.Close()
	}
	v.guestMu.Unlock()
	time.Sleep(20 * time.Millisecond)
	close(v.ended)
}

func trueCall(t *testing.T) *vmmdpb.SandboxCallRequest {
	return sandboxStart(t, "sbx-1", sandboxproto.Request{Op: sandboxproto.OpExec, Argv: []string{"true"}, TimeoutMillis: 1000, MaxOutputBytes: 1024})
}

func TestSandboxEndsWhenItsVMExits(t *testing.T) {
	for _, tc := range []struct {
		name       string
		detachable bool
	}{{"ephemeral", false}, {"detachable", true}} {
		t.Run(tc.name, func(t *testing.T) {
			vmm := newEndingVMM()
			cli, _ := newReattachServer(t, vmm, time.Minute)
			start := detachableStart()
			start.Detachable = tc.detachable
			stream, _, ev, err := openSandbox(t, cli, start)
			if err != nil || ev.GetBooted() == nil {
				t.Fatalf("boot = %v %v", ev, err)
			}
			vmm.die()
			final := false
			for err == nil {
				if ev, err = stream.Recv(); err == nil {
					final = final || ev.GetUsage().GetFinal()
				}
			}
			if status.Code(err) != codes.NotFound {
				t.Fatalf("the stream ended %v, want NotFound", err)
			}
			if !final {
				t.Fatal("no final usage before the stream ended")
			}
			waitUntil(t, func() bool { _, destroyed, _, _ := vmm.state(); return len(destroyed) == 1 })
			if _, _, _, err := openSandbox(t, cli, reattachStart("sbx-1")); status.Code(err) != codes.NotFound {
				t.Fatalf("a reattach to the lost VM = %v, want NotFound", err)
			}
		})
	}
}

func TestDetachedSandboxDroppedWhenItsVMExits(t *testing.T) {
	vmm := newEndingVMM()
	cli, _ := newReattachServer(t, vmm, time.Minute)
	_, cancel, _, err := openSandbox(t, cli, detachableStart())
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	time.Sleep(100 * time.Millisecond)
	if _, destroyed, _, _ := vmm.state(); len(destroyed) != 0 {
		t.Fatalf("destroyed %v before the exit", destroyed)
	}
	vmm.die()
	// Well before the one-minute grace.
	waitUntil(t, func() bool { _, destroyed, _, _ := vmm.state(); return len(destroyed) == 1 })
	if _, _, _, err := openSandbox(t, cli, reattachStart("sbx-1")); status.Code(err) != codes.NotFound {
		t.Fatalf("a reattach to the lost VM = %v, want NotFound", err)
	}
}

func TestSandboxCallInFlightWhenTheVMExitsSaysItEnded(t *testing.T) {
	vmm := newEndingVMM()
	vmm.hang = true
	cli, _ := newReattachServer(t, vmm, time.Minute)
	if _, _, ev, err := openSandbox(t, cli, detachableStart()); err != nil || ev.GetBooted() == nil {
		t.Fatalf("boot = %v %v", ev, err)
	}
	go func() {
		<-vmm.dialed
		vmm.die()
	}()
	// Not NotFound: the gateway would run the call again.
	if _, err := sandboxCall(t, cli, trueCall(t)); status.Code(err) != codes.Aborted {
		t.Fatalf("the call in flight = %v, want Aborted", err)
	}
}

// A guest that closes one connection while its VM runs on still asks for a
// retry.
func TestSandboxCallOnARunningVMKeepsUnavailable(t *testing.T) {
	vmm := newEndingVMM()
	vmm.hang = true
	cli, _ := newReattachServer(t, vmm, time.Minute)
	if _, _, ev, err := openSandbox(t, cli, detachableStart()); err != nil || ev.GetBooted() == nil {
		t.Fatalf("boot = %v %v", ev, err)
	}
	go func() {
		<-vmm.dialed
		vmm.guestMu.Lock()
		defer vmm.guestMu.Unlock()
		_ = vmm.guests[0].Close()
	}()
	if _, err := sandboxCall(t, cli, trueCall(t)); status.Code(err) != codes.Unavailable {
		t.Fatalf("the broken call = %v, want Unavailable", err)
	}
}

// A call that never reached the guest ran nowhere, so the gateway may resume
// the session and send it again.
func TestSandboxCallRefusedBeforeTheGuestIsNotFound(t *testing.T) {
	vmm := newEndingVMM()
	vmm.dialErr = errors.New("connection refused")
	cli, _ := newReattachServer(t, vmm, time.Minute)
	if _, _, ev, err := openSandbox(t, cli, detachableStart()); err != nil || ev.GetBooted() == nil {
		t.Fatalf("boot = %v %v", ev, err)
	}
	go func() {
		<-vmm.dialed
		vmm.die()
	}()
	if _, err := sandboxCall(t, cli, trueCall(t)); status.Code(err) != codes.NotFound {
		t.Fatalf("the refused call = %v, want NotFound", err)
	}
}
