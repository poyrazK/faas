package fcvm

// adr: 20261209094558 §2.4 — a session's named volumes are extra virtio-blk
// drives after its other drives: a writer's volume file bound into the jail
// read-write, never copied, as the workspace volume is; a reader's
// materialised version attached read-only, so Firecracker refuses the
// guest's writes. guest-init learns which drive mounts where from the boot
// argument gregale.volumes=<drive>:<mount path>:<rw|ro>,...: it mounts no
// drive it does not list there. A session with named volumes always cold
// boots, except a fork or checkpoint session restoring its source's capture
// with the same read-only versions (§2.5).

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	// DriveSandboxNamedVolumePrefix names a named volume's drive:
	// <prefix><position>.
	DriveSandboxNamedVolumePrefix = "sandbox-named-volume-"
	// SandboxNamedVolumesBootArg is the boot argument listing a session's
	// named volume drives.
	SandboxNamedVolumesBootArg = "gregale.volumes"
	// SandboxNamedVolumesMax bounds a session's named volumes, whatever the
	// plan says (api.SandboxVolumeAttachMax).
	SandboxNamedVolumesMax = 8
	// SandboxNamedVolumeMountPathMax bounds a mount path on the kernel
	// command line (api.SandboxVolumeMountPathMax).
	SandboxNamedVolumeMountPathMax = 96
)

// SandboxNamedVolumeDrive is one named volume a sandbox VM attaches.
type SandboxNamedVolumeDrive struct {
	// Path is the host file: a writer's node copy, or a reader's
	// materialised version.
	Path      string
	ReadOnly  bool
	MountPath string
}

func namedVolumeDriveID(position int) string {
	return DriveSandboxNamedVolumePrefix + strconv.Itoa(position)
}

// isNamedVolumeDrive reports a named volume's drive.
func isNamedVolumeDrive(id string) bool { return strings.HasPrefix(id, DriveSandboxNamedVolumePrefix) }

// namedVolumeImageName is a named volume's name inside the jail.
func namedVolumeImageName(driveID string) string { return driveID + ".ext4" }

// allNamedVolumesReadOnly reports drives a capture restore can carry.
func allNamedVolumesReadOnly(vols []SandboxNamedVolumeDrive) bool {
	for _, v := range vols {
		if !v.ReadOnly {
			return false
		}
	}
	return true
}

// validNamedVolumeDrives checks the drives the boot argument carries: each
// mount path absolute and short, without the argument's separators or
// whitespace.
func validNamedVolumeDrives(vols []SandboxNamedVolumeDrive) error {
	if len(vols) > SandboxNamedVolumesMax {
		return fmt.Errorf("fcvm: %d named volumes, at most %d", len(vols), SandboxNamedVolumesMax)
	}
	for _, v := range vols {
		switch {
		case v.Path == "":
			return fmt.Errorf("fcvm: named volume at %q has no file", v.MountPath)
		case len(v.MountPath) < 2 || v.MountPath[0] != '/' || len(v.MountPath) > SandboxNamedVolumeMountPathMax:
			return fmt.Errorf("fcvm: named volume mount path %q", v.MountPath)
		case strings.ContainsAny(v.MountPath, ",: \t\n\"\\\x00"):
			return fmt.Errorf("fcvm: named volume mount path %q holds a separator", v.MountPath)
		}
	}
	return nil
}

// namedVolumesBootArg encodes drives (drive number, as guest-init counts
// them: the base is 0) for the kernel command line.
func namedVolumesBootArg(drives []int, vols []SandboxNamedVolumeDrive) string {
	parts := make([]string, len(vols))
	for i, v := range vols {
		mode := "rw"
		if v.ReadOnly {
			mode = "ro"
		}
		parts[i] = strconv.Itoa(drives[i]) + ":" + v.MountPath + ":" + mode
	}
	return SandboxNamedVolumesBootArg + "=" + strings.Join(parts, ",")
}
