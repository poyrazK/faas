package imaged

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/rootfs"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
)

func TestLayerReusePreviousCorruptArtifactRebuilds(t *testing.T) {
	root := t.TempDir()
	be, err := storage.NewLocalStorageBackend(root)
	if err != nil {
		t.Fatal(err)
	}
	builder := &reuseBuilder{fakeBuilder: &fakeBuilder{}}
	h := New(state.NewMemStore(), &fakeNotifier{}, fakePuller{}, builder, "./init", root, silentLogger()).
		WithStorage(be).WithLayerReuse(t.TempDir())
	app := state.App{ID: "app-1", AccountID: "acct-1", Slug: "app"}
	build := func(id string, port int) rootfs.BuildResult {
		t.Helper()
		in := rootfs.BuildInput{StorageKey: "apps/app/" + id + ".ext4", Storage: be, Manifest: api.AppManifest{Port: port}}
		result, err := h.buildOrReuseAppLayer(t.Context(), strings.Repeat("a", 64), app, state.Deployment{ID: id}, in, nil)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	old := build("first", 8080)
	build("second", 8081)
	if err := be.Put(t.Context(), old.ImageKey, strings.NewReader("bad bytes")); err != nil {
		t.Fatal(err)
	}
	back := build("third", 8080)
	if builder.republishes != 1 || len(builder.calls) != 2 || back.ArtifactDigest != old.ArtifactDigest {
		t.Fatalf("corrupt prior artifact: builds=%d republishes=%d digest=%s", len(builder.calls), builder.republishes, back.ArtifactDigest)
	}
}

func TestLayerReuseIndexUpgradeAndDowngrade(t *testing.T) {
	x := &layerReuseIndex{dir: t.TempDir()}
	key := strings.Repeat("a", 64)
	old := testLayerRecord("old")
	old.InputManifest = &api.AppManifest{Port: 80}
	old.FinalManifest = old.InputManifest
	if err := x.write(x.keyPath(key), old); err != nil {
		t.Fatal(err)
	}
	next := testLayerRecord("new")
	next.InputManifest = &api.AppManifest{Port: 81}
	next.FinalManifest = next.InputManifest
	if err := x.put(key, next, false); err != nil {
		t.Fatal(err)
	}
	if entry, ok := x.get(key); !ok || entry.Previous == nil || entry.Previous.StorageKey != old.StorageKey {
		t.Fatal("upgrading lost the old single-record entry")
	}
	var legacy layerReuseRecord
	if !x.read(x.keyPath(key), &legacy) || legacy.StorageKey != next.StorageKey || !legacy.hasManifests() || legacy.InputManifest.Port != 81 {
		t.Fatal("older workers cannot read the latest record")
	}
}

func TestLayerReuseVariantBound(t *testing.T) {
	x := &layerReuseIndex{dir: t.TempDir()}
	key := strings.Repeat("a", 64)
	save := func(dep string, port, size int) {
		t.Helper()
		r := testLayerRecord(dep)
		r.InputManifest = &api.AppManifest{Port: port, Env: map[string]string{"SETTING": strings.Repeat("x", size)}}
		r.FinalManifest = r.InputManifest
		if err := x.put(key, r, false); err != nil {
			t.Fatal(err)
		}
	}
	save("one", 8080, 10)
	save("two", 8081, 10)
	save("three", 8082, 10)
	record, ok := x.get(key)
	if !ok || record.DeploymentID != "three" || record.Previous == nil || record.Previous.DeploymentID != "two" {
		t.Fatal("expected only the latest two settings")
	}
	// Each individual record still fits. Combining them exceeds the
	// existing index file limit and must preserve the newest one.
	save("large", 8083, api.ImagedLayerReuseRecordMaxBytes/3)
	save("new", 8084, api.ImagedLayerReuseRecordMaxBytes/3)
	record, ok = x.get(key)
	if !ok || record.DeploymentID != "new" || record.Previous != nil {
		t.Fatal("oversized pair displaced the current layer")
	}
	info, err := os.Stat(x.keyPath(key))
	if err != nil || info.Size() > api.ImagedLayerReuseRecordMaxBytes {
		t.Fatalf("unbounded index file: %v, %v", info, err)
	}
}

func TestLayerReusePreviousRejectsMismatchedIdentity(t *testing.T) {
	x := &layerReuseIndex{dir: t.TempDir()}
	key := strings.Repeat("e", 64)
	root := t.TempDir()
	be, err := storage.NewLocalStorageBackend(root)
	if err != nil {
		t.Fatal(err)
	}
	current, previous := testLayerRecord("latest"), testLayerRecord("other")
	current.InputManifest = &api.AppManifest{Port: 80}
	current.FinalManifest = current.InputManifest
	previous.InputManifest = &api.AppManifest{Port: 81}
	previous.FinalManifest = previous.InputManifest
	if err := be.Put(t.Context(), previous.StorageKey, strings.NewReader("fake ext4")); err != nil {
		t.Fatal(err)
	}
	for _, reason := range []string{"account", "deployment", "key", "manifest"} {
		record := previous
		in := rootfs.BuildInput{Manifest: *previous.InputManifest, Storage: be, StorageKey: "apps/a/next.ext4"}
		switch reason {
		case "account":
			record.AccountID = "unrelated"
		case "deployment":
			record.DeploymentID = "next"
		case "key":
			in.StorageKey = record.StorageKey
		case "manifest":
			in.Manifest.Port++
		}
		if err := x.write(x.keyPath(key), layerReuseEntry{layerReuseRecord: current, Previous: &record}); err != nil {
			t.Fatal(err)
		}
		builder := &reuseBuilder{fakeBuilder: &fakeBuilder{}}
		h := &Handler{layerReuse: x, builder: builder, log: silentLogger()}
		_, ok := h.reuseAppLayer(context.Background(), key, state.App{AccountID: "acct"}, state.Deployment{ID: "next"}, in)
		if ok || builder.republishes != 0 || len(builder.patches) != 0 {
			t.Fatalf("%s mismatch used a previous layer", reason)
		}
	}
	if _, err := os.Stat(filepath.Join(root, previous.StorageKey)); err != nil {
		t.Fatalf("previous layer changed: %v", err)
	}
}
