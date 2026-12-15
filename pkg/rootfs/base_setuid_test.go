package rootfs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// adr: 20261027090013 — the agent base gives app passwordless sudo (§10), so
// the base build restores setuid on the binaries a platform base names, and
// only on root-owned files only root can write.
func TestApplyBaseSetuid(t *testing.T) {
	owner := uint32(os.Geteuid())
	tests := []struct {
		name    string
		setup   func(t *testing.T, root string)
		paths   []string
		owner   uint32
		wantErr string
	}{
		{
			name:  "restores setuid on an owner-only-writable file",
			setup: func(t *testing.T, root string) { writeSetuidFixture(t, root, "usr/bin/sudo", 0o755) },
			paths: []string{"/usr/bin/sudo"},
			owner: owner,
		},
		{
			name:    "missing file",
			setup:   func(t *testing.T, root string) {},
			paths:   []string{"/usr/bin/sudo"},
			owner:   owner,
			wantErr: "no such file",
		},
		{
			name: "symlink",
			setup: func(t *testing.T, root string) {
				writeSetuidFixture(t, root, "usr/bin/real", 0o755)
				if err := os.Symlink("real", filepath.Join(root, "usr/bin/sudo")); err != nil {
					t.Fatal(err)
				}
			},
			paths:   []string{"/usr/bin/sudo"},
			owner:   owner,
			wantErr: "not a regular file",
		},
		{
			name: "symlinked parent",
			setup: func(t *testing.T, root string) {
				writeSetuidFixture(t, root, "elsewhere/sudo", 0o755)
				if err := os.MkdirAll(filepath.Join(root, "usr"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("../elsewhere", filepath.Join(root, "usr/bin")); err != nil {
					t.Fatal(err)
				}
			},
			paths:   []string{"/usr/bin/sudo"},
			owner:   owner,
			wantErr: "is a symlink",
		},
		{
			name:    "group-writable file",
			setup:   func(t *testing.T, root string) { writeSetuidFixture(t, root, "usr/bin/sudo", 0o775) },
			paths:   []string{"/usr/bin/sudo"},
			owner:   owner,
			wantErr: "writable",
		},
		{
			name:    "wrong owner",
			setup:   func(t *testing.T, root string) { writeSetuidFixture(t, root, "usr/bin/sudo", 0o755) },
			paths:   []string{"/usr/bin/sudo"},
			owner:   owner + 1,
			wantErr: "owned by uid",
		},
		{
			name:    "relative path",
			setup:   func(t *testing.T, root string) {},
			paths:   []string{"usr/bin/sudo"},
			owner:   owner,
			wantErr: "clean absolute",
		},
		{
			name:    "escaping path",
			setup:   func(t *testing.T, root string) {},
			paths:   []string{"/usr/../../etc/shadow"},
			owner:   owner,
			wantErr: "clean absolute",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			tc.setup(t, root)
			err := applyBaseSetuid(root, tc.paths, tc.owner)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want it to mention %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("applyBaseSetuid: %v", err)
			}
			fi, err := os.Stat(filepath.Join(root, "usr/bin/sudo"))
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode()&os.ModeSetuid == 0 || fi.Mode().Perm() != 0o755 {
				t.Fatalf("mode = %v, want setuid 0755", fi.Mode())
			}
		})
	}
}

// adr: 20261027090013 — no setuid paths leaves the tree as extracted.
func TestApplyBaseSetuidNoPaths(t *testing.T) {
	root := t.TempDir()
	writeSetuidFixture(t, root, "usr/bin/sudo", 0o755)
	if err := applyBaseSetuid(root, nil, 0); err != nil {
		t.Fatalf("applyBaseSetuid: %v", err)
	}
	fi, err := os.Stat(filepath.Join(root, "usr/bin/sudo"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSetuid != 0 {
		t.Fatalf("mode = %v, want no setuid", fi.Mode())
	}
}

func writeSetuidFixture(t *testing.T, root, rel string, perm os.FileMode) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("bin"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, perm); err != nil {
		t.Fatal(err)
	}
}
