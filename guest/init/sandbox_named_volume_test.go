package main

import (
	"os"
	"path/filepath"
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

// adr: 20270101094500 — a volume at E2B's home path, or volumes under both
// paths of the home, get a directory of their own there.
func TestVolumesTakeE2BHome(t *testing.T) {
	for _, tc := range []struct {
		paths []string
		want  bool
	}{
		{nil, false},
		{[]string{"/data"}, false},
		{[]string{"/home/user"}, true},
		{[]string{"/home/username"}, false},
		{[]string{"/home/user/cache"}, false},
		{[]string{"/home/user/cache", "/home/app/models"}, true},
		{[]string{"/home/user", "/home/app"}, true},
	} {
		var vols []namedVolume
		for _, p := range tc.paths {
			vols = append(vols, namedVolume{mountPath: p})
		}
		if got := volumesTakeE2BHome(vols); got != tc.want {
			t.Errorf("volumesTakeE2BHome(%v) = %v, want %v", tc.paths, got, tc.want)
		}
	}
}

// adr: 20270101094500 — the link an image saved from a session brings is
// removed when a volume needs the path; an image's own directory stays.
func TestLinkE2BHome(t *testing.T) {
	dir := t.TempDir()
	link, home := filepath.Join(dir, "user"), filepath.Join(dir, "app")
	for range 2 {
		if err := linkE2BHome(link, home, true); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := os.Readlink(link); err != nil || got != home {
		t.Fatalf("link = %q, %v", got, err)
	}
	for range 2 {
		if err := linkE2BHome(link, home, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatalf("the link is still there: %v", err)
	}
	if err := os.Mkdir(link, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, want := range []bool{true, false} {
		if err := linkE2BHome(link, home, want); err != nil {
			t.Fatal(err)
		}
		if info, err := os.Lstat(link); err != nil || !info.IsDir() {
			t.Fatalf("want=%v: the image's own directory is gone: %v", want, err)
		}
	}
}
