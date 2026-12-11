package fcvm

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// TestNamedVolumeBoundsHoldThePlans: vmmd's and the boot argument's bounds
// fit every plan's (pkg/api/limits.go).
func TestNamedVolumeBoundsHoldThePlans(t *testing.T) {
	for i, n := range api.SandboxVolumeAttachMax {
		if n > SandboxNamedVolumesMax {
			t.Errorf("plan %d attaches %d named volumes; fcvm takes %d", i, n, SandboxNamedVolumesMax)
		}
	}
	if SandboxNamedVolumeMountPathMax != api.SandboxVolumeMountPathMax {
		t.Errorf("fcvm mount path bound %d, api %d", SandboxNamedVolumeMountPathMax, api.SandboxVolumeMountPathMax)
	}
}

// adr: 20261209094558 §2.4 — named volumes follow a session's other drives,
// a reader's read-only, and the boot argument names each drive's number as
// guest-init counts them, its mount path and its mode.

func TestColdBootConfigAttachesNamedVolumes(t *testing.T) {
	spec := ColdBootSpec{KernelKey: "k", BaseKey: "b", LayerKey: "l", Tap: "tap0", VcpuCount: 1, MemSizeMiB: 512, SkipReady: true,
		SandboxNamedVolumes: []SandboxNamedVolumeDrive{
			{Path: "/srv/fc/sandbox-named-volumes/a/v1.ext4", MountPath: "/data"},
			{Path: "/srv/fc/sandbox-volume-versions/a/x.ext4", MountPath: "/models/w", ReadOnly: true},
		}}
	if err := spec.Validate(); err != nil {
		t.Fatal(err)
	}
	cfg := BuildColdBootConfig(spec, 0)
	if len(cfg.Drives) != 4 || cfg.Drives[2].DriveID != namedVolumeDriveID(0) || cfg.Drives[2].IsReadOnly ||
		cfg.Drives[3].DriveID != namedVolumeDriveID(1) || !cfg.Drives[3].IsReadOnly || cfg.Drives[3].PathOnHost != spec.SandboxNamedVolumes[1].Path {
		t.Fatalf("drives = %+v", cfg.Drives)
	}
	if !strings.Contains(cfg.BootSource.BootArgs, " gregale.volumes=2:/data:rw,3:/models/w:ro") {
		t.Fatalf("boot args = %q", cfg.BootSource.BootArgs)
	}

	// After a workspace volume, the named ones move down one drive.
	spec.SandboxVolume = "/srv/fc/sandbox-volumes/a/s.ext4"
	cfg = BuildColdBootConfig(spec, 0)
	if len(cfg.Drives) != 5 || !strings.Contains(cfg.BootSource.BootArgs, "gregale.volumes=3:/data:rw,4:/models/w:ro") {
		t.Fatalf("drives = %+v, boot args = %q", cfg.Drives, cfg.BootSource.BootArgs)
	}

	// Without named volumes the boot argument is absent.
	if cfg := BuildColdBootConfig(ColdBootSpec{KernelKey: "k", BaseKey: "b", LayerKey: "l", Tap: "t", VcpuCount: 1, MemSizeMiB: 1}, 0); strings.Contains(cfg.BootSource.BootArgs, SandboxNamedVolumesBootArg) {
		t.Fatalf("boot args = %q", cfg.BootSource.BootArgs)
	}
}

func TestNamedVolumeDrivesRefused(t *testing.T) {
	long := "/" + strings.Repeat("a", SandboxNamedVolumeMountPathMax)
	for name, vols := range map[string][]SandboxNamedVolumeDrive{
		"no file":       {{MountPath: "/data"}},
		"relative":      {{Path: "/v", MountPath: "data"}},
		"too long":      {{Path: "/v", MountPath: long}},
		"separator":     {{Path: "/v", MountPath: "/a,b"}},
		"colon":         {{Path: "/v", MountPath: "/a:b"}},
		"space":         {{Path: "/v", MountPath: "/a b"}},
		"too many":      make([]SandboxNamedVolumeDrive, SandboxNamedVolumesMax+1),
		"root only '/'": {{Path: "/v", MountPath: "/"}},
	} {
		if err := validNamedVolumeDrives(vols); err == nil {
			t.Errorf("%s: accepted %+v", name, vols)
		}
	}
}
