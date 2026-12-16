package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func memKey(account, capture string) string {
	return "snap/sandbox-session-" + account + "/captures/" + capture + "/v2/mem"
}

// memImages writes a 2 MiB-ish sparse memory image and two later captures of
// it: each rewrites, zeroes and adds a few blocks of the one before.
func memImages(t *testing.T, dir string) (paths []string) {
	t.Helper()
	r := rand.New(rand.NewSource(7))
	const size = 512*driveDeltaBlock + 99
	blocks := map[int64][]byte{}
	for _, b := range []int64{0, 1, 5, 6, 7, 40, 41, 300, 301, 511} {
		blocks[b] = randomBlock(r)
	}
	for i, change := range [][]int64{nil, {5, 300, 420}, {6, 7, 100}} {
		next := map[int64][]byte{}
		for b, d := range blocks {
			next[b] = d
		}
		for _, b := range change {
			next[b] = randomBlock(r)
		}
		if i > 0 {
			next[41] = make([]byte, driveDeltaBlock) // freed and zeroed
		}
		blocks = next
		path := filepath.Join(dir, "mem"+string(rune('0'+i)))
		writeSparse(t, path, size, blocks)
		paths = append(paths, path)
	}
	return paths
}

// putNodeFirst writes key as a pause capture does: to the node only, with
// its base, then uploads it as the background publish does.
func putNodeFirst(t *testing.T, c *LocalCacheBackend, key, path, baseKey string) {
	t.Helper()
	f, err := os.Open(path) //nolint:forbidigo // test fixture.
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var r io.Reader = f
	if baseKey != "" {
		r = WithMemoryDeltaBase(f, baseKey)
	}
	if err := c.PutLocal(context.Background(), key, r); err != nil {
		t.Fatal(err)
	}
	if ok, err := c.PublishLocal(context.Background(), key); err != nil || !ok {
		t.Fatalf("publish %s: %v %v", key, ok, err)
	}
}

func TestMemDeltaChainUploadsDeltasAndRebuildsElsewhere(t *testing.T) {
	dir := t.TempDir()
	paths := memImages(t, dir)
	keys := []string{memKey("acct-1", "cap-1"), memKey("acct-1", "cap-2"), memKey("acct-1", "cap-3")}
	// Memory deltas need no cache switch: vmmd hands a base only with its own.
	cache, shared := newDeltaCache(t, dir, false)
	var wholes, deltas int
	var deltaBytes int64
	cache.SetDeltaObserver(DeltaObserver{CaptureUpload: func(sent int64, delta bool) {
		if delta {
			deltas++
			deltaBytes += sent
		} else {
			wholes++
		}
	}})
	putNodeFirst(t, cache, keys[0], paths[0], "")
	putNodeFirst(t, cache, keys[1], paths[1], keys[0])
	putNodeFirst(t, cache, keys[2], paths[2], keys[1])
	if wholes != 1 || deltas != 2 || deltaBytes == 0 || deltaBytes > 16*driveDeltaBlock {
		t.Fatalf("observed %d whole and %d delta uploads (%d bytes), want 1 and 2 small", wholes, deltas, deltaBytes)
	}

	if bytes.HasPrefix(parentBytes(t, shared, keys[0]), []byte(driveDeltaMagic)) {
		t.Fatal("the chain's first capture went up as a delta")
	}
	for _, key := range keys[1:] {
		up := parentBytes(t, shared, key)
		if !bytes.HasPrefix(up, []byte(driveDeltaMagic)) || len(up) > 8*driveDeltaBlock {
			t.Fatalf("%s: parent holds %d bytes, want a small delta", key, len(up))
		}
	}
	for i, key := range keys {
		if got, err := getBytes(t, cache, key); err != nil || !bytes.Equal(got, readAll(t, paths[i])) {
			t.Fatalf("%s: capturing node's entry differs (err %v)", key, err)
		}
	}

	// Another node rebuilds the newest capture through the chain.
	other, err := NewLocalCacheBackend(hiddenParent{shared}, filepath.Join(dir, "other-cache"), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	rebuilds := map[string]int{}
	other.SetDeltaObserver(DeltaObserver{Rebuild: func(kind string, _ time.Duration, failed bool) {
		if !failed {
			rebuilds[kind]++
		}
	}})
	if got, err := getBytes(t, other, keys[2]); err != nil || !bytes.Equal(got, readAll(t, paths[2])) {
		t.Fatalf("capture rebuilt on another node differs (err %v)", err)
	}
	if rebuilds["mem"] != 2 || len(rebuilds) != 1 {
		t.Fatalf("observed rebuilds %v, want 2 mem", rebuilds)
	}
}

func TestMemDeltaWithMissingBaseFailsTheFetch(t *testing.T) {
	dir := t.TempDir()
	paths := memImages(t, dir)
	base, key := memKey("acct-1", "cap-1"), memKey("acct-1", "cap-2")
	cache, shared := newDeltaCache(t, dir, false)
	putNodeFirst(t, cache, base, paths[0], "")
	putNodeFirst(t, cache, key, paths[1], base)
	if err := shared.Delete(context.Background(), base); err != nil {
		t.Fatal(err)
	}
	other, err := NewLocalCacheBackend(hiddenParent{shared}, filepath.Join(dir, "other-cache"), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	// The session resumes cold instead (ADR-20261122132055 §2).
	if _, err := getBytes(t, other, key); err == nil {
		t.Fatal("a delta whose base is gone was rebuilt")
	}
}

// failOnce fails the first parent Put of one key.
type failOnce struct {
	hiddenParent
	key    string
	failed bool
}

func (p *failOnce) Put(ctx context.Context, key string, r io.Reader) error {
	if key == p.key && !p.failed {
		p.failed = true
		return errors.New("parent unavailable")
	}
	return p.hiddenParent.Put(ctx, key, r)
}

func TestMemDeltaRetriedUploadIsStillADelta(t *testing.T) {
	dir := t.TempDir()
	paths := memImages(t, dir)
	base, key := memKey("acct-1", "cap-1"), memKey("acct-1", "cap-2")
	shared, err := NewLocalStorageBackend(filepath.Join(dir, "shared"))
	if err != nil {
		t.Fatal(err)
	}
	parent := &failOnce{hiddenParent: hiddenParent{shared}, key: key}
	cache, err := NewLocalCacheBackend(parent, filepath.Join(dir, "cache"), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	putNodeFirst(t, cache, base, paths[0], "")
	f, err := os.Open(paths[1]) //nolint:forbidigo // test fixture.
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := cache.PutLocal(context.Background(), key, WithMemoryDeltaBase(f, base)); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.PublishLocal(context.Background(), key); err == nil {
		t.Fatal("the first upload should fail")
	}
	if ok, err := cache.PublishLocal(context.Background(), key); err != nil || !ok {
		t.Fatalf("retry: %v %v", ok, err)
	}
	if !bytes.HasPrefix(parentBytes(t, shared, key), []byte(driveDeltaMagic)) {
		t.Fatal("the retried upload sent the whole image")
	}
}

func TestCheckDeltaBase(t *testing.T) {
	a1, a2 := memKey("acct-1", "cap-1"), memKey("acct-1", "cap-2")
	for _, tc := range []struct {
		name, key, base string
		ok              bool
	}{
		{"drive on layer", testDriveKey, testLayerKey, true},
		{"drive on drive", testDriveKey, "snap/dep-1/captures/cap-0/v2/drive", false},
		{"memory on earlier capture", a2, a1, true},
		{"memory on itself", a1, a1, false},
		{"memory on another account", a2, memKey("acct-2", "cap-1"), false},
		{"memory on an app snapshot", a2, "snap/dep-1/captures/cap-1/v2/mem", false},
		{"memory on a drive", a2, "snap/sandbox-session-acct-1/captures/cap-1/v2/drive", false},
		{"app snapshot memory", "snap/dep-1/captures/cap-2/v2/mem", "snap/dep-1/captures/cap-1/v2/mem", false},
		{"a layer", testLayerKey, testLayerKey, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := checkDeltaBase(tc.key, tc.base); (err == nil) != tc.ok {
				t.Fatalf("checkDeltaBase(%q, %q) = %v, want ok %v", tc.key, tc.base, err, tc.ok)
			}
		})
	}
}

func TestMemDeltaAppSnapshotsUploadWhole(t *testing.T) {
	dir := t.TempDir()
	paths := memImages(t, dir)
	base, key := "snap/dep-1/captures/cap-1/v2/mem", "snap/dep-1/captures/cap-2/v2/mem"
	cache, shared := newDeltaCache(t, dir, true)
	putDeltaFile(t, cache, base, paths[0], "")
	putDeltaFile(t, cache, key, paths[1], base)
	if !bytes.Equal(parentBytes(t, shared, key), readAll(t, paths[1])) {
		t.Fatal("an app snapshot's memory was uploaded as a delta")
	}
}

func TestDeltaRebuildDepthIsBounded(t *testing.T) {
	ctx := context.Background()
	var err error
	for i := 0; i < api.SandboxCaptureDeltaChainMax; i++ {
		if ctx, err = deeperDeltaRebuild(ctx, "k"); err != nil {
			t.Fatalf("depth %d refused: %v", i+1, err)
		}
	}
	if _, err := deeperDeltaRebuild(ctx, "k"); err == nil || !strings.Contains(err.Error(), "chain longer") {
		t.Fatalf("depth %d allowed: %v", api.SandboxCaptureDeltaChainMax+1, err)
	}
}
