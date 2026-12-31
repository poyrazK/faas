// adr: 1027
package dbsched

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/dbguest"
)

func provisionAlwaysOn(t *testing.T, s *Scheduler) VM {
	t.Helper()
	vm, err := s.Provision(context.Background(), ProvisionRequest{DatabaseID: uuid.NewString(), Major: 17, VcpuCount: 1, MemMiB: 384, VolumeBytes: 1 << 30, AlwaysOn: true})
	if err != nil || !vm.AlwaysOn {
		t.Fatalf("provision always-on = %+v, %v", vm, err)
	}
	return vm
}

func TestAlwaysOnIsNeverParkedForIdleness(t *testing.T) {
	s, store, _ := newTestScheduler(t, 4096)
	ctx := context.Background()
	always := provisionAlwaysOn(t, s)
	if _, err := s.Wake(ctx, always.DatabaseID); err != nil {
		t.Fatal(err)
	}
	_ = store.Touch(ctx, always.DatabaseID, time.Now().Add(-time.Hour))
	if n, err := s.ParkIdle(ctx); err != nil || n != 0 {
		t.Fatalf("ParkIdle = %d, %v; an always-on database must stay up", n, err)
	}
	if got, _ := store.Get(ctx, always.DatabaseID); got.State != StateRunning {
		t.Fatalf("always-on = %s", got.State)
	}
}

func TestKeepWarmWakesOnlyParkedAlwaysOn(t *testing.T) {
	s, store, _ := newTestScheduler(t, 4096)
	ctx := context.Background()
	always, scaleToZero := provisionAlwaysOn(t, s), provision(t, s)
	n, err := s.KeepWarm(ctx)
	if err != nil || n != 1 {
		t.Fatalf("KeepWarm = %d, %v", n, err)
	}
	if got, _ := store.Get(ctx, always.DatabaseID); got.State != StateRunning {
		t.Fatalf("always-on after keep-warm = %s", got.State)
	}
	if got, _ := store.Get(ctx, scaleToZero.DatabaseID); got.State != StateParked {
		t.Fatalf("scale-to-zero woken by keep-warm: %s", got.State)
	}
	if n, _ := s.KeepWarm(ctx); n != 0 {
		t.Fatalf("a healthy running always-on database was woken again (%d)", n)
	}
}

// A database node that rebooted leaves "running" records without VMs. The
// sweep must notice and boot them; an unreachable node must not trigger a
// restart of a database that may be healthy.
func TestKeepWarmRecoversLostVMsButNotUnreachableNodes(t *testing.T) {
	s, store, vmm := newTestScheduler(t, 4096)
	ctx := context.Background()
	always := provisionAlwaysOn(t, s)
	if _, err := s.Wake(ctx, always.DatabaseID); err != nil {
		t.Fatal(err)
	}
	starts := vmm.callCount("start")

	vmm.controlErr = errors.New("connection refused")
	if n, err := s.KeepWarm(ctx); err != nil || n != 0 || vmm.callCount("start") != starts {
		t.Fatalf("unreachable node: KeepWarm = %d, %v, starts %d -> %d", n, err, starts, vmm.callCount("start"))
	}
	vmm.controlErr = nil

	vmm.mu.Lock()
	delete(vmm.running, always.DatabaseID) // the node rebooted
	vmm.mu.Unlock()
	if n, err := s.KeepWarm(ctx); err != nil || n != 1 {
		t.Fatalf("lost VM: KeepWarm = %d, %v", n, err)
	}
	got, _ := store.Get(ctx, always.DatabaseID)
	if got.State != StateRunning || vmm.callCount("start") != starts+1 {
		t.Fatalf("lost VM not rebooted: %+v, starts %d", got, vmm.callCount("start"))
	}
}

// A scale-to-zero database that lost its VM recovers too, while a client
// keeps retrying: every attempt restarts the idle clock, so idle parking
// never clears the stale record.
func TestKeepWarmRecoversLostScaleToZeroVMUnderRetries(t *testing.T) {
	s, store, vmm := newTestScheduler(t, 4096)
	ctx := context.Background()
	vm := provision(t, s)
	if _, err := s.Wake(ctx, vm.DatabaseID); err != nil {
		t.Fatal(err)
	}
	starts := vmm.callCount("start")

	vmm.controlErr = errors.New("connection refused")
	if n, err := s.KeepWarm(ctx); err != nil || n != 0 {
		t.Fatalf("unreachable node: KeepWarm = %d, %v", n, err)
	}
	if got, _ := store.Get(ctx, vm.DatabaseID); got.State != StateRunning {
		t.Fatalf("unreachable node: state = %s, want running", got.State)
	}
	vmm.controlErr = nil

	vmm.mu.Lock()
	delete(vmm.running, vm.DatabaseID) // the node rebooted
	vmm.mu.Unlock()
	if _, err := s.Wake(ctx, vm.DatabaseID); err != nil { // a client retries
		t.Fatal(err)
	}
	if n, _ := s.ParkIdle(ctx); n != 0 {
		t.Fatalf("ParkIdle = %d, want 0: the retry restarted the idle clock", n)
	}
	if n, err := s.KeepWarm(ctx); err != nil || n != 0 {
		t.Fatalf("lost VM: KeepWarm = %d, %v, want it parked, not woken", n, err)
	}
	if got, _ := store.Get(ctx, vm.DatabaseID); got.State != StateParked || got.LastError != errCodeVMLost {
		t.Fatalf("lost VM: state = %s, last error %q", got.State, got.LastError)
	}
	got, err := s.Wake(ctx, vm.DatabaseID)
	if err != nil || got.State != StateRunning || vmm.callCount("start") != starts+1 {
		t.Fatalf("next wake = %+v, %v, starts %d", got, err, vmm.callCount("start"))
	}
}

// The sweep's listing goes stale while it runs: a database that parked and
// booted again since keeps its new VM's record.
func TestParkLostIgnoresAStaleListing(t *testing.T) {
	s, store, _ := newTestScheduler(t, 4096)
	ctx := context.Background()
	vm := provision(t, s)
	listed := vm
	listed.State = StateRunning
	if s.parkLost(ctx, listed) {
		t.Fatal("a parked database counted as lost")
	}
	if got, _ := store.Get(ctx, vm.DatabaseID); got.State != StateParked || got.LastError != "" {
		t.Fatalf("a parked database's record changed: %s, %q", got.State, got.LastError)
	}
}

func TestSetAlwaysOnTogglesIdleParking(t *testing.T) {
	s, store, _ := newTestScheduler(t, 4096)
	ctx := context.Background()
	vm := provision(t, s)
	if _, err := s.Wake(ctx, vm.DatabaseID); err != nil {
		t.Fatal(err)
	}
	if got, err := s.SetAlwaysOn(ctx, vm.DatabaseID, true); err != nil || !got.AlwaysOn {
		t.Fatalf("SetAlwaysOn(true) = %+v, %v", got, err)
	}
	_ = store.Touch(ctx, vm.DatabaseID, time.Now().Add(-time.Hour))
	if n, _ := s.ParkIdle(ctx); n != 0 {
		t.Fatal("parked after turning always-on")
	}
	// Back to scale-to-zero: the idle clock restarts now, so it is not
	// parked for the hour it spent always-on.
	if got, err := s.SetAlwaysOn(ctx, vm.DatabaseID, false); err != nil || got.AlwaysOn {
		t.Fatalf("SetAlwaysOn(false) = %+v, %v", got, err)
	}
	if n, _ := s.ParkIdle(ctx); n != 0 {
		t.Fatal("parked immediately after turning scale-to-zero back on")
	}
	if _, err := s.SetAlwaysOn(ctx, uuid.NewString(), true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown database = %v", err)
	}
}

// hangingVMM is a fakeVMM whose status probes to one node never answer.
type hangingVMM struct {
	*fakeVMM
	node   string
	probes atomic.Int32
}

func (h *hangingVMM) Control(ctx context.Context, node Node, id string, req dbguest.Request) (dbguest.Response, error) {
	if node.ID == h.node && req.Op == dbguest.OpStatus {
		h.probes.Add(1)
		<-ctx.Done()
		return dbguest.Response{}, ctx.Err()
	}
	return h.fakeVMM.Control(ctx, node, id, req)
}

// A node that hangs must cost the sweep a few timeouts, not one for each of
// its databases, and must not keep it from recovering another node's.
func TestKeepWarmIsNotHeldUpByAHungNode(t *testing.T) {
	s, store, vmm := newTestScheduler(t, 4096)
	seedNodes(t, store, Node{ID: "db-b", TargetURL: "unix:///b", AdmissionCeilingMB: 4096, VolumeCapacityBytes: 100 << 30, Lifecycle: NodeActive})
	lost := provisionAlwaysOn(t, s)
	if _, err := s.Wake(context.Background(), lost.DatabaseID); err != nil {
		t.Fatal(err)
	}
	vmm.mu.Lock()
	delete(vmm.running, lost.DatabaseID)
	vmm.mu.Unlock()

	lost, err := store.Get(context.Background(), lost.DatabaseID)
	if err != nil {
		t.Fatal(err)
	}
	hung := "db-b"
	if lost.NodeID == hung {
		hung = "db-a"
	}
	h := &hangingVMM{fakeVMM: vmm, node: hung}
	s.vmm = h
	vms := []VM{lost}
	for range 200 {
		vms = append(vms, VM{DatabaseID: uuid.NewString(), NodeID: hung, Bootstrapped: true, State: StateRunning})
	}
	synctest.Test(t, func(t *testing.T) {
		started := time.Now()
		missing := s.missingVMs(t.Context(), vms)
		if took := time.Since(started); took > 2*vmProbeTimeout {
			t.Errorf("one hung node held the sweep for %s", took)
		}
		if len(missing) != 1 || !missing[lost.DatabaseID] {
			t.Errorf("missing = %v, want only the lost VM", missing)
		}
	})
	if got := h.probes.Load(); got > 2*vmProbeParallel {
		t.Errorf("%d probes to the hung node", got)
	}
	if n, err := s.KeepWarm(context.Background()); err != nil || n != 1 {
		t.Fatalf("KeepWarm = %d, %v, want the lost database woken", n, err)
	}
}
