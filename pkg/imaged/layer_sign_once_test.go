package imaged

// adr: 20261109170000 — signd signs a storage key once.
// adr: 20261112170911 (amendment 4) — a retried preparation publishes the
// layer it already signed, and signs none while its base can still change.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/rootfs"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// uniqueMkfs writes other bytes on every run, as mkfs.ext4 does: a new
// filesystem has a new UUID and new times.
type uniqueMkfs struct {
	mu   sync.Mutex
	runs int
}

func (m *uniqueMkfs) Run(_ context.Context, argv []string) error {
	if len(argv) < 2 || argv[0] != "mkfs.ext4" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.runs++
	return os.WriteFile(argv[len(argv)-2], []byte(fmt.Sprintf("ext4 image %d", m.runs)), 0o600)
}

// onceSigner is signd's rule: a key keeps its first digest. It first answers
// the next app layers with the errors in answers.
type onceSigner struct {
	mu      sync.Mutex
	signed  map[string]string
	answers []error
}

var errAlreadySigned = errors.New("signer refused the artifact: the storage key is already signed")

func (s *onceSigner) Sign(context.Context, string, string) error {
	return errors.New("signed without the published digest")
}

func (s *onceSigner) SignDigest(_ context.Context, key, _, digest string, _ int64) error {
	if !strings.HasPrefix(key, "apps/") {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.answers) > 0 {
		err := s.answers[0]
		s.answers = s.answers[1:]
		return err
	}
	if prior, ok := s.signed[key]; ok && prior != digest {
		return errAlreadySigned
	}
	if s.signed == nil {
		s.signed = map[string]string{}
	}
	s.signed[key] = digest
	return nil
}

func (s *onceSigner) digest(key string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.signed[key] == "" {
		return ""
	}
	return "sha256:" + s.signed[key]
}

// flakyUploads refuses the next failures uploads of app layers.
type flakyUploads struct {
	*storage.LocalStorageBackend
	failures int
}

var errUpload = errors.New("upload timed out")

func (s *flakyUploads) Put(ctx context.Context, key string, r io.Reader) error {
	if s.failures > 0 && strings.HasPrefix(key, "apps/") {
		s.failures--
		return errUpload
	}
	return s.LocalStorageBackend.Put(ctx, key, r)
}

func newFlakyUploads(t *testing.T, root string) *flakyUploads {
	t.Helper()
	be, err := storage.NewLocalStorageBackend(root)
	if err != nil {
		t.Fatal(err)
	}
	return &flakyUploads{LocalStorageBackend: be}
}

func storedLayerDigest(t *testing.T, be storage.StorageBackend, key string) string {
	t.Helper()
	rc, err := be.Get(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rc.Close() }()
	id, err := rootfs.ReadArtifactIdentity(t.Context(), rc)
	if err != nil {
		t.Fatal(err)
	}
	return id.Digest
}

type signOnceFixture struct {
	h      *Handler
	be     *flakyUploads
	mkfs   *uniqueMkfs
	signer *onceSigner
	app    state.App
	key    string
}

func newSignOnceFixture(t *testing.T) signOnceFixture {
	t.Helper()
	root := t.TempDir()
	be := newFlakyUploads(t, root)
	guestInit := filepath.Join(t.TempDir(), "guest-init")
	if err := os.WriteFile(guestInit, []byte("INIT"), 0o755); err != nil {
		t.Fatal(err)
	}
	f := signOnceFixture{be: be, mkfs: &uniqueMkfs{}, signer: &onceSigner{},
		app: state.App{ID: "app-1", AccountID: "acct-1", Slug: "a"}, key: strings.Repeat("c", 64)}
	f.h = New(state.NewMemStore(), &fakeNotifier{}, fakePuller{}, rootfs.NewBuilder(f.mkfs).WithSigner(f.signer), guestInit, root, silentLogger()).
		WithStorage(be).WithLayerReuse(filepath.Join(t.TempDir(), "layer-reuse"))
	return f
}

func (f signOnceFixture) attempt(ctx context.Context, dep string, port int, beforeSign func(context.Context) error) (rootfs.BuildResult, error) {
	return f.h.buildOrReuseAppLayer(ctx, layerKeys{reuse: f.key}, f.app, state.Deployment{ID: dep}, rootfs.BuildInput{
		Manifest: api.AppManifest{Entrypoint: []string{"/app/serve"}, Port: port}, GuestInitPath: f.h.guestInitPath,
		Plan: api.PlanFree, Storage: f.be, StorageKey: "apps/a/" + dep + ".ext4", BeforeSign: beforeSign}, nil)
}

// Production, 2026-12-24 and 2026-12-29: an attempt signed its layer and then
// had to be retried. The retry built the layer again, with other bytes, and
// signd refused it, so the deployment failed for good.
func TestRetryPublishesTheLayerItAlreadySigned(t *testing.T) {
	ctx := t.Context()
	f := newSignOnceFixture(t)
	first, err := f.attempt(ctx, "dep-1", 8080, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.attempt(ctx, "dep-1", 8080, nil)
	if err != nil {
		t.Fatalf("retry after the layer was signed: %v", err)
	}
	if f.mkfs.runs != 1 || second.ArtifactDigest != first.ArtifactDigest || second.ImageKey != first.ImageKey ||
		second.SizeMB != first.SizeMB || second.GuestInitDigest != first.GuestInitDigest {
		t.Fatalf("builds=%d second=%+v, want the first attempt's layer %+v", f.mkfs.runs, second, first)
	}
	if got := storedLayerDigest(t, f.be, first.ImageKey); got != f.signer.digest(first.ImageKey) {
		t.Fatalf("stored %s, signed %s", got, f.signer.digest(first.ImageKey))
	}

	// A shutdown, a failed upload or a signd that does not answer keeps the
	// record for the next retry, and builds nothing.
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	for name, broken := range map[string]func() error{
		"shutdown": func() error { _, err := f.attempt(stopped, "dep-1", 8080, nil); return err },
		"upload": func() error {
			f.be.failures = 1
			_, err := f.attempt(ctx, "dep-1", 8080, nil)
			return err
		},
		"signd": func() error {
			f.signer.answers = []error{status.Error(codes.Unavailable, "signd is restarting")}
			_, err := f.attempt(ctx, "dep-1", 8080, nil)
			return err
		},
	} {
		if err := broken(); !errors.Is(err, errLayerResume) {
			t.Fatalf("%s: %v, want errLayerResume", name, err)
		}
		again, err := f.attempt(ctx, "dep-1", 8080, nil)
		if err != nil || f.mkfs.runs != 1 || again.ArtifactDigest != first.ArtifactDigest {
			t.Fatalf("retry after %s: builds=%d err=%v, want the signed layer", name, f.mkfs.runs, err)
		}
	}

	// Another deployment with new runtime settings still patches a copy, but
	// a retry never changes the bytes it signed.
	if _, err := f.attempt(ctx, "dep-1", 9090, nil); !errors.Is(err, errAlreadySigned) {
		t.Fatalf("retry with other settings = %v, want signd's refusal", err)
	}

	// A local copy that is not the recorded layer cannot be published at any
	// later time either, so the layer is built.
	changed, err := f.attempt(ctx, "dep-3", 7070, nil)
	if err != nil {
		t.Fatal(err)
	}
	path, ok := localStoragePath(f.be, changed.ImageKey)
	if !ok {
		t.Fatal("no local copy of the layer")
	}
	if err := os.WriteFile(path, []byte("other bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	runs := f.mkfs.runs
	if _, err := f.attempt(ctx, "dep-3", 7070, nil); !errors.Is(err, errAlreadySigned) || f.mkfs.runs != runs+1 {
		t.Fatalf("changed local copy: builds=%d (was %d) err=%v, want a build", f.mkfs.runs, runs, err)
	}
}

// unpublishedStore fails the first checkpoint after the layers were signed, as
// an imaged that stops there leaves the preparation.
type unpublishedStore struct {
	MemStore *state.MemStore
	stopped  bool
}

func (s *unpublishedStore) PublishImagePreparationLayer(ctx context.Context, id, token, path, key string, bytes int64) error {
	if !s.stopped {
		s.stopped = true
		return errStopped
	}
	return s.MemStore.PublishImagePreparationLayer(ctx, id, token, path, key, bytes)
}

// spec: §4.6
// A whole function deployment: imaged stops after it signed the layer, and
// the retry meets an outage. The deployment waits for the next attempt
// instead of failing, and fails at once only when signd refuses it.
func TestSignedFunctionDeploymentOutlastsAnOutage(t *testing.T) {
	for _, tc := range []struct {
		name    string
		outage  func(*flakyUploads, *onceSigner)
		refused bool
	}{
		{name: "upload", outage: func(be *flakyUploads, _ *onceSigner) { be.failures = 1 }},
		{name: "signd", outage: func(_ *flakyUploads, s *onceSigner) {
			s.answers = []error{status.Error(codes.Unavailable, "signd is restarting")}
		}},
		{name: "refusal", refused: true, outage: func(_ *flakyUploads, s *onceSigner) {
			s.answers = []error{status.Error(codes.PermissionDenied, "the deployment is not building")}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			mem := state.NewMemStore()
			acct, err := mem.CreateAccount(ctx, "resume@example.com", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			app, err := mem.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "resume-fn", Type: state.AppTypeFunction,
				Runtime: RuntimeNode22, RAMMB: 256, IdleTimeoutS: 30, MaxConcurrency: 2})
			if err != nil {
				t.Fatal(err)
			}
			files := t.TempDir()
			source, guestInit, runner := filepath.Join(files, "source.tgz"), filepath.Join(files, "guest-init"), filepath.Join(files, "faas-runner")
			for path, body := range map[string][]byte{source: gzTar(t, map[string]string{"node22.js": "exports.handler = () => 'ok'"}), guestInit: []byte("INIT"), runner: []byte("runner")} {
				if err := os.WriteFile(path, body, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			dep, err := mem.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindTarball, SourcePath: source})
			if err != nil {
				t.Fatal(err)
			}
			key := storagekey.AppLayer(app.Slug, dep.ID)
			if err := mem.SetDeploymentRootfs(ctx, dep.ID, filepath.Join(files, "oci.tar"), key, 1); err != nil {
				t.Fatal(err)
			}
			root := t.TempDir()
			be, mkfs, signer := newFlakyUploads(t, root), &uniqueMkfs{}, &onceSigner{}
			h := New(statetest.NewMem(&unpublishedStore{MemStore: mem}), &fakeNotifier{}, fakePuller{}, rootfs.NewBuilder(mkfs).WithSigner(signer), guestInit, root, silentLogger()).
				WithStorage(be).WithLayerReuse(filepath.Join(t.TempDir(), "layer-reuse"))
			h.WithFunctionRunnerNode22(runner)
			retries, clock := newTestRuntimeBaseRetries()
			h.runtimeBaseRetries = retries
			boot := func() (state.DeploymentStatus, error) {
				err := h.handleSnapshotBoot(ctx, snapshotBootPayload{AppID: app.ID, DeploymentID: dep.ID})
				got, loadErr := mem.DeploymentByID(ctx, dep.ID)
				if loadErr != nil {
					t.Fatal(loadErr)
				}
				return got.Status, err
			}

			if _, err := boot(); !errors.Is(err, errStopped) || signer.digest(key) == "" {
				t.Fatalf("first attempt = %v, signed %q; want it to stop after the signature", err, signer.digest(key))
			}
			tc.outage(be, signer)
			got, err := boot()
			if tc.refused {
				if got != state.DeployFailed || status.Code(err) != codes.PermissionDenied {
					t.Fatalf("refused layer: status=%s err=%v, want the deployment failed with signd's reason", got, err)
				}
			} else {
				if got != state.DeployImaging || !errors.Is(err, errImagePreparationRecovery) || retries.due(dep.ID) {
					t.Fatalf("outage: status=%s err=%v due=%v, want the deployment held for a later attempt", got, err, retries.due(dep.ID))
				}
				clock.t = clock.t.Add(runtimeBaseRetryEvery + time.Second)
				if got, err := boot(); err != nil || got != state.DeploySnapshotting || !retries.due(dep.ID) || len(retries.pending) != 0 {
					t.Fatalf("after the outage: status=%s err=%v", got, err)
				}
			}
			if stored := storedLayerDigest(t, be, key); mkfs.runs != 1 || stored != signer.digest(key) {
				t.Fatalf("builds=%d stored %s, signed %s; want the signed layer, built once", mkfs.runs, stored, signer.digest(key))
			}
		})
	}
}

// A function layer has no key it shares with other deployments, but its own
// retry still publishes the bytes it signed. The layer must match the release
// it is pinned to, so another runner is not resumed.
func TestFunctionRetryPublishesTheLayerItAlreadySigned(t *testing.T) {
	f := newSignOnceFixture(t)
	runner := filepath.Join(t.TempDir(), "faas-runner")
	if err := os.WriteFile(runner, []byte("runner"), 0o755); err != nil {
		t.Fatal(err)
	}
	attempt := func(dep string) (rootfs.BuildResult, error) {
		d := state.Deployment{ID: dep, Handler: "handler"}
		in := rootfs.BuildInput{Manifest: api.AppManifest{Entrypoint: []string{"/usr/local/bin/faas-runner"}}, GuestInitPath: f.h.guestInitPath,
			FunctionRunnerPath: runner, Plan: api.PlanFree, Storage: f.be, StorageKey: "apps/a/" + dep + ".ext4"}
		return f.h.buildOrReuseAppLayer(t.Context(), layerKeys{resume: f.h.functionLayerResumeKey(f.app, d, RuntimeNode24, in)}, f.app, d, in, nil)
	}
	first, err := attempt("dep-1")
	if err != nil {
		t.Fatal(err)
	}
	again, err := attempt("dep-1")
	if err != nil || f.mkfs.runs != 1 || again.ArtifactDigest != first.ArtifactDigest || again.RunnerDigest != first.RunnerDigest || first.RunnerDigest == "" {
		t.Fatalf("retry: builds=%d first=%+v again=%+v err=%v", f.mkfs.runs, first, again, err)
	}
	if other, err := attempt("dep-2"); err != nil || f.mkfs.runs != 2 || other.ArtifactDigest == first.ArtifactDigest {
		t.Fatalf("another deployment took the layer: builds=%d %+v err=%v", f.mkfs.runs, other, err)
	}
	if err := os.WriteFile(runner, []byte("runner of the next release"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := attempt("dep-1"); !errors.Is(err, errAlreadySigned) || f.mkfs.runs != 3 {
		t.Fatalf("another runner: builds=%d err=%v, want a build", f.mkfs.runs, err)
	}
}

// While its base can still ask for a rebuild, an attempt signs nothing, so
// the rebuild is signed like a first build.
func TestStaleBaseLeavesTheLayerUnsigned(t *testing.T) {
	ctx := t.Context()
	stale := func(context.Context) error {
		return fmt.Errorf("imaged: ensure runtime base node24: %w", runtimeBaseStagingError(state.ErrApplicationStandardRuntimeStale))
	}
	f := newSignOnceFixture(t)
	if _, err := f.attempt(ctx, "dep-1", 8080, stale); !errors.Is(err, errRuntimeBaseStale) {
		t.Fatalf("stale base = %v, want errRuntimeBaseStale", err)
	}
	if got := f.signer.digest("apps/a/dep-1.ext4"); got != "" {
		t.Fatalf("signed %s before its base was settled", got)
	}
	built, err := f.attempt(ctx, "dep-1", 8080, nil)
	if err != nil {
		t.Fatalf("retry once the base settled: %v", err)
	}
	if f.signer.digest(built.ImageKey) != built.ArtifactDigest {
		t.Fatalf("signed %s, want %s", f.signer.digest(built.ImageKey), built.ArtifactDigest)
	}

	// A republished layer waits for the base too. Its record is still good,
	// and building the layer instead would only stop at the same base.
	runs := f.mkfs.runs
	if _, err := f.attempt(ctx, "dep-2", 8080, stale); !errors.Is(err, errRuntimeBaseStale) {
		t.Fatalf("stale base on a reused layer = %v, want errRuntimeBaseStale", err)
	}
	reused, err := f.attempt(ctx, "dep-2", 8080, nil)
	if err != nil || f.mkfs.runs != runs || reused.ArtifactDigest != built.ArtifactDigest {
		t.Fatalf("builds=%d (was %d) digest=%s err=%v, want the recorded layer reused", f.mkfs.runs, runs, reused.ArtifactDigest, err)
	}
}

// staleBasePuller serves the base the build recorded. Every other base it is
// asked for was moved by another node.
type staleBasePuller struct {
	*refManifestPuller
	recorded string
}

func (p *staleBasePuller) PullManifest(ctx context.Context, ref string) (oci.Manifest, error) {
	if ref != p.recorded {
		return oci.Manifest{}, fmt.Errorf("stage %s: %w", ref, state.ErrApplicationStandardRuntimeStale)
	}
	return p.refManifestPuller.PullManifest(ctx, ref)
}

// stoppedStore fails the first write after the signature, as an imaged that
// stops there leaves the deployment.
type stoppedStore struct {
	MemStore *state.MemStore
	stopped  bool
}

var errStopped = errors.New("imaged stopped")

func (s *stoppedStore) SetDeploymentRuntimeBase(ctx context.Context, dep, runtime string) error {
	if !s.stopped {
		s.stopped = true
		return errStopped
	}
	return s.MemStore.SetDeploymentRuntimeBase(ctx, dep, runtime)
}

// spec: §4.6
// The source-build path itself joins its runner base before the signature.
func TestSourceBuildSurvivesABaseChangedOnAnotherNode(t *testing.T) {
	ctx := t.Context()
	f := newRecordedBaseFixture(t)
	// The fixture's artifact, with the start command a built image declares.
	layers := [][]byte{
		tarBytes(t, map[string]string{"usr/local/bin/node": "node 24.10"}),
		tarBytes(t, map[string]string{"app/package.json": `{"scripts":{"start":"node worker.js"}}`, "app/worker.js": "tick"}),
	}
	var config map[string]any
	if err := json.Unmarshal(minimalConfigBytes(layers...), &config); err != nil {
		t.Fatal(err)
	}
	config["config"] = map[string]any{"Entrypoint": npmStartManifest().Entrypoint}
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	f.archive = layeredArtifactWithConfig(t, raw, layers...)
	dep := f.builtFrom(t, f.oldRef)
	if err := f.store.SetDeploymentRootfs(ctx, dep.ID, f.archive, "builder/source", 1); err != nil {
		t.Fatal(err)
	}
	guestInit := filepath.Join(t.TempDir(), "guest-init")
	if err := os.WriteFile(guestInit, []byte("INIT"), 0o755); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	be, err := storage.NewLocalStorageBackend(root)
	if err != nil {
		t.Fatal(err)
	}
	signer := &onceSigner{}
	h := New(statetest.NewMem(&stoppedStore{MemStore: f.store}), &fakeNotifier{}, &staleBasePuller{refManifestPuller: f.puller, recorded: f.oldRef},
		rootfs.NewBuilder(&uniqueMkfs{}).WithSigner(signer), guestInit, root, silentLogger()).
		WithStorage(be).WithLayerReuse(filepath.Join(t.TempDir(), "layer-reuse"))
	key := storagekey.AppLayer(f.app.Slug, dep.ID)

	h.runtimeBaseStagingEnabled = true
	first := dep
	if err := h.buildLocalOCIAppLayer(ctx, f.app, &first, f.acct, nil); !errors.Is(err, errRuntimeBaseStale) {
		t.Fatalf("base changed on another node = %v, want errRuntimeBaseStale", err)
	}
	if got := signer.digest(key); got != "" {
		t.Fatalf("signed %s before the base was staged", got)
	}
	// The nodes agree again: the base is there and stays. This attempt signs
	// the layer and stops before it records it on the deployment.
	h.runtimeBaseStagingEnabled = false
	second := dep
	if err := h.buildLocalOCIAppLayer(ctx, f.app, &second, f.acct, nil); !errors.Is(err, errStopped) || signer.digest(key) == "" {
		t.Fatalf("second attempt = %v, signed %q; want it to stop after the signature", err, signer.digest(key))
	}
	// The node moved to a new release, with another guest-init, before the
	// next attempt.
	if err := os.WriteFile(guestInit, []byte("INIT of the next release"), 0o755); err != nil {
		t.Fatal(err)
	}
	third := dep
	if err := h.buildLocalOCIAppLayer(ctx, f.app, &third, f.acct, nil); err != nil {
		t.Fatalf("retry on the next release: %v", err)
	}
	if got := storedLayerDigest(t, be, key); got != signer.digest(key) {
		t.Fatalf("stored %s, signed %s", got, signer.digest(key))
	}
}
