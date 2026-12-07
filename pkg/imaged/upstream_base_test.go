package imaged

// adr: 20261205152258

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/imagechain"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
	"github.com/onebox-faas/faas/pkg/wire"
)

// upstreamTestResolver resolves catalog tags to fixed single-manifest images.
type upstreamTestResolver struct {
	oci.Puller
	byRef map[string]oci.ImageResolution
	calls []string
}

func (r *upstreamTestResolver) ResolveImage(_ context.Context, ref string, _ *oci.BasicAuth) (oci.ImageResolution, error) {
	r.calls = append(r.calls, ref)
	res, ok := r.byRef[ref]
	if !ok {
		return oci.ImageResolution{}, errors.New("not found")
	}
	return res, nil
}

// upstreamTestImage is a resolved single-manifest linux/amd64 image of repo
// with the given DiffIDs.
func upstreamTestImage(t *testing.T, repo string, diffIDs []string) oci.ImageResolution {
	t.Helper()
	config, err := json.Marshal(map[string]any{"os": "linux", "architecture": "amd64",
		"rootfs": map[string]any{"type": "layers", "diff_ids": diffIDs}})
	if err != nil {
		t.Fatal(err)
	}
	layers := make([]oci.Descriptor, 0, len(diffIDs))
	for _, d := range diffIDs {
		layers = append(layers, oci.Descriptor{MediaType: "application/vnd.oci.image.layer.v1.tar+gzip", Digest: imagechain.Digest([]byte("blob of " + d)), Size: 1})
	}
	manifest, err := json.Marshal(oci.Manifest{SchemaVersion: 2, MediaType: "application/vnd.oci.image.manifest.v1+json",
		Config: oci.Descriptor{MediaType: "application/vnd.oci.image.config.v1+json", Digest: imagechain.Digest(config), Size: int64(len(config))}, Layers: layers})
	if err != nil {
		t.Fatal(err)
	}
	digest := imagechain.Digest(manifest)
	evidence := &imagechain.Evidence{SourceManifest: manifest, Config: config}
	if _, err := imagechain.Validate(evidence, digest, digest); err != nil {
		t.Fatalf("fixture evidence invalid: %v", err)
	}
	return oci.ImageResolution{SourceReference: repo + "@" + digest, SourceDigest: digest, Reference: repo + "@" + digest, Digest: digest, Evidence: evidence}
}

func diffs(names ...string) []string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		out = append(out, imagechain.Digest([]byte(n)))
	}
	return out
}

func newUpstreamTestHandler(t *testing.T, resolver *upstreamTestResolver, store state.Store) (*Handler, storage.StorageBackend) {
	t.Helper()
	be, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &Handler{oci: resolver, store: store, storage: be, log: silentLogger()}, be
}

func TestMatchUpstreamBaseLongestPrefix(t *testing.T) {
	alpine := upstreamIndexEntry{Name: "node22-alpine", SelectedDigest: "sha256:b", DiffIDs: diffs("os", "node")}
	shorter := upstreamIndexEntry{Name: "node24-alpine", SelectedDigest: "sha256:a", DiffIDs: diffs("os")}
	alias := upstreamIndexEntry{Name: "node24-alpine", SelectedDigest: "sha256:c", DiffIDs: diffs("os", "node")}
	entries := []upstreamIndexEntry{shorter, alias, alpine}

	got, ok := matchUpstreamBase(entries, diffs("os", "node", "app"))
	if !ok || got.SelectedDigest != "sha256:b" {
		t.Fatalf("match = %+v %v; want the longest chain, tie to the lower name", got, ok)
	}
	if got, ok := matchUpstreamBase(entries, diffs("os", "other")); !ok || got.Name != "node24-alpine" || len(got.DiffIDs) != 1 {
		t.Fatalf("match = %+v %v; want the one-layer prefix", got, ok)
	}
	if got, ok := matchUpstreamBase(entries, diffs("os", "node")); !ok || got.SelectedDigest != "sha256:b" {
		t.Fatalf("an image with no layers of its own still matches: %+v %v", got, ok)
	}
	if _, ok := matchUpstreamBase(entries, diffs("debian", "node")); ok {
		t.Fatal("an unrelated chain matched")
	}
	if _, ok := matchUpstreamBase(entries, nil); ok {
		t.Fatal("an empty chain matched")
	}
}

func TestUpstreamIndexRefreshAndLoad(t *testing.T) {
	ctx := context.Background()
	node := upstreamTestImage(t, "docker.io/library/node", diffs("alpine", "node22"))
	resolver := &upstreamTestResolver{byRef: map[string]oci.ImageResolution{"docker.io/library/node:22-alpine": node}}
	h, be := newUpstreamTestHandler(t, resolver, nil)

	if err := h.RefreshUpstreamBaseIndex(ctx); err == nil {
		t.Fatal("refresh hid the tags it could not resolve")
	}
	key := storagekey.UpstreamBaseIndexEntry("node22-alpine", strings.TrimPrefix(node.Digest, "sha256:"))
	first, err := readUpstreamIndexEntry(ctx, be, key)
	if err != nil {
		t.Fatalf("index entry not written: %v", err)
	}
	if first.Reference != node.Reference || first.Tag != "22-alpine" || !slices.Equal(first.DiffIDs, diffs("alpine", "node22")) {
		t.Fatalf("index entry = %+v", first)
	}

	// A second poll keeps FirstSeen and moves LastSeen.
	first.FirstSeen = first.FirstSeen.Add(-48 * time.Hour)
	putIndexEntry(t, be, key, first)
	if err := h.RefreshUpstreamBaseIndex(ctx); err == nil {
		t.Fatal("expected the unresolvable tags to be reported")
	}
	second, err := readUpstreamIndexEntry(ctx, be, key)
	if err != nil || !second.FirstSeen.Equal(first.FirstSeen) || !second.LastSeen.After(first.FirstSeen) {
		t.Fatalf("second poll = %+v %v", second, err)
	}

	now := time.Now()
	entries, err := h.loadUpstreamIndex(ctx, now)
	if err != nil || len(entries) != 1 || entries[0].Name != "node22-alpine" {
		t.Fatalf("load = %+v %v", entries, err)
	}
	// Past the retention window the digest no longer matches.
	if entries, _ := h.loadUpstreamIndex(ctx, now.Add(api.UpstreamBaseIndexRetention+time.Hour)); len(entries) != 0 {
		t.Fatalf("expired entry loaded: %+v", entries)
	}
}

func TestUpstreamIndexEntryUsableRejectsMislabeledEntries(t *testing.T) {
	now := time.Now()
	digest := "sha256:" + strings.Repeat("ab", 32)
	good := upstreamIndexEntry{Name: "node22-alpine", Reference: "docker.io/library/node@" + digest, SelectedDigest: digest,
		Tag: "22-alpine", DiffIDs: diffs("os"), LastSeen: now}
	key := storagekey.UpstreamBaseIndexEntry(good.Name, strings.Repeat("ab", 32))
	h := &Handler{}
	if !h.upstreamIndexEntryUsable(good, key, now) {
		t.Fatal("a valid entry was rejected")
	}
	for name, mutate := range map[string]func(*upstreamIndexEntry){
		"other repository": func(e *upstreamIndexEntry) { e.Reference = "docker.io/evil/node@" + digest },
		"other digest":     func(e *upstreamIndexEntry) { e.Reference = "docker.io/library/node@sha256:" + strings.Repeat("cd", 32) },
		"left the catalog": func(e *upstreamIndexEntry) { e.Name = "ubuntu" },
		"no chain":         func(e *upstreamIndexEntry) { e.DiffIDs = nil },
		"expired":          func(e *upstreamIndexEntry) { e.LastSeen = now.Add(-api.UpstreamBaseIndexRetention - time.Hour) },
		"other name's key": func(e *upstreamIndexEntry) { e.Name = "node24-alpine" },
		// lts-alpine moved to node26-alpine: digests it indexed as node24-alpine retire.
		"tag left the entry": func(e *upstreamIndexEntry) { e.Tag = "lts-alpine" },
		"no tag":             func(e *upstreamIndexEntry) { e.Tag = "" },
	} {
		e := good
		mutate(&e)
		if h.upstreamIndexEntryUsable(e, key, now) {
			t.Fatalf("%s: entry accepted", name)
		}
	}
	// The test registry override re-homes the catalog: the docker.io entry
	// no longer belongs, one from the override host does.
	moved := (&Handler{}).WithUpstreamBaseRegistry("127.0.0.1:5000")
	if moved.upstreamIndexEntryUsable(good, key, now) {
		t.Fatal("override still accepts the catalog registry")
	}
	local := good
	local.Reference = "127.0.0.1:5000/library/node@" + digest
	if !moved.upstreamIndexEntryUsable(local, key, now) || h.upstreamIndexEntryUsable(local, key, now) {
		t.Fatal("override host entry: want accepted only with the override")
	}
}

func TestUpstreamBaseForNeedsTheFlagAndAChain(t *testing.T) {
	ctx := context.Background()
	node := upstreamTestImage(t, "docker.io/library/node", diffs("alpine", "node22"))
	resolver := &upstreamTestResolver{byRef: map[string]oci.ImageResolution{"docker.io/library/node:22-alpine": node}}
	h, _ := newUpstreamTestHandler(t, resolver, nil)
	_ = h.RefreshUpstreamBaseIndex(ctx)

	customer := upstreamTestImage(t, "registry.example/team/app", diffs("alpine", "node22", "app"))
	prepared := preparedContainerWorkload{ImageResolution: customer}
	app, acct := state.App{Slug: "shop"}, state.Account{ID: "acct-1", Plan: api.PlanFree}
	dep := state.Deployment{Kind: state.DeploymentKindImage}

	if _, ok := h.upstreamBaseFor(ctx, app, dep, acct, prepared); ok {
		t.Fatal("matched with the flag unwired")
	}
	h.WithUpstreamBasesRelease(func(s platformflags.Subject) bool { return s.AccountID == "acct-1" })
	got, ok := h.upstreamBaseFor(ctx, app, dep, acct, prepared)
	if !ok || got.Runtime != api.UpstreamBaseRuntime("node22-alpine", node.Digest) || got.Entry.Reference != node.Reference {
		t.Fatalf("upstreamBaseFor = %+v %v", got, ok)
	}
	if _, ok := h.upstreamBaseFor(ctx, app, dep, state.Account{ID: "acct-2"}, prepared); ok {
		t.Fatal("matched for an account the flag does not release")
	}
	// schedd boots a runtime_base only for a direct container image.
	for name, a := range map[string]state.App{
		"app with a runtime": {Slug: "shop", Runtime: "node22"},
		"function":           {Slug: "shop", Type: state.AppTypeFunction},
	} {
		if _, ok := h.upstreamBaseFor(ctx, a, dep, acct, prepared); ok {
			t.Fatalf("matched a %s", name)
		}
	}
	if _, ok := h.upstreamBaseFor(ctx, app, state.Deployment{Kind: state.DeploymentKindTarball}, acct, prepared); ok {
		t.Fatal("matched a tarball deployment")
	}
	if _, ok := h.upstreamBaseFor(ctx, app, dep, acct, preparedContainerWorkload{}); ok {
		t.Fatal("matched an image without a resolved chain")
	}
	other := preparedContainerWorkload{ImageResolution: upstreamTestImage(t, "registry.example/team/app", diffs("debian", "app"))}
	if _, ok := h.upstreamBaseFor(ctx, app, dep, acct, other); ok {
		t.Fatal("matched an image on another base")
	}
}

func TestEnsureUpstreamBaseRefusesAMismatchedReference(t *testing.T) {
	h, _ := newUpstreamTestHandler(t, &upstreamTestResolver{}, nil)
	digest := "sha256:" + strings.Repeat("ab", 32)
	runtime := api.UpstreamBaseRuntime("node22-alpine", digest)
	for _, ref := range []string{
		"docker.io/library/node:22-alpine",                          // not a digest
		"docker.io/library/python@" + digest,                        // other repository
		"docker.io/library/node@sha256:" + strings.Repeat("cd", 32), // other digest
		"registry.example/library/node@" + digest,                   // other registry
	} {
		if _, err := h.EnsureUpstreamBase(context.Background(), runtime, ref, "amd64"); err == nil {
			t.Fatalf("EnsureUpstreamBase(%s) staged", ref)
		}
	}
	if _, err := h.EnsureUpstreamBase(context.Background(), "node22", "docker.io/library/node@"+digest, "amd64"); err == nil {
		t.Fatal("staged a runner runtime as an upstream base")
	}
}

// producerAgeStore reports a producer published at published[key] for the
// bases it lists and none for the rest.
type producerAgeStore struct {
	MemStore  *state.MemStore
	published map[string]time.Time
}

func (s *producerAgeStore) GetCurrentBaseImageProducer(_ context.Context, key string) (state.BaseImageProducer, error) {
	at, ok := s.published[key]
	if !ok {
		return state.BaseImageProducer{}, state.ErrNotFound
	}
	return state.BaseImageProducer{PublishedAt: at}, nil
}

func TestCollectUpstreamBases(t *testing.T) {
	ctx := context.Background()
	mem := state.NewMemStore()
	used := api.UpstreamBaseRuntime("node22-alpine", "sha256:"+strings.Repeat("ab", 32))
	unused := api.UpstreamBaseRuntime("python312-slim", "sha256:"+strings.Repeat("cd", 32))
	failedOnly := api.UpstreamBaseRuntime("python313-slim", "sha256:"+strings.Repeat("ef", 32))
	young := api.UpstreamBaseRuntime("node24-alpine", "sha256:"+strings.Repeat("12", 32))
	unrecorded := api.UpstreamBaseRuntime("node24-alpine", "sha256:"+strings.Repeat("34", 32))
	old := time.Now().Add(-api.UpstreamBaseUnusedRetention - time.Hour)
	fake := &producerAgeStore{MemStore: mem, published: map[string]time.Time{
		storagekey.BaseForArch(used, "amd64"):       old,
		storagekey.BaseForArch(unused, "amd64"):     old,
		storagekey.BaseForArch(failedOnly, "amd64"): old,
		storagekey.BaseForArch(young, "amd64"):      time.Now(),
	}}
	store := statetest.NewMem(fake)
	h, be := newUpstreamTestHandler(t, &upstreamTestResolver{}, store)

	acct, err := store.CreateAccount(ctx, "u@example.com", api.PlanHobby)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "shop", Type: state.AppTypeApp})
	if err != nil {
		t.Fatal(err)
	}
	for runtime, status := range map[string]state.DeploymentStatus{used: state.DeploySuperseded, failedOnly: state.DeployFailed} {
		dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Status: state.DeployImaging})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SetDeploymentRuntimeBase(ctx, dep.ID, runtime); err != nil {
			t.Fatalf("SetDeploymentRuntimeBase(%s): %v", runtime, err)
		}
		if err := store.UpdateDeploymentStatus(ctx, dep.ID, status, ""); err != nil {
			t.Fatal(err)
		}
	}
	put := func(key string) {
		if err := be.Put(ctx, key, bytes.NewReader([]byte("x"))); err != nil {
			t.Fatal(err)
		}
	}
	objects := map[string][]string{}
	for _, runtime := range []string{used, unused, failedOnly, young, unrecorded} {
		key := storagekey.BaseForArch(runtime, "amd64")
		objects[runtime] = []string{key, key + ".digest", wire.ScanKeyForBaseKey(key)}
		for _, k := range objects[runtime] {
			put(k)
		}
	}
	freshKey := storagekey.UpstreamBaseIndexEntry("node22-alpine", strings.Repeat("ab", 32))
	staleKey := storagekey.UpstreamBaseIndexEntry("node22-alpine", strings.Repeat("99", 32))
	putIndexEntry(t, be, freshKey, upstreamIndexEntry{Name: "node22-alpine", LastSeen: time.Now()})
	putIndexEntry(t, be, staleKey, upstreamIndexEntry{Name: "node22-alpine", LastSeen: time.Now().Add(-api.UpstreamBaseIndexRetention - time.Hour)})
	corruptKey := storagekey.UpstreamBaseIndexEntry("node22-alpine", strings.Repeat("88", 32))
	put(corruptKey)

	if err := h.CollectUpstreamBases(ctx, time.Now()); err != nil {
		t.Fatalf("CollectUpstreamBases: %v", err)
	}
	exists := func(key string) bool {
		rc, err := be.Get(ctx, key)
		if err != nil {
			return false
		}
		_ = rc.Close()
		return true
	}
	// Kept: recorded by a superseded deployment; unused but published
	// recently; unused with no producer yet (it may be mid-stage elsewhere).
	for _, runtime := range []string{used, young, unrecorded} {
		for _, k := range objects[runtime] {
			if !exists(k) {
				t.Fatalf("base object %s was removed", k)
			}
		}
	}
	for _, runtime := range []string{unused, failedOnly} {
		for _, k := range objects[runtime] {
			if exists(k) {
				t.Fatalf("unused base object %s was kept", k)
			}
		}
	}
	if !exists(freshKey) || exists(staleKey) || exists(corruptKey) {
		t.Fatalf("index gc: fresh kept=%v stale kept=%v corrupt kept=%v", exists(freshKey), exists(staleKey), exists(corruptKey))
	}
}

// A deployment that records a base after collection's first read keeps it:
// the deployments are read again before anything is deleted.
func TestCollectUpstreamBasesRereadsDeploymentsBeforeDeleting(t *testing.T) {
	ctx := context.Background()
	mem := state.NewMemStore()
	runtime := api.UpstreamBaseRuntime("node22-alpine", "sha256:"+strings.Repeat("ab", 32))
	key := storagekey.BaseForArch(runtime, "amd64")
	acct, err := mem.CreateAccount(ctx, "u@example.com", api.PlanHobby)
	if err != nil {
		t.Fatal(err)
	}
	app, err := mem.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "shop", Type: state.AppTypeApp})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := mem.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Status: state.DeployImaging})
	if err != nil {
		t.Fatal(err)
	}
	fake := &recordingProducerStore{producerAgeStore: producerAgeStore{MemStore: mem,
		published: map[string]time.Time{key: time.Now().Add(-api.UpstreamBaseUnusedRetention - time.Hour)}}}
	// The producer lookup sits between the two reads: record the base there.
	fake.onLookup = func() {
		if err := mem.SetDeploymentRuntimeBase(ctx, dep.ID, runtime); err != nil {
			t.Fatal(err)
		}
	}
	h, be := newUpstreamTestHandler(t, &upstreamTestResolver{}, statetest.NewMem(fake))
	if err := be.Put(ctx, key, bytes.NewReader([]byte("x"))); err != nil {
		t.Fatal(err)
	}
	if err := h.CollectUpstreamBases(ctx, time.Now()); err != nil {
		t.Fatalf("CollectUpstreamBases: %v", err)
	}
	rc, err := be.Get(ctx, key)
	if err != nil {
		t.Fatalf("a base recorded during collection was removed: %v", err)
	}
	_ = rc.Close()
}

type recordingProducerStore struct {
	producerAgeStore
	onLookup func()
}

func (s *recordingProducerStore) GetCurrentBaseImageProducer(ctx context.Context, key string) (state.BaseImageProducer, error) {
	if s.onLookup != nil {
		s.onLookup()
		s.onLookup = nil
	}
	return s.producerAgeStore.GetCurrentBaseImageProducer(ctx, key)
}

func TestUpstreamRuntimeOfBaseKey(t *testing.T) {
	runtime := "upstream-node22-alpine-0123456789abcdef01234567"
	if got, ok := upstreamRuntimeOfBaseKey(storagekey.BaseForArch(runtime, "amd64")); !ok || got != runtime {
		t.Fatalf("upstreamRuntimeOfBaseKey = %q %v", got, ok)
	}
	for _, key := range []string{"base/runner-node22-amd64.ext4", "base/upstream-node22-alpine-amd64.ext4", "apps/x.ext4", "base/" + runtime + ".ext4"} {
		if got, ok := upstreamRuntimeOfBaseKey(key); ok {
			t.Fatalf("upstreamRuntimeOfBaseKey(%s) = %q", key, got)
		}
	}
}

func putIndexEntry(t *testing.T, be storage.StorageBackend, key string, entry upstreamIndexEntry) {
	t.Helper()
	body, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	if err := be.Put(context.Background(), key, bytes.NewReader(body)); err != nil {
		t.Fatal(err)
	}
}
