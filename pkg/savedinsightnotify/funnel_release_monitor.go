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

// deployCheckGrace is how long after its comparison becomes ready a deploy is
// still checked. Older ones are skipped: an alert about a drop that ended long
// ago helps nobody, and a backlog would hold up today's changes.
const deployCheckGrace = 24 * time.Hour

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

// RunReleaseMonitorsOnce checks the oldest unreviewed release or deploy per due monitor.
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
		if outcome == releaseDispatchUndelivered || outcome == releaseDispatchRetry && notice.Attempts+1 >= releaseDispatchMaxAttempts {
			if err := dropReleaseMonitorNotification(ctx, store, notice); err != nil {
				return fmt.Errorf("drop release monitor notification: %w", err)
			}
		}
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
	// releaseDispatchUndelivered is a final dispatch that reached nobody.
	releaseDispatchUndelivered
)

const releaseDispatchMaxAttempts = 6

// releaseRetryWriteTimeout bounds the write that returns a claim to the queue.
const releaseRetryWriteTimeout = 10 * time.Second

// dropReleaseMonitorNotification ignores cancellation like
// settleReleaseDispatch: an undelivered alert must not silence later ones.
func dropReleaseMonitorNotification(ctx context.Context, store state.FunnelReleaseMonitorStore, notice state.FunnelReleaseMonitorNotification) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseRetryWriteTimeout)
	defer cancel()
	return store.DropFunnelReleaseMonitorNotification(ctx, notice)
}

// settleReleaseDispatch puts a claimed notification back in the queue when
// nothing was sent and a later attempt can still send it. The write ignores
// cancellation: a claim left in place on shutdown would never be sent.
func (r *Runner) settleReleaseDispatch(ctx context.Context, outcome releaseDispatch, attempts int, what, id string, retry func(context.Context, time.Time, bool) error) error {
	if outcome == releaseDispatchDone || outcome == releaseDispatchUndelivered {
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
	retention := advancedRetentionDays(report.Plan)
	if retention <= 0 || (r.Released != nil && !r.Released(ctx, report)) {
		return store.DeferFunnelReleaseMonitor(ctx, claim, now.Add(api.SavedInsightNotReleasedRetry))
	}
	if !now.Add(api.AnalyticsQueryTimeout).Before(claim.LeaseUntil) {
		return store.DeferFunnelReleaseMonitor(ctx, claim, next)
	}
	queryCtx, cancel := context.WithTimeout(ctx, api.AnalyticsQueryTimeout)
	defer cancel()
	funnel := *insights.SavedRequest(report).Funnel
	window, err := insights.FunnelWindow(funnel.Window)
	if err != nil {
		return errors.Join(err, store.DeferFunnelReleaseMonitor(ctx, claim, next))
	}
	// A deploy's comparison is ready one entry day and window after it.
	change, err := r.nextMonitoredChange(queryCtx, store, claim, now.Add(-24*time.Hour-window-deployCheckGrace))
	if errors.Is(err, state.ErrNotFound) {
		return store.DeferFunnelReleaseMonitor(ctx, claim, next)
	}
	if err != nil {
		return errors.Join(err, store.DeferFunnelReleaseMonitor(ctx, claim, next))
	}

	segment := report.AlertSegmentProperty
	if property, ok := strings.CutPrefix(funnel.By, "property:"); ok {
		segment, _, _ = strings.Cut(property, "/") // a release check compares whole values
	}
	funnel.By, funnel.ComparisonCohort = "", ""
	review, err := r.compareMonitoredChange(queryCtx, history, report, change,
		api.InsightFunnelPeriodRequest{Funnel: funnel, RangeDays: 1, SegmentProperty: segment}, retention, now)
	var pending *insights.FunnelReleaseNotReady
	if errors.As(err, &pending) {
		return store.DeferFunnelReleaseMonitor(ctx, claim, pending.ReadyAt)
	}
	check := state.FunnelReleaseMonitorCheck{ActivationID: change.id()}
	if errors.Is(err, insights.ErrInvalid) || errors.Is(err, insights.ErrArchived) {
		// A change that fell outside retained history cannot acquire a baseline later.
		// A permanent validation failure must not hold up newer ones.
		r.log().Info("funnel release monitoring: comparison unavailable", "change", change.id(), "err", err)
	} else {
		if err != nil {
			return errors.Join(err, store.DeferFunnelReleaseMonitor(ctx, claim, next))
		}
		check.Review = review
		periods, _, _ := review.FunnelPeriods()
		if eligibleFunnelPeriod(periods.Current, claim.MinEntrants) && eligibleFunnelPeriod(periods.Previous, claim.MinEntrants) {
			check.Notify = monitoredReleaseDrop(periods) >= claim.Threshold
		}
		if change.deploy != nil {
			// Deploys are frequent and share the project's events, so one drop
			// shows around each deploy near it. The first one alerts.
			check.Overlap = &state.FunnelReleaseMonitorOverlap{From: periods.Previous.From,
				ChangedAt: change.deploy.StartedAt, Until: review.DeploymentComparison.ObservationUntil}
		}
	}
	check.At = r.now().UTC().Truncate(time.Microsecond)
	applied, err := store.CompleteFunnelReleaseMonitorCheck(ctx, claim, check)
	if !applied {
		return errors.Join(err, store.DeferFunnelReleaseMonitor(ctx, claim, next))
	}
	return err
}

// monitoredChange is a project release or an ordinary deploy; one is set.
type monitoredChange struct {
	release *api.ProjectReleaseActivation
	deploy  *api.DeploymentTrafficChange
}

func (c monitoredChange) id() string {
	if c.deploy != nil {
		return c.deploy.ID
	}
	return c.release.ID
}

// nextMonitoredChange returns the oldest unchecked release or, for accounts
// whose monitor checks deploys, deploy since deploysSince.
func (r *Runner) nextMonitoredChange(ctx context.Context, store state.FunnelReleaseMonitorStore, claim state.FunnelReleaseMonitorClaim, deploysSince time.Time) (monitoredChange, error) {
	var out monitoredChange
	release, err := store.NextFunnelReleaseMonitorActivation(ctx, claim)
	if err == nil {
		out.release = &release
	} else if !errors.Is(err, state.ErrNotFound) {
		return out, err
	}
	if r.DeployComparisons != nil && !r.DeployComparisons(ctx, claim.Report) {
		return out, err
	}
	deploy, err := store.NextFunnelReleaseMonitorDeployment(ctx, claim, deploysSince)
	switch {
	case errors.Is(err, state.ErrNotFound) && out.release != nil:
		return out, nil
	case err != nil:
		return monitoredChange{}, err
	case out.release == nil || deploy.StartedAt.Before(release.RecordedAt):
		return monitoredChange{deploy: &deploy}, nil
	}
	return out, nil
}

func (r *Runner) compareMonitoredChange(ctx context.Context, history insights.FunnelReleaseHistory, report state.SavedInsight, change monitoredChange, req api.InsightFunnelPeriodRequest, retention int, now time.Time) (*api.AnalyticsReleaseReview, error) {
	review := &api.AnalyticsReleaseReview{
		AnalyticsReleaseReviewSummary: api.AnalyticsReleaseReviewSummary{
			ID:         uuid.NewSHA1(uuid.NameSpaceOID, []byte("funnel-release-monitor:"+report.EnvironmentID+":"+change.id())).String(),
			ReportName: report.Name, CreatedAt: now,
		},
		ReportKey: report.Key, Query: &req.Funnel,
	}
	if change.deploy != nil {
		changes, ok := r.Store.(state.DeploymentTrafficChangeStore)
		if !ok {
			return nil, errors.New("deploy history is unavailable")
		}
		out, err := insights.CompareFunnelDeployment(ctx, r.Store, report.EnvironmentID, *change.deploy, req, retention, now)
		if err != nil {
			return nil, err
		}
		if err := insights.AddFunnelDeploymentOverlaps(ctx, changes, history, report.AccountID, report.ProjectID, report.EnvironmentSlug, &out); err != nil {
			return nil, err
		}
		review.Kind, review.App, review.ChangeID = api.AnalyticsReviewFunnelDeploymentComparison, change.deploy.App, change.deploy.ID
		review.RequestedFrom = out.Comparison.Previous.From
		review.DeploymentComparison = &api.FunnelDeploymentComparisonEvidence{InsightFunnelDeploymentComparison: out, EvaluatedAt: now}
		return review, nil
	}
	out, err := insights.CompareSavedFunnelRelease(ctx, r.Store, report.EnvironmentID, *change.release, req, retention, now)
	if err != nil {
		return nil, err
	}
	out.OverlappingRelease, err = insights.OverlappingFunnelRelease(ctx, history, report.AccountID,
		report.ProjectID, report.EnvironmentSlug, out)
	if err != nil {
		return nil, err
	}
	review.Kind, review.ReleaseID = api.AnalyticsReviewFunnelReleaseComparison, change.release.ReleaseID
	review.RequestedFrom = out.Comparison.Previous.From
	review.ReleaseComparison = &api.FunnelReleaseComparisonEvidence{InsightFunnelReleaseComparison: out, EvaluatedAt: now}
	return review, nil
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
		return releaseDispatchUndelivered
	}
	link := r.analyticsDashboardURL(ctx, report, review.ID, "release-reviews")
	if link == "" {
		r.log().Warn("funnel release monitoring: review link unavailable", "review", review.ID)
		return releaseDispatchRetry
	}
	periods, evaluatedAt, ok := review.FunnelPeriods()
	if !ok {
		r.log().Warn("funnel release monitoring: review has no comparison", "review", review.ID)
		return releaseDispatchDone
	}
	regression := funnelRegression{periods: periods, drop: monitoredReleaseDrop(periods)}
	key := "funnel-release-monitor-" + review.ID
	msg := alertchannels.Message{
		Event: alertchannels.EventFire, RuleName: fmt.Sprintf("release monitor for %q", review.ReportName),
		Threshold: notice.Threshold, Observed: regression.drop, Window: "1d", Severity: "warning",
		OccurredAt: evaluatedAt, DashboardURL: link, DedupKey: key, IdempotencyKey: key,
		Footer: "This channel receives notifications from the production funnel release monitor.",
	}
	regression.describe(&msg)
	msg.Summary += describeMonitoredChange(review)
	_, delivered := r.Channels.SendToChannels(ctx, channels, msg, r.now().UTC())
	if delivered == 0 {
		r.log().Warn("funnel release monitoring: notification not delivered", "review", review.ID)
		return releaseDispatchUndelivered
	}
	return releaseDispatchDone
}

// describeMonitoredChange names the deploy and what else could explain a drop.
func describeMonitoredChange(review api.AnalyticsReleaseReview) string {
	if release := review.ReleaseComparison; release != nil {
		if release.OverlappingRelease != nil {
			return " Another release overlaps the comparison."
		}
		return ""
	}
	evidence := review.DeploymentComparison
	text := fmt.Sprintf(" Compared around the deploy of %s", evidence.Change.App)
	if evidence.Change.Revision > 0 {
		text += fmt.Sprintf(" revision %d", evidence.Change.Revision)
	}
	text += " at " + evidence.Change.StartedAt.UTC().Format("2006-01-02 15:04 UTC") + "."
	switch others := len(evidence.OverlappingChanges); {
	case others >= api.FunnelDeploymentOverlapsMax:
		text += fmt.Sprintf(" At least %d other deploys overlap the comparison.", others)
	case others > 1:
		text += fmt.Sprintf(" %d other deploys overlap the comparison.", others)
	case others == 1:
		text += " Another deploy overlaps the comparison."
	}
	if evidence.OverlappingRelease != nil {
		text += " A project release overlaps the comparison."
	}
	return text
}
