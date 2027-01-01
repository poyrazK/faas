package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// adr: 20261209094558 §2.4 — a sandbox session's named volumes are drives
// vmmd lists on the kernel command line as
// gregale.volumes=<drive>:<mount path>:<rw|ro>,...; guest-init mounts each
// one there, a reader's read-only, and mounts no drive the list does not
// name. A volume that does not mount fails the boot.

// namedVolumesBootArg is fcvm.SandboxNamedVolumesBootArg.
const namedVolumesBootArg = "gregale.volumes"

// namedVolumeMax is fcvm.SandboxNamedVolumesMax.
const namedVolumeMax = 8

// namedVolume is one named volume drive.
type namedVolume struct {
	drive     int
	mountPath string
	readOnly  bool
}

// volumesTakeE2BHome reports whether /home/user must be a directory of its
// own rather than the link to the user's home: a volume mounts at it, or
// volumes mount under both paths, where one would hide the other.
func volumesTakeE2BHome(vols []namedVolume) bool {
	var linked, home bool
	for _, v := range vols {
		if v.mountPath == sandboxE2BHome {
			return true
		}
		linked = linked || strings.HasPrefix(v.mountPath, sandboxE2BHome+"/")
		home = home || v.mountPath == sandboxHome || strings.HasPrefix(v.mountPath, sandboxHome+"/")
	}
	return linked && home
}

// linkE2BHome makes link point to home: E2B's sandboxes have the user's home
// at /home/user, and code written for them names it (ADR-20270101094500). An
// image's own directory there stays. Without want it removes the link an
// image saved from a session brings, so a volume does not mount through it.
func linkE2BHome(link, home string, want bool) error {
	if want {
		//nolint:forbidigo // a fixed guest path guest-init owns
		if err := os.Symlink(home, link); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		return nil
	}
	//nolint:forbidigo // a fixed guest path guest-init owns
	if target, err := os.Readlink(link); err == nil && target == home {
		//nolint:forbidigo // a fixed guest path guest-init owns
		return os.Remove(link)
	}
	// Absent, or the image's own.
	return nil
}

// parseNamedVolumes reads the named volumes from a kernel command line;
// none when it carries no list.
func parseNamedVolumes(cmdline string) ([]namedVolume, error) {
	var list string
	for _, field := range strings.Fields(cmdline) {
		if v, ok := strings.CutPrefix(field, namedVolumesBootArg+"="); ok {
			list = v
		}
	}
	if list == "" {
		return nil, nil
	}
	parts := strings.Split(list, ",")
	if len(parts) > namedVolumeMax {
		return nil, fmt.Errorf("%d named volumes, at most %d", len(parts), namedVolumeMax)
	}
	out := make([]namedVolume, 0, len(parts))
	seen := map[int]bool{}
	for _, p := range parts {
		f := strings.Split(p, ":")
		if len(f) != 3 {
			return nil, fmt.Errorf("named volume %q is not drive:path:mode", p)
		}
		drive, err := strconv.Atoi(f[0])
		// Drives 0 and 1 are the base and the layer.
		if err != nil || drive < 2 || drive > 25 || seen[drive] {
			return nil, fmt.Errorf("named volume drive %q", f[0])
		}
		seen[drive] = true
		path := f[1]
		if len(path) < 2 || path[0] != '/' || strings.Contains(path, "..") {
			return nil, fmt.Errorf("named volume mount path %q", path)
		}
		var ro bool
		switch f[2] {
		case "rw":
		case "ro":
			ro = true
		default:
			return nil, fmt.Errorf("named volume mode %q", f[2])
		}
		out = append(out, namedVolume{drive: drive, mountPath: path, readOnly: ro})
	}
	return out, nil
}

// namedVolumeDrive reports whether drive is one of vols.
func namedVolumeDrive(vols []namedVolume, drive int) bool {
	for _, v := range vols {
		if v.drive == drive {
			return true
		}
	}
	return false
}
