// adr: 633
package storage

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// Run with TMPDIR on XFS (reflink=1). Probe support separately so a regression
// in Put cannot turn the assertion into a skip.
func TestLocalSnapshotDriveSharesBlocks(t *testing.T) {
	be := newTestBackend(t)
	src, err := os.CreateTemp(be.Root(), "frozen-*")
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	if _, err := src.WriteAt(bytes.Repeat([]byte{0x77}, 1<<20), 0); err != nil {
		t.Fatal(err)
	}
	if err := src.Sync(); err != nil {
		t.Fatal(err)
	}
	probe, err := os.CreateTemp(be.Root(), "probe-*")
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	if !cloneInto(probe, src) {
		t.Skip("test filesystem does not support FICLONE")
	}
	if n, ok := ExclusiveBytes(probe.Name()); !ok || n != 0 {
		t.Skip("test filesystem does not report shared extents")
	}
	if err := be.Put(t.Context(), localDriveKey, WithDriveDeltaBase(src, "apps/dep.ext4")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(be.Root(), localDriveKey)
	if n, ok := ExclusiveBytes(path); !ok || n != 0 {
		t.Fatalf("published drive has %d exclusive bytes (measured=%v), want 0", n, ok)
	}
}
