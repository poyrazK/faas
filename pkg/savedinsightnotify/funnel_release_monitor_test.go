package savedinsightnotify_test

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/cursor"
	"github.com/onebox-faas/faas/pkg/savedinsightnotify"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

func TestReleaseMonitorSavesMatureComparisonsAndNotifiesOnce(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	account, err := store.CreateAccount(ctx, "monitor@example.test", api.PlanPro)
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
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: project.ID, Slug: "checkout", Status: state.AppActive,
		Manifest: state.AppManifest{RevisionPinTTLSeconds: 3600}})
	if err != nil {
		t.Fatal(err)
	}
	publish := func() api.ProjectReleaseActivation {
		t.Helper()
		dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: env.Slug, ImageDigest: "sha256:monitor",
			Kind: state.DeploymentKindImage, TrafficPercentExplicit: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
			t.Fatal(err)
		}
		release, err := store.PublishProjectReleaseSet(ctx, account.ID, project.ID, env.Slug, 1800,
			[]state.ProjectReleaseMember{{AppID: app.ID, DeploymentID: dep.ID}})
		if err != nil {
			t.Fatal(err)
		}
		events, err := store.ListProjectReleaseActivationEvents(ctx, account.ID, project.ID, env.Slug, cursor.Key{}, 1)
		if err != nil || len(events) != 1 || events[0].ReleaseID != release.ID {
			t.Fatalf("published activation = %+v, %v", events, err)
		}
		return events[0]
	}
	historical := publish()
	request := api.SavedInsightRequest{Name: "Checkout", Key: "checkout", Kind: api.SavedInsightKindFunnel,
		Funnel: &api.InsightFunnelRequest{Window: "24h", By: "property:device",
			Steps: []api.InsightStepRequest{{Event: "started"}, {Event: "paid"}}},
	}
	query, err := insights.NormalizeSaved(&request, 30)
	if err != nil {
		t.Fatal(err)
	}
	report, err := store.CreateSavedInsight(ctx, state.SavedInsight{
		AccountID: account.ID, EnvironmentID: env.ID, Key: request.Key, Kind: request.Kind, Name: request.Name,
		Query: query, RangeDays: request.RangeDays,
	}, 10)
	if err != nil {
		t.Fatal(err)
	}
	channel, err := store.CreateNotificationChannel(ctx, state.NotificationChannel{
		AccountID: account.ID, Kind: "slack", Name: "Product",
	}, 10)
	if err != nil {
		t.Fatal(err)
	}
	settings := state.FunnelReleaseMonitorSettings{ReportKey: report.Key, ChannelID: channel.ID, Threshold: 0.25, MinEntrants: 1}
	started := historical.RecordedAt.Add(time.Nanosecond)
	if _, err := store.SetFunnelReleaseMonitor(ctx, env.ID, report.ID, settings, started); err != nil {
		t.Fatal(err)
	}
	activation, followup := publish(), publish()
	accountUser, _, err := store.CreatePlatformTenant(ctx, account.ID, "customer", "Customer", 10)
	if err != nil {
		t.Fatal(err)
	}
	event := func(name string, at time.Time) state.FlagConversionEvent {
		return state.FlagConversionEvent{CustomerID: accountUser.ID, Name: name, At: at, Properties: map[string]string{"device": "desktop"}}
	}
	at := activation.RecordedAt
	count, err := store.IngestFlagEvents(ctx, state.FlagEventIngest{
		Scope: state.FeatureFlagScope{AccountID: account.ID, ProjectID: project.ID, EnvironmentID: env.ID}, Analytics: true,
		MaxNames: 10, MaxPropertyKeys: 10, Quota: 10, Now: at,
		Events: []state.FlagConversionEvent{event("started", at.Add(-36*time.Hour)), event("paid", at.Add(-30*time.Hour)), event("started", at)},
	})
	if err != nil || count.Accepted != 3 {
		t.Fatalf("ingest = %+v, %v", count, err)
	}
	clock := at.Add(48*time.Hour - time.Second)
	sender := &fakeSender{}
	projects := &flakyProjects{MemStore: store}
	runner := &savedinsightnotify.Runner{Store: statetest.NewMem(projects), Channels: sender, DashboardBaseURL: "https://gregale.test", Now: func() time.Time { return clock }}
	run := func() {
		t.Helper()
		if err := runner.RunReleaseMonitorsOnce(ctx); err != nil {
			t.Error(err)
		}
	}
	run()
	if reviews, err := store.ListFunnelReleaseReviews(ctx, env.ID, true); err != nil || len(reviews) != 0 || len(sender.take()) != 0 {
		t.Fatalf("early reviews = %+v, %v", reviews, err)
	}
	clock = followup.RecordedAt.Add(49 * time.Hour)
	// The first dashboard link lookup fails as the worker shuts down: nothing
	// is sent, and the notification still goes back to the queue.
	projects.failures.Store(1)
	stopping, stop := context.WithCancel(ctx)
	projects.onFail = stop
	_ = runner.RunReleaseMonitorsOnce(stopping)
	projects.onFail = nil
	var workers sync.WaitGroup
	for range 4 {
		workers.Go(run)
	}
	workers.Wait()
	run()
	run()
	if projects.failures.Load() > 0 || len(sender.take()) != 0 {
		t.Fatal("expected the failed link lookup to hold the notification")
	}
	clock = clock.Add(2 * time.Minute)
	run()
	reviews, err := store.ListFunnelReleaseReviews(ctx, env.ID, true)
	if err != nil || len(reviews) != 2 {
		t.Fatalf("expected two reviews of new releases, got %+v, %v", reviews, err)
	}
	for _, summary := range reviews {
		review, err := store.GetFunnelReleaseReview(ctx, env.ID, summary.ID)
		if err != nil || review.ReleaseComparison == nil || review.ReleaseComparison.OverlappingRelease == nil {
			t.Fatalf("saved release evidence = %+v, %v", review, err)
		}
		periods := review.ReleaseComparison.Comparison
		if periods.RangeDays != 1 || periods.Segments == nil || periods.Segments.Property != "device" {
			t.Fatalf("saved windows and segments = %+v", periods)
		}
		if summary.ReleaseID == followup.ReleaseID && periods.Current.Steps[0].Units != 0 {
			t.Fatalf("expected insufficient post-release sample: %+v", periods.Current.Steps)
		}
	}
	messages := sender.take()
	if len(messages) != 1 || !strings.Contains(messages[0].summary, "Another release overlaps") {
		t.Fatalf("expected one notification with overlap context, got %+v", messages)
	}
	link, err := url.Parse(messages[0].dashboardURL)
	if err != nil || link.Path != "/dashboard/projects/shop" || link.Query().Get("analyticsView") != "release-reviews" ||
		link.Query().Get("analyticsAccount") != account.ID || link.Query().Get("env") != "production" {
		t.Fatalf("release review link = %q, %v", messages[0].dashboardURL, err)
	}
	notified, err := store.GetFunnelReleaseReview(ctx, env.ID, link.Query().Get("report"))
	if err != nil || notified.ReleaseID != activation.ReleaseID {
		t.Fatalf("notified release = %+v, %v", notified, err)
	}
}

// flakyProjects fails the next failures project lookups.
type flakyProjects struct {
	MemStore *state.MemStore
	failures atomic.Int32
	onFail   func()
}

func (s *flakyProjects) ProjectByID(ctx context.Context, id string) (state.Project, error) {
	if s.failures.Add(-1) >= 0 {
		if s.onFail != nil {
			s.onFail()
		}
		return state.Project{}, errors.New("project lookup timed out")
	}
	return s.MemStore.ProjectByID(ctx, id)
}

// The retry writes honor cancellation, as Postgres does.
func (s *flakyProjects) RetryFunnelReleaseMonitorNotification(ctx context.Context, notice state.FunnelReleaseMonitorNotification, retryAt time.Time, attempted bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.MemStore.RetryFunnelReleaseMonitorNotification(ctx, notice, retryAt, attempted)
}

func (s *flakyProjects) RetryReleaseRecoveryCloseoutNotification(ctx context.Context, notice state.ReleaseRecoveryCloseoutNotification, retryAt time.Time, attempted bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.MemStore.RetryReleaseRecoveryCloseoutNotification(ctx, notice, retryAt, attempted)
}

// ADR-20261225220000 amendment 1: ordinary deploys are checked like releases,
// and one drop that shows around several deploys alerts once.
func TestReleaseMonitorChecksOrdinaryDeploys(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	account, err := store.CreateAccount(ctx, "deploys@example.test", api.PlanPro)
	check(err)
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "shop"})
	check(err)
	env, err := store.ProjectEnvironmentBySlug(ctx, account.ID, project.ID, "production")
	check(err)
	request := api.SavedInsightRequest{Name: "Checkout", Key: "checkout", Kind: api.SavedInsightKindFunnel,
		Funnel: &api.InsightFunnelRequest{Window: "1h", Steps: []api.InsightStepRequest{{Event: "started"}, {Event: "paid"}}}}
	query, err := insights.NormalizeSaved(&request, 30)
	check(err)
	report, err := store.CreateSavedInsight(ctx, state.SavedInsight{AccountID: account.ID, EnvironmentID: env.ID,
		Key: request.Key, Kind: request.Kind, Name: request.Name, Query: query, RangeDays: request.RangeDays}, 10)
	check(err)
	channel, err := store.CreateNotificationChannel(ctx, state.NotificationChannel{AccountID: account.ID, Kind: "slack", Name: "Product"}, 10)
	check(err)
	tenant, _, err := store.CreatePlatformTenant(ctx, account.ID, "customer", "Customer", 10)
	check(err)

	first := time.Now().UTC().Truncate(time.Microsecond)
	_, err = store.SetFunnelReleaseMonitor(ctx, env.ID, report.ID,
		state.FunnelReleaseMonitorSettings{ReportKey: report.Key, ChannelID: channel.ID, Threshold: 0.25, MinEntrants: 1}, first.Add(-time.Minute))
	check(err)
	record := func(project, environment, app string, revision int, at time.Time) string {
		id := uuid.NewString()
		store.RecordDeploymentTrafficChange(account.ID, project, environment, api.DeploymentTrafficChange{
			ID: id, App: app, DeploymentID: uuid.NewString(), PreviousDeploymentID: uuid.NewString(), Revision: revision, StartedAt: at})
		return id
	}
	record(project.ID, "production", "web", 6, first.Add(-time.Hour)) // Before the monitor started.
	record(project.ID, "staging", "web", 7, first)
	record(uuid.NewString(), "production", "other", 1, first)
	firstID := record(project.ID, "production", "web", 7, first)
	record(project.ID, "production", "worker", 3, first.Add(3*time.Hour))
	// Its comparison was ready over a day before the monitor ran again.
	record(project.ID, "production", "web", 9, first.Add(2*24*time.Hour))
	farID := record(project.ID, "production", "web", 10, first.Add(4*24*time.Hour))
	farNearID := record(project.ID, "production", "worker", 4, first.Add(4*24*time.Hour+time.Hour))

	event := func(name string, at time.Time) state.FlagConversionEvent {
		return state.FlagConversionEvent{CustomerID: tenant.ID, Name: name, At: at}
	}
	far := first.Add(4 * 24 * time.Hour)
	for _, at := range []time.Time{first, first.Add(2 * 24 * time.Hour), far} {
		_, err := store.IngestFlagEvents(ctx, state.FlagEventIngest{
			Scope: state.FeatureFlagScope{AccountID: account.ID, ProjectID: project.ID, EnvironmentID: env.ID}, Analytics: true,
			MaxNames: 10, MaxPropertyKeys: 10, Quota: 100, Now: at,
			Events: []state.FlagConversionEvent{event("started", at.Add(-10*time.Hour)), event("paid", at.Add(-9*time.Hour-30*time.Minute)), event("started", at.Add(4*time.Hour))},
		})
		check(err)
	}

	clock := first.Add(25*time.Hour - time.Second)
	sender := &fakeSender{}
	released := false
	runner := &savedinsightnotify.Runner{Store: store, Channels: sender, DashboardBaseURL: "https://gregale.test",
		Now: func() time.Time { return clock }, DeployComparisons: func(context.Context, state.SavedInsight) bool { return released }}
	run := func() []api.AnalyticsReleaseReview {
		t.Helper()
		for range 5 {
			check(runner.RunReleaseMonitorsOnce(ctx))
		}
		rows, err := store.ListFunnelReleaseReviews(ctx, env.ID, true)
		check(err)
		out := make([]api.AnalyticsReleaseReview, 0, len(rows))
		for _, row := range rows {
			review, err := store.GetFunnelReleaseReview(ctx, env.ID, row.ID)
			check(err)
			out = append(out, review)
		}
		return out
	}
	released = true
	if reviews := run(); len(reviews) != 0 {
		t.Fatalf("reviews before the first full day = %+v", reviews)
	}
	released = false
	clock = first.Add(29 * time.Hour)
	if reviews := run(); len(reviews) != 0 {
		t.Fatalf("reviews without the feature = %+v", reviews)
	}
	released = true
	clock = clock.Add(time.Hour)
	reviews := run()
	if len(reviews) != 1 {
		t.Fatalf("want a review of only the deploy that alerted, got %+v", reviews)
	}
	if review := reviews[0]; review.Kind != api.AnalyticsReviewFunnelDeploymentComparison || review.DeploymentComparison == nil || review.ReleaseID != "" ||
		review.ChangeID != firstID || len(review.DeploymentComparison.OverlappingChanges) == 0 {
		t.Fatalf("deploy review = %+v", review)
	}
	messages := sender.take()
	if len(messages) != 1 || !strings.Contains(messages[0].summary, "Compared around the deploy of web revision 7 at ") {
		t.Fatalf("want one alert, for the first deploy, got %+v", messages)
	}
	link, err := url.Parse(messages[0].dashboardURL)
	check(err)
	if alerted, err := store.GetFunnelReleaseReview(ctx, env.ID, link.Query().Get("report")); err != nil || alerted.ChangeID != firstID {
		t.Fatalf("alerted review = %+v, %v", alerted, err)
	}

	// A drop around later deploys that the first alert does not overlap. The
	// first of their alerts reaches nobody, so the next deploy alerts too. The
	// deploy between them is too old to check.
	clock = far.Add(27 * time.Hour)
	sender.failures = 1
	reviews = run()
	got := map[string]bool{}
	for _, review := range reviews {
		got[review.ChangeID] = true
	}
	if len(reviews) != 3 || !got[firstID] || !got[farID] || !got[farNearID] {
		t.Fatalf("reviews after the later deploys = %+v", reviews)
	}
	if messages := sender.take(); len(messages) != 2 || !strings.Contains(messages[0].summary, "web revision 10") ||
		!strings.Contains(messages[1].summary, "worker revision 4") {
		t.Fatalf("want alerts for both later deploys, got %+v", messages)
	}
}
