package vmmdgrpc

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSandboxReclaimGate(t *testing.T) {
	const mib = 1 << 20
	stat := func(t *testing.T, body string) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "memory.stat")
		if body != "" {
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		saved := tenantMemoryStatPath
		tenantMemoryStatPath = path
		t.Cleanup(func() { tenantMemoryStatPath = saved })
	}
	// 300 MiB charged: page cache (file, inactive_file) is not counted.
	const charged300 = "anon 209715200\nfile 943718400\nshmem 10485760\nfile_mapped 41943040\nzswap 52428800\ninactive_file 838860800\n"
	cases := []struct {
		name      string
		reclaim   bool
		watermark int
		ceilingMB int
		stat      string
		want      bool
	}{
		{"reclaim off never reclaims", false, 0, 1000, charged300, false},
		{"no watermark reclaims on every freeze", true, 0, 1000, charged300, true},
		{"below the watermark only pauses", true, 60, 1000, charged300, false},
		{"at the watermark reclaims", true, 30, 1000, charged300, true},
		{"above the watermark reclaims", true, 60, 400, charged300, true},
		{"an unreadable node reclaims", true, 60, 1000, "", true},
		{"a malformed stat reclaims", true, 60, 1000, "anon lots\nshmem 1\nfile_mapped 1\n", true},
		{"no ceiling reclaims", true, 60, 0, charged300, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stat(t, tc.stat)
			s := (&Server{}).WithSandboxFreezeReclaim(tc.reclaim).WithSandboxReclaimWatermark(tc.watermark, tc.ceilingMB)
			if got := s.sandboxReclaimNow(); got != tc.want {
				t.Fatalf("sandboxReclaimNow = %v, want %v", got, tc.want)
			}
		})
	}
	stat(t, charged300)
	if got, ok := tenantChargedBytes(); !ok || got != 300*mib {
		t.Fatalf("tenantChargedBytes = %d, %v; want %d", got, ok, 300*mib)
	}
	// A kernel without zswap reports no zswap line.
	stat(t, "anon 1048576\nshmem 0\nfile_mapped 0\n")
	if got, ok := tenantChargedBytes(); !ok || got != mib {
		t.Fatalf("tenantChargedBytes without zswap = %d, %v", got, ok)
	}
}
