package fcvm

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// setVMMemoryHigh writes an app, job or sandbox VM's memory.high: its billed
// RAM, plan + 8 MB, api.AppVMHeadroomMB below memory.max (ADR-20261027090013
// amendment "workspace disk"; app VMs since ADR-20261116191801 amendment "app
// memory.high"). Database VMs set the same (ADR-1027). Builders keep none:
// their fence is the build slice's.
//
// The guest's disk writes reach its drives through the host page cache,
// which the kernel charges to the VM's cgroup. memory.max leaves only the
// VM's overhead above guest RAM, so once the guest has touched all of its
// RAM, a write of a few hundred MB pushes the cgroup to memory.max and the
// kernel OOM-kills Firecracker. memory.high makes the kernel throttle the
// writer and reclaim page cache first. It costs no RAM.
//
// The kernel throttles by the overshoot relative to memory.high and skips
// delays under 10 ms, so it does not slow a VM less than about 1.25% over.
// The headroom therefore scales with the VM's RAM: a fixed 24 MB is 1.2% of
// 2 GB, and such VMs reached memory.max unthrottled.
func setVMMemoryHigh(l Lease) error {
	if l.MemoryMaxMiB < 1 || l.IsBuilder {
		return nil
	}
	scope := filepath.Join(cgroupRoot, tenantCgroupParent(l), PerInstanceScope(l.Instance))
	return writeMemoryHighAt(scope, int64(api.BillableRAMMB(l.MemoryMaxMiB))<<20)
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
