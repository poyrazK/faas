//go:build linux || darwin

package fcvm

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// observedTestSlice is where production puts a Pro app's VMs.
var observedTestSlice = ParentCgroupFor(api.PlanPro)

// observedDrainFixture is a Manager without the native journal over a fake host
// that runs one unrelated VM.
func observedDrainFixture(t *testing.T) (*Manager, *hostAbsence, state.ManagedPostgresDrainFrame) {
	t.Helper()
	root := t.TempDir()
	boot := uuid.NewString()
	h := &hostAbsence{procRoot: filepath.Join(root, "proc"), netnsRoot: filepath.Join(root, "netns"),
		jailBase: filepath.Join(root, "jail"), cgroupRoot: filepath.Join(root, "cgroup"),
		bootID: func() (string, error) { return boot, nil }}
	other := uuid.NewString()
	writeObserved(t, filepath.Join(h.procRoot, "41", "cmdline"), "firecracker\x00--id\x00"+other+"\x00")
	for _, dir := range []string{filepath.Join(h.netnsRoot, "fc-"+other), filepath.Join(h.jailBase, "firecracker-v1", other),
		filepath.Join(h.cgroupRoot, observedTestSlice, other)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f := postgresDrainFrame()
	m := NewManager(&fakeRunner{}, &fakeVMM{}, Paths{Kernel: "/k"}, testFCVersion, nil, nil).WithManagedPostgresDrainNodeID(f.NodeID).
		WithAppAdmissionGuard(func(context.Context, string) error { return nil })
	m.observedDrain = h
	return m, h, f
}

func writeObserved(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestObservedDrainRetiresAbsentInstanceWithAStableReceipt(t *testing.T) {
	m, _, f := observedDrainFixture(t)
	first, err := m.RetireManagedPostgresDrain(t.Context(), f)
	if err != nil || !first.ValidFor(f) {
		t.Fatalf("retire: %+v %v", first, err)
	}
	if again, err := m.RetireManagedPostgresDrain(t.Context(), f); err != nil || again != first {
		t.Fatalf("a retry changed the receipt: %+v %v", again, err)
	}
	if uuid.MustParse(first.NativeGeneration).Version() != 5 {
		t.Fatal("an observed receipt looks like a native one")
	}
}

func TestObservedDrainTearsDownALiveInstance(t *testing.T) {
	m, h, f := observedDrainFixture(t)
	lease, err := m.alloc.Acquire(f.InstanceID)
	if err != nil {
		t.Fatal(err)
	}
	lease.Networkless = true
	m.live[f.InstanceID] = &Instance{AppID: f.AppID, DeploymentID: f.DeploymentID, Lease: lease}
	scope := filepath.Join(h.cgroupRoot, observedTestSlice, f.InstanceID)
	if err := os.MkdirAll(scope, 0o755); err != nil {
		t.Fatal(err)
	}
	// The teardown reports success but a process still holds the cgroup.
	if p, err := m.RetireManagedPostgresDrain(t.Context(), f); err == nil || p.ValidFor(f) {
		t.Fatalf("a surviving cgroup passed: %+v %v", p, err)
	}
	if err := os.Remove(scope); err != nil {
		t.Fatal(err)
	}
	p, err := m.RetireManagedPostgresDrain(t.Context(), f)
	if err != nil || !p.ValidFor(f) || m.alloc.InUse() != 0 || m.LiveCount() != 0 {
		t.Fatalf("retire: %+v %v in use %d live %d", p, err, m.alloc.InUse(), m.LiveCount())
	}
	if killed := m.vmm.(*fakeVMM).killed; len(killed) == 0 {
		t.Fatal("the live guest was never stopped")
	}
}

func TestObservedDrainRefusesAnythingLeftOnTheHost(t *testing.T) {
	for name, leave := range map[string]func(*testing.T, *hostAbsence, string){
		"firecracker process": func(t *testing.T, h *hostAbsence, id string) {
			writeObserved(t, filepath.Join(h.procRoot, "42", "cmdline"), "firecracker\x00--id\x00"+id+"\x00--start-time-us\x001\x00")
		},
		"jailer process": func(t *testing.T, h *hostAbsence, id string) {
			writeObserved(t, filepath.Join(h.procRoot, "42", "cmdline"), "jailer\x00--id="+id+"\x00")
		},
		"cgroup": func(t *testing.T, h *hostAbsence, id string) {
			if err := os.MkdirAll(filepath.Join(h.cgroupRoot, observedTestSlice, id), 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"network namespace": func(t *testing.T, h *hostAbsence, id string) {
			writeObserved(t, filepath.Join(h.netnsRoot, "fc-"+id), "")
		},
		"jail of an older Firecracker": func(t *testing.T, h *hostAbsence, id string) {
			if err := os.MkdirAll(filepath.Join(h.jailBase, "firecracker-v0", id), 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"unreadable processes": func(t *testing.T, h *hostAbsence, _ string) { h.procRoot = filepath.Join(h.procRoot, "missing") },
		"unreadable cgroups":   func(t *testing.T, h *hostAbsence, _ string) { h.cgroupRoot = filepath.Join(h.cgroupRoot, "missing") },
		"unreadable jails":     func(t *testing.T, h *hostAbsence, _ string) { h.jailBase = filepath.Join(h.jailBase, "missing") },
	} {
		t.Run(name, func(t *testing.T) {
			m, h, f := observedDrainFixture(t)
			leave(t, h, f.InstanceID)
			if p, err := m.RetireManagedPostgresDrain(t.Context(), f); err == nil || p.ValidFor(f) {
				t.Fatalf("unproven retirement passed: %+v %v", p, err)
			}
			if vmm := m.vmm.(*fakeVMM); len(vmm.killed) != 0 {
				t.Fatalf("tore down an instance without its lease: %v", vmm.killed)
			}
		})
	}
}

func TestObservedDrainNeedsItsOptInGuardAndIdentity(t *testing.T) {
	for name, change := range map[string]func(*Manager, state.ManagedPostgresDrainFrame){
		"not enabled": func(m *Manager, _ state.ManagedPostgresDrainFrame) { m.observedDrain = nil },
		"no fence":    func(m *Manager, _ state.ManagedPostgresDrainFrame) { m.appAdmissionGuard = nil },
		"other node": func(m *Manager, _ state.ManagedPostgresDrainFrame) {
			m.WithManagedPostgresDrainNodeID(uuid.NewString())
		},
		"other app": func(m *Manager, f state.ManagedPostgresDrainFrame) {
			m.live[f.InstanceID] = &Instance{AppID: uuid.NewString(), DeploymentID: f.DeploymentID, Lease: leaseForSlot(f.InstanceID, 0)}
		},
	} {
		t.Run(name, func(t *testing.T) {
			m, _, f := observedDrainFixture(t)
			change(m, f)
			if p, err := m.RetireManagedPostgresDrain(t.Context(), f); err == nil || p.ValidFor(f) {
				t.Fatalf("passed: %+v %v", p, err)
			}
		})
	}
}
