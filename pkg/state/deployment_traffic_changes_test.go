package state_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261225220000 §1: a deploy is an interval whose predecessor on the same
// app and environment was another deployment.
func TestPgDeploymentTrafficChanges(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	account, err := store.CreateAccount(ctx, "traffic-changes@example.com", api.PlanPro)
	check(err)
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "traffic-changes"})
	check(err)
	env, err := store.ProjectEnvironmentBySlug(ctx, account.ID, project.ID, "production")
	check(err)
	at := time.Now().UTC().Truncate(time.Microsecond).Add(-10 * 24 * time.Hour)
	_, err = pool.Exec(ctx, "UPDATE project_environments SET created_at=$2 WHERE id=$1", env.ID, at)
	check(err)
	app := func(projectID, slug string) state.App {
		a, err := store.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: projectID, Slug: slug, WorkloadName: slug, Status: state.AppActive})
		check(err)
		return a
	}
	web, worker, outside := app(project.ID, "changes-web"), app(project.ID, "changes-worker"), app("", "changes-outside")
	interval := func(a state.App, scope, deployment string, hour, until int, rollout *time.Time) string {
		id := uuid.NewString()
		var ended *time.Time
		if until > 0 {
			end := at.Add(time.Duration(until) * time.Hour)
			ended = &end
		}
		_, err := pool.Exec(ctx, `INSERT INTO deployment_full_traffic_intervals
			(id, app_id, scope, deployment_id, started_at, ended_at, rollout_started_at) VALUES ($1,$2,$3,$4,$5,$6,$7)`,
			id, a.ID, scope, deployment, at.Add(time.Duration(hour)*time.Hour), ended, rollout)
		check(err)
		return id
	}
	second, err := store.CreateDeployment(ctx, state.Deployment{AppID: web.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:second"})
	check(err)
	first, third := uuid.NewString(), uuid.NewString()
	canary := at.Add(38 * time.Hour)
	interval(web, "production", first, -5, 1, nil) // Recording began here.
	interval(web, "production", first, 2, 10, nil) // A canary was given up; same version.
	toSecond := interval(web, "production", second.ID, 10, 38, nil)
	toThird := interval(web, "production", third, 40, 0, &canary)
	interval(web, "staging", first, 11, 12, nil)
	interval(web, "staging", third, 12, 0, nil)
	interval(worker, "production", first, 1, 20, nil)
	workerChange := interval(worker, "production", third, 20, 0, nil)
	interval(outside, "production", first, 1, 20, nil)
	interval(outside, "production", third, 20, 0, nil)

	list := func(environment string, filter state.DeploymentTrafficChangeFilter) []api.DeploymentTrafficChange {
		t.Helper()
		if filter.Limit == 0 {
			filter.Limit = 10
		}
		rows, err := store.ListDeploymentTrafficChanges(ctx, account.ID, project.ID, environment, filter)
		check(err)
		return rows
	}
	expect := func(name string, rows []api.DeploymentTrafficChange, want ...string) {
		t.Helper()
		got := make([]string, 0, len(rows))
		for _, row := range rows {
			got = append(got, row.ID)
		}
		if len(got) != len(want) {
			t.Fatalf("%s = %+v, want %v", name, rows, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%s = %v, want %v", name, got, want)
			}
		}
	}
	all := list("production", state.DeploymentTrafficChangeFilter{})
	expect("all", all, toThird, workerChange, toSecond)
	if all[0].App != web.Slug || all[0].PreviousDeploymentID != second.ID || all[0].PreviousRevision != second.Revision ||
		all[0].Revision != 0 || all[0].RolloutStartedAt == nil || !all[0].RolloutStartedAt.Equal(canary) || all[0].EndedAt != nil {
		t.Fatalf("latest change = %+v", all[0])
	}
	if all[2].DeploymentID != second.ID || all[2].PreviousDeploymentID != first || all[2].EndedAt == nil || !all[2].StartedAt.Equal(at.Add(10*time.Hour)) {
		t.Fatalf("direct change = %+v", all[2])
	}
	expect("by app", list("production", state.DeploymentTrafficChangeFilter{App: worker.Slug}), workerChange)
	expect("by deployment", list("production", state.DeploymentTrafficChangeFilter{DeploymentID: second.ID}), toSecond)
	expect("by ID", list("production", state.DeploymentTrafficChangeFilter{ID: toSecond}), toSecond)
	expect("ID from another environment", list("staging", state.DeploymentTrafficChangeFilter{ID: toSecond}))
	expect("range", list("production", state.DeploymentTrafficChangeFilter{Since: at.Add(10 * time.Hour), Until: at.Add(40 * time.Hour)}), workerChange, toSecond)
	expect("limit", list("production", state.DeploymentTrafficChangeFilter{Limit: 1}), toThird)
	if rows, err := store.ListDeploymentTrafficChanges(ctx, uuid.NewString(), project.ID, "production", state.DeploymentTrafficChangeFilter{Limit: 10}); err != nil || len(rows) != 0 {
		t.Fatalf("another account = %+v, %v", rows, err)
	}
}

func TestPgFunnelDeploymentComparisonReview(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	account, err := store.CreateAccount(ctx, "deploy-review@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "deploy-review"})
	if err != nil {
		t.Fatal(err)
	}
	env, err := store.ProjectEnvironmentBySlug(ctx, account.ID, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	deploy := api.AnalyticsReleaseReview{AnalyticsReleaseReviewSummary: api.AnalyticsReleaseReviewSummary{
		ID: uuid.NewString(), ReportName: "Checkout", CreatedAt: now, Kind: api.AnalyticsReviewFunnelDeploymentComparison,
		App: "web", ChangeID: uuid.NewString()},
		DeploymentComparison: &api.FunnelDeploymentComparisonEvidence{EvaluatedAt: now}}
	release := api.AnalyticsReleaseReview{AnalyticsReleaseReviewSummary: api.AnalyticsReleaseReviewSummary{
		ID: uuid.NewString(), ReportName: "Checkout", CreatedAt: now.Add(-time.Minute), Kind: api.AnalyticsReviewFunnelReleaseComparison,
		ReleaseID: uuid.NewString()}}
	for _, review := range []api.AnalyticsReleaseReview{deploy, release} {
		if err := store.SaveFunnelReleaseReview(ctx, env.ID, review); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SaveFunnelReleaseReview(ctx, env.ID, deploy); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("saving again = %v, want conflict", err)
	}
	items, err := store.ListFunnelReleaseReviews(ctx, env.ID, true)
	for i := range items {
		items[i].CreatedAt = items[i].CreatedAt.UTC()
	}
	if err != nil || len(items) != 2 || items[0] != deploy.AnalyticsReleaseReviewSummary || items[1] != release.AnalyticsReleaseReviewSummary {
		t.Fatalf("reviews = %+v, %v", items, err)
	}
	if items, err := store.ListFunnelReleaseReviews(ctx, env.ID, false); err != nil || len(items) != 0 {
		t.Fatalf("reviews without deployments = %+v, %v", items, err)
	}
	read, err := store.GetFunnelReleaseReview(ctx, env.ID, deploy.ID)
	if err != nil || read.DeploymentComparison == nil || read.ChangeID != deploy.ChangeID {
		t.Fatalf("read = %+v, %v", read, err)
	}
}

// ADR-20261225220000 amendment 1: the release monitor takes the oldest
// unchecked deploy, and an alert keeps overlapping ones quiet.
func TestPgFunnelReleaseMonitorDeployments(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	account, err := store.CreateAccount(ctx, "deploy-monitor@example.com", api.PlanPro)
	check(err)
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "deploy-monitor"})
	check(err)
	env, err := store.ProjectEnvironmentBySlug(ctx, account.ID, project.ID, "production")
	check(err)
	start := time.Now().UTC().Truncate(time.Microsecond).Add(-10 * 24 * time.Hour)
	_, err = pool.Exec(ctx, "UPDATE project_environments SET created_at=$2 WHERE id=$1", env.ID, start.Add(-24*time.Hour))
	check(err)
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: project.ID, Slug: "deploy-monitor-web", WorkloadName: "web", Status: state.AppActive})
	check(err)
	interval := func(scope, deployment string, hour, until int) string {
		id := uuid.NewString()
		var ended *time.Time
		if until > hour {
			end := start.Add(time.Duration(until) * time.Hour)
			ended = &end
		}
		_, err := pool.Exec(ctx, `INSERT INTO deployment_full_traffic_intervals (id, app_id, scope, deployment_id, started_at, ended_at)
			VALUES ($1,$2,$3,$4,$5,$6)`, id, app.ID, scope, deployment, start.Add(time.Duration(hour)*time.Hour), ended)
		check(err)
		return id
	}
	a, b := uuid.NewString(), uuid.NewString()
	interval("production", a, -9, -5)
	interval("production", b, -5, 1) // Before the monitor started.
	first := interval("production", a, 1, 2)
	interval("production", a, 2, 4) // The same version again.
	second := interval("production", b, 4, 90)
	third := interval("production", a, 90, 0)
	interval("staging", a, 1, 2)
	interval("staging", b, 2, 0)

	report, err := store.CreateSavedInsight(ctx, state.SavedInsight{AccountID: account.ID, EnvironmentID: env.ID, Key: "checkout", Name: "Checkout",
		Kind: api.SavedInsightKindFunnel, Query: []byte(`{"funnel":{"steps":[{"event":"a"},{"event":"b"}]}}`), RangeDays: 1, CreatedBy: account.ID}, 10)
	check(err)
	channel, err := store.CreateNotificationChannel(ctx, state.NotificationChannel{AccountID: account.ID, Kind: "slack", Name: "product", TargetSealed: []byte("sealed"), TargetHint: "hooks.slack.com/…/abcd"}, 10)
	check(err)
	_, err = store.SetFunnelReleaseMonitor(ctx, env.ID, report.ID,
		state.FunnelReleaseMonitorSettings{ReportKey: report.Key, ChannelID: channel.ID, Threshold: 0.1, MinEntrants: 1}, start)
	check(err)

	at := func(hour int) time.Time { return start.Add(time.Duration(hour) * time.Hour) }
	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, want := range []struct {
		name                 string
		id                   string // Empty for a deploy the monitor is not asked to find.
		from, changed, until int
		alert, drop          bool
	}{
		{name: "first", id: first, from: -24, changed: 1, until: 26, alert: true},
		{name: "covered by the first alert", id: second, from: -20, changed: 4, until: 29},
		{name: "slow canary the first alert never observed", id: third, from: 0, changed: 90, until: 115, alert: true, drop: true},
		{name: "the overlapping alert reached nobody", from: 70, changed: 95, until: 120, alert: true},
		{name: "only a later change alerted", from: -130, changed: -100, until: -75, alert: true},
	} {
		claims, err := store.ClaimFunnelReleaseMonitors(ctx, now, now.Add(time.Hour), 10)
		if err != nil || len(claims) != 1 {
			t.Fatalf("%s: claims = %+v, %v", want.name, claims, err)
		}
		change := api.DeploymentTrafficChange{ID: uuid.NewString(), App: app.Slug, StartedAt: at(want.changed)}
		if want.id != "" {
			if recent, err := store.NextFunnelReleaseMonitorDeployment(ctx, claims[0], at(50)); err != nil || recent.ID != third {
				t.Fatalf("%s: recent deploy = %+v, %v, want %s", want.name, recent, err, third)
			}
			change, err = store.NextFunnelReleaseMonitorDeployment(ctx, claims[0], time.Time{})
			if err != nil || change.ID != want.id || change.App != app.Slug || !change.StartedAt.Equal(at(want.changed)) {
				t.Fatalf("%s: deploy = %+v, %v, want %s", want.name, change, err, want.id)
			}
		}
		review := &api.AnalyticsReleaseReview{AnalyticsReleaseReviewSummary: api.AnalyticsReleaseReviewSummary{
			ID: uuid.NewString(), ReportName: "Checkout", CreatedAt: now, Kind: api.AnalyticsReviewFunnelDeploymentComparison,
			App: change.App, ChangeID: change.ID},
			DeploymentComparison: &api.FunnelDeploymentComparisonEvidence{EvaluatedAt: now,
				InsightFunnelDeploymentComparison: api.InsightFunnelDeploymentComparison{Change: change, ObservationUntil: at(want.until)}}}
		now = now.Add(time.Second)
		applied, err := store.CompleteFunnelReleaseMonitorCheck(ctx, claims[0], state.FunnelReleaseMonitorCheck{
			ActivationID: change.ID, At: now, Review: review, Notify: true,
			Overlap: &state.FunnelReleaseMonitorOverlap{From: at(want.from), ChangedAt: change.StartedAt, Until: at(want.until)}})
		if err != nil || !applied {
			t.Fatalf("%s: complete = %v, %v", want.name, applied, err)
		}
		if _, err := store.GetFunnelReleaseReview(ctx, env.ID, review.ID); want.alert != (err == nil) {
			t.Fatalf("%s: saved review: %v, want saved %v", want.name, err, want.alert)
		}
		notice, err := store.ClaimFunnelReleaseMonitorNotification(ctx, now)
		if want.alert && (err != nil || notice.Review.ChangeID != change.ID) || !want.alert && !errors.Is(err, state.ErrNotFound) {
			t.Fatalf("%s: notification = %+v, %v, want alert %v", want.name, notice, err, want.alert)
		}
		if want.drop {
			check(store.DropFunnelReleaseMonitorNotification(ctx, notice))
		}
	}
	claims, err := store.ClaimFunnelReleaseMonitors(ctx, now, now.Add(time.Hour), 10)
	if err != nil || len(claims) != 1 {
		t.Fatalf("claims = %+v, %v", claims, err)
	}
	if change, err := store.NextFunnelReleaseMonitorDeployment(ctx, claims[0], time.Time{}); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("deploy after the last = %+v, %v", change, err)
	}
}
