// adr: 20261027090010
package sched_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

// agentRunVmmd answers RunAgent as vmmd does: booted, output, then the
// result, or a cancelled result once the cancel frame arrives.
type agentRunVmmd struct {
	vmmdpb.UnimplementedVmmdServer
	start  *vmmdpb.RunAgentStart
	result agentrunproto.Result
	output string
	saved  []string    // workspace chunks
	steps  [][2]string // checkpoint streams and their chunks
	usage  *vmmdpb.AgentRunUsage
	egress bool // booted confirms the run's network
}

func (v *agentRunVmmd) RunAgent(stream vmmdpb.Vmmd_RunAgentServer) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	v.start = first.GetStart()
	_ = stream.Send(&vmmdpb.RunAgentEvent{Frame: &vmmdpb.RunAgentEvent_Booted{Booted: &vmmdpb.RunAgentBooted{Method: vmmdpb.WakeMethod_WAKE_COLD_BOOT, BootMs: 900, Egress: v.egress}}})
	_ = stream.Send(&vmmdpb.RunAgentEvent{Frame: &vmmdpb.RunAgentEvent_Output{Output: &vmmdpb.ExecuteExecutionOutputChunk{Stream: "stdout", Chunk: []byte(v.output)}}})
	for _, chunk := range v.saved {
		_ = stream.Send(&vmmdpb.RunAgentEvent{Frame: &vmmdpb.RunAgentEvent_Output{Output: &vmmdpb.ExecuteExecutionOutputChunk{
			Stream: agentrunproto.StreamWorkspace, Chunk: []byte(chunk)}}})
	}
	for _, s := range v.steps {
		_ = stream.Send(&vmmdpb.RunAgentEvent{Frame: &vmmdpb.RunAgentEvent_Output{Output: &vmmdpb.ExecuteExecutionOutputChunk{Stream: s[0], Chunk: []byte(s[1])}}})
	}
	result := v.result
	if result.Status == agentrunproto.StatusCancelled {
		if frame, err := stream.Recv(); err != nil || frame.GetCancel() == nil {
			return errors.New("expected a cancel frame")
		}
	}
	if v.usage != nil {
		_ = stream.Send(&vmmdpb.RunAgentEvent{Frame: &vmmdpb.RunAgentEvent_Usage{Usage: v.usage}})
	}
	body, _ := json.Marshal(result)
	return stream.Send(&vmmdpb.RunAgentEvent{Frame: &vmmdpb.RunAgentEvent_Result{Result: &vmmdpb.RunAgentResult{Result: body}}})
}

func (v *agentRunVmmd) CaptureAgentSnapshot(_ context.Context, req *vmmdpb.CaptureAgentSnapshotRequest) (*vmmdpb.CaptureAgentSnapshotResponse, error) {
	if req.GetNamespace() == "" || req.GetMemSizeMib() != 1024 {
		return nil, errors.New("unexpected capture request")
	}
	return &vmmdpb.CaptureAgentSnapshotResponse{Snapshot: &vmmdpb.AgentRunSnapshot{StorageKey: "snap/" + req.GetNamespace() + "/captures/" + req.GetCaptureId() + "/v2/mem",
		VmstateStorageKey: "snap/" + req.GetNamespace() + "/captures/" + req.GetCaptureId() + "/v2/vmstate", FcVersion: "1.7.0", MemBytes: 1 << 30}}, nil
}

func agentRunClient(t *testing.T, fake *agentRunVmmd) *sched.VMMClient {
	t.Helper()
	srv := grpc.NewServer()
	vmmdpb.RegisterVmmdServer(srv, fake)
	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(func() { srv.Stop(); _ = lis.Close() })
	conn, err := grpc.NewClient("passthrough://bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return sched.NewVMMClient(conn)
}

// A run sent while vmmd restarts waits for it: failing at once would use up
// the run's one restart before any VM booted.
func TestVMMClientRunAgentWaitsForARestartingVmmd(t *testing.T) {
	srv := grpc.NewServer()
	vmmdpb.RegisterVmmdServer(srv, &agentRunVmmd{result: agentrunproto.Result{Status: agentrunproto.StatusSucceeded}})
	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(func() { srv.Stop(); _ = lis.Close() })
	var dials atomic.Int32
	conn, err := grpc.NewClient("passthrough://bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()),
		// Without MinConnectTimeout a connection gets only the 10 ms backoff to
		// finish its handshake, and a busy machine dials a fifth time.
		grpc.WithConnectParams(grpc.ConnectParams{MinConnectTimeout: 10 * time.Second,
			Backoff: backoff.Config{BaseDelay: 10 * time.Millisecond, Multiplier: 1, MaxDelay: 10 * time.Millisecond}}),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			if dials.Add(1) <= 3 {
				return nil, errors.New("connection refused")
			}
			return lis.Dial()
		}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	result, err := sched.NewVMMClient(conn).RunAgent(t.Context(), sched.AgentRunSpec{Plan: api.PlanPro}, agentRunRequest(), sched.AgentRunHooks{}, nil)
	if err != nil || result.Status != agentrunproto.StatusSucceeded || dials.Load() != 4 {
		t.Fatalf("result %+v after %d dials, %v", result, dials.Load(), err)
	}
}

func agentRunRequest() agentrunproto.Request {
	return agentrunproto.Request{Version: agentrunproto.Version, RunID: "run-1", Command: []string{"codex"}, TimeoutSec: 30,
		MaxLogBytes: 64, MaxResultBytes: 1024, MaxOutputFiles: 1, MaxOutputBytes: 1024}
}

// vmmd's usage frame reaches the Usage hook before the result.
func TestVMMClientRunAgentForwardsUsage(t *testing.T) {
	fake := &agentRunVmmd{result: agentrunproto.Result{Status: agentrunproto.StatusSucceeded},
		usage: &vmmdpb.AgentRunUsage{Method: 1, Samples: 4, ExpectedSamples: 5, MeasuredMs: 5000, PausedMs: 2000, PrivateMbMs: 1_500_000,
			UnpausedPrivateMbMs: 900_000, BillableMbMs: 924_000, PeakPrivateMb: 320, ColdBoot: true}}
	var got []sched.AgentRunUsage
	_, err := agentRunClient(t, fake).RunAgent(context.Background(), sched.AgentRunSpec{Plan: api.PlanPro}, agentRunRequest(), sched.AgentRunHooks{
		Usage: func(_ context.Context, u sched.AgentRunUsage) error { got = append(got, u); return nil },
	}, nil)
	want := sched.AgentRunUsage{Method: 1, Samples: 4, ExpectedSamples: 5, MeasuredMillis: 5000, PausedMillis: 2000, PrivateMBMillis: 1_500_000,
		UnpausedPrivateMBMillis: 900_000, BillableMBMillis: 924_000, PeakPrivateMB: 320, ColdBoot: true}
	if err != nil || len(got) != 1 || got[0] != want {
		t.Fatalf("usage %+v, %v", got, err)
	}
}

func TestVMMClientRunAgent(t *testing.T) {
	fake := &agentRunVmmd{output: "working", result: agentrunproto.Result{Status: agentrunproto.StatusSucceeded, Result: json.RawMessage(`{"ok":true}`)}}
	cli := agentRunClient(t, fake)
	spec := sched.AgentRunSpec{Instance: "agent-1", AccountID: "acct", Plan: api.PlanPro, BaseKey: "b", LayerKey: "l", VCPU: 1, MemSizeMiB: 1024, CPUMillicores: 1000,
		Relay:    &sched.AgentRunRelay{RunID: "run-1", LeaseToken: "lease-1", TenantID: "tenant-1", AgentID: "agent-1", AgentVersion: 4},
		InputKey: "agents/inputs/images/acct/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb.img"}
	var booted string
	var streamed string
	result, err := cli.RunAgent(context.Background(), spec, agentRunRequest(), sched.AgentRunHooks{
		Booted: func(_ context.Context, method string, _ int64) error { booted = method; return nil },
		Output: func(_ context.Context, _ string, chunk []byte) error { streamed += string(chunk); return nil },
	}, nil)
	if err != nil || result.Status != agentrunproto.StatusSucceeded || string(result.Stdout) != "working" {
		t.Fatalf("result %+v %v", result, err)
	}
	if relay := fake.start.GetRelay(); relay.GetLeaseToken() != "lease-1" || relay.GetTenantId() != "tenant-1" || relay.GetAgentVersion() != 4 ||
		fake.start.GetInputKey() != "agents/inputs/images/acct/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb.img" {
		t.Fatalf("relay %+v", relay)
	}
	if booted == "" || streamed != "working" || fake.start.GetInstance() != "agent-1" || fake.start.GetMemSizeMib() != 1024 {
		t.Fatalf("booted %q streamed %q start %+v", booted, streamed, fake.start)
	}
	var run agentrunproto.Request
	if err := json.Unmarshal(fake.start.GetRun(), &run); err != nil || run.RunID != "run-1" {
		t.Fatalf("run %+v %v", run, err)
	}
}

func TestVMMClientRunAgentCancelsAndBoundsLogs(t *testing.T) {
	cancel := make(chan struct{})
	close(cancel)
	fake := &agentRunVmmd{output: "x", result: agentrunproto.Result{Status: agentrunproto.StatusCancelled, ExitCode: 143}}
	result, err := agentRunClient(t, fake).RunAgent(context.Background(), sched.AgentRunSpec{Plan: api.PlanPro}, agentRunRequest(), sched.AgentRunHooks{}, cancel)
	if err != nil || result.Status != agentrunproto.StatusCancelled {
		t.Fatalf("cancel: %+v %v", result, err)
	}
	loud := &agentRunVmmd{output: string(make([]byte, 65)), result: agentrunproto.Result{Status: agentrunproto.StatusSucceeded}}
	if _, err := agentRunClient(t, loud).RunAgent(context.Background(), sched.AgentRunSpec{Plan: api.PlanPro}, agentRunRequest(), sched.AgentRunHooks{}, nil); !errors.Is(err, agentrunproto.ErrOutputLimitExceeded) {
		t.Fatalf("log budget: %v", err)
	}
}

func TestVMMClientCapturesAndRestoresSnapshots(t *testing.T) {
	fake := &agentRunVmmd{result: agentrunproto.Result{Status: agentrunproto.StatusSucceeded}}
	cli := agentRunClient(t, fake)
	spec := sched.AgentRunSpec{Instance: "agent-1", Plan: api.PlanPro, BaseKey: "b", LayerKey: "l", VCPU: 1, MemSizeMiB: 1024, CPUMillicores: 1000}
	snap, err := cli.CaptureAgentSnapshot(context.Background(), spec, "agent-preset", "abc")
	if err != nil || snap.StorageKey != "snap/agent-preset/captures/abc/v2/mem" || snap.MemBytes != 1<<30 {
		t.Fatalf("capture %+v %v", snap, err)
	}
	spec.Snapshot = snap
	if _, err := cli.RunAgent(context.Background(), spec, agentRunRequest(), sched.AgentRunHooks{}, nil); err != nil {
		t.Fatal(err)
	}
	if got := fake.start.GetSnapshot(); got.GetVmstateStorageKey() != snap.VMStateStorageKey || got.GetFcVersion() != "1.7.0" {
		t.Fatalf("snapshot frame %+v", got)
	}
}

// adr: 20261223080000 — a workspace passes through schedd apart from the
// run's output, and only when the run asked for one, within its limit.
func TestVMMClientRunAgentRelaysTheWorkspace(t *testing.T) {
	run := func(keep *agentrunproto.KeepWorkspace) (string, agentrunproto.Result, error) {
		fake := &agentRunVmmd{output: "log", saved: []string{"arch", "ive"}, result: agentrunproto.Result{Status: agentrunproto.StatusFailed}}
		req := agentRunRequest()
		req.KeepWorkspace = keep
		var got string
		result, err := agentRunClient(t, fake).RunAgent(context.Background(), sched.AgentRunSpec{Plan: api.PlanPro}, req, sched.AgentRunHooks{
			Output: func(_ context.Context, stream string, chunk []byte) error {
				if stream == agentrunproto.StreamWorkspace {
					got += string(chunk)
				}
				return nil
			}}, nil)
		return got, result, err
	}
	limits := agentrunproto.KeepWorkspace{MaxBytes: 7, MaxExtractedBytes: 1, MaxEntries: 1}
	if got, result, err := run(&limits); err != nil || got != "archive" || string(result.Stdout) != "log" {
		t.Fatalf("relayed %q, log %q, %v", got, result.Stdout, err)
	}
	limits.MaxBytes = 6
	for name, keep := range map[string]*agentrunproto.KeepWorkspace{"past the limit": &limits, "unasked": nil} {
		if _, _, err := run(keep); !errors.Is(err, agentrunproto.ErrOutputLimitExceeded) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// adr: 20261224211500 — checkpoints pass through schedd in order and apart
// from the run's output, and only those the run asked for.
func TestVMMClientRunAgentRelaysCheckpoints(t *testing.T) {
	step := func(n int) [2]string {
		return [2]string{agentrunproto.StreamCheckpoint, fmt.Sprintf(`{"step":%d,"sha256":"%s","bytes":4}`, n, strings.Repeat("a", 64))}
	}
	data := [2]string{agentrunproto.StreamCheckpointData, "arch"}
	asked := &agentrunproto.Checkpoints{MaxBytes: 8, MaxSteps: 5}
	for name, tc := range map[string]struct {
		asked *agentrunproto.Checkpoints
		steps [][2]string
		want  error
	}{
		"two steps":    {asked, [][2]string{step(0), data, step(2), data}, nil},
		"unasked":      {nil, [][2]string{step(0), data}, agentrunproto.ErrUnexpectedFrame},
		"past limit":   {asked, [][2]string{step(0), data, step(1), data, step(2), data}, agentrunproto.ErrOutputLimitExceeded},
		"out of order": {asked, [][2]string{step(1), data}, agentrunproto.ErrInvalidResult},
		"extra data":   {asked, [][2]string{step(0), data, data}, agentrunproto.ErrUnexpectedFrame},
	} {
		fake := &agentRunVmmd{output: "log", steps: tc.steps, result: agentrunproto.Result{Status: agentrunproto.StatusFailed}}
		req := agentRunRequest()
		req.KeepWorkspace = &agentrunproto.KeepWorkspace{MaxBytes: 1 << 10, MaxExtractedBytes: 1 << 10, MaxEntries: 1, HomePaths: []string{".codex/sessions"}}
		req.Checkpoints = tc.asked
		var got [][2]string
		result, err := agentRunClient(t, fake).RunAgent(context.Background(), sched.AgentRunSpec{Plan: api.PlanPro}, req, sched.AgentRunHooks{
			Output: func(_ context.Context, stream string, chunk []byte) error {
				if stream != "stdout" {
					got = append(got, [2]string{stream, string(chunk)})
				}
				return nil
			}}, nil)
		if !errors.Is(err, tc.want) || (err == nil && (!slices.Equal(got, tc.steps) || string(result.Stdout) != "log")) {
			t.Errorf("%s: relayed %q, log %q, %v; want %v", name, got, result.Stdout, err, tc.want)
		}
	}
}

// adr: 20261226200000 §6 — a node whose vmmd does not confirm the run's
// network ends the run.
func TestVMMClientRunAgentNeedsItsNetwork(t *testing.T) {
	spec := sched.AgentRunSpec{Plan: api.PlanPro, Egress: &sched.AgentRunEgress{Allow: []string{"api.example.com"}, CredentialSet: "set-1", CredentialsSealed: []byte("sealed")}}
	for _, confirmed := range []bool{true, false} {
		fake := &agentRunVmmd{egress: confirmed, result: agentrunproto.Result{Status: agentrunproto.StatusSucceeded}}
		_, err := agentRunClient(t, fake).RunAgent(context.Background(), spec, agentRunRequest(), sched.AgentRunHooks{}, nil)
		if (err == nil) != confirmed {
			t.Fatalf("confirmed %t: %v", confirmed, err)
		}
		if e := fake.start.GetEgress(); len(e.GetAllow()) != 1 || e.GetCredentialSet() != "set-1" || string(e.GetCredentialsSealed()) != "sealed" {
			t.Fatalf("vmmd got %+v", e)
		}
	}
}
