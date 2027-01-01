package vmmdgrpc_test

// adr: 20270101161500 — a live move over two vmmds: rounds of the running
// session, then its pause capture, reach the next node byte for byte; each
// round after the first sends only what changed; and no node but the one
// schedd named reads a capture.

import (
	"bytes"
	"context"
	"math/rand"
	"net"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storagekey"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
	"github.com/onebox-faas/faas/pkg/wire"
)

const (
	moveAccount = "6c1f2a10-4b7d-4a55-8f0e-0d5a1b2c3d4e"
	moveSandbox = "3f9d7c52-1e2b-4c6a-9d80-7a6b5c4d3e2f"
)

// movingVMM keeps rounds as a Manager does: files in the move's directory.
// installed is what InstallSandboxMove made the node's own.
type movingVMM struct {
	*pausingVMM
	mem       []byte
	installed map[string][]byte
	// guest, when set, is the VM's memory: the session's guest, which the
	// next node's vmm gets with the move.
	guest *movingGuest
	// publishing, when set, runs while the guest runs again and the round's
	// files are not there yet.
	publishing func()
}

func newMovingVMM(mem []byte) *movingVMM {
	return &movingVMM{pausingVMM: &pausingVMM{sandboxRunVMM: newSandboxRunVMM()}, mem: mem, installed: map[string][]byte{}}
}

func moveMemKey(capture string) string {
	return state.SnapshotCaptureMemKey(storagekey.SandboxSessionSnapshotNamespace(moveAccount), "", capture)
}

func (v *movingVMM) CaptureSandboxMove(_ context.Context, r fcvm.SandboxMoveRound) (fcvm.SandboxMoveCaptured, error) {
	v.mu.Lock()
	if v.guest != nil {
		v.guest.snapshot()
	}
	publishing := v.publishing
	v.mu.Unlock()
	r.Resumed()
	if publishing != nil {
		publishing()
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	key := moveMemKey(r.CaptureID)
	dir, err := r.Moves.Make(r.AccountID, r.SandboxID, key)
	if err != nil {
		return fcvm.SandboxMoveCaptured{}, err
	}
	for name, body := range map[string][]byte{fcvm.SandboxMoveMem: v.mem, fcvm.SandboxMoveVMState: []byte("vmstate"), fcvm.SandboxMoveDrive: []byte("drive")} {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o600); err != nil {
			return fcvm.SandboxMoveCaptured{}, err
		}
	}
	return fcvm.SandboxMoveCaptured{StorageKey: key, FCVersion: "1.10.0", MemBytes: int64(len(v.mem))}, nil
}

func (v *movingVMM) SandboxMoveObject(moves *fcvm.SandboxMoves, account, sandbox, key, object string) (string, error) {
	return moves.Object(nil, account, sandbox, key, object)
}

func (v *movingVMM) InstallSandboxMove(_ context.Context, moves *fcvm.SandboxMoves, account, sandbox, key string) error {
	file, err := moves.Object(nil, account, sandbox, key, fcvm.SandboxMoveMem)
	if err != nil {
		return err
	}
	body, err := os.ReadFile(file)
	v.mu.Lock()
	defer v.mu.Unlock()
	v.installed[key] = body
	return err
}

func (v *movingVMM) SettleSandboxMove(context.Context, string) (bool, error) { return true, nil }
func (v *movingVMM) FirecrackerVersion() string                              { return "1.10.0" }

// moveNode is one vmmd, listening as compute nodes' local callers reach it
// (a unix socket) and as another machine does (bufconn).
type moveNode struct {
	vmm    *movingVMM
	local  vmmdpb.VmmdClient
	remote vmmdpb.VmmdClient
	socket string
	root   string
}

func newMoveNode(t *testing.T, mem []byte, source func() string) *moveNode {
	t.Helper()
	sock, err := os.MkdirTemp("/tmp", "mv")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sock) })
	n := &moveNode{vmm: newMovingVMM(mem), socket: filepath.Join(sock, "s"), root: t.TempDir()}
	dial := func(context.Context, string, string) (*grpc.ClientConn, error) {
		return grpc.NewClient("unix://"+source(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	}
	moves := fcvm.NewSandboxMoves(n.root, nil)
	moves.SetFree(func(string) (int64, error) { return 1 << 40, nil }) // not the test machine's disk
	s := vmmdgrpc.New(n.vmm, wire.NewOpsMetrics("vmmd_sandbox_move_test"), "1.0.0", nil).WithAgentRuns(true).
		WithSandboxMoves(moves, dial)
	n.remote = sandboxRunClientFor(t, s)
	srv := grpc.NewServer()
	s.Register(srv)
	lis, err := net.Listen("unix", n.socket)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	conn, err := grpc.NewClient("unix://"+n.socket, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	n.local = vmmdpb.NewVmmdClient(conn)
	return n
}

func bootMovingSandbox(t *testing.T, cli vmmdpb.VmmdClient) vmmdpb.Vmmd_RunSandboxClient {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	stream, err := cli.RunSandbox(ctx)
	if err != nil {
		t.Fatal(err)
	}
	start := sandboxRunStart()
	start.GetStart().SandboxId, start.GetStart().AccountId = moveSandbox, moveAccount
	if err := stream.Send(start); err != nil {
		t.Fatal(err)
	}
	if ev, err := stream.Recv(); err != nil || ev.GetBooted() == nil {
		t.Fatalf("first event = %v, %v; want booted", ev, err)
	}
	return stream
}

func captureMove(id string) *vmmdpb.CaptureSandboxMoveRequest {
	return &vmmdpb.CaptureSandboxMoveRequest{AccountId: moveAccount, SandboxId: moveSandbox, Instance: "sbx-vm", CaptureId: id, TargetNode: "node-b"}
}

func pullMove(key, base string) *vmmdpb.PullSandboxMoveRequest {
	return &vmmdpb.PullSandboxMoveRequest{AccountId: moveAccount, SandboxId: moveSandbox, StorageKey: key, BaseStorageKey: base,
		SourceNode: "node-a", SourceTarget: "tcp://node-a:50051", FcVersion: "1.10.0"}
}

func TestSandboxMovesBetweenNodesInRounds(t *testing.T) {
	ctx := context.Background()
	mem := make([]byte, 8<<20)
	rand.New(rand.NewSource(1)).Read(mem)
	a := newMoveNode(t, mem, func() string { return "" })
	b := newMoveNode(t, nil, func() string { return a.socket })
	bootMovingSandbox(t, a.local)

	first, err := a.local.CaptureSandboxMove(ctx, captureMove("0b6f5c6e-3b0a-4f43-9a55-2f6c1b9d7e10"))
	if err != nil {
		t.Fatal(err)
	}
	pulled, err := b.local.PullSandboxMove(ctx, pullMove(first.GetStorageKey(), ""))
	if err != nil || pulled.GetSentBytes() < int64(len(mem)) {
		t.Fatalf("first round = %v, %v; want the whole memory", pulled, err)
	}

	// The session writes one page; the next round ends in the same bytes. How
	// little it sends depends on the filesystem (storage's node copy tests).
	a.vmm.mu.Lock()
	a.vmm.mem = bytes.Clone(mem)
	a.vmm.mem[5<<20] ^= 0xff
	want := a.vmm.mem
	a.vmm.mu.Unlock()
	second, err := a.local.CaptureSandboxMove(ctx, captureMove("1d2e3f40-5a6b-4c7d-8e9f-0a1b2c3d4e5f"))
	if err != nil {
		t.Fatal(err)
	}
	req := pullMove(second.GetStorageKey(), first.GetStorageKey())
	req.Final = true
	pulled, err = b.local.PullSandboxMove(ctx, req)
	if err != nil || pulled.GetSentBytes() == 0 {
		t.Fatalf("second round = %v, %v; want the change", pulled, err)
	}
	b.vmm.mu.Lock()
	got := b.vmm.installed[second.GetStorageKey()]
	b.vmm.mu.Unlock()
	if !bytes.Equal(got, want) {
		t.Fatal("the next node installed other bytes than the session's")
	}

	for _, n := range []*moveNode{a, b} {
		if _, err := n.local.DropSandboxMove(ctx, &vmmdpb.DropSandboxMoveRequest{AccountId: moveAccount, SandboxId: moveSandbox,
			StorageKeys: []string{first.GetStorageKey(), second.GetStorageKey()}}); err != nil {
			t.Fatal(err)
		}
		if left, _ := os.ReadDir(n.root); len(left) != 0 {
			t.Fatalf("rounds left after the move: %v", left)
		}
	}
}

// Another machine without the certificate of the node schedd named reads
// nothing, whatever it asks for.
func TestSandboxMoveIsReadOnlyByTheNamedNode(t *testing.T) {
	a := newMoveNode(t, []byte("secret memory"), func() string { return "" })
	bootMovingSandbox(t, a.local)
	round, err := a.local.CaptureSandboxMove(context.Background(), captureMove("0b6f5c6e-3b0a-4f43-9a55-2f6c1b9d7e10"))
	if err != nil {
		t.Fatal(err)
	}
	stream, err := a.remote.ReadSandboxMove(context.Background(), &vmmdpb.ReadSandboxMoveRequest{AccountId: moveAccount, SandboxId: moveSandbox,
		StorageKey: round.GetStorageKey(), Object: vmmdpb.SandboxMoveObject_SANDBOX_MOVE_OBJECT_MEM})
	if err == nil {
		_, err = stream.Recv()
	}
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("read by an unnamed node = %v, want PermissionDenied", err)
	}
}

func TestSandboxMoveRefusals(t *testing.T) {
	ctx := context.Background()
	a := newMoveNode(t, []byte("memory"), func() string { return "" })
	stream := bootMovingSandbox(t, a.local)
	capture := captureMove("0b6f5c6e-3b0a-4f43-9a55-2f6c1b9d7e10")

	other := captureMove(capture.GetCaptureId())
	other.SandboxId = "aaaaaaaa-1e2b-4c6a-9d80-7a6b5c4d3e2f"
	if _, err := a.local.CaptureSandboxMove(ctx, other); status.Code(err) != codes.NotFound {
		t.Fatalf("capture of a session not here = %v", err)
	}
	pull := pullMove(moveMemKey(capture.GetCaptureId()), "")
	pull.FcVersion = "1.9.0"
	if _, err := a.local.PullSandboxMove(ctx, pull); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("pull of another Firecracker's capture = %v", err)
	}
	pull = pullMove("snap/another/captures/x/v2/mem", "")
	if _, err := a.local.PullSandboxMove(ctx, pull); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("pull of another account's key = %v", err)
	}
	// A frozen session takes no round now, which is no reason not to move it.
	if err := stream.Send(&vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Freeze{Freeze: &vmmdpb.RunSandboxFreeze{}}}); err != nil {
		t.Fatal(err)
	}
	recvUntil(t, stream, func(ev *vmmdpb.RunSandboxEvent) bool { return ev.GetFrozen() != nil })
	if _, err := a.local.CaptureSandboxMove(ctx, capture); status.Code(err) != codes.Aborted {
		t.Fatalf("round of a frozen session = %v, want Aborted", err)
	}

	off := newSandboxRunClient(t, newMovingVMM(nil), true)
	if _, err := off.CaptureSandboxMove(ctx, capture); status.Code(err) != codes.Unimplemented {
		t.Fatalf("a vmmd with the switch off = %v, want Unimplemented", err)
	}
}
