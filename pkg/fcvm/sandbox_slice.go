package fcvm

// Sandbox sessions yield CPU to apps on shared nodes (ADR-20261205174347
// amendment 2).
//
// A per-VM cpu.weight cannot do it: with per-plan tenant sub-slices the
// kernel first splits the tenant slice between the plan sub-slices, so a
// session's weight competes only with the VMs of its own plan. vmmd instead
// launches every session VM in faas-tenant-sandbox.slice, a sibling of the
// plan sub-slices that roles/systemd_slices creates with
// api.SandboxSliceCPUWeight. All sessions together then hold a small share of
// a busy node, and an idle node still gives a session its whole quota.
//
// A session that is starting (boot, restore, readiness and its template
// commands) would wait on that small share, so while any session starts vmmd
// raises the slice to api.SandboxSliceStartupCPUWeight and lowers it again
// when the last start is done. Warm snapshot captures are platform work with
// fixed deadlines; they launch in their plan's sub-slice as before.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"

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
}

// sandboxSliceExists reports whether this host has the sandbox slice. A host
// whose systemd_slices role predates it keeps sessions in their plan's
// sub-slice.
func sandboxSliceExists() bool {
	info, err := os.Stat(filepath.Join(cgroupRoot, SandboxCgroupParent))
	return err == nil && info.IsDir()
}

// sandboxCgroupParent returns the parent a new session VM launches under:
// the sandbox slice when the host has it, else "" (its plan's sub-slice).
func sandboxCgroupParent(req WakeRequest) string {
	if req.sandboxID == "" || req.sandboxWarmCapture || !sandboxSliceExists() {
		return ""
	}
	return SandboxCgroupParent
}

// startSandbox raises the sandbox slice to its startup weight until the
// returned release runs. A host without the slice gets a no-op. Failing to
// write the weight only slows the start, so it is logged by the caller and
// never fails it.
func (s *sandboxSliceCPU) startSandbox() (release func() error, err error) {
	if !sandboxSliceExists() {
		return func() error { return nil }, nil
	}
	s.mu.Lock()
	s.starting++
	if s.starting == 1 {
		err = writeSandboxSliceWeight(api.SandboxSliceStartupCPUWeight)
	}
	s.mu.Unlock()
	var once sync.Once
	return func() error {
		var rerr error
		once.Do(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.starting--
			if s.starting == 0 {
				rerr = writeSandboxSliceWeight(api.SandboxSliceCPUWeight)
			}
		})
		return rerr
	}, err
}

// writeSandboxSliceWeight writes the sandbox slice's cpu.weight. Lowering it
// writes the constant, not a value read back, so a vmmd that died mid-start
// cannot leave a later one restoring the startup weight. A systemd reload
// writes the unit's own value, which is the same constant.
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
