//go:build !no_pg

package apidserver_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestReleaseEventExecutionWatchPostgresHTTP(t *testing.T) {
	t.Run("with replacement", func(t *testing.T) { testReleaseEventExecutionWatchPostgresHTTP(t, false) })
	t.Run("without replacement", func(t *testing.T) { testReleaseEventExecutionWatchPostgresHTTP(t, true) })
}

func testReleaseEventExecutionWatchPostgresHTTP(t *testing.T, retire bool) {
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	// Judge each sample at once: this test records every answer before it
	// samples, so the grace for answers still in flight has nothing to wait for.
	store := (*e.Store()).(*state.PgStore).WithReleaseEventExecutionAnswerGrace(0)
	pool, ctx, account := *e.Pool(), t.Context(), *e.Acct()
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "invoice-execution"})
	if err != nil {
		t.Fatal(err)
	}
	staging, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: account.ID, ProjectID: project.ID, Slug: "staging"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{ID: uuid.NewString(), AccountID: account.ID, ProjectID: project.ID, Slug: "invoice-execution", Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 5,
		Manifest: state.AppManifest{RevisionPinTTLSeconds: 1800}})
	if err != nil {
		t.Fatal(err)
	}
	hook, err := store.CreateAppWebhook(ctx, state.AppWebhook{
		AccountID: account.ID, AppID: app.ID, Enabled: true, TargetURL: "https://release-notice.example.test/",
		SecretSealed: []byte("test-sealed"), EventFilter: []string{api.ReleaseEventExecutionFailureWebhook},
	})
	if err != nil {
		t.Fatal(err)
	}
	createRelease := func(traffic int) state.Deployment {
		t.Helper()
		const declaration = `event_triggers:
  - source: billing.*
    type: invoice.paid
    filter: '{"data":{"amount":{"$gt":100}}}'
`
		content := declaration
		if traffic == 0 {
			content += `event_loss_watch:
  min_events: 1
  max_event_loss: 0
event_execution_watch:
  min_events: 2
  max_failed_events: 0
`
		}
		manifest, err := gregalemanifest.ParseBytes([]byte(content))
		if err != nil {
			t.Fatal(err)
		}
		release := state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, Status: state.DeployPending,
			ImageDigest: "sha256:" + uuid.NewString(), TrafficPercent: traffic, TrafficPercentExplicit: true}
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/deployments", nil)
		staged, problem := (*e.S()).StageSourceDeploymentManifest(req, account, app, manifest, release, true)
		intent := apidserver.SourceRefManifestEventIntent(staged)
		if problem != nil || intent == nil || (intent.EventExecutionWatch != nil) != (traffic == 0) {
			t.Fatalf("stage manifest = %+v, %v", intent, problem)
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
	publish := func(id, environmentID string) {
		t.Helper()
		rec := e.Do(t, http.MethodPost, "/v1/events:publish", api.PublishEventRequest{
			ID: id, Source: "billing.us", Type: "invoice.paid", EnvironmentID: environmentID, Data: json.RawMessage(`{"amount":150}`),
		}, nil)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("publish %s = %d %s", id, rec.Code, rec.Body)
		}
	}

	stable, candidate := createRelease(100), createRelease(0)
	if report, err := store.ReadReleaseEventExecutionWatch(ctx, candidate.ID); err != nil || report != nil {
		t.Fatalf("dark release watch = %+v, %v", report, err)
	}
	publish("before-cutover", "")
	if _, err := store.UpdateDeploymentTraffic(ctx, candidate.ID, 100, stable.ID); err != nil {
		t.Fatal(err)
	}
	subs, err := store.ListEventSubscriptionsForApp(ctx, app.ID)
	if err != nil || len(subs) != 1 || !subs[0].Enabled {
		t.Fatalf("unchanged subscription = %+v, %v", subs, err)
	}
	lease := 30
	if _, err := store.EventAcknowledgmentPolicy(ctx, account.ID, app.ID, subs[0].ID, &lease); err != nil {
		t.Fatal(err)
	}
	stagingRelease, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage,
		Scope: staging.Slug, Status: state.DeployPending, TrafficPercent: 100, TrafficPercentExplicit: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, stagingRelease.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PublishProjectReleaseSet(ctx, account.ID, project.ID, staging.Slug, 1800,
		[]state.ProjectReleaseMember{{AppID: app.ID, DeploymentID: stagingRelease.ID}}); err != nil {
		t.Fatal(err)
	}
	stageSub, _, err := store.UpsertEventSubscriptionInScope(ctx, account.ID, app.ID, staging.Slug, "billing.*", "invoice.paid", nil)
	if err != nil {
		t.Fatal(err)
	}
	publish("invoice-staging", staging.ID)
	publish("invoice-retry", "")
	publish("invoice-ack", "")
	publish("invoice-unverified", "")
	settleReleaseRecoveryReceipts(t, store)
	var stagingTracked bool
	if err := pool.QueryRow(ctx, `SELECT release_event_watch_id IS NOT NULL
FROM event_execution_roots WHERE root_invocation_id = $1::uuid`,
		state.PublishedEventInvocationID(account.ID, "billing.us", "invoice-staging", stageSub.ID)).Scan(&stagingTracked); err != nil || stagingTracked {
		t.Fatalf("staging execution ledger root tracked by production watch = %t, %v", stagingTracked, err)
	}
	claim := func(id string) state.Invocation {
		t.Helper()
		invocation := state.PublishedEventInvocationID(account.ID, "billing.us", id, subs[0].ID)
		claimed, err := store.ClaimInvocation(ctx, invocation, "handler-watch-fixture", 60)
		if err != nil {
			t.Fatal(err)
		}
		return claimed
	}
	answer := func(inv state.Invocation, deploymentID string) {
		t.Helper()
		if err := store.RecordReleaseEventExecutionAnswer(ctx, inv, deploymentID); err != nil {
			t.Fatal(err)
		}
	}
	windows, err := store.DueReleaseEventExecutionWatches(ctx, 10)
	if err != nil || len(windows) != 1 {
		t.Fatalf("due watches = %v, %v", windows, err)
	}
	sample := func() *api.ReleaseEventExecutionWatch {
		t.Helper()
		report, err := store.SampleReleaseEventExecutionWatch(ctx, windows[0])
		if err != nil || report == nil {
			t.Fatalf("sample watch = %+v, %v", report, err)
		}
		return report
	}

	unverified := claim("invoice-unverified")
	if err := store.FailInvocation(ctx, unverified.ID, "transport refused", 0, 1, state.WithInvocationClaim(unverified)); err != nil {
		t.Fatal(err)
	}
	older := claim("before-cutover")
	answer(older, candidate.ID)
	if err := store.CompleteInvocationClaim(ctx, older.ID, state.InvocationClaim{Attempt: older.Attempts}, nil); err != nil {
		t.Fatal(err)
	}
	first := claim("invoice-retry")
	answer(first, candidate.ID)
	if err := store.FailInvocation(ctx, first.ID, "guest returned 500", time.Millisecond, 3, state.WithInvocationClaim(first)); err != nil {
		t.Fatal(err)
	}
	async := claim("invoice-ack")
	token, err := store.OfferEventAcknowledgment(ctx, async, 3, time.Second)
	if err != nil || token == "" {
		t.Fatalf("offer acknowledgment = %q, %v", token, err)
	}
	answer(async, candidate.ID)
	if _, err := store.AcceptEventAcknowledgment(ctx, async, token); err != nil {
		t.Fatal(err)
	}
	if r := sample(); r.ConfirmedEvents != 1 || r.Retried != 1 || r.Unknown != 1 || r.Pending != 1 ||
		r.Succeeded != 0 || r.AlertedAt != nil {
		t.Fatalf("before acknowledgment and minimum sample = %+v", r)
	}
	if _, err := store.EventAcknowledgment(ctx, account.ID, app.ID, async.ID, token, "complete", nil); err != nil {
		t.Fatal(err)
	}
	if r := sample(); r.Status != api.ReleaseEventLossWatchExceeded || r.ConfirmedEvents != 2 ||
		r.FailedEvents != 1 || r.Succeeded != 1 || r.AlertedAt == nil || len(r.Examples) != 1 || r.Examples[0].EventID != "invoice-retry" {
		t.Fatalf("breached handler watch = %+v", r)
	}
	lossWindows, err := store.DueReleaseEventLossWatches(ctx, 10)
	if err != nil || len(lossWindows) != 1 {
		t.Fatalf("routing watches = %v, %v", lossWindows, err)
	}
	if r, err := store.SampleReleaseEventLossWatch(ctx, lossWindows[0]); err != nil || r == nil || r.LostEventCount != 0 || r.MatchedCount != 3 {
		t.Fatalf("unchanged routing = %+v, %v", r, err)
	}

	publish("invoice-late-failure", "")
	settleReleaseRecoveryReceipts(t, store)
	late := claim("invoice-late-failure")
	answer(late, candidate.ID)
	if retire {
		if err := store.MarkDeploymentSuperseded(ctx, candidate.ID); err != nil {
			t.Fatal(err)
		}
	} else if err := store.RestoreDeploymentTrafficIfCurrent(ctx, app.ID, stable.ID, candidate.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.FailInvocation(ctx, late.ID, "finished after the cutover", 0, 1, state.WithInvocationClaim(late)); err != nil {
		t.Fatal(err)
	}
	if !retire {
		retry := claim("invoice-retry")
		answer(retry, stable.ID)
		if err := store.CompleteInvocationClaim(ctx, retry.ID, state.InvocationClaim{Attempt: retry.Attempts}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if r := sample(); r.FinishedAt == nil || r.Retried != 1 || r.Succeeded != 1 || r.FailedEvents != 1 || r.Pending != 1 {
		t.Fatalf("final sample after late failure and retry = %+v", r)
	}
	var uniqueNotice int
	var containsHook bool
	if err := pool.QueryRow(ctx, `SELECT count(*), coalesce(bool_or($3::uuid=ANY(recipient_webhook_ids)),false)
FROM app_webhook_event_outbox WHERE app_id=$1::uuid AND event=$2`, app.ID, api.ReleaseEventExecutionFailureWebhook, hook.ID).Scan(&uniqueNotice, &containsHook); err != nil || uniqueNotice != 1 || !containsHook {
		t.Fatalf("handler failure notices = %d, recipient=%t, err=%v", uniqueNotice, containsHook, err)
	}

	path := "/v1/deployments/" + candidate.ID
	var status api.ResourceStatus
	res := e.Do(t, http.MethodGet, path+"/status", nil, nil)
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &status) != nil ||
		status.EventExecutionWatch == nil || status.EventExecutionWatch.FailedEvents != 1 {
		t.Fatalf("release status = %d %s", res.Code, res.Body)
	}
	var timeline api.ReleaseTimeline
	res = e.Do(t, http.MethodGet, path+"/timeline", nil, nil)
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &timeline) != nil || timeline.EventExecutionWatch == nil {
		t.Fatalf("release timeline = %d %s", res.Code, res.Body)
	}
	if _, ok := timelineEvent(timeline, api.ReleaseEventEventExecutionFailed); !ok {
		t.Fatalf("timeline missing handler alert: %+v", timeline.Events)
	}
}
