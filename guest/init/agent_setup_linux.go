//go:build linux

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
)

// A run with a setup image (ADR-20261231150500 §5) gets two overlays: the
// checkout and the harness's home, each with the image below and the run's own
// disk above. Everything the run writes, the checkout included, is then in the
// upper folders. So what the run changed is read from those: read from the
// overlay, every package would count as the run's.
const (
	agentSetupRoot = "/run/gregale/setup"
	// agentSetupScratchDir holds the upper and work folders on the run's disk.
	agentSetupScratchDir = ".gregale-setup"
)

// agentSetupLayers are the upper folders of a run's two overlays.
type agentSetupLayers struct{ repo, home string }

// mountAgentSetup mounts the setup image under the checkout and home. It runs
// before the checkout is unpacked, so the commit's files win over the image's.
func mountAgentSetup(home string) (agentSetupLayers, error) {
	image, scratch := filepath.Join(agentSetupRoot, "image"), filepath.Join(agentSetupRoot, "scratch")
	for _, dir := range []string{image, scratch} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return agentSetupLayers{}, fmt.Errorf("create %s: %w", dir, err)
		}
	}
	// noload: the device is read-only, so the journal is never replayed.
	flags := uintptr(syscall.MS_RDONLY | syscall.MS_NOSUID | syscall.MS_NODEV)
	if err := syscall.Mount(blkDriveDevice(agentrunproto.SetupDrive, bootRootOnPmem()), image, "ext4", flags, "noload"); err != nil {
		return agentSetupLayers{}, fmt.Errorf("mount the setup image: %w", err)
	}
	// An overlay's upper cannot sit on the guest's own overlay root.
	if err := syscall.Mount(layerDevice(), scratch, "ext4", syscall.MS_NOSUID|syscall.MS_NODEV, ""); err != nil {
		return agentSetupLayers{}, fmt.Errorf("mount setup scratch: %w", err)
	}
	return overlayAgentSetup(agentSetupRoot, filepath.Join(agentInputDir, agentrunproto.CheckoutDir), home)
}

// overlayAgentSetup lays root/image under repo and home, and root/scratch over
// them. What the agent's image has in home stays visible, below the setup's.
func overlayAgentSetup(root, repo, home string) (agentSetupLayers, error) {
	scratch := filepath.Join(root, "scratch", agentSetupScratchDir)
	// Closed to the harness: it may write only through the overlays.
	if err := os.MkdirAll(scratch, 0o700); err != nil {
		return agentSetupLayers{}, fmt.Errorf("create %s: %w", scratch, err)
	}
	imageHome := filepath.Join(root, "image-home")
	for _, dir := range []string{repo, home, imageHome} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return agentSetupLayers{}, fmt.Errorf("create %s: %w", dir, err)
		}
	}
	if err := syscall.Mount(home, imageHome, "", syscall.MS_BIND, ""); err != nil {
		return agentSetupLayers{}, fmt.Errorf("bind %s: %w", home, err)
	}
	image := filepath.Join(root, "image")
	layers := agentSetupLayers{repo: filepath.Join(scratch, "repo", "upper"), home: filepath.Join(scratch, "home", "upper")}
	for _, o := range []struct{ target, lower, upper string }{
		{repo, filepath.Join(image, agentrunproto.SetupRepo), layers.repo},
		{home, filepath.Join(image, agentrunproto.SetupHome) + ":" + imageHome, layers.home},
	} {
		work := filepath.Join(filepath.Dir(o.upper), "work")
		for _, dir := range []string{o.upper, work} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return agentSetupLayers{}, fmt.Errorf("create %s: %w", dir, err)
			}
		}
		// The overlay's root takes its owner from the upper folder.
		if err := os.Chown(o.upper, agentUID, agentUID); err != nil {
			return agentSetupLayers{}, fmt.Errorf("chown %s: %w", o.upper, err)
		}
		// Off: a renamed folder or a file with only a new owner would be in the
		// upper folder without its content.
		opts := "lowerdir=" + o.lower + ",upperdir=" + o.upper + ",workdir=" + work +
			",redirect_dir=off,metacopy=off"
		if err := syscall.Mount("overlay", o.target, "overlay", syscall.MS_NOSUID|syscall.MS_NODEV, opts); err != nil {
			return agentSetupLayers{}, fmt.Errorf("overlay %s: %w", o.target, err)
		}
	}
	return layers, nil
}
