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

type releaseRetentionWorkerStore interface {
	scheduledRecoveryValidationStore
	state.ReleaseRetentionCaptureStore
}

func (r *Runner) runReleaseRetentionCaptures(ctx context.Context) error {
	store, ok := r.Store.(releaseRetentionWorkerStore)
	if !ok {
		return nil
	}
	now := r.now().UTC().Truncate(time.Microsecond)
	lease := now.Add(releaseMonitorBatch*api.SavedInsightItemBudget + Interval)
	claims, err := store.ClaimReleaseRetentionCaptures(ctx, now, lease, releaseMonitorBatch)
	if err != nil {
		return fmt.Errorf("claim fix retention captures: %w", err)
	}
	for _, claim := range claims {
		if err := r.captureReleaseRetention(ctx, store, claim); err != nil && ctx.Err() == nil {
			r.log().Warn("fix retention capture: evaluate", "cohort", claim.Cohort.ID, "err", err)
		}
	}
	return nil
}

func (r *Runner) captureReleaseRetention(ctx context.Context, store releaseRetentionWorkerStore, claim state.ReleaseRetentionCaptureClaim) error {
	now := r.now().UTC().Truncate(time.Microsecond)
	readyAt := claim.Capture.ReadyAt
	finish := func(raw json.RawMessage, reason string) error {
		return store.FinishReleaseRetentionCapture(ctx, claim, r.now().UTC().Truncate(time.Microsecond), raw, reason)
	}
	deferUntil := func(next, ready time.Time) error {
		return store.DeferReleaseRetentionCapture(ctx, claim, r.now().UTC().Truncate(time.Microsecond), next, ready)
	}
	if !now.Add(api.AnalyticsQueryTimeout).Before(claim.LeaseUntil) {
		return deferUntil(now.Add(Interval), readyAt)
	}
	request := insights.ReleaseRecoveryValidationRetentionRequest{
		ActivationID: claim.FixID, SegmentIndex: claim.Capture.Segment, FollowUpDays: claim.Capture.Days,
	}
	recovery, _, found, err := insights.ReadReleaseRecovery(claim.Cohort, claim.ReviewID)
	if err != nil || !found {
		return errors.Join(err, finish(nil, "The saved recovery settings are unavailable."))
	}
	if _, saved := recovery.RetentionSnapshot(request); saved {
		return finish(nil, "")
	}
	deadline := readyAt.Add(validationRetryWindow)
	retry := func(cause error, delay time.Duration, reason string) error {
		if !now.Before(deadline) {
			return errors.Join(cause, finish(nil, reason))
		}
		next := now.Add(delay)
		if next.After(deadline) {
			next = deadline
		}
		return errors.Join(cause, deferUntil(next, readyAt))
	}
	if r.Released != nil && !r.Released(ctx, state.SavedInsight{
		AccountID: claim.AccountID, EnvironmentID: claim.Cohort.EnvironmentID,
		ProjectID: claim.ProjectID, EnvironmentSlug: claim.EnvironmentSlug,
	}) {
		return retry(nil, api.SavedInsightNotReleasedRetry, "Product analytics was unavailable during the capture window.")
	}
	queryCtx, cancel := context.WithTimeout(ctx, api.AnalyticsQueryTimeout)
	defer cancel()
	review, err := store.GetFunnelReleaseReview(queryCtx, claim.Cohort.EnvironmentID, claim.ReviewID)
	const failed = "The comparison could not finish during the capture retry window."
	if errors.Is(err, state.ErrNotFound) {
		return finish(nil, "The original release review is unavailable.")
	}
	if err != nil {
		return retry(err, Interval, failed)
	}
	result, err := insights.CompareReleaseRecoveryValidationRetention(queryCtx, store, claim.Cohort.EnvironmentID,
		review, recovery, request, api.Plan(claim.Plan).AnalyticsRetentionDays(), now)
	switch {
	case errors.Is(err, insights.ErrReleaseRecoveryRetentionBaselineArchived):
		return finish(nil, "The event history for the fully pre-fix baseline expired before the comparison could be saved.")
	case errors.Is(err, insights.ErrArchived):
		return finish(nil, "The event history needed for this comparison expired before it could be saved.")
	case errors.Is(err, insights.ErrReleaseRecoveryValidationAccountsChanged), errors.Is(err, insights.ErrTrendCohortChanged):
		return finish(nil, "Retained events no longer reproduce the saved segment.")
	case errors.Is(err, state.ErrNotFound), errors.Is(err, insights.ErrInvalid):
		return finish(nil, "The saved validation no longer supports this comparison.")
	case err != nil:
		return retry(err, Interval, failed)
	}
	if result.ReadyAt.After(now) {
		return deferUntil(result.ReadyAt, result.ReadyAt)
	}
	snapshot := result.Snapshot(r.now())
	if snapshot == nil {
		return finish(nil, "The selected segment has no affected accounts to compare.")
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return retry(err, Interval, failed)
	}
	return finish(raw, "")
}
