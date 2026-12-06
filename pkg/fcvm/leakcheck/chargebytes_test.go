// adr: 20261205174347 — a VM's charge is its guest memory (anon + shmem +
// zswap pool), never the host page cache memory.current also counts.
package leakcheck

import (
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
	if want := int64(52428800 + 629145600); got["sandbox-restored"] != want {
		t.Errorf("restored = %d, want %d (anon + file_mapped, no unmapped file)", got["sandbox-restored"], want)
	}
	for _, id := range []string{"sandbox-no-stat", "sandbox-malformed", "sandbox-no-anon"} {
		if _, ok := got[id]; ok {
			t.Errorf("%s reported %d, want it left out", id, got[id])
		}
	}
}
