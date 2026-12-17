package imaged

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

func TestScanStagingPinsTheOpenedCacheEntry(t *testing.T) {
	ctx := t.Context()
	cache, err := storage.NewLocalCacheBackend(remoteOnlyBackend{newMemoBackend(t)}, t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	h := newTestHandler(t)
	dep := state.Deployment{ID: "promoted", RootfsKey: memoLayerKey}
	putLayer(t, cache, memoLayerKey, "first")
	path, ok, err := cache.LocalPath(memoLayerKey)
	if !ok || err != nil {
		t.Fatalf("cache path missing: %v", err)
	}
	dir, cleanup, err := h.stageScanExt4(ctx, cache, state.App{Slug: "renamed"}, dep)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	target := filepath.Join(dir, "rootfs.ext4")
	original, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	staged, err := os.Lstat(target)
	if err != nil || !os.SameFile(original, staged) {
		t.Fatalf("staging did not retain the cache inode: %v", err)
	}
	putLayer(t, cache, memoLayerKey, "second")
	if body, err := os.ReadFile(target); err != nil || string(body) != "first" {
		t.Fatalf("staged bytes changed during replacement: %q %v", body, err)
	}
	cleanup()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("staging leaked: %v", err)
	}
	if body, err := os.ReadFile(path); err != nil || string(body) != "second" {
		t.Fatalf("cleanup damaged replacement: %q %v", body, err)
	}
}

// Hide only LinkTo to compare staging the same cached image on the same disk.
type copyOnlyScanCache struct{ storage.StorageBackend }

func (c copyOnlyScanCache) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	r, err := c.StorageBackend.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	return struct{ io.ReadCloser }{r}, nil
}

func BenchmarkStageCachedExt4(b *testing.B) {
	parent, err := storage.NewLocalStorageBackend(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	cache, err := storage.NewLocalCacheBackend(remoteOnlyBackend{parent}, b.TempDir(), 64<<20)
	if err != nil {
		b.Fatal(err)
	}
	if err := cache.Put(b.Context(), memoLayerKey, bytes.NewReader(bytes.Repeat([]byte("x"), 16<<20))); err != nil {
		b.Fatal(err)
	}
	h := &Handler{appsRoot: b.TempDir()}
	dep := state.Deployment{RootfsKey: memoLayerKey}
	for _, tc := range []struct {
		name  string
		store storage.StorageBackend
	}{{"copy", copyOnlyScanCache{cache}}, {"link", cache}} {
		b.Run(tc.name, func(b *testing.B) {
			for b.Loop() {
				_, cleanup, err := h.stageScanExt4(b.Context(), tc.store, state.App{}, dep)
				if err != nil {
					b.Fatal(err)
				}
				cleanup()
			}
		})
	}
}

type scanStreamBackend struct {
	storage.StorageBackend
	stream *scanTestStream
}

func (b scanStreamBackend) Get(context.Context, string) (io.ReadCloser, error) {
	return b.stream, nil
}

type scanTestStream struct {
	io.Reader
	linked, closed bool
	closeErr       error
}

func (s *scanTestStream) LinkTo(string) error {
	s.linked = true
	return errors.New("different filesystems")
}

func (s *scanTestStream) Close() error {
	s.closed = true
	return s.closeErr
}

func TestScanStagingCopyFallbackAndCheckpointStream(t *testing.T) {
	h := newTestHandler(t)
	app, dep := state.App{Slug: "web"}, state.Deployment{ID: "dep"}
	stream := &scanTestStream{Reader: strings.NewReader("layer")}
	dir, cleanup, err := h.stageScanExt4(t.Context(), scanStreamBackend{stream: stream}, app, dep)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if !stream.linked || !stream.closed {
		t.Fatal("expected a link attempt and a closed reader")
	}
	body, err := os.ReadFile(filepath.Join(dir, "rootfs.ext4"))
	if err != nil || string(body) != "layer" {
		t.Fatalf("copy fallback: %q %v", body, err)
	}
	want, err := digestScanArtifact(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, closeErr := range []error{nil, io.ErrUnexpectedEOF} {
		stream := &scanTestStream{Reader: strings.NewReader("layer"), closeErr: closeErr}
		digest, err := h.digestStoredScanArtifact(t.Context(), scanStreamBackend{stream: stream}, app, dep)
		if stream.linked || !stream.closed || !errors.Is(err, closeErr) ||
			(closeErr == nil && digest != want) || (closeErr != nil && digest != "") {
			t.Fatalf("remote checkpoint: digest=%q err=%v stream=%+v", digest, err, stream)
		}
	}
}

func TestPublishedDigestSkipsOnlyReusableScans(t *testing.T) {
	ctx := t.Context()
	store, app, first := seedAbuseScanDeployment(t)
	be := stagedCopyBackend{newMemoBackend(t)}
	var starts atomic.Int32
	dbTime := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano)
	h := newTestHandler(t).WithStorage(be).WithGrypeRun(func(context.Context, string) (*ScanResult, error) {
		starts.Add(1)
		return &ScanResult{ScannerVersion: "1", ScannerDBVersion: "v6", ScannerDBStatus: "valid", ScannerDBBuiltAt: dbTime}, nil
	})
	h.store = store
	for i, tc := range []struct {
		body       string
		enforce    bool
		wantStarts int32
	}{
		{"first", false, 1},
		{"first", false, 1},
		{"changed", false, 2},
		{"changed", true, 3},
	} {
		dep := first
		if i > 0 {
			var err error
			dep, err = store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: first.Kind, ImageDigest: first.ImageDigest})
			if err != nil {
				t.Fatal(err)
			}
		}
		key := storagekey.AppLayer(app.Slug, dep.ID)
		putLayer(t, be, key, tc.body)
		digest, err := digestScanBytes(strings.NewReader(tc.body))
		if err != nil {
			t.Fatal(err)
		}
		h.layerDigests.record(be, key, digest)
		if tc.enforce {
			app.SecurityPolicy = api.AppSecurityPolicyEnforce
		}
		if err := h.runDeployScan(ctx, app, dep); err != nil {
			t.Fatal(err)
		}
		got, err := store.DeploymentByID(ctx, dep.ID)
		if err != nil {
			t.Fatal(err)
		}
		result := decodeScanEvidence(got.ScanResult)
		if starts.Load() != tc.wantStarts || result == nil || result.ArtifactDigest != digest ||
			(i == 1 && result.ReusedFrom != first.ID) || (i != 1 && result.ReusedFrom != "") {
			t.Fatalf("scan %d: started %d, result %+v", i, starts.Load(), result)
		}
		if tc.enforce {
			if err := h.validatePreparedImageScan(ctx, app, got); err != nil || starts.Load() != tc.wantStarts {
				t.Fatalf("fresh checkpoint scanned again: %v", err)
			}
			putLayer(t, be, key, "rotated")
			h.WithGrypeRun(func(context.Context, string) (*ScanResult, error) {
				return nil, errors.New("scanner unavailable")
			})
			if err := h.validatePreparedImageScan(ctx, app, got); !errors.Is(err, errSecurityScanBlocked) {
				t.Fatalf("changed checkpoint passed enforce mode: %v", err)
			}
		}
	}
}
