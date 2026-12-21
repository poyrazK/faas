// adr: 20261205174347 — a VM's charge is its guest memory (anon + shmem +
// zswap pool), never the host page cache memory.current also counts.
package leakcheck

import (
	"maps"
	"os"
	"path/filepath"
	"testing"
)

func TestChargeBytesAt(t *testing.T) {
	root := t.TempDir()
	write := func(instance, stat string) {
		t.Helper()
		dir := filepath.Join(root, "faas-tenant-scale.slice", instance)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if stat != "" {
			if err := os.WriteFile(filepath.Join(dir, "memory.stat"), []byte(stat), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	// A worked session: 540 MB anon, 450 MB host page cache.
	write("sandbox-worked", "anon 566231040\nfile 471859200\nkernel 4194304\nshmem 1048576\nzswap 0\nzswapped 0\n")
	// A compressed one: its pool counts, the uncompressed size does not.
	write("sandbox-compressed", "anon 0\nfile 0\nshmem 0\nzswap 54525952\nzswapped 160432128\n")
	// A restored one: guest pages it only read are mapped file pages.
	// Frozen with 100 MB the compressed pool refused: unmapped swap cache,
	// on the anon LRU and in no mapped counter.
	write("sandbox-incompressible", "anon 0\nfile 0\nshmem 0\nzswap 20971520\nzswapped 83886080\nactive_anon 0\ninactive_anon 104857600\nswapcached 104857600\n")
	// Running: the LRU lists and the mapped counters agree, counted once.
	write("sandbox-running", "anon 52428800\nshmem 1048576\nactive_anon 41943040\ninactive_anon 11534336\nzswap 0\n")
	write("sandbox-restored", "anon 52428800\nfile 734003200\nfile_mapped 629145600\nshmem 0\nzswap 0\n")
	write("sandbox-no-stat", "")
	write("sandbox-malformed", "anon lots\n")
	write("sandbox-no-anon", "file 4096\n")

	got := chargeBytesAt(root)
	if want := int64(566231040 + 1048576); got["sandbox-worked"] != want {
		t.Errorf("worked = %d, want %d (anon + shmem, no file)", got["sandbox-worked"], want)
	}
	if want := int64(54525952); got["sandbox-compressed"] != want {
		t.Errorf("compressed = %d, want %d (the zswap pool)", got["sandbox-compressed"], want)
	}
	if want := int64(104857600 + 20971520); got["sandbox-incompressible"] != want {
		t.Errorf("incompressible = %d, want %d (swap cache on the anon LRU + the zswap pool)", got["sandbox-incompressible"], want)
	}
	if want := int64(52428800 + 1048576); got["sandbox-running"] != want {
		t.Errorf("running = %d, want %d (anon + shmem once, not also the LRU lists)", got["sandbox-running"], want)
	}
	if want := int64(52428800 + 629145600); got["sandbox-restored"] != want {
		t.Errorf("restored = %d, want %d (anon + file_mapped, no unmapped file)", got["sandbox-restored"], want)
	}
	for _, id := range []string{"sandbox-no-stat", "sandbox-malformed", "sandbox-no-anon"} {
		if _, ok := got[id]; ok {
			t.Errorf("%s reported %d, want it left out", id, got[id])
		}
	}
}

// TenantMemory must answer exactly what the two separate readings do.
func TestTenantMemoryAtMatchesSeparateReadings(t *testing.T) {
	root := t.TempDir()
	for instance, files := range map[string]map[string]string{
		"sandbox-both":     {"memory.current": "1048576\n", "memory.stat": "anon 4096\nshmem 0\nzswap 0\n"},
		"sandbox-no-stat":  {"memory.current": "2097152\n"},
		"sandbox-stat":     {"memory.stat": "anon 8192\n"},
		"sandbox-neither":  {},
		"faas-plain-scope": {"memory.current": "512\n", "memory.stat": "anon 512\n"},
	} {
		dir := filepath.Join(root, "faas-tenant-pro.slice", instance)
		if instance == "faas-plain-scope" {
			dir = filepath.Join(root, instance)
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, body := range files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	resident, charge := tenantMemoryAt(root)
	if want := residentBytesAt(root); !maps.Equal(resident, want) {
		t.Errorf("resident = %v, want %v", resident, want)
	}
	if want := chargeBytesAt(root); !maps.Equal(charge, want) {
		t.Errorf("charge = %v, want %v", charge, want)
	}
	if len(resident) != 3 || len(charge) != 3 {
		t.Errorf("resident %d, charge %d rows, want 3 each", len(resident), len(charge))
	}
}
