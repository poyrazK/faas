package savedinsightnotify_test

import (
	"fmt"
	"math"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/savedinsightnotify"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestRetentionRegressionWaitsForCompletedCohortsAndSavesTheBreach(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	account, err := store.CreateAccount(ctx, "retention-regression@example.com", api.PlanPro)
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
	pagerduty, err := store.CreateNotificationChannel(ctx, state.NotificationChannel{AccountID: account.ID, Name: "on-call", Kind: alertchannels.KindPagerDuty}, 10)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 15, 23, 45, 0, 0, time.UTC)
	currentStart := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	previousStart := currentStart.AddDate(0, 0, -1)
	track := func(id, event, device string, at time.Time) {
		t.Helper()
		result, err := store.IngestFlagEvents(ctx, state.FlagEventIngest{
			Scope:     state.FeatureFlagScope{AccountID: account.ID, ProjectID: project.ID, EnvironmentID: env.ID},
			Analytics: true, Quota: 1000, MaxNames: 10, MaxPropertyKeys: 10, Now: now,
			Events: []state.FlagConversionEvent{{CustomerID: id, Name: event, At: at, Properties: map[string]string{"device": device}}},
		})
		if err != nil || result.Accepted != 1 {
			t.Fatalf("track %s: %+v, %v", event, result, err)
		}
	}
	seed := func(prefix string, start time.Time, entrants, returned int, shared string) []string {
		t.Helper()
		var ids []string
		for i := range entrants {
			id := shared
			if i != 0 || id == "" {
				key := fmt.Sprintf("%s-%d", prefix, i)
				tenant, _, err := store.CreatePlatformTenant(ctx, account.ID, key, key, 100)
				if err != nil {
					t.Fatal(err)
				}
				id = tenant.ID
			}
			ids = append(ids, id)
			device := "desktop"
			if (prefix == "previous" && i < 12) || (prefix == "latest" && (i < 8 || i == 14)) {
				device = "mobile"
			}
			track(id, "checkout", device, start.Add(23*time.Hour))
			if i < returned {
				at := start.AddDate(0, 0, 7).Add(time.Hour)
				if prefix == "latest" && i == 13 {
					at = start.AddDate(0, 0, 7)
				}
				track(id, "paid", "return-only", at)
			}
		}
		return ids
	}
	previous := seed("previous", previousStart, 20, 16, "")
	current := seed("latest", currentStart, 19, 14, previous[0])
	track(current[0], "checkout", "later-entry", currentStart.Add(23*time.Hour+time.Minute))
	request := api.SavedInsightRequest{Key: "checkout", Name: "Checkout retention", Kind: api.SavedInsightKindRetention,
		Retention: &api.InsightRetentionRequest{Start: api.InsightStepRequest{Event: "checkout"}, Return: api.InsightStepRequest{Event: "paid"}, Period: "day", Periods: 7},
		Alert:     &api.SavedInsightAlert{Comparison: api.SavedInsightAlertRetentionPeriodDrop, Threshold: 0.10, MinEntrants: 20, SegmentProperty: "device"}, ChannelIDs: []string{channel.ID, pagerduty.ID}}
	query, err := insights.NormalizeSaved(&request, 90)
	if err != nil {
		t.Fatal(err)
	}
	due := now.Add(-time.Minute)
	report, err := store.CreateSavedInsight(ctx, state.SavedInsight{AccountID: account.ID, EnvironmentID: env.ID, Key: request.Key,
		Name: request.Name, Kind: request.Kind, Query: query, RangeDays: request.RangeDays, AlertComparison: request.Alert.Comparison,
		AlertThreshold: request.Alert.Threshold, AlertMinEntrants: request.Alert.MinEntrants, AlertSegmentProperty: request.Alert.SegmentProperty,
		ChannelIDs: request.ChannelIDs, NextCheckAt: &due}, 10)
	if err != nil {
		t.Fatal(err)
	}
	sender := &fakeSender{}
	runner := savedinsightnotify.Runner{Store: store, Channels: sender, DashboardBaseURL: "https://gregale.test", Now: func() time.Time { return now }}
	run := func() []sent {
		t.Helper()
		if n, err := runner.RunOnce(ctx); err != nil || n != 1 {
			t.Fatalf("run count = %d, %v", n, err)
		}
		now = now.Add(api.SavedInsightAlertInterval)
		return sender.take()
	}
	if messages := run(); len(messages) != 0 {
		t.Fatalf("unfinished cohort should not fire: %+v", messages)
	}
	if messages := run(); len(messages) != 0 {
		t.Fatalf("19 eligible accounts should not fire: %+v", messages)
	}
	seed("late-entrant", currentStart, 1, 0, "")
	// The checkpoint start is inclusive. The event at the following day's
	// boundary is excluded, so that account is still saved as missed.
	track(current[14], "paid", "return-only", currentStart.AddDate(0, 0, 8))
	messages := run()
	if len(messages) != 1 || messages[0].event != alertchannels.EventFire || len(messages[0].channels) != 2 ||
		!strings.Contains(messages[0].summary, "10.00 percentage points") {
		t.Fatalf("expected one exact-threshold firing: %+v", messages)
	}
	link, err := url.Parse(messages[0].dashboardURL)
	if err != nil || link.Path != "/dashboard/projects/shop" || link.Query().Get("env") != "staging" || link.Query().Get("report") != request.Key || link.Query().Get("analyticsView") != "retention" {
		t.Fatalf("saved retention comparison URL: %s, %v", messages[0].dashboardURL, err)
	}
	alert, err := store.GetSavedRetentionAlert(ctx, report.ID, link.Query().Get("retentionAlert"))
	if err != nil || alert.Drop != 0.10 || alert.Checkpoint != 7 || alert.Alert.MinEntrants != 20 ||
		!alert.Current.From.Equal(currentStart) || !alert.Current.Until.Equal(currentStart.AddDate(0, 0, 1)) ||
		!alert.Previous.From.Equal(previousStart) || !alert.Previous.Until.Equal(currentStart) ||
		alert.Current.Eligible != 20 || alert.Current.Returned != 14 || alert.Previous.Eligible != 20 || alert.Previous.Returned != 16 {
		t.Fatalf("saved comparison: %+v, %v", alert, err)
	}
	segments := alert.Segments
	if segments == nil || segments.Property != "device" || len(segments.Rows) != 2 || !alert.MissedAccountsCaptured ||
		alert.Alert.SegmentProperty != "device" || alert.ReturnStep == nil || alert.ReturnStep.Event != "paid" {
		t.Fatalf("saved segments: %+v", segments)
	}
	mobile, desktop := segments.Rows[0], segments.Rows[1]
	close := func(a, b float64) bool { return math.Abs(a-b) < 1e-12 }
	if mobile.Value == nil || *mobile.Value != "mobile" || desktop.Value == nil || *desktop.Value != "desktop" ||
		mobile.Current.Eligible != 9 || mobile.Current.Returned != 8 || mobile.Previous.Eligible != 12 || mobile.Previous.Returned != 12 ||
		!close(mobile.Contribution, 0.2) || !close(desktop.Contribution, -0.1) ||
		!close(mobile.WithinSegment, 7.0/120) || !close(mobile.WithinSegment+mobile.CohortMix, mobile.Contribution) ||
		!close(segments.WithinSegment+segments.CohortMix, alert.Drop) {
		t.Fatalf("segments did not reconcile with the saved cohorts: %+v", segments)
	}
	page, err := insights.SavedRetentionAlertAccounts(ctx, store, report.ID, alert, 0, "")
	if err != nil || page.Total != 1 || page.Missed != 1 || len(page.Accounts) != 1 ||
		page.Accounts[0].CustomerID != current[14] || !page.From.Equal(currentStart.AddDate(0, 0, 7)) ||
		!page.Until.Equal(currentStart.AddDate(0, 0, 8)) {
		t.Fatalf("saved mobile misses: %+v, %v", page, err)
	}
	page, err = insights.SavedRetentionAlertAccounts(ctx, store, report.ID, alert, 1, "")
	if err != nil || page.Total != 5 || page.Missed != 5 || len(page.Accounts) != 5 ||
		!slices.ContainsFunc(page.Accounts, func(row api.RetentionAlertAccount) bool { return row.CustomerID == current[15] }) {
		t.Fatalf("saved desktop misses: %+v, %v", page, err)
	}
	if messages := run(); len(messages) != 0 {
		t.Fatalf("ongoing breach sent a duplicate: %+v", messages)
	}
	for _, id := range current[14:16] {
		track(id, "paid", "return-only", currentStart.AddDate(0, 0, 7).Add(time.Hour))
	}
	if messages := run(); len(messages) != 1 || messages[0].event != alertchannels.EventResolve ||
		len(messages[0].channels) != 1 || messages[0].channels[0] != alertchannels.KindPagerDuty {
		t.Fatalf("rearming must only close the PagerDuty incident: %+v", messages)
	}
	settled, err := store.GetSavedInsight(ctx, env.ID, request.Key)
	if err != nil || settled.AlertState != state.SavedInsightOK {
		t.Fatalf("check did not rearm: %+v, %v", settled, err)
	}
	stored, err := store.GetSavedRetentionAlert(ctx, report.ID, alert.ID)
	if err != nil || stored.Current.Returned != 14 || !reflect.DeepEqual(stored.Segments, segments) {
		t.Fatalf("late data changed saved breach: %+v, %v", stored, err)
	}
	page, err = insights.SavedRetentionAlertAccounts(ctx, store, report.ID, stored, 0, "")
	if err != nil || len(page.Accounts) != 1 || page.Accounts[0].CustomerID != current[14] {
		t.Fatalf("late return changed the saved missed accounts: %+v, %v", page, err)
	}
}
