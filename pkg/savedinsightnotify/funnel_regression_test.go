package savedinsightnotify_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/cursor"
	"github.com/onebox-faas/faas/pkg/savedinsightnotify"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

type regressionReleaseStore struct {
	MemStore *state.MemStore
	list     func(context.Context, string, string, string, cursor.Key, int) ([]api.ProjectReleaseActivation, error)
}

func (s regressionReleaseStore) ListProjectReleaseActivationEvents(ctx context.Context, account, project, environment string, before cursor.Key, limit int) ([]api.ProjectReleaseActivation, error) {
	return s.list(ctx, account, project, environment, before, limit)
}

func TestFunnelRegressionAlert(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	account, err := store.CreateAccount(ctx, "regression@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "shop"})
	if err != nil {
		t.Fatal(err)
	}
	env, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: account.ID, ProjectID: project.ID, Slug: "staging"})
	if err != nil {
		t.Fatal(err)
	}
	channel, err := store.CreateNotificationChannel(ctx, state.NotificationChannel{AccountID: account.ID, Name: "product", Kind: "slack"}, 10)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	currentEntry, previousEntry := now.Add(-26*time.Hour), now.Add(-74*time.Hour)
	track := func(events ...state.FlagConversionEvent) {
		t.Helper()
		_, err := store.IngestFlagEvents(ctx, state.FlagEventIngest{
			Scope:     state.FeatureFlagScope{AccountID: account.ID, ProjectID: project.ID, EnvironmentID: env.ID},
			Analytics: true, Quota: 1_000_000, MaxNames: 100, MaxPropertyKeys: 100, Now: now, Events: events,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	seed := func(prefix string, at time.Time, entrants, converted int) string {
		t.Helper()
		var delayed string
		for i := 0; i < entrants; i++ {
			key := fmt.Sprintf("%s-%d", prefix, i)
			customer, _, err := store.CreatePlatformTenant(ctx, account.ID, key, key, 1000)
			if err != nil {
				t.Fatal(err)
			}
			device := "desktop"
			if prefix != "extra" && i < 12 {
				device = "mobile"
			}
			track(state.FlagConversionEvent{CustomerID: customer.ID, Name: "signup", At: at,
				Properties: map[string]string{"source": "web", "device": device}})
			if i < 15 {
				track(state.FlagConversionEvent{CustomerID: customer.ID, Name: "setup", At: at.Add(time.Hour)})
			}
			if i < converted {
				// Both conversions occur after their entry periods closed.
				track(state.FlagConversionEvent{CustomerID: customer.ID, Name: "active", At: at.Add(3 * time.Hour)})
			}
			if i == converted {
				delayed = customer.ID
			}
		}
		return delayed
	}
	seed("previous", previousEntry, 20, 10)
	completion := seed("current", currentEntry, 19, 9)
	seed("immature", now.Add(-time.Hour), 1, 0)

	req := api.SavedInsightRequest{Kind: "funnel", Key: "activation", Name: "Activation funnel", RangeDays: 2, Digest: "daily",
		Funnel: &api.InsightFunnelRequest{Window: "24h", Steps: []api.InsightStepRequest{
			{Event: "signup", Where: map[string]string{"source": "web"}}, {Event: "setup"}, {Event: "active"},
		}},
		Alert: &api.SavedInsightAlert{
			Comparison: api.SavedInsightAlertPreviousPeriodDrop, Threshold: 0.05, MinEntrants: 20, SegmentProperty: "device",
		}, ChannelIDs: []string{channel.ID}}
	query, err := insights.NormalizeSaved(&req, 90)
	if err != nil {
		t.Fatal(err)
	}
	due := now.Add(-time.Minute)
	report, err := store.CreateSavedInsight(ctx, state.SavedInsight{AccountID: account.ID, EnvironmentID: env.ID, Key: req.Key,
		Name: req.Name, Kind: req.Kind, Query: query, RangeDays: req.RangeDays, Digest: req.Digest, AlertComparison: req.Alert.Comparison,
		AlertThreshold: req.Alert.Threshold, AlertMinEntrants: req.Alert.MinEntrants, AlertSegmentProperty: req.Alert.SegmentProperty, ChannelIDs: req.ChannelIDs,
		NextDigestAt: &due, NextCheckAt: &due}, 10)
	if err != nil {
		t.Fatal(err)
	}
	firingCutoff := now.Add(api.SavedInsightAlertInterval)
	previousFrom := firingCutoff.Add(-5 * 24 * time.Hour)
	beforeCutoff := api.ProjectReleaseActivation{ID: uuid.NewString(), ReleaseID: uuid.NewString(), RecordedAt: previousFrom}
	rollback := api.ProjectReleaseActivation{
		ID: uuid.NewString(), ReleaseID: uuid.NewString(), RollbackSourceReleaseID: beforeCutoff.ReleaseID,
		RecordedAt: firingCutoff.Add(-3 * time.Hour),
	}
	laterRelease := api.ProjectReleaseActivation{ID: uuid.NewString(), ReleaseID: uuid.NewString(), RecordedAt: firingCutoff}
	releaseReads := 0
	releases := regressionReleaseStore{MemStore: store, list: func(_ context.Context, accountID, projectID, environment string, before cursor.Key, _ int) ([]api.ProjectReleaseActivation, error) {
		releaseReads++
		if accountID != account.ID || projectID != project.ID || environment != env.Slug ||
			before.ID != uuid.Nil.String() || !before.CreatedAt.Equal(now) {
			t.Fatalf("release lookup account=%q project=%q environment=%q before=%+v", accountID, projectID, environment, before)
		}
		return []api.ProjectReleaseActivation{
			laterRelease, rollback, beforeCutoff,
			{ID: uuid.NewString(), ReleaseID: uuid.NewString(), RecordedAt: previousFrom.Add(-time.Hour)},
		}, nil
	}}
	sender := &fakeSender{}
	runner := &savedinsightnotify.Runner{Store: statetest.NewMem(releases), Channels: sender, DashboardBaseURL: "https://gregale.test", Now: func() time.Time { return now }}
	run := func() []sent {
		t.Helper()
		if n, err := runner.RunOnce(ctx); err != nil || n != 1 {
			t.Fatalf("scheduled runs = %d, %v", n, err)
		}
		now = now.Add(api.SavedInsightAlertInterval)
		return sender.take()
	}
	if got := run(); len(got) != 1 || got[0].event != alertchannels.EventDigest || strings.Contains(got[0].dashboardURL, "funnelAlert") {
		t.Fatalf("19 mature entrants should send only the ordinary digest, got %+v", got)
	}
	if entries, err := store.ListSavedFunnelAlerts(ctx, report.ID, "", 10); err != nil || len(entries) != 0 {
		t.Fatalf("ineligible comparison recorded history: %+v, %v", entries, err)
	}
	if releaseReads != 0 {
		t.Fatalf("ineligible comparison read release history %d times", releaseReads)
	}
	seed("extra", currentEntry, 1, 0)
	firedAt := now
	got := run()
	if len(got) != 1 || got[0].event != alertchannels.EventFire {
		t.Fatalf("an exact five-point drop should fire once, got %+v", got)
	}
	for _, text := range []string{"45.0% (20 entrants)", "50.0% (20 entrants)", "-5.00 percentage points", "setup → active",
		`device="mobile" contributed -5.00 percentage points`} {
		if !strings.Contains(got[0].summary, text) {
			t.Errorf("missing %q in %q", text, got[0].summary)
		}
	}
	link, err := url.Parse(got[0].dashboardURL)
	if err != nil || link.Path != "/dashboard/projects/shop" || link.Query().Get("report") != "activation" ||
		link.Query().Get("env") != "staging" || link.Query().Get("analyticsAccount") != account.ID {
		t.Fatalf("notification link = %q", got[0].dashboardURL)
	}
	firedID := link.Query().Get("funnelAlert")
	if _, err := uuid.Parse(firedID); err != nil {
		t.Fatalf("missing history ID in %q: %v", got[0].dashboardURL, err)
	}
	fired, err := store.GetSavedFunnelAlert(ctx, report.ID, firedID)
	if err != nil || fired.Transition != api.FunnelAlertFired || !fired.OccurredAt.Equal(firedAt) ||
		fired.ReportName != req.Name || fired.Alert != *req.Alert || fired.Drop != 0.05 ||
		fired.Funnel.Window != req.Funnel.Window || fired.Funnel.Steps[0].Where["source"] != "web" ||
		fired.Comparison.RangeDays != 2 || !fired.Comparison.Current.Until.Equal(firedAt.Add(-24*time.Hour)) ||
		!fired.Comparison.Previous.Until.Equal(fired.Comparison.Current.From) ||
		fired.Comparison.Current.Steps[0].Units != 20 || fired.Comparison.Current.Steps[2].ConversionFromFirst != 0.45 ||
		fired.Comparison.Previous.Steps[2].ConversionFromFirst != 0.5 {
		t.Fatalf("firing snapshot = %+v, %v", fired, err)
	}
	segments := fired.Comparison.Segments
	if segments == nil || segments.Property != "device" || len(segments.Rows) != 2 {
		t.Fatalf("firing segment breakdown = %+v", segments)
	}
	mobile := segments.Rows[0]
	if mobile.Filter.Value == nil || *mobile.Filter.Value != "mobile" ||
		mobile.Current.Entrants != 12 || mobile.Current.Converted != 9 || mobile.Previous.Converted != 10 ||
		mobile.Impact == nil || mobile.Impact.EntrantMix != 0 || mobile.Impact.ConversionRate >= 0 {
		t.Fatalf("mobile contribution = %+v", mobile)
	}
	timeline := fired.ReleaseTimeline
	if timeline == nil || !timeline.From.Equal(previousFrom) || !timeline.Until.Equal(firedAt) || timeline.Truncated ||
		len(timeline.Activations) != 2 || timeline.Activations[0].ID != beforeCutoff.ID ||
		timeline.Activations[1].RollbackSourceReleaseID != beforeCutoff.ReleaseID {
		t.Fatalf("firing release timeline = %+v", timeline)
	}
	si, err := store.GetSavedInsight(ctx, env.ID, req.Key)
	if err != nil || si.AlertState != state.SavedInsightFiring || si.LastValue == nil || *si.LastValue != 0.05 {
		t.Fatalf("saved alert result = %+v, %v", si, err)
	}
	si.AlertSegmentProperty = "source"
	if _, err := store.UpdateSavedInsight(ctx, si); err != nil {
		t.Fatal(err)
	}
	if got := run(); len(got) != 0 {
		t.Fatalf("editing only the breakdown must not send a repeated breach, got %+v", got)
	}
	track(state.FlagConversionEvent{CustomerID: completion, Name: "active", At: currentEntry.Add(4 * time.Hour)})
	recoveredAt := now
	got = run()
	if len(got) != 1 || got[0].event != alertchannels.EventResolve {
		t.Fatalf("expected a recovery, got %+v", got)
	}
	link, err = url.Parse(got[0].dashboardURL)
	if err != nil {
		t.Fatal(err)
	}
	recoveredID := link.Query().Get("funnelAlert")
	recovered, err := store.GetSavedFunnelAlert(ctx, report.ID, recoveredID)
	if err != nil || recovered.ID == fired.ID || recovered.Transition != api.FunnelAlertRecovered ||
		!recovered.OccurredAt.Equal(recoveredAt) || recovered.Drop != 0 || recovered.Comparison.Current.Steps[2].Units != 10 ||
		recovered.Alert.SegmentProperty != "source" || recovered.Comparison.Segments == nil || recovered.Comparison.Segments.Property != "source" {
		t.Fatalf("recovery snapshot = %+v, %v", recovered, err)
	}
	if timeline := recovered.ReleaseTimeline; timeline == nil || !timeline.Until.Equal(recoveredAt) ||
		len(timeline.Activations) != 2 || timeline.Activations[0].ID != rollback.ID ||
		timeline.Activations[1].ID != laterRelease.ID || releaseReads != 2 {
		t.Fatalf("recovery release timeline = %+v after %d lookups", timeline, releaseReads)
	}
	newest, err := store.ListSavedFunnelAlerts(ctx, report.ID, "", 1)
	if err != nil || len(newest) != 1 || newest[0].ID != recovered.ID {
		t.Fatalf("first alert history page = %+v, %v", newest, err)
	}
	older, err := store.ListSavedFunnelAlerts(ctx, report.ID, newest[0].ID, 10)
	if err != nil || len(older) != 1 || older[0].ID != fired.ID {
		t.Fatalf("next alert history page = %+v, %v", older, err)
	}
	edit, err := store.GetSavedInsight(ctx, env.ID, report.Key)
	if err != nil {
		t.Fatal(err)
	}
	edit.Name, edit.AlertMinEntrants = "Renamed funnel", 40
	if _, err := store.UpdateSavedInsight(ctx, edit); err != nil {
		t.Fatal(err)
	}
	again, err := store.GetSavedFunnelAlert(ctx, report.ID, fired.ID)
	if err != nil || again.ReportName != req.Name || again.Alert.MinEntrants != 20 ||
		again.Comparison.Current.Steps[2].Units != 9 || again.Alert.SegmentProperty != "device" ||
		again.Comparison.Segments == nil || again.Comparison.Segments.Property != "device" {
		t.Fatalf("snapshot changed after an edit and new events: %+v, %v", again, err)
	}
	if timeline := again.ReleaseTimeline; timeline == nil || !timeline.Until.Equal(firedAt) || len(timeline.Activations) != 2 ||
		timeline.Activations[0].ID != beforeCutoff.ID || timeline.Activations[1].ID != rollback.ID {
		t.Fatalf("saved firing timeline changed after recovery: %+v", timeline)
	}
	if _, err := store.GetSavedFunnelAlert(ctx, uuid.NewString(), fired.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("other report can access the snapshot: %v", err)
	}
}
