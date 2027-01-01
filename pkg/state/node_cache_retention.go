package state

// adr: 20261114182830

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// NodeCacheRetention is what a compute node's artifact cache must keep: the
// snapshot captures rows still reference and the runtime release bases a
// deployment or an upgrade still uses.
type NodeCacheRetention struct {
	// Captures maps the capture prefix (the memory key without its last
	// element, e.g. snap/<deployment>/captures/<capture>/v2/) of every
	// referenced capture to its strongest use.
	Captures map[string]CaptureUse
	// RuntimeReleases maps a runtime release base key to the release.
	RuntimeReleases map[string]RuntimeReleaseRetention
	// LiveLayers holds the app and sidecar layer keys of deployments with a
	// non-stale snapshot. Snapshot fan-out keeps a replica only while its
	// layers are cached too, so they are evicted with the live captures.
	LiveLayers map[string]bool
}

// CaptureUse is why a capture is kept, weakest first.
type CaptureUse int

const (
	// CaptureStale is a stale snapshot's capture: kept until imaged deletes
	// the row, but it can no longer be restored.
	CaptureStale CaptureUse = iota + 1
	// CaptureOther is a branch capture, a crash capture, an in-flight live
	// migration or a sandbox session's capture.
	CaptureOther
	// CaptureLive is a non-stale snapshot's capture.
	CaptureLive
)

func captureUse(s string) CaptureUse {
	switch s {
	case "live":
		return CaptureLive
	case "stale":
		return CaptureStale
	default:
		return CaptureOther
	}
}

// RuntimeReleaseRetention is one runtime release as the node cache sees it.
type RuntimeReleaseRetention struct {
	CreatedAt time.Time
	// Keep is true while a deployment that is not failed or cancelled is
	// bound to the release, or a runtime upgrade targets it.
	Keep bool
}

// NodeCacheRetentionReader is implemented by PgStore and MemStore. vmmd's
// snapshothipd sweep reads it to decide what its node cache may drop.
type NodeCacheRetentionReader interface {
	NodeCacheRetention(ctx context.Context) (NodeCacheRetention, error)
}

// RetiredLayerReader is implemented by PgStore and MemStore. The node cache
// sweep reads it to drop its copies of layers shared storage no longer has.
type RetiredLayerReader interface {
	// RetiredLayerArtifactKeys returns those of keys whose layer was deleted
	// from shared storage before the given time.
	RetiredLayerArtifactKeys(ctx context.Context, keys []string, before time.Time) ([]string, error)
}

var (
	_ RetiredLayerReader = (*PgStore)(nil)
	_ RetiredLayerReader = (*MemStore)(nil)
)

// RetiredLayerArtifactKeys reads the layer deletion ledger.
func (s *PgStore) RetiredLayerArtifactKeys(ctx context.Context, keys []string, before time.Time) ([]string, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	out, err := sqlc.New().ListRetiredLayerArtifactKeys(ctx, s.pool, sqlc.ListRetiredLayerArtifactKeysParams{
		Keys: keys, RetiredBefore: pgtype.Timestamptz{Time: before, Valid: true},
	})
	if err != nil {
		return nil, fmt.Errorf("state: list retired layers: %w", err)
	}
	return out, nil
}

// RetiredLayerArtifactKeys is the in-memory equivalent.
func (m *MemStore) RetiredLayerArtifactKeys(_ context.Context, keys []string, before time.Time) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, key := range keys {
		if row, ok := m.layerArtifactRetention[key]; ok && row.State == LayerArtifactDeleted && row.deletedAt.Before(before) {
			out = append(out, key)
		}
	}
	sort.Strings(out)
	return out, nil
}

// SnapshotCapturePrefix is key without its last path element: every object of
// one capture (mem, vmstate, drive, backing) shares it. Empty for keys that
// are not objects of an immutable capture (legacy mutable pairs, other
// prefixes): the prefix's memory key must be a capture key.
func SnapshotCapturePrefix(key string) string {
	i := strings.LastIndex(key, "/")
	if i < 0 {
		return ""
	}
	prefix := key[:i+1]
	if !IsSnapshotCaptureKey(prefix + "mem") {
		return ""
	}
	return prefix
}

// NodeCacheRetention reads the references from the database.
func (s *PgStore) NodeCacheRetention(ctx context.Context) (NodeCacheRetention, error) {
	q := sqlc.New()
	keys, err := q.ListReferencedSnapshotCaptureKeys(ctx, s.pool)
	if err != nil {
		return NodeCacheRetention{}, fmt.Errorf("state: list referenced snapshot captures: %w", err)
	}
	releases, err := q.ListRuntimeReleaseRetention(ctx, s.pool)
	if err != nil {
		return NodeCacheRetention{}, fmt.Errorf("state: list runtime release retention: %w", err)
	}
	layers, err := q.ListLiveSnapshotLayerKeys(ctx, s.pool)
	if err != nil {
		return NodeCacheRetention{}, fmt.Errorf("state: list live snapshot layers: %w", err)
	}
	out := NodeCacheRetention{Captures: map[string]CaptureUse{}, RuntimeReleases: map[string]RuntimeReleaseRetention{}, LiveLayers: map[string]bool{}}
	for _, k := range keys {
		out.addCapture(k.Key, captureUse(k.Use))
	}
	for _, k := range layers {
		out.LiveLayers[k] = true
	}
	for _, r := range releases {
		key := RuntimeRelease{ID: r.ID, Runtime: r.Runtime, Architecture: r.Architecture}.BaseKey()
		out.RuntimeReleases[key] = RuntimeReleaseRetention{CreatedAt: r.CreatedAt.Time, Keep: r.Keep}
	}
	return out, nil
}

// NodeCacheRetention is the in-memory equivalent: snapshots from the
// snapshot list, and every runtime release bound to an artifact kept.
func (m *MemStore) NodeCacheRetention(_ context.Context) (NodeCacheRetention, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := NodeCacheRetention{Captures: map[string]CaptureUse{}, RuntimeReleases: map[string]RuntimeReleaseRetention{}, LiveLayers: map[string]bool{}}
	for _, s := range m.snapshots {
		use := CaptureLive
		if s.Stale {
			use = CaptureStale
		}
		out.addCapture(s.StorageKey, use)
		if s.Stale {
			continue
		}
		if d, ok := m.deployments[s.DeploymentID]; ok {
			key := d.RootfsKey
			if key == "" {
				key = "layers/" + d.ID + ".ext4"
			}
			out.LiveLayers[key] = true
		}
		for _, l := range m.deploymentSidecarLayers {
			if l.DeploymentID == s.DeploymentID && l.StorageKey != "" {
				out.LiveLayers[l.StorageKey] = true
			}
		}
	}
	bound := map[string]bool{}
	for _, id := range m.runtimeArtifactBindings {
		bound[id] = true
	}
	for _, r := range m.runtimeReleases {
		out.RuntimeReleases[r.BaseKey()] = RuntimeReleaseRetention{CreatedAt: r.CreatedAt, Keep: bound[r.ID]}
	}
	return out, nil
}

func (r *NodeCacheRetention) addCapture(key string, use CaptureUse) {
	prefix := SnapshotCapturePrefix(key)
	if prefix == "" {
		return
	}
	if use > r.Captures[prefix] {
		r.Captures[prefix] = use
	}
}
