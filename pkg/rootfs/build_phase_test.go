package rootfs

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// The Phase hook reports each step of an app layer build, in order, so
// imaged can time them (the layer step logged only its total before).
func TestBuildReportsPhasesInOrder(t *testing.T) {
	guest := filepath.Join(t.TempDir(), "guest-init")
	if err := os.WriteFile(guest, []byte("INIT"), 0o755); err != nil {
		t.Fatal(err)
	}
	var phases []string
	_, err := NewBuilder(&mkfsFakeRunner{fill: []byte("FAKE-EXT4")}).Build(t.Context(), BuildInput{
		Storage:       newTestStorage(t),
		StorageKey:    "apps/slug/dep.ext4",
		Plan:          api.PlanFree,
		GuestInitPath: guest,
		Manifest:      api.AppManifest{Entrypoint: []string{"/app/server"}},
		Phase:         func(name string) { phases = append(phases, name) },
	})
	if err != nil {
		t.Fatal(err)
	}
	// The SBOM runs alongside mkfs and publish; its phase is the wait left
	// after them.
	want := []string{"extract", "stage", "mkfs", "publish", "sign", "sbom"}
	if !reflect.DeepEqual(phases, want) {
		t.Fatalf("phases = %v, want %v", phases, want)
	}
}

// The SBOM runs alongside mkfs and publish on the app tree below the drive1
// wrapper: it sees the layer's files at the paths a guest sees them, not
// below "upper", and Build returns its key only after it finished.
func TestBuildSBOMScansTheAppTree(t *testing.T) {
	guest := filepath.Join(t.TempDir(), "guest-init")
	if err := os.WriteFile(guest, []byte("INIT"), 0o755); err != nil {
		t.Fatal(err)
	}
	var sawManifest, sawWrapper bool
	res, err := NewBuilder(&mkfsFakeRunner{fill: []byte("FAKE-EXT4")}).Build(t.Context(), BuildInput{
		Storage:        newTestStorage(t),
		StorageKey:     "apps/slug/dep.ext4",
		Plan:           api.PlanFree,
		GuestInitPath:  guest,
		Manifest:       api.AppManifest{Entrypoint: []string{"/app/server"}},
		SBOMStorageKey: "sboms/dep.cdx.json",
		SBOMRun: func(_ context.Context, dir string) ([]byte, error) {
			_, err := os.Stat(filepath.Join(dir, filepath.FromSlash(api.AppManifestPath)))
			sawManifest = err == nil
			_, err = os.Stat(filepath.Join(dir, "upper", filepath.FromSlash(api.AppManifestPath)))
			sawWrapper = err == nil
			return []byte(`{"bomFormat":"CycloneDX"}`), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !sawManifest || sawWrapper {
		t.Fatalf("SBOM scan saw manifest=%v wrapper=%v; want the app tree itself", sawManifest, sawWrapper)
	}
	if res.SBOMKey != "sboms/dep.cdx.json" {
		t.Fatalf("SBOMKey = %q, want the stored SBOM", res.SBOMKey)
	}
}
