package imaged

// adr: 20261205152258

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/imagechain"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/rootfs"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// registryFixture serves resolved images, manifests and blobs by reference:
// the subset of the production RegistryClient the deploy path uses.
type registryFixture struct {
	mu          sync.Mutex
	resolutions map[string]oci.ImageResolution // by exact input ref
	manifests   map[string]oci.Manifest        // by repository (registry/repo) or exact ref
	configs     map[string]oci.ImageConfig     // by exact ref
	blobs       map[string][]byte
}

func (r *registryFixture) ResolveImage(_ context.Context, ref string, _ *oci.BasicAuth) (oci.ImageResolution, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if res, ok := r.resolutions[ref]; ok {
		return res, nil
	}
	return oci.ImageResolution{}, errors.New("fixture: unknown image " + ref)
}

func (r *registryFixture) manifestFor(ref string) (oci.Manifest, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if m, ok := r.manifests[ref]; ok {
		return m, nil
	}
	if parsed, err := oci.ParseReference(ref); err == nil {
		if m, ok := r.manifests[parsed.Registry+"/"+parsed.Repository]; ok {
			return m, nil
		}
	}
	return oci.Manifest{}, errors.New("fixture: unknown manifest " + ref)
}

func (r *registryFixture) PullManifest(_ context.Context, ref string) (oci.Manifest, error) {
	return r.manifestFor(ref)
}

func (r *registryFixture) PullManifestWithAuth(_ context.Context, ref string, _ *oci.BasicAuth) (oci.Manifest, error) {
	return r.manifestFor(ref)
}

func (r *registryFixture) PullBlob(_ context.Context, _, digest string) (io.ReadCloser, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if b, ok := r.blobs[digest]; ok {
		return io.NopCloser(bytes.NewReader(b)), nil
	}
	return nil, errors.New("fixture: unknown blob " + digest)
}

func (r *registryFixture) PullBlobWithAuth(ctx context.Context, repo, digest string, _ *oci.BasicAuth) (io.ReadCloser, error) {
	return r.PullBlob(ctx, repo, digest)
}

func (r *registryFixture) PullDigest(context.Context, string) (string, error) {
	return "", errors.New("fixture: PullDigest not used with a resolver")
}

func (r *registryFixture) PullImageConfig(_ context.Context, ref string) (oci.ImageConfig, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cfg, ok := r.configs[ref]; ok {
		return cfg, nil
	}
	return oci.ImageConfig{}, errors.New("fixture: unknown image config " + ref)
}

func (r *registryFixture) PullLayers(context.Context, string) (oci.PullLayersResult, error) {
	return oci.PullLayersResult{}, errors.New("fixture: PullLayers not used with a resolver")
}

// addImage publishes a single-manifest linux/amd64 image of repo (registry/
// repository) with the given gzip layers under tag, and returns its
// resolution. The resolution is served for repo:tag and repo@digest.
func (r *registryFixture) addImage(t *testing.T, repo, tag string, entrypoint []string, layers ...[]byte) oci.ImageResolution {
	t.Helper()
	descriptors := make([]oci.Descriptor, 0, len(layers))
	diffIDs := make([]string, 0, len(layers))
	for _, layer := range layers {
		descriptors = append(descriptors, oci.Descriptor{MediaType: "application/vnd.oci.image.layer.v1.tar+gzip", Digest: imagechain.Digest(layer), Size: int64(len(layer))})
		diffIDs = append(diffIDs, imagechain.Digest(layerPlainBytes(t, layer)))
		r.blobs[imagechain.Digest(layer)] = layer
	}
	config, err := json.Marshal(map[string]any{"os": "linux", "architecture": "amd64",
		"config": map[string]any{"Entrypoint": entrypoint}, "rootfs": map[string]any{"type": "layers", "diff_ids": diffIDs}})
	if err != nil {
		t.Fatal(err)
	}
	r.blobs[imagechain.Digest(config)] = config
	manifest := oci.Manifest{SchemaVersion: 2, MediaType: "application/vnd.oci.image.manifest.v1+json",
		Config: oci.Descriptor{MediaType: "application/vnd.oci.image.config.v1+json", Digest: imagechain.Digest(config), Size: int64(len(config))}, Layers: descriptors}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	digest := imagechain.Digest(raw)
	res := oci.ImageResolution{SourceReference: repo + "@" + digest, SourceDigest: digest, Reference: repo + "@" + digest, Digest: digest,
		Evidence: &imagechain.Evidence{SourceManifest: raw, Config: config}}
	r.resolutions[repo+":"+tag], r.resolutions[repo+"@"+digest] = res, res
	r.manifests[repo] = manifest
	r.manifests[repo+"@"+digest] = manifest
	cfg := oci.ImageConfig{OS: "linux", Architecture: "amd64", Entrypoint: entrypoint}
	r.configs[repo+":"+tag], r.configs[repo+"@"+digest] = cfg, cfg
	return res
}

// stagingRecorder stands in for mkfs.ext4 and records which files each
// filesystem label (base, applayer) was built from.
type stagingRecorder struct {
	mu    sync.Mutex
	files map[string][]string
	outs  []string
}

func (s *stagingRecorder) Run(_ context.Context, argv []string) error {
	if len(argv) < 8 {
		return nil
	}
	staging, out := "", argv[len(argv)-2]
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == "-d" {
			staging = argv[i+1]
		}
	}
	// Base and app filesystems share mkfs's label; the builder's temporary
	// output name tells them apart (faas-base-mkfs-* versus faas-mkfs-*).
	label := "applayer"
	if strings.Contains(filepath.Base(out), "base") {
		label = "base"
	}
	var files []string
	_ = filepath.WalkDir(staging, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(staging, p)
			files = append(files, rel)
		}
		return nil
	})
	s.mu.Lock()
	s.files[label] = append(s.files[label], files...)
	s.outs = append(s.outs, out+"="+strings.Join(files, ","))
	s.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	return os.WriteFile(out, append([]byte(label+":"), []byte(strings.Join(files, ","))...), 0o644)
}

// A Free-plan registry image built FROM an indexed node:22-alpine digest is
// converted to its own layer over the staged upstream base, records that base
// as its runtime_base, and is not refused as a full rootfs. With the flag off
// the same image takes the full-rootfs path (Free: refused without override).
func TestHandleDeployment_UpstreamBaseSplitsTheImage(t *testing.T) {
	for _, released := range []bool{true, false} {
		name := "flag_off"
		if released {
			name = "flag_on"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			store := state.NewMemStore()
			acct, _ := store.CreateAccount(ctx, "u@example.com", api.PlanFree)
			app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "node-img", RAMMB: 512, IdleTimeoutS: 60, MaxConcurrency: 5})
			if err != nil {
				t.Fatal(err)
			}
			reg := &registryFixture{resolutions: map[string]oci.ImageResolution{}, manifests: map[string]oci.Manifest{},
				configs: map[string]oci.ImageConfig{}, blobs: map[string][]byte{}}
			baseLayer := gzTar(t, map[string]string{"etc/passwd": "root:x:0:0:root:/root:/bin/sh\n", "usr/local/bin/node": "NODE", "bin/sh": "SH"})
			upstream := reg.addImage(t, "docker.io/library/node", "22-alpine", nil, baseLayer)
			appLayer := gzTar(t, map[string]string{"app/server.js": "console.log('hi')\n"})
			image := reg.addImage(t, "registry.example/team/node-img", "v1", []string{"node", "/app/server.js"}, baseLayer, appLayer)
			// The app's own (minimal) runtime base shares no layer with it.
			reg.addImage(t, "ghcr.io/poyrazk/base-minimal", "latest", nil, gzTar(t, map[string]string{"bin/busybox": "BB"}))
			dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, ImageDigest: "registry.example/team/node-img:v1", Kind: state.DeploymentKindImage})
			if err != nil {
				t.Fatal(err)
			}
			if !released {
				// An earlier attempt recorded the base, then died before its
				// fallback: this attempt must clear it, not boot over it.
				if err := store.SetDeploymentRuntimeBase(ctx, dep.ID, api.UpstreamBaseRuntime("node22-alpine", upstream.Digest)); err != nil {
					t.Fatal(err)
				}
			}

			guestInit := filepath.Join(t.TempDir(), "guest-init")
			if err := os.WriteFile(guestInit, []byte("INIT"), 0o755); err != nil {
				t.Fatal(err)
			}
			mkfs := &stagingRecorder{files: map[string][]string{}}
			h := New(store, &fakeNotifier{}, reg, rootfs.NewBuilder(mkfs), guestInit, t.TempDir(), silentLogger()).
				WithDeployBaseRef("ghcr.io/poyrazk/base-minimal:latest").
				WithGrypeRun(func(context.Context, string) (*ScanResult, error) { return &ScanResult{}, nil }).
				WithUpstreamBasesRelease(func(platformflags.Subject) bool { return released })

			h.HandleNotification(ctx, db.Notification{Channel: db.NotifyDeploymentChanged,
				Payload: `{"app_id":"` + app.ID + `","to":"` + dep.ID + `","kind":"image","image_digest":"registry.example/team/node-img:v1"}`})

			got, err := store.DeploymentByID(ctx, dep.ID)
			if err != nil {
				t.Fatal(err)
			}
			runtime := api.UpstreamBaseRuntime("node22-alpine", upstream.Digest)
			if !released {
				if got.RuntimeBase != "" || got.Status != state.DeployFailed || !strings.Contains(got.Error, "full-rootfs") && !strings.Contains(got.Error, "above base") {
					t.Fatalf("flag off: runtime_base=%q status=%s (%s); want the full-rootfs refusal", got.RuntimeBase, got.Status, got.Error)
				}
				return
			}
			if got.Status != state.DeploySnapshotting || got.RuntimeBase != runtime {
				t.Fatalf("status=%s runtime_base=%q error=%q; want snapshotting on %s", got.Status, got.RuntimeBase, got.Error, runtime)
			}
			// drive0 is the staged upstream base, with its producer recorded.
			baseKey := storagekey.BaseForArch(runtime, oci.ImageArchitecture)
			producer, err := store.GetCurrentBaseImageProducer(ctx, baseKey)
			if err != nil || producer.Input.SourceReference != upstream.Reference {
				t.Fatalf("upstream base producer = %+v, %v", producer.Input, err)
			}
			// drive1 holds the customer's layer only; the base's files went
			// into the base filesystem.
			appFiles := strings.Join(mkfs.files["applayer"], ",")
			if !strings.Contains(appFiles, "app/server.js") || strings.Contains(appFiles, "usr/local/bin/node") {
				t.Fatalf("app layer staged %s (all builds: %v); want only the customer's layer", appFiles, mkfs.outs)
			}
			if baseFiles := strings.Join(mkfs.files["base"], ","); !strings.Contains(baseFiles, "usr/local/bin/node") || strings.Contains(baseFiles, "app/server.js") {
				t.Fatalf("base staged %s (all builds: %v); want the upstream image only", baseFiles, mkfs.outs)
			}
			if got.ImageDigest != image.SourceReference {
				t.Fatalf("deployment image not pinned: %s", got.ImageDigest)
			}
		})
	}
}
