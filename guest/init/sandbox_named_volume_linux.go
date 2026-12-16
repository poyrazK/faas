//go:build linux

package main

import (
	"fmt"
	"log/slog"
	"os"
	"sync"

	"golang.org/x/sys/unix"
)

// bootNamedVolumes are the named volumes this boot's command line lists.
var bootNamedVolumes = sync.OnceValues(func() ([]namedVolume, error) {
	cmdline, err := os.ReadFile("/proc/cmdline")
	if err != nil {
		return nil, fmt.Errorf("read kernel command line: %w", err)
	}
	return parseNamedVolumes(string(cmdline))
})

// mountNamedVolumes mounts the session's named volumes at their paths: a
// writer's read-write, a reader's read-only without replaying the journal
// (the device is read-only).
func mountNamedVolumes(log *slog.Logger) error {
	vols, err := bootNamedVolumes()
	if err != nil {
		return err
	}
	for _, v := range vols {
		dev := blkDriveDevice(v.drive, bootRootOnPmem())
		//nolint:forbidigo // a mount point vmmd validated, made before the session's commands run
		if err := os.MkdirAll(v.mountPath, 0o755); err != nil {
			return fmt.Errorf("named volume mount point %s: %w", v.mountPath, err)
		}
		flags, data := uintptr(unix.MS_NOATIME|unix.MS_NODEV|unix.MS_NOSUID), ""
		if v.readOnly {
			flags |= unix.MS_RDONLY
			data = "noload"
		}
		if err := unix.Mount(dev, v.mountPath, "ext4", flags, data); err != nil {
			return fmt.Errorf("mount named volume %s at %s: %w", dev, v.mountPath, err)
		}
		log.Info("sandbox: named volume mounted", "device", dev, "path", v.mountPath, "read_only", v.readOnly)
	}
	return nil
}
