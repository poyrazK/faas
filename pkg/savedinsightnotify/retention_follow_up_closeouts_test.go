package savedinsightnotify_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/savedinsightnotify"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

type retentionFollowUpNoticeSender struct {
	messages map[string][]alertchannels.Message
	retryID  string
	onSend   func()
}

func (s *retentionFollowUpNoticeSender) SendToChannels(_ context.Context, channels []state.NotificationChannel, message alertchannels.Message, _ time.Time) (int, int) {
	if s.onSend != nil {
		s.onSend()
	}
	delivered := 0
	for _, channel := range channels {
		s.messages[channel.ID] = append(s.messages[channel.ID], message)
		if channel.ID != s.retryID || len(s.messages[channel.ID]) > 1 {
			delivered++
		}
	}
	return len(channels), delivered
}

// settleCheckingStore fails settles on a cancelled context, as Postgres does,
// and counts those failures.
type settleCheckingStore struct {
	MemStore *state.MemStore
	failed   int
}

func (s *settleCheckingStore) SettleRetentionFollowUpNotification(ctx context.Context, notice state.RetentionFollowUpNotification, outcome state.RetentionFollowUpNotificationOutcome) error {
	if err := ctx.Err(); err != nil {
		s.failed++
		return err
	}
	return s.MemStore.SettleRetentionFollowUpNotification(ctx, notice, outcome)
}

func TestRetentionFollowUpNotifiesOnlyMissedTargetsAndRetriesOnlyFailedChannels(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	account, err := store.CreateAccount(ctx, "notice@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "shop"})
	if err != nil {
		t.Fatal(err)
	}
	env, err := store.ProjectEnvironmentBySlug(ctx, account.ID, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	var channelIDs []string
	for _, name := range []string{"Product team", "Retention team"} {
		channel, err := store.CreateNotificationChannel(ctx, state.NotificationChannel{AccountID: account.ID, Name: name, Kind: alertchannels.KindSlack}, 10)
		if err != nil {
			t.Fatal(err)
		}
		channelIDs = append(channelIDs, channel.ID)
	}
	var members []string
	for _, name := range []string{"returned", "missed"} {
		customer, _, err := store.CreatePlatformTenant(ctx, account.ID, name, name, 100)
		if err != nil {
			t.Fatal(err)
		}
		members = append(members, customer.ID)
	}
	start := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	clock := start.AddDate(0, 0, 14)
	report, err := store.CreateSavedInsight(ctx, state.SavedInsight{AccountID: account.ID, EnvironmentID: env.ID, Key: "checkout",
		Name: "Checkout retention", Kind: api.SavedInsightKindRetention, ChannelIDs: channelIDs,
		Query: []byte(`{}`), AlertComparison: api.SavedInsightAlertRetentionPeriodDrop}, 10)
	if err != nil {
		t.Fatal(err)
	}
	alertID := uuid.NewString()
	alert := &api.RetentionAlertSnapshot{ID: alertID, OccurredAt: start}
	if applied, err := store.SettleSavedInsight(ctx, state.SavedInsightSettle{ID: report.ID, ClaimedUpdatedAt: report.UpdatedAt,
		Now: start, AlertState: state.SavedInsightFiring, RetentionAlert: alert}); err != nil || !applied {
		t.Fatalf("save alert = %t, %v", applied, err)
	}
	save := func(name string, target int, notify bool) state.SavedAccountCohort {
		t.Helper()
		raw, err := json.Marshal(api.InsightSavedAccountCohortSource{RetentionFollowUp: &api.InsightRetentionFollowUpCohortSource{
			AlertID: alertID, ReportKey: report.Key, AlertAt: start, FollowUpDays: 14,
			ReturnStep: api.InsightStepRequest{Event: "paid"}, TargetReturnRateBPS: &target, NotifyIfTargetMissed: notify,
		}})
		if err != nil {
			t.Fatal(err)
		}
		cohort, err := store.CreateSavedAccountCohort(ctx, account.ID, state.SavedAccountCohort{
			EnvironmentID: env.ID, Name: name, Source: raw, CapturedAt: start,
		}, members, api.AnalyticsCohortsMaxPerEnvironment)
		if err != nil {
			t.Fatal(err)
		}
		return cohort
	}
	missed := save("Checkout follow-up", 7500, true)
	save("Target met", 5000, true)
	save("Notifications off", 7500, false)
	track := func(member string) {
		t.Helper()
		if ingested, err := store.IngestFlagEvents(ctx, state.FlagEventIngest{
			Scope:     state.FeatureFlagScope{AccountID: account.ID, ProjectID: project.ID, EnvironmentID: env.ID},
			Analytics: true, Quota: 100, MaxNames: 10, MaxPropertyKeys: 10, Now: clock,
			Events: []state.FlagConversionEvent{{CustomerID: member, Name: "paid", At: start.Add(time.Hour)}},
		}); err != nil || ingested.Accepted != 1 {
			t.Fatalf("ingest = %+v, %v", ingested, err)
		}
	}
	track(members[0])
	sender := &retentionFollowUpNoticeSender{messages: make(map[string][]alertchannels.Message), retryID: channelIDs[1]}
	settling := &settleCheckingStore{MemStore: store}
	runner := &savedinsightnotify.Runner{Store: statetest.NewMem(settling), Channels: sender, DashboardBaseURL: "https://gregale.example", Now: func() time.Time { return clock }}
	runNotices := func() {
		t.Helper()
		if err := runner.RunRetentionFollowUpNotificationsOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	runNotices()
	if len(sender.messages) != 0 {
		t.Fatal("notified before closeout")
	}
	if err := runner.RunRetentionFollowUpCloseoutsOnce(ctx); err != nil {
		t.Fatal(err)
	}
	// The worker stops right after the first send; its outcome is still
	// recorded, so the message is not claimed and sent again.
	stopping, stop := context.WithCancel(ctx)
	sender.onSend = stop
	_ = runner.RunRetentionFollowUpNotificationsOnce(stopping)
	sender.onSend = nil
	if settling.failed != 0 {
		t.Fatalf("settles failed on shutdown: %d", settling.failed)
	}
	runNotices()
	runNotices()
	for _, id := range channelIDs {
		messages := sender.messages[id]
		if len(messages) != 1 {
			t.Fatalf("initial deliveries for %s = %d", id, len(messages))
		}
		link, err := url.Parse(messages[0].DashboardURL)
		if err != nil || link.Path != "/dashboard/projects/shop" || link.Query().Get("retentionCohort") != missed.ID ||
			link.Query().Get("env") != env.Slug || link.Query().Has("report") ||
			!strings.Contains(messages[0].Summary, "1 of 2 saved accounts returned in 14 days (50.0%). The return target was 75%.") {
			t.Fatalf("missed target notice = %+v (%v)", messages[0], err)
		}
	}
	clock = clock.Add(time.Minute)
	track(members[1])
	runNotices()
	runNotices()
	retried := sender.messages[channelIDs[1]]
	if len(sender.messages[channelIDs[0]]) != 1 || len(retried) != 2 ||
		retried[0].IdempotencyKey != retried[1].IdempotencyKey || retried[0].Summary != retried[1].Summary ||
		retried[0].IdempotencyKey == sender.messages[channelIDs[0]][0].IdempotencyKey {
		t.Fatalf("retry did not preserve the frozen result and channel identity: %+v", sender.messages)
	}
}

func TestRetentionFollowUpCloseoutFreezesCountsAtWindowEnd(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	account, err := store.CreateAccount(ctx, "retention-closeout@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "shop"})
	if err != nil {
		t.Fatal(err)
	}
	env, err := store.ProjectEnvironmentBySlug(ctx, account.ID, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, name := range []string{"returned", "missed"} {
		customer, _, err := store.CreatePlatformTenant(ctx, account.ID, name, name, 100)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, customer.ID)
	}
	start := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 14)
	clock := end.Add(-time.Microsecond)
	target := 5_001
	save := func(name, alertID string, from time.Time) state.SavedAccountCohort {
		t.Helper()
		source, err := json.Marshal(api.InsightSavedAccountCohortSource{RetentionFollowUp: &api.InsightRetentionFollowUpCohortSource{
			AlertID: alertID, AlertAt: from, FollowUpDays: 14, TargetReturnRateBPS: &target,
			ReturnStep: api.InsightStepRequest{Event: "paid", Where: map[string]string{"outcome": "settled"}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		cohort, err := store.CreateSavedAccountCohort(ctx, account.ID, state.SavedAccountCohort{
			EnvironmentID: env.ID, Name: name, Source: source, CapturedAt: clock,
		}, ids, api.AnalyticsCohortsMaxPerEnvironment)
		if err != nil {
			t.Fatal(err)
		}
		return cohort
	}
	alertID := uuid.NewString()
	cohort := save("Mobile follow-up", alertID, start)
	track := func(id string, at time.Time) {
		t.Helper()
		result, err := store.IngestFlagEvents(ctx, state.FlagEventIngest{
			Scope:     state.FeatureFlagScope{AccountID: account.ID, ProjectID: project.ID, EnvironmentID: env.ID},
			Analytics: true, Quota: 100, MaxNames: 10, MaxPropertyKeys: 10, Now: clock,
			Events: []state.FlagConversionEvent{{CustomerID: id, Name: "paid", At: at, Properties: map[string]string{"outcome": "settled"}}},
		})
		if err != nil || result.Accepted != 1 {
			t.Fatalf("ingest = %+v, %v", result, err)
		}
	}
	track(ids[0], start)
	runner := &savedinsightnotify.Runner{Store: store, Now: func() time.Time { return clock }}
	run := func() {
		t.Helper()
		if err := runner.RunRetentionFollowUpCloseoutsOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	run()
	if _, err := store.GetRetentionFollowUpCloseout(ctx, env.ID, cohort.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("early lookup = %v", err)
	}
	pending, err := store.ListRetentionAlertFollowUps(ctx, env.ID, "", alertID)
	if err != nil || len(pending) != 1 || pending[0].Result != nil || !pending[0].Until.Equal(end) ||
		pending[0].TargetReturnRateBPS == nil || *pending[0].TargetReturnRateBPS != target {
		t.Fatalf("pending follow-up = %+v, %v", pending, err)
	}
	clock = end.Add(time.Minute)
	track(ids[1], end)
	run()
	saved, err := store.GetRetentionFollowUpCloseout(ctx, env.ID, cohort.ID)
	if err != nil || saved.Status != "complete" || saved.FinalizedAt == nil || !saved.FinalizedAt.Equal(clock) ||
		!saved.ObservedUntil.Equal(end) || saved.Accounts != 2 || saved.Available == nil || *saved.Available != 2 ||
		saved.Returned == nil || *saved.Returned != 1 || saved.TargetVerdict != api.RetentionFollowUpTargetMissed ||
		saved.TargetReturnRateBPS == nil || *saved.TargetReturnRateBPS != target {
		t.Fatalf("closeout = %+v, %v", saved, err)
	}
	clock = clock.Add(time.Minute)
	track(ids[1], end.Add(-time.Microsecond))
	expired := save("History expired before closeout", uuid.NewString(), clock)
	clock = clock.AddDate(0, 0, 100)
	run()
	linked, err := store.ListRetentionAlertFollowUps(ctx, env.ID, "", alertID)
	if err != nil || len(linked) != 1 || linked[0].Result == nil || linked[0].Result.Returned == nil ||
		*linked[0].Result.Returned != 1 || !linked[0].Result.FinalizedAt.Equal(*saved.FinalizedAt) ||
		linked[0].Result.TargetVerdict != api.RetentionFollowUpTargetMissed {
		t.Fatalf("late return or replay changed the saved result: %+v, %v", linked, err)
	}
	unavailable, err := store.GetRetentionFollowUpCloseout(ctx, env.ID, expired.ID)
	if err != nil || unavailable.Status != "unavailable" || unavailable.FinalizedAt == nil || unavailable.Returned != nil ||
		unavailable.TargetVerdict != api.RetentionFollowUpTargetUnavailable {
		t.Fatalf("expired closeout = %+v, %v", unavailable, err)
	}
	if _, err := store.GetRetentionFollowUpCloseout(ctx, uuid.NewString(), cohort.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("foreign environment lookup = %v", err)
	}
}
