package savedinsightnotify_test

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/savedinsightnotify"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

func TestReleaseRecoveryClosesOnceAndWaitsForAutomaticValidation(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	account, err := store.CreateAccount(ctx, "closeout@example.test", api.PlanPro)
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
	fix := api.ProjectReleaseActivation{ID: uuid.NewString(), ReleaseID: uuid.NewString(), RecordedAt: time.Now().UTC().Add(-8 * 24 * time.Hour).Truncate(time.Microsecond)}
	end := fix.RecordedAt.Add(state.ReleaseRecoveryWindow)
	channel, err := store.CreateNotificationChannel(ctx, state.NotificationChannel{AccountID: account.ID, Kind: "slack", Name: "Product"}, 10)
	if err != nil {
		t.Fatal(err)
	}
	funnel := api.InsightFunnelRequest{Steps: []api.InsightStepRequest{{Event: "checkout"}, {Event: "paid", Where: map[string]string{"plan": "pro"}}}}
	report, err := store.CreateSavedInsight(ctx, state.SavedInsight{AccountID: account.ID, EnvironmentID: env.ID,
		Key: "checkout", Name: "Checkout", Kind: api.SavedInsightKindFunnel}, 10)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.SetFunnelReleaseMonitor(ctx, env.ID, report.ID, state.FunnelReleaseMonitorSettings{
		ReportKey: report.Key, ChannelID: channel.ID, Threshold: 0.25, MinEntrants: 1,
	}, fix.RecordedAt)
	if err != nil {
		t.Fatal(err)
	}
	var members []string
	for _, name := range []string{"paid", "waiting", "late"} {
		tenant, _, err := store.CreatePlatformTenant(ctx, account.ID, name, name, 10)
		if err != nil {
			t.Fatal(err)
		}
		members = append(members, tenant.ID)
	}
	capture := func(reportKey string) (state.SavedAccountCohort, string) {
		t.Helper()
		review := api.AnalyticsReleaseReview{AnalyticsReleaseReviewSummary: api.AnalyticsReleaseReviewSummary{
			ID: uuid.NewString(), Kind: api.AnalyticsReviewFunnelReleaseComparison, ReleaseID: uuid.NewString(),
			ReportName: reportKey, CreatedAt: fix.RecordedAt,
		}, ReportKey: reportKey, Query: &funnel}
		if reportKey == report.Key {
			review.ReleaseComparison = &api.FunnelReleaseComparisonEvidence{}
		}
		if err := store.SaveFunnelReleaseReview(ctx, env.ID, review); err != nil {
			t.Fatal(err)
		}
		path := "retry"
		raw, err := json.Marshal(insights.ReleaseRecoverySource{InsightDropOffCohortSource: api.InsightDropOffCohortSource{
			Funnel: funnel, Step: 1, Event: &path,
		}, ReleaseRecovery: &insights.ReleaseRecoveryLink{ReviewID: review.ID}})
		if err != nil {
			t.Fatal(err)
		}
		cohort, err := store.CreateSavedAccountCohort(ctx, account.ID, state.SavedAccountCohort{
			EnvironmentID: env.ID, Name: reportKey, Source: raw, CapturedAt: fix.RecordedAt,
		}, members, 10)
		if err != nil {
			t.Fatal(err)
		}
		criteria := &state.ReleaseRecoveryFixSettings{WindowDays: 7, Target: &state.ReleaseRecoveryTargetChange{Target: &api.ReleaseRecoveryValidationTarget{
			DropOffReductionBPS: 500, MinAccounts: 1,
		}}}
		cohort, err = store.SetReleaseRecoveryFix(ctx, env.ID, review.ID, cohort.ID, fix, criteria)
		if err != nil {
			t.Fatal(err)
		}
		return cohort, review.ID
	}
	cohort, reviewID := capture(report.Key)
	unmonitored, unmonitoredReviewID := capture("other-funnel")
	clock := end.Add(30 * time.Minute)
	sender := &fakeSender{}
	projects := &flakyProjects{MemStore: store}
	runner := savedinsightnotify.Runner{Store: statetest.NewMem(projects), Channels: sender, DashboardBaseURL: "https://gregale.test", Now: func() time.Time { return clock }}
	run := func() {
		if err := runner.RunReleaseRecoveryCloseoutsOnce(ctx); err != nil {
			t.Error(err)
		}
	}
	run()
	if _, err := store.GetReleaseRecoveryCloseout(ctx, env.ID, cohort.ID, fix.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("closed during event grace: %v", err)
	}
	track := func(customer, event string, at time.Time, plan string) {
		t.Helper()
		result, err := store.IngestFlagEvents(ctx, state.FlagEventIngest{
			Scope:     state.FeatureFlagScope{AccountID: account.ID, ProjectID: project.ID, EnvironmentID: env.ID},
			Analytics: true, MaxNames: 10, MaxPropertyKeys: 10, Quota: 100, Now: clock,
			Events: []state.FlagConversionEvent{{CustomerID: customer, Name: event, At: at, Properties: map[string]string{"plan": plan}}},
		})
		if err != nil || result.Accepted != 1 {
			t.Fatalf("track recovery event: %+v, %v", result, err)
		}
	}
	track(members[0], "paid", end.Add(-time.Hour), "pro")
	track(members[1], "paid", end.Add(-time.Minute), "basic")
	track(members[2], "paid", end, "pro")
	before, _, err := store.CreatePlatformTenant(ctx, account.ID, "before", "Before fix", 10)
	if err != nil {
		t.Fatal(err)
	}
	after, _, err := store.CreatePlatformTenant(ctx, account.ID, "after", "After fix", 10)
	if err != nil {
		t.Fatal(err)
	}
	beforeEntry := fix.RecordedAt.Add(-api.AnalyticsFunnelDefaultWindow - 12*time.Hour)
	afterEntry := fix.RecordedAt.Add(time.Hour)
	track(before.ID, "checkout", beforeEntry, "pro")
	track(before.ID, "retry", beforeEntry.Add(time.Minute), "pro")
	track(after.ID, "checkout", afterEntry, "pro")
	track(after.ID, "paid", afterEntry.Add(time.Minute), "pro")
	clock = end.Add(time.Hour)
	run()
	for _, id := range []string{cohort.ID, unmonitored.ID} {
		final, err := store.GetReleaseRecoveryCloseout(ctx, env.ID, id, fix.ID)
		if err != nil || final.Counts == nil || *final.Counts != (state.ReleaseRecoveryCounts{Recovered: 1, Remaining: 2}) || !final.ClosedAt.Equal(clock) {
			t.Fatalf("closeout for %s = %+v, %v", id, final, err)
		}
	}
	if messages := sender.take(); len(messages) != 0 {
		t.Fatalf("summary before fix validation = %+v", messages)
	}
	readyAt := fix.RecordedAt.Add(api.AnalyticsFunnelDefaultWindow + 7*24*time.Hour)
	readRecovery := func(review, id string) (insights.ReleaseRecovery, api.InsightStepRequest) {
		t.Helper()
		rows, err := store.ListSavedAccountCohorts(ctx, env.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.ID == id {
				recovery, step, found, err := insights.ReadReleaseRecovery(row, review)
				if err != nil || !found {
					t.Fatalf("read recovery = %+v, %v", recovery, err)
				}
				return recovery, step
			}
		}
		t.Fatalf("missing cohort %s", id)
		return insights.ReleaseRecovery{}, api.InsightStepRequest{}
	}
	stored, _ := readRecovery(reviewID, cohort.ID)
	scheduled, err := insights.RecoveryValidationSchedule(ctx, store, env.ID, stored)
	if err != nil || scheduled.Status != "scheduled" || scheduled.ReadyAt == nil || !scheduled.ReadyAt.Equal(readyAt) {
		t.Fatalf("scheduled fix validation = %+v, %v", scheduled, err)
	}
	clock = readyAt.Add(-time.Microsecond)
	run()
	if messages := sender.take(); len(messages) != 0 {
		t.Fatalf("summary before the configured window closed = %+v", messages)
	}
	clock = readyAt
	// The first summary's dashboard link lookup fails; the summary is retried.
	projects.failures.Store(1)
	var workers sync.WaitGroup
	for range 4 {
		workers.Go(run)
	}
	workers.Wait()
	if projects.failures.Load() > 0 || len(sender.take()) != 0 {
		t.Fatal("expected the failed link lookup to hold the summary")
	}
	stored, step := readRecovery(reviewID, cohort.ID)
	ready, err := insights.RecoveryValidationSchedule(ctx, store, env.ID, stored)
	if err != nil || ready.Status != "ready" || stored.Validation == nil || stored.Validation.Before.HitPath != 1 ||
		stored.Validation.After.HitPath != 0 || stored.Validation.After.Completed != 1 || !stored.Validation.SavedAt.Equal(readyAt) {
		t.Fatalf("completed fix validation = %+v, status %+v, %v", stored.Validation, ready, err)
	}
	missingReview, _ := readRecovery(unmonitoredReviewID, unmonitored.ID)
	unavailable, err := insights.RecoveryValidationSchedule(ctx, store, env.ID, missingReview)
	if err != nil || unavailable.Status != "unavailable" || unavailable.Reason == "" {
		t.Fatalf("unavailable fix validation = %+v, %v", unavailable, err)
	}
	track(members[1], "paid", end.Add(-time.Minute), "pro")
	clock = clock.Add(31 * 24 * time.Hour)
	run()
	progress, err := insights.EvaluateReleaseRecovery(ctx, store, env.ID, stored, step, 30, clock)
	if err != nil || progress.Status != "complete" || progress.AccountsAvailable == nil || *progress.AccountsAvailable ||
		progress.Counts == nil || progress.Counts.Recovered != 1 || progress.RecoveryRate == nil || *progress.RecoveryRate != 1.0/3 ||
		progress.FinalizedAt == nil || !progress.FinalizedAt.Equal(end.Add(time.Hour)) || !progress.ObservedUntil.Equal(end) {
		t.Fatalf("historical recovery progress = %+v, %v", progress, err)
	}
	messages := sender.take()
	if len(messages) != 1 || messages[0].event != alertchannels.EventDigest || !strings.Contains(messages[0].summary, "1 of 3 available accounts recovered") ||
		!strings.Contains(messages[0].summary, "2 left for follow-up") || !strings.Contains(messages[0].summary, "1 of 1 accounts (100.0%) before and 0 of 1 (0.0%) after") ||
		!strings.Contains(messages[0].summary, "The comparison used 7 entry days per period.") ||
		!strings.Contains(messages[0].summary, "Target met. The target calls for a 5 percentage-point drop-off reduction") {
		t.Fatalf("closeout notifications = %+v", messages)
	}
	link, err := url.Parse(messages[0].dashboardURL)
	if err != nil || link.Path != "/dashboard/projects/shop" || link.Query().Get("analyticsAccount") != account.ID ||
		link.Query().Get("report") != reviewID || link.Query().Get("releaseRecovery") != cohort.ID {
		t.Fatalf("recovery report link = %q, %v", messages[0].dashboardURL, err)
	}
}
