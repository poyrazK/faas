package vmmdgrpc_test

// adr: 20261122132055 amendment "adoption across a vmmd restart", step 2 —
// a stopping vmmd hands an adoptable session to its successor: the stream
// ends Unavailable and the VM is neither evacuated nor destroyed. The
// successor keeps the adopted VM for the owner's reattach, and destroys one
// whose recorded state it cannot read.

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
	"github.com/onebox-faas/faas/pkg/wire"
)

// adoptingVMM records adoptable sessions as fcvm's Manager does, and lists
// them back as a successor's adopted ones.
type adoptingVMM struct {
	*sandboxRunVMM
	amu      sync.Mutex
	recorded map[string]fcvm.AdoptedSandbox
}

func newAdoptingVMM() *adoptingVMM {
	return &adoptingVMM{sandboxRunVMM: newSandboxRunVMM(), recorded: map[string]fcvm.AdoptedSandbox{}}
}

func (v *adoptingVMM) SetSandboxAdoptable(instance, sandboxID string, session json.RawMessage) (bool, error) {
	v.amu.Lock()
	defer v.amu.Unlock()
	if session == nil {
		delete(v.recorded, instance)
		return false, nil
	}
	v.recorded[instance] = fcvm.AdoptedSandbox{Instance: instance, SandboxID: sandboxID, AccountID: "acct-1", Session: session}
	return true, nil
}

func (v *adoptingVMM) AdoptedSandboxes() []fcvm.AdoptedSandbox {
	v.amu.Lock()
	defer v.amu.Unlock()
	out := make([]fcvm.AdoptedSandbox, 0, len(v.recorded))
	for _, a := range v.recorded {
		out = append(out, a)
	}
	return out
}

func (v *adoptingVMM) record(instance string) (fcvm.AdoptedSandbox, bool) {
	v.amu.Lock()
	defer v.amu.Unlock()
	a, ok := v.recorded[instance]
	return a, ok
}

func newAdoptingServer(t *testing.T, vmm *adoptingVMM) (vmmdpb.VmmdClient, *vmmdgrpc.Server) {
	t.Helper()
	return serveAdopting(t, vmm)
}

func serveAdopting(t *testing.T, vmm vmmdgrpc.VmmdAPI) (vmmdpb.VmmdClient, *vmmdgrpc.Server) {
	t.Helper()
	srv := grpc.NewServer()
	impl := vmmdgrpc.New(vmm, wire.NewOpsMetrics("vmmd_sandbox_adopt_test"), "1.0.0", nil).WithAgentRuns(true).
		WithSandboxReattachGrace(time.Minute).WithSandboxAdoption(true)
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
	return vmmdpb.NewVmmdClient(conn), impl
}

func TestStoppingVMMDHandsAdoptableSandboxToSuccessor(t *testing.T) {
	vmm := newAdoptingVMM()
	cli, srv := newAdoptingServer(t, vmm)
	stream, _, ev, err := openSandbox(t, cli, detachableStart())
	if err != nil || ev.GetBooted() == nil {
		t.Fatalf("boot = %v %v", ev, err)
	}
	waitUntil(t, func() bool { _, ok := vmm.record("sbx-vm"); return ok })

	if n := srv.HandOffSandboxes(context.Background()); n != 1 {
		t.Fatalf("handed off %d sessions, want 1", n)
	}
	for {
		_, err := stream.Recv()
		if err == nil {
			continue
		}
		if status.Code(err) != codes.Unavailable {
			t.Fatalf("stream ended %v, want Unavailable", err)
		}
		break
	}
	if left := srv.EvacuateSandboxes(context.Background(), time.Second, nil); left != 0 {
		t.Fatalf("%d sessions left to evacuate after the handoff", left)
	}
	if n := srv.StopDetachingSandboxes(context.Background()); n != 0 {
		t.Fatalf("the stop destroyed %d handed-off VMs", n)
	}
	time.Sleep(100 * time.Millisecond)
	if _, destroyed, _, _ := vmm.state(); len(destroyed) != 0 {
		t.Fatalf("handed-off VM destroyed: %v", destroyed)
	}
	a, _ := vmm.record("sbx-vm")
	var st struct {
		Wake fcvm.SandboxWakeRequest `json:"wake"`
	}
	if err := json.Unmarshal(a.Session, &st); err != nil || st.Wake.SandboxID != "sbx-1" || st.Wake.Instance != "sbx-vm" {
		t.Fatalf("recorded state = %s (%v)", a.Session, err)
	}

	// The successor keeps the adopted VM for the owner's reattach.
	cli2, srv2 := newAdoptingServer(t, vmm)
	if n := srv2.AdoptSandboxes(context.Background()); n != 1 {
		t.Fatalf("successor kept %d sessions, want 1", n)
	}
	if srv2.DetachedSandboxes() != 1 {
		t.Fatalf("successor holds %d detached sessions, want 1", srv2.DetachedSandboxes())
	}
	stream2, _, ev, err := openSandbox(t, cli2, reattachStart("sbx-1"))
	if err != nil || !ev.GetBooted().GetReattached() {
		t.Fatalf("reattach on the successor = %v %v", ev, err)
	}
	if err := stream2.Send(&vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Close{Close: &vmmdpb.RunSandboxClose{}}}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { _, destroyed, _, _ := vmm.state(); return len(destroyed) == 1 })
}

// adoptingUsageVMM is adoptingVMM with a session meter.
type adoptingUsageVMM struct {
	*adoptingVMM
	meter *fakeSandboxMeter
}

func (v *adoptingUsageVMM) MeterSandbox(instance string) fcvm.SandboxUsageMeter {
	if instance != "sbx-vm" {
		return nil
	}
	return v.meter
}

// The handover's usage is both the successor's base and the ending stream's
// last report, so the owner's total never goes back; and an owner that
// reattaches to the stopping vmmd is told to try again, not that its VM is
// gone.
func TestHandedOffSandboxReportsItsBaseAndRefusesReattachUnavailable(t *testing.T) {
	vmm := &adoptingUsageVMM{adoptingVMM: newAdoptingVMM(), meter: &fakeSandboxMeter{}}
	srv := grpc.NewServer()
	impl := vmmdgrpc.New(vmm, wire.NewOpsMetrics("vmmd_sandbox_adopt_usage_test"), "1.0.0", nil).WithAgentRuns(true).
		WithSandboxReattachGrace(time.Minute).WithSandboxAdoption(true)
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
	cli := vmmdpb.NewVmmdClient(conn)
	stream, _, ev, err := openSandbox(t, cli, detachableStart())
	if err != nil || ev.GetBooted() == nil {
		t.Fatalf("boot = %v %v", ev, err)
	}
	waitUntil(t, func() bool { _, ok := vmm.record("sbx-vm"); return ok })
	if n := impl.HandOffSandboxes(context.Background()); n != 1 {
		t.Fatalf("handed off %d sessions, want 1", n)
	}
	var last *vmmdpb.AgentRunUsage
	for {
		ev, err := stream.Recv()
		if err == nil {
			if u := ev.GetUsage(); u != nil {
				last = u
			}
			continue
		}
		if status.Code(err) != codes.Unavailable {
			t.Fatalf("stream ended %v, want Unavailable", err)
		}
		break
	}
	a, _ := vmm.record("sbx-vm")
	var st struct {
		Usage *fcvm.AgentRunUsage `json:"usage"`
	}
	if err := json.Unmarshal(a.Session, &st); err != nil || st.Usage == nil || last == nil || last.GetMeasuredMs() != st.Usage.MeasuredMillis {
		t.Fatalf("recorded base %+v, last reported usage %v (%v)", st.Usage, last, err)
	}
	_, _, _, err = openSandbox(t, cli, reattachStart("sbx-1"))
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("reattach to the stopping vmmd = %v, want Unavailable", err)
	}
}

func TestSandboxNotDetachableIsNotRecordedForAdoption(t *testing.T) {
	vmm := newAdoptingVMM()
	cli, srv := newAdoptingServer(t, vmm)
	if _, _, ev, err := openSandbox(t, cli, sandboxRunStart().GetStart()); err != nil || ev.GetBooted() == nil {
		t.Fatalf("boot = %v %v", ev, err)
	}
	if _, ok := vmm.record("sbx-vm"); ok {
		t.Fatal("a session that is not detachable was recorded for adoption")
	}
	if n := srv.HandOffSandboxes(context.Background()); n != 0 {
		t.Fatalf("handed off %d sessions, want 0", n)
	}
}

func TestSuccessorDestroysSandboxWithUnreadableState(t *testing.T) {
	vmm := newAdoptingVMM()
	if _, err := vmm.SetSandboxAdoptable("sbx-vm", "sbx-1", json.RawMessage(`{"v":99}`)); err != nil {
		t.Fatal(err)
	}
	_, srv := newAdoptingServer(t, vmm)
	if n := srv.AdoptSandboxes(context.Background()); n != 0 {
		t.Fatalf("kept %d sessions with an unreadable state", n)
	}
	if _, destroyed, _, _ := vmm.state(); len(destroyed) != 1 || destroyed[0] != "sbx-vm" {
		t.Fatalf("destroyed %v, want sbx-vm", destroyed)
	}
}

func TestAdoptedSandboxUsageContinues(t *testing.T) {
	base := fcvm.AgentRunUsage{Method: 2, Samples: 10, ExpectedSamples: 10, MeasuredMillis: 10_000, BillableMBMillis: 5_000_000, PeakPrivateMB: 300, ColdBoot: true}
	more := fcvm.AgentRunUsage{Samples: 2, ExpectedSamples: 3, MeasuredMillis: 2_000, PausedMillis: 500, BillableMBMillis: 700_000, PeakPrivateMB: 200}
	got := vmmdgrpc.AddSandboxUsage(base, more)
	if got.Samples != 12 || got.ExpectedSamples != 13 || got.MeasuredMillis != 12_000 || got.PausedMillis != 500 ||
		got.BillableMBMillis != 5_700_000 || got.PeakPrivateMB != 300 || got.Method != 2 || !got.ColdBoot {
		t.Fatalf("continued usage = %+v", got)
	}
}

// adr: 20261227150000 §1 — a VM with a named volume that still lacks data is
// not adopted: only the vmmd that loads it answers its reads.
func TestSuccessorDestroysSandboxWithALoadingNamedVolume(t *testing.T) {
	vmm := newAdoptingVMM()
	cli, _ := newAdoptingServer(t, vmm)
	if _, _, ev, err := openSandbox(t, cli, detachableStart()); err != nil || ev.GetBooted() == nil {
		t.Fatalf("boot = %v %v", ev, err)
	}
	waitUntil(t, func() bool { _, ok := vmm.record("sbx-vm"); return ok })
	a, _ := vmm.record("sbx-vm")
	var session map[string]json.RawMessage
	var wake fcvm.SandboxWakeRequest
	if err := json.Unmarshal(a.Session, &session); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(session["wake"], &wake); err != nil {
		t.Fatal(err)
	}
	volume := filepath.Join(t.TempDir(), "data.ext4")
	wake.NamedVolumes = []fcvm.SandboxNamedVolumeDrive{{Path: volume, MountPath: "/data"}}
	raw, err := json.Marshal(wake)
	if err != nil {
		t.Fatal(err)
	}
	session["wake"] = raw
	if raw, err = json.Marshal(session); err != nil {
		t.Fatal(err)
	}
	for _, loading := range []bool{false, true} {
		if loading {
			if err := os.WriteFile(volume+".loading", []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		next := newAdoptingVMM()
		if _, err := next.SetSandboxAdoptable("sbx-vm", "sbx-1", raw); err != nil {
			t.Fatal(err)
		}
		_, srv := newAdoptingServer(t, next)
		if kept := srv.AdoptSandboxes(context.Background()) == 1; kept == loading {
			t.Fatalf("volume loading %v: session kept %v", loading, kept)
		}
	}
}

// adr: 20261230101742 — an adopted VM's volumes count against the node's
// budget until the VM is gone.
func TestAdoptedSandboxHoldsItsVolumeDisk(t *testing.T) {
	vmm := newAdoptingVMM()
	cli, _ := newAdoptingServer(t, vmm)
	if _, _, ev, err := openSandbox(t, cli, detachableStart()); err != nil || ev.GetBooted() == nil {
		t.Fatalf("boot = %v %v", ev, err)
	}
	waitUntil(t, func() bool { _, ok := vmm.record("sbx-vm"); return ok })
	a, _ := vmm.record("sbx-vm")
	var session map[string]json.RawMessage
	var wake fcvm.SandboxWakeRequest
	if err := errors.Join(json.Unmarshal(a.Session, &session), json.Unmarshal(session["wake"], &wake)); err != nil {
		t.Fatal(err)
	}
	const size = 3 << 30
	wake.Volume = filepath.Join(t.TempDir(), "ws.ext4")
	if err := errors.Join(os.WriteFile(wake.Volume, nil, 0o600), os.Truncate(wake.Volume, size)); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(wake)
	if err != nil {
		t.Fatal(err)
	}
	session["wake"] = raw
	if raw, err = json.Marshal(session); err != nil {
		t.Fatal(err)
	}
	next := newAdoptingVMM()
	if _, err := next.SetSandboxAdoptable("sbx-vm", "sbx-1", raw); err != nil {
		t.Fatal(err)
	}
	_, srv := newAdoptingServer(t, next)
	volumes := fcvm.NewSandboxVolumes(t.TempDir())
	srv.WithSandboxVolumes(volumes)
	if kept := srv.AdoptSandboxes(context.Background()); kept != 1 {
		t.Fatalf("kept %d sessions, want 1", kept)
	}
	if got := volumes.ClaimedBytes(); got != size {
		t.Fatalf("claimed %d bytes for the adopted VM, want %d", got, size)
	}
	srv.StopDetachingSandboxes(context.Background())
	waitUntil(t, func() bool { return volumes.ClaimedBytes() == 0 })
}
