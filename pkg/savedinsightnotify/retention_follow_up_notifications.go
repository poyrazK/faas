package savedinsightnotify

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	retentionFollowUpNotificationLease       = 2 * time.Minute
	retentionFollowUpNotificationMaxAttempts = 6
)

// RunRetentionFollowUpNotifications delivers finalized notices separately
// from the closeout queries.
func (r *Runner) RunRetentionFollowUpNotifications(ctx context.Context) {
	ticker := time.NewTicker(Interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := r.RunRetentionFollowUpNotificationsOnce(ctx); err != nil && ctx.Err() == nil {
			r.log().Warn("retention follow-up notification: tick failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (r *Runner) RunRetentionFollowUpNotificationsOnce(ctx context.Context) error {
	store, ok := r.Store.(state.RetentionFollowUpNotificationStore)
	if !ok || r.Channels == nil || r.DashboardBaseURL == "" {
		return nil
	}
	for range api.SavedInsightRunBatch {
		if err := ctx.Err(); err != nil {
			return err
		}
		now := r.now().UTC().Truncate(time.Microsecond)
		notice, err := store.ClaimRetentionFollowUpNotification(ctx, now, now.Add(retentionFollowUpNotificationLease))
		if errors.Is(err, state.ErrNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("claim retention follow-up notification: %w", err)
		}
		attemptCtx, cancel := context.WithTimeout(ctx, retentionFollowUpNotificationLease/2)
		outcome := r.sendRetentionFollowUpNotification(attemptCtx, notice, now)
		cancel()
		// Record the outcome even while shutting down: an unsettled send would
		// be claimed again after the lease and posted twice.
		settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseRetryWriteTimeout)
		err = store.SettleRetentionFollowUpNotification(settleCtx, notice, outcome)
		cancel()
		if err != nil {
			return fmt.Errorf("settle retention follow-up notification: %w", err)
		}
	}
	return nil
}

func (r *Runner) sendRetentionFollowUpNotification(ctx context.Context, notice state.RetentionFollowUpNotification, now time.Time) state.RetentionFollowUpNotificationOutcome {
	result := notice.Result
	if !notice.ChannelConfigured || result.TargetVerdict != api.RetentionFollowUpTargetMissed ||
		result.Accounts <= 0 || result.Returned == nil || result.TargetReturnRateBPS == nil || result.FinalizedAt == nil {
		return state.RetentionFollowUpNotificationOutcome{}
	}
	if r.Released != nil && !r.Released(ctx, notice.Report) {
		next := now.Add(api.SavedInsightNotReleasedRetry)
		return state.RetentionFollowUpNotificationOutcome{RetryAt: &next}
	}
	retry := func(err error) state.RetentionFollowUpNotificationOutcome {
		r.log().Warn("retention follow-up notification: delivery failed", "cohort", notice.CohortID, "channel", notice.ChannelID, "err", err)
		out := state.RetentionFollowUpNotificationOutcome{Attempted: true}
		if notice.Attempts+1 < retentionFollowUpNotificationMaxAttempts {
			next := r.now().UTC().Add(time.Minute << notice.Attempts)
			out.RetryAt = &next
		}
		return out
	}
	channels, err := r.Store.SavedInsightChannels(ctx, notice.Report.AccountID, []string{notice.ChannelID})
	if err != nil {
		return retry(err)
	}
	if len(channels) == 0 {
		return state.RetentionFollowUpNotificationOutcome{}
	}
	link := r.analyticsDashboardURL(ctx, notice.Report, "", "retention")
	if link == "" {
		return retry(errors.New("cohort link unavailable"))
	}
	days := int(result.Until.Sub(result.From) / (24 * time.Hour))
	rate := float64(*result.Returned) / float64(result.Accounts)
	target := strconv.FormatFloat(float64(*result.TargetReturnRateBPS)/100, 'f', -1, 64) + "%"
	key := "retention-follow-up-target-missed-" + notice.CohortID + "-" + notice.ChannelID
	message := alertchannels.Message{
		Event: alertchannels.EventFire, Metric: "retention_follow_up", Severity: "warning",
		RuleName: fmt.Sprintf("retention follow-up target missed for %q", notice.CohortName),
		Summary: fmt.Sprintf("%d of %d saved accounts returned in %d days (%s). The return target was %s.",
			*result.Returned, result.Accounts, days, formatPercent(rate), target),
		DashboardURL: link + "&retentionCohort=" + url.QueryEscape(notice.CohortID), OccurredAt: *result.FinalizedAt,
		DedupKey: key, IdempotencyKey: key, Footer: "Missed-target notifications were enabled when this retention follow-up was saved.",
	}
	if _, delivered := r.Channels.SendToChannels(ctx, channels, message, now); delivered == 0 {
		return retry(errors.New("notification channel did not accept the message"))
	}
	return state.RetentionFollowUpNotificationOutcome{Attempted: true, Delivered: true}
}
