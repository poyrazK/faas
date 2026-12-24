//go:build linux || darwin

package storage

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func TestRunEnvironmentDirectoriesUnderPrivateUmask(t *testing.T) {
	if os.Getenv("GREGALE_ENVIRONMENT_UMASK_HELPER") != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestRunEnvironmentDirectoriesUnderPrivateUmask$")
		cmd.Env = append(os.Environ(), "GREGALE_ENVIRONMENT_UMASK_HELPER=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("private umask: %s %v", out, err)
		}
		return
	}
	old := syscall.Umask(0077)
	defer syscall.Umask(old)
	root := t.TempDir()
	backend, err := NewLocalStorageBackend(root)
	if err != nil {
		t.Fatal(err)
	}
	key := "run-environments/account/environment/attempt/image.tar"
	if err := backend.Put(context.Background(), key, strings.NewReader("immutable export")); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"run-environments", "run-environments/account", "run-environments/account/environment/attempt"} {
		info, err := os.Stat(filepath.Join(root, dir))
		if err != nil || info.Mode().Perm()&0070 != 0070 {
			t.Fatalf("group cannot reclaim %s: %v %v", dir, info, err)
		}
	}
	if err := backend.Delete(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "run-environments/account")); !os.IsNotExist(err) {
		t.Fatal("environment directory leaked", err)
	}
}

// builderd's unit sets RestrictSUIDSGID, which refuses any mode with setgid
// (ADR 20261022184951 amendment 2 has vmmd's case). The group access is what
// the other writer and the GC need, so plain 0770 must do.
func TestShareRunEnvironmentDirectoryWithoutSetgid(t *testing.T) {
	for _, tc := range []struct {
		name    string
		refuse  func(os.FileMode) bool
		want    []os.FileMode
		wantErr bool
	}{
		{"setgid allowed", func(os.FileMode) bool { return false }, []os.FileMode{0o770 | os.ModeSetgid}, false},
		{"setgid refused", func(m os.FileMode) bool { return m&os.ModeSetgid != 0 }, []os.FileMode{0o770 | os.ModeSetgid, 0o770}, false},
		{"not the owner", func(os.FileMode) bool { return true }, []os.FileMode{0o770 | os.ModeSetgid, 0o770}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []os.FileMode
			err := shareRunEnvironmentDirectory(func(mode os.FileMode) error {
				got = append(got, mode)
				if tc.refuse(mode) {
					return syscall.EPERM
				}
				return nil
			})
			if (err != nil) != tc.wantErr || (err != nil && !errors.Is(err, syscall.EPERM)) {
				t.Fatalf("err = %v, want error %v", err, tc.wantErr)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("modes tried = %v, want %v", got, tc.want)
			}
		})
	}
}
