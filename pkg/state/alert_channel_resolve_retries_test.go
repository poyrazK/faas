package state_test

// adr: 20261031144636 — a channel's undelivered recovery notice keeps what
// its first attempt reported, is due only once its backoff passes and while
// its rule is recovered, and goes with its rule, its channel, or a new fire.

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type channelRetryStore interface {
	state.AlertChannelResolveRetryStore
	CreateAlertRule(ctx context.Context, r state.AlertRule) (state.AlertRule, error)
	DeleteAlertRule(ctx context.Context, id string) error
	SetAlertRuleState(ctx context.Context, id string, to state.AlertState, at time.Time) (bool, error)
	CreateNotificationChannel(ctx context.Context, c state.NotificationChannel, limit int) (state.NotificationChannel, error)
	DeleteNotificationChannel(ctx context.Context, accountID, id string) error
}

func checkChannelResolveRetries(t *testing.T, ctx context.Context, s channelRetryStore, rule state.AlertRule) {
	t.Helper()
	newChannel := func(name string) state.NotificationChannel {
		t.Helper()
		ch, err := s.CreateNotificationChannel(ctx, state.NotificationChannel{AccountID: rule.AccountID, Name: name, Kind: "email", Email: "ops@example.com"}, api.MaxNotificationChannelsPerAccount)
		if err != nil {
			t.Fatal(err)
		}
		return ch
	}
	at := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	due := func(now time.Time) []state.AlertChannelResolveRetry {
		t.Helper()
		rows, err := s.DueAlertChannelResolveRetries(ctx, now, 10)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	record := func(channelID string, next time.Time) {
		t.Helper()
		if err := s.RecordAlertChannelResolveRetry(ctx, state.AlertChannelResolveRetry{RuleID: rule.ID, ChannelID: channelID,
			Observed: 2.5, ResolvedAt: at, NextAttemptAt: next, LastError: "slack returned 503"}); err != nil {
			t.Fatal(err)
		}
	}

	ch := newChannel("ops")
	record(ch.ID, at.Add(time.Minute))
	if got := due(at); len(got) != 0 {
		t.Fatalf("due before its backoff = %+v", got)
	}
	got := due(at.Add(time.Minute))
	if len(got) != 1 || got[0].ChannelID != ch.ID || got[0].Observed != 2.5 || !got[0].ResolvedAt.Equal(at) || got[0].Attempts != 1 {
		t.Fatalf("due = %+v; want the first attempt's notice", got)
	}
	if err := s.DeferAlertChannelResolveRetry(ctx, got[0], at.Add(time.Minute), at.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := due(at.Add(time.Minute)); len(got) != 0 {
		t.Fatalf("gated recovery still occupies a due slot: %+v", got)
	}
	if got := due(at.Add(2 * time.Minute)); len(got) != 1 || got[0].Attempts != 1 {
		t.Fatalf("deferral charged a delivery attempt: %+v", got)
	}
	// A second failure keeps what the first reported and moves the next try.
	if err := s.RecordAlertChannelResolveRetry(ctx, state.AlertChannelResolveRetry{RuleID: rule.ID, ChannelID: ch.ID,
		Observed: 9, ResolvedAt: at.Add(time.Hour), NextAttemptAt: at.Add(3 * time.Minute), LastError: "again"}); err != nil {
		t.Fatal(err)
	}
	if got := due(at.Add(2 * time.Minute)); len(got) != 0 {
		t.Fatalf("due before the moved backoff = %+v", got)
	}
	if got := due(at.Add(3 * time.Minute)); len(got) != 1 || got[0].Attempts != 2 || got[0].Observed != 2.5 || !got[0].ResolvedAt.Equal(at) {
		t.Fatalf("due after a second failure = %+v", got)
	}
	pending := due(at.Add(3 * time.Minute))[0]
	sentAt, until := at.Add(3*time.Minute), at.Add(4*time.Minute)
	if won, err := s.LeaseAlertChannelResolveRetry(ctx, pending, sentAt, until); err != nil || !won {
		t.Fatalf("lease resolve: won=%v err=%v", won, err)
	}
	if won, err := s.LeaseAlertChannelResolveRetry(ctx, pending, sentAt, until); err != nil || won {
		t.Fatalf("second worker could lease the same resolve: won=%v err=%v", won, err)
	}
	if err := s.DeferAlertChannelResolveRetry(ctx, pending, sentAt, until.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.ClearAlertChannelResolveRetries(ctx, rule.ID, sentAt, false); err != nil {
		t.Fatal(err)
	}
	if got := due(until); len(got) != 1 {
		t.Fatalf("clearing or deferring a leased row altered the in-flight recovery: %+v", got)
	}
	pending.LeaseUntil = until
	if err := s.FinishAlertChannelResolveRetry(ctx, pending, until, "again"); err != nil {
		t.Fatal(err)
	}
	if got := due(until); len(got) != 1 || got[0].Attempts != 3 {
		t.Fatalf("leased failure was not rescheduled: %+v", got)
	}
	// Only a recovered rule's notices are due.
	if _, err := s.SetAlertRuleState(ctx, rule.ID, state.AlertStateFiring, at); err != nil {
		t.Fatal(err)
	}
	if got := due(at.Add(time.Hour)); len(got) != 0 {
		t.Fatalf("due while the rule fires = %+v", got)
	}
	if _, err := s.SetAlertRuleState(ctx, rule.ID, state.AlertStateOk, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := s.ClearAlertChannelResolveRetries(ctx, rule.ID, at, false); err != nil {
		t.Fatal(err)
	}
	if got := due(at.Add(time.Hour)); len(got) != 0 {
		t.Fatalf("due after clearing = %+v", got)
	}

	record(ch.ID, at)
	if err := s.DeleteNotificationChannel(ctx, rule.AccountID, ch.ID); err != nil {
		t.Fatal(err)
	}
	if got := due(at.Add(time.Hour)); len(got) != 0 {
		t.Fatalf("due after the channel was deleted = %+v", got)
	}
	other := newChannel("pager")
	record(other.ID, at)
	if err := s.DeleteAlertChannelResolveRetry(ctx, rule.ID, other.ID); err != nil {
		t.Fatal(err)
	}
	if got := due(at.Add(time.Hour)); len(got) != 0 {
		t.Fatalf("due after the retry was deleted = %+v", got)
	}
	record(other.ID, at)
	if err := s.DeleteAlertRule(ctx, rule.ID); err != nil {
		t.Fatal(err)
	}
	if got := due(at.Add(time.Hour)); len(got) != 0 {
		t.Fatalf("due after the rule was deleted = %+v", got)
	}
}

func TestMemStoreChannelResolveRetries(t *testing.T) {
	m, ctx, acct, app := alertFixture(t)
	rule, err := m.CreateAlertRule(ctx, memSampleRule(acct.ID, app.ID))
	if err != nil {
		t.Fatal(err)
	}
	checkChannelResolveRetries(t, ctx, m, rule)
}

func TestPgStore_ChannelResolveRetries(t *testing.T) {
	s, ctx := pgStore(t)
	acct, app, _ := seedLiveDeploy(t, s, ctx)
	rule, err := s.CreateAlertRule(ctx, pgSampleAlertRule(acct, app))
	if err != nil {
		t.Fatal(err)
	}
	checkChannelResolveRetries(t, ctx, s, rule)
}

func TestPgStore_AnomalyAcceptedRefireReplacesPagerDutyRecovery(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	accountID, appID, _ := seedLiveDeploy(t, s, ctx)
	input := pgSampleAlertRule(accountID, appID)
	input.Metric, input.Comparison, input.Threshold = state.AlertMetricRequestCount, state.AlertAboveBaseline, 3
	input.WebhookURL = ""
	rule, err := s.CreateAlertRule(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	channel, err := s.CreateNotificationChannel(ctx, state.NotificationChannel{
		AccountID: accountID, Name: "pager", Kind: "pagerduty", TargetSealed: []byte("pager-key"), PagerDutyRegion: "us",
	}, api.MaxNotificationChannelsPerAccount)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetAlertRuleChannels(ctx, rule.ID, []string{channel.ID}); err != nil {
		t.Fatal(err)
	}
	read := func() state.AlertRule {
		t.Helper()
		r, err := s.AlertRuleByID(ctx, rule.ID)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	claim := func(at, lease time.Time, key string) state.AlertDeferredFire {
		t.Helper()
		current := read()
		if ok, err := s.RecordAlertAnomalyEvaluation(ctx, current, at, api.AlertAnomalyEvaluation{}); err != nil || !ok {
			t.Fatalf("record breach: accepted=%v err=%v", ok, err)
		}
		_, won, recipients, err := s.ClaimAlertFire(state.WithAlertFireEvaluation(ctx, current, true, lease), rule.ID, key, nil, 400, at)
		if err != nil || !won || len(recipients.Ready) != 1 || recipients.Ready[0].ChannelID != channel.ID {
			t.Fatalf("claim breach: won=%v recipients=%+v err=%v", won, recipients, err)
		}
		fire := recipients.Ready[0]
		if ok, err := s.BeginDeferredPagerDutyFire(ctx, fire.ID, lease, channel); err != nil || !ok {
			t.Fatalf("record PagerDuty attempt: ok=%v err=%v", ok, err)
		}
		return fire
	}
	first := rule.UpdatedAt.Add(time.Minute).Truncate(time.Microsecond)
	fire := claim(first, first.Add(time.Minute), "unsettled-fire")
	replay := first.Add(2 * time.Minute)
	replayLease := replay.Add(time.Minute)
	if ok, err := s.StartDeferredAlertFire(ctx, fire.ID, replay, replayLease); err != nil || !ok {
		t.Fatalf("start replay: ok=%v err=%v", ok, err)
	}
	if ok, err := s.BeginDeferredPagerDutyFire(ctx, fire.ID, replayLease, channel); err != nil || !ok {
		t.Fatalf("register replay: ok=%v err=%v", ok, err)
	}
	if err := s.RetryDeferredAlertFire(ctx, fire.ID, replay, replayLease, replayLease); err != nil {
		t.Fatal(err)
	}
	healthy := replay.Add(time.Second)
	live := read()
	if ok, err := s.RecordAlertAnomalyEvaluation(ctx, live, healthy, api.AlertAnomalyEvaluation{Reason: api.AlertAnomalyThresholdNotReached}); err != nil || !ok {
		t.Fatalf("record healthy check: accepted=%v err=%v", ok, err)
	}
	recovery := &state.AlertAnomalyRecoveryDelivery{Observed: 100, PagerDuty: true}
	if ok, _, err := s.ResolveEvaluatedAlertAnomaly(ctx, live, healthy, false, recovery); err != nil || !ok {
		t.Fatalf("resolve unsettled episode: changed=%v err=%v", ok, err)
	}
	check := func(want int) {
		t.Helper()
		var count int
		err := pool.QueryRow(ctx, "SELECT count(*) FROM alert_channel_resolve_retries WHERE rule_id = $1 AND channel_id = $2", rule.ID, channel.ID).Scan(&count)
		if err != nil || count != want {
			t.Fatalf("outstanding recovery retries=%d want=%d err=%v", count, want, err)
		}
	}
	check(1)
	// These are the previous meterd's polling and cleanup predicates.
	var previousDue int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM alert_channel_resolve_retries WHERE rule_id = $1 AND next_attempt_at <= $2", rule.ID, healthy).Scan(&previousDue); err != nil || previousDue != 0 {
		t.Fatalf("previous meterd could poll a protected recovery: due=%d err=%v", previousDue, err)
	}
	if _, err := pool.Exec(ctx, "DELETE FROM alert_channel_resolve_retries WHERE rule_id = $1", rule.ID); err != nil {
		t.Fatal(err)
	}
	check(1)
	fired := healthy.Add(time.Minute)
	lease := fired.Add(time.Minute)
	fire = claim(fired, lease, "accepted-refire")
	if err := s.ClearAlertChannelResolveRetries(ctx, rule.ID, fired, true); err != nil {
		t.Fatal(err)
	}
	check(1)
	if status, err := s.FinishDeferredAlertFire(ctx, fire.ID, fired, lease, "", &channel); err != nil || status != state.AlertDeliveryDelivered {
		t.Fatalf("settle refire: ledger status=%q err=%v", status, err)
	}
	check(0)
}
