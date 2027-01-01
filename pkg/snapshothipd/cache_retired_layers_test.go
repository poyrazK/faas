package snapshothipd

// adr: 20261114182830

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
)

type fakeRetiredRetention struct {
	fakeRetention
	retired map[string]bool
	err     error
	asked   map[string]bool
	before  time.Time
}

func (f *fakeRetiredRetention) RetiredLayerArtifactKeys(_ context.Context, keys []string, before time.Time) ([]string, error) {
	f.before = before
	f.asked = map[string]bool{}
	// A broken read must not remove what it returned alongside the error.
	var out []string
	for _, k := range keys {
		f.asked[k] = true
		if f.retired[k] {
			out = append(out, k)
		}
	}
	return out, f.err
}

// TestSweepCacheRemovesRetiredLayers: only a layer the ledger says was deleted
// goes. A retained or unknown layer, a live snapshot's layer and a layer not
// uploaded yet stay, as does everything when the ledger cannot be read.
func TestSweepCacheRemovesRetiredLayers(t *testing.T) {
	const (
		retiredLayer   = "apps/web/dep-old.ext4"
		retiredSidecar = "apps/web/dep-old-echo.ext4"
		retiredLegacy  = "layers/dep-old.ext4"
		retainedLayer  = "apps/web/dep-kept.ext4"
		localLayer     = "apps/web/dep-local.ext4"
	)
	for _, tc := range []struct {
		name string
		err  error
		gone map[string]bool
	}{
		{"ledger read", nil, map[string]bool{retiredLayer: true, retiredSidecar: true, retiredLegacy: true}},
		{"ledger read failed", errors.New("db down"), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			now := time.Now()
			cache, err := storage.NewLocalCacheBackend(&fakeBackend{objects: map[string][]byte{}}, t.TempDir(), 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			keys := []string{retiredLayer, retiredSidecar, retiredLegacy, retainedLayer, liveLayer, localLayer}
			for _, k := range keys {
				if err := cache.PutLocal(ctx, k, bytes.NewReader([]byte("layer "+k))); err != nil {
					t.Fatalf("PutLocal %s: %v", k, err)
				}
				if k != localLayer {
					if err := cache.UnpinLocal(k); err != nil {
						t.Fatalf("UnpinLocal %s: %v", k, err)
					}
				}
			}
			// The live and local-only layers are marked retired too: the sweep
			// must hold them back itself.
			reader := &fakeRetiredRetention{
				fakeRetention: fakeRetention{ret: testRetention(now)},
				err:           tc.err,
				retired: map[string]bool{retiredLayer: true, retiredSidecar: true, retiredLegacy: true,
					liveLayer: true, localLayer: true},
			}
			r := (&Runner{backend: cache, nodeID: "node-1", log: slog.Default()}).WithCacheRetention(reader)
			r.sweepCache(ctx, now)
			for _, k := range keys {
				_, local, err := cache.LocalPath(k)
				if err != nil {
					t.Fatalf("LocalPath %s: %v", k, err)
				}
				if local == tc.gone[k] {
					t.Errorf("%s cached = %v after the sweep, want %v", k, local, !tc.gone[k])
				}
			}
			if want := now.Add(-api.RetiredLayerCacheGrace); !reader.before.Equal(want) {
				t.Errorf("asked for layers deleted before %s, want %s", reader.before, want)
			}
			if reader.asked[liveLayer] || reader.asked[localLayer] || !reader.asked[retainedLayer] {
				t.Errorf("asked about %v", reader.asked)
			}
		})
	}
}

var _ state.RetiredLayerReader = (*fakeRetiredRetention)(nil)
