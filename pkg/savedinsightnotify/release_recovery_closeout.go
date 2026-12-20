package savedinsightnotify

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

// RunReleaseRecoveryCloseouts finalizes due reports on its own polling loop.
func (r *Runner) RunReleaseRecoveryCloseouts(ctx context.Context) {
	ticker := time.NewTicker(Interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := r.RunReleaseRecoveryCloseoutsOnce(ctx); err != nil && ctx.Err() == nil {
			r.log().Warn("release recovery closeout: tick failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (r *Runner) RunReleaseRecoveryCloseoutsOnce(ctx context.Context) error {
	store, ok := r.Store.(state.ReleaseRecoveryCloseoutStore)
	if !ok {
		return nil
	}
	validationErr := r.runReleaseRecoveryValidations(ctx, store)
	return errors.Join(validationErr, r.runReleaseRecoveryCloseouts(ctx, store), r.runReleaseRetentionCaptures(ctx))
}

func (r *Runner) runReleaseRecoveryCloseouts(ctx context.Context, store state.ReleaseRecoveryCloseoutStore) error {
	now := r.now().UTC().Truncate(time.Microsecond)
	lease := now.Add(releaseMonitorBatch*api.SavedInsightItemBudget + Interval)
	claims, err := store.ClaimReleaseRecoveryCloseouts(ctx, now, lease, releaseMonitorBatch)
	if err != nil {
		return fmt.Errorf("claim recovery closeouts: %w", err)
	}
	for _, claim := range claims {
		if err := r.closeReleaseRecovery(ctx, store, claim); err != nil && ctx.Err() == nil {
			r.log().Warn("release recovery closeout: evaluate", "cohort", claim.Cohort.ID, "err", err)
		}
	}
	if r.Channels == nil || r.DashboardBaseURL == "" {
		return nil
	}
	for range releaseMonitorBatch {
		notice, err := store.ClaimReleaseRecoveryCloseoutNotification(ctx, r.now().UTC())
		if errors.Is(err, state.ErrNotFound) {
			break
		}
		if err != nil {
			return fmt.Errorf("claim recovery closeout notification: %w", err)
		}
		outcome := r.sendReleaseRecoveryCloseout(ctx, notice)
		if err := r.settleReleaseDispatch(ctx, outcome, notice.Attempts, "release recovery closeout", notice.CohortID,
			func(ctx context.Context, at time.Time, attempted bool) error {
				return store.RetryReleaseRecoveryCloseoutNotification(ctx, notice, at, attempted)
			}); err != nil {
			return fmt.Errorf("retry recovery closeout notification: %w", err)
		}
	}
	return nil
}

func (r *Runner) closeReleaseRecovery(ctx context.Context, store state.ReleaseRecoveryCloseoutStore, claim state.ReleaseRecoveryCloseoutClaim) error {
	now := r.now().UTC().Truncate(time.Microsecond)
	deferUntil := func(delay time.Duration) error {
		return store.DeferReleaseRecoveryCloseout(ctx, claim, now.Add(delay))
	}
	if !now.Add(api.AnalyticsQueryTimeout).Before(claim.LeaseUntil) {
		return deferUntil(Interval)
	}
	recovery, step, found, err := insights.ReadReleaseRecovery(claim.Cohort, claim.ReviewID)
	if err != nil || !found || recovery.Fix == nil || recovery.Fix.ID != claim.FixID {
		return errors.Join(err, store.CompleteReleaseRecoveryCloseout(ctx, claim, state.ReleaseRecoveryCloseout{ClosedAt: now}))
	}
	report := state.SavedInsight{AccountID: claim.AccountID, EnvironmentID: claim.Cohort.EnvironmentID,
		ProjectID: claim.ProjectID, EnvironmentSlug: claim.EnvironmentSlug}
	retention := api.Plan(claim.Plan).AnalyticsRetentionDays()
	if !insights.ReleaseRecoveryWindowRetained(recovery.Fix.RecordedAt, now, retention) {
		return store.CompleteReleaseRecoveryCloseout(ctx, claim, state.ReleaseRecoveryCloseout{ClosedAt: now})
	}
	if r.Released != nil && !r.Released(ctx, report) {
		return deferUntil(api.SavedInsightNotReleasedRetry)
	}
	queryCtx, cancel := context.WithTimeout(ctx, api.AnalyticsQueryTimeout)
	defer cancel()
	progress, err := insights.EvaluateReleaseRecovery(queryCtx, store, claim.Cohort.EnvironmentID, recovery, step, retention, now)
	if err != nil {
		return errors.Join(err, deferUntil(Interval))
	}
	if progress == nil || progress.Status != "complete" || progress.Counts == nil {
		return deferUntil(Interval)
	}
	return store.CompleteReleaseRecoveryCloseout(ctx, claim, state.ReleaseRecoveryCloseout{
		ClosedAt: r.now().UTC().Truncate(time.Microsecond), Counts: progress.Counts,
	})
}

func (r *Runner) sendReleaseRecoveryCloseout(ctx context.Context, notice state.ReleaseRecoveryCloseoutNotification) releaseDispatch {
	report := state.SavedInsight{AccountID: notice.AccountID, ProjectID: notice.ProjectID, EnvironmentSlug: notice.EnvironmentSlug,
		ChannelIDs: []string{notice.ChannelID}}
	if r.Released != nil && !r.Released(ctx, report) {
		return releaseDispatchNotReleased
	}
	counts := notice.Closeout.Counts
	if counts == nil {
		return releaseDispatchDone
	}
	channels, err := r.Store.SavedInsightChannels(ctx, report.AccountID, report.ChannelIDs)
	if err != nil {
		r.log().Warn("release recovery closeout: list channels", "cohort", notice.CohortID, "err", err)
		return releaseDispatchRetry
	}
	channels = slices.DeleteFunc(channels, func(channel state.NotificationChannel) bool { return channel.Kind == "pagerduty" })
	if len(channels) == 0 {
		return releaseDispatchDone
	}
	link := r.analyticsDashboardURL(ctx, report, notice.ReviewID, "release-reviews")
	if link == "" {
		r.log().Warn("release recovery closeout: review link unavailable", "cohort", notice.CohortID)
		return releaseDispatchRetry
	}
	link += "&releaseRecovery=" + url.QueryEscape(notice.CohortID)
	summary := "No cohort accounts were available at closeout."
	if rate := counts.Rate(); rate != nil {
		summary = fmt.Sprintf("%d of %d available accounts recovered (%s). %d left for follow-up.",
			counts.Recovered, counts.Recovered+counts.Remaining, formatPercent(*rate), counts.Remaining)
	}
	if counts.Unavailable > 0 {
		summary += fmt.Sprintf(" Removed accounts totaled %d.", counts.Unavailable)
	}
	summary += recoveryValidationSummary(notice)
	key := "release-recovery-closeout-" + notice.CohortID + "-" + notice.FixID
	msg := alertchannels.Message{
		Event: alertchannels.EventDigest, RuleName: fmt.Sprintf("seven-day release recovery for %q", notice.Name),
		Summary: summary, DashboardURL: link, OccurredAt: notice.Closeout.ClosedAt, Window: "7d",
		DedupKey: key, IdempotencyKey: key, Footer: "This channel receives notifications from the production funnel release monitor.",
	}
	if _, delivered := r.Channels.SendToChannels(ctx, channels, msg, r.now().UTC()); delivered == 0 {
		r.log().Warn("release recovery closeout: notification not delivered", "cohort", notice.CohortID)
	}
	return releaseDispatchDone
}
