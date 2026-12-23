package leakcheck

import (
	"bufio"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// ChargeBytes is each running VM's guest memory, its anonymous and shmem
// pages (see readChargeBytes) + file_mapped + zswap pool bytes from its
// cgroup's memory.stat (ADR-20261205174347 §4 and amendment 4),
// keyed like ResidentBytes. It leaves out the host page cache of the VM's
// drives that memory.current counts, which is reclaimable and unmapped
// (Firecracker reads drives with pread), and keeps the compressed pool of a
// frozen guest whose pages went to zswap. file_mapped holds the guest
// memory of a VM restored from a snapshot that it has read but not written:
// the restore maps the snapshot file privately, so those pages are file
// pages, not anon. A scope whose memory.stat
// cannot be read is left out. The boolean is false on non-Linux hosts.
func ChargeBytes() (map[string]int64, bool) {
	if runtime.GOOS != "linux" {
		return nil, false
	}
	return chargeBytesAt("/sys/fs/cgroup/faas.slice/faas-tenant.slice"), true
}

func chargeBytesAt(root string) map[string]int64 {
	scopes := listTenantScopesAt(root)
	out := make(map[string]int64, len(scopes))
	for _, scope := range scopes {
		b, ok := readChargeBytes(filepath.Join(scope, "memory.stat"))
		if ok {
			out[filepath.Base(scope)] = b
		}
	}
	return out
}

// StatCharge is the charge a cgroup's memory.stat at path shows, as
// readChargeBytes sums it.
func StatCharge(path string) (int64, bool) {
	return readChargeBytes(path)
}

// readChargeBytes sums memory.stat's anonymous and shmem pages, file_mapped
// and zswap. ok is false when the file cannot be read or has no anon line.
//
// Anonymous and shmem pages are the larger of anon + shmem and active_anon +
// inactive_anon. The first counts mapped pages only. A frozen guest's pages
// that the compressed pool refused (incompressible data: a downloaded
// archive in the guest's page cache) stay in memory as unmapped swap cache,
// because the tenant slice has no swap device to write them to
// (memory.zswap.writeback=0); only the anon LRU lists count those. A session
// frozen with a 100 MB file of random bytes cached read 20 MB by anon +
// shmem + zswap and held 129 MB (EC2 box, 2026-12-20; ADR-20261205174347
// amendment 4).
func readChargeBytes(path string) (int64, bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer func() { _ = f.Close() }()
	var mapped, lru, rest int64
	sawAnon := false
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		key, value, ok := strings.Cut(sc.Text(), " ")
		if !ok {
			continue
		}
		var into *int64
		switch key {
		case "anon", "shmem":
			into = &mapped
		case "active_anon", "inactive_anon":
			into = &lru
		case "file_mapped", "zswap":
			into = &rest
		default:
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err != nil {
			return 0, false
		}
		*into += n
		sawAnon = sawAnon || key == "anon"
	}
	if sc.Err() != nil || !sawAnon {
		return 0, false
	}
	return max(mapped, lru) + rest, true
}

// TenantMemory is ResidentBytes and ChargeBytes from one listing of the
// tenant slice. vmmd's Stats handler answers schedd five times a second, and
// listing the slice was the larger half of each of the two readings (a
// quarter of vmmd's idle CPU on a production compute node, 2026-12-20).
func TenantMemory() (resident, charge map[string]int64, ok bool) {
	if runtime.GOOS != "linux" {
		return nil, nil, false
	}
	resident, charge = tenantMemoryAt("/sys/fs/cgroup/faas.slice/faas-tenant.slice")
	return resident, charge, true
}

func tenantMemoryAt(root string) (resident, charge map[string]int64) {
	scopes := listTenantScopesAt(root)
	resident = make(map[string]int64, len(scopes))
	charge = make(map[string]int64, len(scopes))
	for _, scope := range scopes {
		name := filepath.Base(scope)
		// A scope listed but unreadable is being destroyed: left out, as
		// in residentBytesAt and chargeBytesAt.
		if b, err := readCgroupInt(filepath.Join(scope, "memory.current")); err == nil {
			resident[name] = b
		}
		if b, ok := readChargeBytes(filepath.Join(scope, "memory.stat")); ok {
			charge[name] = b
		}
	}
	return resident, charge
}
