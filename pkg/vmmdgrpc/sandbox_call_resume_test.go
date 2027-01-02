package vmmdgrpc_test

// adr: 20270101161500 §5 — a gateway's tunnel into a session stays open, and
// loses and repeats nothing, while rounds of the session are taken and it
// moves to another node; a call that cannot be resumed holds both off.

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxstream"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
)

// movingGuest is a session's guest: it keeps its calls through a move, and
// closes its connections at each snapshot as Firecracker's vsock does.
type movingGuest struct {
	calls *sandboxproto.Calls

	mu     sync.Mutex
	conns  []net.Conn
	blocks chan struct{}
	// snapshots counts the snapshots taken of it.
	snapshots atomic.Int64
}

func newMovingGuest() *movingGuest {
	return &movingGuest{calls: &sandboxproto.Calls{}, blocks: make(chan struct{})}
}

func (g *movingGuest) dial() net.Conn {
	host, guest := net.Pipe()
	g.mu.Lock()
	g.conns = append(g.conns, guest)
	g.mu.Unlock()
	go func() { _ = sandboxproto.ServeCalls(context.Background(), guest, g.calls, g.serve) }()
	return host
}

func (g *movingGuest) serve(_ context.Context, req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	if req.Op != sandboxproto.OpPortConnect {
		<-g.blocks
		return sandboxproto.TransferResult{}, nil
	}
	for f := range call.Inbound() {
		if f.Type == sandboxproto.FrameDataEnd {
			return sandboxproto.TransferResult{}, nil
		}
		if _, err := call.Data().Write(f.Body); err != nil {
			return nil, err
		}
	}
	return nil, errors.New("the caller left")
}

func (g *movingGuest) snapshot() {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, c := range g.conns {
		_ = c.Close()
	}
	g.conns = nil
	g.snapshots.Add(1)
}

func (v *movingVMM) DialSandboxSession(ctx context.Context, instance, sandboxID string) (net.Conn, error) {
	v.mu.Lock()
	guest := v.guest
	v.mu.Unlock()
	if guest == nil || sandboxID != moveSandbox {
		return nil, fcvm.ErrSandboxNotFound
	}
	return guest.dial(), nil //nolint:contextcheck // the guest outlives its callers' connections.
}

func (v *movingVMM) setGuest(g *movingGuest) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.guest = g
}

// moveFleet is the gateway's view of both nodes: where the session runs.
type moveFleet struct {
	nodes map[string]vmmdpb.VmmdClient
	at    atomic.Pointer[string]
}

func (f *moveFleet) ClientFor(_ context.Context, node string) (vmmdpb.VmmdClient, io.Closer, bool) {
	c, ok := f.nodes[node]
	return c, io.NopCloser(nil), ok
}

func (f *moveFleet) locate(context.Context, string) (string, string, error) {
	return *f.at.Load(), "sbx-vm", nil
}

func (f *moveFleet) place(node string) { f.at.Store(&node) }

func TestTunnelStaysOpenThroughALiveMove(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a := newMoveNode(t, []byte("memory"), func() string { return "" })
	b := newMoveNode(t, nil, func() string { return a.socket })
	guest := newMovingGuest()
	a.vmm.setGuest(guest)
	stream := bootMovingSandbox(t, a.local)
	fleet := &moveFleet{nodes: map[string]vmmdpb.VmmdClient{"node-a": a.local, "node-b": b.local}}
	fleet.place("node-a")
	calls := &sandboxstream.Calls{Nodes: fleet, Locate: fleet.locate, Wait: 20 * time.Second}

	conn, err := calls.Dial(ctx, a.local, "sbx-vm", moveSandbox, 8080, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	// The client writes numbers all the time and reads each back once.
	stop, wrote := make(chan struct{}), make(chan uint64, 1)
	go func() {
		var n uint64
		for {
			select {
			case <-stop:
				_ = conn.CloseWrite()
				wrote <- n
				return
			default:
			}
			if _, err := conn.Write(binary.BigEndian.AppendUint64(nil, n)); err != nil {
				t.Errorf("write %d: %v", n, err)
				wrote <- n
				return
			}
			n++
			time.Sleep(20 * time.Microsecond)
		}
	}()
	var echoed atomic.Uint64
	read := make(chan error, 1)
	go func() {
		var buf [8]byte
		for {
			if _, err := io.ReadFull(conn, buf[:]); err != nil {
				read <- err
				return
			}
			if got := binary.BigEndian.Uint64(buf[:]); got != echoed.Load() {
				read <- errors.New("a number came back twice, late or never")
				return
			}
			echoed.Add(1)
		}
	}()
	progress := func(what string) {
		t.Helper()
		for from, deadline := echoed.Load(), time.Now().Add(10*time.Second); echoed.Load() < from+50; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				select {
				case err := <-read:
					t.Fatalf("%s: the tunnel ended: %v", what, err)
				default:
					t.Fatalf("%s: the tunnel is stuck at %d", what, echoed.Load())
				}
			}
		}
	}
	progress("before the move")
	// A round's files take longer than its snapshot; the tunnel goes on
	// without waiting for them.
	kept, captured := make(chan struct{}), make(chan error, 1)
	a.vmm.mu.Lock()
	a.vmm.publishing = sync.OnceFunc(func() { <-kept })
	a.vmm.mu.Unlock()
	go func() {
		_, err := a.local.CaptureSandboxMove(ctx, captureMove("5c6d7e8f-9a0b-4c1d-8e2f-3a4b5c6d7e8f"))
		captured <- err
	}()
	for guest.snapshots.Load() == 0 && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	progress("while a round's files are kept")
	close(kept)
	if err := <-captured; err != nil {
		t.Fatalf("round with a tunnel open: %v", err)
	}
	for _, id := range []string{"0b6f5c6e-3b0a-4f43-9a55-2f6c1b9d7e10", "1d2e3f40-5a6b-4c7d-8e9f-0a1b2c3d4e5f"} {
		if _, err := a.local.CaptureSandboxMove(ctx, captureMove(id)); err != nil {
			t.Fatalf("round with a tunnel open: %v", err)
		}
		progress("after a round")
	}

	pause := pauseFrame(testCaptureID)
	pause.GetPause().CutResumableCalls = true
	if err := stream.Send(pause); err != nil {
		t.Fatal(err)
	}
	if ev := recvUntil(t, stream, func(ev *vmmdpb.RunSandboxEvent) bool { return ev.GetPauseRefused() != nil || ev.GetPaused() != nil }); ev.GetPaused() == nil {
		t.Fatalf("event = %v, want paused", ev)
	}
	guest.snapshot()
	a.vmm.setGuest(nil)
	b.vmm.setGuest(guest)
	bootMovingSandbox(t, b.local)
	fleet.place("node-b")
	progress("on the next node")

	close(stop)
	n := <-wrote
	if err := <-read; !errors.Is(err, io.EOF) {
		t.Fatalf("the tunnel ended with %v, want its end of stream", err)
	}
	if echoed.Load() != n {
		t.Fatalf("%d of %d numbers came back", echoed.Load(), n)
	}
}

func TestCallThatCannotResumeHoldsOffAMove(t *testing.T) {
	t.Cleanup(vmmdgrpc.SetSandboxRoundWait(50 * time.Millisecond))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	a := newMoveNode(t, []byte("memory"), func() string { return "" })
	guest := newMovingGuest()
	a.vmm.setGuest(guest)
	stream := bootMovingSandbox(t, a.local)
	call, err := a.local.SandboxCall(ctx)
	if err != nil {
		t.Fatal(err)
	}
	start := sandboxStart(t, moveSandbox, sandboxproto.Request{Op: sandboxproto.OpFileStat, Path: "a"})
	if err := call.Send(start); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		guest.mu.Lock()
		reached := len(guest.conns) > 0
		guest.mu.Unlock()
		if reached {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the call did not reach the guest")
		}
	}
	if _, err := a.local.CaptureSandboxMove(ctx, captureMove("0b6f5c6e-3b0a-4f43-9a55-2f6c1b9d7e10")); status.Code(err) != codes.Aborted {
		t.Fatalf("round under a file call = %v, want Aborted", err)
	}
	pause := pauseFrame(testCaptureID)
	pause.GetPause().CutResumableCalls = true
	if err := stream.Send(pause); err != nil {
		t.Fatal(err)
	}
	if ev := recvUntil(t, stream, func(ev *vmmdpb.RunSandboxEvent) bool { return ev.GetPauseRefused() != nil || ev.GetPaused() != nil }); ev.GetPauseRefused().GetReason() != "busy" {
		t.Fatalf("event = %v, want busy", ev)
	}
	close(guest.blocks)
	ev, err := call.Recv()
	if err != nil || ev.GetFrame().GetType() != sandboxproto.FrameResult {
		t.Fatalf("the file call = %v, %v; want its result", ev, err)
	}
}

// A guest-init from before resumable calls refuses call_resume; its calls
// stay plain and work.
func TestOlderGuestGetsAPlainCall(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	a := newMoveNode(t, []byte("memory"), func() string { return "" })
	guest := newMovingGuest()
	guest.calls = nil
	a.vmm.setGuest(guest)
	bootMovingSandbox(t, a.local)
	calls := &sandboxstream.Calls{Nodes: &moveFleet{}, Locate: func(context.Context, string) (string, string, error) { return "", "", nil }}
	for range 2 {
		conn, err := calls.Dial(ctx, a.local, "sbx-vm", moveSandbox, 8080, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := bytes.Repeat([]byte("x"), 200<<10)
		go func() {
			_, _ = conn.Write(want)
			_ = conn.CloseWrite()
		}()
		got, err := io.ReadAll(conn)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("plain tunnel = %d bytes, %v", len(got), err)
		}
		_ = conn.Close()
	}
}
