package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
)

type cachePublicationWorkerStore interface {
	QueueCacheDeployPublication(context.Context) error
	CacheDeployPublicationCurrent(context.Context, state.ResponseCachePublication) (bool, error)
	ClaimResponseCachePublication(context.Context) (state.ResponseCachePublication, error)
	GetEdgeRuleByID(context.Context, string) (state.EdgeRule, error)
	SetResponseCachePublicationOutcome(context.Context, state.ResponseCachePublication, string, string, bool) error
	CompleteResponseCachePublication(context.Context, state.ResponseCachePublication, []byte, time.Time, time.Time, bool) error
	PruneResponseCachePublications(context.Context) error
	CachePublicationFleetReady(context.Context) (bool, error)
	CachePublicationGroupFleetReady(context.Context) (bool, error)
}

type cachePublicationPreparer interface {
	PrepareCachePublication(context.Context, state.ResponseCachePublication) gateway.CachePublicationCandidate
}

func workCachePublication(ctx context.Context, store cachePublicationWorkerStore, handler cachePublicationPreparer) error {
	ready, err := store.CachePublicationFleetReady(ctx)
	if err != nil || !ready {
		return err
	}
	p, err := store.ClaimResponseCachePublication(ctx)
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if p.TargetDeploymentID != "" {
		current, err := store.CacheDeployPublicationCurrent(ctx, p)
		if err != nil {
			return err
		}
		if !current {
			return store.SetResponseCachePublicationOutcome(ctx, p, "failed", "deployment_superseded", false)
		}
	}
	if len(p.AdditionalRoutes) > 0 {
		ready, err := store.CachePublicationGroupFleetReady(ctx)
		if err != nil {
			return err
		}
		if !ready {
			return store.SetResponseCachePublicationOutcome(ctx, p, "failed", "gateway_unavailable", false)
		}
	}
	for _, route := range p.Routes() {
		rule, err := store.GetEdgeRuleByID(ctx, route.RuleID)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			return err
		}
		if err != nil || rule.AppID != p.AppID || !rule.UpdatedAt.Equal(route.RuleUpdatedAt) || !rule.Enabled || rule.EdgeRuleExpired(time.Now()) {
			p.FailedPath = route.Path
			return store.SetResponseCachePublicationOutcome(ctx, p, "failed", "policy_changed", false)
		}
	}

	attemptCtx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	candidate := handler.PrepareCachePublication(attemptCtx, p)
	switch {
	case candidate.Waiting:
		return store.SetResponseCachePublicationOutcome(ctx, p, "waiting_for_app", "", false)
	case candidate.Reason != "":
		p.FailedPath, p.ObservedReleaseID = candidate.FailedPath, candidate.ObservedReleaseID
		return store.SetResponseCachePublicationOutcome(ctx, p, "failed", candidate.Reason, candidate.WokeApp)
	}
	err = store.CompleteResponseCachePublication(ctx, p, candidate.Payload, candidate.FreshUntil, candidate.RetainUntil, candidate.WokeApp)
	if errors.Is(err, state.ErrDeploymentSuperseded) {
		return store.SetResponseCachePublicationOutcome(ctx, p, "failed", "deployment_superseded", candidate.WokeApp)
	}
	if errors.Is(err, state.ErrConflict) {
		return store.SetResponseCachePublicationOutcome(ctx, p, "failed", "policy_changed", candidate.WokeApp)
	}
	return err
}

func watchCachePublications(ctx context.Context, store cachePublicationWorkerStore, handler cachePublicationPreparer, log *slog.Logger) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	pruned := time.Time{}
	lastDeployCheck := time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if time.Since(lastDeployCheck) >= 5*time.Second {
			admit, cancel := context.WithTimeout(ctx, 3*time.Second)
			err := store.QueueCacheDeployPublication(admit)
			cancel()
			if err != nil && ctx.Err() == nil {
				log.Warn("gateway: queue production deployment cache refresh", "err", err)
			}
			lastDeployCheck = time.Now()
		}
		work, cancel := context.WithTimeout(ctx, 50*time.Second)
		err := workCachePublication(work, store, handler)
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Warn("gateway: process response cache publication", "err", err)
		}
		if time.Since(pruned) > time.Minute {
			prune, cancel := context.WithTimeout(ctx, 3*time.Second)
			err := store.PruneResponseCachePublications(prune)
			cancel()
			if err != nil && ctx.Err() == nil {
				log.Warn("gateway: prune response cache publications", "err", err)
			}
			pruned = time.Now()
		}
	}
}

type cachePublicationReplayStore interface {
	ListPendingCachePublications(context.Context, string, int64, int64) ([]state.CachePublicationReplay, error)
	AcknowledgeCachePublication(context.Context, string, int64) error
	ReportCachePublicationReplaySupport(context.Context, string) error
}

type cachePublicationApplier interface {
	ApplyResponseCachePublication(string, int64, []byte) error
}

// Scan only through the purge cursor. Unacknowledged publications are retried
// after the scan wraps, so a bad entry cannot monopolize the page.
func replayCachePublications(ctx context.Context, store cachePublicationReplayStore, applier cachePublicationApplier, node string, cursor *int64, through int64) error {
	if through <= 0 {
		return nil
	}
	if *cursor >= through {
		*cursor = 0
	}
	rows, err := store.ListPendingCachePublications(ctx, node, *cursor, through)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		*cursor = 0
		return nil
	}
	var failures error
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return errors.Join(failures, err)
		}
		*cursor = row.Revision
		if row.Err != nil {
			failures = errors.Join(failures, fmt.Errorf("read response cache publication %d: %w", row.Revision, row.Err))
			continue
		}
		if len(row.Payload) == 0 {
			continue
		}
		if applier == nil {
			return fmt.Errorf("gateway cannot apply response cache publication %d", row.Revision)
		}
		if err := applier.ApplyResponseCachePublication(row.AppID, row.Revision, row.Payload); err != nil {
			failures = errors.Join(failures, fmt.Errorf("apply response cache publication %d: %w", row.Revision, err))
			continue
		}
		if err := store.AcknowledgeCachePublication(ctx, node, row.Revision); err != nil {
			failures = errors.Join(failures, fmt.Errorf("acknowledge response cache publication %d: %w", row.Revision, err))
		}
	}
	return failures
}
