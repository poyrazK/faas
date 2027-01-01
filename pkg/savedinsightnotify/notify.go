// Package savedinsightnotify runs saved insights on their schedule in
// meterd and sends their digests and threshold alerts to the account's
// notification channels (ADR-20261122190000).
package savedinsightnotify

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

// Interval is how often the runner looks for due saved insights.
const Interval = time.Minute

// ChannelSender delivers a message to notification channels; the alert
// evaluator implements it with the alerting seal domain's identities.
type ChannelSender interface {
	SendToChannels(ctx context.Context, chans []state.NotificationChannel, msg alertchannels.Message, now time.Time) (attempted, delivered int)
}

// Store is what the runner reads and writes.
type Store interface {
	state.SavedInsightStore
	state.AnalyticsStore
}

type analyticsProjectReader interface {
	ProjectByID(context.Context, string) (state.Project, error)
	OrgByID(context.Context, string) (state.Org, error)
}

// Runner claims due saved insights, runs them and notifies.
type Runner struct {
	Store            Store
	Channels         ChannelSender
	DashboardBaseURL string
	// Released reports whether the saved insight's account still has saved
	// insights and product analytics; nil releases every account.
	Released func(ctx context.Context, si state.SavedInsight) bool
	// DeployComparisons reports whether the release monitor also checks
	// ordinary deploys for the insight's project; nil always checks them.
	DeployComparisons func(ctx context.Context, si state.SavedInsight) bool
	Log               *slog.Logger
	Now               func() time.Time
	// Outcome counts each run by outcome (ok, failed, not_released).
	Outcome func(outcome string)
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Runner) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.Default()
}

func (r *Runner) count(outcome string) {
	if r.Outcome != nil {
		r.Outcome(outcome)
	}
}

// Run loops until ctx ends.
func (r *Runner) Run(ctx context.Context) {
	ticker := time.NewTicker(Interval)
	defer ticker.Stop()
	for {
		if _, err := r.RunOnce(ctx); err != nil && ctx.Err() == nil {
			r.log().Warn("saved insights: tick failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// RunOnce runs one batch of due saved insights and returns how many ran.
// Each one is settled before its notifications go out, so an edit made
// during the run (which skips the settle) never sends twice. Items the
// lease no longer covers are released for the next pass.
func (r *Runner) RunOnce(ctx context.Context) (int, error) {
	now := r.now().UTC()
	leaseUntil := now.Add(api.SavedInsightLease)
	due, err := r.Store.ClaimDueSavedInsights(ctx, now, leaseUntil, api.SavedInsightRunBatch)
	if err != nil {
		return 0, fmt.Errorf("claim saved insights: %w", err)
	}
	ran := 0
	for _, si := range due {
		if r.now().Add(api.SavedInsightItemBudget).After(leaseUntil) {
			// Not enough lease left: release it unchanged.
			if err := r.Store.ReleaseSavedInsight(ctx, si.ID, leaseUntil); err != nil {
				r.log().Warn("saved insights: release", "insight", si.ID, "err", err)
			}
			continue
		}
		ran++
		at := r.now().UTC()
		settle, msgs := r.runOne(ctx, si, at)
		settle.ClaimedLeaseUntil = &leaseUntil
		applied, err := r.Store.SettleSavedInsight(ctx, settle)
		if err != nil {
			r.log().Warn("saved insights: settle", "insight", si.ID, "err", err)
			continue
		}
		if !applied {
			// The definition or lease changed during the run.
			continue
		}
		var dashboardURL string
		if len(msgs) > 0 {
			switch {
			case si.Kind == api.SavedInsightKindFunnel:
				dashboardURL = r.funnelURL(ctx, si)
			case settle.RetentionAlert != nil:
				dashboardURL = r.analyticsDashboardURL(ctx, si, si.Key, "retention")
			}
		}
		for _, m := range msgs {
			if dashboardURL != "" && settle.RetentionAlert != nil && m.msg.Metric == retentionRegressionMetric {
				m.msg.DashboardURL = dashboardURL + "&retentionAlert=" + settle.RetentionAlert.ID
				m.msg.Footer = "You receive this because a Gregale saved Retention report sends alerts to this channel. Open the saved comparison in Product Analytics."
			} else if dashboardURL != "" && si.Kind == api.SavedInsightKindFunnel {
				m.msg.DashboardURL = dashboardURL
				if settle.FunnelAlert != nil && m.msg.Metric == funnelRegressionMetric {
					m.msg.DashboardURL += "&funnelAlert=" + settle.FunnelAlert.ID
				}
				m.msg.Footer = "You receive this because a Gregale saved funnel sends to this channel. Open the report in Product Analytics."
			}
			r.send(ctx, m.chans, m.msg, at)
		}
	}
	return ran, nil
}

func (r *Runner) funnelURL(ctx context.Context, si state.SavedInsight) string {
	return r.analyticsDashboardURL(ctx, si, si.Key, "")
}

func (r *Runner) analyticsDashboardURL(ctx context.Context, si state.SavedInsight, report, view string) string {
	projects, ok := r.Store.(analyticsProjectReader)
	if !ok || r.DashboardBaseURL == "" || si.ProjectID == "" || si.EnvironmentSlug == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, api.AnalyticsQueryTimeout)
	defer cancel()
	project, err := projects.ProjectByID(ctx, si.ProjectID)
	if err != nil {
		return ""
	}
	query := url.Values{"tab": {"analytics"}, "env": {si.EnvironmentSlug}}
	if report != "" {
		query.Set("report", report)
	}
	if view != "" {
		query.Set("analyticsView", view)
	}
	if project.OrgID != "" {
		org, err := projects.OrgByID(ctx, project.OrgID)
		if err != nil {
			return ""
		}
		if !org.Personal {
			query.Set("analyticsOrg", org.Slug)
		}
	}
	if !query.Has("analyticsOrg") {
		query.Set("analyticsAccount", project.AccountID)
	}
	return strings.TrimRight(r.DashboardBaseURL, "/") + "/dashboard/projects/" + url.PathEscape(project.Slug) + "?" + query.Encode()
}

type outgoing struct {
	chans []state.NotificationChannel
	msg   alertchannels.Message
}

// runOne runs one saved insight and returns its settlement and the
// notifications to send once it is settled.
func (r *Runner) runOne(ctx context.Context, si state.SavedInsight, now time.Time) (state.SavedInsightSettle, []outgoing) {
	out := state.SavedInsightSettle{ID: si.ID, ClaimedUpdatedAt: si.UpdatedAt, Now: now, LastValue: si.LastValue,
		AlertState: si.AlertState, NextDigestAt: si.NextDigestAt}
	hasAlert := si.AlertComparison != ""
	if r.Released != nil && !r.Released(ctx, si) {
		r.count("not_released")
		next := now.Add(api.SavedInsightNotReleasedRetry)
		out.LastError, out.NextCheckAt = "saved insights are not enabled for this account; nothing was sent", &next
		if out.NextDigestAt != nil && out.NextDigestAt.Before(next) {
			out.NextDigestAt, _ = insights.Schedule(si.Digest, false, next)
		}
		return out, nil
	}
	digestDue := si.Digest != "" && (si.NextDigestAt == nil || !si.NextDigestAt.After(now))
	_, out.NextCheckAt = insights.Schedule("", hasAlert, now)
	var value, digestValue *float64
	var regression *funnelRegression
	var retention *insights.RetentionAlertEvaluation
	var err, digestErr error
	switch si.AlertComparison {
	case api.SavedInsightAlertPreviousPeriodDrop:
		regression, err = r.evaluateFunnelRegression(ctx, si, now)
		if regression != nil {
			value = &regression.drop
		}
	case api.SavedInsightAlertRetentionPeriodDrop:
		retention, err = r.evaluateRetentionRegression(ctx, si, now)
		if retention != nil {
			value = &retention.Drop
		}
	default:
		value, err = r.savedValue(ctx, si, now)
		digestValue, digestErr = value, err
	}
	if digestDue && (si.AlertComparison == api.SavedInsightAlertPreviousPeriodDrop || si.AlertComparison == api.SavedInsightAlertRetentionPeriodDrop) {
		digestValue, digestErr = r.savedValue(ctx, si, now)
	}
	if err == nil {
		out.LastValue = value
		if digestDue {
			err = digestErr
		}
	}
	if err != nil {
		r.count("failed")
		out.LastError = err.Error()
		retry := now.Add(api.SavedInsightAlertInterval)
		out.NextCheckAt = &retry
	} else {
		r.count("ok")
	}
	if digestErr == nil && (digestDue || out.NextDigestAt == nil) {
		out.NextDigestAt, _ = insights.Schedule(si.Digest, false, now)
	}
	if !digestDue || digestErr == nil {
		out.NextCheckAt = earliest(out.NextCheckAt, out.NextDigestAt)
	}

	var msgs []outgoing
	// An ineligible comparison or failed query leaves the alert's state intact.
	if hasAlert && value != nil {
		op := si.AlertComparison
		if regression != nil || retention != nil {
			op = "gte"
		}
		firing := insights.Compare(*value, op, si.AlertThreshold)
		var event string
		switch {
		case firing && si.AlertState != state.SavedInsightFiring:
			event = alertchannels.EventFire
		case !firing && si.AlertState == state.SavedInsightFiring:
			event = alertchannels.EventResolve
		}
		out.AlertState = state.SavedInsightOK
		if firing {
			out.AlertState = state.SavedInsightFiring
		}
		if retention != nil && event == alertchannels.EventResolve {
			// Close the incident so PagerDuty can trigger again on a later breach.
			chans := slices.DeleteFunc(r.channels(ctx, si), func(ch state.NotificationChannel) bool {
				return ch.Kind != alertchannels.KindPagerDuty
			})
			msgs = append(msgs, outgoing{chans, r.message(si, event, value, now)})
		} else if event != "" {
			msg := r.message(si, event, value, now)
			if regression != nil {
				regression.describe(&msg)
				transition := api.FunnelAlertFired
				if event == alertchannels.EventResolve {
					transition = api.FunnelAlertRecovered
				}
				out.FunnelAlert = &api.FunnelAlertSnapshot{
					FunnelAlertHistoryEntry: api.FunnelAlertHistoryEntry{
						ID: uuid.NewString(), OccurredAt: now, Transition: transition, Drop: regression.drop,
					},
					ReportName:      si.Name,
					Alert:           regression.alert,
					Funnel:          regression.funnel,
					Comparison:      regression.periods,
					ReleaseTimeline: r.captureFunnelReleaseTimeline(ctx, si, regression.periods),
				}
			}
			if retention != nil {
				retention.ID, retention.OccurredAt, retention.Transition = uuid.NewString(), now, "fired"
				out.RetentionAlert = &retention.RetentionAlertSnapshot
				out.RetentionMissedAccounts = retention.MissedAccounts
				describeRetentionRegression(&msg, out.RetentionAlert)
			}
			msgs = append(msgs, outgoing{r.channels(ctx, si), msg})
		}
	}
	if digestDue && digestErr == nil {
		// A digest is a report, not an incident: PagerDuty gets none.
		var reports []state.NotificationChannel
		for _, ch := range r.channels(ctx, si) {
			if ch.Kind != "pagerduty" {
				reports = append(reports, ch)
			}
		}
		msgs = append(msgs, outgoing{reports, r.message(si, alertchannels.EventDigest, digestValue, now)})
	}
	return out, msgs
}

func (r *Runner) savedValue(ctx context.Context, si state.SavedInsight, now time.Time) (*float64, error) {
	ctx, cancel := context.WithTimeout(ctx, api.SavedInsightRunTimeout)
	defer cancel()
	res, err := insights.RunSaved(ctx, r.Store, si, api.Plan(si.Plan).AnalyticsRetentionDays(), now)
	return res.Value, err
}

// advancedRetentionDays is the plan's analytics retention for work only paid
// plans have (release monitors, recovery and follow-ups); 0 stops it after a
// downgrade to Free (ADR-20261210122852 am. 5).
func advancedRetentionDays(plan string) int {
	if p := api.Plan(plan); p.AdvancedAnalyticsAllowed() {
		return p.AnalyticsRetentionDays()
	}
	return 0
}

// earliest returns the earlier of two optional times.
func earliest(a, b *time.Time) *time.Time {
	if a == nil || (b != nil && b.Before(*a)) {
		if b == nil {
			return nil
		}
		t := *b
		return &t
	}
	return a
}

func (r *Runner) channels(ctx context.Context, si state.SavedInsight) []state.NotificationChannel {
	if len(si.ChannelIDs) == 0 {
		return nil
	}
	chans, err := r.Store.SavedInsightChannels(ctx, si.AccountID, si.ChannelIDs)
	if err != nil {
		r.log().Warn("saved insights: list channels", "insight", si.ID, "err", err)
		return nil
	}
	return chans
}

func (r *Runner) send(ctx context.Context, chans []state.NotificationChannel, msg alertchannels.Message, now time.Time) {
	if r.Channels == nil || len(chans) == 0 {
		return
	}
	r.Channels.SendToChannels(ctx, chans, msg, now)
}

// FormatValue renders a saved insight's value: a funnel's conversion and
// a retention rate as a percentage, an events total as a number.
func FormatValue(kind string, v float64) string {
	if kind == api.SavedInsightKindFunnel || kind == api.SavedInsightKindRetention {
		return formatPercent(v)
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func formatPercent(v float64) string {
	return strconv.FormatFloat(v*100, 'f', 1, 64) + "%"
}

var valueLabels = map[string]string{
	api.SavedInsightKindEvents:    "total",
	api.SavedInsightKindFunnel:    "overall conversion",
	api.SavedInsightKindRetention: "first-period retention",
}

func (r *Runner) message(si state.SavedInsight, event string, value *float64, now time.Time) alertchannels.Message {
	label := valueLabels[si.Kind]
	format := func(v float64) string { return FormatValue(si.Kind, v) }
	if si.Kind == api.SavedInsightKindEvents {
		if trend := insights.SavedRequest(si).Events.Trend; trend != nil {
			switch trend.Metric {
			case "event_ratio":
				label, format = "event ratio", formatPercent
			case "units":
				label = "unique accounts"
			case "cohort_percent":
				label, format = "share of cohort", formatPercent
			}
		}
	}
	shown, observed := "no data", 0.0
	if value != nil {
		shown, observed = format(*value), *value
	}
	summary := fmt.Sprintf("The %s over the last %d days in %s: %s.", label, si.RangeDays, si.EnvironmentSlug, shown)
	switch event {
	case alertchannels.EventFire:
		summary = fmt.Sprintf("The %s is %s, %s %s. %s", label, shown, comparisonWords[si.AlertComparison],
			format(si.AlertThreshold), summary)
	case alertchannels.EventResolve:
		summary = fmt.Sprintf("The %s is back to %s. %s", label, shown, summary)
	}
	return alertchannels.Message{
		Event: event, RuleName: fmt.Sprintf("saved insight %q", si.Name), Metric: "saved_insight", Observed: observed,
		Comparison: si.AlertComparison, Threshold: si.AlertThreshold, Window: strconv.Itoa(si.RangeDays) + "d",
		OccurredAt: now, DedupKey: "saved-insight-" + si.ID, Summary: summary, Severity: "warning",
		IdempotencyKey: "saved-insight-" + si.ID + "-" + event + "-" + now.UTC().Format(time.RFC3339),
		Footer:         "You receive this because a Gregale saved insight sends to this channel. Change it with `gregale insight saved`.",
	}
}

var comparisonWords = map[string]string{"gt": "above", "gte": "at or above", "lt": "below", "lte": "at or below"}
