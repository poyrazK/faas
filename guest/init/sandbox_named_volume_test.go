package main

import (
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// TestNamedVolumeMaxHoldsThePlans: guest-init mounts as many named volumes
// as any plan attaches (pkg/api/limits.go).
func TestNamedVolumeMaxHoldsThePlans(t *testing.T) {
	for i, n := range api.SandboxVolumeAttachMax {
		if n > namedVolumeMax {
			t.Errorf("plan %d attaches %d named volumes; guest-init mounts %d", i, n, namedVolumeMax)
		}
	}
}

// adr: 20261209094558 §2.4 — guest-init mounts only the drives the boot
// argument names, at the paths and in the modes it gives.

func TestParseNamedVolumes(t *testing.T) {
	got, err := parseNamedVolumes("console=ttyS0 root=/dev/vda gregale.volumes=2:/data:rw,3:/models/w:ro quiet")
	want := []namedVolume{{drive: 2, mountPath: "/data"}, {drive: 3, mountPath: "/models/w", readOnly: true}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("parse = %+v, %v", got, err)
	}
	if !namedVolumeDrive(got, 2) || namedVolumeDrive(got, 4) {
		t.Fatal("namedVolumeDrive")
	}
	if got, err := parseNamedVolumes("console=ttyS0 root=/dev/vda"); err != nil || got != nil {
		t.Fatalf("no list = %+v, %v", got, err)
	}
	for _, bad := range []string{
		"gregale.volumes=2:/data",
		"gregale.volumes=1:/data:rw",
		"gregale.volumes=x:/data:rw",
		"gregale.volumes=2:data:rw",
		"gregale.volumes=2:/a/../etc:rw",
		"gregale.volumes=2:/data:wo",
		"gregale.volumes=2:/a:rw,2:/b:ro",
		"gregale.volumes=" + strings.Repeat("2:/a:ro,", namedVolumeMax) + "3:/b:ro",
	} {
		if got, err := parseNamedVolumes(bad); err == nil {
			t.Errorf("%q parsed as %+v", bad, got)
		}
	}
}
