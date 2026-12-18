// adr: 633 — The writable drive stays private and keeps holes across filesystems.
package fcvm

import (
	"bytes"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// Put GOTMPDIR on the apps filesystem and TMPDIR on the jail filesystem
// to exercise the cross-device fallback. The test also works on one mount.
func TestStageWritablePreservesSparseLayer(t *testing.T) {
	src := filepath.Join(t.TempDir(), "app.ext4")
	root, err := os.MkdirTemp("", "test-writable-jail-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	const offset = 2 << 20
	layer := make([]byte, 8<<20)
	copy(layer[offset:], "application")
	file, err := os.Create(src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteAt(layer[offset:offset+4096], offset); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Truncate(int64(len(layer))); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	name, err := stageWritable(root, src, os.Getuid(), os.Getgid())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, name)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if allocated := info.Sys().(*syscall.Stat_t).Blocks * 512; allocated > 1<<20 {
		t.Fatalf("staged layer allocated %d bytes for one page", allocated)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, layer) {
		t.Fatalf("staged layer differs from source: %v", err)
	}
}
