package fcvm

// Sandbox sessions yield CPU to apps on shared nodes (ADR-20261205174347
// amendment 2).
//
// A per-VM cpu.weight cannot do it: with per-plan tenant sub-slices the
// kernel first splits the tenant slice between the plan sub-slices, so a
// session's weight competes only with the VMs of its own plan. With
// sandbox_cpu_slice on, vmmd instead launches every session VM in
// faas-tenant-sandbox.slice, a sibling of the plan sub-slices that
// roles/systemd_slices creates with api.SandboxSliceCPUWeight. All sessions
// together then hold a small share of a busy node, and an idle node still
// gives a session its whole quota.
//
// A session that is starting would wait on that small share, so while any
// session starts vmmd raises the slice to api.SandboxSliceStartupCPUWeight
// (HoldSandboxStart), for at most api.SandboxStartBoostMax per start. Warm
// snapshot captures are platform work with fixed deadlines; they launch in
// their plan's sub-slice as before.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// SandboxCgroupParent holds every sandbox session VM but warm captures. The
// dash-qualified unit name makes it a child of faas-tenant.slice, inside the
// tenant memory fence.
const SandboxCgroupParent = CgroupMountRoot + "/faas-tenant-sandbox.slice"

// sandboxSliceCPU counts the sessions starting in SandboxCgroupParent and
// holds the slice's startup weight while there are any.
type sandboxSliceCPU struct {
	mu       sync.Mutex
	starting int
	// boosted records that the startup weight is written, so a start that
	// overlaps one whose write failed tries again.
	boosted bool
	// boostMax bounds one start's hold; tests shorten it.
	boostMax time.Duration
}

// WithSandboxCPUSlice launches sandbox session VMs in faas-tenant-sandbox.slice
// (vmmd.toml sandbox_cpu_slice, FAAS_SANDBOX_CPU_SLICE; ADR-20261205174347
// amendment 2). Startup only. An older vmmd does not look in that slice, so
// turn it on only once every compute node and rollback target reads it, and
// drain the slice before rolling vmmd back past that release. With flat
// tenant cgroups on it has no effect: the slice's weights are sized against
// the plan sub-slices, not per-VM weights.
func (m *Manager) WithSandboxCPUSlice(on bool) *Manager {
	m.sandboxCPUSlice = on
	return m
}

// sandboxSliceInUse reports whether new session VMs launch in the sandbox
// slice: the switch is on, tenant cgroups are not flat, and the host has the
// slice. A host whose systemd_slices role has not made it yet keeps sessions
// in their plan's sub-slice.
func (m *Manager) sandboxSliceInUse() bool {
	if !m.sandboxCPUSlice || m.flatTenantCgroups {
		return false
	}
	info, err := os.Stat(filepath.Join(cgroupRoot, SandboxCgroupParent))
	return err == nil && info.IsDir()
}

// sandboxCgroupParent returns the parent a new VM launches under when it is a
// session in the sandbox slice, else "".
func (m *Manager) sandboxCgroupParent(req WakeRequest) string {
	if req.sandboxID == "" || req.sandboxWarmCapture || !m.sandboxSliceInUse() {
		return ""
	}
	return SandboxCgroupParent
}

// HoldSandboxStart raises the sandbox slice to its startup weight until the
// returned release runs or api.SandboxStartBoostMax passes, whichever is
// first, so a start whose readiness never comes cannot keep the slice at a
// plan sub-slice's share. vmmdgrpc holds it from the wake until the session
// is booted: workspace, browser profile and recorder included. Release is
// safe to call more than once. A host that does not use the slice gets a
// no-op. Failing to write the weight only slows the start; it is logged here.
func (m *Manager) HoldSandboxStart(instance string) (release func()) {
	if !m.sandboxSliceInUse() {
		return func() {}
	}
	s := &m.sandboxSlice
	if err := s.start(); err != nil {
		m.log.Warn("fcvm: sandbox slice startup weight", "instance", instance, "err", err)
	}
	var once sync.Once
	end := func() {
		once.Do(func() {
			if err := s.end(); err != nil {
				m.log.Warn("fcvm: sandbox slice steady weight", "instance", instance, "err", err)
			}
		})
	}
	limit := s.boostMax
	if limit <= 0 {
		limit = api.SandboxStartBoostMax
	}
	timer := time.AfterFunc(limit, end)
	return func() {
		timer.Stop()
		end()
	}
}

// start counts one start and writes the startup weight unless it is
// already written.
func (s *sandboxSliceCPU) start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.starting++
	if s.boosted {
		return nil
	}
	if err := writeSandboxSliceWeight(api.SandboxSliceStartupCPUWeight); err != nil {
		return err
	}
	s.boosted = true
	return nil
}

// end ends one start and writes the steady weight after the last one.
func (s *sandboxSliceCPU) end() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.starting--
	if s.starting > 0 {
		return nil
	}
	s.starting = 0
	s.boosted = false
	return writeSandboxSliceWeight(api.SandboxSliceCPUWeight)
}

// writeSandboxSliceWeight writes the sandbox slice's cpu.weight. Lowering it
// writes the constant, not a value read back, so a vmmd that died mid-start
// cannot leave a later one restoring the startup weight. A systemd reload
// writes the unit's own value, which is the same constant
// (daemonunitspec TestSandboxSliceWeightsMatchAPI).
func writeSandboxSliceWeight(weight int) error {
	path := filepath.Join(cgroupRoot, SandboxCgroupParent, "cpu.weight")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("fcvm: sandbox slice cpu.weight: %w", err)
	}
	_, werr := f.WriteString(strconv.Itoa(weight))
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return fmt.Errorf("fcvm: sandbox slice cpu.weight %d: %w", weight, werr)
	}
	return nil
}
