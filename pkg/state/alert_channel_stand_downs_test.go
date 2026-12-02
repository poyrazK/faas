package state_test

// adr: 20261104142830 — a rule whose episode ends without it recovering
// owes its bound channels a recovery notice: queued by the evaluator for a
// rule it stops evaluating, and by the delete trigger for a deleted rule,
// which survives the rule. A rule that never fired owes nothing. Channels
// can be renamed or given a new destination in place.

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type standDownStore interface {
	state.AlertChannelStandDownStore
	state.AlertWebhookStandDownStore
	state.AlertChannelResolveRetryStore
	state.NotificationChannelUpdateStore
	CreateAlertRule(ctx context.Context, r state.AlertRule) (state.AlertRule, error)
	UpdateAlertRule(ctx context.Context, id string, p state.UpdateAlertRuleParams) (state.AlertRule, error)
	DeleteAlertRule(ctx context.Context, id string) error
	SetAlertRuleState(ctx context.Context, id string, to state.AlertState, at time.Time) (bool, error)
	SetAlertRuleChannels(ctx context.Context, ruleID string, channelIDs []string) error
	CreateNotificationChannel(ctx context.Context, c state.NotificationChannel, limit int) (state.NotificationChannel, error)
	GetNotificationChannel(ctx context.Context, accountID, id string) (state.NotificationChannel, error)
	RecordNotificationChannelDelivery(ctx context.Context, id string, at time.Time, errMsg string) error
}

func checkStandDowns(t *testing.T, ctx context.Context, s standDownStore, template state.AlertRule) {
	t.Helper()
	ch, err := s.CreateNotificationChannel(ctx, state.NotificationChannel{AccountID: template.AccountID, Name: "pager", Kind: "pagerduty", TargetSealed: []byte("sealed-key"), TargetHint: "…abcd", PagerDutyRegion: "us"}, api.MaxNotificationChannelsPerAccount)
	if err != nil {
		t.Fatal(err)
	}
	newRule := func(name string) state.AlertRule {
		t.Helper()
		r := template
		r.ID, r.Name = "", name
		created, err := s.CreateAlertRule(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetAlertRuleChannels(ctx, created.ID, []string{ch.ID}); err != nil {
			t.Fatal(err)
		}
		return created
	}
	now := time.Now().UTC()
	due := func() []state.AlertChannelStandDown {
		t.Helper()
		rows, err := s.DueAlertChannelStandDowns(ctx, now.Add(time.Hour), 10)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}

	// A firing rule that stops being evaluated owes its channel a notice.
	firing := newRule("firing")
	if _, err := s.SetAlertRuleState(ctx, firing.ID, state.AlertStateFiring, now); err != nil {
		t.Fatal(err)
	}
	if open, err := s.AlertRuleEpisodeOpen(ctx, firing.ID); err != nil || !open {
		t.Fatalf("episode open = %v, %v", open, err)
	}
	disabled := false
	if _, err := s.UpdateAlertRule(ctx, firing.ID, state.UpdateAlertRuleParams{Enabled: &disabled}); err != nil {
		t.Fatal(err)
	}
	stranded, err := s.ListStrandedAlertRules(ctx, 10)
	if err != nil || len(stranded) != 1 || stranded[0].ID != firing.ID {
		t.Fatalf("stranded = %+v, %v; want the disabled firing rule", stranded, err)
	}
	if n, err := s.QueueAlertChannelStandDowns(ctx, firing.ID, state.StandDownDisabled, now); err != nil || n != 1 {
		t.Fatalf("queued = %d, %v; want one notice", n, err)
	}
	if n, err := s.QueueAlertChannelStandDowns(ctx, firing.ID, state.StandDownDisabled, now); err != nil || n != 0 {
		t.Fatalf("queued again = %d, %v; a channel keeps the notice it is owed", n, err)
	}
	got := due()
	if len(got) != 1 || got[0].RuleID != firing.ID || got[0].ChannelID != ch.ID || got[0].Reason != state.StandDownDisabled || got[0].RuleName != "firing" {
		t.Fatalf("due = %+v", got)
	}
	if err := s.RecordAlertChannelStandDownAttempt(ctx, firing.ID, ch.ID, now.Add(2*time.Hour), "pagerduty returned 503"); err != nil {
		t.Fatal(err)
	}
	if got := due(); len(got) != 0 {
		t.Fatalf("due before its backoff = %+v", got)
	}
	if err := s.DeleteAlertChannelStandDown(ctx, firing.ID, ch.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetAlertRuleState(ctx, firing.ID, state.AlertStateOk, now); err != nil {
		t.Fatal(err)
	}

	for _, prior := range []struct {
		name string
		open bool
	}{{"active", true}, {"pending resolve", false}} {
		rule := newRule(prior.name)
		if prior.open {
			if _, err := s.SetAlertRuleState(ctx, rule.ID, state.AlertStateFiring, now); err != nil {
				t.Fatal(err)
			}
		} else if err := s.RecordAlertChannelResolveRetry(ctx, state.AlertChannelResolveRetry{
			RuleID: rule.ID, ChannelID: ch.ID, ResolvedAt: now, NextAttemptAt: now,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.UpdateAlertRule(ctx, rule.ID, state.UpdateAlertRuleParams{
			Metric: new(state.AlertMetricErrorRate), Comparison: new(state.AlertAboveBaseline),
			Threshold: new(3.0), Name: new("observing " + prior.name), ObserveOnly: new(true),
		}); err != nil {
			t.Fatal(err)
		}
		if active, err := s.AlertRuleEpisodeOpen(ctx, rule.ID); err != nil || active {
			t.Fatalf("observed rule has a live episode: %v, %v", active, err)
		}
		if got := due(); len(got) != 1 || got[0].RuleID != rule.ID || got[0].ChannelID != ch.ID || got[0].RuleName != prior.name {
			t.Fatalf("mode change lost the notice for the original destination: %+v", got)
		}
		if retries, err := s.DueAlertChannelResolveRetries(ctx, now.Add(time.Hour), 10); err != nil || len(retries) != 0 {
			t.Fatalf("mode change did not transfer the old resolve retry: %+v, %v", retries, err)
		}
		if _, err := s.UpdateAlertRule(ctx, rule.ID, state.UpdateAlertRuleParams{ObserveOnly: new(false)}); err != nil {
			t.Fatal(err)
		}
		if got := due(); len(got) != 1 || got[0].RuleID != rule.ID {
			t.Fatalf("switching back lost the pending stand-down: %+v", got)
		}
		if pending, err := s.AlertChannelStandDownPending(ctx, rule.ID, ch.ID, true); err != nil || !pending {
			t.Fatalf("a refire must preserve the old stand-down: pending=%v err=%v", pending, err)
		}
		if err := s.DeleteAlertChannelStandDown(ctx, rule.ID, ch.ID); err != nil {
			t.Fatal(err)
		}
	}

	// A rule that never fired owes nothing, deleted or not.
	quiet := newRule("quiet")
	if n, err := s.QueueAlertChannelStandDowns(ctx, quiet.ID, state.StandDownNotReleased, now); err != nil || n != 0 {
		t.Fatalf("a rule that never fired queued %d, %v", n, err)
	}
	if err := s.DeleteAlertRule(ctx, quiet.ID); err != nil {
		t.Fatal(err)
	}
	if got := due(); len(got) != 0 {
		t.Fatalf("deleting a rule that never fired queued %+v", got)
	}

	// A rule deleted while firing still owes its channel, after it is gone.
	gone := newRule("gone")
	if _, err := s.SetAlertRuleState(ctx, gone.ID, state.AlertStateFiring, now); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAlertRule(ctx, gone.ID); err != nil {
		t.Fatal(err)
	}
	if got := due(); len(got) != 1 || got[0].RuleID != gone.ID || got[0].Reason != state.StandDownDeleted || got[0].RuleName != "gone" {
		t.Fatalf("due after deleting a firing rule = %+v", got)
	}
	if err := s.ClearAlertChannelStandDowns(ctx, gone.ID); err != nil {
		t.Fatal(err)
	}

	// A resolve still being retried moves with the rule's stand-down.
	retried := newRule("retried")
	if err := s.RecordAlertChannelResolveRetry(ctx, state.AlertChannelResolveRetry{RuleID: retried.ID, ChannelID: ch.ID, Observed: 1, ResolvedAt: now, NextAttemptAt: now, LastError: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAlertRule(ctx, retried.ID); err != nil {
		t.Fatal(err)
	}
	if got := due(); len(got) != 1 || got[0].RuleID != retried.ID {
		t.Fatalf("due after deleting a rule with a pending resolve = %+v", got)
	}

	t.Run("pre-edit webhook snapshot", func(t *testing.T) {
		live := newRule("webhook live")
		live, err := s.UpdateAlertRule(ctx, live.ID, state.UpdateAlertRuleParams{
			NotifyResolved: new(true), WebhookURL: new("https://example.com/live"), WebhookSecretSealed: new([]byte("live sealed key")),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetAlertRuleState(ctx, live.ID, state.AlertStateFiring, now); err != nil {
			t.Fatal(err)
		}
		changed, err := s.UpdateAlertRule(ctx, live.ID, state.UpdateAlertRuleParams{
			ObserveOnly: new(true), Metric: new(state.AlertMetricErrorRate), Comparison: new(state.AlertAboveBaseline),
			Threshold: new(3.0), Name: new("webhook observation"), EnvironmentScope: new("staging"),
			NotifyResolved: new(false), WebhookURL: new("https://example.com/observation"), WebhookSecretSealed: new([]byte("new sealed key")),
		})
		if err != nil {
			t.Fatal(err)
		}
		notices, err := s.DueAlertWebhookStandDowns(ctx, now.Add(time.Hour), 10)
		if err != nil || len(notices) != 1 {
			t.Fatalf("queued webhook stand-downs=%d err=%v, want 1", len(notices), err)
		}
		notice := notices[0]
		if notice.Rule.ID != live.ID || notice.Rule.Name != live.Name || notice.Rule.WebhookURL != live.WebhookURL ||
			string(notice.Rule.WebhookSecretSealed) != string(live.WebhookSecretSealed) || !notice.QueuedAt.Equal(changed.UpdatedAt) ||
			notice.Rule.EnvironmentScope != live.EnvironmentScope || notice.Rule.Comparison != live.Comparison || notice.Rule.Threshold != live.Threshold {
			t.Fatal("queued webhook did not snapshot the original live rule")
		}
		if err := s.RetryAlertWebhookStandDown(ctx, notice.ID, now.Add(2*time.Hour)); err != nil {
			t.Fatal(err)
		}
		if notices, err := s.DueAlertWebhookStandDowns(ctx, now.Add(time.Hour), 10); err != nil || len(notices) != 0 {
			t.Fatalf("webhook notices=%d before backoff, err=%v", len(notices), err)
		}
		if notices, err := s.DueAlertWebhookStandDowns(ctx, now.Add(3*time.Hour), 10); err != nil || len(notices) != 1 || notices[0].Attempts != 1 {
			t.Fatalf("webhook notices=%d after backoff, err=%v", len(notices), err)
		}
		if err := s.DeleteAlertWebhookStandDown(ctx, notice.ID); err != nil {
			t.Fatal(err)
		}
	})

	checkChannelUpdate(t, ctx, s, ch)
}

func checkChannelUpdate(t *testing.T, ctx context.Context, s standDownStore, ch state.NotificationChannel) {
	t.Helper()
	if err := s.RecordNotificationChannelDelivery(ctx, ch.ID, time.Now().UTC(), "pagerduty returned 400"); err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateNotificationChannel(ctx, state.NotificationChannel{AccountID: ch.AccountID, Name: "taken", Kind: "email", Email: "ops@example.com"}, api.MaxNotificationChannelsPerAccount)
	if err != nil {
		t.Fatal(err)
	}
	taken := other.Name
	if _, err := s.UpdateNotificationChannel(ctx, ch.AccountID, ch.ID, state.UpdateNotificationChannelParams{Name: &taken}); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("rename onto a taken name = %v; want ErrConflict", err)
	}
	name, hint, region := "oncall", "…wxyz", "eu"
	got, err := s.UpdateNotificationChannel(ctx, ch.AccountID, ch.ID, state.UpdateNotificationChannelParams{
		Name: &name, TargetSealed: []byte("new-sealed-key"), TargetHint: &hint, PagerDutyRegion: &region,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != ch.ID || got.Name != "oncall" || string(got.TargetSealed) != "new-sealed-key" || got.TargetHint != hint || got.PagerDutyRegion != "eu" || got.LastError != "" {
		t.Fatalf("updated = %+v; want the new name and destination, the last error cleared", got)
	}
	if _, err := s.UpdateNotificationChannel(ctx, ch.AccountID, "6f0c1d4e-7a52-4c37-9a63-0f6a7b6c1a10", state.UpdateNotificationChannelParams{Name: &name}); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("update of a missing channel = %v; want ErrNotFound", err)
	}
}

func TestMemStoreStandDowns(t *testing.T) {
	m, ctx, acct, _ := alertFixture(t)
	app, _ := seedAlertScopeApp(t, ctx, m, acct.ID)
	checkStandDowns(t, ctx, m, memSampleRule(acct.ID, app.ID))
}

func TestPgStore_StandDowns(t *testing.T) {
	s, ctx := pgStore(t)
	acct, _, _ := seedLiveDeploy(t, s, ctx)
	app, _ := seedAlertScopeApp(t, ctx, s, acct)
	checkStandDowns(t, ctx, s, pgSampleAlertRule(acct, app.ID))
}

func TestPgStore_AlertScopeDeliveryGuard(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	acct, _, _ := seedLiveDeploy(t, s, ctx)
	app, _ := seedAlertScopeApp(t, ctx, s, acct)
	rule := pgSampleAlertRule(acct, app.ID)
	rule.Metric, rule.Comparison, rule.Threshold = state.AlertMetricRequestCount, state.AlertAboveBaseline, 3
	rule.EnvironmentScope, rule.NotifyResolved = "staging", true
	rule, err := s.CreateAlertRule(ctx, rule)
	if err != nil {
		t.Fatal(err)
	}
	pagerDutyChannel := func(name string) state.NotificationChannel {
		t.Helper()
		channel, err := s.CreateNotificationChannel(ctx, state.NotificationChannel{
			AccountID: acct, Name: name, Kind: "pagerduty", PagerDutyRegion: "us", TargetSealed: []byte(name),
		}, api.MaxNotificationChannelsPerAccount)
		if err != nil {
			t.Fatal(err)
		}
		return channel
	}
	original := pagerDutyChannel("original")
	if err := s.SetAlertRuleChannels(ctx, rule.ID, []string{original.ID}); err != nil {
		t.Fatal(err)
	}

	insert := func(key, payload string, test bool) error {
		// The old meterd claims a delivery with this insert and doesn't
		// read the rule's scope. Exercise the database guard directly.
		_, err := pool.Exec(ctx, `
			INSERT INTO alert_deliveries (rule_id, account_id, app_id, idempotency_key, payload, status, observed_value, fired_at, is_test)
			SELECT id, account_id, app_id, $2, $3::jsonb, 'pending', 100, now(), $4 FROM alert_rules WHERE id = $1
		`, rule.ID, key, payload, test)
		return err
	}
	reject := func(key, payload, constraint string) {
		t.Helper()
		err := insert(key, payload, false)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.ConstraintName != constraint {
			t.Fatalf("live insert %s: got %v, want constraint %s", key, err, constraint)
		}
	}
	reject("legacy", `{}`, "alert_deliveries_live_scope")
	reject("other-scope", `{"environment_scope":"production"}`, "alert_deliveries_live_scope")
	if err := insert("explicit-test", `{}`, true); err != nil {
		t.Fatal(err)
	}
	payload := []byte(`{"environment_scope":"staging","event":"alert.fired"}`)
	first := rule.UpdatedAt.Add(time.Minute)
	if _, won, _, err := s.ClaimAlertFire(ctx, rule.ID, "scoped-fire", payload, 100, first); err != nil || !won {
		t.Fatalf("scoped fire: won=%v err=%v", won, err)
	}
	if open, err := s.AlertRuleEpisodeOpen(ctx, rule.ID); err != nil || !open {
		t.Fatalf("claimed episode open=%v err=%v", open, err)
	}
	if tag, err := pool.Exec(ctx, `UPDATE alert_rules SET state = 'ok' WHERE id = $1`, rule.ID); err != nil || tag.RowsAffected() != 0 {
		t.Fatalf("legacy app-wide state update affected %d scoped rules, err=%v", tag.RowsAffected(), err)
	}
	if _, err := s.UpdateAlertRule(ctx, rule.ID, state.UpdateAlertRuleParams{ObserveOnly: new(true)}); err != nil {
		t.Fatal(err)
	}
	reject("observe-only", string(payload), "alert_deliveries_live_scope")
	if _, err := s.UpdateNotificationChannel(ctx, acct, original.ID, state.UpdateNotificationChannelParams{
		TargetSealed: []byte("rotated"), PagerDutyRegion: new("eu"),
	}); err != nil {
		t.Fatal(err)
	}
	alias := pagerDutyChannel("alias")
	if err := s.SetAlertRuleChannels(ctx, rule.ID, []string{alias.ID}); err != nil {
		t.Fatal(err)
	}
	older, err := s.ListPagerDutyObservationStandDownChannels(ctx, rule.ID)
	if err != nil || len(older) != 1 || older[0].ID != original.ID || string(older[0].TargetSealed) != "original" || older[0].PagerDutyRegion != "us" {
		t.Fatalf("expected the old unbound stand-down channel, got %d channels and %v", len(older), err)
	}
	if _, err := s.UpdateAlertRule(ctx, rule.ID, state.UpdateAlertRuleParams{ObserveOnly: new(false)}); err != nil {
		t.Fatal(err)
	}
	second := first.Add(time.Minute)
	_, won, recipients, err := s.ClaimAlertFire(ctx, rule.ID, "new-episode", payload, 100, second)
	if err != nil || !won {
		t.Fatalf("new scoped fire: won=%v err=%v", won, err)
	}
	if recipients.Held.WebhookURL != rule.WebhookURL || !recipients.Held.ChannelIDs[alias.ID] ||
		len(recipients.Channels) != 1 || recipients.Channels[0].ID != alias.ID {
		t.Fatal("the claim should return the alias and defer it and the webhook")
	}
	fires, err := s.DueDeferredAlertFires(ctx, second, 10, false)
	webhook := slices.IndexFunc(fires, func(fire state.AlertDeferredFire) bool { return fire.WebhookURL != "" })
	if err != nil || len(fires) != 2 || webhook < 0 || !fires[webhook].Blocked {
		t.Fatalf("deferred fires=%d err=%v, want the possible alias and a blocked webhook", len(fires), err)
	}
	if started, err := s.StartDeferredAlertFire(ctx, fires[webhook].ID, second, second.Add(time.Minute)); err != nil || started {
		t.Fatalf("blocked webhook started=%v err=%v", started, err)
	}
	notices, err := s.DueAlertWebhookStandDowns(ctx, second, 10)
	if err != nil || len(notices) != 1 {
		t.Fatalf("stand-down notices=%d err=%v", len(notices), err)
	}
	if err := s.DeleteAlertWebhookStandDown(ctx, notices[0].ID); err != nil {
		t.Fatal(err)
	}
	if started, err := s.StartDeferredAlertFire(ctx, fires[webhook].ID, second, second.Add(time.Minute)); err != nil || !started {
		t.Fatalf("unblocked webhook started=%v err=%v", started, err)
	}
	if _, err := s.UpdateAlertRule(ctx, rule.ID, state.UpdateAlertRuleParams{ObserveOnly: new(true)}); err != nil {
		t.Fatal(err)
	}
	notices, err = s.DueAlertWebhookStandDowns(ctx, second.Add(time.Minute), 10)
	if err != nil || len(notices) != 1 {
		t.Fatalf("stand-down notices after dispatch starts=%d err=%v", len(notices), err)
	}
	// App-wide rules match a legacy claim's empty payload. Even then, the
	// evaluator must understand the pending handoff before claiming a fire.
	if _, err := s.UpdateAlertRule(ctx, rule.ID, state.UpdateAlertRuleParams{EnvironmentScope: new("")}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateAlertRule(ctx, rule.ID, state.UpdateAlertRuleParams{ObserveOnly: new(false)}); err != nil {
		t.Fatal(err)
	}
	reject("legacy-unscoped", "{}", "alert_deliveries_live_handoff")
	if err := insert("unscoped-explicit-test", "{}", true); err != nil {
		t.Fatal(err)
	}
	if _, won, _, err := s.ClaimAlertFire(ctx, rule.ID, "handoff-aware-unscoped", nil, 100, second.Add(time.Minute)); err != nil || !won {
		t.Fatalf("handoff-aware app-wide fire: won=%v err=%v", won, err)
	}

}

type anomalyChannelRoutingStore interface {
	standDownStore
	DeleteNotificationChannel(context.Context, string, string) error
	DeleteAlertChannelStandDown(context.Context, string, string) error
}

func checkAnomalyPagerDutyRoutingChange(t *testing.T, s anomalyChannelRoutingStore, ctx context.Context, template state.AlertRule) {
	t.Helper()
	addChannel := func(name, key string) state.NotificationChannel {
		t.Helper()
		channel, err := s.CreateNotificationChannel(ctx, state.NotificationChannel{
			AccountID: template.AccountID, Name: name, Kind: "pagerduty", TargetSealed: []byte(key), PagerDutyRegion: "us",
		}, api.MaxNotificationChannelsPerAccount)
		if err != nil {
			t.Fatal(err)
		}
		return channel
	}
	first, second := addChannel("first-service", "first-sealed-key"), addChannel("second-service", "second-sealed-key")
	template.Name, template.Comparison, template.Threshold = "Anomaly routed to PagerDuty", state.AlertAboveBaseline, 3
	rule, err := s.CreateAlertRule(ctx, template)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetAlertRuleChannels(ctx, rule.ID, []string{first.ID}); err != nil {
		t.Fatal(err)
	}
	at := rule.UpdatedAt.Add(time.Second)
	for _, next := range []state.AlertState{state.AlertStateFiring, state.AlertStateDegraded} {
		if _, err := s.SetAlertRuleState(ctx, rule.ID, next, at); err != nil {
			t.Fatal(err)
		}
		at = at.Add(time.Second)
	}
	var incidents *state.PagerDutyOpenIncidentsError
	rotation := state.UpdateNotificationChannelParams{TargetSealed: []byte("rotated"), TargetHint: new("rotated")}
	if _, err := s.UpdateNotificationChannel(ctx, template.AccountID, first.ID, rotation); !errors.As(err, &incidents) {
		t.Fatalf("rotated channel used by an open degraded episode: %v", err)
	}
	routes := []string{second.ID}
	if _, err := s.UpdateAlertRule(ctx, rule.ID, state.UpdateAlertRuleParams{ChannelIDs: &routes}); err != nil {
		t.Fatal(err)
	}
	notices, err := s.DueAlertChannelStandDowns(ctx, at, 10)
	if err != nil || len(notices) != 1 || notices[0].ChannelID != first.ID ||
		notices[0].Reason != state.StandDownRouteChanged || string(notices[0].PagerDutyTargetSealed) != "first-sealed-key" {
		t.Fatalf("old service did not retain its terminal notice: %+v err=%v", notices, err)
	}
	if err := s.DeleteNotificationChannel(ctx, template.AccountID, first.ID); !errors.As(err, &incidents) {
		t.Fatalf("deleted channel before its terminal notification: %v", err)
	}
	if err := s.DeleteAlertChannelStandDown(ctx, rule.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteNotificationChannel(ctx, template.AccountID, first.ID); err != nil {
		t.Fatalf("channel could not be deleted after its terminal notification: %v", err)
	}
}

func TestMemStoreAnomalyPagerDutyRoutingChange(t *testing.T) {
	s, ctx, acct, app := alertFixture(t)
	checkAnomalyPagerDutyRoutingChange(t, s, ctx, memSampleRule(acct.ID, app.ID))
}

func TestPgStore_AnomalyPagerDutyRoutingChange(t *testing.T) {
	s, ctx := pgStore(t)
	acct, app, _ := seedLiveDeploy(t, s, ctx)
	checkAnomalyPagerDutyRoutingChange(t, s, ctx, pgSampleAlertRule(acct, app))
}

func TestPgStore_AbandonedAnomalyDeliverySettlesAtomically(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	account, app, _ := seedLiveDeploy(t, s, ctx)
	input := pgSampleAlertRule(account, app)
	input.Comparison, input.Threshold = state.AlertAboveBaseline, 3
	rule, err := s.CreateAlertRule(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	firedAt := rule.UpdatedAt.Add(time.Minute).Truncate(time.Microsecond)
	if ok, err := s.RecordAlertAnomalyEvaluation(ctx, rule, firedAt, api.AlertAnomalyEvaluation{}); err != nil || !ok {
		t.Fatalf("record anomaly: accepted=%v err=%v", ok, err)
	}
	deliveryID, claimed, _, err := s.ClaimAlertFire(state.WithAlertFireEvaluation(ctx, rule, true, time.Time{}),
		rule.ID, rule.ID+":abandoned", nil, 12, firedAt)
	if err != nil || !claimed {
		t.Fatalf("claim fire: accepted=%v err=%v", claimed, err)
	}
	now := firedAt.Add(api.AlertChannelResolveRetryWindow + time.Minute)
	due, err := s.DueDeferredAlertFires(ctx, now, 10, true)
	if err != nil || len(due) != 1 {
		t.Fatalf("due=%+v err=%v", due, err)
	}
	if _, err := pool.Exec(ctx, "ALTER TABLE alert_deliveries ADD CONSTRAINT test_reject_failed CHECK (status <> 'failed')"); err != nil {
		t.Fatal(err)
	}
	if failed, err := s.FinishDeferredAlertFire(ctx, due[0].ID, now, time.Time{}, "expired", nil); err == nil || failed != "" {
		t.Fatalf("injected ledger write failure: settled=%v err=%v", failed, err)
	}
	retry, err := s.DueDeferredAlertFires(ctx, now, 10, true)
	if err != nil || len(retry) != 1 || retry[0].ID != due[0].ID {
		t.Fatalf("ledger failure erased its queue entry: due=%+v err=%v", retry, err)
	}
	if _, err := pool.Exec(ctx, "ALTER TABLE alert_deliveries DROP CONSTRAINT test_reject_failed"); err != nil {
		t.Fatal(err)
	}
	if failed, err := s.FinishDeferredAlertFire(ctx, retry[0].ID, now, time.Time{}, "expired", nil); err != nil || failed != state.AlertDeliveryFailed {
		t.Fatalf("retry did not settle abandoned delivery: settled=%v err=%v", failed, err)
	}
	deliveries, err := s.ListAlertDeliveriesForRule(ctx, rule.ID, 1, false)
	if err != nil || len(deliveries) != 1 || deliveries[0].ID != deliveryID ||
		deliveries[0].Status != state.AlertDeliveryFailed || deliveries[0].LastError != "expired" {
		t.Fatalf("terminal ledger=%+v err=%v", deliveries, err)
	}
	if due, err := s.DueDeferredAlertFires(ctx, now, 10, true); err != nil || len(due) != 0 {
		t.Fatalf("settled queue entry still due: due=%+v err=%v", due, err)
	}
}

func TestPgStore_AnomalyLegacyWebhookStandDownCapturesEpisode(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	account, app, _ := seedLiveDeploy(t, s, ctx)
	input := pgSampleAlertRule(account, app)
	input.Metric, input.Comparison, input.Threshold = state.AlertMetricRequestCount, state.AlertAboveBaseline, 3
	input.NotifyResolved = true
	rule, err := s.CreateAlertRule(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	fireAt := rule.UpdatedAt.Add(time.Minute)
	deliveryID, won, _, err := s.ClaimAlertFire(ctx, rule.ID, rule.ID+":legacy-stand-down", nil, 400, fireAt)
	if err != nil || !won {
		t.Fatalf("fire claim: won=%v err=%v", won, err)
	}
	if err := s.UpdateAlertDeliveryStatus(ctx, deliveryID, state.AlertDeliveryDelivered, 1, 200, "", &fireAt); err != nil {
		t.Fatal(err)
	}
	at := fireAt.Add(time.Minute)
	// The previous apid inserts the pre-edit route without the new metadata.
	var noticeID string
	if err := pool.QueryRow(ctx, `INSERT INTO alert_webhook_stand_downs
		(rule_id, app_id, rule_name, metric, comparison, threshold, window_spec, environment_scope,
		 webhook_url, webhook_secret_sealed, queued_at, next_attempt_at)
		SELECT id, app_id, name, metric, comparison, threshold, window_spec, environment_scope,
		       webhook_url, webhook_secret_sealed, $2, $2 FROM alert_rules WHERE id = $1
		RETURNING id`, rule.ID, at).Scan(&noticeID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetAlertRuleState(ctx, rule.ID, state.AlertStateOk, at); err != nil {
		t.Fatal(err)
	}
	secret, leased, err := s.LeaseAlertWebhookStandDown(ctx, noticeID, at, at.Add(time.Minute))
	if err != nil || !leased || !slices.Equal(secret, input.WebhookSecretSealed) {
		t.Fatalf("legacy notice: leased=%v original credential=%v err=%v", leased, slices.Equal(secret, input.WebhookSecretSealed), err)
	}
	next := at.Add(2 * time.Minute)
	if err := s.FinishAlertWebhookStandDown(ctx, noticeID, at.Add(time.Minute), next, false); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAlertRule(ctx, rule.ID); err != nil {
		t.Fatal(err)
	}
	secret, leased, err = s.LeaseAlertWebhookStandDown(ctx, noticeID, next, next.Add(time.Minute))
	if err != nil || !leased || !slices.Equal(secret, input.WebhookSecretSealed) {
		t.Fatalf("deletion lost the acknowledged legacy recovery: leased=%v original credential=%v err=%v", leased, slices.Equal(secret, input.WebhookSecretSealed), err)
	}
}

func TestPgStore_AnomalyStandDownLeases(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	accountID, appID, _ := seedLiveDeploy(t, s, ctx)
	input := pgSampleAlertRule(accountID, appID)
	input.Comparison = state.AlertAboveBaseline
	input.Metric = state.AlertMetricRequestCount
	input.Threshold = 3
	input.NotifyResolved = true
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
	recordEvaluation := func(rule state.AlertRule, tick, now time.Time, want bool) {
		t.Helper()
		accepted, err := s.RecordAlertAnomalyEvaluation(state.WithAlertObservationSchedule(ctx, tick),
			rule, now, api.AlertAnomalyEvaluation{})
		if err != nil || accepted != want {
			t.Fatalf("record at %v: accepted=%v err=%v, want %v", now, accepted, err, want)
		}
	}
	read := func() state.AlertRule {
		t.Helper()
		r, err := s.AlertRuleByID(ctx, rule.ID)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	fireAt := rule.UpdatedAt.Add(time.Minute).Truncate(time.Second)
	recordEvaluation(rule, fireAt, fireAt, true)
	recordEvaluation(read(), fireAt, fireAt.Add(time.Second), false)
	fireCtx := state.WithAlertFireEvaluation(ctx, rule, true, fireAt.Add(2*time.Minute))
	deliveryID, won, recipients, err := s.ClaimAlertFire(fireCtx, rule.ID, "first-fire-before-pause", nil, 400, fireAt)
	if err != nil || !won || len(recipients.Ready) != 2 {
		t.Fatalf("initial fire: won=%v recipients=%+v err=%v", won, recipients, err)
	}
	rule, err = s.UpdateAlertRule(ctx, rule.ID, state.UpdateAlertRuleParams{Enabled: new(false)})
	if err != nil {
		t.Fatal(err)
	}
	pauseAt := fireAt.Add(time.Minute)
	closed, notice, err := s.StandDownAlertAnomaly(ctx, rule, state.StandDownDisabled, pauseAt)
	if err != nil || !closed || notice == nil {
		t.Fatalf("pause: closed=%v notice present=%v err=%v", closed, notice != nil, err)
	}
	if rows, err := s.DueAlertChannelStandDowns(ctx, pauseAt, 10); err != nil || len(rows) != 0 {
		t.Fatalf("in-flight fire allowed a channel stand-down: %+v, %v", rows, err)
	}
	var previousDue int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM alert_channel_stand_downs WHERE rule_id = $1 AND next_attempt_at <= $2",
		rule.ID, pauseAt).Scan(&previousDue); err != nil || previousDue != 0 {
		t.Fatalf("previous meterd could poll an in-flight stand-down: due=%d err=%v", previousDue, err)
	}
	if _, err := pool.Exec(ctx, "DELETE FROM alert_channel_stand_downs WHERE rule_id = $1 AND channel_id = $2", rule.ID, channel.ID); err != nil {
		t.Fatal(err)
	}

	if _, leased, err := s.LeaseAlertWebhookStandDown(ctx, notice.ID, pauseAt, pauseAt.Add(time.Minute)); err != nil || leased {
		t.Fatalf("in-flight fire allowed a webhook stand-down: leased=%v err=%v", leased, err)
	}
	retryAt := fireAt.Add(3 * time.Minute)
	noReceiptUntil := retryAt.Add(time.Minute)
	if secret, leased, err := s.LeaseAlertWebhookStandDown(ctx, notice.ID, retryAt, noReceiptUntil); err != nil || !leased || secret != nil {
		t.Fatalf("undelivered fire exposed recovery credentials: leased=%v secret present=%v err=%v", leased, secret != nil, err)
	}
	if err := s.UpdateAlertDeliveryStatus(ctx, deliveryID, state.AlertDeliveryDelivered, 1, 200, "", &retryAt); err != nil {
		t.Fatal(err)
	}
	retryAt = noReceiptUntil
	rotated := []byte("rotated-secret")
	if _, err := s.UpdateAlertRule(ctx, rule.ID, state.UpdateAlertRuleParams{WebhookSecretSealed: &rotated, Enabled: new(true)}); err != nil {
		t.Fatal(err)
	}
	secret, leased, err := s.LeaseAlertWebhookStandDown(ctx, notice.ID, retryAt, retryAt.Add(time.Minute))
	if err != nil || !leased || !slices.Equal(secret, rotated) {
		t.Fatalf("leased stale webhook credential: leased=%v current=%v err=%v", leased, slices.Equal(secret, rotated), err)
	}
	channelNotices, err := s.DueAlertChannelStandDowns(ctx, retryAt, 10)
	if err != nil || len(channelNotices) != 1 {
		t.Fatalf("channel stand-downs: %+v, %v", channelNotices, err)
	}
	standDown := channelNotices[0]
	leaseUntil := retryAt.Add(time.Minute)
	if ok, err := s.LeaseAlertChannelStandDown(ctx, standDown, retryAt, leaseUntil); err != nil || !ok {
		t.Fatalf("first channel lease: leased=%v err=%v", ok, err)
	}
	if ok, err := s.LeaseAlertChannelStandDown(ctx, standDown, retryAt, leaseUntil); err != nil || ok {
		t.Fatalf("duplicate channel lease: leased=%v err=%v", ok, err)
	}
	rule = read()
	recordEvaluation(rule, retryAt, retryAt, true)
	resumeCtx := state.WithAlertFireEvaluation(ctx, rule, true, retryAt.Add(2*time.Minute))
	_, won, recipients, err = s.ClaimAlertFire(resumeCtx, rule.ID, "next-fire-after-resume", nil, 400, retryAt)
	if err != nil || !won || len(recipients.Ready) != 0 || !recipients.Held.ChannelIDs[channel.ID] || recipients.Held.WebhookURL != input.WebhookURL {
		t.Fatalf("resumed fire bypassed a terminal notice: won=%v recipients=%+v err=%v", won, recipients, err)
	}
	if err := s.FinishAlertChannelStandDown(ctx, standDown, leaseUntil, time.Time{}, "", true); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishAlertWebhookStandDown(ctx, notice.ID, leaseUntil, time.Time{}, true); err != nil {
		t.Fatal(err)
	}
}

func TestPgStore_AnomalyDeletePreservesFireLease(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	accountID, appID, _ := seedLiveDeploy(t, s, ctx)
	input := pgSampleAlertRule(accountID, appID)
	input.Metric, input.Comparison, input.Threshold = state.AlertMetricRequestCount, state.AlertAboveBaseline, 3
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
	fireAt := rule.UpdatedAt.Add(time.Second).Truncate(time.Microsecond)
	if ok, err := s.RecordAlertAnomalyEvaluation(ctx, rule, fireAt, api.AlertAnomalyEvaluation{}); err != nil || !ok {
		t.Fatalf("record evaluation: ok=%v err=%v", ok, err)
	}
	until := fireAt.Add(2 * time.Minute)
	fireCtx := state.WithAlertFireEvaluation(ctx, rule, true, until)
	if _, won, _, err := s.ClaimAlertFire(fireCtx, rule.ID, "fire-before-delete", nil, 400, fireAt); err != nil || !won {
		t.Fatalf("fire before deletion: won=%v err=%v", won, err)
	}
	if err := s.DeleteAlertRule(ctx, rule.ID); err != nil {
		t.Fatal(err)
	}
	var outstanding *state.PagerDutyOpenIncidentsError
	if err := s.DeleteNotificationChannel(ctx, accountID, channel.ID); !errors.As(err, &outstanding) {
		t.Fatalf("channel deletion with queued final recovery: %v", err)
	}
	if _, err := pool.Exec(ctx, "DELETE FROM notification_channels WHERE id = $1", channel.ID); err == nil {
		t.Fatal("previous API channel deletion bypassed the recovery fence")
	}
	before, err := s.DueAlertChannelStandDowns(ctx, until.Add(-time.Second), 10)
	if err != nil || len(before) != 0 {
		t.Fatalf("deleted rule resolved before fire lease ended: notices=%v err=%v", before, err)
	}
	after, err := s.DueAlertChannelStandDowns(ctx, until, 10)
	if err != nil || len(after) != 1 || after[0].RuleID != rule.ID || after[0].Reason != state.StandDownDeleted ||
		!slices.Equal(after[0].PagerDutyTargetSealed, channel.TargetSealed) {
		t.Fatalf("expected a snapshotted terminal notice after the fire lease: notices=%v err=%v", after, err)
	}
	lease := until.Add(time.Minute)
	if leased, err := s.LeaseAlertChannelStandDown(ctx, after[0], until, lease); err != nil || !leased {
		t.Fatalf("lease final recovery: leased=%v err=%v", leased, err)
	}
	if err := s.FinishAlertChannelStandDown(ctx, after[0], lease, time.Time{}, "", true); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteNotificationChannel(ctx, accountID, channel.ID); err != nil {
		t.Fatalf("delete channel after final recovery: %v", err)
	}
}
