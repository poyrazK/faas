//go:build !no_pg

package apidserver_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestReleaseEventHandlerCheckPostgresHTTP(t *testing.T) {
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	*(*e.S()).RehearsalNetworkEnabled() = true
	store := (*e.Store()).(*state.PgStore)
	pool, ctx, account := *e.Pool(), t.Context(), *e.Acct()
	app, err := store.CreateApp(ctx, state.App{
		ID: uuid.NewString(), AccountID: account.ID, Slug: "invoice-handler-check", Type: state.AppTypeApp,
		RAMMB: 512, MaxConcurrency: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	const subscriptions = `event_triggers:
  - source: billing.*
    type: invoice.paid
    filter: '{"data":{"amount":{"$gt":100}}}'
`
	const fixtures = `event_handler_check:
  timeout_seconds: 60
  fixtures:
    - name: invoice-paid
      source: billing.us
      type: invoice.paid
      data: '{"amount":150}'
      expect_result: '{"recorded":true}'
      require_ack: true
`
	create := func(traffic int, manifestText string) state.Deployment {
		t.Helper()
		manifest, err := gregalemanifest.ParseBytes([]byte(manifestText))
		if err != nil {
			t.Fatal(err)
		}
		d := state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, Status: state.DeployPending,
			ImageDigest: "sha256:" + uuid.NewString(), TrafficPercent: traffic, TrafficPercentExplicit: true}
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/deployments", nil)
		staged, problem := (*e.S()).StageSourceDeploymentManifest(req, account, app, manifest, d, true)
		intent := apidserver.SourceRefManifestEventIntent(staged)
		if problem != nil || intent == nil || (intent.EventHandlerCheck != nil) != (traffic == 0) {
			t.Fatalf("stage manifest = %+v, %v", intent, problem)
		}
		d, err = store.CreateDeployment(state.ContextWithDeploymentEventSubscriptionConfig(ctx, intent), d)
		if err != nil {
			t.Fatal(err)
		}
		key := "apps/" + app.Slug + "/" + d.ID + ".ext4"
		if err := store.SetDeploymentRootfs(ctx, d.ID, "/rootfs/"+d.ID, key, 4096); err != nil {
			t.Fatal(err)
		}
		d.RootfsKey = key
		if err := store.MarkDeploymentLive(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
		return d
	}
	stable := create(100, subscriptions)
	blockPromotion := func(d state.Deployment) {
		t.Helper()
		if _, err := store.UpdateDeploymentTraffic(ctx, d.ID, 100, stable.ID); !errors.Is(err, state.ErrReleaseEventHandlerCheckRequired) {
			t.Fatalf("promotion of %s = %v", d.ID, err)
		}
		if _, err := pool.Exec(ctx, `UPDATE deployments SET traffic_percent=100 WHERE id=$1::uuid`, d.ID); err == nil {
			t.Fatal("direct traffic update bypassed the gate")
		}
	}
	getCheck := func(d state.Deployment, method string, code int) api.ReleaseEventHandlerCheck {
		t.Helper()
		res := e.Do(t, method, "/v1/deployments/"+d.ID+"/event-handler-check", nil, nil)
		var report api.ReleaseEventHandlerCheck
		if res.Code != code || json.Unmarshal(res.Body.Bytes(), &report) != nil {
			t.Fatalf("%s check = %d %s", method, res.Code, res.Body)
		}
		return report
	}
	sample := func(d state.Deployment) api.ReleaseEventHandlerCheck {
		t.Helper()
		if err := store.SampleReleaseEventHandlerCheck(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
		return getCheck(d, http.MethodGet, http.StatusOK)
	}
	type fixtureRun struct{ app, slug, deployment, invocation string }
	start := func(d state.Deployment) fixtureRun {
		t.Helper()
		if report := getCheck(d, http.MethodGet, http.StatusOK); report.Status != "pending" || len(report.FixturesSHA256) != 64 {
			t.Fatalf("pending = %+v", report)
		}
		blockPromotion(d)
		first := getCheck(d, http.MethodPost, http.StatusAccepted)
		again := getCheck(d, http.MethodPost, http.StatusOK)
		if first.Status != "running" || first.StartedAt == nil || again.StartedAt == nil || !again.StartedAt.Equal(*first.StartedAt) {
			t.Fatalf("start = %+v, repeat = %+v", first, again)
		}
		var run fixtureRun
		var rootfs, auth, network, capture string
		err := pool.QueryRow(ctx, `SELECT a.id::text, a.slug, d.id::text, d.rootfs_key, a.public_auth_mode, p.network_mode, p.webhook_mode
FROM release_event_handler_checks c JOIN apps a ON a.id=c.sandbox_app_id
JOIN deployments d ON d.id=c.sandbox_deployment_id JOIN scenario_test_action_policies p ON p.app_id=a.id
WHERE c.deployment_id=$1::uuid`, d.ID).Scan(&run.app, &run.slug, &run.deployment, &rootfs, &auth, &network, &capture)
		if err != nil || run.app == app.ID || run.deployment == d.ID || rootfs != d.RootfsKey ||
			auth != state.AppPublicAuthModeInternalOnly || network != state.ScenarioNetworkContained || capture != state.ScenarioWebhookCaptureMode {
			t.Fatalf("sandbox %v, rootfs %q, auth %q, network %q, capture %q, err %v", run, rootfs, auth, network, capture, err)
		}
		// Stand in for the snapshot worker marking the contained guest ready.
		if err := store.MarkDeploymentLive(ctx, run.deployment); err != nil {
			t.Fatal(err)
		}
		if report := sample(d); report.Status != "running" {
			t.Fatalf("sandbox ready = %+v", report)
		}
		if err := pool.QueryRow(ctx, `SELECT invocation_id::text FROM release_event_handler_check_fixtures
WHERE deployment_id=$1::uuid AND name='invoice-paid'`, d.ID).Scan(&run.invocation); err != nil {
			t.Fatal(err)
		}
		return run
	}
	claim := func(run fixtureRun) state.Invocation {
		t.Helper()
		inv, err := store.ClaimInvocation(ctx, run.invocation, "handler-check-fixture", 60)
		if err != nil || inv.AppID != run.app {
			t.Fatalf("claim = %+v, %v", inv, err)
		}
		_, version, err := state.ResolveInvocationVersion(ctx, store, inv)
		if err != nil || version.DeploymentID != run.deployment {
			t.Fatalf("fixture dispatch = %+v, %v", version, err)
		}
		return inv
	}
	fail := func(inv state.Invocation, budget int) {
		t.Helper()
		if err := store.FailInvocation(ctx, inv.ID, "guest returned 500", time.Millisecond, budget, state.WithInvocationClaim(inv)); err != nil {
			t.Fatal(err)
		}
	}
	checkTimeline := func(d state.Deployment, status string, held bool) {
		t.Helper()
		res := e.Do(t, http.MethodGet, "/v1/deployments/"+d.ID+"/timeline", nil, nil)
		var timeline api.ReleaseTimeline
		if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &timeline) != nil || timeline.EventHandlerCheck == nil ||
			timeline.EventHandlerCheck.DeploymentID != d.ID || timeline.EventHandlerCheck.Status != status || (timeline.Phase == "held") != held {
			t.Fatalf("timeline = %d %s", res.Code, res.Body)
		}
		for _, kind := range []string{api.ReleaseEventHandlerCheckStarted, api.ReleaseEventHandlerCheckFinished} {
			if _, ok := timelineEvent(timeline, kind); !ok {
				t.Fatalf("timeline missing %s: %+v", kind, timeline.Events)
			}
		}
	}

	broken := create(0, subscriptions+fixtures)
	brokenRun := start(broken)
	fail(claim(brokenRun), 1)
	brokenReport := sample(broken)
	if brokenReport.Status != "failed" || brokenReport.Fixtures[0].Code != "handler_failed" {
		t.Fatalf("terminal failure = %+v", brokenReport)
	}
	blockPromotion(broken)
	checkTimeline(broken, "failed", true)

	expired := create(0, subscriptions+fixtures)
	start(expired)
	if _, err := pool.Exec(ctx, `UPDATE release_event_handler_checks SET deadline_at=clock_timestamp()-interval '1 second' WHERE deployment_id=$1::uuid`, expired.ID); err != nil {
		t.Fatal(err)
	}
	if report := sample(expired); report.Status != "timed_out" || report.Fixtures[0].Status != "timed_out" {
		t.Fatalf("timeout = %+v", report)
	}
	blockPromotion(expired)

	fixed := create(0, subscriptions+strings.Replace(fixtures, "150", "155", 1))
	fixedRun := start(fixed)
	fail(claim(fixedRun), 3)
	if report := sample(fixed); report.Status != "running" || report.Fixtures[0].Attempts != 1 {
		t.Fatalf("retry pending = %+v", report)
	}
	retried := claim(fixedRun)
	token, err := store.OfferEventAcknowledgment(ctx, retried, 3, time.Second)
	if err != nil || token == "" {
		t.Fatalf("offer acknowledgment = %q, %v", token, err)
	}
	if _, err := store.AcceptEventAcknowledgment(ctx, retried, token); err != nil {
		t.Fatal(err)
	}
	if report := sample(fixed); report.Status != "running" || report.Fixtures[0].Status != "awaiting_acknowledgment" {
		t.Fatalf("HTTP 202 evidence = %+v", report)
	}
	blockPromotion(fixed)
	runID := strings.ReplaceAll(fixed.ID, "-", "")
	result := json.RawMessage(`{"recorded":true}`)
	if _, err := store.ReleaseEventHandlerFixtureAcknowledgment(ctx, brokenRun.app, runID, fixedRun.slug, retried.ID, token, "complete", result); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("foreign sandbox acknowledgment = %v", err)
	}
	if _, err := store.ReleaseEventHandlerFixtureAcknowledgment(ctx, fixedRun.app, runID, fixedRun.slug, retried.ID, token, "complete", result); err != nil {
		t.Fatal(err)
	}
	report := sample(fixed)
	if report.DeploymentID != fixed.ID || len(report.ArtifactSHA256) != 64 || report.ArtifactSHA256 == brokenReport.ArtifactSHA256 ||
		report.FixturesSHA256 == brokenReport.FixturesSHA256 || report.Status != "passed" ||
		report.Fixtures[0].Attempts != 2 || !report.Fixtures[0].Acknowledged {
		t.Fatalf("corrected candidate = %+v", report)
	}
	if _, err := store.UpdateDeploymentTraffic(ctx, fixed.ID, 100, stable.ID); err != nil {
		t.Fatal(err)
	}
	checkTimeline(fixed, "passed", false)
}
