//go:build linux

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestClearStalePostmaster(t *testing.T) {
	dir := t.TempDir()
	if err := clearStalePostmaster(dir); err != nil {
		t.Fatalf("without a lock file: %v", err)
	}
	pid := filepath.Join(dir, postmasterPIDFile)
	if err := os.WriteFile(pid, []byte("569\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := clearStalePostmaster(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pid); !os.IsNotExist(err) {
		t.Fatalf("the crashed postmaster's lock file stayed: %v", err)
	}
}

func TestRevertLinkedCluster(t *testing.T) {
	dir := t.TempDir()
	control := filepath.Join(dir, "global", "pg_control")
	if err := os.MkdirAll(filepath.Dir(control), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(control, []byte("old cluster"), 0o600); err != nil {
		t.Fatal(err)
	}
	if back, err := revertLinkedCluster(dir); err != nil || back {
		t.Fatalf("a cluster never linked: %v, %v", back, err)
	}
	if err := os.Rename(control, control+".old"); err != nil {
		t.Fatal(err)
	}
	if back, err := revertLinkedCluster(dir); err != nil || !back {
		t.Fatalf("a linked cluster: %v, %v", back, err)
	}
	if got, err := os.ReadFile(control); err != nil || string(got) != "old cluster" {
		t.Fatalf("pg_control = %q, %v", got, err)
	}
}
