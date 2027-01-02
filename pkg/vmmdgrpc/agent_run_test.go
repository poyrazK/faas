// adr: 20261027090010
package vmmdgrpc_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
	"github.com/onebox-faas/faas/pkg/wire"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
)

// agentRunFake adds the agent run capability to the package's fake VMM.
type agentRunFake struct {
	*fakeVMM
	mu        sync.Mutex
	woke      []fcvm.AgentRunWakeRequest
	destroyed []string
	cancelled bool
	captures  []fcvm.AgentRunCapture
	// usage and runErr are what RunAgent reports.
	usage  *fcvm.AgentRunUsage
	runErr error
}

func (f *agentRunFake) CaptureAgentRunSnapshot(_ context.Context, c fcvm.AgentRunCapture) (*fcvm.Snapshot, fcvm.SnapshotInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.captures = append(f.captures, c)
	return &fcvm.Snapshot{StorageKey: "snap/" + c.Namespace + "/captures/" + c.CaptureID + "/v2/mem",
		VMStateStorageKey: "snap/" + c.Namespace + "/captures/" + c.CaptureID + "/v2/vmstate", FCVersion: "1.7.0", MemBytes: 1 << 30,
		Networkless: true}, fcvm.SnapshotInfo{MemBytes: 1 << 30, VMStateBytes: 4096}, nil
}

func (f *agentRunFake) WakeAgentRun(_ context.Context, req fcvm.AgentRunWakeRequest) (*fcvm.Instance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.woke = append(f.woke, req)
	return &fcvm.Instance{Lease: fcvm.Lease{Instance: req.Instance, Networkless: true}, Method: fcvm.WakeColdBoot}, nil
}

func (f *agentRunFake) RunAgent(ctx context.Context, instance string, req agentrunproto.Request, receive agentrunproto.OutputReceiver, cancel <-chan struct{}) (agentrunproto.Result, *fcvm.AgentRunUsage, error) {
	defer func() {
		f.mu.Lock()
		f.destroyed = append(f.destroyed, instance)
		f.mu.Unlock()
	}()
	if f.runErr != nil {
		return agentrunproto.Result{}, f.usage, f.runErr
	}
	if err := receive(ctx, "stdout", []byte("ran "+req.Command[0])); err != nil {
		return agentrunproto.Result{}, f.usage, err
	}
	if req.Command[0] == "wait-for-cancel" {
		select {
		case <-cancel:
			f.mu.Lock()
			f.cancelled = true
			f.mu.Unlock()
			return agentrunproto.Result{Status: agentrunproto.StatusCancelled, ExitCode: 143}, f.usage, nil
		case <-time.After(5 * time.Second):
			return agentrunproto.Result{Status: agentrunproto.StatusTimedOut, ExitCode: 124}, f.usage, nil
		}
	}
	return agentrunproto.Result{Status: agentrunproto.StatusSucceeded, Result: json.RawMessage(`{"ok":true}`)}, f.usage, nil
}

func newAgentRunServer(t *testing.T, fake *agentRunFake, enabled bool) vmmdpb.VmmdClient {
	t.Helper()
	srv := grpc.NewServer()
	vmmdgrpc.New(fake, wire.NewOpsMetrics("vmmd_agent_test"), "1.0.0", nil).WithAgentRuns(enabled).Register(srv)
	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(func() { srv.Stop(); _ = lis.Close() })
	conn, err := grpc.NewClient("passthrough://bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return vmmdpb.NewVmmdClient(conn)
}

func agentRunStart(t *testing.T, command string) *vmmdpb.RunAgentRequest {
	t.Helper()
	run, err := json.Marshal(agentrunproto.Request{Version: agentrunproto.Version, RunID: "run-1", Command: []string{command},
		TimeoutSec: 30, MaxLogBytes: 1024, MaxResultBytes: 1024, MaxOutputFiles: 1, MaxOutputBytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	return &vmmdpb.RunAgentRequest{Frame: &vmmdpb.RunAgentRequest_Start{Start: &vmmdpb.RunAgentStart{
		Instance: "agent-1", AccountId: "acct", Plan: "pro", BaseKey: "base/agent-base.ext4", LayerKey: "layer/agent.ext4",
		VcpuCount: 1, MemSizeMib: 1024, CpuMillicores: 1000, Run: run,
	}}}
}

// collect reads events until the stream ends.
func collect(t *testing.T, stream vmmdpb.Vmmd_RunAgentClient) ([]*vmmdpb.RunAgentEvent, error) {
	t.Helper()
	var events []*vmmdpb.RunAgentEvent
	for {
		ev, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return events, nil
		}
		if err != nil {
			return events, err
		}
		events = append(events, ev)
	}
}

func TestRunAgentStreamsBootOutputAndResult(t *testing.T) {
	fake := &agentRunFake{fakeVMM: &fakeVMM{}}
	cli := newAgentRunServer(t, fake, true)
	stream, err := cli.RunAgent(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(agentRunStart(t, "codex")); err != nil {
		t.Fatal(err)
	}
	_ = stream.CloseSend()
	events, err := collect(t, stream)
	if err != nil || len(events) != 3 {
		t.Fatalf("events %v, %v", events, err)
	}
	if events[0].GetBooted() == nil || string(events[1].GetOutput().GetChunk()) != "ran codex" {
		t.Fatalf("booted/output %v", events)
	}
	var result agentrunproto.Result
	if err := json.Unmarshal(events[2].GetResult().GetResult(), &result); err != nil || result.Status != agentrunproto.StatusSucceeded {
		t.Fatalf("result %s %v", events[2].GetResult().GetResult(), err)
	}
	if len(fake.woke) != 1 || fake.woke[0].BaseKey != "base/agent-base.ext4" || fake.woke[0].MemSizeMiB != 1024 {
		t.Fatalf("wake %+v", fake.woke)
	}
}

func TestRunAgentCancelFrameReachesTheRun(t *testing.T) {
	fake := &agentRunFake{fakeVMM: &fakeVMM{}}
	cli := newAgentRunServer(t, fake, true)
	stream, err := cli.RunAgent(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(agentRunStart(t, "wait-for-cancel")); err != nil {
		t.Fatal(err)
	}
	if ev, err := stream.Recv(); err != nil || ev.GetBooted() == nil {
		t.Fatalf("booted %v %v", ev, err)
	}
	if err := stream.Send(&vmmdpb.RunAgentRequest{Frame: &vmmdpb.RunAgentRequest_Cancel{Cancel: &vmmdpb.RunAgentCancel{}}}); err != nil {
		t.Fatal(err)
	}
	events, err := collect(t, stream)
	if err != nil || len(events) != 2 {
		t.Fatalf("events %v %v", events, err)
	}
	var result agentrunproto.Result
	_ = json.Unmarshal(events[1].GetResult().GetResult(), &result)
	if result.Status != agentrunproto.StatusCancelled || !fake.cancelled {
		t.Fatalf("result %+v cancelled %v", result, fake.cancelled)
	}
}

func TestRunAgentRefusesWhenOffOrInvalid(t *testing.T) {
	run := func(cli vmmdpb.VmmdClient, req *vmmdpb.RunAgentRequest) codes.Code {
		stream, err := cli.RunAgent(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		_ = stream.Send(req)
		_ = stream.CloseSend()
		_, err = collect(t, stream)
		return status.Code(err)
	}
	if code := run(newAgentRunServer(t, &agentRunFake{fakeVMM: &fakeVMM{}}, false), agentRunStart(t, "codex")); code != codes.Unimplemented {
		t.Fatalf("switch off: %v", code)
	}
	fake := &agentRunFake{fakeVMM: &fakeVMM{}}
	cli := newAgentRunServer(t, fake, true)
	noBase := agentRunStart(t, "codex")
	noBase.GetStart().BaseKey = ""
	badRun := agentRunStart(t, "codex")
	badRun.GetStart().Run = []byte(`{"version":1,"run_id":"r","command":[]}`)
	cancelFirst := &vmmdpb.RunAgentRequest{Frame: &vmmdpb.RunAgentRequest_Cancel{Cancel: &vmmdpb.RunAgentCancel{}}}
	for name, req := range map[string]*vmmdpb.RunAgentRequest{"no base": noBase, "bad run": badRun, "cancel first": cancelFirst} {
		if code := run(cli, req); code != codes.InvalidArgument {
			t.Errorf("%s: %v", name, code)
		}
	}
	if len(fake.woke) != 0 {
		t.Fatalf("an invalid start booted a VM: %+v", fake.woke)
	}
}

// The relay principal travels with the wake, and must name the run it rides.
func TestRunAgentBindsTheRelay(t *testing.T) {
	const runID = "11111111-2222-3333-4444-555555555555"
	start := func(relayRun string) *vmmdpb.RunAgentRequest {
		req := agentRunStart(t, "codex")
		run, err := json.Marshal(agentrunproto.Request{Version: agentrunproto.Version, RunID: runID, Command: []string{"codex"},
			TimeoutSec: 30, MaxLogBytes: 1024, MaxResultBytes: 1024, MaxOutputFiles: 1, MaxOutputBytes: 1024})
		if err != nil {
			t.Fatal(err)
		}
		req.GetStart().Run = run
		req.GetStart().Relay = &vmmdpb.RunAgentRelay{RunId: relayRun, LeaseToken: "66666666-2222-3333-4444-555555555555",
			AgentId: "88888888-2222-3333-4444-555555555555", AgentVersion: 1}
		return req
	}
	fake := &agentRunFake{fakeVMM: &fakeVMM{}}
	cli := newAgentRunServer(t, fake, true)
	for name, tc := range map[string]struct {
		req  *vmmdpb.RunAgentRequest
		want codes.Code
	}{
		"bound":     {start(runID), codes.OK},
		"other run": {start("99999999-2222-3333-4444-555555555555"), codes.InvalidArgument},
	} {
		stream, err := cli.RunAgent(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		_ = stream.Send(tc.req)
		_ = stream.CloseSend()
		if _, err := collect(t, stream); status.Code(err) != tc.want {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
	if len(fake.woke) != 1 || fake.woke[0].Relay == nil || fake.woke[0].Relay.RunID != runID || fake.woke[0].Relay.AgentVersion != 1 {
		t.Fatalf("wake %+v", fake.woke)
	}
}

// adr: 20261223120000 §6 — image_key names an image Gregale built, nothing else.
func TestRunAgentBootsItsImage(t *testing.T) {
	const built = "apps/sbt-0123456789ab/11111111-1111-4111-8111-111111111111.ext4"
	fake := &agentRunFake{fakeVMM: &fakeVMM{}}
	cli := newAgentRunServer(t, fake, true)
	for key, want := range map[string]codes.Code{built: codes.OK, "layer/app.ext4": codes.InvalidArgument} {
		stream, err := cli.RunAgent(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		req := agentRunStart(t, "codex")
		req.GetStart().ImageKey = key
		_ = stream.Send(req)
		_ = stream.CloseSend()
		if _, err := collect(t, stream); status.Code(err) != want {
			t.Errorf("%s: %v, want %v", key, err, want)
		}
	}
	if len(fake.woke) != 1 || fake.woke[0].ImageKey != built {
		t.Fatalf("wake %+v", fake.woke)
	}
}

func TestRunAgentAttachesTheInputDrive(t *testing.T) {
	start := func(key string, checkout bool) *vmmdpb.RunAgentRequest {
		req := agentRunStart(t, "codex")
		run := agentrunproto.Request{Version: agentrunproto.Version, RunID: "run-1", Command: []string{"codex"},
			TimeoutSec: 30, MaxLogBytes: 1024, MaxResultBytes: 1024, MaxOutputFiles: 1, MaxOutputBytes: 1024}
		if checkout {
			run.Checkout = &agentrunproto.Checkout{SHA256: strings.Repeat("a", 64), Bytes: 10, MaxExtractedBytes: 100, MaxEntries: 10}
		}
		body, err := json.Marshal(run)
		if err != nil {
			t.Fatal(err)
		}
		req.GetStart().Run, req.GetStart().InputKey = body, key
		return req
	}
	good := agentrunproto.InputImageKey("acct", strings.Repeat("b", 64))
	fake := &agentRunFake{fakeVMM: &fakeVMM{}}
	cli := newAgentRunServer(t, fake, true)
	for name, tc := range map[string]struct {
		req  *vmmdpb.RunAgentRequest
		want codes.Code
	}{
		"attached":         {start(good, true), codes.OK},
		"checkout, no key": {start("", true), codes.InvalidArgument},
		"another artifact": {start("layer/app.ext4", true), codes.InvalidArgument},
		"another account":  {start(agentrunproto.InputImageKey("other", strings.Repeat("b", 64)), true), codes.InvalidArgument},
	} {
		stream, err := cli.RunAgent(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		_ = stream.Send(tc.req)
		_ = stream.CloseSend()
		if _, err := collect(t, stream); status.Code(err) != tc.want {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
	if len(fake.woke) != 1 || fake.woke[0].InputKey != good {
		t.Fatalf("wake %+v", fake.woke)
	}
}

// A context and its image keys travel together, and each key must name one
// of the account's context images of its kind.
func TestRunAgentAttachesContextDrives(t *testing.T) {
	src := agentrunproto.ContextImageKey("acct", agentrunproto.ContextImageSource, strings.Repeat("b", 64))
	deps := agentrunproto.ContextImageKey("acct", agentrunproto.ContextImageDeps, strings.Repeat("c", 64))
	start := func(srcKey, depsKey string, c *agentrunproto.Context) *vmmdpb.RunAgentRequest {
		req := agentRunStart(t, "codex")
		body, err := json.Marshal(agentrunproto.Request{Version: agentrunproto.Version, RunID: "run-1", Command: []string{"codex"},
			TimeoutSec: 30, MaxLogBytes: 1024, MaxResultBytes: 1024, MaxOutputFiles: 1, MaxOutputBytes: 1024, Context: c})
		if err != nil {
			t.Fatal(err)
		}
		req.GetStart().Run, req.GetStart().ContextSrcKey, req.GetStart().ContextDepsKey = body, srcKey, depsKey
		return req
	}
	pkg := agentrunproto.ContextImageKey("acct", agentrunproto.ContextImagePackages, strings.Repeat("d", 64))
	withPkg := func(pkgKey string, c *agentrunproto.Context) *vmmdpb.RunAgentRequest {
		req := start(src, "", c)
		req.GetStart().ContextPkgKey = pkgKey
		return req
	}
	fake := &agentRunFake{fakeVMM: &fakeVMM{}}
	cli := newAgentRunServer(t, fake, true)
	for _, tc := range []struct {
		name string
		req  *vmmdpb.RunAgentRequest
		want codes.Code
	}{
		{"source and deps", start(src, deps, &agentrunproto.Context{Deps: true}), codes.OK},
		{"source only", start(src, "", &agentrunproto.Context{}), codes.OK},
		{"source and packages", withPkg(pkg, &agentrunproto.Context{Packages: true}), codes.OK},
		{"packages not declared", withPkg(pkg, &agentrunproto.Context{}), codes.InvalidArgument},
		{"packages declared, no key", withPkg("", &agentrunproto.Context{Packages: true}), codes.InvalidArgument},
		{"a source image as packages", withPkg(src, &agentrunproto.Context{Packages: true}), codes.InvalidArgument},
		{"keys, no context", start(src, "", nil), codes.InvalidArgument},
		{"context, no keys", start("", "", &agentrunproto.Context{}), codes.InvalidArgument},
		{"deps not declared", start(src, deps, &agentrunproto.Context{}), codes.InvalidArgument},
		{"deps declared, no key", start(src, "", &agentrunproto.Context{Deps: true}), codes.InvalidArgument},
		{"deps without source", start("", deps, &agentrunproto.Context{Deps: true}), codes.InvalidArgument},
		{"kinds swapped", start(deps, src, &agentrunproto.Context{Deps: true}), codes.InvalidArgument},
		{"another artifact", start("layer/app.ext4", "", &agentrunproto.Context{}), codes.InvalidArgument},
		{"another account", start(agentrunproto.ContextImageKey("other", agentrunproto.ContextImageSource, strings.Repeat("b", 64)), "", &agentrunproto.Context{}), codes.InvalidArgument},
	} {
		stream, err := cli.RunAgent(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		_ = stream.Send(tc.req)
		_ = stream.CloseSend()
		if _, err := collect(t, stream); status.Code(err) != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, err, tc.want)
		}
	}
	if len(fake.woke) != 3 || fake.woke[0].ContextSrcKey != src || fake.woke[0].ContextDepsKey != deps || fake.woke[1].ContextDepsKey != "" ||
		fake.woke[0].ContextPkgKey != "" || fake.woke[2].ContextPkgKey != pkg {
		t.Fatalf("wake %+v", fake.woke)
	}
}

// A setup and its image key travel together, without a snapshot.
func TestRunAgentAttachesTheSetupDrive(t *testing.T) {
	good := agentrunproto.SetupImageKey("acct", strings.Repeat("e", 64))
	digest := strings.Repeat("b", 64)
	start := func(key string, setup bool) *vmmdpb.RunAgentRequest {
		req := agentRunStart(t, "codex")
		body, err := json.Marshal(agentrunproto.Request{Version: agentrunproto.Version, RunID: "run-1", Command: []string{"codex"},
			TimeoutSec: 30, MaxLogBytes: 1024, MaxResultBytes: 1024, MaxOutputFiles: 1, MaxOutputBytes: 1024, Setup: setup,
			Checkout: &agentrunproto.Checkout{SHA256: digest, Bytes: 1, MaxExtractedBytes: 1, MaxEntries: 1}})
		if err != nil {
			t.Fatal(err)
		}
		req.GetStart().Run, req.GetStart().InputKey, req.GetStart().SetupKey = body, agentrunproto.InputImageKey("acct", digest), key
		return req
	}
	fromSnapshot := start(good, true)
	fromSnapshot.GetStart().Snapshot = &vmmdpb.AgentRunSnapshot{StorageKey: "m", VmstateStorageKey: "s", FcVersion: "1", MemBytes: 1}
	fake := &agentRunFake{fakeVMM: &fakeVMM{}}
	cli := newAgentRunServer(t, fake, true)
	for _, tc := range []struct {
		name string
		req  *vmmdpb.RunAgentRequest
		want codes.Code
	}{
		{"setup", start(good, true), codes.OK},
		{"no setup", start("", false), codes.OK},
		{"key, no setup", start(good, false), codes.InvalidArgument},
		{"setup, no key", start("", true), codes.InvalidArgument},
		{"another account", start(agentrunproto.SetupImageKey("other", strings.Repeat("e", 64)), true), codes.InvalidArgument},
		{"with a snapshot", fromSnapshot, codes.InvalidArgument},
	} {
		stream, err := cli.RunAgent(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		_ = stream.Send(tc.req)
		_ = stream.CloseSend()
		if _, err := collect(t, stream); status.Code(err) != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, err, tc.want)
		}
	}
	if len(fake.woke) != 2 || fake.woke[0].SetupKey != good || fake.woke[1].SetupKey != "" {
		t.Fatalf("wake %+v", fake.woke)
	}
}

func TestRunAgentRestoresASnapshot(t *testing.T) {
	fake := &agentRunFake{fakeVMM: &fakeVMM{}}
	cli := newAgentRunServer(t, fake, true)
	send := func(snap *vmmdpb.AgentRunSnapshot) codes.Code {
		req := agentRunStart(t, "codex")
		req.GetStart().Snapshot = snap
		stream, err := cli.RunAgent(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		_ = stream.Send(req)
		_ = stream.CloseSend()
		_, err = collect(t, stream)
		return status.Code(err)
	}
	full := &vmmdpb.AgentRunSnapshot{StorageKey: "snap/p/captures/c/v2/mem", VmstateStorageKey: "snap/p/captures/c/v2/vmstate", FcVersion: "1.7.0", MemBytes: 1 << 30}
	if code := send(full); code != codes.OK {
		t.Fatalf("restore: %v", code)
	}
	if code := send(&vmmdpb.AgentRunSnapshot{StorageKey: "snap/p/captures/c/v2/mem"}); code != codes.InvalidArgument {
		t.Fatalf("incomplete snapshot: %v", code)
	}
	if len(fake.woke) != 1 || fake.woke[0].Snapshot == nil || !fake.woke[0].Snapshot.Networkless || fake.woke[0].Snapshot.MemBytes != 1<<30 {
		t.Fatalf("wake %+v", fake.woke)
	}
}

// adr: 20261027090012 — the run spec's model-wait pause delay reaches vmmd's
// wake; 0 (an older schedd) leaves the run unpaused, and a negative or
// oversized delay is refused before a VM boots.
func TestRunAgentCarriesTheModelWaitPauseDelay(t *testing.T) {
	fake := &agentRunFake{fakeVMM: &fakeVMM{}}
	cli := newAgentRunServer(t, fake, true)
	send := func(ms int32) codes.Code {
		req := agentRunStart(t, "codex")
		req.GetStart().ModelWaitPauseAfterMs = ms
		stream, err := cli.RunAgent(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		_ = stream.Send(req)
		_ = stream.CloseSend()
		_, err = collect(t, stream)
		return status.Code(err)
	}
	for _, ms := range []int32{0, 2000} {
		if code := send(ms); code != codes.OK {
			t.Fatalf("delay %d ms: %v", ms, code)
		}
	}
	for _, ms := range []int32{-1, 60_001} {
		if code := send(ms); code != codes.InvalidArgument {
			t.Fatalf("delay %d ms: %v, want InvalidArgument", ms, code)
		}
	}
	if len(fake.woke) != 2 || fake.woke[0].ModelWaitPauseAfter != 0 || fake.woke[1].ModelWaitPauseAfter != 2*time.Second {
		t.Fatalf("wakes %+v", fake.woke)
	}
}

func TestCaptureAgentSnapshot(t *testing.T) {
	req := &vmmdpb.CaptureAgentSnapshotRequest{Instance: "agent-x", Plan: "pro", BaseKey: "base", LayerKey: "layer", VcpuCount: 1,
		MemSizeMib: 1024, CpuMillicores: 1000, Namespace: "agent-preset", CaptureId: "abc"}
	if _, err := newAgentRunServer(t, &agentRunFake{fakeVMM: &fakeVMM{}}, false).CaptureAgentSnapshot(context.Background(), req); status.Code(err) != codes.Unimplemented {
		t.Fatalf("switch off: %v", err)
	}
	fake := &agentRunFake{fakeVMM: &fakeVMM{}}
	resp, err := newAgentRunServer(t, fake, true).CaptureAgentSnapshot(context.Background(), req)
	if err != nil || resp.GetSnapshot().GetStorageKey() != "snap/agent-preset/captures/abc/v2/mem" || resp.GetSnapshot().GetFcVersion() != "1.7.0" {
		t.Fatalf("capture %+v %v", resp, err)
	}
	if len(fake.captures) != 1 || fake.captures[0].Wake.AccountID == "" || fake.captures[0].Wake.MemSizeMiB != 1024 {
		t.Fatalf("capture request %+v", fake.captures)
	}
}

// The run's usage frame precedes its result, and a failed run still sends it
// before the error ends the stream (ADR-20261027090011).
func TestRunAgentSendsUsageBeforeTheEnd(t *testing.T) {
	usage := &fcvm.AgentRunUsage{Method: 1, Samples: 9, ExpectedSamples: 10, MeasuredMillis: 10_000, PausedMillis: 4_000,
		PrivateMBMillis: 3_000_000, UnpausedPrivateMBMillis: 1_800_000, BillableMBMillis: 1_848_000, PeakPrivateMB: 410, ColdBoot: true}
	want := &vmmdpb.AgentRunUsage{Method: 1, Samples: 9, ExpectedSamples: 10, MeasuredMs: 10_000, PausedMs: 4_000,
		PrivateMbMs: 3_000_000, UnpausedPrivateMbMs: 1_800_000, BillableMbMs: 1_848_000, PeakPrivateMb: 410, ColdBoot: true}
	for _, tc := range []struct {
		name   string
		runErr error
	}{{name: "succeeded"}, {name: "exchange failed", runErr: errors.New("vsock closed")}} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &agentRunFake{fakeVMM: &fakeVMM{}, usage: usage, runErr: tc.runErr}
			stream, err := newAgentRunServer(t, fake, true).RunAgent(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if err := stream.Send(agentRunStart(t, "codex")); err != nil {
				t.Fatal(err)
			}
			_ = stream.CloseSend()
			events, err := collect(t, stream)
			if (tc.runErr != nil) != (err != nil) {
				t.Fatalf("stream ended with %v", err)
			}
			last := len(events) - 1
			if tc.runErr == nil {
				last--
				if events[len(events)-1].GetResult() == nil {
					t.Fatalf("the last frame is not the result: %v", events)
				}
			}
			if got := events[last].GetUsage(); !proto.Equal(got, want) {
				t.Fatalf("usage frame %v, want %v", got, want)
			}
		})
	}
}

// adr: 20261226200000 §6 — vmmd confirms the network it gave, and boots none
// for names or sealed secrets it cannot check.
func TestRunAgentGivesItsNetwork(t *testing.T) {
	fake := &agentRunFake{fakeVMM: &fakeVMM{}}
	cli := newAgentRunServer(t, fake, true)
	for name, tc := range map[string]struct {
		egress *vmmdpb.RunAgentEgress
		want   codes.Code
	}{
		"none":            {nil, codes.OK},
		"names":           {&vmmdpb.RunAgentEgress{Allow: []string{"api.example.com"}, CredentialsSealed: []byte("sealed"), CredentialSet: "set-1"}, codes.OK},
		"a database port": {&vmmdpb.RunAgentEgress{Allow: []string{"db.example.com:5432"}}, codes.OK},
		"secrets alone":   {&vmmdpb.RunAgentEgress{CredentialsSealed: []byte("sealed"), CredentialSet: "set-1"}, codes.OK},
		"empty":           {&vmmdpb.RunAgentEgress{}, codes.InvalidArgument},
		"an open range":   {&vmmdpb.RunAgentEgress{Allow: []string{"203.0.113.0/24"}}, codes.InvalidArgument},
		"a mail port":     {&vmmdpb.RunAgentEgress{Allow: []string{"mail.example.com:25"}}, codes.InvalidArgument},
		"an address":      {&vmmdpb.RunAgentEgress{Allow: []string{"10.0.0.1"}}, codes.InvalidArgument},
		"secrets, no set": {&vmmdpb.RunAgentEgress{Allow: []string{"api.example.com"}, CredentialsSealed: []byte("sealed")}, codes.InvalidArgument},
	} {
		fake.woke = nil
		stream, err := cli.RunAgent(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		req := agentRunStart(t, "codex")
		req.GetStart().Egress = tc.egress
		_ = stream.Send(req)
		_ = stream.CloseSend()
		events, err := collect(t, stream)
		if status.Code(err) != tc.want {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
			continue
		}
		if tc.want != codes.OK {
			if len(fake.woke) != 0 {
				t.Errorf("%s: booted %+v", name, fake.woke)
			}
			continue
		}
		if len(fake.woke) != 1 || (fake.woke[0].Egress != nil) != (tc.egress != nil) || events[0].GetBooted().GetEgress() != (tc.egress != nil) {
			t.Errorf("%s: wake %+v, booted %+v", name, fake.woke, events[0])
		}
	}
}
