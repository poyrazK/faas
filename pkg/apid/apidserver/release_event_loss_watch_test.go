//go:build !no_pg

package apidserver_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestReleaseEventLossWatchPostgresHTTP(t *testing.T) {
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	store := (*e.Store()).(*state.PgStore)
	pool, ctx, account := *e.Pool(), t.Context(), *e.Acct()
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "invoice-watch"})
	if err != nil {
		t.Fatal(err)
	}
	stage, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: account.ID, ProjectID: project.ID, Slug: "staging"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{ID: uuid.NewString(), AccountID: account.ID, ProjectID: project.ID, Slug: "invoice-watch", Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 5})
	if err != nil {
		t.Fatal(err)
	}
	hook, err := store.CreateAppWebhook(ctx, state.AppWebhook{AccountID: account.ID, AppID: app.ID, Enabled: true,
		TargetURL: "https://release-notice.example.test/", SecretSealed: []byte("test-sealed"),
		EventFilter: []string{api.ReleaseEventLossWebhookEvent}})
	if err != nil {
		t.Fatal(err)
	}
	createRelease := func(threshold int, watched bool) state.Deployment {
		t.Helper()
		content := fmt.Sprintf(`event_triggers:
  - source: billing.*
    type: invoice.paid
    filter: '{"data":{"amount":{"$gt":%d}}}'
`, threshold)
		if watched {
			content += "event_loss_watch:\n  min_events: 2\n  max_event_loss: 0\n"
		}
		m, err := gregalemanifest.ParseBytes([]byte(content))
		if err != nil {
			t.Fatal(err)
		}
		release := state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, Status: state.DeployPending,
			ImageDigest: fmt.Sprintf("sha256:%d", threshold), TrafficPercent: 100, TrafficPercentExplicit: true}
		if watched {
			release.TrafficPercent = 0
		}
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/deployments", nil)
		staged, problem := (*e.S()).StageSourceDeploymentManifest(req, account, app, m, release, true)
		intent := apidserver.SourceRefManifestEventIntent(staged)
		if problem != nil || intent == nil || (intent.EventLossWatch != nil) != watched {
			t.Fatalf("stage declaration = %+v, %v", intent, problem)
		}
		release, err = store.CreateDeployment(state.ContextWithDeploymentEventSubscriptionConfig(ctx, intent), release)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDeploymentLive(ctx, release.ID); err != nil {
			t.Fatal(err)
		}
		return release
	}
	publish := func(id string, amount int) {
		t.Helper()
		rec := e.Do(t, http.MethodPost, "/v1/events:publish", api.PublishEventRequest{
			ID: id, Source: "billing.us", Type: "invoice.paid", Data: fmt.Appendf(nil, `{"amount":%d}`, amount),
		}, nil)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("publish %s = %d %s", id, rec.Code, rec.Body)
		}
	}
	sample := func() *api.ReleaseEventLossWatch {
		t.Helper()
		watches, err := store.DueReleaseEventLossWatches(ctx, 10)
		if err != nil || len(watches) != 1 {
			t.Fatalf("due watches: %v, %v", watches, err)
		}
		report, err := store.SampleReleaseEventLossWatch(ctx, watches[0])
		if err != nil || report == nil {
			t.Fatalf("sample watch: %+v, %v", report, err)
		}
		return report
	}
	forceDue := func(deploymentID string, expired bool) {
		t.Helper()
		_, err := pool.Exec(ctx, `UPDATE release_event_loss_watches w
 SET next_check_at = clock_timestamp(), deadline_at = CASE WHEN $2 THEN clock_timestamp() ELSE w.deadline_at END
 FROM release_event_windows r WHERE r.id = w.window_id AND r.deployment_id = $1::uuid`, deploymentID, expired)
		if err != nil {
			t.Fatal(err)
		}
	}
	checkNotice := func(wanted int) {
		t.Helper()
		var count int
		var containsHook bool
		if err := pool.QueryRow(ctx, `SELECT count(*),coalesce(bool_or($3::uuid=ANY(recipient_webhook_ids)),false)
 FROM app_webhook_event_outbox WHERE app_id=$1::uuid AND event=$2`, app.ID, api.ReleaseEventLossWebhookEvent, hook.ID).Scan(&count, &containsHook); err != nil || count != wanted || containsHook != (wanted > 0) {
			t.Fatalf("app notices count=%d recipient=%t err=%v", count, containsHook, err)
		}
	}

	stable, candidate := createRelease(100, false), createRelease(200, true)
	if report, err := store.ReadReleaseEventLossWatch(ctx, candidate.ID); err != nil || report != nil {
		t.Fatalf("dark release watch = %+v, %v", report, err)
	}
	publish("before-cutover", 150)
	if _, err := store.UpdateDeploymentTraffic(ctx, candidate.ID, 100, stable.ID); err != nil {
		t.Fatal(err)
	}
	from := time.Now()
	stageEvent := e.Do(t, http.MethodPost, "/v1/events:publish", api.PublishEventRequest{
		ID: "invoice-staging", Source: "billing.us", Type: "invoice.paid", EnvironmentID: stage.ID, Data: json.RawMessage(`{"amount":250}`),
	}, nil)
	if stageEvent.Code != http.StatusAccepted {
		t.Fatalf("publish staging invoice = %d %s", stageEvent.Code, stageEvent.Body)
	}
	impact, err := store.PreviewEventRoutingImpact(ctx, account.ID, app.ID, api.EventRoutingImpactRequest{
		From: from, Until: time.Now(), EventSubscriptions: []api.EventSubscriptionSpec{},
	})
	if err != nil || impact.ExaminedCount != 0 || impact.LostEventCount != 0 {
		t.Fatalf("routing impact with staging-only traffic = %+v, %v", impact, err)
	}
	if r := sample(); r.Status != api.ReleaseEventLossWatchObserving || r.ExaminedCount != 0 || r.LostEventCount != 0 {
		t.Fatalf("production watch with staging-only traffic = %+v", r)
	}
	publish("invoice-150", 150)
	forceDue(candidate.ID, false)
	if r := sample(); r.Status != api.ReleaseEventLossWatchObserving || r.ExaminedCount != 1 || r.LostEventCount != 1 || r.AlertedAt != nil {
		t.Fatalf("first sample before minimum = %+v", r)
	}
	checkNotice(0)
	publish("invoice-250", 250)
	publish("invoice-50", 50)
	forceDue(candidate.ID, false)
	if r := sample(); r.Status != api.ReleaseEventLossWatchExceeded || r.MatchedCount != 2 || r.ExaminedCount != 3 ||
		len(r.Examples) != 1 || r.Examples[0].ReceiptURL != api.EventReceiptURL("billing.us", "invoice-150") || r.AlertedAt == nil {
		t.Fatalf("breached watch = %+v", r)
	}
	checkNotice(1)
	if d, err := store.DeploymentByID(ctx, candidate.ID); err != nil || d.TrafficPercent != 100 {
		t.Fatalf("alert changed traffic = %d%%, %v", d.TrafficPercent, err)
	}
	path := "/v1/deployments/" + candidate.ID
	var status api.ResourceStatus
	res := e.Do(t, http.MethodGet, path+"/status", nil, nil)
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &status) != nil ||
		status.EventLossWatch == nil || status.EventLossWatch.LostEventCount != 1 || status.EventLossWatch.RecoveryURL != "" {
		t.Fatalf("serving status = %d %s", res.Code, res.Body)
	}
	if err := store.RestoreDeploymentTrafficIfCurrent(ctx, app.ID, stable.ID, candidate.ID); err != nil {
		t.Fatal(err)
	}
	publish("after-rollback", 150)
	forceDue(candidate.ID, false)
	if r := sample(); r.Status != api.ReleaseEventLossWatchExceeded || r.ExaminedCount != 3 || r.FinishedAt == nil {
		t.Fatalf("finished watch = %+v", r)
	}
	checkNotice(1)
	var timeline api.ReleaseTimeline
	res = e.Do(t, http.MethodGet, path+"/timeline", nil, nil)
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &timeline) != nil ||
		timeline.EventLossWatch == nil || timeline.EventLossWatch.RecoveryURL != path+"/event-recovery" {
		t.Fatalf("restored timeline = %d %s", res.Code, res.Body)
	}
	if _, ok := timelineEvent(timeline, api.ReleaseEventEventLossDetected); !ok {
		t.Fatalf("timeline missing event loss alert: %+v", timeline.Events)
	}

	quiet := createRelease(201, true)
	if _, err := store.UpdateDeploymentTraffic(ctx, quiet.ID, 100, stable.ID); err != nil {
		t.Fatal(err)
	}
	forceDue(quiet.ID, true)
	if r := sample(); r.Status != api.ReleaseEventLossWatchInconclusive || r.Reason != "insufficient_sample" || r.AlertedAt != nil {
		t.Fatalf("quiet watch = %+v", r)
	}
	checkNotice(1)

	incomplete := createRelease(202, true)
	if _, err := store.UpdateDeploymentTraffic(ctx, incomplete.ID, 100, quiet.ID); err != nil {
		t.Fatal(err)
	}
	publish("unknown-250", 250)
	publish("known-251", 251)
	publish("known-252", 252)
	if _, err := pool.Exec(ctx, `UPDATE event_fanout_outbox SET recipient_snapshot=NULL
 WHERE account_id=$1::uuid AND event_id='unknown-250'`, account.ID); err != nil {
		t.Fatal(err)
	}
	forceDue(incomplete.ID, true)
	if r := sample(); r.Status != api.ReleaseEventLossWatchInconclusive || r.Reason != "incomplete_evidence" ||
		!r.Incomplete || r.UnknownCount != 1 || r.MatchedCount != 2 || r.AlertedAt != nil {
		t.Fatalf("incomplete watch = %+v", r)
	}
	checkNotice(1)
}

// ADR-20261129192000 applies the production subscription set at cutover.
func TestReleaseEventSubscriptionQuotaAtPromotion(t *testing.T) {
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	ctx, acct, store := t.Context(), *e.Acct(), (*e.Store()).(*state.PgStore)
	app, err := store.CreateApp(ctx, state.App{
		ID: uuid.NewString(), AccountID: acct.ID, Slug: "release-event-quota", Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	config := &state.DeploymentEventSubscriptionConfig{}
	for i := range api.MustLimitsFor(api.PlanHobby).EventSubscriptionsPerApp + 1 {
		config.Subscriptions = append(config.Subscriptions, api.EventSubscriptionSpec{
			Source: "billing", Type: fmt.Sprintf("invoice.%d", i), Filter: json.RawMessage("{}"),
		})
	}
	candidate, err := store.CreateDeployment(state.ContextWithDeploymentEventSubscriptionConfig(ctx, config), state.Deployment{
		AppID: app.ID, Kind: state.DeploymentKindImage, Status: state.DeployPending, ImageDigest: "sha256:" + uuid.NewString(),
		TrafficPercent: 0, TrafficPercentExplicit: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetDeploymentRootfs(ctx, candidate.ID, "/tmp/test.ext4", "apps/test/"+candidate.ID+".ext4", 4096); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, candidate.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateAccountPlan(ctx, acct.ID, api.PlanHobby); err != nil {
		t.Fatal(err)
	}
	promote := func() *httptest.ResponseRecorder {
		t.Helper()
		return e.Do(t, http.MethodPatch, "/v1/deployments/"+candidate.ID+"/traffic", api.UpdateDeploymentTrafficRequest{TrafficPercent: 100}, nil)
	}
	blocked := promote()
	var problem api.Problem
	if err := json.Unmarshal(blocked.Body.Bytes(), &problem); blocked.Code != http.StatusForbidden || err != nil ||
		problem.Code != api.CodePlanEventSubscriptionQuota || problem.Limit == nil ||
		*problem.Limit != int64(api.MustLimitsFor(api.PlanHobby).EventSubscriptionsPerApp) ||
		problem.Observed == nil || *problem.Observed != int64(len(config.Subscriptions)) {
		t.Fatalf("promotion after downgrade = %d %s, %v", blocked.Code, blocked.Body, err)
	}
	deployment, err := store.DeploymentByID(ctx, candidate.ID)
	if err != nil || deployment.TrafficPercent != 0 {
		t.Fatalf("rejected promotion moved traffic to %d%%, %v", deployment.TrafficPercent, err)
	}
	if err := store.UpdateAccountPlan(ctx, acct.ID, api.PlanPro); err != nil {
		t.Fatal(err)
	}
	if promoted := promote(); promoted.Code != http.StatusOK {
		t.Fatalf("promotion after upgrade = %d %s", promoted.Code, promoted.Body)
	}
}

func TestReleaseEventSubscriptionQuotaAtProjectCutover(t *testing.T) {
	e := apidserver.SetupPGHandler(t, api.PlanHobby)
	ctx, account, store := t.Context(), *e.Acct(), (*e.Store()).(*state.PgStore)
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "event-quota-project"})
	if err != nil {
		t.Fatal(err)
	}
	newApp := func(slug string) state.App {
		t.Helper()
		app, err := store.CreateApp(ctx, state.App{
			AccountID: account.ID, ProjectID: project.ID, WorkloadName: slug, Slug: slug,
			Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 5, Manifest: state.AppManifest{RevisionPinTTLSeconds: 1800},
		})
		if err != nil {
			t.Fatal(err)
		}
		return app
	}
	create := func(app state.App, traffic, subscriptions int) state.ProjectReleaseMember {
		t.Helper()
		var content strings.Builder
		content.WriteString("event_triggers:\n")
		for i := range subscriptions {
			fmt.Fprintf(&content, "  - source: billing.us\n    type: invoice.%d\n", i)
		}
		manifest, err := gregalemanifest.ParseBytes([]byte(content.String()))
		if err != nil {
			t.Fatal(err)
		}
		candidate := state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, Status: state.DeployPending,
			Scope: "production", ImageDigest: "sha256:" + uuid.NewString(), TrafficPercent: traffic, TrafficPercentExplicit: true}
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/deployments", nil)
		staged, problem := (*e.S()).StageSourceDeploymentManifest(req, account, app, manifest, candidate, true)
		if problem != nil {
			t.Fatalf("stage %s at %d%%: %v", app.Slug, traffic, problem)
		}
		candidate, err = store.CreateDeployment(state.ContextWithDeploymentEventSubscriptionConfig(ctx, apidserver.SourceRefManifestEventIntent(staged)), candidate)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SetDeploymentRootfs(ctx, candidate.ID, "/rootfs/"+candidate.ID, "project-quota/"+candidate.ID, 4096); err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDeploymentLive(ctx, candidate.ID); err != nil {
			t.Fatal(err)
		}
		return state.ProjectReleaseMember{AppID: app.ID, DeploymentID: candidate.ID}
	}
	grow, shrink, keep := newApp("quota-grow"), newApp("quota-shrink"), newApp("quota-keep")
	create(grow, 100, 3)
	stable := create(shrink, 100, 2)
	unchanged := create(keep, 100, 5)
	increased := create(grow, 0, 4)
	decreased := create(shrink, 0, 1)
	publish := func(middle state.ProjectReleaseMember) error {
		_, err := store.PublishProjectReleaseSet(ctx, account.ID, project.ID, "production", 1800,
			[]state.ProjectReleaseMember{increased, middle, unchanged})
		return err
	}
	var quota *pgconn.PgError
	if err := publish(stable); !errors.As(err, &quota) || quota.ConstraintName != "release_event_subscription_quota" {
		t.Fatalf("over-quota graph: %v", err)
	}
	if err := publish(decreased); err != nil {
		t.Fatalf("quota-neutral graph: %v", err)
	}
	if appCount, accountCount, err := store.EventSubscriptionQuotaCounts(ctx, grow.ID); err != nil || appCount != 4 || accountCount != 10 {
		t.Fatalf("subscription counts = %d/%d, %v", appCount, accountCount, err)
	}
}

func TestLegacyReleaseEventSubscriptionQuotaAtRollback(t *testing.T) {
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	ctx, account, store := t.Context(), (*e.Acct()).ID, (*e.Store()).(*state.PgStore)
	app, err := store.CreateApp(ctx, state.App{AccountID: account, Slug: "legacy-event-quota", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 2})
	if err != nil {
		t.Fatal(err)
	}
	createRelease := func(traffic int, specs []api.EventSubscriptionSpec) state.Deployment {
		t.Helper()
		dep, err := store.CreateDeployment(state.ContextWithDeploymentEventSubscriptionConfig(ctx, &state.DeploymentEventSubscriptionConfig{Subscriptions: specs}), state.Deployment{
			AppID: app.ID, Kind: state.DeploymentKindImage, Status: state.DeployPending, ImageDigest: "sha256:" + uuid.NewString(),
			TrafficPercent: traffic, TrafficPercentExplicit: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
			t.Fatal(err)
		}
		return dep
	}

	limit := api.MustLimitsFor(api.PlanHobby).EventSubscriptionsPerApp
	specs := make([]api.EventSubscriptionSpec, limit+1)
	for i := range specs {
		specs[i] = api.EventSubscriptionSpec{Source: "billing", Type: fmt.Sprintf("invoice.%d", i), Filter: json.RawMessage(`{}`)}
	}
	legacy := createRelease(100, specs)
	if _, err := (*e.Pool()).Exec(ctx, `UPDATE deployment_event_subscription_intents SET release_config = NULL WHERE deployment_id = $1`, legacy.ID); err != nil {
		t.Fatal(err)
	}
	current := createRelease(0, []api.EventSubscriptionSpec{})
	if _, err := store.UpdateDeploymentTraffic(ctx, current.ID, 100, legacy.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateAccountPlan(ctx, account, api.PlanHobby); err != nil {
		t.Fatal(err)
	}

	err = store.RestoreDeploymentTrafficIfCurrent(ctx, app.ID, legacy.ID, current.ID)
	var quota *pgconn.PgError
	if !errors.As(err, &quota) || quota.ConstraintName != "release_event_subscription_quota" {
		t.Fatalf("legacy rollback after downgrade = %v", err)
	}
	if deployment, err := store.DeploymentByID(ctx, current.ID); err != nil || deployment.TrafficPercent != 100 {
		t.Fatalf("rejected rollback moved traffic: %+v, %v", deployment, err)
	}
	if err := store.UpdateAccountPlan(ctx, account, api.PlanPro); err != nil {
		t.Fatal(err)
	}
	if err := store.RestoreDeploymentTrafficIfCurrent(ctx, app.ID, legacy.ID, current.ID); err != nil {
		t.Fatalf("legacy rollback after upgrade: %v", err)
	}
	subs, err := store.ListEventSubscriptionsForApp(ctx, app.ID)
	if err != nil || len(subs) != len(specs) {
		t.Fatalf("restored subscriptions = %v, %v", subs, err)
	}
	for _, sub := range subs {
		if !sub.Enabled {
			t.Fatalf("restored subscription %s is disabled", sub.ID)
		}
	}
}
