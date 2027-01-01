package main

import (
	"context"
	"log/slog"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/agentapprovalnotify"
	"github.com/onebox-faas/faas/pkg/agentpausenotify"
	"github.com/onebox-faas/faas/pkg/agentschedulenotify"
	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/flagnotify"
	"github.com/onebox-faas/faas/pkg/mail"
	"github.com/onebox-faas/faas/pkg/sandboxchallengenotify"
	"github.com/onebox-faas/faas/pkg/sandboxprofilenotify"
	"github.com/onebox-faas/faas/pkg/savedinsightnotify"
	"github.com/onebox-faas/faas/pkg/state"
)

// meterdChannelMailer adapts meterd's mail transport to alertchannels.
type meterdChannelMailer struct{ m mail.Sender }

func (a meterdChannelMailer) SendEmail(ctx context.Context, to, subject, body, key string) error {
	return a.m.Send(ctx, mail.Message{To: []string{to}, Subject: subject, TextBody: body, MessageID: key})
}

// newAlertChannelSender builds the ADR-749 notification sender. Without a
// mail transport, email channels report a delivery error instead of
// silently dropping alerts.
func newAlertChannelSender(m mail.Sender) *alertchannels.Sender {
	s := &alertchannels.Sender{HTTP: alertchannels.NewHTTPClient()}
	if m != nil {
		s.Mail = meterdChannelMailer{m}
	}
	return s
}

// newAlertChannelCounter registers meterd_alert_channel_deliveries_total and
// returns the evaluator's outcome callback (safe for concurrent use).
func newAlertChannelCounter(reg prometheus.Registerer) func(kind, outcome string) {
	c := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "meterd_alert_channel_deliveries_total",
		Help: "Alert notification channel deliveries by channel kind (slack, pagerduty, email) and outcome (delivered, failed, unseal_failed). ADR-749.",
	}, []string{"kind", "outcome"})
	if reg != nil {
		reg.MustRegister(c)
	}
	return func(kind, outcome string) { c.WithLabelValues(kind, outcome).Inc() }
}

// newAlertRuleSkipCounter registers meterd_alert_rules_skipped_total and
// returns the evaluator's callback for rules a tick did not evaluate
// (ADR-20261028101615).
func newAlertRuleSkipCounter(reg prometheus.Registerer) func(reason string, n int) {
	c := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "meterd_alert_rules_skipped_total",
		Help: "Enabled alert rules a tick did not evaluate, by reason: deferred (the account spent its tick budget; they run first next tick), not_released (the account's plan or capability flags no longer cover them) or over_plan_limit (past the plan's per-app or per-account rule cap, kept from a bigger plan). ADR-20261028101615, ADR-20261104142830.",
	}, []string{"reason"})
	for _, reason := range []string{"deferred", "not_released", "over_plan_limit"} {
		c.WithLabelValues(reason).Add(0)
	}
	if reg != nil {
		reg.MustRegister(c)
	}
	return func(reason string, n int) {
		if n > 0 {
			c.WithLabelValues(reason).Add(float64(n))
		}
	}
}

// startAgentApprovalNotifications emails the people who may decide agents'
// approval requests (ADR-20261107140000 §2, §5). Without a mail transport
// the rows wait; they are skipped once their requests expire.
func startAgentApprovalNotifications(ctx context.Context, store any, m mail.Sender, channels agentapprovalnotify.ChannelSender, reg prometheus.Registerer, log *slog.Logger) {
	notifyStore, ok := store.(agentapprovalnotify.Store)
	if !ok || m == nil {
		log.Info("meterd: agent approval notifications off", "store", ok, "mail", m != nil)
		return
	}
	c := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "meterd_agent_approval_notifications_total",
		Help: "Agent approval notifications by outcome: sent, deferred (the recipient was emailed about the key in the last 10 minutes), skipped (the request was decided, expired or has no recipient) or failed. ADR-20261107140000.",
	}, []string{"outcome"})
	for _, o := range []string{agentapprovalnotify.OutcomeSent, agentapprovalnotify.OutcomeDeferred, agentapprovalnotify.OutcomeSkipped, agentapprovalnotify.OutcomeFailed} {
		c.WithLabelValues(o).Add(0)
	}
	if reg != nil {
		reg.MustRegister(c)
	}
	n := &agentapprovalnotify.Notifier{
		Store: notifyStore, Mail: meterdChannelMailer{m}, Channels: channels, Log: log,
		Outcome: func(outcome string) { c.WithLabelValues(outcome).Inc() },
	}
	go n.Run(ctx)
}

// startMissionNotifications tells the people who may decide that an agent
// mission waits for a budget decision (ADR-20261218143724 slice 1d), or that
// a team waits for a person (ADR-20261229103500 §6).
func startMissionNotifications(ctx context.Context, notices missionNotices, store any, m mail.Sender,
	channels agentapprovalnotify.ChannelSender, reg prometheus.Registerer, log *slog.Logger) {
	people, ok := store.(agentapprovalnotify.MissionPeople)
	if !ok || (m == nil && channels == nil) {
		log.Info("meterd: mission notifications off", "store", ok, "mail", m != nil, "channels", channels != nil)
		return
	}
	for _, kind := range []struct {
		n          agentapprovalnotify.MissionNotifier
		name, help string
	}{
		{agentapprovalnotify.MissionNotifier{Notices: notices}, "meterd_agent_mission_budget_notifications_total",
			"Agent mission budget notices by outcome: sent, skipped (the budget was raised, the mission ended, or no recipient) or failed. ADR-20261218143724."},
		{agentapprovalnotify.MissionNotifier{Teams: notices}, "meterd_agent_mission_team_notifications_total",
			"Notices that an agent team waits for a person, by outcome: sent, skipped (it went on, or no recipient) or failed. ADR-20261229103500."},
	} {
		c := prometheus.NewCounterVec(prometheus.CounterOpts{Name: kind.name, Help: kind.help}, []string{"outcome"})
		for _, o := range []string{agentapprovalnotify.OutcomeSent, agentapprovalnotify.OutcomeSkipped, agentapprovalnotify.OutcomeFailed} {
			c.WithLabelValues(o).Add(0)
		}
		if reg != nil {
			reg.MustRegister(c)
		}
		n := kind.n
		n.People, n.Channels, n.Log, n.Outcome = people, channels, log, func(outcome string) { c.WithLabelValues(outcome).Inc() }
		if m != nil {
			n.Mail = meterdChannelMailer{m}
		}
		go n.Run(ctx)
	}
}

type missionNotices interface {
	agentapprovalnotify.MissionNotices
	agentapprovalnotify.TeamNotices
}

// startAgentRolloutNotifications emails the account when a new version of an
// agent went back by itself (ADR-20261223120000 §11). Without a mail
// transport the notices wait.
func startAgentRolloutNotifications(ctx context.Context, notices agentapprovalnotify.RolloutNotices, store any, m mail.Sender, reg prometheus.Registerer, log *slog.Logger) {
	accounts, ok := store.(agentapprovalnotify.Accounts)
	if !ok || m == nil {
		log.Info("meterd: agent rollout notifications off", "store", ok, "mail", m != nil)
		return
	}
	c := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "meterd_agent_rollout_notifications_total",
		Help: "Emails about agent versions that went back, by outcome: sent, skipped (no verified email) or failed (tried again a few times). ADR-20261223120000.",
	}, []string{"outcome"})
	for _, o := range []string{agentapprovalnotify.OutcomeSent, agentapprovalnotify.OutcomeSkipped, agentapprovalnotify.OutcomeFailed} {
		c.WithLabelValues(o).Add(0)
	}
	if reg != nil {
		reg.MustRegister(c)
	}
	n := &agentapprovalnotify.RolloutNotifier{Notices: notices, Accounts: accounts, Mail: meterdChannelMailer{m}, Log: log,
		Outcome: func(outcome string) { c.WithLabelValues(outcome).Inc() }}
	go n.Run(ctx)
}

// startAgentScheduleNotifications emails an account when a hosted agent stops
// working on its schedule and when it works again (ADR-20261225110748 §5).
// Without a mail transport, or on a store without hosted agents, it is off.
func startAgentScheduleNotifications(ctx context.Context, store any, m mail.Sender, release *observeRelease, reg prometheus.Registerer, log *slog.Logger) {
	notifyStore, ok := store.(agentschedulenotify.Store)
	if !ok || m == nil {
		log.Info("meterd: agent schedule notifications off", "store", ok, "mail", m != nil)
		return
	}
	c := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "meterd_agent_schedule_notifications_total",
		Help: "Emails about a scheduled agent that stopped or works again, by outcome: sent, skipped (no verified email), retry or failed. ADR-20261225110748.",
	}, []string{"outcome"})
	for _, o := range []string{agentschedulenotify.OutcomeSent, agentschedulenotify.OutcomeSkipped, agentschedulenotify.OutcomeRetry, agentschedulenotify.OutcomeFailed} {
		c.WithLabelValues(o).Add(0)
	}
	if reg != nil {
		reg.MustRegister(c)
	}
	n := &agentschedulenotify.Notifier{
		Store: notifyStore, Mail: meterdChannelMailer{m}, Log: log, Allowed: release.agentSchedules,
		Outcome: func(outcome string) { c.WithLabelValues(outcome).Inc() },
	}
	go n.Run(ctx)
}

// startAgentPauseNotifications emails the person who connected an agent
// when its failure breaker paused it (ADR-20261213183141 §4). Without a mail
// transport the rows wait.
func startAgentPauseNotifications(ctx context.Context, store any, m mail.Sender, reg prometheus.Registerer, log *slog.Logger) {
	notifyStore, ok := store.(agentpausenotify.Store)
	if !ok || m == nil {
		log.Info("meterd: agent pause notifications off", "store", ok, "mail", m != nil)
		return
	}
	c := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "meterd_agent_pause_notifications_total",
		Help: "Agent pause emails by outcome: sent, skipped (no verified email), retry or failed. ADR-20261213183141.",
	}, []string{"outcome"})
	for _, o := range []string{agentpausenotify.OutcomeSent, agentpausenotify.OutcomeSkipped, agentpausenotify.OutcomeRetry, agentpausenotify.OutcomeFailed} {
		c.WithLabelValues(o).Add(0)
	}
	if reg != nil {
		reg.MustRegister(c)
	}
	n := &agentpausenotify.Notifier{
		Store: notifyStore, Mail: meterdChannelMailer{m}, Log: log,
		Outcome: func(outcome string) { c.WithLabelValues(outcome).Inc() },
	}
	go n.Run(ctx)
}

// startSavedInsights runs saved insights' digests and threshold alerts
// (ADR-20261122190000) for accounts that still have saved insights and
// product analytics.
func startSavedInsights(ctx context.Context, store any, channels savedinsightnotify.ChannelSender, release *observeRelease, reg prometheus.Registerer, log *slog.Logger, dashboardURL string) {
	runStore, ok := store.(savedinsightnotify.Store)
	if !ok {
		log.Info("meterd: saved insights off", "store", ok)
		return
	}
	c := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "meterd_saved_insight_runs_total",
		Help: "Scheduled saved insight runs by outcome: ok, failed (the query failed; the alert keeps its state and a due digest is retried) or not_released (the account no longer has saved insights). ADR-20261122190000.",
	}, []string{"outcome"})
	for _, o := range []string{"ok", "failed", "not_released"} {
		c.WithLabelValues(o).Add(0)
	}
	if reg != nil {
		reg.MustRegister(c)
	}
	r := &savedinsightnotify.Runner{
		Store: runStore, Channels: channels, Log: log, DashboardBaseURL: dashboardURL,
		Released: release.savedInsights, DeployComparisons: release.deployComparisons,
		Outcome: func(outcome string) { c.WithLabelValues(outcome).Inc() },
	}
	go r.Run(ctx)
	go r.RunReleaseMonitors(ctx)
	go r.RunReleaseRecoveryCloseouts(ctx)
	go r.RunRetentionFollowUpCloseouts(ctx)
	go r.RunRetentionFollowUpNotifications(ctx)
}

// startFlagNotifications delivers queued experiment decisions and problems,
// lifecycle digests and flag expiries (ADR-20261125085913).
func startFlagNotifications(ctx context.Context, store any, channels flagnotify.ChannelSender, release *observeRelease, reg prometheus.Registerer, log *slog.Logger) {
	notifyStore, ok := store.(state.FlagNotificationStore)
	if !ok {
		log.Info("meterd: flag notifications off", "store", ok)
		return
	}
	c := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "meterd_flag_notifications_total",
		Help: "Flag notification delivery attempts by outcome: delivered, retry (no channel accepted it; tried again with backoff), abandoned (out of attempts, channels deleted or past retention) or not_released (the account no longer has flag notifications). ADR-20261125085913.",
	}, []string{"outcome"})
	for _, o := range []string{flagnotify.OutcomeDelivered, flagnotify.OutcomeRetry, flagnotify.OutcomeAbandoned, flagnotify.OutcomeNotReleased} {
		c.WithLabelValues(o).Add(0)
	}
	if reg != nil {
		reg.MustRegister(c)
	}
	r := &flagnotify.Runner{
		Store: notifyStore, Channels: channels, Log: log,
		Released: release.flagNotifications, Outcome: func(outcome string) { c.WithLabelValues(outcome).Inc() },
	}
	go r.Run(ctx)
}

// startSandboxChallengeNotifications emails accounts whose sandbox browser
// reached a CAPTCHA, with how to open the live view, and sends it to the
// channels they bound (ADR-20261202083459 §3). Without a mail transport
// only channels are told; with neither the rows wait.
func startSandboxChallengeNotifications(ctx context.Context, challenges sandboxchallengenotify.Challenges, store any, m mail.Sender,
	channels sandboxchallengenotify.ChannelSender, reg prometheus.Registerer, log *slog.Logger) {
	accounts, ok := store.(sandboxchallengenotify.Accounts)
	lister, listOK := store.(sandboxchallengenotify.ChannelLister)
	hasChannels := listOK && channels != nil
	if !ok || (m == nil && !hasChannels) {
		log.Info("meterd: sandbox browser challenge notifications off", "store", ok, "mail", m != nil, "channels", hasChannels)
		return
	}
	c := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "meterd_sandbox_browser_challenge_notifications_total",
		Help: "Sandbox browser CAPTCHA notifications by outcome: sent (by email or to a bound channel), skipped (no verified email, no channel took it, or the account is gone) or failed. ADR-20261202083459.",
	}, []string{"outcome"})
	for _, o := range []string{sandboxchallengenotify.OutcomeSent, sandboxchallengenotify.OutcomeSkipped, sandboxchallengenotify.OutcomeFailed} {
		c.WithLabelValues(o).Add(0)
	}
	if reg != nil {
		reg.MustRegister(c)
	}
	n := &sandboxchallengenotify.Notifier{Challenges: challenges, Accounts: accounts, Log: log,
		Outcome: func(outcome string) { c.WithLabelValues(outcome).Inc() }}
	if m != nil {
		n.Mail = meterdChannelMailer{m}
	}
	if hasChannels {
		n.ChannelList, n.Channels = lister, channels
	}
	go n.Run(ctx)
}

// startSandboxProfileNotifications emails the owners of saved browser and
// desktop profiles that are about to be deleted for lack of use
// (ADR-20261128180713 §2 amendment 1). Without a mail transport nobody is
// warned: the API and CLI still show when each is deleted.
func startSandboxProfileNotifications(ctx context.Context, notices sandboxprofilenotify.Notices, store any, m mail.Sender,
	reg prometheus.Registerer, log *slog.Logger) {
	people, ok := store.(sandboxprofilenotify.People)
	if !ok || m == nil {
		log.Info("meterd: sandbox profile expiry notices off", "store", ok, "mail", m != nil)
		return
	}
	c := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "meterd_sandbox_profile_expiry_notices_total",
		Help: "Owners due an email about saved sandbox profiles close to deletion, by outcome: sent, skipped (nobody with a verified email) or failed (tried again within the hour). ADR-20261128180713.",
	}, []string{"outcome"})
	for _, o := range []string{sandboxprofilenotify.OutcomeSent, sandboxprofilenotify.OutcomeSkipped, sandboxprofilenotify.OutcomeFailed} {
		c.WithLabelValues(o).Add(0)
	}
	if reg != nil {
		reg.MustRegister(c)
	}
	n := &sandboxprofilenotify.Notifier{Notices: notices, People: people, Mail: meterdChannelMailer{m}, Log: log,
		Outcome: func(outcome string) { c.WithLabelValues(outcome).Inc() }}
	go n.Run(ctx)
}
