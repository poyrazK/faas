package gateway

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

type cacheStageKey struct{ app, id string }

type stagedCacheResponses struct {
	entries   map[CacheKey]*cacheEntry
	expiresAt time.Time
	bytes     int
}

type cacheStageLoader func(context.Context, string, string, string, int64) ([]byte, error)

func (h *Handler) WithCacheStageLoader(load cacheStageLoader) {
	h.cacheStageLoader = load
}

// StageCachePublication holds the complete group outside the ordinary LRU.
// A successfully staged group keeps its space until expiry or invalidation.
func (c *ResponseCache) StageCachePublication(stage state.CacheStage) error {
	return c.storeCacheStage(stage, nil)
}

func (c *ResponseCache) storeCacheStage(stage state.CacheStage, generation *uint64) error {
	if c == nil || stage.ID == "" || stage.AppID == "" || stage.DeploymentID == "" ||
		len(stage.Payload) > state.CachePublicationBatchMaxPayloadBytes {
		return errors.New("invalid cache stage")
	}
	entries, _, recovery, err := decodeCachePublication(stage.AppID, stage.Payload)
	if err != nil || recovery {
		return errors.New("invalid staged publication")
	}
	out := stagedCacheResponses{entries: make(map[CacheKey]*cacheEntry, len(entries)), expiresAt: stage.ExpiresAt}
	for _, entry := range entries {
		if entry.productionHost == "" || entry.key.DeploymentID != stage.DeploymentID {
			return errors.New("staged response has a different production identity")
		}
		if out.expiresAt.IsZero() || entry.freshUntil.Before(out.expiresAt) {
			out.expiresAt = entry.freshUntil
		}
		out.entries[entry.key] = entry
		out.bytes += responseCacheEntryBytes(entry)
	}

	c.fillMu.Lock()
	defer c.fillMu.Unlock()
	now := c.now()
	if generation != nil && *generation != c.generation || !out.expiresAt.After(now) {
		return errors.New("staged response expired or changed while loading")
	}
	c.sweepCacheStagesLocked(now)
	key := cacheStageKey{app: stage.AppID, id: stage.ID}
	if _, ok := c.stages[key]; ok {
		return nil
	}
	// Reserve at most one additional app share per gateway, independent
	// of normal LRU traffic. Reject new groups before displacing any ack.
	if c.stageBytes+out.bytes > c.appShareBytes() {
		return errors.New("cache stage exceeds available space")
	}
	if c.stages == nil {
		c.stages = make(map[cacheStageKey]stagedCacheResponses)
	}
	c.stages[key] = out
	c.stageBytes += out.bytes
	return nil
}

func (c *ResponseCache) SweepCacheStages() {
	if c == nil {
		return
	}
	c.fillMu.Lock()
	defer c.fillMu.Unlock()
	c.sweepCacheStagesLocked(c.now())
}

func (c *ResponseCache) sweepCacheStagesLocked(now time.Time) {
	for key, stage := range c.stages {
		if !now.Before(stage.expiresAt) {
			delete(c.stages, key)
			c.stageBytes -= stage.bytes
		}
	}
}

func (c *ResponseCache) dropCacheStagesLocked(app string) {
	for key, stage := range c.stages {
		if key.app == app {
			delete(c.stages, key)
			c.stageBytes -= stage.bytes
		}
	}
}

func (c *ResponseCache) stagedCacheEntry(key CacheKey, host, stageID string, revision int64) (*cacheEntry, uint64, bool) {
	c.fillMu.RLock()
	defer c.fillMu.RUnlock()
	if publication, ok := c.publications[key]; ok && publication.revision > revision {
		return nil, c.generation, true
	}
	stage := c.stages[cacheStageKey{app: key.AppID, id: stageID}]
	if c.now().Before(stage.expiresAt) {
		if entry := stage.entries[key]; entry != nil && entry.productionHost == host {
			return entry, c.generation, true
		}
		// The full group is resident but this request has different cache
		// dimensions. Do not fetch the same group just to miss again.
		return nil, c.generation, true
	}
	return nil, c.generation, false
}

func (h *Handler) lookupCacheWithStage(ctx context.Context, key CacheKey, productionHost string) (string, *cacheEntry, cacheWakeReason) {
	cache := h.responseCache
	routing, _ := publicRoutingSnapshot(ctx)
	if productionHost == "" || routing.CacheStageID == "" || routing.CacheStageRevision <= 0 {
		return cache.getWithWakeReason(key, productionHost)
	}
	staged, generation, known := cache.stagedCacheEntry(key, productionHost, routing.CacheStageID, routing.CacheStageRevision)
	if staged != nil {
		return "fresh", staged, cacheWakeUnknown
	}
	if known || h.cacheStageLoader == nil {
		outcome, entry, reason := cache.getWithWakeReason(key, productionHost)
		if entry == nil && !known && reason != cacheWakeStoreUnavailable {
			reason = cacheWakeUnknown
		}
		return outcome, entry, reason
	}
	// A newly entered or restarted gateway can recover a committed group
	// without waking the origin. Share the bounded read across requests.
	wait, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	result := h.cacheStageLoad.DoChan(key.AppID+"|"+routing.CacheStageID, func() (any, error) {
		load, stop := context.WithTimeout(context.WithoutCancel(ctx), 150*time.Millisecond)
		defer stop()
		payload, err := h.cacheStageLoader(load, key.AppID, key.DeploymentID, routing.CacheStageID, routing.CacheStageRevision)
		if err != nil || len(payload) == 0 {
			return nil, err
		}
		stage := state.CacheStage{ID: routing.CacheStageID, AppID: key.AppID, DeploymentID: key.DeploymentID, Payload: payload}
		return nil, cache.storeCacheStage(stage, &generation)
	})
	select {
	case <-wait.Done():
	case <-result:
		var stagedEntry *cacheEntry
		stagedEntry, _, known = cache.stagedCacheEntry(key, productionHost, routing.CacheStageID, routing.CacheStageRevision)
		if stagedEntry != nil {
			return "fresh", stagedEntry, cacheWakeUnknown
		}
	}
	outcome, entry, finalReason := cache.getWithWakeReason(key, productionHost)
	if entry == nil && !known && finalReason != cacheWakeStoreUnavailable {
		// A committed stage could have supplied a copy. Its contents were
		// still unknown when this request fell through to the app.
		finalReason = cacheWakeUnknown
	}
	return outcome, entry, finalReason
}
