// adr: 20261027090013
package scheddgrpc_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/grpcerr"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/scheddgrpc"
	"github.com/onebox-faas/faas/pkg/wire"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
)

// fakeSandboxRunner places, boots, reports one call, then serves control
// until close.
type fakeSandboxRunner struct {
	admission sched.SandboxAdmission
	booted    chan struct{}
	err       error
	// persist asks for a workspace persist after booting; recorded is
	// agentd's record of it.
	persist  bool
	recorded chan sched.SandboxPersistRecorded

	mu            sync.Mutex
	volumeDeletes []string
	volumeWrite   sched.SandboxVolumeWrite
	volumeAnswer  *vmmdpb.WriteSandboxVolumeFilesResponse
	captureCopy   sched.SandboxCaptureCopy
}

// CopySandboxCapture answers one node of each outcome.
func (f *fakeSandboxRunner) CopySandboxCapture(_ context.Context, c sched.SandboxCaptureCopy) (sched.SandboxCaptureCopied, error) {
	f.captureCopy = c
	return sched.SandboxCaptureCopied{Copied: 1, Held: 2, Failed: 3}, f.err
}

// WriteSandboxVolumeFiles answers volumeAnswer from agents-1.
func (f *fakeSandboxRunner) WriteSandboxVolumeFiles(_ context.Context, w sched.SandboxVolumeWrite) (string, *vmmdpb.WriteSandboxVolumeFilesResponse, error) {
	f.volumeWrite = w
	if f.err != nil {
		return "", nil, f.err
	}
	return "agents-1", f.volumeAnswer, nil
}

// PlaceSandboxVolumeWrite picks the preferred node, then agents-1.
func (f *fakeSandboxRunner) PlaceSandboxVolumeWrite(_ context.Context, preferred string) ([]string, error) {
	return []string{preferred, "agents-1"}, f.err
}

func (f *fakeSandboxRunner) DeleteSandboxVolume(_ context.Context, nodeID, accountID, sandboxID string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.volumeDeletes = append(f.volumeDeletes, nodeID+"/"+accountID+"/"+sandboxID)
	return true, nil
}

func (f *fakeSandboxRunner) RunSandbox(ctx context.Context, a sched.SandboxAdmission, placed func(sched.AgentRunPlacement) error, hooks sched.SandboxHooks, control <-chan sched.SandboxControl) error {
	f.admission = a
	if f.err != nil {
		return f.err
	}
	if err := placed(sched.AgentRunPlacement{Instance: sched.SandboxInstanceID(a.SandboxID), NodeID: "agents-1"}); err != nil {
		return err
	}
	close(f.booted)
	_ = hooks.Booted(ctx, sched.SandboxBooted{Method: "WAKE_COLD_BOOT", BootMs: 700})
	_ = hooks.Activity(ctx, sched.SandboxActivity{LastCallEnded: time.UnixMilli(1_800_000_000_000)})
	if f.persist {
		_ = hooks.PersistRequested(ctx, sched.SandboxPersistRequest{RequestID: "req-1"})
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case req := <-control:
			switch req.Op {
			case sched.SandboxOpClose:
				// vmmd's last domain log and final usage record go up
				// before the stream ends.
				_ = hooks.WebDomains(ctx, []sched.SandboxWebDomain{{Domain: "example.com", Refused: "budget", At: time.UnixMilli(9)}})
				_ = hooks.Traffic(ctx, &vmmdpb.RunSandboxTraffic{RefusalsDropped: 2,
					Groups: []*vmmdpb.RunSandboxTrafficGroup{{MinuteUnix: 60, Addresses: []string{"8.8.8.8"}, Host: "example.com", Port: 443, Protocol: "tcp", Result: "allowed",
						Connections: 3, BytesUp: 4, BytesDown: 5}},
					Refusals: []*vmmdpb.RunSandboxTrafficRefusal{{AtUnixMs: 7, Host: "evil.example", Port: 80, Protocol: "udp", Reason: "policy"}}})
				_ = hooks.Usage(ctx, sched.AgentRunUsage{Method: 1, Samples: 3, ExpectedSamples: 3, MeasuredMillis: 3000,
					PausedMillis: 1500, FrozenMillis: 1000, BillableMBMillis: 396_000, Final: true})
				return nil
			case sched.SandboxOpPersistGrant:
				g := req.PersistGrant
				_ = hooks.PersistDone(ctx, sched.SandboxPersistDone{RequestID: g.RequestID, SnapshotID: g.SnapshotID, Bytes: g.MaxBytes - 1, SHA256: g.StorageKey})
			case sched.SandboxOpPersistRecorded:
				f.recorded <- *req.PersistRecorded
			default:
				_ = hooks.Frozen(ctx)
				_ = hooks.Thawed(ctx)
			}
		}
	}
}

func sandboxScheddClient(t *testing.T, runner scheddgrpc.SandboxRunner) scheddpb.ScheddClient {
	t.Helper()
	srv := grpc.NewServer()
	impl := scheddgrpc.New(&fakeEngine{}, wire.NewOpsMetrics("schedd_sandbox_test"), nil)
	if runner != nil {
		impl.WithSandboxRunner(runner)
	}
	impl.Register(srv)
	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(func() { srv.Stop(); _ = lis.Close() })
	conn, err := grpc.NewClient("passthrough://bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return scheddpb.NewScheddClient(conn)
}

func sandboxRunStart() *scheddpb.SandboxRunRequest {
	return &scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_Start{Start: &scheddpb.SandboxRunStart{
		SandboxId: "11111111-2222-3333-4444-555555555555", AccountId: "acct", Plan: string(api.PlanPro), RamMb: 1024, Vcpu: 1, CpuMillicores: 1000}}}
}

func TestRunSandboxWaitsForProceedAndRelays(t *testing.T) {
	runner := &fakeSandboxRunner{booted: make(chan struct{})}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stream, err := sandboxScheddClient(t, runner).RunSandbox(ctx)
	if err != nil {
		t.Fatal(err)
	}
	start := sandboxRunStart()
	start.GetStart().WebDomainLog, start.GetStart().TrafficLog = true, true
	start.GetStart().Resume = &scheddpb.SandboxRunResume{StorageKey: "mem", Fork: true, ForkedFrom: "src", DiskOnly: true}
	if err := stream.Send(start); err != nil {
		t.Fatal(err)
	}
	ev, err := stream.Recv()
	if err != nil || ev.GetPlaced().GetNodeId() != "agents-1" {
		t.Fatalf("first event = %v, %v; want placed", ev, err)
	}
	select {
	case <-runner.booted:
		t.Fatal("the session booted before proceed")
	case <-time.After(50 * time.Millisecond):
	}
	send := func(r *scheddpb.SandboxRunRequest) {
		t.Helper()
		if err := stream.Send(r); err != nil {
			t.Fatal(err)
		}
	}
	send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_Proceed{Proceed: &scheddpb.AgentRunProceed{}}})
	want := []func(*scheddpb.SandboxRunEvent) bool{
		func(e *scheddpb.SandboxRunEvent) bool { return e.GetBooted().GetBootMs() == 700 },
		func(e *scheddpb.SandboxRunEvent) bool {
			return e.GetActivity().GetLastCallEndedUnixMs() == 1_800_000_000_000
		},
	}
	for i, ok := range want {
		if ev, err := stream.Recv(); err != nil || !ok(ev) {
			t.Fatalf("event %d = %v, %v", i, ev, err)
		}
	}
	send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_Freeze{Freeze: &scheddpb.SandboxRunFreeze{}}})
	if ev, err := stream.Recv(); err != nil || ev.GetFrozen() == nil {
		t.Fatalf("after freeze: %v, %v", ev, err)
	}
	if ev, err := stream.Recv(); err != nil || ev.GetThawed() == nil {
		t.Fatalf("after freeze: %v, %v; want thawed", ev, err)
	}
	send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_Close{Close: &scheddpb.SandboxRunClose{}}})
	ev, err = stream.Recv()
	if d := ev.GetWebDomains().GetDomains(); err != nil || len(d) != 1 || d[0].GetDomain() != "example.com" ||
		d[0].GetRefused() != "budget" || d[0].GetAtUnixMs() != 9 {
		t.Fatalf("after close: %v, %v; want the domain log", ev, err)
	}
	ev, err = stream.Recv()
	traffic := &scheddpb.SandboxRunTraffic{RefusalsDropped: 2,
		Groups: []*scheddpb.SandboxRunTrafficGroup{{MinuteUnix: 60, Addresses: []string{"8.8.8.8"}, Host: "example.com", Port: 443, Protocol: "tcp", Result: "allowed",
			Connections: 3, BytesUp: 4, BytesDown: 5}},
		Refusals: []*scheddpb.SandboxRunTrafficRefusal{{AtUnixMs: 7, Host: "evil.example", Port: 80, Protocol: "udp", Reason: "policy"}}}
	if err != nil || !proto.Equal(ev.GetTraffic(), traffic) {
		t.Fatalf("after close: %v, %v; want the traffic", ev, err)
	}
	ev, err = stream.Recv()
	if u := ev.GetUsage(); err != nil || !u.GetFinal() || u.GetMeasuredMs() != 3000 || u.GetFrozenMs() != 1000 || u.GetBillableMbMs() != 396_000 {
		t.Fatalf("after close: %v, %v; want the final usage", ev, err)
	}
	if _, err := stream.Recv(); !errors.Is(err, io.EOF) {
		t.Fatalf("close ended with %v, want a clean end", err)
	}
	if runner.admission.RAMMB != 1024 || runner.admission.Plan != api.PlanPro || !runner.admission.WebDomainLog || !runner.admission.TrafficLog {
		t.Fatalf("admission = %+v", runner.admission)
	}
	if r := runner.admission.Resume; r == nil || !r.Fork || r.ForkedFrom != "src" || !r.DiskOnly {
		t.Fatalf("admitted resume = %+v", r)
	}
}

func TestRunSandboxStatusCodes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		runner scheddgrpc.SandboxRunner
		want   codes.Code
	}{
		{"off", nil, codes.Unimplemented},
		{"no capacity", &fakeSandboxRunner{err: api.NewProblem(503, api.CodeCapacity, "Full", "no node")}, codes.ResourceExhausted},
		{"outside the plan", &fakeSandboxRunner{err: &sched.AgentRunInvalidError{Reason: "x"}}, codes.FailedPrecondition},
		{"workspace unavailable", &fakeSandboxRunner{err: api.NewProblem(409, api.CodeSandboxWorkspaceUnavailable, "x", "gone")}, codes.DataLoss},
		// ADR-20261202083459 §3: agentd ends the session on the Problem's code;
		// an older agentd reads FailedPrecondition and ends it too.
		{"egress proxy unavailable", &fakeSandboxRunner{err: api.NewProblem(409, api.CodeSandboxEgressProxyUnavailable, "x", "no gateway")}, codes.FailedPrecondition},
		// ADR-20261208174206 §6: Unavailable would requeue the session forever.
		{"credential broker unsupported", &fakeSandboxRunner{err: fmt.Errorf("on node n1: %w",
			api.NewProblem(409, api.CodeSandboxCredentialBrokerUnsupported, "x", "no gateway"))}, codes.FailedPrecondition},
		// Not Unavailable, which agentd leaves for a reattach.
		{"VM ended", &fakeSandboxRunner{err: fmt.Errorf("on node n1: %w", sched.ErrSandboxVMEnded)}, codes.NotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream, err := sandboxScheddClient(t, tc.runner).RunSandbox(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			// A server that refuses before reading ends the stream; Send then
			// reports io.EOF and the refusal arrives on Recv.
			if err := stream.Send(sandboxRunStart()); err != nil && !errors.Is(err, io.EOF) {
				t.Fatal(err)
			}
			_, err = stream.Recv()
			if status.Code(err) != tc.want {
				t.Fatalf("err = %v, want %s", err, tc.want)
			}
			if p, ok := grpcerr.FromStatus(err); tc.want == codes.FailedPrecondition && tc.name != "outside the plan" &&
				(!ok || p == nil || !strings.Contains(tc.runner.(*fakeSandboxRunner).err.Error(), p.Code)) {
				t.Fatalf("the problem did not travel: %v", err)
			}
		})
	}
}

// adr: 20261027090013 step 7 — schedd relays a workspace persist's request
// and done events up to agentd, and its grant and record down to vmmd.
func TestRunSandboxRelaysAPersist(t *testing.T) {
	runner := &fakeSandboxRunner{booted: make(chan struct{}), persist: true, recorded: make(chan sched.SandboxPersistRecorded, 1)}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stream, err := sandboxScheddClient(t, runner).RunSandbox(ctx)
	if err != nil {
		t.Fatal(err)
	}
	start := sandboxRunStart()
	start.GetStart().WorkspaceKey = "agents/workspaces/acct/s.tar.gz"
	start.GetStart().ImageKey = "jobs/j.ext4"
	start.GetStart().StartCmd, start.GetStart().ReadyCmd, start.GetStart().ReadyTimeoutMs = "serve", "probe", 5000
	for _, r := range []*scheddpb.SandboxRunRequest{start, {Frame: &scheddpb.SandboxRunRequest_Proceed{Proceed: &scheddpb.AgentRunProceed{}}}} {
		if err := stream.Send(r); err != nil {
			t.Fatal(err)
		}
	}
	next := func(ok func(*scheddpb.SandboxRunEvent) bool) *scheddpb.SandboxRunEvent {
		t.Helper()
		for {
			ev, err := stream.Recv()
			if err != nil {
				t.Fatal(err)
			}
			if ok(ev) {
				return ev
			}
		}
	}
	req := next(func(e *scheddpb.SandboxRunEvent) bool { return e.GetPersistRequested() != nil })
	if req.GetPersistRequested().GetRequestId() != "req-1" {
		t.Fatalf("requested %v", req)
	}
	if err := stream.Send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_PersistGrant{PersistGrant: &scheddpb.SandboxRunPersistGrant{
		RequestId: "req-1", SnapshotId: "snap", StorageKey: "key", MaxBytes: 10}}}); err != nil {
		t.Fatal(err)
	}
	done := next(func(e *scheddpb.SandboxRunEvent) bool { return e.GetPersistDone() != nil }).GetPersistDone()
	if done.GetRequestId() != "req-1" || done.GetSnapshotId() != "snap" || done.GetBytes() != 9 || done.GetSha256() != "key" {
		t.Fatalf("done %v", done)
	}
	if err := stream.Send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_PersistRecorded{PersistRecorded: &scheddpb.SandboxRunPersistRecorded{
		RequestId: "req-1", Recorded: true}}}); err != nil {
		t.Fatal(err)
	}
	if got := <-runner.recorded; got.RequestID != "req-1" || !got.Recorded {
		t.Fatalf("recorded %+v", got)
	}
	if runner.admission.WorkspaceKey != "agents/workspaces/acct/s.tar.gz" || runner.admission.ImageKey != "jobs/j.ext4" ||
		runner.admission.StartCmd != "serve" || runner.admission.ReadyCmd != "probe" || runner.admission.ReadyTimeout != 5*time.Second {
		t.Fatalf("admission %+v", runner.admission)
	}
}
