// adr: 20261027090013

package vmmdgrpc_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/fcvm/activity"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/storagekey"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
	"github.com/onebox-faas/faas/pkg/wire"
)

// sandboxRunVMM boots sbx-vm for sbx-1 and freezes and thaws it in place.
type sandboxRunVMM struct {
	*sandboxVMM
	mu        sync.Mutex
	woken     []fcvm.SandboxWakeRequest
	destroyed []string
	frozen    bool
	thaws     int
	busy      bool
	// duringWake runs inside WakeSandbox.
	duringWake func(fcvm.SandboxWakeRequest)
	// wakeErr fails WakeSandbox.
	wakeErr error
	// holds and releases count HoldSandboxStart and its releases.
	holds, releases int
}

func (v *sandboxRunVMM) HoldSandboxStart(string) func() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.holds++
	var once sync.Once
	return func() {
		once.Do(func() {
			v.mu.Lock()
			defer v.mu.Unlock()
			v.releases++
		})
	}
}

func (v *sandboxRunVMM) heldStarts() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.holds - v.releases
}

func newSandboxRunVMM() *sandboxRunVMM {
	return &sandboxRunVMM{sandboxVMM: &sandboxVMM{fakeVMM: &fakeVMM{}}}
}

func (v *sandboxRunVMM) WakeSandbox(_ context.Context, req fcvm.SandboxWakeRequest) (*fcvm.Instance, error) {
	v.mu.Lock()
	v.woken = append(v.woken, req)
	during := v.duringWake
	v.mu.Unlock()
	// Outside the lock: a hook that waits lets other VMs of the fake go on.
	if during != nil {
		during(req)
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.wakeErr != nil {
		return nil, v.wakeErr
	}
	return &fcvm.Instance{SandboxID: req.SandboxID, ExecutionOnly: true, Method: fcvm.WakeColdBoot}, nil
}

func (v *sandboxRunVMM) Destroy(_ context.Context, instance string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.destroyed = append(v.destroyed, instance)
	return nil
}

func (v *sandboxRunVMM) Freeze(_ context.Context, _ string, _ fcvm.FreezeOptions) (fcvm.FreezeReport, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.busy {
		return fcvm.FreezeReport{}, fcvm.ErrInstanceBusy
	}
	v.frozen = true
	return fcvm.FreezeReport{}, nil
}

func (v *sandboxRunVMM) ThawWith(context.Context, string, fcvm.ThawOptions) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.frozen = false
	v.thaws++
	return nil
}

func (v *sandboxRunVMM) AwaitFrozen(context.Context, string) (bool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.frozen, nil
}

func (v *sandboxRunVMM) state() (woken int, destroyed []string, frozen bool, thaws int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.woken), append([]string(nil), v.destroyed...), v.frozen, v.thaws
}

func newSandboxRunClient(t *testing.T, vmm vmmdgrpc.VmmdAPI, enabled bool) vmmdpb.VmmdClient {
	t.Helper()
	return sandboxRunClientFor(t, vmmdgrpc.New(vmm, wire.NewOpsMetrics("vmmd_sandbox_run_test"), "1.0.0", nil).WithAgentRuns(enabled))
}

func sandboxRunClientFor(t *testing.T, s *vmmdgrpc.Server) vmmdpb.VmmdClient {
	t.Helper()
	srv := grpc.NewServer()
	s.Register(srv)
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

func sandboxRunStart() *vmmdpb.RunSandboxRequest {
	return &vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Start{Start: &vmmdpb.RunSandboxStart{
		Instance: "sbx-vm", SandboxId: "sbx-1", AccountId: "acct-1", Plan: "pro", BaseKey: "base/runner-agent-amd64.ext4",
		LayerKey: "base/sandbox-layer-v1-amd64.ext4", VcpuCount: 1, MemSizeMib: 1024, CpuMillicores: 1000, QuietPauseAfterMs: 2000,
	}}}
}

// bootSandbox opens a RunSandbox stream and reads its booted frame.
func bootSandbox(t *testing.T, cli vmmdpb.VmmdClient) vmmdpb.Vmmd_RunSandboxClient {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	stream, err := cli.RunSandbox(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(sandboxRunStart()); err != nil {
		t.Fatal(err)
	}
	ev, err := stream.Recv()
	if err != nil || ev.GetBooted() == nil {
		t.Fatalf("first event = %v, %v; want booted", ev, err)
	}
	return stream
}

// recvUntil reads events until want matches one.
func recvUntil(t *testing.T, stream vmmdpb.Vmmd_RunSandboxClient, want func(*vmmdpb.RunSandboxEvent) bool) *vmmdpb.RunSandboxEvent {
	t.Helper()
	for {
		ev, err := stream.Recv()
		if err != nil {
			t.Fatalf("recv: %v", err)
		}
		if want(ev) {
			return ev
		}
	}
}

func runSandboxCall(t *testing.T, cli vmmdpb.VmmdClient) {
	t.Helper()
	frames, err := sandboxCall(t, cli, sandboxStart(t, "sbx-1", sandboxproto.Request{Op: sandboxproto.OpExec, Argv: []string{"true"},
		TimeoutMillis: 1000, MaxOutputBytes: 1024}))
	if err != nil || len(frames) == 0 || frames[len(frames)-1].GetType() != sandboxproto.FrameResult {
		t.Fatalf("call = %v, %v", frames, err)
	}
}

func TestRunSandboxReportsCallsAndDestroysOnClose(t *testing.T) {
	vmm := newSandboxRunVMM()
	cli := newSandboxRunClient(t, vmm, true)
	stream := bootSandbox(t, cli)
	before := time.Now()
	runSandboxCall(t, cli)
	ev := recvUntil(t, stream, func(ev *vmmdpb.RunSandboxEvent) bool {
		return ev.GetActivity() != nil && ev.GetActivity().GetCallsInFlight() == 0 && ev.GetActivity().GetLastCallEndedUnixMs() > 0
	})
	if ended := time.UnixMilli(ev.GetActivity().GetLastCallEndedUnixMs()); ended.Before(before.Add(-time.Second)) {
		t.Fatalf("last call ended %v, before the call", ended)
	}
	if err := stream.Send(&vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Close{Close: &vmmdpb.RunSandboxClose{}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err == nil {
		t.Fatal("the stream outlived close")
	}
	if woken, destroyed, _, _ := vmm.state(); woken != 1 || len(destroyed) != 1 || destroyed[0] != "sbx-vm" {
		t.Fatalf("woken %d, destroyed %v", woken, destroyed)
	}
}

func TestRunSandboxFreezesAndACallThawsInPlace(t *testing.T) {
	vmm := newSandboxRunVMM()
	cli := newSandboxRunClient(t, vmm, true)
	stream := bootSandbox(t, cli)
	if err := stream.Send(&vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Freeze{Freeze: &vmmdpb.RunSandboxFreeze{}}}); err != nil {
		t.Fatal(err)
	}
	recvUntil(t, stream, func(ev *vmmdpb.RunSandboxEvent) bool { return ev.GetFrozen() != nil })
	runSandboxCall(t, cli)
	recvUntil(t, stream, func(ev *vmmdpb.RunSandboxEvent) bool { return ev.GetThawed() != nil })
	if _, _, frozen, thaws := vmm.state(); frozen || thaws != 1 {
		t.Fatalf("frozen %v after %d thaws", frozen, thaws)
	}
	vmm.mu.Lock()
	vmm.busy = true
	vmm.mu.Unlock()
	if err := stream.Send(&vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Freeze{Freeze: &vmmdpb.RunSandboxFreeze{}}}); err != nil {
		t.Fatal(err)
	}
	ev := recvUntil(t, stream, func(ev *vmmdpb.RunSandboxEvent) bool { return ev.GetFreezeRefused() != nil })
	if ev.GetFreezeRefused().GetReason() != "busy" {
		t.Fatalf("refusal = %q, want busy", ev.GetFreezeRefused().GetReason())
	}
	// Ending the stream destroys the VM, as close does.
	_ = stream.CloseSend()
	if _, err := stream.Recv(); err == nil {
		t.Fatal("the stream outlived its caller")
	}
	if _, destroyed, _, _ := vmm.state(); len(destroyed) != 1 {
		t.Fatalf("destroyed %v after the caller left", destroyed)
	}
}

func TestRunSandboxRefusals(t *testing.T) {
	for _, tc := range []struct {
		name    string
		enabled bool
		start   *vmmdpb.RunSandboxRequest
		want    codes.Code
	}{
		{"agent runs off", false, sandboxRunStart(), codes.Unimplemented},
		{"no start", true, &vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Close{Close: &vmmdpb.RunSandboxClose{}}}, codes.InvalidArgument},
		{"no sandbox", true, func() *vmmdpb.RunSandboxRequest {
			r := sandboxRunStart()
			r.GetStart().SandboxId = ""
			return r
		}(), codes.InvalidArgument},
		{"browser with an image", true, func() *vmmdpb.RunSandboxRequest {
			r := sandboxRunStart()
			r.GetStart().Browser, r.GetStart().ImageKey = true, "jobs/11111111-1111-1111-1111-111111111111.ext4"
			return r
		}(), codes.InvalidArgument},
		{"unknown network", true, func() *vmmdpb.RunSandboxRequest {
			r := sandboxRunStart()
			r.GetStart().NetworkMode = "open"
			return r
		}(), codes.InvalidArgument},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vmm := newSandboxRunVMM()
			stream, err := newSandboxRunClient(t, vmm, tc.enabled).RunSandbox(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			// A server that refuses before reading ends the stream; Send then
			// reports io.EOF and the refusal arrives on Recv.
			if err := stream.Send(tc.start); err != nil && !errors.Is(err, io.EOF) {
				t.Fatal(err)
			}
			if _, err := stream.Recv(); status.Code(err) != tc.want {
				t.Fatalf("err = %v, want %s", err, tc.want)
			}
			if woken, _, _, _ := vmm.state(); woken != 0 {
				t.Fatal("a refused start booted a VM")
			}
		})
	}
}

// A seller-image session reaches the wake with its image key; any other
// artifact named as the image is refused before a VM exists.
func TestRunSandboxTakesOnlyJobImages(t *testing.T) {
	for key, ok := range map[string]bool{
		"jobs/0b6f5c6e-3b0a-4f43-9a55-2f6c1b9d7e10.ext4":                  true,
		"jobs/shared-0b6f5c6e-3b0a-4f43-9a55-2f6c1b9d7e10.ext4":           true,
		"jobs/shared-other.ext4":                                          false,
		"apps/sbt-0123456789ab/0b6f5c6e-3b0a-4f43-9a55-2f6c1b9d7e10.ext4": true,
		"apps/acme/0b6f5c6e-3b0a-4f43-9a55-2f6c1b9d7e10.ext4":             false,
		"base/runner-agent-amd64.ext4":                                    false,
	} {
		vmm := newSandboxRunVMM()
		cli := newSandboxRunClient(t, vmm, true)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		stream, err := cli.RunSandbox(ctx)
		if err != nil {
			t.Fatal(err)
		}
		start := sandboxRunStart()
		start.GetStart().ImageKey = key
		if err := stream.Send(start); err != nil {
			t.Fatal(err)
		}
		ev, err := stream.Recv()
		switch {
		case ok && (err != nil || ev.GetBooted() == nil):
			t.Errorf("%s: first event = %v, %v; want booted", key, ev, err)
		case !ok && status.Code(err) != codes.InvalidArgument:
			t.Errorf("%s: err = %v, want InvalidArgument", key, err)
		}
		vmm.mu.Lock()
		woken := append([]fcvm.SandboxWakeRequest(nil), vmm.woken...)
		vmm.mu.Unlock()
		if ok && (len(woken) != 1 || woken[0].ImageKey != key) || !ok && len(woken) != 0 {
			t.Errorf("%s: woken %+v", key, woken)
		}
		cancel()
	}
}

// TestRunSandboxWakeIsActivity: the boot and the desktop's or browser's
// start commands are in flight while WakeSandbox runs, so quiet pause
// cannot freeze a session that is still starting; it is idle once booted.
func TestRunSandboxWakeIsActivity(t *testing.T) {
	tracker := activity.New(nil)
	vmm := newSandboxRunVMM()
	inflight := int64(-1)
	vmm.duringWake = func(req fcvm.SandboxWakeRequest) { inflight, _, _ = tracker.Quiet(req.Instance) }
	cli := sandboxRunClientFor(t, vmmdgrpc.NewWithCPUAndNetAndActivity(vmm, wire.NewOpsMetrics("vmmd_sandbox_wake_activity_test"), "1.0.0", nil,
		nil, nil, tracker).WithAgentRuns(true))
	bootSandbox(t, cli)
	if inflight != 1 {
		t.Fatalf("in flight during the wake = %d, want 1", inflight)
	}
	if after, _, _ := tracker.Quiet("sbx-vm"); after != 0 {
		t.Fatalf("in flight once booted = %d, want 0", after)
	}
}

// TestRunSandboxForgetsActivity: the tracker entry the wake makes goes with
// the VM, whether the session ends or its wake fails, so vmmd's activity map
// does not grow with every sandbox session it has run.
func TestRunSandboxForgetsActivity(t *testing.T) {
	for _, wakeErr := range []error{nil, errors.New("boot failed")} {
		tracker := activity.New(nil)
		vmm := newSandboxRunVMM()
		vmm.wakeErr = wakeErr
		cli := sandboxRunClientFor(t, vmmdgrpc.NewWithCPUAndNetAndActivity(vmm, wire.NewOpsMetrics("vmmd_sandbox_forget_activity_test"), "1.0.0", nil,
			nil, nil, tracker).WithAgentRuns(true))
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		stream, err := cli.RunSandbox(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := stream.Send(sandboxRunStart()); err != nil {
			t.Fatal(err)
		}
		if wakeErr == nil {
			if ev, err := stream.Recv(); err != nil || ev.GetBooted() == nil {
				t.Fatalf("first event = %v, %v; want booted", ev, err)
			}
			if err := stream.CloseSend(); err != nil {
				t.Fatal(err)
			}
		}
		for {
			if _, err := stream.Recv(); err != nil {
				break
			}
		}
		if n := tracker.Size(); n != 0 {
			t.Errorf("wake error %v: %d activity entries left after the session, want 0", wakeErr, n)
		}
		cancel()
	}
}

// TestRunSandboxOldSessionKeepsTheNewOnesActivity: an instance name is the
// sandbox's, so a resumed session reuses it. An old VM's cleanup that ends
// while the new VM is still starting leaves the new one's boot in flight,
// or quiet pause would freeze it mid-start (ADR-20261124075005 amendment 11).
func TestRunSandboxOldSessionKeepsTheNewOnesActivity(t *testing.T) {
	tracker := activity.New(nil)
	vmm := newSandboxRunVMM()
	cli := sandboxRunClientFor(t, vmmdgrpc.NewWithCPUAndNetAndActivity(vmm, wire.NewOpsMetrics("vmmd_sandbox_owner_activity_test"), "1.0.0", nil,
		nil, nil, tracker).WithAgentRuns(true))
	old := bootSandbox(t, cli)

	waking, release := make(chan struct{}), make(chan struct{})
	vmm.mu.Lock()
	vmm.duringWake = func(fcvm.SandboxWakeRequest) { close(waking); <-release }
	vmm.mu.Unlock()
	booted := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		stream, err := cli.RunSandbox(ctx)
		if err == nil {
			err = stream.Send(sandboxRunStart())
		}
		if err == nil {
			var ev *vmmdpb.RunSandboxEvent
			if ev, err = stream.Recv(); err == nil && ev.GetBooted() == nil {
				err = fmt.Errorf("first event %v, want booted", ev)
			}
		}
		booted <- err
	}()
	<-waking
	if err := old.CloseSend(); err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := old.Recv(); err != nil {
			break
		}
	}
	inflight, _, _ := tracker.Quiet("sbx-vm")
	close(release)
	if err := <-booted; err != nil {
		t.Fatal(err)
	}
	if inflight != 1 {
		t.Fatalf("the new VM's boot in flight after the old session ended = %d, want 1", inflight)
	}
}

// A template's commands reach the wake with its image, and the desktop
// base's without one (ADR-20261124075005 amendment 2); commands without an
// image on another base, or a ready command without a timeout, are refused.
func TestRunSandboxRelaysTemplateCommands(t *testing.T) {
	const image = "apps/sbt-0123456789ab/0b6f5c6e-3b0a-4f43-9a55-2f6c1b9d7e10.ext4"
	desktop := storagekey.BaseForArch(storagekey.SandboxDesktopBaseRuntime, "amd64")
	for _, tc := range []struct {
		name                      string
		base, image, start, ready string
		timeoutMs                 int64
		ok                        bool
	}{
		{"commands", "", image, "serve", "probe", 60_000, true},
		{"desktop base", desktop, "", "serve", "probe", 60_000, true},
		{"no image", "", "", "serve", "", 0, false},
		{"another base", storagekey.BaseForArch(storagekey.SandboxUbuntuBaseRuntime, "amd64"), "", "serve", "probe", 60_000, false},
		{"ready without a timeout", "", image, "", "probe", 0, false},
		{"timeout past the limit", "", image, "", "probe", 601_000, false},
	} {
		vmm := newSandboxRunVMM()
		cli := newSandboxRunClient(t, vmm, true)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		stream, err := cli.RunSandbox(ctx)
		if err != nil {
			t.Fatal(err)
		}
		start := sandboxRunStart()
		s := start.GetStart()
		s.ImageKey, s.StartCmd, s.ReadyCmd, s.ReadyTimeoutMs = tc.image, tc.start, tc.ready, tc.timeoutMs
		if tc.base != "" {
			s.BaseKey = tc.base
		}
		if err := stream.Send(start); err != nil {
			t.Fatal(err)
		}
		_, err = stream.Recv()
		vmm.mu.Lock()
		woken := append([]fcvm.SandboxWakeRequest(nil), vmm.woken...)
		vmm.mu.Unlock()
		switch {
		case tc.ok && (err != nil || len(woken) != 1 || woken[0].StartCmd != "serve" || woken[0].ReadyCmd != "probe" || woken[0].ReadyTimeout != time.Minute):
			t.Errorf("%s: err %v, woken %+v", tc.name, err, woken)
		case !tc.ok && (status.Code(err) != codes.InvalidArgument || len(woken) != 0):
			t.Errorf("%s: err %v, woken %d", tc.name, err, len(woken))
		}
		cancel()
	}
}

// sandboxUsageVMM measures its session VM with a meter whose record grows
// on every read.
type sandboxUsageVMM struct {
	*sandboxRunVMM
	meter *fakeSandboxMeter
}

type fakeSandboxMeter struct {
	mu      sync.Mutex
	reads   int64
	stopped bool
}

func (f *fakeSandboxMeter) Snapshot() fcvm.AgentRunUsage {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	return fcvm.AgentRunUsage{Method: 1, Samples: int(f.reads), ExpectedSamples: int(f.reads), MeasuredMillis: f.reads * 1000,
		PausedMillis: 500, FrozenMillis: 200, BillableMBMillis: f.reads * 264_000}
}

func (f *fakeSandboxMeter) Stop() fcvm.AgentRunUsage {
	u := f.Snapshot()
	f.mu.Lock()
	f.stopped = true
	f.mu.Unlock()
	return u
}

func (v *sandboxUsageVMM) MeterSandbox(instance string) fcvm.SandboxUsageMeter {
	if instance != "sbx-vm" {
		return nil
	}
	return v.meter
}

// adr: 20261027090013 step 11 — vmmd reports a session VM's cumulative usage
// while it runs, and a final record before the stream ends on close.
func TestRunSandboxReportsUsage(t *testing.T) {
	vmm := &sandboxUsageVMM{sandboxRunVMM: newSandboxRunVMM(), meter: &fakeSandboxMeter{}}
	srv := grpc.NewServer()
	vmmdgrpc.New(vmm, wire.NewOpsMetrics("vmmd_sandbox_usage_test"), "1.0.0", nil).WithAgentRuns(true).
		WithSandboxUsageEvery(20 * time.Millisecond).Register(srv)
	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(func() { srv.Stop(); _ = lis.Close() })
	conn, err := grpc.NewClient("passthrough://bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	stream := bootSandbox(t, vmmdpb.NewVmmdClient(conn))
	first := recvUntil(t, stream, func(ev *vmmdpb.RunSandboxEvent) bool { return ev.GetUsage() != nil }).GetUsage()
	second := recvUntil(t, stream, func(ev *vmmdpb.RunSandboxEvent) bool { return ev.GetUsage() != nil }).GetUsage()
	if first.GetFinal() || second.GetMeasuredMs() <= first.GetMeasuredMs() || second.GetFrozenMs() != 200 || second.GetPausedMs() != 500 {
		t.Fatalf("periodic usage = %v then %v", first, second)
	}
	if err := stream.Send(&vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Close{Close: &vmmdpb.RunSandboxClose{}}}); err != nil {
		t.Fatal(err)
	}
	last := recvUntil(t, stream, func(ev *vmmdpb.RunSandboxEvent) bool { return ev.GetUsage().GetFinal() }).GetUsage()
	if last.GetMeasuredMs() <= second.GetMeasuredMs() {
		t.Fatalf("final usage %v is older than %v", last, second)
	}
	if _, err := stream.Recv(); err == nil {
		t.Fatal("the stream outlived the final usage")
	}
	vmm.meter.mu.Lock()
	stopped := vmm.meter.stopped
	vmm.meter.mu.Unlock()
	if !stopped {
		t.Fatal("the meter was not stopped")
	}
	if _, destroyed, _, _ := vmm.state(); len(destroyed) != 1 {
		t.Fatalf("destroyed %v", destroyed)
	}
}

func (v *sandboxRunVMM) CaptureSandboxSnapshot(_ context.Context, c fcvm.SandboxCapture) (*fcvm.Snapshot, fcvm.SnapshotInfo, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.woken = append(v.woken, c.Wake)
	key := "snap/" + c.Namespace + "/captures/" + c.CaptureID + "/v2/mem"
	return &fcvm.Snapshot{StorageKey: key, VMStateStorageKey: "snap/" + c.Namespace + "/captures/" + c.CaptureID + "/v2/vmstate",
		FCVersion: "1.7.0", MemBytes: 1 << 30}, fcvm.SnapshotInfo{VMStateBytes: 7}, nil
}

func (v *sandboxRunVMM) lastWake() fcvm.SandboxWakeRequest {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.woken[len(v.woken)-1]
}

// adr: 20261027090013 §12 — a session restores only a sandbox capture of
// its own kind (a template's only for its account), with the network the
// snapshot was taken with; a capture names its kind's namespace.
func TestRunSandboxWarmSnapshots(t *testing.T) {
	snap := func(namespace string) *vmmdpb.AgentRunSnapshot {
		return &vmmdpb.AgentRunSnapshot{StorageKey: "snap/" + namespace + "/captures/abc/v2/mem",
			VmstateStorageKey: "snap/" + namespace + "/captures/abc/v2/vmstate", FcVersion: "1.7.0", MemBytes: 1 << 30}
	}
	const image = "apps/sbt-0123456789ab/11111111-1111-4111-8111-111111111111.ext4"
	for _, tc := range []struct {
		name  string
		image string
		snap  *vmmdpb.AgentRunSnapshot
		ok    bool
	}{
		{"a preset session restores the preset snapshot", "", snap("sandbox-preset"), true},
		{"a template session restores its account's", image, snap("sandbox-template-acct-1"), true},
		{"not another account's", image, snap("sandbox-template-acct-2"), false},
		{"not a preset snapshot for a template", image, snap("sandbox-preset"), false},
		{"not an app's snapshot", "", snap("app-1"), false},
		{"not with a mismatched state key", "", &vmmdpb.AgentRunSnapshot{StorageKey: "snap/sandbox-preset/captures/abc/v2/mem",
			VmstateStorageKey: "snap/other/vmstate", FcVersion: "1.7.0", MemBytes: 1}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vmm := newSandboxRunVMM()
			stream, err := newSandboxRunClient(t, vmm, true).RunSandbox(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			start := sandboxRunStart()
			start.GetStart().ImageKey, start.GetStart().Snapshot, start.GetStart().NetworkMode = tc.image, tc.snap, "registries"
			if err := stream.Send(start); err != nil {
				t.Fatal(err)
			}
			ev, err := stream.Recv()
			if !tc.ok {
				if status.Code(err) != codes.InvalidArgument {
					t.Fatalf("err = %v, want InvalidArgument", err)
				}
				return
			}
			if err != nil || ev.GetBooted() == nil {
				t.Fatalf("first event %v, %v", ev, err)
			}
			if w := vmm.lastWake(); w.Snapshot == nil || w.Snapshot.StorageKey != tc.snap.GetStorageKey() || w.Snapshot.Networkless {
				t.Fatalf("wake snapshot %+v", w.Snapshot)
			}
		})
	}

	vmm := newSandboxRunVMM()
	cli := newSandboxRunClient(t, vmm, true)
	req := &vmmdpb.CaptureSandboxSnapshotRequest{Instance: "sbx-capture", AccountId: "acct-1", Plan: "pro", BaseKey: "base/runner-agent-amd64.ext4",
		LayerKey: "base/sandbox-layer-v1-amd64.ext4", ImageKey: image, VcpuCount: 1, MemSizeMib: 1024, CpuMillicores: 1000,
		NetworkMode: "none", Namespace: "sandbox-template-acct-1", CaptureId: "abc"}
	resp, err := cli.CaptureSandboxSnapshot(context.Background(), req)
	if err != nil || resp.GetSnapshot().GetStorageKey() != "snap/sandbox-template-acct-1/captures/abc/v2/mem" || resp.GetVmstateBytes() != 7 {
		t.Fatalf("capture = %v, %v", resp, err)
	}
	if w := vmm.lastWake(); w.ImageKey != image || w.StartCmd != "" || w.Snapshot != nil || w.QuietPauseAfter != 0 {
		t.Fatalf("capture wake %+v", w)
	}
	if vmm.lastWake().Docker {
		t.Fatal("a capture without docker woke with it")
	}
	req.Docker = true
	if _, err := cli.CaptureSandboxSnapshot(context.Background(), req); err != nil || !vmm.lastWake().Docker {
		t.Fatalf("a docker capture = %v, wake %+v", err, vmm.lastWake())
	}
	req.Namespace = "sandbox-preset"
	if _, err := cli.CaptureSandboxSnapshot(context.Background(), req); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a template capture into the preset namespace: %v", err)
	}
}

// vmmd boots a web-mode session with its network (ADR-20261112121456 §2).
func TestRunSandboxPassesTheWebNetworkMode(t *testing.T) {
	vmm := newSandboxRunVMM()
	cli := newSandboxRunClient(t, vmm, true)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	stream, err := cli.RunSandbox(ctx)
	if err != nil {
		t.Fatal(err)
	}
	start := sandboxRunStart()
	start.GetStart().NetworkMode, start.GetStart().Browser = api.SandboxNetworkWeb, true
	if err := stream.Send(start); err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatalf("a web-mode start was refused: %v", err)
	}
	vmm.mu.Lock()
	defer vmm.mu.Unlock()
	if len(vmm.woken) != 1 || vmm.woken[0].Network != api.SandboxNetworkWeb || !vmm.woken[0].Browser {
		t.Fatalf("woken %+v; want one web-mode browser wake", vmm.woken)
	}
}

// TestRunSandboxHoldsStartUntilBooted: the sandbox slice's startup CPU weight
// covers the wake and the setup after it, and ends before the session is
// booted, or when its wake fails (ADR-20261205174347 amendment 2).
func TestRunSandboxHoldsStartUntilBooted(t *testing.T) {
	for _, wakeErr := range []error{nil, errors.New("boot failed")} {
		vmm := newSandboxRunVMM()
		vmm.wakeErr = wakeErr
		held := -1
		vmm.duringWake = func(fcvm.SandboxWakeRequest) { held = vmm.heldStarts() }
		cli := sandboxRunClientFor(t, vmmdgrpc.NewWithCPUAndNetAndActivity(vmm, wire.NewOpsMetrics("vmmd_sandbox_start_hold_test"), "1.0.0", nil,
			nil, nil, activity.New(nil)).WithAgentRuns(true))
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		stream, err := cli.RunSandbox(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := stream.Send(sandboxRunStart()); err != nil {
			t.Fatal(err)
		}
		ev, err := stream.Recv()
		if wakeErr == nil && (err != nil || ev.GetBooted() == nil) {
			t.Fatalf("first event = %v, %v; want booted", ev, err)
		}
		if wakeErr != nil {
			for err == nil {
				_, err = stream.Recv()
			}
		}
		if held != 1 {
			t.Errorf("wake error %v: starts held during the wake = %d, want 1", wakeErr, held)
		}
		if n := vmm.heldStarts(); n != 0 {
			t.Errorf("wake error %v: starts still held once booted or failed = %d, want 0", wakeErr, n)
		}
		cancel()
	}
}
