package builderd

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// adr: 20261209221722 — a build other services read keeps its image archive;
// a build that reads it fetches the archive of the deployment its gate pinned.
func TestServiceContextImages(t *testing.T) {
	ctx := context.Background()
	be, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store := state.NewMemStore()
	acct, err := store.CreateAccount(ctx, "svc@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	base, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "svc-base", WorkloadName: "base", Type: state.AppTypeApp,
		Manifest: state.AppManifest{DockerfileBuild: &api.DockerfileBuildOptions{ExportImage: true}}})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: base.ID, Kind: state.DeploymentKindDockerfile})
	if err != nil {
		t.Fatal(err)
	}
	b := New(store, nil, nil, NewCache(t.TempDir()), NewDetector(), nil, Config{}, slog.New(slog.NewTextHandler(io.Discard, nil))).WithSourceStorage(be)

	layer := filepath.Join(t.TempDir(), "image.tar")
	if err := os.WriteFile(layer, []byte("oci archive"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := b.exportBuildImage(ctx, base, dep, layer); err != nil {
		t.Fatalf("exportBuildImage: %v", err)
	}
	rc, err := be.Get(ctx, storagekey.AppBuildImage(base.Slug, dep.ID))
	if err != nil {
		t.Fatalf("stored image: %v", err)
	}
	_ = rc.Close()

	options := &api.DockerfileBuildOptions{Contexts: []api.DockerfileBuildContext{
		{Name: "base", Service: "base"}, {Name: "tools", Image: "alpine:3.20"},
	}}
	gate := &state.BuildDependencyGate{Dependencies: []state.DeploymentDependencyPin{
		{Service: "base", AppID: base.ID, DeploymentID: dep.ID, Kind: state.DependencyPinImage},
	}}
	archives, cleanup, err := b.fetchServiceContextImages(ctx, options, gate, t.TempDir())
	if err != nil {
		t.Fatalf("fetchServiceContextImages: %v", err)
	}
	if body, err := os.ReadFile(archives[0]); err != nil || string(body) != "oci archive" || len(archives) != 1 {
		t.Fatalf("archives = %v, body %q, %v", archives, body, err)
	}
	cleanup()
	if _, err := os.Stat(archives[0]); !os.IsNotExist(err) {
		t.Fatalf("cleanup left the download: %v", err)
	}

	// No pin, or a pinned build that kept no image, fails as the customer's.
	if _, _, err := b.fetchServiceContextImages(ctx, options, nil, t.TempDir()); !errors.Is(err, errServiceImageUnavailable) {
		t.Fatalf("without a pin: %v", err)
	}
	other, err := store.CreateDeployment(ctx, state.Deployment{AppID: base.ID, Kind: state.DeploymentKindDockerfile})
	if err != nil {
		t.Fatal(err)
	}
	gate.Dependencies[0].DeploymentID = other.ID
	if _, _, err := b.fetchServiceContextImages(ctx, options, gate, t.TempDir()); !errors.Is(err, errServiceImageUnavailable) {
		t.Fatalf("without a stored image: %v", err)
	}

	// A build nobody reads keeps nothing.
	plain := base
	plain.Manifest.DockerfileBuild = nil
	if err := b.exportBuildImage(ctx, plain, other, layer); err != nil {
		t.Fatal(err)
	}
	if _, err := be.Get(ctx, storagekey.AppBuildImage(base.Slug, other.ID)); !storage.IsNotFound(err) {
		t.Fatalf("exported without ExportImage: %v", err)
	}
}
