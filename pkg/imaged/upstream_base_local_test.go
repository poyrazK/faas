package imaged

// adr: 20261205152258 (amendment 2: local OCI images)

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/imagechain"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/rootfs"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// A Dockerfile build (or uploaded archive) FROM an indexed node:22-alpine
// digest keeps only its own layer over the staged upstream base and records
// that base as its runtime_base. With the flag off it stays a full rootfs, and
// so it does when the base cannot be staged: signd signs a key once, so that
// must be known before the layer over the base is signed.
func TestBuildLocalOCIAppLayer_UpstreamBaseSplitsTheImage(t *testing.T) {
	for _, tc := range []struct {
		name            string
		released, stage bool
	}{{"flag_on", true, true}, {"flag_off", false, true}, {"base_not_stageable", true, false}} {
		released := tc.released
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			store := state.NewMemStore()
			acct, _ := store.CreateAccount(ctx, "u@example.com", api.PlanPro)
			app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "node-src", Type: state.AppTypeApp, RAMMB: 512, IdleTimeoutS: 60, MaxConcurrency: 5})
			if err != nil {
				t.Fatal(err)
			}
			reg := &registryFixture{resolutions: map[string]oci.ImageResolution{}, manifests: map[string]oci.Manifest{},
				configs: map[string]oci.ImageConfig{}, blobs: map[string][]byte{}}
			baseLayer := gzTar(t, map[string]string{"etc/passwd": "root:x:0:0:root:/root:/bin/sh\n", "usr/local/bin/node": "NODE", "bin/sh": "SH"})
			upstream := reg.addImage(t, "docker.io/library/node", "22-alpine", nil, baseLayer)
			appLayer := gzTar(t, map[string]string{"app/server.js": "console.log('hi')\n"})

			// The builder's export: the same base layer plus the app layer.
			config, err := json.Marshal(map[string]any{"os": "linux", "architecture": "amd64",
				"config": map[string]any{"Cmd": []string{"node", "/app/server.js"}, "ExposedPorts": map[string]any{"8080/tcp": map[string]any{}}},
				"rootfs": map[string]any{"type": "layers", "diff_ids": []string{
					imagechain.Digest(layerPlainBytes(t, baseLayer)), imagechain.Digest(layerPlainBytes(t, appLayer))}}})
			if err != nil {
				t.Fatal(err)
			}
			manifest := minimalManifestBytes(config, baseLayer, appLayer)
			archive := buildLocalOCIArchive(t, map[string][]byte{
				"index.json": minimalIndexBytes(manifest), blobPath(digestFor(t, manifest)): manifest,
				blobPath(digestFor(t, config)): config, blobPath(digestFor(t, baseLayer)): baseLayer, blobPath(digestFor(t, appLayer)): appLayer,
			})
			dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindDockerfile, Status: state.DeployImaging})
			if err != nil {
				t.Fatal(err)
			}
			if err := store.SetDeploymentRootfs(ctx, dep.ID, archive, "builder/source", 1); err != nil {
				t.Fatal(err)
			}
			runtime := api.UpstreamBaseRuntime("node22-alpine", upstream.Digest)
			if !released {
				// An earlier attempt recorded the base and died: this one
				// takes the full rootfs and must clear it.
				if err := store.SetDeploymentRuntimeBase(ctx, dep.ID, runtime); err != nil {
					t.Fatal(err)
				}
			}
			dep, err = store.DeploymentByID(ctx, dep.ID)
			if err != nil {
				t.Fatal(err)
			}

			guestInit := filepath.Join(t.TempDir(), "guest-init")
			if err := os.WriteFile(guestInit, []byte("INIT"), 0o755); err != nil {
				t.Fatal(err)
			}
			mkfs := &stagingRecorder{files: map[string][]string{}}
			signer := &onceSigner{}
			h := New(store, &fakeNotifier{}, reg, rootfs.NewBuilder(mkfs).WithSigner(signer), guestInit, t.TempDir(), silentLogger()).
				WithGrypeRun(func(context.Context, string) (*ScanResult, error) { return &ScanResult{}, nil }).
				WithUpstreamBasesRelease(func(platformflags.Subject) bool { return released })
			_ = h.RefreshUpstreamBaseIndex(ctx) // only node:22-alpine resolves
			if !tc.stage {
				delete(reg.blobs, imagechain.Digest(baseLayer))
			}

			if err := h.buildLocalOCIAppLayer(ctx, app, &dep, acct, nil); err != nil {
				t.Fatal(err)
			}
			got, err := store.DeploymentByID(ctx, dep.ID)
			if err != nil {
				t.Fatal(err)
			}
			appFiles := strings.Join(mkfs.files["applayer"], ",")
			be, err := h.storageFor()
			if err != nil {
				t.Fatal(err)
			}
			key := storagekey.AppLayer(app.Slug, dep.ID)
			if stored := storedLayerDigest(t, be, key); stored != signer.digest(key) {
				t.Fatalf("stored %s, signed %s", stored, signer.digest(key))
			}
			if !released || !tc.stage {
				if got.RuntimeBase != "" || !strings.Contains(appFiles, "usr/local/bin/node") {
					t.Fatalf("no upstream base: runtime_base=%q app layer %s; want the full rootfs and no base", got.RuntimeBase, appFiles)
				}
				return
			}
			if got.RuntimeBase != runtime {
				t.Fatalf("runtime_base=%q, want %s", got.RuntimeBase, runtime)
			}
			producer, err := store.GetCurrentBaseImageProducer(ctx, storagekey.BaseForArch(runtime, oci.ImageArchitecture))
			if err != nil || producer.Input.SourceReference != upstream.Reference {
				t.Fatalf("upstream base producer = %+v, %v", producer.Input, err)
			}
			if !strings.Contains(appFiles, "app/server.js") || strings.Contains(appFiles, "usr/local/bin/node") {
				t.Fatalf("app layer staged %s (all builds: %v); want only the build's own layer", appFiles, mkfs.outs)
			}
			// The scan and snapshot steps re-stage the deployment's base: an
			// upstream base is not a runner runtime (production stages bases).
			h.runtimeBaseStagingEnabled = true
			if err := h.ensureDeploymentRuntimeBaseForDeployment(ctx, app, got); err != nil {
				t.Fatalf("staging the recorded upstream base: %v", err)
			}
		})
	}
}
