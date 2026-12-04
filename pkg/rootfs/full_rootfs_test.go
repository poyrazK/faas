package rootfs

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestBuildFullRootfsPublishesAllLayers(t *testing.T) {
	guestInit := filepath.Join(t.TempDir(), "guest-init")
	if err := os.WriteFile(guestInit, []byte("guest-init"), 0o755); err != nil {
		t.Fatal(err)
	}
	run := &mkfsFakeRunner{fill: []byte("FULL-ROOTFS")}
	be := newTestStorage(t)
	b := NewBuilder(run)

	res, err := b.BuildFullRootfs(context.Background(), BuildFullRootfsInput{
		Layers: []io.Reader{
			gzLayer(t, []entry{{name: "bin/", typeflag: tar.TypeDir}, {name: "bin/base", body: "base"}}),
			gzLayer(t, []entry{{name: "bin/app", body: "app", mode: 0o755}}),
		},
		Manifest:      api.AppManifest{Entrypoint: []string{"/bin/app"}},
		GuestInitPath: guestInit,
		Plan:          api.PlanHobby,
		Storage:       be,
		StorageKey:    "apps/full/dep.ext4",
	})
	if err != nil {
		t.Fatalf("BuildFullRootfs: %v", err)
	}
	if res.ImageKey != "apps/full/dep.ext4" {
		t.Fatalf("ImageKey = %q", res.ImageKey)
	}
	if want := api.MustLimitsFor(api.PlanHobby).EphemeralDiskMaxMB(); res.SizeMB != want {
		t.Fatalf("SizeMB = %d, want Hobby capacity %d", res.SizeMB, want)
	}
	got, err := be.Get(context.Background(), res.ImageKey)
	if err != nil {
		t.Fatalf("Get published image: %v", err)
	}
	defer got.Close()
	body, err := io.ReadAll(got)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(body, run.fill) {
		t.Fatalf("published image = %q, want %q", body, run.fill)
	}
	if res.ArtifactDigest != fmt.Sprintf("sha256:%x", sha256.Sum256(body)) || res.ArtifactBytes != int64(len(body)) {
		t.Fatalf("full-rootfs returned a different byte identity: %+v", res)
	}
	if len(run.argv) == 0 || run.argv[0] != "mkfs.ext4" {
		t.Fatalf("mkfs was not invoked: %v", run.argv)
	}
}

func TestFullRootfsMarkerIsWrittenAndTwoDriveMarkerRemoved(t *testing.T) {
	staging := t.TempDir()
	if err := writeFullRootfsMarker(staging); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(staging, filepath.FromSlash("etc/faas/.full-rootfs"))
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("marker missing: %v", err)
	}
	if err := removeFullRootfsMarker(staging); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("marker still exists: %v", err)
	}
}

// An image the admission estimate passes but mkfs cannot populate is still
// too large for the plan: it fails as app_layer_too_large naming the whole
// image, not as a raw mkfs error under deploy_failed.
func TestBuildFullRootfsMkfsOutOfSpaceIsLayerTooLarge(t *testing.T) {
	guestInit := filepath.Join(t.TempDir(), "guest-init")
	if err := os.WriteFile(guestInit, []byte("guest-init"), 0o755); err != nil {
		t.Fatal(err)
	}
	b := NewBuilder(fakeErrorRunner{err: errors.New("mkfs.ext4: Could not allocate block in ext2 filesystem while populating file system")})
	_, err := b.BuildFullRootfs(context.Background(), BuildFullRootfsInput{
		Layers: []io.Reader{
			gzLayer(t, []entry{{name: "bin/", typeflag: tar.TypeDir}, {name: "bin/app", body: "app", mode: 0o755}}),
		},
		Manifest:      api.AppManifest{Entrypoint: []string{"/bin/app"}},
		GuestInitPath: guestInit,
		Plan:          api.PlanFree,
		Storage:       newTestStorage(t),
		StorageKey:    "apps/full/dep.ext4",
	})
	p := api.AsProblem(err)
	if p == nil || p.Code != api.CodeAppLayerTooBig {
		t.Fatalf("err = %v, want %s", err, api.CodeAppLayerTooBig)
	}
	breakdown, ok := AppLayerBreakdownOf(err)
	if !ok || !breakdown.FullRootfs {
		t.Fatalf("breakdown = %+v (ok=%v), want a full-rootfs breakdown", breakdown, ok)
	}
	if want := api.MustLimitsFor(api.PlanFree).EphemeralDiskMaxMB() + 1; breakdown.RequiredMB != want {
		t.Fatalf("RequiredMB = %d, want %d", breakdown.RequiredMB, want)
	}
}
