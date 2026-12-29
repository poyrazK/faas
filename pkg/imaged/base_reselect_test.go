// adr: 20261026181418 — during a rollout each release makes the base it
// already published current again instead of building it once more.
package imaged

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"testing/iotest"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/rootfs"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
	"github.com/onebox-faas/faas/pkg/wire"
)

// buildCounter stands in for mkfs. Like the real one it never writes the
// same bytes twice.
type buildCounter struct {
	builds int
}

func (b *buildCounter) Run(_ context.Context, argv []string) error {
	b.builds++
	out := argv[len(argv)-2]
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	return os.WriteFile(out, bytes.Repeat([]byte{byte(b.builds)}, 1024), 0o600)
}

// hookedStore is shared storage whose next Get or Put of one key runs a hook.
type hookedStore struct {
	storage.StorageBackend
	onGet, onPut map[string]func() (io.ReadCloser, error)
}

func (s *hookedStore) take(hooks map[string]func() (io.ReadCloser, error), key string) (io.ReadCloser, error) {
	hook := hooks[key]
	if hook == nil {
		return nil, nil
	}
	delete(hooks, key)
	return hook()
}

func (s *hookedStore) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	if rc, err := s.take(s.onGet, key); rc != nil || err != nil {
		return rc, err
	}
	return s.StorageBackend.Get(ctx, key)
}

func (s *hookedStore) Put(ctx context.Context, key string, body io.Reader) error {
	if _, err := s.take(s.onPut, key); err != nil {
		return err
	}
	return s.StorageBackend.Put(ctx, key, body)
}

const reselectArch = "amd64"

var (
	reselectParentKey = storagekey.BaseForArch(RuntimeDebianParent, reselectArch)
	reselectNodeKey   = storagekey.BaseForArch(RuntimeNode24, reselectArch)
)

// releaseNode is a compute node of one release in a rollout.
type releaseNode struct {
	*Handler
	cache     *storage.LocalCacheBackend
	env       func(string) string
	parentRef string
	childRef  string
}

// deploy stages what a Node source deploy boots on, as every deploy does.
func (n releaseNode) deploy(t *testing.T) state.BaseImageProducer {
	t.Helper()
	got, err := n.EnsureRuntimeBase(t.Context(), RuntimeNode24, reselectArch, n.env)
	if err != nil {
		t.Fatalf("stage node24: %v", err)
	}
	if got.Producer.Input.SourceReference != n.childRef {
		t.Fatalf("staged %q, want this release's %q", got.Producer.Input.SourceReference, n.childRef)
	}
	return got.Producer
}

// rolloutFixture is two nodes on different releases, whose Debian parent and
// node24 images both differ, with one database and one shared store.
type rolloutFixture struct {
	fleet    mixedFleet
	shared   *hookedStore
	store    *state.MemStore
	mkfs     *buildCounter
	old, new releaseNode
}

func newRolloutFixture(t *testing.T) *rolloutFixture {
	t.Helper()
	fx := &rolloutFixture{fleet: newMixedFleet(t), store: state.NewMemStore(), mkfs: &buildCounter{}}
	fx.shared = &hookedStore{StorageBackend: fx.fleet.shared, onGet: map[string]func() (io.ReadCloser, error){}, onPut: map[string]func() (io.ReadCloser, error){}}
	fx.fleet.shared = fx.shared
	puller := &refPuller{minimalManifestPuller: &minimalManifestPuller{layers: map[string][]byte{}}, images: map[string]oci.ImageResolution{}}
	guest := filepath.Join(t.TempDir(), "guest-init")
	if err := os.WriteFile(guest, []byte("ACTUAL INIT"), 0o600); err != nil {
		t.Fatal(err)
	}
	node := func(name string) releaseNode {
		n := releaseNode{cache: fx.fleet.node(name), parentRef: puller.add(t, "parent", name), childRef: puller.add(t, "node24", name, "node 24")}
		env := map[string]string{"FAAS_DEPLOY_BASE_REF_DEBIAN_PARENT": n.parentRef, "FAAS_DEPLOY_BASE_REF_NODE24": n.childRef}
		n.env = func(key string) string { return env[key] }
		n.Handler = New(fx.store, &fakeNotifier{}, puller, rootfs.NewBuilder(fx.mkfs), guest, t.TempDir(), silentLogger()).
			WithStorage(n.cache).
			WithGrypeRun(func(context.Context, string) (*ScanResult, error) { return producedScanResult(t, false), nil })
		n.vmmClient = &parentHook{before: func(int) error { return nil }}
		if _, err := n.RouteBaseGenerations(reselectArch, n.env); err != nil {
			t.Fatal(err)
		}
		return n
	}
	fx.old, fx.new = node("rc.423"), node("rc.425")
	return fx
}

func (fx *rolloutFixture) current(t *testing.T, key string) state.BaseImageProducer {
	t.Helper()
	producer, err := fx.store.GetCurrentBaseImageProducer(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	return producer
}

// requireScanned fails unless the current base of key has its own passed scan.
func (fx *rolloutFixture) requireScanned(t *testing.T, key string) {
	t.Helper()
	producer := fx.current(t, key)
	scan, err := fx.store.GetCurrentBaseImageScan(t.Context(), key)
	if err != nil || scan.Input.BaseProducerID != producer.ID || scan.Input.Status != "complete" {
		t.Fatalf("scan of the current base = %+v, %v; want a passed scan of %s", scan.Input, err, producer.ID)
	}
}

// production-us, 2026-12-29 08:35-09:24Z, rc.425 rollout: while bhs-2 ran
// rc.425 and bhs-3 rc.423, their deploys published the shared Debian parent
// eight times, each time building the base the other release had replaced.
//
// spec: §4.6
func TestRolloutNodesSelectTheirPublishedBaseAgain(t *testing.T) {
	fx := newRolloutFixture(t)
	oldBase, newBase := fx.old.deploy(t), fx.new.deploy(t)
	if fx.mkfs.builds != 4 {
		t.Fatalf("first deploys built %d bases, want a parent and a node24 for each release", fx.mkfs.builds)
	}
	parent := fx.current(t, reselectParentKey)

	for i := range 3 {
		if got := fx.old.deploy(t); got.ID != oldBase.ID {
			t.Fatalf("round %d: the old release staged %s, want its published %s", i, got.ID, oldBase.ID)
		}
		if got := fx.current(t, reselectNodeKey); got.ID != oldBase.ID {
			t.Fatalf("round %d: current node24 = %s, want the old release's %s", i, got.ID, oldBase.ID)
		}
		fx.requireScanned(t, reselectNodeKey)
		// Taking the parent is what broke the other node's child builds.
		if got := fx.current(t, reselectParentKey); got.ID != parent.ID {
			t.Fatalf("round %d: a deploy that reused its node24 changed the shared Debian parent", i)
		}
		if got := fx.new.deploy(t); got.ID != newBase.ID {
			t.Fatalf("round %d: the new release staged %s, want its published %s", i, got.ID, newBase.ID)
		}
		fx.requireScanned(t, reselectNodeKey)
	}
	if fx.mkfs.builds != 4 {
		t.Fatalf("later deploys built %d more bases, want none", fx.mkfs.builds-4)
	}
}

// spec: §4.6
func TestReselectedBaseIsTheOneInSharedStorage(t *testing.T) {
	sharedKey := func(n releaseNode) string { return storagekey.BaseGeneration(reselectNodeKey, n.childRef) }
	for _, tt := range []struct {
		name    string
		damage  func(t *testing.T, fx *rolloutFixture)
		rebuilt bool
	}{
		{name: "shared copy holds other bytes", damage: func(t *testing.T, fx *rolloutFixture) {
			if err := fx.fleet.shared.Put(t.Context(), sharedKey(fx.old), bytes.NewReader([]byte("bytes of a build that was refused"))); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "shared copy is gone", damage: func(t *testing.T, fx *rolloutFixture) {
			if err := fx.fleet.shared.Delete(t.Context(), sharedKey(fx.old)); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "neither copy is the published one", rebuilt: true, damage: func(t *testing.T, fx *rolloutFixture) {
			if err := fx.old.cache.Put(t.Context(), reselectNodeKey, bytes.NewReader([]byte("other bytes"))); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fx := newRolloutFixture(t)
			published := fx.old.deploy(t)
			fx.new.deploy(t)
			tt.damage(t, fx)

			got := fx.old.deploy(t)
			if rebuilt := got.ID != published.ID; rebuilt != tt.rebuilt {
				t.Fatalf("rebuilt = %v, want %v", rebuilt, tt.rebuilt)
			}
			if fx.current(t, reselectNodeKey).ID != got.ID {
				t.Fatal("the staged base is not the current one")
			}
			fx.requireScanned(t, reselectNodeKey)
			stored, err := fx.fleet.shared.Get(t.Context(), sharedKey(fx.old))
			if err != nil {
				t.Fatal(err)
			}
			if err := verifyBaseArtifactBytes(t.Context(), stored, got.Input.Artifact); err != nil {
				t.Fatalf("shared storage does not hold the current base: %v", err)
			}
			if named := fx.fleet.scanImage(sharedKey(fx.old)); named != fx.old.childRef {
				t.Fatalf("shared scan names %q, want %q", named, fx.old.childRef)
			}
		})
	}
}

// sharedScan is the scan of node24 the cold boots of release n read.
func (fx *rolloutFixture) sharedScan(t *testing.T, n releaseNode) baseScanCompatibility {
	t.Helper()
	var sidecar baseScanCompatibility
	key := wire.ScanKeyForBaseKey(storagekey.BaseGeneration(reselectNodeKey, n.childRef))
	if err := json.Unmarshal(readStored(t, fx.fleet.shared, key), &sidecar); err != nil {
		t.Fatal(err)
	}
	return sidecar
}

// One storage error while a release takes its base back leaves the deploy for
// a retry, and a failed read never refuses cold boots on a healthy base.
//
// spec: §4.6
func TestReselectingABaseOutlastsAStorageError(t *testing.T) {
	outage := errors.New("s3: request timed out")
	for _, tt := range []struct {
		name string
		fail func(t *testing.T, s *hookedStore, key string)
		// refused: the shared copy really is unusable, so boots on it must
		// wait for the retry.
		refused bool
	}{
		{name: "the read fails", fail: func(_ *testing.T, s *hookedStore, key string) {
			s.onGet[key] = func() (io.ReadCloser, error) { return nil, outage }
		}},
		{name: "the read stops half way", fail: func(_ *testing.T, s *hookedStore, key string) {
			s.onGet[key] = func() (io.ReadCloser, error) {
				return io.NopCloser(io.MultiReader(bytes.NewReader(make([]byte, 100)), iotest.ErrReader(outage))), nil
			}
		}},
		{name: "the copy is gone and its upload fails", refused: true, fail: func(t *testing.T, s *hookedStore, key string) {
			if err := s.Delete(t.Context(), key); err != nil {
				t.Fatal(err)
			}
			s.onPut[key] = func() (io.ReadCloser, error) { return nil, outage }
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fx := newRolloutFixture(t)
			published := fx.old.deploy(t)
			theirs := fx.new.deploy(t)
			builds := fx.mkfs.builds
			tt.fail(t, fx.shared, storagekey.BaseGeneration(reselectNodeKey, fx.old.childRef))

			_, err := fx.old.EnsureRuntimeBase(t.Context(), RuntimeNode24, reselectArch, fx.old.env)
			if err = runtimeBaseStagingError(err); !errors.Is(err, errRuntimeBaseStale) || !errors.Is(err, outage) {
				t.Fatalf("deploy during the outage = %v, want one that is retried", err)
			}
			if got := fx.current(t, reselectNodeKey); got.ID != theirs.ID {
				t.Fatalf("current base = %s, want the other release's %s", got.ID, theirs.ID)
			}
			if refused := fx.sharedScan(t, fx.old).Findings[SeverityCritical] == wire.BaseScanFailedCount; refused != tt.refused {
				t.Fatalf("cold boots refused = %v, want %v", refused, tt.refused)
			}

			if got := fx.old.deploy(t); got.ID != published.ID || fx.mkfs.builds != builds {
				t.Fatalf("retry staged %s after %d builds, want the published %s and none", got.ID, fx.mkfs.builds-builds, published.ID)
			}
			if scan := fx.sharedScan(t, fx.old); scan.Findings[SeverityCritical] != 0 || scan.Image != fx.old.childRef {
				t.Fatalf("shared scan after the retry = %+v", scan)
			}
		})
	}
}

// While a node checks the shared copy, another node of its release publishes
// a newer base there. The older one must not become current over it.
//
// spec: §4.6
func TestReselectingABaseKeepsANewerPublication(t *testing.T) {
	fx := newRolloutFixture(t)
	published := fx.old.deploy(t)
	fx.new.deploy(t)
	newer := published.Input
	newer.ID = uuid.NewString()
	fx.shared.onGet[storagekey.BaseGeneration(reselectNodeKey, fx.old.childRef)] = func() (io.ReadCloser, error) {
		// The other node takes the parent back and builds on it.
		if _, err := fx.store.SelectBaseImageProducer(t.Context(), newer.ParentProducerID, fx.current(t, reselectParentKey).ID); err != nil {
			t.Errorf("the other node selects the parent: %v", err)
		}
		if _, err := fx.store.PublishBaseImageProducer(t.Context(), newer); err != nil {
			t.Errorf("the other node publishes node24: %v", err)
		}
		return nil, nil
	}

	_, err := fx.old.EnsureRuntimeBase(t.Context(), RuntimeNode24, reselectArch, fx.old.env)
	if err = runtimeBaseStagingError(err); !errors.Is(err, errRuntimeBaseStale) {
		t.Fatalf("select over a newer publication = %v, want one that is retried", err)
	}
	if got := fx.current(t, reselectNodeKey); got.ID != newer.ID {
		t.Fatalf("current base = %s, want the newer %s", got.ID, newer.ID)
	}
	if got := fx.old.deploy(t); got.ID != newer.ID {
		t.Fatalf("retry staged %s, want the newer %s", got.ID, newer.ID)
	}
}

// A base whose newest scan failed must not come back with an older pass: it is
// scanned again, and boots on it stay refused while that fails.
//
// spec: §4.6
func TestReselectedBaseIsScannedAgainAfterAFailedScan(t *testing.T) {
	for _, tt := range []struct {
		name     string
		rescan   error
		verdict  string
		critical int
	}{
		{name: "the new scan passes", verdict: "complete"},
		{name: "the new scan fails too", rescan: errors.New("grype: database expired"), verdict: "failed", critical: wire.BaseScanFailedCount},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fx := newRolloutFixture(t)
			published := fx.old.deploy(t)
			failed := state.BaseImageScanInput{ID: uuid.NewString(), BaseProducerID: published.ID, BaseInputHash: published.InputHash,
				Artifact: published.Input.Artifact, SourceReference: published.Input.SourceReference, Status: "failed", Failure: "scanner_unavailable"}
			if _, err := fx.store.PublishBaseImageScan(t.Context(), failed); err != nil {
				t.Fatal(err)
			}
			fx.new.deploy(t)
			scans := 0
			fx.old.WithGrypeRun(func(context.Context, string) (*ScanResult, error) {
				scans++
				if tt.rescan != nil {
					return nil, tt.rescan
				}
				return producedScanResult(t, false), nil
			})

			if got := fx.old.deploy(t); got.ID != published.ID {
				t.Fatalf("staged %s, want the published %s", got.ID, published.ID)
			}
			scan, err := fx.store.GetCurrentBaseImageScan(t.Context(), reselectNodeKey)
			if err != nil || scan.Input.Status != tt.verdict || scan.ID == failed.ID || scans == 0 {
				t.Fatalf("current scan = %s %q after %d scans, %v; want a new one that is %q", scan.ID, scan.Input.Status, scans, err, tt.verdict)
			}
			if sidecar := fx.sharedScan(t, fx.old); sidecar.Findings[SeverityCritical] != tt.critical {
				t.Fatalf("shared scan reports %d critical findings, want %d", sidecar.Findings[SeverityCritical], tt.critical)
			}
		})
	}
}

// The parent has no parent of its own, so staging it alone must still stage it.
func TestEnsureRuntimeBaseStagesTheParentItself(t *testing.T) {
	fx := newRolloutFixture(t)
	for i := range 2 {
		got, err := fx.old.EnsureRuntimeBase(t.Context(), RuntimeDebianParent, reselectArch, fx.old.env)
		if err != nil || got.Producer.Input.SourceReference != fx.old.parentRef || got.Skipped != (i == 1) {
			t.Fatalf("stage %d = %+v, %v", i, got, err)
		}
	}
	if fx.mkfs.builds != 1 {
		t.Fatalf("built the parent %d times", fx.mkfs.builds)
	}
}
