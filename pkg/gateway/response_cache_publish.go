package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type responseCachePublicationKey struct {
	revision       int64
	expiresAt      time.Time
	productionHost string
	preparedUntil  time.Time
}

// cachePublicationKey is called with fillMu held. A versioned key prevents a
// lagging gateway's old origin fill from overwriting the published response
// in the shared cache, including after a local eviction.
func (c *ResponseCache) cachePublicationKey(key CacheKey) CacheKey {
	return c.cachePublicationReadKey(key, "")
}

func (c *ResponseCache) cachePublicationReadKey(key CacheKey, productionHost string) CacheKey {
	if publication, ok := c.publications[key]; ok && c.now().Before(publication.expiresAt) &&
		(publication.productionHost == "" || publication.productionHost == productionHost && c.now().Before(publication.preparedUntil)) {
		key.PublicationRevision = publication.revision
	}
	return key
}

func preparedCacheProductionRequest(ctx context.Context, app App, deployment string) bool {
	routing, ok := publicRoutingSnapshot(ctx)
	if !ok || deployment == "" || routing.AppID != app.ID || routing.SelectedDeploymentID != deployment ||
		app.IsPreview || app.PinnedDeploymentID != "" || !state.IsProductionRoutingScope(routing.Scope) ||
		routing.ReleaseRequested != "" || routing.RevisionID != "" || routing.HostDeploymentID != "" {
		return false
	}
	if routing.SelectionReason == "release" {
		return routing.ReleaseExclusive
	}
	var full bool
	for _, weight := range routing.Weights {
		if weight.TrafficPercent <= 0 {
			continue
		}
		if full || weight.ID != deployment || weight.TrafficPercent != 100 {
			return false
		}
		full = true
	}
	return full
}

func decodeCachePublication(appID string, payload []byte) ([]*cacheEntry, bool, bool, error) {
	var batch state.CachePublicationBatch
	if json.Unmarshal(payload, &batch) != nil {
		return nil, false, false, errors.New("invalid cache publication")
	}
	group := batch.Members != nil
	if !group {
		batch.Members = []state.CachePublicationBatchMember{{Response: payload}}
	}
	if len(batch.Members) == 0 || len(batch.Members) > api.CacheRefreshMaxRoutes {
		return nil, false, false, errors.New("invalid cache publication size")
	}

	entries := make([]*cacheEntry, 0, len(batch.Members))
	keys := make(map[CacheKey]bool, len(batch.Members))
	for _, member := range batch.Members {
		var record redisResponseCacheRecord
		if json.Unmarshal(member.Response, &record) != nil || !record.validVersion() ||
			record.Key.AppID != appID || record.Key.RuleID == "" || record.Key.PublicationRevision != 0 ||
			record.Key.Method != http.MethodGet || record.StatusCode != http.StatusOK || record.RuleAction == nil ||
			responseForbidsSharedCaching(http.Header(record.Header)) || keys[record.Key] ||
			group && record.Key.NormalizedPath != member.Path ||
			record.Key.DeploymentID != "" && record.Key.DeploymentID != record.ServedDeploymentID {
			return nil, false, false, errors.New("invalid cache publication member")
		}
		if len(entries) > 0 && (entries[0].productionHost != record.ProductionHost ||
			record.ProductionHost != "" && (entries[0].key.DeploymentID != record.Key.DeploymentID || !entries[0].freshUntil.Equal(record.FreshUntil))) {
			return nil, false, false, errors.New("inconsistent prepared cache publication")
		}
		keys[record.Key] = true
		entries = append(entries, record.cacheEntry())
	}

	return entries, group, batch.Recovery, nil
}

func (c *ResponseCache) ApplyPublication(appID string, revision int64, payload []byte) error {
	if c == nil || revision <= 0 {
		return errors.New("invalid cache publication")
	}
	entries, group, recovery, err := decodeCachePublication(appID, payload)
	if err != nil {
		return err
	}

	c.publicationMu.Lock()
	defer c.publicationMu.Unlock()

	atomicGroup := group && !recovery
	staged, generation, err := c.planPublication(entries, revision, atomicGroup)
	if err != nil || len(staged) == 0 {
		return err
	}
	// These revision keys remain invisible while the shared writes run.
	if c.shared != nil {
		for _, entry := range staged {
			if err := c.shared.Put(entry); err != nil {
				return err
			}
		}
	}

	c.fillMu.Lock()
	defer c.fillMu.Unlock()
	if c.generation != generation {
		return errors.New("cache invalidated while staging publication")
	}
	if atomicGroup {
		now := c.now()
		for _, entry := range staged {
			if !entry.freshUntil.After(now) {
				return errors.New("group freshness expired before activation")
			}
		}
	}
	if c.publications == nil {
		c.publications = make(map[CacheKey]responseCachePublicationKey)
	}
	c.generation++
	maxOldLifetime := time.Duration(api.ResponseCacheMaxAgeMaxSeconds+api.ResponseCacheStaleIfErrorMaxSeconds) * time.Second
	for _, entry := range staged {
		// The combined size was checked before any local insertion. LRU
		// eviction retains these new entries while reclaiming older space.
		c.putLocal(entry)
		key := entry.key
		key.PublicationRevision = 0
		c.publications[key] = responseCachePublicationKey{revision: revision, expiresAt: entry.staleUntil.Add(maxOldLifetime), productionHost: entry.productionHost, preparedUntil: entry.freshUntil}
	}
	return nil
}

func (c *ResponseCache) planPublication(entries []*cacheEntry, revision int64, atomicGroup bool) ([]*cacheEntry, uint64, error) {
	c.fillMu.Lock()
	defer c.fillMu.Unlock()
	now := c.now()
	additions, bytes := 0, 0
	staged := entries[:0]
	for _, entry := range entries {
		if atomicGroup && !entry.freshUntil.After(now) {
			return nil, 0, errors.New("group freshness expired before activation")
		}
		if !entry.staleUntil.After(now) {
			continue
		}
		if existing, ok := c.publications[entry.key]; ok {
			if atomicGroup && existing.revision > revision {
				return nil, 0, nil
			}
			if existing.revision >= revision {
				continue
			}
		} else {
			additions++
		}
		entry.key.PublicationRevision = revision
		entry.encodedKey = entry.key.String()
		bytes += responseCacheEntryBytes(entry)
		staged = append(staged, entry)
	}
	if len(staged) == 0 {
		return nil, 0, nil
	}
	if len(c.publications)+additions > api.RouteMetricsMaxRoutesPerGateway {
		for key, value := range c.publications {
			if !value.expiresAt.After(now) {
				delete(c.publications, key)
			}
		}
		additions = 0
		for _, entry := range staged {
			key := entry.key
			key.PublicationRevision = 0
			if _, exists := c.publications[key]; !exists {
				additions++
			}
		}
		if len(c.publications)+additions > api.RouteMetricsMaxRoutesPerGateway {
			return nil, 0, errors.New("cache publication key budget exhausted")
		}
	}
	if bytes > c.appShareBytes() {
		return nil, 0, errors.New("cache publication exceeds cache capacity")
	}
	return staged, c.generation, nil
}

func (b *PGBackend) ApplyResponseCachePublication(appID string, revision int64, payload []byte) error {
	if err := b.responseCache.ApplyPublication(appID, revision, payload); err != nil {
		return err
	}
	b.refreshResponseCacheMetrics()
	return nil
}
