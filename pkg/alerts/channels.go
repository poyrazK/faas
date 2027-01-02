package alerts

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
)

// ChannelSender delivers one notification; *alertchannels.Sender
// implements it.
type ChannelSender interface {
	Send(ctx context.Context, t alertchannels.Target, msg alertchannels.Message) error
}

// channelSendBudget bounds how long one rule's channel fan-out can hold the
// single-goroutine evaluator, retries included.
const channelSendBudget = 30 * time.Second

// Channel delivery outcomes for meterd_alert_channel_deliveries_total.
const (
	ChannelOutcomeDelivered = "delivered"
	ChannelOutcomeFailed    = "failed"
	ChannelOutcomeUnsealErr = "unseal_failed"
)

// SetChannels wires ADR-749 channel delivery after construction, for
// callers (cmd/meterd) that build the mail transport separately. Call it
// before the first RunOnce; outcome must be safe for concurrent use.
// SetDashboardBaseURL sets the dashboard origin ("https://gregale.dev") that
// channel notifications and stand-downs link to. meterd never passed
// EvaluatorOptions.DashboardBaseURL, so every Slack, PagerDuty and email alert
// went out without its dashboard and log-search links.
func (e *Evaluator) SetDashboardBaseURL(base string) {
	if e == nil {
		return
	}
	e.dashboardBaseURL = strings.TrimRight(base, "/")
}

func (e *Evaluator) SetChannels(sender ChannelSender, outcome func(kind, outcome string)) {
	if e == nil {
		return
	}
	e.channels, e.channelOutcome = e.verifiedEmail(sender), outcome
}

// notifyChannels sends event to every channel bound to rule (ADR-749),
// concurrently and best effort: one failing channel never blocks another,
// the webhook, or the rule's action. Each outcome is recorded on its
// channel. It returns how many channels were attempted and delivered.
func (e *Evaluator) notifyChannels(ctx context.Context, rule state.AlertRule, event string, observed float64, now time.Time, held map[string]bool, chans []state.NotificationChannel, skipPagerDuty bool) (attempted, delivered int) {
	if e.channels == nil || channelsOff(ctx) {
		return 0, 0
	}
	if event != alertchannels.EventFire {
		bindings, ok := e.store.(state.AlertRuleChannelStore)
		if !ok {
			return 0, 0
		}
		var err error
		chans, err = bindings.ListAlertRuleChannels(ctx, rule.ID)
		if err != nil {
			e.log.Warn("alerts: list rule channels", "rule", rule.ID, "err", err)
			return 0, 0
		}
	}
	if len(chans) == 0 {
		return 0, 0
	}
	if event == alertchannels.EventFire {
		// A new incident supersedes a recovery notice a channel never took;
		// sent now, it would resolve the incident this fire opens.
		e.clearChannelResolves(ctx, rule.ID, now, api.IsAnomalyAlertComparison(string(rule.Comparison)))
	}
	// Any new notice supersedes a fire still waiting for a retry: a newer
	// fire repeats it, and a late fire after a recovery would reopen the
	// incident (ADR-20261109153000).
	e.clearChannelFires(rule.ID)
	fire := event == alertchannels.EventFire
	ready := chans[:0]
	for _, ch := range chans {
		if held[ch.ID] || skipPagerDuty && ch.Kind == alertchannels.KindPagerDuty ||
			e.channelStandDownPending(ctx, rule.ID, ch.ID, fire) {
			continue
		}
		ready = append(ready, ch)
	}
	return e.sendToChannels(ctx, ready, e.channelMessage(ctx, rule, event, observed, now), now, func(ch state.NotificationChannel, errMsg string) {
		switch event {
		case alertchannels.EventResolve:
			e.trackChannelResolve(ctx, rule, ch, observed, now, errMsg)
		case alertchannels.EventFire:
			e.trackChannelFire(rule, ch, observed, now, errMsg)
		}
		if errMsg != "" {
			e.auditChannelFailure(ctx, rule, ch, event, errMsg)
		}
	})
}

// SendToChannels delivers msg to each channel, concurrently and best
// effort, opening destinations with the evaluator's identities and recording
// each outcome on its channel. Agent approval notifications
// (ADR-20261107140000 §3) use it, so their channel secrets stay in the
// alerting seal domain. It returns how many channels were attempted and
// delivered.
func (e *Evaluator) SendToChannels(ctx context.Context, chans []state.NotificationChannel, msg alertchannels.Message, now time.Time) (attempted, delivered int) {
	return e.sendToChannels(ctx, chans, msg, now, nil)
}

// SendToChannelsFailed sends msg like SendToChannels and returns the IDs of
// the channels that did not accept it, so a caller can retry only those
// (ADR-20261125085913). With channels off every channel is returned.
func (e *Evaluator) SendToChannelsFailed(ctx context.Context, chans []state.NotificationChannel, msg alertchannels.Message, now time.Time) []string {
	var mu sync.Mutex
	accepted := map[string]bool{}
	e.sendToChannels(ctx, chans, msg, now, func(ch state.NotificationChannel, errMsg string) {
		if errMsg == "" {
			mu.Lock()
			accepted[ch.ID] = true
			mu.Unlock()
		}
	})
	var failed []string
	for _, ch := range chans {
		if !accepted[ch.ID] {
			failed = append(failed, ch.ID)
		}
	}
	return failed
}

// sendToChannels is SendToChannels with an optional hook run after each
// channel's outcome is recorded; rule notifications use it to track resolve
// retries and audit failures (ADR-20261104142830).
func (e *Evaluator) sendToChannels(ctx context.Context, chans []state.NotificationChannel, msg alertchannels.Message, now time.Time, after func(ch state.NotificationChannel, errMsg string)) (attempted, delivered int) {
	if e == nil || e.channels == nil || channelsOff(ctx) || len(chans) == 0 {
		return 0, 0
	}
	ids := e.unsealIdentities()
	sctx, cancel := context.WithTimeout(ctx, channelSendBudget)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, ch := range chans {
		wg.Add(1)
		go func(ch state.NotificationChannel) {
			defer wg.Done()
			outcome, errMsg := ChannelOutcomeDelivered, ""
			target, ok := openTarget(ids, ch)
			if !ok {
				outcome, errMsg = ChannelOutcomeUnsealErr, "could not open the channel destination; recreate the channel"
			} else if err := e.channels.Send(sctx, target, msg); err != nil {
				outcome, errMsg = ChannelOutcomeFailed, err.Error()
			}
			e.recordChannel(ctx, ch, now, errMsg, outcome)
			if after != nil {
				after(ch, errMsg)
			}
			mu.Lock()
			defer mu.Unlock()
			if outcome == ChannelOutcomeDelivered {
				delivered++
			}
		}(ch)
	}
	wg.Wait()
	return len(chans), delivered
}

func (e *Evaluator) recordChannel(ctx context.Context, ch state.NotificationChannel, now time.Time, errMsg, outcome string) {
	if store, ok := e.store.(state.NotificationChannelStore); ok {
		if err := store.RecordNotificationChannelDelivery(ctx, ch.ID, now, errMsg); err != nil {
			e.log.Warn("alerts: record channel delivery", "channel", ch.ID, "err", err)
		}
	}
	if e.channelOutcome != nil {
		e.channelOutcome(ch.Kind, outcome)
	}
	if errMsg != "" {
		e.log.Warn("alerts: channel delivery failed", "channel", ch.ID, "kind", ch.Kind, "err", errMsg)
	}
}

func (e *Evaluator) channelMessage(ctx context.Context, rule state.AlertRule, event string, observed float64, now time.Time) alertchannels.Message {
	msg := alertchannels.Message{
		Event: event, RuleName: rule.Name, Metric: string(rule.Metric), Comparison: string(rule.Comparison),
		Threshold: rule.Threshold, Observed: observed, Window: string(rule.WindowSpec), OccurredAt: now, DedupKey: rule.ID,
		EnvironmentScope: rule.EnvironmentScope,
	}
	if event == alertchannels.EventFire {
		// job_failures may be account-wide, so its details come before the
		// app-only notes (ADR-045 amendment 1).
		msg.Notes = e.failureNotes(ctx, rule)
		if rule.Metric == state.AlertMetricSandboxRefusedConnections {
			msg.Notes = e.sandboxRefusalNotes(ctx, rule)
		}
	}
	if rule.AppID == "" {
		return msg
	}
	if rule.Metric == state.AlertMetricRouteInsightsDetected && event == alertchannels.EventFire {
		msg.Notes = e.routeInsightNotes(ctx, rule)
	}
	if (rule.Metric == state.AlertMetricRouteMonitorIncidents || rule.Metric == state.AlertMetricRouteHealthHolds) && event == alertchannels.EventFire {
		msg.Notes = e.routeAlertNotes(ctx, rule)
	}
	if rule.Metric == state.AlertMetricAIBudgetAlerts && event == alertchannels.EventFire {
		msg.Notes = e.aiBudgetAlertNotes(ctx, rule)
	}
	if rule.Metric == state.AlertMetricNegativeMarginCustomers && event == alertchannels.EventFire {
		msg.Notes = e.negativeMarginNotes(ctx, rule)
	}
	if msg.AppSlug = e.appSlug(ctx, rule.AppID); msg.AppSlug != "" && e.dashboardBaseURL != "" {
		msg.DashboardURL = e.dashboardBaseURL + "/dashboard/apps/" + msg.AppSlug
		if rule.Metric == state.AlertMetricRouteMonitorIncidents {
			firedAt := now
			if event == alertchannels.EventResolve {
				firedAt = rule.LastFiredAt
			}
			if !firedAt.After(now) {
				if path := e.routeMonitorAlertPath(ctx, rule, msg.AppSlug, firedAt); path != "" {
					msg.DashboardURL = e.dashboardBaseURL + path
				}
			}
		}
		if rule.Metric == state.AlertMetricCacheRefreshWakes {
			msg.DashboardURL = e.dashboardBaseURL + cacheWakeSettingsPath(msg.AppSlug, rule.EdgeRuleID)
		}
	}
	if rule.Metric == state.AlertMetricCacheRefreshWakes {
		if edge, err := e.cacheRuleForAlert(ctx, rule); err == nil {
			msg.Notes = append(msg.Notes, "Cache rule "+edge.MatchPath+" · "+edge.MatchHost)
		}
	}
	if event == alertchannels.EventFire {
		if lc, ok := e.readLogContext(ctx, rule, msg.AppSlug, now); ok {
			msg.Notes = append(msg.Notes, lc.notes(e.dashboardBaseURL)...)
		}
	}
	return msg
}

// appSlug resolves an app's slug for links; "" when unknown.
func (e *Evaluator) appSlug(ctx context.Context, appID string) string {
	if appID == "" {
		return ""
	}
	apps, ok := e.store.(interface {
		AppByID(context.Context, string) (state.App, error)
	})
	if !ok {
		return ""
	}
	app, err := apps.AppByID(ctx, appID)
	if err != nil {
		return ""
	}
	return app.Slug
}

// UnsealIdentities returns the identities that open alerting-domain
// secrets; other meterd runners whose secrets are sealed to that domain
// (analytics export destinations) open with them rather than loading keys
// again.
func (e *Evaluator) UnsealIdentities() []*agekey.Identity {
	if e == nil {
		return nil
	}
	return e.unsealIdentities()
}

// unsealIdentities returns the host identities that open sealed secrets,
// preferring the rotation-aware accessor.
func (e *Evaluator) unsealIdentities() []*agekey.Identity {
	if e.identities != nil {
		if ids := e.identities(); len(ids) > 0 {
			return ids
		}
	}
	if e.identity != nil {
		if id := e.identity(); id != nil {
			return []*agekey.Identity{id}
		}
	}
	return nil
}

func openTarget(ids []*agekey.Identity, ch state.NotificationChannel) (alertchannels.Target, bool) {
	t := alertchannels.Target{Kind: ch.Kind, Region: ch.PagerDutyRegion, Email: ch.Email, AccountID: ch.AccountID}
	if ch.Kind == alertchannels.KindEmail {
		return t, true
	}
	if len(ids) == 0 {
		return t, false
	}
	ns, plaintext, err := secretbox.OpenBytesMulti(ids, ch.TargetSealed)
	if err != nil || ns != alertchannels.SealNamespace {
		return t, false
	}
	if ch.Kind == alertchannels.KindSlack {
		t.SlackURL = string(plaintext)
	} else {
		t.RoutingKey = string(plaintext)
	}
	return t, true
}
