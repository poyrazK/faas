//go:build linux

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveGuestPathFollowsSymlinks(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "run"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "var"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "run"), filepath.Join(root, "var/run")); err != nil {
		t.Fatal(err)
	}
	for target, want := range map[string]string{
		filepath.Join(root, "var/run"):           filepath.Join(root, "run"),
		filepath.Join(root, "var/run/app/cache"): filepath.Join(root, "run/app/cache"),
		filepath.Join(root, "new/dir"):           filepath.Join(root, "new/dir"),
	} {
		got, err := resolveGuestPath(target)
		if err != nil || got != want {
			t.Errorf("resolveGuestPath(%s) = %q, %v; want %q", target, got, err, want)
		}
	}
}
