package fcvm

import (
	"os"
	"path/filepath"
	"testing"
)

// adr: 20261209094558 §2.4 — vmmd removes, as it starts, every named volume
// read copy and its backup clone a previous process left, and nothing else.
func TestSandboxVolumesRemovePrefixed(t *testing.T) {
	root := t.TempDir()
	const acct = "11111111-1111-1111-1111-111111111111"
	dir := filepath.Join(root, acct)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	gone := []string{"ro-ver-1.ext4", "ro-ver-1.ext4.backup-base-ver-1", "ro-empty-vol-1.ext4", "ro-ver-2.ext4.backup-pending-x"}
	kept := []string{"sbx-1.ext4", "vol-1.ext4", "vol-1.ext4.backup-base-b1", "ro-notes.txt"}
	for _, name := range append(append([]string{}, gone...), kept...) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	v := NewSandboxVolumes(root)
	n, err := v.RemovePrefixed("ro-")
	if err != nil || n != 2 {
		t.Fatalf("removed = %d, %v; want 2 volumes", n, err)
	}
	for _, name := range gone {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Errorf("%s is still there", name)
		}
	}
	for _, name := range kept {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s was removed: %v", name, err)
		}
	}
	if _, err := v.RemovePrefixed("../"); err == nil {
		t.Fatal("an unsafe prefix was accepted")
	}
}
