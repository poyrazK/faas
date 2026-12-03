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
// memory.high sits (ADR-20261027090013 amendment "workspace disk").
//
// The guest's disk writes reach drive1 through the host page cache, which
// the kernel charges to the VM's cgroup. memory.max leaves only the VM's
// overhead above guest RAM, so once the guest's own page cache has touched
// all of its RAM, a write of a few hundred MB pushes the cgroup to
// memory.max and the kernel OOM-kills Firecracker. Measured on metal: a
// 1 GB session died 5 s into a 1.5 GB write, and 256 MB more memory.max did
// not save it. With memory.high 64 MB below memory.max the kernel throttles
// the writer and reclaims page cache first: 1.5 GB and 3 GB writes completed
// at about 110 MB/s, peaking 50 MB under memory.max. It costs no RAM.
const sandboxMemoryHighGapMB = 64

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
