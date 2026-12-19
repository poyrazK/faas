package vmmdgrpc

// Sandbox reclaim gate (ADR-20261205174347 §5.2, amendment 3).
//
// The idle freeze's squeeze and compression return a session's memory to the
// node, and cost for it: about two seconds of host CPU per freeze, and a
// first command after the thaw that reads its pages back out of the
// compressed pool. A node with memory to spare pays that for nothing. With a
// watermark set, vmmd squeezes and compresses only while the tenant slice's
// charged memory is at or above that share of the node's admission ceiling;
// below it a freeze only pauses, and running sessions are not squeezed.
// Sessions frozen below the watermark are compressed, without a squeeze (a
// paused guest cannot inflate its balloon), once the node rises above it.

import (
	"os"
	"strconv"
	"strings"
)

// tenantMemoryStatPath is faas-tenant.slice's memory.stat; a variable so
// tests can point it at a fixture.
var tenantMemoryStatPath = "/sys/fs/cgroup/faas.slice/faas-tenant.slice/memory.stat"

// WithSandboxReclaimWatermark sets the share of the admission ceiling, in
// percent, the tenant slice's charged memory must reach before sandbox
// sessions are squeezed and compressed. 0 reclaims on every freeze, as
// before the gate.
func (s *Server) WithSandboxReclaimWatermark(percent, admissionCeilingMB int) *Server {
	s.sandboxReclaimWatermarkPct = percent
	s.sandboxReclaimCeilingBytes = int64(admissionCeilingMB) << 20
	return s
}

// tenantChargedBytes is the memory the tenant slice holds that admission
// charges for (ADR-20261205174347 §4): anonymous, shmem and mapped file
// pages plus the compressed pool. Host page cache is left out, as it is
// from a session's charge.
func tenantChargedBytes() (int64, bool) {
	raw, err := os.ReadFile(tenantMemoryStatPath)
	if err != nil {
		return 0, false
	}
	var total int64
	seen := 0
	for _, line := range strings.Split(string(raw), "\n") {
		key, value, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		switch key {
		case "anon", "shmem", "file_mapped", "zswap":
			n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			if err != nil {
				return 0, false
			}
			total += n
			seen++
		}
	}
	// zswap is absent on a kernel built without it.
	return total, seen >= 3
}

// sandboxReclaimNow reports whether a sandbox session's freeze should
// squeeze and compress, and a running session be squeezed. An unreadable
// node reclaims: the gate must never leave a full node unreclaimed.
func (s *Server) sandboxReclaimNow() bool {
	if !s.sandboxFreezeReclaim {
		return false
	}
	if s.sandboxReclaimWatermarkPct <= 0 || s.sandboxReclaimCeilingBytes <= 0 {
		return true
	}
	charged, ok := tenantChargedBytes()
	if !ok {
		return true
	}
	return charged*100 >= s.sandboxReclaimCeilingBytes*int64(s.sandboxReclaimWatermarkPct)
}
