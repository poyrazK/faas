//go:build linux

package main

// adr: 20261228093500 §4 — a job's named volumes: the versions it reads and
// the private copy it writes. vmmd stores that copy as a new version once the
// host has a successful exit, so the copy is whole and unmounted before the
// exit is sent.

import (
	"errors"
	"fmt"
	"log/slog"
	"os"

	"golang.org/x/sys/unix"
)

// mountJobVolumes mounts the volumes this boot lists; a job never starts
// without one it was given.
func mountJobVolumes(m JobManifest, log *slog.Logger) error {
	vols, err := bootNamedVolumes()
	if err != nil {
		return err
	}
	if len(vols) != m.Volumes {
		return fmt.Errorf("%d volumes attached, the job has %d", len(vols), m.Volumes)
	}
	return mountNamedVolumes(log)
}

// sealJobVolumes writes what the job wrote to its volume's drive. If that
// fails, a success is not one: part of the output is lost.
func sealJobVolumes(p JobExitPayload, log *slog.Logger) JobExitPayload {
	vols, err := bootNamedVolumes()
	for _, v := range vols {
		if !v.readOnly {
			err = errors.Join(err, sealVolume(v.mountPath))
		}
	}
	if err != nil {
		log.Error("runJob: volume not written", "err", err)
		if p.ErrorClass == "succeeded" {
			p.ExitCode, p.ErrorClass, p.OutputManifest = 75, "infra", nil
		}
	}
	return p
}

// sealVolume flushes the filesystem at path, reporting write errors, and
// unmounts it. A process that outlived the job keeps it busy; it then turns
// read-only, or the volume is refused.
func sealVolume(path string) error {
	//nolint:forbidigo // a mount point vmmd validated
	dir, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open volume %s: %w", path, err)
	}
	err = errors.Join(unix.Syncfs(int(dir.Fd())), dir.Close())
	if err != nil {
		return fmt.Errorf("sync volume %s: %w", path, err)
	}
	if unix.Unmount(path, 0) == nil {
		return nil
	}
	if err := unix.Mount("", path, "", unix.MS_REMOUNT|unix.MS_RDONLY, ""); err != nil {
		return fmt.Errorf("close volume %s: %w", path, err)
	}
	return nil
}
