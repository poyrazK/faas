package savedinsightnotify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

// RunRetentionFollowUpCloseouts freezes completed follow-ups on their own schedule.
func (r *Runner) RunRetentionFollowUpCloseouts(ctx context.Context) {
	ticker := time.NewTicker(Interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := r.RunRetentionFollowUpCloseoutsOnce(ctx); err != nil && ctx.Err() == nil {
			r.log().Warn("retention follow-up closeout: tick failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (r *Runner) RunRetentionFollowUpCloseoutsOnce(ctx context.Context) error {
	store, ok := r.Store.(state.RetentionFollowUpCloseoutStore)
	if !ok {
		return nil
	}
	now := r.now().UTC().Truncate(time.Microsecond)
	lease := now.Add(api.SavedInsightRunBatch*api.SavedInsightItemBudget + Interval)
	claims, err := store.ClaimRetentionFollowUpCloseouts(ctx, now, lease, api.SavedInsightRunBatch)
	if err != nil {
		return fmt.Errorf("claim retention follow-ups: %w", err)
	}
	for _, claim := range claims {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := r.closeRetentionFollowUp(ctx, store, claim); err != nil {
			r.log().Warn("retention follow-up closeout: evaluate", "cohort", claim.Cohort.ID, "err", err)
		}
	}
	return nil
}

func (r *Runner) closeRetentionFollowUp(ctx context.Context, store state.RetentionFollowUpCloseoutStore, claim state.RetentionFollowUpCloseoutClaim) error {
	now := r.now().UTC().Truncate(time.Microsecond)
	deferUntil := func(delay time.Duration) error {
		return store.DeferRetentionFollowUpCloseout(ctx, claim, r.now().UTC().Add(delay))
	}
	if !now.Add(api.AnalyticsQueryTimeout).Before(claim.LeaseUntil) {
		return deferUntil(Interval)
	}
	if r.Released != nil && !r.Released(ctx, state.SavedInsight{AccountID: claim.AccountID, EnvironmentID: claim.Cohort.EnvironmentID,
		ProjectID: claim.ProjectID, EnvironmentSlug: claim.EnvironmentSlug, Plan: claim.Plan}) {
		return deferUntil(api.SavedInsightNotReleasedRetry)
	}
	var source api.InsightSavedAccountCohortSource
	if err := json.Unmarshal(claim.Cohort.Source, &source); err != nil {
		return errors.Join(err, deferUntil(api.SavedInsightNotReleasedRetry))
	}
	if source.RetentionFollowUp == nil {
		return errors.Join(fmt.Errorf("missing saved retention follow-up source"), deferUntil(api.SavedInsightNotReleasedRetry))
	}
	queryCtx, cancel := context.WithTimeout(ctx, api.AnalyticsQueryTimeout)
	defer cancel()
	result, err := insights.MeasureRetentionFollowUp(queryCtx, store, claim.AccountID, claim.Cohort,
		*source.RetentionFollowUp, api.Plan(claim.Plan).AnalyticsRetentionDays(), now)
	if err != nil {
		return errors.Join(err, deferUntil(Interval))
	}
	if now.Before(result.Until) {
		return store.DeferRetentionFollowUpCloseout(ctx, claim, result.Until)
	}
	result.TargetVerdict = result.AssessTarget()
	_, err = store.CompleteRetentionFollowUpCloseout(ctx, claim, r.now().UTC().Truncate(time.Microsecond), result)
	if err != nil {
		return errors.Join(err, deferUntil(Interval))
	}
	return nil
}
