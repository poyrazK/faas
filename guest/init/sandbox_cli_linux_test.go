//go:build linux

package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestSandboxCLILinkRespectsImageExecutable(t *testing.T) {
	imageBin, loginBin := t.TempDir(), t.TempDir()
	path := loginBin + ":" + imageBin
	existing := filepath.Join(imageBin, "gregale")
	link := filepath.Join(loginBin, "gregale")
	target := sandboxCLIBinDir + "/gregale"

	if err := os.WriteFile(existing, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := linkSandboxCLI(target, path, loginBin); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(link); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("compatibility link would shadow the image's executable: %v", err)
	}
	if err := os.Remove(existing); err != nil {
		t.Fatal(err)
	}
	if err := linkSandboxCLI(target, path, loginBin); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(link); err != nil || got != target {
		t.Fatalf("login-shell fallback = %q, %v", got, err)
	}
}
