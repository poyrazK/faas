package savedinsightnotify

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

const releaseMonitorBatch = 12

// RunReleaseMonitors polls independently of saved insight digests and alerts.
func (r *Runner) RunReleaseMonitors(ctx context.Context) {
	ticker := time.NewTicker(Interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := r.RunReleaseMonitorsOnce(ctx); err != nil && ctx.Err() == nil {
			r.log().Warn("funnel release monitoring: tick failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// RunReleaseMonitorsOnce checks the oldest unreviewed activation per due monitor.
// The review and any pending notification are recorded in a single transaction.
func (r *Runner) RunReleaseMonitorsOnce(ctx context.Context) error {
	store, ok := r.Store.(state.FunnelReleaseMonitorStore)
	if !ok {
		return nil
	}
	history, ok := r.Store.(insights.FunnelReleaseHistory)
	if !ok {
		return nil
	}
	now := r.now().UTC().Truncate(time.Microsecond)
	lease := now.Add(releaseMonitorBatch*api.SavedInsightItemBudget + Interval)
	claims, err := store.ClaimFunnelReleaseMonitors(ctx, now, lease, releaseMonitorBatch)
	if err != nil {
		return fmt.Errorf("claim release monitors: %w", err)
	}
	for _, claim := range claims {
		if err := r.checkFunnelReleaseMonitor(ctx, store, history, claim); err != nil && ctx.Err() == nil {
			r.log().Warn("funnel release monitoring: check", "environment", claim.Report.EnvironmentID, "err", err)
		}
	}
	if r.Channels == nil || r.DashboardBaseURL == "" {
		return nil
	}
	for range releaseMonitorBatch {
		notice, err := store.ClaimFunnelReleaseMonitorNotification(ctx, r.now().UTC())
		if errors.Is(err, state.ErrNotFound) {
			break
		}
		if err != nil {
			return fmt.Errorf("claim release monitor notification: %w", err)
		}
		outcome := r.sendReleaseMonitorNotification(ctx, notice)
		if err := r.settleReleaseDispatch(ctx, outcome, notice.Attempts, "funnel release monitoring", notice.Review.ID,
			func(ctx context.Context, at time.Time, attempted bool) error {
				return store.RetryFunnelReleaseMonitorNotification(ctx, notice, at, attempted)
			}); err != nil {
			return fmt.Errorf("retry release monitor notification: %w", err)
		}
	}
	return nil
}

// releaseDispatch is what happened to a claimed release notification.
type releaseDispatch int

const (
	// releaseDispatchDone covers a provider call, whatever its result, and a
	// notification that can never be sent. Neither is claimed again.
	releaseDispatchDone releaseDispatch = iota
	// releaseDispatchNotReleased waits for the feature without using an attempt.
	releaseDispatchNotReleased
	// releaseDispatchRetry is a temporary failure before any provider call.
	releaseDispatchRetry
)

const releaseDispatchMaxAttempts = 6

// releaseRetryWriteTimeout bounds the write that returns a claim to the queue.
const releaseRetryWriteTimeout = 10 * time.Second

// settleReleaseDispatch puts a claimed notification back in the queue when
// nothing was sent and a later attempt can still send it. The write ignores
// cancellation: a claim left in place on shutdown would never be sent.
func (r *Runner) settleReleaseDispatch(ctx context.Context, outcome releaseDispatch, attempts int, what, id string, retry func(context.Context, time.Time, bool) error) error {
	if outcome == releaseDispatchDone {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseRetryWriteTimeout)
	defer cancel()
	now := r.now().UTC()
	switch outcome {
	case releaseDispatchNotReleased:
		return retry(ctx, now.Add(api.SavedInsightNotReleasedRetry), false)
	case releaseDispatchRetry:
		if attempts+1 >= releaseDispatchMaxAttempts {
			r.log().Warn(what+": notification abandoned after temporary failures", "id", id, "attempts", attempts+1)
			return nil
		}
		return retry(ctx, now.Add(time.Minute<<attempts), true)
	}
	return nil
}

func (r *Runner) checkFunnelReleaseMonitor(ctx context.Context, store state.FunnelReleaseMonitorStore, history insights.FunnelReleaseHistory, claim state.FunnelReleaseMonitorClaim) error {
	report := claim.Report
	now := r.now().UTC().Truncate(time.Microsecond)
	next := now.Add(Interval)
	retention := api.Plan(report.Plan).AnalyticsRetentionDays()
	if retention <= 0 || (r.Released != nil && !r.Released(ctx, report)) {
		return store.DeferFunnelReleaseMonitor(ctx, claim, now.Add(api.SavedInsightNotReleasedRetry))
	}
	if !now.Add(api.AnalyticsQueryTimeout).Before(claim.LeaseUntil) {
		return store.DeferFunnelReleaseMonitor(ctx, claim, next)
	}
	queryCtx, cancel := context.WithTimeout(ctx, api.AnalyticsQueryTimeout)
	defer cancel()
	activation, err := store.NextFunnelReleaseMonitorActivation(queryCtx, claim)
	if errors.Is(err, state.ErrNotFound) {
		return store.DeferFunnelReleaseMonitor(ctx, claim, next)
	}
	if err != nil {
		return errors.Join(err, store.DeferFunnelReleaseMonitor(ctx, claim, next))
	}

	funnel := *insights.SavedRequest(report).Funnel
	segment := report.AlertSegmentProperty
	if property, ok := strings.CutPrefix(funnel.By, "property:"); ok {
		segment = property
	}
	funnel.By, funnel.ComparisonCohort = "", ""
	out, err := insights.CompareSavedFunnelRelease(queryCtx, r.Store, report.EnvironmentID, activation,
		api.InsightFunnelPeriodRequest{Funnel: funnel, RangeDays: 1, SegmentProperty: segment}, retention, now)
	var pending *insights.FunnelReleaseNotReady
	if errors.As(err, &pending) {
		return store.DeferFunnelReleaseMonitor(ctx, claim, pending.ReadyAt)
	}
	check := state.FunnelReleaseMonitorCheck{ActivationID: activation.ID}
	if errors.Is(err, insights.ErrInvalid) || errors.Is(err, insights.ErrArchived) {
		// A release that fell outside retained history cannot acquire a baseline later.
		// A permanent validation failure must not hold up newer releases.
		r.log().Info("funnel release monitoring: comparison unavailable", "activation", activation.ID, "err", err)
	} else {
		if err != nil {
			return errors.Join(err, store.DeferFunnelReleaseMonitor(ctx, claim, next))
		}
		out.OverlappingRelease, err = insights.OverlappingFunnelRelease(queryCtx, history, report.AccountID,
			report.ProjectID, report.EnvironmentSlug, out)
		if err != nil {
			return errors.Join(err, store.DeferFunnelReleaseMonitor(ctx, claim, next))
		}
		id := uuid.NewSHA1(uuid.NameSpaceOID, []byte("funnel-release-monitor:"+report.EnvironmentID+":"+activation.ID)).String()
		check.Review = &api.AnalyticsReleaseReview{
			AnalyticsReleaseReviewSummary: api.AnalyticsReleaseReviewSummary{
				ID: id, ReportName: report.Name, CreatedAt: now, Kind: api.AnalyticsReviewFunnelReleaseComparison,
				ReleaseID: activation.ReleaseID,
			},
			ReportKey: report.Key, RequestedFrom: out.Comparison.Previous.From, Query: &funnel,
			ReleaseComparison: &api.FunnelReleaseComparisonEvidence{InsightFunnelReleaseComparison: out, EvaluatedAt: now},
		}
		if eligibleFunnelPeriod(out.Comparison.Current, claim.MinEntrants) && eligibleFunnelPeriod(out.Comparison.Previous, claim.MinEntrants) {
			check.Notify = monitoredReleaseDrop(out.Comparison) >= claim.Threshold
		}
	}
	check.At = r.now().UTC().Truncate(time.Microsecond)
	applied, err := store.CompleteFunnelReleaseMonitorCheck(ctx, claim, check)
	if !applied {
		return errors.Join(err, store.DeferFunnelReleaseMonitor(ctx, claim, next))
	}
	return err
}

func monitoredReleaseDrop(comparison api.InsightFunnelPeriodComparison) float64 {
	current, previous := comparison.Current.Steps, comparison.Previous.Steps
	return conversionDrop(current[len(current)-1], current[0], previous[len(previous)-1], previous[0])
}

func (r *Runner) sendReleaseMonitorNotification(ctx context.Context, notice state.FunnelReleaseMonitorNotification) releaseDispatch {
	report := state.SavedInsight{
		AccountID: notice.AccountID, ProjectID: notice.ProjectID, EnvironmentSlug: notice.EnvironmentSlug,
		ChannelIDs: []string{notice.ChannelID},
	}
	if r.Released != nil && !r.Released(ctx, report) {
		return releaseDispatchNotReleased
	}
	review := notice.Review
	channels, err := r.Store.SavedInsightChannels(ctx, report.AccountID, report.ChannelIDs)
	if err != nil {
		r.log().Warn("funnel release monitoring: list channels", "review", review.ID, "err", err)
		return releaseDispatchRetry
	}
	if len(channels) == 0 {
		r.log().Warn("funnel release monitoring: channel removed", "review", review.ID)
		return releaseDispatchDone
	}
	link := r.analyticsDashboardURL(ctx, report, review.ID, "release-reviews")
	if link == "" {
		r.log().Warn("funnel release monitoring: review link unavailable", "review", review.ID)
		return releaseDispatchRetry
	}
	evidence := review.ReleaseComparison
	regression := funnelRegression{periods: evidence.Comparison, drop: monitoredReleaseDrop(evidence.Comparison)}
	key := "funnel-release-monitor-" + review.ID
	msg := alertchannels.Message{
		Event: alertchannels.EventFire, RuleName: fmt.Sprintf("release monitor for %q", review.ReportName),
		Threshold: notice.Threshold, Observed: regression.drop, Window: "1d", Severity: "warning",
		OccurredAt: evidence.EvaluatedAt, DashboardURL: link, DedupKey: key, IdempotencyKey: key,
		Footer: "This channel receives notifications from the production funnel release monitor.",
	}
	regression.describe(&msg)
	if evidence.OverlappingRelease != nil {
		msg.Summary += " Another release overlaps the comparison."
	}
	_, delivered := r.Channels.SendToChannels(ctx, channels, msg, r.now().UTC())
	if delivered == 0 {
		r.log().Warn("funnel release monitoring: notification not delivered", "review", review.ID)
	}
	return releaseDispatchDone
}
