//go:build linux

package main

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// guest-init is static and boots every sandbox rootfs. Re-executing it as
// gregale gives even full-rootfs custom images the same read-only command.
func installSandboxCLI() error {
	if err := os.MkdirAll(sandboxCLIBinDir, 0o755); err != nil {
		return err
	}
	// Create a new inode so an image-supplied link cannot redirect the mount.
	tmp, err := os.CreateTemp(sandboxCLIBinDir, ".gregale-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Close(); err != nil {
		return err
	}
	target := filepath.Join(sandboxCLIBinDir, "gregale")
	if err := os.Rename(tmp.Name(), target); err != nil {
		return err
	}
	if err := syscall.Mount("/oldroot/proc/self/exe", target, "", syscall.MS_BIND, ""); err != nil {
		return err
	}
	return linkSandboxCLI(target, sandboxDefaultPATH, "/usr/local/bin")
}

// A login shell may reset PATH. Add its compatibility link only when the
// image's standard PATH has no gregale executable.
func linkSandboxCLI(target, path, bin string) error {
	if lookCommand("gregale", []string{"PATH=" + path}) != "gregale" {
		return nil
	}
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return err
	}
	if err := os.Symlink(target, filepath.Join(bin, "gregale")); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

func dialSandboxCLIHost() (sandboxCLIConn, error) {
	return dialPlatformVsock(sandboxproto.CLIHostPort, "sandbox CLI")
}
