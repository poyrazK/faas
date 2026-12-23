//go:build linux

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
)

// Agent context drives (ADR-20261027090019 §3). The source image, and the
// dependency image when the run has one, are read-only block devices shared
// by every run of the context version on the node. guest-init mounts them
// read-only and overlays source over dependencies at the run's working
// directory, so node_modules and the like appear at their in-repository
// paths. Writes land in the run's own layer drive and never reach an image.
// A context's package image, when it has one, is mounted read-only at
// /context.
const (
	agentContextRoot = "/run/gregale/context"
	// agentContextScratchDir holds the overlay's upper and work directories
	// on the run's layer filesystem.
	agentContextScratchDir = ".gregale-context"
)

// mountAgentContext mounts the context drives and the overlay at the
// working directory.
func mountAgentContext(c agentrunproto.Context) error {
	pmem := bootRootOnPmem()
	images := []struct {
		name  string
		drive int
	}{{"src", agentrunproto.ContextSourceDrive}}
	if c.Deps {
		images = append(images, struct {
			name  string
			drive int
		}{"deps", agentrunproto.ContextDepsDrive})
	}
	for _, img := range images {
		dir := filepath.Join(agentContextRoot, img.name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create %s: %w", dir, err)
		}
		// noload: the device is read-only, so the journal is never replayed.
		flags := uintptr(syscall.MS_RDONLY | syscall.MS_NOSUID | syscall.MS_NODEV)
		if err := syscall.Mount(blkDriveDevice(img.drive, pmem), dir, "ext4", flags, "noload"); err != nil {
			return fmt.Errorf("mount context %s image: %w", img.name, err)
		}
	}
	// An overlay's upper cannot sit on the guest's own overlay root, so the
	// run's layer filesystem is mounted once more and holds it directly.
	scratch := filepath.Join(agentContextRoot, "scratch")
	if err := os.MkdirAll(scratch, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", scratch, err)
	}
	if err := syscall.Mount(layerDevice(), scratch, "ext4", syscall.MS_NOSUID|syscall.MS_NODEV, ""); err != nil {
		return fmt.Errorf("mount context scratch: %w", err)
	}
	upper := filepath.Join(scratch, agentContextScratchDir, "upper")
	work := filepath.Join(scratch, agentContextScratchDir, "work")
	for _, dir := range []string{upper, work, agentWorkDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create %s: %w", dir, err)
		}
	}
	opts := "lowerdir=" + agentContextLower(agentContextRoot, c.Deps) + ",upperdir=" + upper + ",workdir=" + work
	if err := syscall.Mount("overlay", agentWorkDir, "overlay", syscall.MS_NOSUID|syscall.MS_NODEV, opts); err != nil {
		return fmt.Errorf("mount context overlay: %w", err)
	}
	if !c.Packages {
		return nil
	}
	// The package image (ADR-20261218233807 §2) is text to read: nothing
	// in it runs, and guest-init writes nothing there.
	if err := os.MkdirAll(agentrunproto.ContextMount, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", agentrunproto.ContextMount, err)
	}
	flags := uintptr(syscall.MS_RDONLY | syscall.MS_NOSUID | syscall.MS_NODEV | syscall.MS_NOEXEC)
	if err := syscall.Mount(blkDriveDevice(c.PackagesDrive(), pmem), agentrunproto.ContextMount, "ext4", flags, "noload"); err != nil {
		return fmt.Errorf("mount context package image: %w", err)
	}
	return nil
}
