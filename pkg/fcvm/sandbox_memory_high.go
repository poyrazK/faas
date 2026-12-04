package fcvm

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// sandboxMemoryHighGapMB is how far below memory.max a sandbox session's
// memory.high sits (ADR-20261027090013 amendment "workspace disk"): the
// VMM headroom, so memory.high is the billed RAM, plan + 8 MB.
//
// The guest's disk writes reach drive1 through the host page cache, which
// the kernel charges to the VM's cgroup. memory.max leaves only the VM's
// overhead above guest RAM, so once the guest has touched all of its RAM, a
// write of a few hundred MB pushes the cgroup to memory.max and the kernel
// OOM-kills Firecracker. memory.high makes the kernel throttle the writer
// and reclaim page cache first. Measured on metal (1 GB session, 2026-12-04):
// with memory.high unset a 1.5 GB write OOM-killed the VM; 8, 16, 24, 32
// and 64 MB below memory.max it completed in 13-15 s, peaking 1 MB under
// memory.max at 8 and 20 MB under at 24. Filling guest RAM three times over
// took 4-7 s with no trend across the gaps: the guest's own pages stay
// charged, and memory.high only bites on new page cache. It costs no RAM.
const sandboxMemoryHighGapMB = api.AppVMHeadroomMB

// setSandboxMemoryHigh writes the session VM's memory.high just below its
// memory.max.
func setSandboxMemoryHigh(l Lease) error {
	if l.MemoryMaxMiB < 1 || l.IsBuilder {
		return nil
	}
	scope := filepath.Join(cgroupRoot, tenantCgroupParent(l), PerInstanceScope(l.Instance))
	max := int64(api.AppVMMemoryMaxMB(l.MemoryMaxMiB))
	if max <= sandboxMemoryHighGapMB {
		return fmt.Errorf("fcvm: memory.max %d MB leaves no room for memory.high", max)
	}
	return writeMemoryHighAt(scope, (max-sandboxMemoryHighGapMB)<<20)
}

func writeMemoryHighAt(scope string, bytes int64) error {
	path := filepath.Join(scope, "memory.high")
	if err := os.WriteFile(path, []byte(strconv.FormatInt(bytes, 10)+"\n"), 0o644); err != nil {
		return fmt.Errorf("fcvm: cgroup: write %s: %w", path, err)
	}
	return nil
}

// readMemoryHigh reports a scope's memory.high in bytes, and false when it
// is "max" (unset) or unreadable.
func readMemoryHigh(scope string) (int64, bool) {
	//nolint:forbidigo // vmmd's own cgroup scope
	raw, err := os.ReadFile(filepath.Join(scope, "memory.high"))
	if err != nil {
		return 0, false
	}
	v, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}
