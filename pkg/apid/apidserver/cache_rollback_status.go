package apidserver

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type rollbackCachePublicationStore interface {
	GetRollbackCachePublication(context.Context, string, string) (state.ResponseCachePublication, bool, error)
}

func (s *server) rollbackCacheStatus(ctx context.Context, op api.RollbackOperation) *api.RollbackCacheStatus {
	store, ok := s.store.(rollbackCachePublicationStore)
	if !ok || op.Status != "complete" {
		return nil
	}
	p, applies, err := store.GetRollbackCachePublication(ctx, op.AppID, op.ID)
	if err != nil || !applies {
		return nil
	}
	result := &api.RollbackCacheStatus{Status: "refreshing", ReceiptID: p.ID}
	switch p.State {
	case "publishing":
		if p.RestoredFromReceiptID != "" {
			result.Status = "restoring"
		}
	case "active":
		result.Status = "refreshed"
		if p.RestoredFromReceiptID != "" {
			result.Status = "restored"
		}
	case "failed":
		result.Status = "failed"
	}
	result.FirstHitState, result.FirstFreshHitMS = s.rollbackFirstFreshHit(ctx, p, time.Now())
	return result
}

func (s *server) rollbackFirstFreshHit(ctx context.Context, p state.ResponseCachePublication, now time.Time) (string, *int64) {
	if s.promqlClient == nil || p.CutoverAt.IsZero() {
		return "unavailable", nil
	}
	until := p.CutoverAt.Add(time.Minute)
	if now.Before(until.Add(30 * time.Second)) {
		return "collecting", nil
	}
	sinceSeconds := float64(p.CutoverAt.UnixMicro()) / 1e6
	series := cacheCutoverMetricSelector("gateway_response_cache_last_fresh_hit_timestamp_seconds", p)
	// The comparison excludes hits from previous activations of the same
	// deployment. Scrape cadence bounds how precisely the first hit is seen.
	query := fmt.Sprintf("min(min_over_time((%s >= %.6f)[1m:5s]))", series, sinceSeconds)
	ctx, cancel := context.WithTimeout(ctx, 650*time.Millisecond)
	defer cancel()
	rows, err := s.promqlClient.QueryVectorStrictAt(ctx, query, until)
	if err != nil || len(rows) != 1 {
		return "unavailable", nil
	}
	value := rows[0].Value
	if math.IsNaN(value) || value < sinceSeconds || value > sinceSeconds+60 {
		return "unavailable", nil
	}
	elapsed := int64(math.Round((value - sinceSeconds) * 1000))
	return "observed", &elapsed
}

func (s *server) readRollbackCacheOutcomes(ctx context.Context) {
	store, ok := s.store.(interface {
		RollbackCacheOutcomes(context.Context) (int64, int64, int64, error)
	})
	if !ok {
		return
	}
	bounded, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	restored, refreshed, failed, err := store.RollbackCacheOutcomes(bounded)
	if err == nil {
		s.releaseMetrics.RollbackCacheOutcomes(restored, refreshed, failed)
	} else if ctx.Err() == nil {
		s.log.Warn("read rollback cache outcomes", "err", err)
	}
}
