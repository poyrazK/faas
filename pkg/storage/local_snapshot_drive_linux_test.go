// adr: 633
package storage

import (
	"bytes"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestLocalSnapshotDriveRoutedAppLayer(t *testing.T) {
	apps := newTestBackend(t)
	fc := newTestBackend(t)
	router, err := NewPrefixRouter(map[string]StorageBackend{"apps/": apps}, fc)
	if err != nil {
		t.Fatal(err)
	}
	const key = "apps/demo/dep.ext4"
	drive := make([]byte, 8<<20)
	copy(drive[4096:], "app")
	if err := router.Put(t.Context(), key, bytes.NewReader(drive)); err != nil {
		t.Fatal(err)
	}
	// The route strips apps/ on disk, while the writer still sees an app
	// layer. A read through the public key must return every logical byte.
	assertSparseDrive(t, filepath.Join(apps.Root(), "demo/dep.ext4"))
	if got := mustReadAllBytes(t, router, key); !bytes.Equal(got, drive) {
		t.Fatal("routed app layer differs from its source")
	}
}

// A fully written guest drive can contain mostly zeros. Sharing its extents
// alone only defers the disk cost until the frozen source disappears.
func TestLocalSnapshotDriveRetainsOnlyData(t *testing.T) {
	be := newTestBackend(t)
	src, err := os.CreateTemp(be.Root(), "frozen-*")
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	drive := make([]byte, 8<<20)
	copy(drive, "header")
	copy(drive[3<<20:], "guest state")
	drive[len(drive)-1] = 1
	if _, err := src.WriteAt(drive, 0); err != nil {
		t.Fatal(err)
	}
	if err := src.Sync(); err != nil {
		t.Fatal(err)
	}
	if err := be.Put(t.Context(), localDriveKey, WithDriveDeltaBase(src, "apps/dep.ext4")); err != nil {
		t.Fatal(err)
	}
	// Drop the source's blocks while keeping its descriptor open.
	if err := src.Truncate(0); err != nil {
		t.Fatal(err)
	}
	assertSparseDrive(t, filepath.Join(be.Root(), localDriveKey))
	if got := mustReadAllBytes(t, be, localDriveKey); !bytes.Equal(got, drive) {
		t.Fatal("published drive differs from frozen bytes after truncating source")
	}
}

func assertSparseDrive(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if allocated := info.Sys().(*syscall.Stat_t).Blocks * 512; allocated > 1<<20 {
		t.Fatalf("published %s retained %d bytes for at most three data pages", path, allocated)
	}
}

// Run with TMPDIR on XFS (reflink=1). Probe support separately so a regression
// in Put cannot turn the assertion into a skip.
func TestLocalSnapshotDriveSharesBlocks(t *testing.T) {
	be := newTestBackend(t)
	src, err := os.CreateTemp(be.Root(), "frozen-*")
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	drive := bytes.Repeat([]byte{0x77}, 1<<20)
	clear(drive[4096 : len(drive)-4096])
	if _, err := src.WriteAt(drive, 0); err != nil {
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
