// vmmclient_test.go — exercises the typed vmmd wrapper end-to-end against the
// real pkg/vmmdgrpc.Server over bufconn, mirroring pkg/vmmdgrpc/bufconn_test.go.
// A fake VmmdAPI stands in for firecracker so the wire path (proto round-trip +
// error re-lifting) is fully covered without KVM.
// adr: 043 — the typed vmmd wrapper carries the app-log follow mode.

package sched_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apptaskproto"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/fcvm/logbuf"
	"github.com/onebox-faas/faas/pkg/netns"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
	"github.com/onebox-faas/faas/pkg/wire"
	"github.com/onebox-faas/faas/pkg/workloadidentity"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

// fakeVMM is the server-side VmmdAPI (pkg/vmmdgrpc.VmmdAPI). It mirrors the
// resource shape of pkg/fcvm.Manager so the handlers take no test-only branch.
type fakeVMM struct {
	wakeFn             func(ctx context.Context, req fcvm.WakeRequest) (*fcvm.Instance, error)
	wakeExecutionFn    func(ctx context.Context, req fcvm.ExecutionWakeRequest) (*fcvm.Instance, error)
	fallbackReason     string
	parkFn             func(ctx context.Context, instance string, spec fcvm.SnapshotSpec) (fcvm.SnapshotInfo, error)
	warmFn             func(ctx context.Context, instance string, spec fcvm.SnapshotSpec) (fcvm.SnapshotInfo, error)
	destFn             func(ctx context.Context, instance string) error
	appTaskWake        fcvm.AppTaskWakeRequest
	appTaskExecute     apptaskproto.Request
	appTaskStreamCalls int
	egressPortsCalls   [][]uint16
}

// UpdateEgressPorts (ADR-361) records the live extra-port updates vmmd
// receives through UpdateEgressAllowlist.
func (f *fakeVMM) UpdateEgressPorts(_ context.Context, _ string, extra []uint16) error {
	f.egressPortsCalls = append(f.egressPortsCalls, append([]uint16(nil), extra...))
	return nil
}

func (f *fakeVMM) Wake(ctx context.Context, req fcvm.WakeRequest) (*fcvm.Instance, error) {
	if f.wakeFn != nil {
		return f.wakeFn(ctx, req)
	}
	return &fcvm.Instance{
		Lease: fcvm.Lease{
			Instance: req.Instance,
			UID:      20001,
			GID:      20001,
			HostIP:   netip.MustParseAddr("10.100.0.2"),
			Netns:    "fc-" + req.Instance,
			VethHost: "vh1",
			VethPeer: "vp1",
		},
		Net: netns.Config{
			Netns:    "fc-" + req.Instance,
			VethHost: "vh1",
			VethPeer: "vp1",
		},
		Method:                fcvm.WakeColdBoot,
		RestoreFallbackReason: f.fallbackReason,
	}, nil
}

func (f *fakeVMM) WakeExecution(ctx context.Context, req fcvm.ExecutionWakeRequest) (*fcvm.Instance, error) {
	if f.wakeExecutionFn != nil {
		return f.wakeExecutionFn(ctx, req)
	}
	return &fcvm.Instance{Lease: fcvm.Lease{Instance: req.Instance, UID: 21001, Networkless: true}, Method: fcvm.WakeColdBoot}, nil
}

func (f *fakeVMM) Park(ctx context.Context, instance string, spec fcvm.SnapshotSpec) (fcvm.SnapshotInfo, error) {
	if f.parkFn != nil {
		return f.parkFn(ctx, instance, spec)
	}
	return fcvm.SnapshotInfo{MemBytes: 130 * 1024 * 1024, VMStateBytes: 4096}, nil
}

// WarmSnapshot (issue #470 / PR #470-FU-A) is the vmmclient
// test's no-op seam — the vmmclient_test fake implements
// vmmdgrpc.VmmdAPI for the bufconn round-trip wire test, not
// the engine's captureWarmSnapshotLocked path (which lives in
// engine_test). The fake's Park handles the legacy PauseAndSnapshot
// RPC; WarmSnapshot does the same for the new RPC.
func (f *fakeVMM) WarmSnapshot(ctx context.Context, instance string, spec fcvm.SnapshotSpec) (fcvm.SnapshotInfo, error) {
	if f.warmFn != nil {
		return f.warmFn(ctx, instance, spec)
	}
	return fcvm.SnapshotInfo{MemBytes: 130 * 1024 * 1024, VMStateBytes: 4096}, nil
}

func (f *fakeVMM) Destroy(ctx context.Context, instance string) error {
	if f.destFn != nil {
		return f.destFn(ctx, instance)
	}
	return nil
}

func (f *fakeVMM) WakeAppTask(ctx context.Context, request fcvm.AppTaskWakeRequest) (*fcvm.Instance, error) {
	f.appTaskWake = request
	inst, err := f.Wake(ctx, request.WakeRequest)
	if inst != nil {
		inst.AppTaskOnly = true
	}
	return inst, err
}

func (f *fakeVMM) ExecuteAppTask(_ context.Context, _ string, request apptaskproto.Request) (apptaskproto.Result, error) {
	f.appTaskExecute = request
	exit := 0
	return apptaskproto.Result{Status: apptaskproto.StatusSucceeded, ExitCode: &exit, Stdout: []byte("done\n")}, nil
}

func (f *fakeVMM) ExecuteAppTaskWithOutput(ctx context.Context, _ string, request apptaskproto.Request, receive apptaskproto.OutputReceiver) (apptaskproto.Result, error) {
	f.appTaskExecute = request
	f.appTaskStreamCalls++
	if err := receive(ctx, "stdout", []byte("live\n")); err != nil {
		return apptaskproto.Result{}, err
	}
	exit := 0
	return apptaskproto.Result{Status: apptaskproto.StatusSucceeded, ExitCode: &exit, Stdout: []byte("live\n")}, nil
}

// StopInstance (M-2 / ADR-138 §Decision 1) is the graceful
// signal-then-grace-then-SIGKILL stop sequence. Test fakes
// default to no-op + nil — the engine's per-mode dispatch lives
// in pkg/sched/engine_stop_pgtest_test.go (commit 6).
func (f *fakeVMM) StopInstance(_ context.Context, _ string, _, _ int32) (*sched.StopInstanceOutcome, error) {
	return nil, nil
}

func (f *fakeVMM) DestroyWithExport(ctx context.Context, instance, exportDir string) (int, error) {
	// Schedd doesn't use the export path; treat as Destroy-equivalent.
	if f.destFn != nil {
		if err := f.destFn(ctx, instance); err != nil {
			return 0, err
		}
	}
	return 0, nil
}

// SignalAndKill (M-2 / ADR-138 §Decision 1) is the graceful
// stop sequence. Test fakes default to no-op + (false, 0, nil)
// — the bufconn wire round-trip test asserts the gRPC envelope
// shape and lift behaviour, not the inner teardown. Behavioural
// coverage lives in pkg/fcvm/vmm_signal_kill_test.go (portable).
func (f *fakeVMM) SignalAndKill(_ context.Context, _ string, _ int32, _ int32) (bool, int32, error) {
	return false, 0, nil
}

func (f *fakeVMM) ExportDirFor(instance string) string { return "" }

func (f *fakeVMM) LiveCount() int   { return 0 }
func (f *fakeVMM) LeasedCount() int { return 0 }

// NetnsFor is the issue #98 / ADR-028 bridge to vmmd's
// ForwardHTTP handler. The sched test rig never invokes
// ForwardHTTP, so we return the not-live (false) default — any
// test that needs the bridge will wire netnsFn itself.
func (f *fakeVMM) NetnsFor(instance string) (string, bool) { return "", false }

// UpdateEgressAllowlist (tier-2 PR-B) — the sched test rig
// doesn't drive the in-place patch path; the egress_drift
// subscriber tests in pkg/sched/egress_drift_test.go use a
// separate seam (RoutedVMM.UpdateEgressAllowlist). Returns nil
// here so the vmmdgrpc.VmmdAPI contract is satisfied.
func (f *fakeVMM) UpdateEgressAllowlist(ctx context.Context, appID string, allowlist []netip.Prefix) error {
	return nil
}

// UpdateStaticEgressIP (ADR-119) is the no-op test fake.
// The drift subscriber tests in pkg/sched/egress_drift_test.go
// use the RoutedVMM seam, not the gRPC client seam.
func (f *fakeVMM) UpdateStaticEgressIP(ctx context.Context, accountID, appID string, ip string) error {
	return nil
}

// Logs (issue #254 / Move 4) — the sched test rig doesn't drive
// the per-instance log stream; the Move 4 handler tests live in
// pkg/scheddgrpc and inject a real pkg/vmmdgrpc Server over
// bufconn. Returns a closed sched.LogStream so the caller's Recv
// sees EOF immediately (the right no-op for tests that don't care
// about log content). PR-B adds the sinceWrittenAt time lower-bound;
// the fake ignores it.
func (f *fakeVMM) Logs(_ context.Context, _ string, _ int64, _ time.Time, _ bool) (sched.LogStream, error) {
	return nil, io.EOF
}

// InstancePID (M8 §11) — the sched test rig never drives the
// SeccompStatus path; cmd/e2e/sec11_seccomp_e2e_test.go dials
// vmmd directly. Returns (0, false) so any test that accidentally
// hits the codepath fails fast with NotFound instead of getting
// a phantom PID.
func (f *fakeVMM) InstancePID(instance string) (int, bool) { return 0, false }

// LogRing (issue #254 / Move 4) — the sched test rig never drives
// the per-instance log stream directly; the vmmdgrpc logs_test.go
// covers the handler. Returns nil so the VmmdAPI contract is
// satisfied; any call from the sched-side path that hits this
// will surface as a NotFound from vmmd's handler.
func (f *fakeVMM) LogRing(_ string) *logbuf.Ring { return nil }

// MountParentExt4 (ADR-053) — the sched test rig never drives
// the parent-mount staging path; imaged owns those gRPC calls.
// Returns "" + nil so the VmmdAPI contract is satisfied and any
// accidental invocation would surface as imaged's
// "empty mountpoint" check rather than a NotFound from vmmd.
func (f *fakeVMM) MountParentExt4(_ context.Context, _ string) (string, error) {
	return "", nil
}

// MaterializeParentExt4 is owned by imaged's staging path; sched never calls
// it, but the server-side API must remain complete for the bufconn harness.
func (f *fakeVMM) MaterializeParentExt4(_ context.Context, _, _ string) error {
	return nil
}

// UmountParentExt4 (ADR-053) — sched doesn't drive the parent
// umount path. Returns nil; imaged's defer-on-error pattern is
// idempotent on this no-op success.
func (f *fakeVMM) UmountParentExt4(_ context.Context, _ string) error {
	return nil
}

// MountOverlayParent (ADR-075 / DEPLOY-1) — sched never issues
// the overlay mount; imaged is the only caller of the gRPC.
// Returns nil so the vmmdgrpc.VmmdAPI contract is satisfied;
// any accidental sched-side call surfaces as a no-op success
// in the bufconn test rig and an empty-mountpoint error on the
// box.
func (f *fakeVMM) MountOverlayParent(_ context.Context, _, _, _, _ string) error {
	return nil
}

// UmountOverlayParent (ADR-075 / DEPLOY-1) — sched never issues
// the overlay umount; imaged is the only caller. Returns nil;
// the vmmd-side handler is idempotent on unknown mountpoints.
func (f *fakeVMM) UmountOverlayParent(_ context.Context, _ string) error {
	return nil
}

// MarkInstanceFrameworkReady (issue #470 / PR #470-FU-B) — the
// sched-side fakeVMM doesn't drive the warm-capture path; the
// framework-ready receipt is owned by cmd/vmmd's DGRAM host recv
// loop. Returns (true, "", "", nil) so any test that looks up a
// non-existent instance still sees the receipt-accepted shape.
func (f *fakeVMM) MarkInstanceFrameworkReady(_ context.Context, _ string, _ int64) (bool, string, string, error) {
	return true, "", "", nil
}

// newClient stands up a vmmdgrpc.Server on bufconn and returns a sched.VMMClient
// dialed to it.
func newClient(t *testing.T, fake vmmdgrpc.VmmdAPI) *sched.VMMClient {
	return newClientWithSigner(t, fake, nil)
}

func newClientWithSigner(t *testing.T, fake vmmdgrpc.VmmdAPI, signer *workloadidentity.Signer) *sched.VMMClient {
	t.Helper()
	srv := grpc.NewServer()
	server := vmmdgrpc.New(fake, wire.NewOpsMetrics("sched_test"), "1.10.0", nil)
	if signer != nil {
		server.WithExecutionIdentitySigner(signer)
	}
	server.Register(srv)

	lis := bufconn.Listen(1024 * 1024)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(func() { srv.Stop(); _ = lis.Close() })

	conn, err := grpc.NewClient("passthrough://bufnet",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
	)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	c := sched.NewVMMClient(conn)
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestVMMClient_CreateColdBoot(t *testing.T) {
	c := newClient(t, &fakeVMM{fallbackReason: fcvm.WakeReasonAfterRestoreFailed})
	out, err := c.CreateColdBoot(context.Background(), "i-1", sched.AppSpec{
		BaseKey: "/srv/fc/base", LayerKey: "/srv/fc/layer", VCPUCount: 2, MemSizeMiB: 256,
	})
	if err != nil {
		t.Fatalf("CreateColdBoot: %v", err)
	}
	if out.HostIP != "10.100.0.2" {
		t.Errorf("host_ip = %q, want 10.100.0.2", out.HostIP)
	}
	if out.Netns != "fc-i-1" {
		t.Errorf("netns = %q, want fc-i-1", out.Netns)
	}
	if out.Method != vmmdpb.WakeMethod_WAKE_COLD_BOOT {
		t.Errorf("method = %v, want WAKE_COLD_BOOT", out.Method)
	}
	if out.RestoreFallbackReason != "" {
		t.Errorf("planned cold boot leaked restore fallback reason = %q", out.RestoreFallbackReason)
	}
}

func TestVMMClient_RestoreExecutionCarriesOutboundMetadata(t *testing.T) {
	var got fcvm.ExecutionWakeRequest
	fake := &fakeVMM{wakeExecutionFn: func(_ context.Context, req fcvm.ExecutionWakeRequest) (*fcvm.Instance, error) {
		got = req
		return &fcvm.Instance{Lease: fcvm.Lease{Instance: req.Instance, UID: 21001, Networkless: true}, Method: fcvm.WakeColdBoot}, nil
	}}
	c := newClient(t, fake)
	out, err := c.RestoreExecution(context.Background(), sched.ExecutionRestoreRequest{
		ID: "exec-1", AccountID: "acct-1", Plan: api.PlanPro, Runtime: api.ExecutionRuntimeNode22,
		KernelKey: "kernel/node22", BaseKey: "base/node22", LayerKey: "layer/execution",
		VcpuCount: 2, MemSizeMiB: 256, CPUMillicores: 500,
		LeaseToken:             "AAAAAAAA-AAAA-4AAA-8AAA-AAAAAAAAAAAA",
		OutboundIntegrationIDs: []string{"22222222-2222-4222-8222-222222222222", "11111111-1111-4111-8111-111111111111"},
	})
	if err != nil {
		t.Fatalf("RestoreExecution: %v", err)
	}
	if out.Instance != "exec-1" || got.Instance != "exec-1" || got.LeaseToken != "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa" {
		t.Fatalf("restore outcome/request = %+v / %+v", out, got)
	}
	if len(got.OutboundIntegrationIDs) != 2 || got.OutboundIntegrationIDs[0] != "11111111-1111-4111-8111-111111111111" ||
		got.OutboundIntegrationIDs[1] != "22222222-2222-4222-8222-222222222222" {
		t.Fatalf("integration IDs = %v", got.OutboundIntegrationIDs)
	}
}

// adr: 20261224160000 §4 — the allowlist reaches vmmd, and a VM that came up
// without it is destroyed before any caller code is sent.
func TestVMMClient_RestoreExecutionNeedsItsAllowlistApplied(t *testing.T) {
	req := sched.ExecutionRestoreRequest{
		ID: "exec-net", AccountID: "acct-1", Plan: api.PlanPro, Runtime: api.ExecutionRuntimeNode22,
		KernelKey: "kernel/node22", BaseKey: "base/node22", LayerKey: "layer/execution",
		VcpuCount: 1, MemSizeMiB: 128, CPUMillicores: 250,
		NetworkMode: api.ExecutionNetworkAllowlist, NetworkAllow: []string{"api.example.com"},
	}
	for _, applied := range []bool{true, false} {
		var got []string
		fake := &fakeVMM{wakeExecutionFn: func(_ context.Context, r fcvm.ExecutionWakeRequest) (*fcvm.Instance, error) {
			got = r.EgressAllow
			inst := &fcvm.Instance{Lease: fcvm.Lease{Instance: r.Instance, Networkless: !applied}, Method: fcvm.WakeColdBoot}
			inst.Net.SandboxWeb = applied
			return inst, nil
		}}
		_, err := newClient(t, fake).RestoreExecution(context.Background(), req)
		if len(got) != 1 || got[0] != "api.example.com" {
			t.Fatalf("vmmd got names %v", got)
		}
		if (err == nil) != applied {
			t.Fatalf("applied %t: err = %v", applied, err)
		}
	}
	c := newClient(t, &fakeVMM{})
	for name, edit := range map[string]func(*sched.ExecutionRestoreRequest){
		"names without the mode": func(r *sched.ExecutionRestoreRequest) { r.NetworkMode = api.ExecutionNetworkNone },
		"mode without names":     func(r *sched.ExecutionRestoreRequest) { r.NetworkAllow = nil },
		"snapshot": func(r *sched.ExecutionRestoreRequest) {
			r.Snapshot = sched.SnapshotRef{StorageKey: "snap/x/mem", Networkless: true}
		},
		"networked snapshot without names": func(r *sched.ExecutionRestoreRequest) {
			r.NetworkMode, r.NetworkAllow = api.ExecutionNetworkNone, nil
			r.Snapshot = sched.SnapshotRef{StorageKey: "snap/x/mem"}
		},
	} {
		bad := req
		edit(&bad)
		if _, err := c.RestoreExecution(context.Background(), bad); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// adr: 20261224160000 — amendment 1: a networked template reaches vmmd, and a
// vmmd from before it, which refuses names with a snapshot, is asked again for
// a cold boot.
func TestVMMClient_RestoreExecutionNetworkedTemplate(t *testing.T) {
	req := sched.ExecutionRestoreRequest{
		ID: "exec-net", AccountID: "acct-1", Plan: api.PlanPro, Runtime: api.ExecutionRuntimeNode22,
		KernelKey: "kernel/node22", BaseKey: "base/node22", LayerKey: "layer/execution",
		VcpuCount: 1, MemSizeMiB: 128, CPUMillicores: 250,
		NetworkMode: api.ExecutionNetworkAllowlist, NetworkAllow: []string{"api.example.com"},
		Snapshot: sched.SnapshotRef{StorageKey: "snap/x/mem", VMStateStorageKey: "snap/x/vmstate"},
	}
	for _, old := range []bool{false, true} {
		var restored []bool
		fake := &fakeVMM{wakeExecutionFn: func(_ context.Context, r fcvm.ExecutionWakeRequest) (*fcvm.Instance, error) {
			restored = append(restored, r.Snapshot != nil)
			if r.Snapshot != nil && r.Snapshot.Networkless {
				t.Fatalf("vmmd got a networkless snapshot for an allowlist run")
			}
			if old && r.Snapshot != nil {
				return nil, api.NewProblem(int(codes.InvalidArgument), api.CodeValidation, "Invalid execution restore request", "an allowlist execution cannot restore a networkless snapshot")
			}
			inst := &fcvm.Instance{Lease: fcvm.Lease{Instance: r.Instance}, Method: fcvm.WakeColdBoot}
			if r.Snapshot != nil {
				inst.Method = fcvm.WakeRestore
			}
			inst.Net.SandboxWeb = true
			return inst, nil
		}}
		out, err := newClient(t, fake).RestoreExecution(t.Context(), req)
		if err != nil {
			t.Fatalf("old vmmd %t: %v", old, err)
		}
		if coldBooted := out.Method == fcvm.WakeColdBoot; coldBooted != old {
			t.Fatalf("old vmmd %t: method = %v", old, out.Method)
		}
		want := []bool{true}
		if old {
			want = []bool{true, false}
		}
		if !slices.Equal(restored, want) {
			t.Fatalf("old vmmd %t: snapshot sent = %v, want %v", old, restored, want)
		}
	}
}

func TestVMMClient_AppTaskRestoreAndStreamingExecute(t *testing.T) {
	fake := &fakeVMM{}
	c := newClient(t, fake)
	app := sched.AppSpec{
		BaseKey: "base/node22.ext4", LayerKey: "apps/app-1/dep-1.ext4",
		VCPUCount: 2, MemSizeMiB: 512, CPUMillicores: 500,
		Plan: api.PlanPro, AccountID: "acct-1", AppID: "app-1", DeploymentID: "dep-1", Runtime: "node22",
	}
	restored, err := c.RestoreAppTask(context.Background(), sched.AppTaskRestoreSpec{
		Instance: "task-1", DeploymentID: "dep-1", App: app,
	})
	if err != nil {
		t.Fatalf("RestoreAppTask: %v", err)
	}
	if restored.Instance != "task-1" || fake.appTaskWake.AppID != "app-1" || fake.appTaskWake.DeploymentID != "dep-1" {
		t.Fatalf("restore = %#v, wake = %#v", restored, fake.appTaskWake)
	}
	request := apptaskproto.Request{
		Version: apptaskproto.Version, TaskID: "task-1", Command: []string{"bin/migrate"},
		TimeoutSeconds: 30, MaxOutputBytes: 2048,
	}
	var chunks int
	result, err := c.ExecuteAppTaskWithOutput(context.Background(), "task-1", request, func(_ context.Context, stream string, chunk []byte) error {
		if stream != "stdout" || string(chunk) != "live\n" {
			t.Fatalf("output = %q/%q", stream, chunk)
		}
		chunks++
		return nil
	})
	if err != nil {
		t.Fatalf("ExecuteAppTaskWithOutput: %v", err)
	}
	if fake.appTaskStreamCalls != 1 || chunks != 1 || string(result.Stdout) != "live\n" || result.ExitCode == nil || *result.ExitCode != 0 {
		t.Fatalf("stream result/calls = %#v/%d/%d", result, fake.appTaskStreamCalls, chunks)
	}
}

func TestVMMClient_CreateFromSnapshot_FallbackReported(t *testing.T) {
	// Fake always cold-boots; a restore request must report Method=COLD_BOOT
	// but RequestedMethod=RESTORE (ADR-005 fallback surfaced to schedd).
	c := newClient(t, &fakeVMM{fallbackReason: fcvm.WakeReasonAfterRestoreFailed})
	out, err := c.CreateFromSnapshot(context.Background(), "i-2",
		sched.AppSpec{BaseKey: "/b", LayerKey: "/l", VCPUCount: 2, MemSizeMiB: 256},
		sched.SnapshotRef{DeploymentID: "d-1", VMStatePath: "/v", FCVersion: "1.10.0", StorageKey: "snap/d-1/mem"},
	)
	if err != nil {
		t.Fatalf("CreateFromSnapshot: %v", err)
	}
	if out.RequestedMethod != vmmdpb.WakeMethod_WAKE_RESTORE {
		t.Errorf("requested = %v, want WAKE_RESTORE", out.RequestedMethod)
	}
	if out.Method != vmmdpb.WakeMethod_WAKE_COLD_BOOT {
		t.Errorf("method = %v, want WAKE_COLD_BOOT", out.Method)
	}
	if out.RestoreFallbackReason != fcvm.WakeReasonAfterRestoreFailed {
		t.Errorf("restore fallback reason = %q", out.RestoreFallbackReason)
	}
}

func TestVMMClient_PauseAndSnapshot(t *testing.T) {
	var got fcvm.SnapshotSpec
	c := newClient(t, &fakeVMM{parkFn: func(ctx context.Context, instance string, spec fcvm.SnapshotSpec) (fcvm.SnapshotInfo, error) {
		got = spec
		return fcvm.SnapshotInfo{MemBytes: 130 * 1024 * 1024, VMStateBytes: 4096}, nil
	}})
	b, err := c.PauseAndSnapshot(context.Background(), "i-1", "/snap/vmstate", "snap/i-1/mem", "", true)
	if err != nil {
		t.Fatalf("PauseAndSnapshot: %v", err)
	}
	if b.MemBytes != 130*1024*1024 {
		t.Errorf("mem_bytes = %d", b.MemBytes)
	}
	if !got.BeforeCheckpoint {
		t.Fatal("before_checkpoint flag was lost across gRPC")
	}
}

func TestVMMClient_PauseAndSnapshot_BeforeCheckpointFailure(t *testing.T) {
	c := newClient(t, &fakeVMM{parkFn: func(context.Context, string, fcvm.SnapshotSpec) (fcvm.SnapshotInfo, error) {
		return fcvm.SnapshotInfo{}, fmt.Errorf("private host path: %w", fcvm.ErrBeforeCheckpointFailed)
	}})
	_, err := c.PauseAndSnapshot(context.Background(), "i-1", "/snap/vmstate", "snap/i-1/mem", "", true)
	var problem *api.Problem
	if !errors.As(err, &problem) || problem.Code != api.CodeBeforeCheckpointFailed || problem.Status != 422 {
		t.Fatalf("PauseAndSnapshot error = %v, want typed 422/%s", err, api.CodeBeforeCheckpointFailed)
	}
	if strings.Contains(problem.Error(), "private host path") {
		t.Fatalf("callback failure leaked host detail: %v", problem)
	}
}

func TestVMMClient_PauseAndSnapshot_MissingStorageKey(t *testing.T) {
	c := newClient(t, &fakeVMM{})
	// #121: server validation now requires storage_key always; vmstate
	// is acceptable via EITHER vmstate_path or vmstate_storage_key
	// (issue #121 / ADR-025 axis 2 slice 4). Empty storage_key is
	// still an error so mem F-1 holds; an empty storage_key combined
	// with a populated vmstate_path keeps the legacy single-box path
	// working out of the box (default-local).
	_, err := c.PauseAndSnapshot(context.Background(), "i-1", "/snap/vmstate", "", "snap/d-1/vmstate", false)
	if err == nil {
		t.Fatal("expected error for empty storage_key")
	}
	// The server rejects with a *api.Problem (CodeValidation); liftErr must
	// re-hydrate it so schedd sees a Problem, not an opaque status.
	var p *api.Problem
	if !errors.As(err, &p) {
		t.Fatalf("error = %T, want *api.Problem", err)
	}
	if p.Code != api.CodeValidation {
		t.Errorf("code = %q, want %q", p.Code, api.CodeValidation)
	}
}

func TestVMMClient_PauseAndSnapshot_AcceptsEitherVmstateLocator(t *testing.T) {
	// #121 / ADR-025 axis 2 slice 4: PauseAndSnapshot accepts a
	// populated vmstate_storage_key alongside an empty vmstate_path
	// (the canonical multi-node shape) and still publishes. The
	// legacy shape (empty vmstate_storage_key, populated
	// vmstate_path) also still validates; this test exercises the
	// new shape so a future regression that re-requires the legacy
	// field trips here.
	c := newClient(t, &fakeVMM{})
	_, err := c.PauseAndSnapshot(context.Background(), "i-1", "", "snap/d-1/mem", "snap/d-1/vmstate", false)
	if err != nil {
		t.Fatalf("PauseAndSnapshot with empty vmstate_path: %v", err)
	}
}

func TestVMMClient_Destroy_Idempotent(t *testing.T) {
	c := newClient(t, &fakeVMM{})
	if err := c.Destroy(context.Background(), "ghost"); err != nil {
		t.Fatalf("Destroy: %v", err)
	}
}

func TestVMMClient_Wake_ErrorLiftsToProblem(t *testing.T) {
	// A vmmd error carrying an *api.Problem must arrive at schedd as a Problem
	// with its stable code intact (capacity denial → 503 at the gateway).
	c := newClient(t, &fakeVMM{
		wakeFn: func(context.Context, fcvm.WakeRequest) (*fcvm.Instance, error) {
			return nil, api.ErrCapacity("no RAM headroom")
		},
	})
	_, err := c.CreateColdBoot(context.Background(), "i-x",
		sched.AppSpec{BaseKey: "/b", LayerKey: "/l", VCPUCount: 2, MemSizeMiB: 256})
	if err == nil {
		t.Fatal("expected capacity error")
	}
	var p *api.Problem
	if !errors.As(err, &p) {
		t.Fatalf("error = %T, want *api.Problem", err)
	}
	if p.Code != api.CodeCapacity {
		t.Errorf("code = %q, want %q", p.Code, api.CodeCapacity)
	}
}

func TestDialVMM_EmptyPath(t *testing.T) {
	if _, err := sched.DialVMM(""); err == nil {
		t.Fatal("expected error for empty socket path")
	}
}

// schedd keeps one connection per node, so it must try a vmmd that is down
// often: gRPC's defaults would try three times in this window and then up to
// two minutes apart, and every wake on the node fails until the next try.
func TestDialVMM_ReconnectsSoon(t *testing.T) {
	dir, err := os.MkdirTemp("", "vmmd") // a socket path under t.TempDir can be too long
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "s")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	var attempts atomic.Int32
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			attempts.Add(1)
			_ = conn.Close()
		}
	}()
	cli, err := sched.DialVMM(socket)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cli.Close() }()
	for end := time.Now().Add(2500 * time.Millisecond); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if _, err := cli.Ping(t.Context()); err == nil {
			t.Fatal("a vmmd that hangs up answered")
		}
	}
	if got := attempts.Load(); got < 5 {
		t.Fatalf("%d connection attempts in 2.5 s, want at least 5", got)
	}
}

// ADR-361: an app's declared extra ports cross the schedd -> vmmd wire on
// adr: 508 — vmmd takes a cold boot's deployment from correlation metadata,
// and a booting guest's secret-reload registration needs it. Deploy prime
// boots carry no wake correlation, so the spec's deployment must cross.
func TestVMMClient_CreateColdBootCarriesDeployment(t *testing.T) {
	for _, tc := range []struct {
		name, correlated, want string
	}{
		{name: "prime without wake correlation", want: "dep-spec"},
		{name: "wake correlation wins", correlated: "dep-wake", want: "dep-wake"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			fake := &fakeVMM{wakeFn: func(_ context.Context, req fcvm.WakeRequest) (*fcvm.Instance, error) {
				got = req.DeploymentID
				return &fcvm.Instance{Net: netns.NewConfig("i-d", "fc-i-d", "vh", "vp", netip.MustParseAddr("10.100.0.2"))}, nil
			}}
			c := newClient(t, fake)
			ctx := context.Background()
			if tc.correlated != "" {
				ctx = wire.WithContext(ctx, wire.CorrelationFields{DeploymentID: tc.correlated})
			}
			if _, err := c.CreateColdBoot(ctx, "i-d", sched.AppSpec{
				BaseKey: "/b", LayerKey: "/l", VCPUCount: 2, MemSizeMiB: 256, DeploymentID: "dep-spec",
			}); err != nil {
				t.Fatalf("CreateColdBoot: %v", err)
			}
			if got != tc.want {
				t.Fatalf("vmmd wake deployment = %q, want %q", got, tc.want)
			}
		})
	}
}

// both the boot request and the live convergence RPC.
func TestVMMClient_EgressPortsCrossTheWire(t *testing.T) {
	var booted []uint16
	fake := &fakeVMM{wakeFn: func(_ context.Context, req fcvm.WakeRequest) (*fcvm.Instance, error) {
		booted = append([]uint16(nil), req.EgressPorts...)
		return &fcvm.Instance{Net: netns.NewConfig("i-e", "fc-i-e", "vh", "vp", netip.MustParseAddr("10.100.0.2"))}, nil
	}}
	c := newClient(t, fake)
	if _, err := c.CreateColdBoot(context.Background(), "i-e", sched.AppSpec{
		BaseKey: "/b", LayerKey: "/l", VCPUCount: 2, MemSizeMiB: 512, EgressPorts: []int{5432, 6379},
	}); err != nil {
		t.Fatalf("CreateColdBoot: %v", err)
	}
	if !reflect.DeepEqual(booted, []uint16{5432, 6379}) {
		t.Fatalf("boot request egress ports = %v, want [5432 6379]", booted)
	}
	if err := c.UpdateEgressAllowlist(context.Background(), "app-e", nil, []int{8883}); err != nil {
		t.Fatalf("UpdateEgressAllowlist: %v", err)
	}
	if !reflect.DeepEqual(fake.egressPortsCalls, [][]uint16{{8883}}) {
		t.Fatalf("live updates = %v, want [[8883]]", fake.egressPortsCalls)
	}
}
