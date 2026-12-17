package builderd

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type buildCacheEvidenceWriter interface {
	RecordBuildCacheEvidence(context.Context, state.Build, api.DeploymentBuildCache) error
}

// Only a VM that actually started knows whether the dependency cache was
// staged. Exact hits and clean rebuilds are fully described by cache_status.
func (b *Builderd) recordCacheDecision(ctx context.Context, claim state.Build, dep state.Deployment, decision api.DeploymentBuildCache, source, key string, handle BuildHandle) {
	writer, ok := b.store.(buildCacheEvidenceWriter)
	if !ok || decision.Status == api.BuildCacheBypassed {
		return
	}
	if handle.DependencyCacheKey != "" {
		decision.DependenciesRestored = new(handle.DependencyCacheRestored)
	}
	// Bound the optional comparison separately so a slow read still lets
	// the worker report the original lookup result.
	if decision.Reason == api.CacheReasonEntryMissing {
		compareCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		b.compareBuildInputs(compareCtx, dep, source, key, &decision)
		cancel()
	}
	writeCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	if err := writer.RecordBuildCacheEvidence(writeCtx, claim, decision); err != nil && !errors.Is(err, state.ErrNotFound) {
		b.log.Warn("builderd: record cache decision", "build", claim.ID, "err", err)
	}
}

// Compare only with a known older live revision of the same app and scope.
// A missing entry alone cannot distinguish an eviction from a different node.
func (b *Builderd) compareBuildInputs(ctx context.Context, dep state.Deployment, source, key string, decision *api.DeploymentBuildCache) {
	prev, err := b.store.LiveDeploymentForScope(ctx, dep.AppID, dep.Scope)
	if err != nil || prev.ID == "" || prev.ID == dep.ID || prev.AppID != dep.AppID || prev.Scope != dep.Scope ||
		prev.BuildID == "" || prev.CreatedAt.IsZero() || !prev.CreatedAt.Before(dep.CreatedAt) ||
		!validDependencyCacheKey(prev.SourceSHA256) || !validDependencyCacheKey(source) {
		return
	}
	if prev.SourceSHA256 != source {
		decision.Reason, decision.PreviousDeployment = api.CacheReasonSourceChanged, prev.ID
		return
	}
	prior, err := b.store.BuildByID(ctx, prev.BuildID)
	if err == nil && prior.ID == prev.BuildID && prior.DeploymentID == prev.ID && prior.Status == state.BuildSucceeded &&
		validDependencyCacheKey(prior.CacheKeySHA256) && validDependencyCacheKey(key) && prior.CacheKeySHA256 != key {
		decision.Reason, decision.PreviousDeployment = api.CacheReasonRecipeChanged, prev.ID
	}
}
