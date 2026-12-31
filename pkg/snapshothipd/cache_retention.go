package snapshothipd

// adr: 20261114182830
//
// Node cache retention. imaged deletes a snapshot's row and its shared-storage
// objects, but every compute node that cached the capture kept its copy until
// the cache budget pushed it out: 171 memory files (10 GB of their own blocks)
// on one production node, all of deleted snapshots. Runtime release bases were
// never pushed out at all, because reads keep them young (67 cached, 35 bound
// to live deployments). Now that the budget comes from the disk, the budget
// rarely evicts, so the node removes what nothing needs on purpose, and tells
// the cache what to evict first and last when the disk does fill.

import (
	"context"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
)

const runtimeReleaseKeyPrefix = "base/releases/runner-"

// WithCacheRetention lets the runner sweep the node cache every
// api.NodeCacheSweepInterval with what reader says rows still reference, and
// order eviction by it. nil leaves the cache to plain oldest-first eviction.
func (r *Runner) WithCacheRetention(reader state.NodeCacheRetentionReader) *Runner {
	r.retention = reader
	if owned, ok := reader.(state.NodeOwnedSnapshotStore); ok {
		r.owned = owned
	}
	if retired, ok := reader.(state.RetiredLayerReader); ok {
		r.retired = retired
	}
	return r
}

// cacheRetentionDecision classifies cache keys against one read of the
// references.
type cacheRetentionDecision struct {
	ret state.NodeCacheRetention
	// owned is what this node owns (ADR-20261118160000); empty when unread.
	owned state.NodeOwnedSnapshots
	now   time.Time
}

// tier is the eviction tier of key: the live snapshots of apps this node owns
// last of all, then other live snapshots, a stale snapshot's capture and an
// unused runtime release first. A capture no row references yet stays in the
// normal tier: it may have been cached after the references were read, and
// the sweep removes it once it is old enough.
func (d cacheRetentionDecision) tier(key string) int {
	if prefix := state.SnapshotCapturePrefix(key); prefix != "" {
		switch d.ret.Captures[prefix] {
		case state.CaptureLive:
			if d.owned.Captures[prefix] {
				return storage.EvictOwned
			}
			return storage.EvictLast
		case state.CaptureStale:
			return storage.EvictFirst
		default:
			return storage.EvictNormal
		}
	}
	if d.ret.LiveLayers[key] {
		// Fan-out retires a replica whose layer is gone, so a live
		// snapshot's layer is evicted with its capture, last.
		if d.owned.Layers[key] {
			return storage.EvictOwned
		}
		return storage.EvictLast
	}
	if d.releaseUnused(key) {
		return storage.EvictFirst
	}
	return storage.EvictNormal
}

// releaseUnused reports whether key is a runtime release base that no
// deployment or upgrade uses and that is past its grace.
func (d cacheRetentionDecision) releaseUnused(key string) bool {
	rel, known := d.ret.RuntimeReleases[key]
	return known && !rel.Keep && d.now.Sub(rel.CreatedAt) > api.RuntimeReleaseCacheGrace
}

// removable reports whether the sweep deletes e from this node's cache: a
// capture no row references, cached longer than the orphan grace; a runtime
// release base nothing uses; or a runtime release base the database does not
// know, unread for the release grace.
func (d cacheRetentionDecision) removable(e storage.CachedEntry) bool {
	if prefix := state.SnapshotCapturePrefix(e.Key); prefix != "" {
		_, referenced := d.ret.Captures[prefix]
		return !referenced && d.now.Sub(e.ModTime) > api.SnapshotCacheOrphanGrace
	}
	if !strings.HasPrefix(e.Key, runtimeReleaseKeyPrefix) {
		return false
	}
	if _, known := d.ret.RuntimeReleases[e.Key]; known {
		return d.releaseUnused(e.Key)
	}
	return d.now.Sub(e.ModTime) > api.RuntimeReleaseCacheGrace
}

// runCacheRetention sweeps once a minute after start, then every
// api.NodeCacheSweepInterval, until ctx ends.
func (r *Runner) runCacheRetention(ctx context.Context) {
	if r.retention == nil {
		return
	}
	t := time.NewTimer(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		r.sweepCache(ctx, time.Now())
		t.Reset(api.NodeCacheSweepInterval)
	}
}

// retentionCaches returns the distinct caches that hold snapshots and
// runtime release bases.
func (r *Runner) retentionCaches() []*storage.LocalCacheBackend {
	var out []*storage.LocalCacheBackend
	for _, probe := range []string{"snap/retention", runtimeReleaseKeyPrefix + "retention"} {
		cache, _, err := storage.CacheBackendForKey(r.backend, probe)
		if err != nil || cache == nil {
			continue
		}
		seen := false
		for _, c := range out {
			seen = seen || c == cache
		}
		if !seen {
			out = append(out, cache)
		}
	}
	return out
}

// sweepCache reads the references once, orders eviction by them and removes
// what nothing needs. A failed read changes nothing.
func (r *Runner) sweepCache(ctx context.Context, now time.Time) {
	ret, err := r.retention.NodeCacheRetention(ctx)
	if err != nil {
		r.log.Warn("snapshothipd: node cache retention read failed; nothing removed", "node_id", r.nodeID, "err", err)
		return
	}
	d := cacheRetentionDecision{ret: ret, owned: r.readOwned(ctx), now: now}
	defer r.requeueOwned(ctx)
	for _, cache := range r.retentionCaches() {
		cache.SetEvictionTier(d.tier)
		entries, err := cache.LocalEntries()
		if err != nil {
			r.log.Warn("snapshothipd: node cache list failed", "node_id", r.nodeID, "err", err)
			continue
		}
		retired := r.readRetiredLayers(ctx, cache, entries, ret.LiveLayers, now)
		var captures, releases, layers int
		var bytes int64
		for _, e := range entries {
			if ctx.Err() != nil {
				return
			}
			if !retired[e.Key] && !d.removable(e) {
				continue
			}
			if err := cache.EvictLocal(e.Key); err != nil {
				r.log.Warn("snapshothipd: node cache removal failed", "node_id", r.nodeID, "key", e.Key, "err", err)
				continue
			}
			bytes += e.AllocatedBytes
			switch {
			case retired[e.Key]:
				layers++
			case strings.HasPrefix(e.Key, "snap/"):
				captures++
			default:
				releases++
			}
		}
		if captures+releases+layers > 0 {
			r.log.Info("snapshothipd: node cache swept", "node_id", r.nodeID,
				"snapshot_objects", captures, "runtime_release_bases", releases, "retired_layers", layers, "bytes", bytes)
		}
		// The other daemons sharing this cache leave live captures and layers
		// to the eviction owner, so the owner holds the budget and the
		// free-space floor here as well as on its own writes.
		if err := cache.EnforceBudget(); err != nil {
			r.log.Warn("snapshothipd: node cache budget enforcement failed", "node_id", r.nodeID, "err", err)
		}
	}
}

// readRetiredLayers returns the cached app layers that were deleted from
// shared storage more than api.RetiredLayerCacheGrace ago. Their keys can
// never be used again, so the copy is only dead weight. A layer of a live
// snapshot or one the parent has not been given yet is never returned, and a
// failed read returns none.
func (r *Runner) readRetiredLayers(ctx context.Context, cache *storage.LocalCacheBackend, entries []storage.CachedEntry, live map[string]bool, now time.Time) map[string]bool {
	if r.retired == nil {
		return nil
	}
	var keys []string
	for _, e := range entries {
		if (strings.HasPrefix(e.Key, "apps/") || strings.HasPrefix(e.Key, "layers/")) && !live[e.Key] && !cache.LocalOnly(e.Key) {
			keys = append(keys, e.Key)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	found, err := r.retired.RetiredLayerArtifactKeys(ctx, keys, now.Add(-api.RetiredLayerCacheGrace))
	if err != nil {
		r.log.Warn("snapshothipd: retired layer read failed; no layer removed", "node_id", r.nodeID, "err", err)
		return nil
	}
	out := make(map[string]bool, len(found))
	for _, key := range found {
		out[key] = true
	}
	return out
}

// readOwned reads the live snapshots of the apps this node owns. A failed
// read keeps them in the shared live tier for this sweep.
func (r *Runner) readOwned(ctx context.Context) state.NodeOwnedSnapshots {
	if r.owned == nil || r.nodeID == "" {
		return state.NodeOwnedSnapshots{}
	}
	owned, err := r.owned.NodeOwnedSnapshots(ctx, r.nodeID)
	if err != nil {
		r.log.Warn("snapshothipd: owned snapshot read failed; they share the live eviction tier this sweep", "node_id", r.nodeID, "err", err)
		return state.NodeOwnedSnapshots{}
	}
	return owned
}

// requeueOwned queues a fetch of each live snapshot of an app this node owns
// that it does not hold: one fan-out never sent here, one its cache evicted
// (at most once per api.OwnedSnapshotRefetchAfter), or one of an app that has
// just moved to this node (ADR-20261118160000). The next wake of an app this
// node owns then restores from local disk.
func (r *Runner) requeueOwned(ctx context.Context) {
	if r.owned == nil || r.nodeID == "" || ctx.Err() != nil {
		return
	}
	n, err := r.owned.RequeueOwnedSnapshotReplicas(ctx, r.nodeID, api.OwnedSnapshotRefetchAfter)
	if err != nil {
		r.log.Warn("snapshothipd: owned snapshot requeue failed", "node_id", r.nodeID, "err", err)
		return
	}
	if n > 0 {
		r.log.Info("snapshothipd: queued owned snapshots this node does not hold", "node_id", r.nodeID, "count", n)
	}
}
