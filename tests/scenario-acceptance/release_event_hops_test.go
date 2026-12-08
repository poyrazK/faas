//go:build !no_pg

package scenarioacceptance_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/releaserouting"
	"github.com/onebox-faas/faas/pkg/apid/releasetimeline"
	"github.com/onebox-faas/faas/pkg/apid/trafficproblem"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/eventcontract"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
	"github.com/onebox-faas/faas/pkg/wire"
	"github.com/prometheus/client_golang/prometheus"
)

func TestReleaseEventHandlerHops(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	const payload = `{"invoice_id":"invoice-42"}`
	at := time.Date(2026, 11, 1, 0, 0, 0, 123456789, time.UTC)
	targetRoute := api.EventSubscriptionSpec{Source: "ledger", Type: "invoice.recorded",
		Filter: json.RawMessage(`{"data":{"invoice_id":"invoice-42"},"time":"2026-11-01T00:00:00.123456789Z"}`)}
	for _, tc := range []struct{ name, status, stage, code string }{
		{"retry_and_acknowledgment", "passed", "execution", ""},
		{"missing_output", "failed", "publish", "expected_event_missing"},
		{"missing_route", "failed", "routing", "subscriber_match_missing"},
		{"unexpected_route", "failed", "routing", "unexpected_subscriber_match"},
		{"terminal_failure", "failed", "execution", "subscriber_failed"},
		{"deadline", "timed_out", "execution", "subscriber_timed_out"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			tag := uuid.NewString()[:8]
			account, err := store.CreateAccount(ctx, tag+"@invoice-hop.example.test", api.PlanPro)
			mustOutputAssertion(t, err)
			stage := func(slug string, config state.DeploymentEventSubscriptionConfig) (state.App, state.Deployment) {
				t.Helper()
				app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: slug, Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 2})
				mustOutputAssertion(t, err)
				dep, err := store.CreateDeployment(state.ContextWithDeploymentEventSubscriptionConfig(ctx, &config), state.Deployment{
					AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + uuid.NewString(),
					Status: state.DeployPending, TrafficPercentExplicit: true,
				})
				mustOutputAssertion(t, err)
				mustOutputAssertion(t, store.SetDeploymentRootfs(ctx, dep.ID, "/rootfs/"+dep.ID, "apps/"+app.Slug+"/"+dep.ID+".ext4", 4096))
				mustOutputAssertion(t, store.MarkDeploymentLive(ctx, dep.ID))
				return app, dep
			}
			subscription := targetRoute
			if tc.name == "missing_route" {
				subscription.Filter = json.RawMessage(`{"data":{"invoice_id":"invoice-99"}}`)
			}
			accounting, target := stage("accounting-"+tag, state.DeploymentEventSubscriptionConfig{
				Subscriptions: []api.EventSubscriptionSpec{subscription}})
			routes := []api.EventSubscriptionSpec{}
			if tc.name == "unexpected_route" {
				routes = append(routes, targetRoute)
			}
			publisher, candidate := stage("billing-"+tag, state.DeploymentEventSubscriptionConfig{
				Subscriptions: routes, EventHandlerCheck: &api.ReleaseEventHandlerCheckPolicy{TimeoutSeconds: 60,
					Subscriber: &api.ReleaseEventHandlerSubscriber{App: accounting.Slug, DeploymentID: target.ID},
					Fixtures: []api.ReleaseEventHandlerFixture{{Name: "invoice-chain", Source: "billing.us", Type: "invoice.paid", Data: payload,
						ExpectEvent: &api.ReleaseEventHandlerExpectedEvent{Source: "ledger", Type: "invoice.recorded", Data: payload}}},
				},
			})
			reserve := func(original state.App) state.App {
				t.Helper()
				expires := time.Now().UTC().Add(time.Hour)
				app, err := store.CreateAppIfUnderQuota(ctx, state.App{AccountID: account.ID, Slug: "dev-" + original.Slug,
					Type: original.Type, AppProtocol: original.AppProtocol, RAMMB: 512, MaxConcurrency: 2, PreviewOfSlug: original.Slug,
					PreviewPrState: state.PreviewPrStateOpen, PreviewExpiresAt: &expires, PublicAuthMode: state.AppPublicAuthModeInternalOnly,
				}, api.MustLimitsFor(account.Plan))
				mustOutputAssertion(t, err)
				return app
			}
			pubSandbox, subSandbox := reserve(publisher), reserve(accounting)
			run := strings.ReplaceAll(candidate.ID, "-", "")
			mustOutputAssertion(t, store.RegisterScenarioTestMembers(ctx, account.ID, run, []state.ScenarioTestMember{
				{Workload: "event-handler", AppID: pubSandbox.ID, NetworkMode: state.ScenarioNetworkContained, WebhookMode: state.ScenarioWebhookCaptureMode},
				{Workload: "event-subscriber", AppID: subSandbox.ID, NetworkMode: state.ScenarioNetworkContained, WebhookMode: state.ScenarioWebhookCaptureMode},
			}))
			_, err = store.StartReleaseEventHandlerCheck(ctx, account.ID, candidate.ID, pubSandbox.ID, subSandbox.ID)
			mustOutputAssertion(t, err)
			var publisherDeployment, subscriberDeployment string
			mustOutputAssertion(t, pool.QueryRow(ctx, `SELECT c.sandbox_deployment_id::text,s.sandbox_deployment_id::text
				FROM release_event_handler_checks c JOIN release_event_handler_check_subscribers s USING(deployment_id)
				WHERE c.deployment_id=$1`, candidate.ID).Scan(&publisherDeployment, &subscriberDeployment))
			mustOutputAssertion(t, store.MarkDeploymentLive(ctx, publisherDeployment))
			mustOutputAssertion(t, store.MarkDeploymentLive(ctx, subscriberDeployment))
			sample := func() *api.ReleaseEventHandlerCheck {
				t.Helper()
				mustOutputAssertion(t, store.SampleReleaseEventHandlerCheck(ctx, candidate.ID))
				result, err := store.ReadReleaseEventHandlerCheck(ctx, candidate.ID)
				mustOutputAssertion(t, err)
				return result
			}
			sample()
			var primaryID string
			mustOutputAssertion(t, pool.QueryRow(ctx, `SELECT invocation_id::text FROM release_event_handler_check_fixtures WHERE deployment_id=$1`, candidate.ID).Scan(&primaryID))
			claim := func(id string) state.Invocation {
				t.Helper()
				inv, err := store.ClaimInvocation(ctx, id, "invoice-chain", 45)
				mustOutputAssertion(t, err)
				return inv
			}
			publish := func(caller, path string, body []byte, fixtureID string, want int) {
				t.Helper()
				handler := gateway.WithRehearsalPlatformAPI(http.NotFoundHandler(), func(context.Context, string) (string, error) {
					return caller, nil
				}, store)
				req := httptest.NewRequest(http.MethodPost, "http://"+api.ScenarioPlatformAPIHost+path, strings.NewReader(string(body)))
				if fixtureID != "" {
					req.Header.Set(api.ReleaseEventHandlerFixtureInvocationHeader, fixtureID)
				}
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, req)
				if w.Code != want {
					t.Fatalf("%s = %d %s, want %d", path, w.Code, w.Body, want)
				}
			}
			primary := claim(primaryID)
			if tc.name != "missing_output" {
				body, err := json.Marshal(api.PublishEventRequest{ID: "invoice-recorded-42", Source: "ledger", Type: "invoice.recorded", Data: json.RawMessage(payload), Time: &at})
				mustOutputAssertion(t, err)
				publish(pubSandbox.ID, "/v1/events:publish", body, primary.ID, http.StatusAccepted)
			}
			mustOutputAssertion(t, store.CompleteInvocationClaim(ctx, primary.ID, state.InvocationClaim{Attempt: primary.Attempts}, nil))
			report := sample()
			if tc.stage == "execution" {
				delivery := report.Fixtures[0].Delivery
				if report.Status != "running" || delivery.Status != "pending" || len(delivery.SubscriptionSHA256) != 64 || delivery.InvocationID == "" {
					t.Fatalf("queued hop = %+v, delivery = %+v", report, delivery)
				}
				if next := sample().Fixtures[0].Delivery; next.InvocationID != delivery.InvocationID {
					t.Fatalf("retrying the sampler changed the delivery: %+v", next)
				}
				inv := claim(delivery.InvocationID)
				var event eventcontract.Envelope
				mustOutputAssertion(t, json.Unmarshal(inv.Payload, &event))
				_, version, err := state.ResolveInvocationVersion(ctx, store, inv)
				mustOutputAssertion(t, err)
				if inv.AppID != subSandbox.ID || version.DeploymentID != subscriberDeployment ||
					event.ID != "invoice-recorded-42" || !event.Time.Equal(at) || !strings.Contains(string(event.Data), "invoice-42") {
					t.Fatalf("hop targeted %s with %+v and %s", inv.AppID, version, inv.Payload)
				}
				switch tc.name {
				case "retry_and_acknowledgment":
					mustOutputAssertion(t, store.FailInvocation(ctx, inv.ID, "subscriber returned 500", time.Millisecond, 3, state.WithInvocationClaim(inv)))
					time.Sleep(time.Millisecond)
					inv = claim(delivery.InvocationID)
					token, err := store.OfferEventAcknowledgment(ctx, inv, 3, time.Second)
					mustOutputAssertion(t, err)
					_, err = store.AcceptEventAcknowledgment(ctx, inv, token)
					mustOutputAssertion(t, err)
					pending := sample()
					if pending.Status != "running" || pending.Fixtures[0].Delivery.Status != "awaiting_acknowledgment" {
						t.Fatalf("subscriber 202 = %+v", pending)
					}
					_, err = store.UpdateDeploymentTraffic(ctx, candidate.ID, 100, "")
					if !errors.Is(err, state.ErrReleaseEventHandlerCheckRequired) {
						t.Fatalf("promotion after 202 = %v", err)
					}
					path := "/v1/apps/self/event-deliveries/" + inv.ID + "/acknowledgment/complete"
					body, err := json.Marshal(api.EventAcknowledgmentRequest{Token: token, Result: json.RawMessage(payload)})
					mustOutputAssertion(t, err)
					publish(pubSandbox.ID, path, body, "", http.StatusNotFound)
					publish(subSandbox.ID, path, body, "", http.StatusOK)
				case "terminal_failure":
					mustOutputAssertion(t, store.FailInvocation(ctx, inv.ID, "subscriber returned 500", time.Millisecond, 1, state.WithInvocationClaim(inv)))
				case "deadline":
					_, err := pool.Exec(ctx, `UPDATE release_event_handler_checks c SET deadline_at=i.completed_at+interval '100 microseconds'
						FROM invocations i WHERE c.deployment_id=$1 AND i.id=$2`, candidate.ID, primary.ID)
					mustOutputAssertion(t, err)
				}
				report = sample()
			}
			delivery := report.Fixtures[0].Delivery
			if report.Status != tc.status || report.Code != tc.code || delivery.Stage != tc.stage || delivery.Code != tc.code {
				t.Fatalf("check = %+v, delivery = %+v", report, delivery)
			}
			if tc.status == "passed" {
				checkReleaseEventPromotionRouting(t, pool, store, account.ID, publisher, candidate, accounting, target, report)
				checkReleaseEventRoutingWatch(t, pool, store, account.ID, publisher, candidate, accounting, at)
				if delivery.Attempts != 2 || !delivery.Acknowledged {
					t.Fatalf("subscriber execution evidence = %+v", delivery)
				}
			} else if _, err = store.UpdateDeploymentTraffic(ctx, candidate.ID, 100, ""); !errors.Is(err, state.ErrReleaseEventHandlerCheckRequired) {
				t.Fatalf("promotion after %s = %v", tc.name, err)
			}
		})
	}
}

func checkReleaseEventPromotionRouting(t *testing.T, pool *pgxpool.Pool, store *state.PgStore, account string,
	publisher state.App, candidate state.Deployment, subscriber state.App, target state.Deployment, rehearsal *api.ReleaseEventHandlerCheck,
) {
	t.Helper()
	ctx := t.Context()
	promote := func(ctx context.Context) error {
		_, err := store.UpdateDeploymentTraffic(ctx, candidate.ID, 100, "")
		return err
	}
	assertHold := func(err error, code, app, subscriptionID string) {
		t.Helper()
		var drift *state.ReleaseEventHandlerRoutingDriftError
		if !errors.As(err, &drift) || drift.Code != code || drift.App != app || drift.SubscriptionID != subscriptionID {
			t.Fatalf("promotion error = %v, want %s for %s/%s", err, code, app, subscriptionID)
		}
		problem := trafficproblem.Policy(err, nil)
		if problem == nil || problem.Status != http.StatusConflict || !strings.Contains(problem.Detail, code) {
			t.Fatalf("promotion problem = %+v", problem)
		}
		deployment, err := store.DeploymentByID(ctx, candidate.ID)
		mustOutputAssertion(t, err)
		if deployment.TrafficPercent != 0 {
			t.Fatalf("gated release serves %d%%", deployment.TrafficPercent)
		}
	}
	assertHold(promote(ctx), "subscriber_deployment_changed", subscriber.Slug, "")

	_, err := store.UpdateDeploymentTraffic(ctx, target.ID, 100, "")
	mustOutputAssertion(t, err)
	replacement, err := store.CreateDeployment(ctx, state.Deployment{
		AppID: subscriber.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + uuid.NewString(),
		Status: state.DeployPending, TrafficPercentExplicit: true,
	})
	mustOutputAssertion(t, err)
	mustOutputAssertion(t, store.SetDeploymentRootfs(ctx, replacement.ID, "/rootfs/"+replacement.ID,
		"apps/"+subscriber.Slug+"/"+replacement.ID+".ext4", 4096))
	mustOutputAssertion(t, store.MarkDeploymentLive(ctx, replacement.ID))
	_, err = store.UpdateDeploymentTraffic(ctx, replacement.ID, 25, target.ID)
	mustOutputAssertion(t, err)
	assertHold(promote(ctx), "subscriber_deployment_changed", subscriber.Slug, "")
	_, err = store.UpdateDeploymentTraffic(ctx, target.ID, 100)
	mustOutputAssertion(t, err)

	other, err := store.CreateApp(ctx, state.App{
		AccountID: account, Slug: "audit-" + publisher.Slug, Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 1,
	})
	mustOutputAssertion(t, err)
	_, _, err = store.UpsertEventSubscription(ctx, account, other.ID, "*", "invoice.*",
		json.RawMessage(`{"data":{"invoice_id":"other-invoice"}}`))
	mustOutputAssertion(t, err)
	versionOnly, _, err := store.UpsertEventSubscription(ctx, account, other.ID, "ledger", "invoice.*", json.RawMessage(`{}`))
	mustOutputAssertion(t, err)
	_, err = store.SetEventSubscriptionSchemaVersions(ctx, account, other.ID, versionOnly.ID, []string{"invoice.v9"})
	mustOutputAssertion(t, err)
	wildcard, _, err := store.UpsertEventSubscription(ctx, account, other.ID, "*", "*", json.RawMessage(`{}`))
	mustOutputAssertion(t, err)
	mustOutputAssertion(t, store.SetEventSubscriptionEnabled(ctx, wildcard.ID, account, other.ID, false))

	// Commit the wildcard while the promotion is waiting for the graph fence.
	// The would-be promotion must read the committed route before raising traffic.
	racing, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	writer, err := pool.Begin(racing)
	mustOutputAssertion(t, err)
	defer writer.Rollback(context.WithoutCancel(racing))
	_, err = writer.Exec(racing, "UPDATE event_subscriptions SET enabled=true WHERE id=$1", wildcard.ID)
	mustOutputAssertion(t, err)
	done := make(chan error, 1)
	go func() { done <- promote(racing) }()
	for {
		var waiting bool
		err := pool.QueryRow(racing, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname=current_database() AND wait_event_type='Lock' AND query LIKE '-- name: LockReleaseEventRoutingFence%')`).Scan(&waiting)
		mustOutputAssertion(t, err)
		if waiting {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("promotion returned before the route writer committed: %v", err)
		case <-time.After(20 * time.Millisecond):
		}
	}
	mustOutputAssertion(t, writer.Commit(racing))
	assertHold(<-done, "unexpected_subscription_match", other.Slug, wildcard.ID)

	rows, err := store.ListDeploymentAudit(ctx, candidate.ID, 30)
	mustOutputAssertion(t, err)
	in := releasetimeline.Inputs{Deployment: api.DeploymentResponse{ID: candidate.ID, Status: "live"},
		EventHandlerCheck: rehearsal, Now: time.Now().UTC()}
	for _, row := range rows {
		in.Audit = append(in.Audit, releasetimeline.AuditRow{ID: row.ID, At: row.At, Kind: string(row.Kind), Data: row.Data})
	}
	timeline := releasetimeline.Build(in)
	if timeline.EventHandlerCheck.Status != "passed" || timeline.Phase != api.ReleasePhaseHeld ||
		!strings.Contains(timeline.Summary, other.Slug) || !strings.Contains(timeline.Summary, wildcard.ID) {
		t.Fatalf("routing hold timeline = %+v", timeline)
	}
	foundHold := false
	for _, event := range timeline.Events {
		if event.Kind == api.ReleaseEventHeld && strings.Contains(event.Summary, wildcard.ID) {
			if event.TrafficPercent == nil || *event.TrafficPercent != 0 {
				t.Fatalf("routing hold event = %+v", event)
			}
			foundHold = true
		}
	}
	if !foundHold {
		t.Fatal("timeline has no hold event for the wildcard subscription")
	}

	mustOutputAssertion(t, store.DeleteEventSubscription(ctx, wildcard.ID, account, other.ID))
	if _, err := pool.Exec(ctx, "UPDATE deployments SET traffic_percent=100 WHERE id=$1", candidate.ID); err == nil {
		t.Fatal("raw traffic update bypassed the event routing proof")
	}
	// Full cutover replaces current publisher routes with its rehearsed intent.
	_, _, err = store.UpsertEventSubscription(ctx, account, publisher.ID, "*", "invoice.*", json.RawMessage(`{}`))
	mustOutputAssertion(t, err)
	_, err = pool.Exec(ctx, "DELETE FROM scenario_captured_events WHERE run_id=replace($1::text,'-','')", candidate.ID)
	mustOutputAssertion(t, err)
	mustOutputAssertion(t, promote(ctx))
}

func checkReleaseEventRoutingWatch(t *testing.T, pool *pgxpool.Pool, store *state.PgStore, account string, publisher state.App, candidate state.Deployment, subscriber state.App, eventTime time.Time) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	hook, err := store.CreateAppWebhook(ctx, state.AppWebhook{
		AppID: publisher.ID, AccountID: account, Enabled: true, TargetURL: "https://routing-notice.example.test/",
		SecretSealed: []byte("test-sealed"),
		EventFilter:  []string{api.ReleaseEventRoutingDriftWebhook, api.ReleaseEventRoutingRestoredWebhook},
	})
	mustOutputAssertion(t, err)
	other, err := store.CreateApp(ctx, state.App{
		AccountID: account, Slug: "monitor-" + publisher.Slug, Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 1,
	})
	mustOutputAssertion(t, err)
	_, _, err = store.UpsertEventSubscription(ctx, account, other.ID, "ledger", "invoice.recorded",
		json.RawMessage(`{"data":{"priority":true}}`))
	mustOutputAssertion(t, err)
	publish := func(id, producer string) {
		t.Helper()
		data := json.RawMessage(`{"invoice_id":"invoice-42"}`)
		switch id {
		case "healthy-in-window":
			data = json.RawMessage(`{"invoice_id":"invoice-42","priority":true}`)
		case "missed-during-drift":
			data = json.RawMessage(`{"invoice_id":"invoice-42","recovery_probe":true}`)
		}
		event, err := (eventcontract.Envelope{
			ID: id, Source: "ledger", Type: "invoice.recorded", Time: eventTime,
			Producer: eventcontract.AppProducer(producer), Data: data,
		}).Normalize(account, time.Now())
		mustOutputAssertion(t, err)
		body, err := json.Marshal(event)
		mustOutputAssertion(t, err)
		_, err = store.AcceptPublishedEvent(ctx, "scenario", account, body)
		mustOutputAssertion(t, err)
	}
	publish("before-incident-window", publisher.ID)
	completeRoutingImpactDeliveries(t, store)
	changes, stopListening, err := db.Subscribe(ctx, pool, []string{db.NotifyReleaseEventRoutingChanged})
	mustOutputAssertion(t, err)
	defer stopListening()
	done := make(chan struct{})
	go func() {
		defer close(done)
		releaserouting.Run(ctx, store, changes, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()
	defer func() {
		cancel()
		<-done
	}()

	read := func() []api.ReleaseEventRoutingIncident {
		t.Helper()
		incidents, err := store.ListReleaseEventRoutingIncidents(ctx, candidate.ID, 10)
		mustOutputAssertion(t, err)
		return incidents
	}
	drained := func() bool {
		t.Helper()
		due, err := store.DueReleaseEventRoutingWatches(ctx, 10)
		mustOutputAssertion(t, err)
		return len(due) == 0
	}
	waitFor := func(description string, ready func() bool) {
		t.Helper()
		// The fallback polls every 15 seconds. This deadline exercises the
		// committed revision wake, including the worker's debounce interval.
		deadline := time.Now().Add(8 * time.Second)
		for !ready() {
			if !time.Now().Before(deadline) {
				t.Fatalf("routing watch did not %s", description)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	waitFor("check the baseline", drained)
	if incidents := read(); len(incidents) != 0 {
		t.Fatalf("unchanged routing opened incidents %+v", incidents)
	}

	addWildcard := func() string {
		t.Helper()
		subscription, _, err := store.UpsertEventSubscription(ctx, account, other.ID, "*", "invoice.*", json.RawMessage(`{}`))
		mustOutputAssertion(t, err)
		return subscription.ID
	}
	publish("healthy-in-window", publisher.ID)
	completeRoutingImpactDeliveries(t, store)
	wildcard := addWildcard()
	publish("delivered-during-drift", publisher.ID)
	completeRoutingImpactDeliveries(t, store)
	waitFor("open the incident from the committed wildcard", func() bool { return len(read()) == 1 })
	first := read()[0]
	if _, err := store.PreviewReleaseEventRoutingRecovery(ctx, account, publisher.ID, candidate.ID, first.ID, ""); !errors.Is(err, state.ErrRoutingIncidentRecoveryNotRestored) {
		t.Fatalf("preview for unresolved routing incident = %v", err)
	}
	if first.Code != "unexpected_subscription_match" || first.Fixture != "invoice-chain" ||
		first.App != other.Slug || first.SubscriptionID != wildcard || first.ResolvedAt != nil {
		t.Fatalf("wildcard incident = %+v", first)
	}
	_, _, err = store.UpsertEventSubscription(ctx, account, other.ID, "different-source", "*", json.RawMessage(`{}`))
	mustOutputAssertion(t, err)
	waitFor("check the next revision", drained)
	if incidents := read(); len(incidents) != 1 || incidents[0].ID != first.ID {
		t.Fatalf("unchanged drift changed the open incident %+v", incidents)
	}

	subscriptions, err := store.ListEventSubscriptionsForApp(ctx, subscriber.ID)
	mustOutputAssertion(t, err)
	if len(subscriptions) != 1 {
		t.Fatalf("tested subscriptions = %+v", subscriptions)
	}
	intended := subscriptions[0].ID
	publish("failed-before-enqueue", publisher.ID)
	publish("unverified-before-enqueue", publisher.ID)
	finishRoutingImpactDeliveries(t, store, intended, "")
	var incompleteHistoryID int64
	err = pool.QueryRow(ctx, `UPDATE event_fanout_attempt_history h SET state='pending' FROM event_fanout_outbox o
		WHERE h.outbox_id=o.id AND o.account_id=$1 AND o.event_id='unverified-before-enqueue'
		  AND h.subscription_id=$2 AND h.action='fanout_attempt' RETURNING h.id`, account, intended).Scan(&incompleteHistoryID)
	mustOutputAssertion(t, err)
	mustOutputAssertion(t, store.SetEventSubscriptionEnabled(ctx, intended, account, subscriber.ID, false))
	publish("missed-during-drift", publisher.ID)
	publish("unrelated-publisher", other.ID)
	completeRoutingImpactDeliveries(t, store)
	mustOutputAssertion(t, store.SetEventSubscriptionEnabled(ctx, intended, account, subscriber.ID, true))
	publish("pending-during-drift", publisher.ID)
	mustOutputAssertion(t, store.DeleteEventSubscription(ctx, wildcard, account, other.ID))
	waitFor("resolve the incident", func() bool {
		incidents := read()
		return len(incidents) == 1 && incidents[0].ResolvedAt != nil
	})
	publish("after-restoration", publisher.ID)
	incidents := read()
	checkReleaseEventRoutingRecovery(t, pool, store, account, publisher, candidate, subscriber, intended, other, incidents[0])
	assertReleaseEventRoutingImpact(t, pool, store, account, publisher, candidate, incidents[0], incompleteHistoryID)
	assertWatchedRoutingTerminalOutcomes(t, pool, store, account, publisher.ID, candidate.ID, incidents[0].ID)
	timeline := releasetimeline.Build(releasetimeline.Inputs{Deployment: api.DeploymentResponse{
		ID: candidate.ID, Status: "live", TrafficPercent: 100,
	}, EventRoutingIncidents: incidents, Now: time.Now()})
	if len(timeline.Events) != 2 || timeline.Events[0].Kind != api.ReleaseEventRoutingDriftDetected ||
		!strings.Contains(timeline.Events[0].Summary, wildcard) || timeline.Events[0].RoutingIncidentID != first.ID ||
		timeline.Events[1].Kind != api.ReleaseEventRoutingRestored {
		t.Fatalf("routing watch timeline = %+v", timeline.Events)
	}

	for _, event := range []string{api.ReleaseEventRoutingDriftWebhook, api.ReleaseEventRoutingRestoredWebhook} {
		var count int
		var includesHook, correctPayload bool
		err := pool.QueryRow(ctx, `SELECT count(*), coalesce(bool_and($4::uuid=ANY(recipient_webhook_ids)),false),
			coalesce(bool_and(payload->>'subscription_id'=$5 AND payload->>'app'=$6),false)
			FROM app_webhook_event_outbox WHERE app_id=$1 AND source_id=$2 AND event=$3`,
			publisher.ID, first.ID, event, hook.ID, wildcard, other.Slug).Scan(&count, &includesHook, &correctPayload)
		mustOutputAssertion(t, err)
		if count != 1 || !includesHook || !correctPayload {
			t.Fatalf("%s notices = %d, includes webhook %v, correct evidence %v", event, count, includesHook, correctPayload)
		}
	}
	nextWildcard := addWildcard()
	waitFor("open an incident for a later drift", func() bool { return len(read()) == 2 })
	next := read()[0]
	if next.ID == first.ID || next.ResolvedAt != nil || next.SubscriptionID != nextWildcard {
		t.Fatalf("new drift = %+v, first = %+v", next, first)
	}
	var published int
	mustOutputAssertion(t, pool.QueryRow(ctx, `SELECT count(*) FROM event_fanout_outbox WHERE account_id=$1`, account).Scan(&published))
	if published != 8 {
		t.Fatalf("retained production receipts = %d, want eight after pruning the watched receipt", published)
	}
}

func checkReleaseEventRoutingRecovery(t *testing.T, pool *pgxpool.Pool, store *state.PgStore, account string, publisher state.App,
	deployment state.Deployment, subscriber state.App, subscription string, other state.App, incident api.ReleaseEventRoutingIncident,
) {
	t.Helper()
	ctx := t.Context()
	// These receipts share the acceptance time of the unrelated publication,
	// which came after the miss and before restoration. The page boundary must
	// also advance through rows with identical timestamps.
	const noisePrefix = "routing-recovery-page-noise-%"
	inserted, err := pool.Exec(ctx, `
		INSERT INTO event_fanout_outbox (account_id,source,event_id,event_type,event_data,payload,state,
		    created_at,delivered_at,recipient_snapshot)
		SELECT o.account_id,o.source,'routing-recovery-page-noise-'||n,o.event_type,o.event_data,
		    jsonb_set(o.payload,'{id}',to_jsonb('routing-recovery-page-noise-'||n)),'delivered',
		    o.created_at,o.delivered_at,'[]'::jsonb
		FROM event_fanout_outbox o CROSS JOIN generate_series(1,200) n
		WHERE o.account_id=$1 AND o.event_id='unrelated-publisher'`, account)
	mustOutputAssertion(t, err)
	if inserted.RowsAffected() != 200 {
		t.Fatalf("inserted %d unrelated receipts", inserted.RowsAffected())
	}
	defer func() {
		_, err := pool.Exec(ctx, "DELETE FROM event_fanout_outbox WHERE account_id=$1 AND event_id LIKE $2", account, noisePrefix)
		mustOutputAssertion(t, err)
	}()
	readPage := func(after string) (api.ReleaseEventRoutingRecoveryPreview, error) {
		return store.PreviewReleaseEventRoutingRecovery(ctx, account, publisher.ID, deployment.ID, incident.ID, after)
	}
	first, err := readPage("")
	mustOutputAssertion(t, err)
	if !first.Partial || first.NextCursor == "" || len(first.Groups) != 0 || first.ExaminedCount != 1 || first.UnverifiedCount != 1 ||
		len(first.UnverifiedReceipts) != 1 || first.UnverifiedReceipts[0].Receipt.EventID != "pending-during-drift" ||
		first.UnverifiedReceipts[0].Reason != api.ReleaseEventRoutingReasonRoutingPending ||
		len(first.CoverageReasons) != 0 || first.ScannedFrom == nil || first.ScannedThrough == nil || !first.ScannedThrough.Equal(first.WindowEnd) {
		t.Fatalf("first routing recovery page = %+v", first)
	}
	if _, err := readPage(first.NextCursor + "%"); !errors.Is(err, state.ErrReleaseEventRecoveryQuery) {
		t.Fatalf("malformed routing recovery cursor = %v", err)
	}
	preview, err := readPage(first.NextCursor)
	mustOutputAssertion(t, err)
	if !preview.Partial || preview.NextCursor != "" || preview.IncidentID != incident.ID || preview.SubscriberApp != subscriber.Slug ||
		preview.SubscriberDeployment == "" || len(preview.Groups) != 1 || preview.ExaminedCount != 5 || preview.UnverifiedCount != 1 ||
		len(preview.UnverifiedReceipts) != 1 || preview.UnverifiedReceipts[0].Receipt.EventID != "unverified-before-enqueue" ||
		preview.UnverifiedReceipts[0].Reason != api.ReleaseEventRoutingReasonHistoryMissing ||
		!preview.WindowStart.Equal(first.WindowStart) || !preview.WindowEnd.Equal(first.WindowEnd) ||
		preview.ScannedFrom == nil || !preview.ScannedFrom.Equal(preview.WindowStart) ||
		preview.ScannedThrough == nil || !preview.ScannedThrough.Equal(*first.ScannedFrom) {
		t.Fatalf("last routing recovery page = %+v", preview)
	}
	group := preview.Groups[0]
	if group.Target.SubscriptionID != subscription || len(group.Receipts) != 2 ||
		group.Receipts[0].EventID != "missed-during-drift" || group.Receipts[0].RoutingFailureCode != "" ||
		group.Receipts[1].EventID != "failed-before-enqueue" || group.Receipts[1].RoutingFailureCode != state.EventFanoutFailureCodeInvocationEnqueueFailed ||
		group.Receipts[1].RoutingFailedAt == nil {
		t.Fatalf("selected routing misses = %+v", group)
	}
	exact, err := store.RecheckReleaseEventRoutingReceipt(ctx, account, publisher.ID, deployment.ID, incident.ID,
		api.ReleaseEventRoutingReceiptQuery{EventSource: "ledger", EventID: "failed-before-enqueue"})
	mustOutputAssertion(t, err)
	if exact.Status != api.ReleaseEventRoutingReceiptEligible || exact.Recovery == nil || exact.Recovery.Selection == "" ||
		len(exact.Recovery.Receipts) != 1 || exact.Recovery.Receipts[0].EventID != group.Receipts[1].EventID ||
		exact.Receipt.RoutingFailureCode != group.Receipts[1].RoutingFailureCode {
		t.Fatalf("exact recovery offer = %+v", exact)
	}
	// This subscription matches only the actual missed event, leaving every
	// rehearsal fixture and the incident's restored status unchanged.
	competing, _, err := store.UpsertEventSubscription(ctx, account, other.ID, "ledger", "invoice.*", json.RawMessage(`{"data":{"recovery_probe":true}}`))
	mustOutputAssertion(t, err)
	approve := func() (api.EventReplayBackfillJobResponse, error) {
		return store.ApplyReleaseEventRoutingRecovery(ctx, account, publisher.ID, deployment.ID, incident.ID, group.Selection)
	}
	if _, err := approve(); !errors.Is(err, state.ErrReleaseEventRecoveryChanged) {
		t.Fatalf("approval with a competing route = %v", err)
	}
	mustOutputAssertion(t, store.DeleteEventSubscription(ctx, competing.ID, account, other.ID))

	job, err := approve()
	mustOutputAssertion(t, err)
	repeated, err := approve()
	mustOutputAssertion(t, err)
	if job.ID == "" || repeated.ID != job.ID {
		t.Fatalf("approved backfill IDs = %q, %q", job.ID, repeated.ID)
	}
	_, err = pool.Exec(ctx, "UPDATE event_replay_job_items SET state='enqueued' WHERE job_id=$1", job.ID)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.ConstraintName != "routing_recovery_admission_required" {
		t.Fatalf("unguarded worker update = %v", err)
	}

	var failuresProven int
	for i := 0; i < len(group.Receipts); i++ {
		work, err := store.ClaimDuePublishedEventRecipient(ctx, time.Now())
		mustOutputAssertion(t, err)
		if work.BackfillJobID != job.ID || work.Recipient.ID != subscription {
			t.Fatalf("claimed recipient = %+v", work)
		}
		claim := state.PublishedEventRoutingClaim{OutboxID: work.OutboxID, SubscriptionID: work.Recipient.ID,
			ClaimToken: work.ClaimToken, Generation: work.Generation, BackfillJobID: work.BackfillJobID}

		var failureID *int64
		err = pool.QueryRow(ctx, "SELECT routing_failure_history_id FROM event_replay_job_items WHERE job_id=$1 AND outbox_id=$2", job.ID, work.OutboxID).Scan(&failureID)
		mustOutputAssertion(t, err)
		if failureID != nil {
			failuresProven++
			// A worker that sets only the original route marker cannot enqueue
			// a failed captured recipient, even when the route is healthy.
			tx, err := pool.Begin(ctx)
			mustOutputAssertion(t, err)
			_, err = tx.Exec(ctx, "SELECT set_config('faas.routing_recovery_admission',$1,true)", job.ID+":"+strconv.FormatInt(work.OutboxID, 10))
			mustOutputAssertion(t, err)
			_, err = tx.Exec(ctx, "UPDATE event_replay_job_items SET state='enqueued' WHERE job_id=$1 AND outbox_id=$2", job.ID, work.OutboxID)
			if !errors.As(err, &pgErr) || pgErr.ConstraintName != "routing_recovery_failure_admission_required" {
				t.Fatalf("enqueue without failure evidence = %v", err)
			}
			mustOutputAssertion(t, tx.Rollback(ctx))
			_, err = pool.Exec(ctx, "UPDATE event_fanout_attempt_history SET state='pending' WHERE id=$1", *failureID)
			mustOutputAssertion(t, err)
			if result, err := store.AdmitPublishedEventRecipient(ctx, claim); !errors.Is(err, state.ErrReleaseEventRecoveryChanged) || result.InvocationCreated {
				t.Fatalf("worker admission with changed failure evidence = %+v, %v", result, err)
			}
			_, err = pool.Exec(ctx, "UPDATE event_fanout_attempt_history SET state='failed' WHERE id=$1", *failureID)
			mustOutputAssertion(t, err)
		} else {
			competing, _, err := store.UpsertEventSubscription(ctx, account, other.ID, "ledger", "invoice.*", json.RawMessage(`{"data":{"recovery_probe":true}}`))
			mustOutputAssertion(t, err)
			if result, err := store.AdmitPublishedEventRecipient(ctx, claim); !errors.Is(err, state.ErrRoutingIncidentRecoveryNotRestored) || result.InvocationCreated {
				t.Fatalf("worker admission with a competing route = %+v, %v", result, err)
			}
			mustOutputAssertion(t, store.DeleteEventSubscription(ctx, competing.ID, account, other.ID))
		}
		result, err := store.AdmitPublishedEventRecipient(ctx, claim)
		mustOutputAssertion(t, err)
		if !result.InvocationCreated {
			t.Fatalf("recovered routing result = %+v", result)
		}
		inv, err := store.ClaimInvocation(ctx, result.DeliveryID, "routing-recovery", 45)
		mustOutputAssertion(t, err)
		var headers map[string]string
		mustOutputAssertion(t, json.Unmarshal(inv.Headers, &headers))
		if headers[api.RevisionHeader] != preview.SubscriberDeployment {
			t.Fatalf("recovered invocation pin = %q, want %q", headers[api.RevisionHeader], preview.SubscriberDeployment)
		}
		if failureID != nil && headers["x-gregale-event-id"] != "failed-before-enqueue" {
			t.Fatalf("failed receipt invocation = %+v", headers)
		}
		mustOutputAssertion(t, store.CompleteInvocationClaim(ctx, inv.ID, state.InvocationClaim{Attempt: inv.Attempts}, nil))
	}
	if failuresProven != 1 {
		t.Fatalf("recovered %d captured failures, want one", failuresProven)
	}
	status, err := store.ReadReleaseEventRecoveryStatus(ctx, account, publisher.ID, deployment.ID)
	mustOutputAssertion(t, err)
	if status == nil || len(status.Jobs) != 1 {
		t.Fatalf("publisher release recovery status = %+v", status)
	}
	verified := status.Jobs[0]
	if verified.RoutingIncidentID != incident.ID || verified.JobID != job.ID || verified.VerifiedAt == nil ||
		verified.Execution.Succeeded != 2 || verified.Execution.SavedResults != 2 {
		t.Fatalf("publisher release recovery evidence = %+v", verified)
	}
	t.Run("incident_recovery_status", func(t *testing.T) {
		assertReleaseRoutingRecoveryStatus(t, pool, store, account, publisher.ID, deployment.ID, incident.ID, job.ID, other.ID)
	})
	refreshed, err := readPage(first.NextCursor)
	mustOutputAssertion(t, err)
	if len(refreshed.Groups) != 0 {
		t.Fatalf("recovered receipt is still selectable: %+v", refreshed.Groups)
	}
	if work, err := store.ClaimDuePublishedEventRecipient(ctx, time.Now()); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("unexpected second delivery = %+v, %v", work, err)
	}

	// Model a long-running incident whose early receipts are outside retention.
	var windowID string
	var openedAt, healthyAt time.Time
	err = pool.QueryRow(ctx, `SELECT w.id::text, w.opened_at, i.last_healthy_at
		FROM release_event_routing_incidents i JOIN release_event_windows w ON w.id=i.window_id
		WHERE i.id=$1`, incident.ID).Scan(&windowID, &openedAt, &healthyAt)
	mustOutputAssertion(t, err)
	updateCheckpoints := func(opened, healthy time.Time) {
		t.Helper()
		_, err := pool.Exec(ctx, `WITH boundary AS (UPDATE release_event_windows SET opened_at=$1 WHERE id=$2)
			UPDATE release_event_routing_incidents SET last_healthy_at=$3 WHERE id=$4`, opened, windowID, healthy, incident.ID)
		mustOutputAssertion(t, err)
	}
	defer updateCheckpoints(openedAt, healthyAt)
	early := time.Now().Add(-2 * api.EventSettledRetentionMax())
	updateCheckpoints(early, early)
	if _, err := readPage(first.NextCursor); !errors.Is(err, state.ErrReleaseEventRecoveryChanged) {
		t.Fatalf("cursor for a changed incident window = %v", err)
	}
	clipped, err := readPage("")
	mustOutputAssertion(t, err)
	if !clipped.Partial || len(clipped.CoverageReasons) != 1 || clipped.CoverageReasons[0] != "receipt_retention" ||
		clipped.NextCursor == "" || clipped.UnverifiedCount != 1 {
		t.Fatalf("retention-limited routing recovery page = %+v", clipped)
	}
	tail, err := readPage(clipped.NextCursor)
	mustOutputAssertion(t, err)
	if !tail.Partial || tail.NextCursor != "" || tail.UnverifiedCount != 1 || len(tail.CoverageReasons) != 1 ||
		tail.CoverageReasons[0] != "receipt_retention" || tail.ScannedFrom == nil || !tail.ScannedFrom.After(tail.WindowStart) {
		t.Fatalf("retention-limited final page = %+v", tail)
	}
}

func assertReleaseRoutingRecoveryStatus(t *testing.T, pool *pgxpool.Pool, store *state.PgStore, account, app, deployment, incident, completedJob, otherApp string) {
	t.Helper()
	ctx := t.Context()
	const eventID = "unwatched-routing-retry"
	var outboxID int64
	var acceptedAt time.Time
	err := pool.QueryRow(ctx, `INSERT INTO event_fanout_outbox (account_id,source,event_id,event_type,event_data,payload,state,created_at,delivered_at,recipient_snapshot)
		SELECT account_id,source,$2,event_type,event_data,jsonb_set(payload,'{id}',to_jsonb($2::text)),'delivered',created_at,clock_timestamp(),'[]'::jsonb
		FROM event_fanout_outbox WHERE account_id=$1 AND event_id='pending-during-drift' RETURNING id,created_at`, account, eventID).Scan(&outboxID, &acceptedAt)
	mustOutputAssertion(t, err)
	defer func() {
		_, err := pool.Exec(ctx, "DELETE FROM event_fanout_outbox WHERE id=$1", outboxID)
		mustOutputAssertion(t, err)
	}()
	offer, err := store.RecheckReleaseEventRoutingReceipt(ctx, account, app, deployment, incident,
		api.ReleaseEventRoutingReceiptQuery{EventSource: "ledger", EventID: eventID, ExpectedAcceptedAt: &acceptedAt})
	mustOutputAssertion(t, err)
	if offer.Recovery == nil {
		t.Fatalf("unwatched receipt is missing its approval selection: %+v", offer)
	}
	job, err := store.ApplyReleaseEventRoutingRecovery(ctx, account, app, deployment, incident, offer.Recovery.Selection)
	mustOutputAssertion(t, err)
	defer func() {
		_, err := pool.Exec(ctx, "DELETE FROM event_replay_jobs WHERE id=$1", job.ID)
		mustOutputAssertion(t, err)
	}()
	read := func(options api.ReleaseEventRoutingRecoveryStatusOptions) api.ReleaseEventRoutingRecoveryStatus {
		t.Helper()
		page, err := store.ReadReleaseEventRoutingRecoveryStatus(ctx, account, app, deployment, incident, options)
		mustOutputAssertion(t, err)
		return page
	}
	first := read(api.ReleaseEventRoutingRecoveryStatusOptions{Limit: 1})
	if first.IncidentID != incident || first.NextCursor == "" || len(first.Items) != 1 || first.Items[0].EventID != eventID ||
		first.Items[0].Status != api.ReleaseEventRoutingRecoveryRoutingPending {
		t.Fatalf("first incident recovery status page = %+v", first)
	}
	now := time.Now().UTC()
	work, err := store.ClaimDuePublishedEventRecipient(ctx, now)
	mustOutputAssertion(t, err)
	if work.BackfillJobID != job.ID || work.OutboxID != outboxID {
		t.Fatalf("claimed unexpected work for unwatched receipt: %+v", work)
	}
	const failureCode = state.EventFanoutFailureCodeInvocationEnqueueFailed
	failRouting := func(work *state.PublishedEventRecipientWork) {
		t.Helper()
		now := time.Now().UTC()
		mustOutputAssertion(t, store.FinishPublishedEventRecipient(ctx, work, state.PublishedEventRecipientProgress{
			State: state.PublishedEventRecipientFailed, Attempts: work.TotalAttempts, UpdatedAt: now,
			RetryGeneration: work.Generation, Retryable: true, RetryStopReason: "max_attempts", FailureCode: failureCode,
		}, now))
	}
	failRouting(work)
	page := read(api.ReleaseEventRoutingRecoveryStatusOptions{})
	if len(page.Items) != 3 || page.Items[0].JobID != job.ID || page.Items[0].Status != api.ReleaseEventRoutingRecoveryRoutingRetryable ||
		!page.Items[0].ReceiptAvailable || !page.Items[0].AcceptedAt.Equal(acceptedAt) || page.Items[0].ItemURL != api.EventReplayBackfillItemURL(job.ID, outboxID) ||
		page.Items[0].RoutingReason != failureCode || page.Items[0].RoutingAttempts != work.TotalAttempts || page.Items[0].Execution != nil {
		t.Fatalf("incident recovery view after retryable failure = %+v", page)
	}
	older := read(api.ReleaseEventRoutingRecoveryStatusOptions{After: first.NextCursor})
	if older.NextCursor != "" || len(older.Items) != 2 || older.Items[0].EventID == older.Items[1].EventID {
		t.Fatalf("remaining incident recovery status page = %+v", older)
	}
	for _, item := range older.Items {
		if item.JobID != completedJob || item.Status != api.ReleaseEventRoutingRecoveryHandlerTerminal || item.Execution == nil ||
			item.Execution.State != "succeeded" || item.Execution.Source != "recovery_result" || item.Retry != nil {
			t.Fatalf("completed handler missing from incident recovery status: %+v", item)
		}
	}
	retryable := read(api.ReleaseEventRoutingRecoveryStatusOptions{Limit: 1, RetryableOnly: true})
	if len(retryable.Items) != 1 || retryable.Items[0].EventID != eventID || retryable.NextCursor != "" || retryable.Items[0].Retry == nil {
		t.Fatalf("retryable filter across jobs = %+v", retryable)
	}
	if _, err := store.ReadReleaseEventRoutingRecoveryStatus(ctx, account, app, deployment, incident,
		api.ReleaseEventRoutingRecoveryStatusOptions{After: first.NextCursor, RetryableOnly: true}); !errors.Is(err, state.ErrReleaseEventRecoveryQuery) {
		t.Fatalf("status accepted a cursor for a different filter: %v", err)
	}
	if _, err := store.ReadReleaseEventRoutingRecoveryStatus(ctx, account, uuid.NewString(), deployment, incident,
		api.ReleaseEventRoutingRecoveryStatusOptions{}); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("status is accessible under the wrong publisher: %v", err)
	}
	request := *retryable.Items[0].Retry
	if request.JobID != job.ID || request.AcceptanceID != strconv.FormatInt(outboxID, 10) ||
		!request.ExpectedAcceptedAt.Equal(acceptedAt) || request.ExpectedGeneration != strconv.FormatInt(work.Generation, 10) {
		t.Fatalf("retry details lost the acceptance or generation: %+v", request)
	}
	publisher, err := store.AppByID(ctx, app)
	mustOutputAssertion(t, err)
	authorization := state.RoutingRecoveryRetryAuthorization{AppOrgID: publisher.OrgID, Actor: state.OrgAccessFence{AccountID: account}}
	retry := func(request api.ReleaseEventRoutingRecoveryRetryRequest) (api.EventReplayBackfillRetryResponse, error) {
		return store.RetryReleaseEventRoutingRecoveryItem(ctx, account, app, deployment, incident, request, authorization)
	}
	if _, err := store.RetryReleaseEventRoutingRecoveryItem(ctx, account, app, deployment, uuid.NewString(), request, authorization); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("retry under an unrelated incident: %v", err)
	}
	wrongAcceptance := request
	wrongAcceptance.ExpectedAcceptedAt = acceptedAt.Add(time.Microsecond)
	if _, err := retry(wrongAcceptance); !errors.Is(err, state.ErrEventReplayAcceptanceChanged) {
		t.Fatalf("retry with the wrong acceptance timestamp: %v", err)
	}
	competing, _, err := store.UpsertEventSubscription(ctx, account, otherApp, "ledger", "invoice.*", json.RawMessage(`{}`))
	mustOutputAssertion(t, err)
	if _, err := retry(request); !errors.Is(err, state.ErrRoutingIncidentRecoveryNotRestored) {
		t.Fatalf("retry while the tested route is changed: %v", err)
	}
	mustOutputAssertion(t, store.DeleteEventSubscription(ctx, competing.ID, account, otherApp))
	assertConcurrentRoutingRecoveryRetry(t, request, retry)
	page = read(api.ReleaseEventRoutingRecoveryStatusOptions{})
	if len(page.Items) != 3 || page.Items[0].JobID != job.ID || page.Items[0].Status != api.ReleaseEventRoutingRecoveryRoutingPending || page.Items[0].Retry != nil {
		t.Fatalf("retried item should be pending in the same job: %+v", page)
	}
	for _, item := range page.Items[1:] {
		if item.JobID != completedJob || item.Status != api.ReleaseEventRoutingRecoveryHandlerTerminal || item.Execution == nil || item.Execution.State != "succeeded" {
			t.Fatalf("retry changed a successful delivery: %+v", item)
		}
	}
	newWork, err := store.ClaimDuePublishedEventRecipient(ctx, time.Now())
	mustOutputAssertion(t, err)
	if newWork.OutboxID != outboxID || newWork.BackfillJobID != job.ID || newWork.Generation != work.Generation+1 {
		t.Fatalf("unexpected work after retry: %+v", newWork)
	}
	failRouting(newWork)
	if _, err := retry(request); !errors.Is(err, state.ErrEventReplayGenerationChanged) {
		t.Fatalf("stale retry requeued a later failed attempt: %v", err)
	}
	page = read(api.ReleaseEventRoutingRecoveryStatusOptions{Limit: 1})
	if len(page.Items) != 1 || page.Items[0].Retry == nil || page.Items[0].Retry.ExpectedGeneration != strconv.FormatInt(newWork.Generation, 10) {
		t.Fatalf("new failed generation should have its own retry details: %+v", page)
	}
	request = *page.Items[0].Retry
	deferRetry := func(request api.ReleaseEventRoutingRecoveryRetryRequest) {
		t.Helper()
		if _, err := retry(request); !errors.Is(err, state.ErrEventReplayBackfillQuota) {
			t.Fatalf("occupied slot should block direct routing retry: %v", err)
		}
		for range 2 {
			result, err := store.DeferReleaseEventRoutingRecoveryRetry(ctx, account, app, deployment, incident, request, authorization)
			mustOutputAssertion(t, err)
			if !result.WaitingForCapacity || result.Job.ID != request.JobID || result.RetriedCount != 0 {
				t.Fatalf("deferred retry should wait in its original job: %+v", result)
			}
		}
	}
	blocker := occupyRoutingRetryBackfillSlot(t, pool, job.ID)
	deferRetry(request)
	page = read(api.ReleaseEventRoutingRecoveryStatusOptions{RetryableOnly: true})
	if len(page.Items) != 1 || page.Items[0].Retry != nil || page.Items[0].DeferredRetry == nil || page.Items[0].DeferredRetry.State != "waiting" {
		t.Fatalf("status should preserve the deferred retry: %+v", page)
	}
	worked, err := state.NewPgStore(pool).ProcessNextReleaseEventRoutingDeferredRetry(ctx, time.Now().Add(time.Second))
	mustOutputAssertion(t, err)
	if !worked {
		t.Fatal("restarted worker did not see waiting retry")
	}
	page = read(api.ReleaseEventRoutingRecoveryStatusOptions{Limit: 1})
	if len(page.Items) != 1 || page.Items[0].RoutingState != "failed" || page.Items[0].DeferredRetry == nil || page.Items[0].DeferredRetry.State != "waiting" {
		t.Fatalf("occupied slot should preserve failure and waiting state: %+v", page)
	}
	_, err = store.CancelEventReplayBackfill(ctx, account, blocker)
	mustOutputAssertion(t, err)
	now = time.Now().Add(time.Minute)
	assertDeferredRoutingRetryRunsOnce(t, pool, now)
	page = read(api.ReleaseEventRoutingRecoveryStatusOptions{Limit: 1})
	if len(page.Items) != 1 || page.Items[0].RoutingState != "pending" || page.Items[0].JobID != job.ID ||
		page.Items[0].DeferredRetry == nil || page.Items[0].DeferredRetry.State != "queued" {
		t.Fatalf("deferred retry should requeue into the original job: %+v", page)
	}
	deferredWork, err := store.ClaimDuePublishedEventRecipient(ctx, time.Now())
	mustOutputAssertion(t, err)
	if deferredWork.OutboxID != outboxID || deferredWork.BackfillJobID != job.ID || deferredWork.Generation != newWork.Generation+1 {
		t.Fatalf("concurrent deferred retry should increment the generation once: %+v", deferredWork)
	}
	failRouting(deferredWork)
	page = read(api.ReleaseEventRoutingRecoveryStatusOptions{Limit: 1})
	if page.Items[0].Retry == nil {
		t.Fatalf("new failed attempt is missing its retry details: %+v", page)
	}
	request = *page.Items[0].Retry
	blocker = occupyRoutingRetryBackfillSlot(t, pool, job.ID)
	deferRetry(request)
	_, err = store.CancelEventReplayBackfill(ctx, account, blocker)
	mustOutputAssertion(t, err)
	_, err = retry(request)
	mustOutputAssertion(t, err)
	worked, err = state.NewPgStore(pool).ProcessNextReleaseEventRoutingDeferredRetry(ctx, now)
	mustOutputAssertion(t, err)
	page = read(api.ReleaseEventRoutingRecoveryStatusOptions{Limit: 1})
	if !worked || page.Items[0].DeferredRetry == nil || page.Items[0].DeferredRetry.State != "stopped" || page.Items[0].DeferredRetry.Reason != "attempt_changed" {
		t.Fatalf("an attempt retried by another operator should stop the deferred retry: %+v", page)
	}
	if _, err := store.DeferReleaseEventRoutingRecoveryRetry(ctx, account, app, deployment, incident, request, authorization); !errors.Is(err, state.ErrReleaseEventRecoveryChanged) {
		t.Fatalf("saving an already stopped, superseded attempt should report the change: %v", err)
	}
	deferredWork, err = store.ClaimDuePublishedEventRecipient(ctx, time.Now())
	mustOutputAssertion(t, err)
	failRouting(deferredWork)
	page = read(api.ReleaseEventRoutingRecoveryStatusOptions{Limit: 1})
	request = *page.Items[0].Retry
	blocker = occupyRoutingRetryBackfillSlot(t, pool, job.ID)
	deferRetry(request)
	// Removing the receipt closes the retry path while the approved item remains inspectable.
	_, err = pool.Exec(ctx, "DELETE FROM event_fanout_outbox WHERE id=$1", outboxID)
	mustOutputAssertion(t, err)
	if _, err := retry(request); !errors.Is(err, state.ErrRoutingReceiptReviewExpired) {
		t.Fatalf("retry of a pruned receipt: %v", err)
	}
	worked, err = state.NewPgStore(pool).ProcessNextReleaseEventRoutingDeferredRetry(ctx, now)
	mustOutputAssertion(t, err)
	if !worked {
		t.Fatal("worker did not close deferred retry with a pruned receipt")
	}
	_, err = store.CancelEventReplayBackfill(ctx, account, blocker)
	mustOutputAssertion(t, err)
	retryable = read(api.ReleaseEventRoutingRecoveryStatusOptions{RetryableOnly: true})
	page = read(api.ReleaseEventRoutingRecoveryStatusOptions{Limit: 1})
	if len(retryable.Items) != 0 || len(page.Items) != 1 || page.Items[0].ReceiptAvailable ||
		page.Items[0].Status != api.ReleaseEventRoutingRecoveryRoutingTerminal || page.Items[0].DeferredRetry == nil ||
		page.Items[0].DeferredRetry.State != "stopped" || page.Items[0].DeferredRetry.Reason != "receipt_expired" {
		t.Fatalf("incident recovery status after retry receipt expired: %+v, retryable %+v", page, retryable)
	}
	assertReleaseRoutingRetryBatch(t, pool, account, app, deployment, incident, authorization, older.Items[0], failRouting)
}

func assertReleaseRoutingRetryBatch(t *testing.T, pool *pgxpool.Pool, account, app, deployment, incident string,
	authorization state.RoutingRecoveryRetryAuthorization, completed api.ReleaseEventRoutingRecoveryStatusItem,
	failRouting func(*state.PublishedEventRecipientWork),
) {
	t.Helper()
	ctx := t.Context()
	store := state.NewPgStore(pool)
	var fixtureJobs []string
	var fixtureReceipts []int64
	var fixtureBatches []string
	var fixtureInvocations []string
	defer func() {
		for _, id := range fixtureBatches {
			_, err := pool.Exec(ctx, "DELETE FROM release_event_routing_retry_batches WHERE id=$1", id)
			mustOutputAssertion(t, err)
		}
		for _, id := range fixtureJobs {
			_, err := pool.Exec(ctx, "DELETE FROM event_replay_jobs WHERE id=$1", id)
			mustOutputAssertion(t, err)
		}
		for _, id := range fixtureInvocations {
			_, err := pool.Exec(ctx, "DELETE FROM invocations WHERE id=$1", id)
			mustOutputAssertion(t, err)
		}
		for _, id := range fixtureReceipts {
			_, err := pool.Exec(ctx, "DELETE FROM event_fanout_outbox WHERE id=$1", id)
			mustOutputAssertion(t, err)
		}
	}()
	newRetryable := func(eventID string) api.ReleaseEventRoutingRecoveryRetryRequest {
		t.Helper()
		var outboxID int64
		var acceptedAt time.Time
		err := pool.QueryRow(ctx, `INSERT INTO event_fanout_outbox
			(account_id,source,event_id,event_type,event_data,payload,state,created_at,delivered_at,recipient_snapshot)
			SELECT account_id,source,$2,event_type,event_data,jsonb_set(payload,'{id}',to_jsonb($2::text)),'delivered',created_at,clock_timestamp(),'[]'::jsonb
			FROM event_fanout_outbox WHERE account_id=$1 AND event_id='pending-during-drift' RETURNING id,created_at`, account, eventID).Scan(&outboxID, &acceptedAt)
		mustOutputAssertion(t, err)
		fixtureReceipts = append(fixtureReceipts, outboxID)
		offer, err := store.RecheckReleaseEventRoutingReceipt(ctx, account, app, deployment, incident,
			api.ReleaseEventRoutingReceiptQuery{EventSource: "ledger", EventID: eventID, ExpectedAcceptedAt: &acceptedAt})
		mustOutputAssertion(t, err)
		if offer.Recovery == nil {
			t.Fatalf("missing recovery offer for %s: %+v", eventID, offer)
		}
		job, err := store.ApplyReleaseEventRoutingRecovery(ctx, account, app, deployment, incident, offer.Recovery.Selection)
		mustOutputAssertion(t, err)
		fixtureJobs = append(fixtureJobs, job.ID)
		work, err := store.ClaimDuePublishedEventRecipient(ctx, time.Now())
		mustOutputAssertion(t, err)
		if work.BackfillJobID != job.ID || work.OutboxID != outboxID {
			t.Fatalf("claimed the wrong batch test receipt: %+v", work)
		}
		failRouting(work)
		return api.ReleaseEventRoutingRecoveryRetryRequest{
			JobID: job.ID, AcceptanceID: strconv.FormatInt(outboxID, 10), ExpectedAcceptedAt: acceptedAt,
			ExpectedGeneration: strconv.FormatInt(work.Generation, 10),
		}
	}
	first := newRetryable("retry-batch-first")
	second := newRetryable("retry-batch-second")
	completedURL, err := url.Parse(completed.ItemURL)
	mustOutputAssertion(t, err)
	stale := api.ReleaseEventRoutingRecoveryRetryRequest{
		JobID: completed.JobID, AcceptanceID: completedURL.Query().Get("acceptance_id"), ExpectedAcceptedAt: completed.AcceptedAt, ExpectedGeneration: "1",
	}
	request := api.ReleaseEventRoutingRetryBatchRequest{
		IdempotencyKey: uuid.NewString(), Items: []api.ReleaseEventRoutingRecoveryRetryRequest{first, stale, second},
	}
	blocker := occupyRoutingRetryBackfillSlot(t, pool, first.JobID)
	fixtureJobs = append(fixtureJobs, blocker)
	create := func(request api.ReleaseEventRoutingRetryBatchRequest) (api.ReleaseEventRoutingRetryBatch, bool, error) {
		out, created, err := store.CreateReleaseEventRoutingRetryBatch(ctx, account, app, deployment, incident, request, authorization)
		if err == nil && created {
			fixtureBatches = append(fixtureBatches, out.Batch.BatchID)
		}
		return out, created, err
	}
	batch, created, err := create(request)
	mustOutputAssertion(t, err)
	if !created || batch.Batch.BatchID == "" || batch.Batch.ItemCount != 3 || batch.Batch.PendingCount != 3 || len(batch.Items) != 3 {
		t.Fatalf("whole confirmed batch should be saved before a worker runs: %+v", batch)
	}
	resubmitted, created, err := create(request)
	mustOutputAssertion(t, err)
	if created || resubmitted.Batch != batch.Batch {
		t.Fatalf("resubmission created another batch: %+v, initial %+v", resubmitted.Batch, batch.Batch)
	}
	changed := request
	changed.Items = []api.ReleaseEventRoutingRecoveryRetryRequest{first, second}
	if _, _, err := create(changed); !errors.Is(err, state.ErrReleaseEventRoutingRetryBatchKeyConflict) {
		t.Fatalf("same batch key accepted a different selection: %v", err)
	}
	invalid := api.ReleaseEventRoutingRetryBatchRequest{IdempotencyKey: uuid.NewString(), Items: []api.ReleaseEventRoutingRecoveryRetryRequest{first, first}}
	if _, _, err := create(invalid); !errors.Is(err, state.ErrReleaseEventRecoveryQuery) {
		t.Fatalf("batch accepted a duplicate item: %v", err)
	}
	batchID := batch.Batch.BatchID
	worker := state.NewPgStore(pool)
	read := func() api.ReleaseEventRoutingRetryBatch {
		t.Helper()
		out, err := worker.ReadReleaseEventRoutingRetryBatch(ctx, account, app, deployment, incident, batchID)
		mustOutputAssertion(t, err)
		return out
	}
	page, err := worker.ListReleaseEventRoutingRetryBatches(ctx, account, app, deployment, incident, "")
	mustOutputAssertion(t, err)
	if len(page.Batches) != 1 || page.Batches[0] != batch.Batch || read().Batch != batch.Batch {
		t.Fatalf("reopening the incident did not find the whole batch: %+v", page)
	}
	if _, err := worker.ReadReleaseEventRoutingRetryBatch(ctx, account, app, deployment, uuid.NewString(), batchID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("batch is readable in an unrelated incident: %v", err)
	}
	status, err := worker.ReadReleaseEventRoutingRecoveryStatus(ctx, account, app, deployment, incident, api.ReleaseEventRoutingRecoveryStatusOptions{RetryableOnly: true})
	mustOutputAssertion(t, err)
	if len(status.Items) != 2 {
		t.Fatalf("expected the two eligible batch items in recovery status: %+v", status)
	}
	for _, item := range status.Items {
		if item.Retry != nil || item.RetryBatchID != batchID {
			t.Fatalf("active batch missing from approved item: %+v", item)
		}
	}
	process := func(now time.Time) {
		t.Helper()
		worked, err := worker.ProcessNextReleaseEventRoutingRetryBatchItem(ctx, now)
		mustOutputAssertion(t, err)
		if !worked {
			t.Fatal("worker did not find an item from the saved batch")
		}
	}
	now := time.Now().Add(time.Second)
	for range 3 {
		process(now)
	}
	blocked := read()
	if blocked.Batch.WaitingCount != 2 || blocked.Batch.StoppedCount != 1 || blocked.Items[1].Reason != "attempt_changed" {
		t.Fatalf("busy and stale items should retain individual outcomes: %+v", blocked)
	}
	_, err = store.CancelEventReplayBackfill(ctx, account, blocker)
	mustOutputAssertion(t, err)
	now = now.Add(time.Minute)
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			worked, err := state.NewPgStore(pool).ProcessNextReleaseEventRoutingRetryBatchItem(ctx, now)
			if !worked && err == nil {
				err = errors.New("worker did not find a due batch item")
			}
			results <- err
		}()
	}
	close(start)
	for range 2 {
		mustOutputAssertion(t, <-results)
	}
	partial := read()
	if partial.Batch.QueuedCount != 1 || partial.Batch.WaitingCount != 1 {
		t.Fatalf("competing workers should use only one available slot: %+v", partial)
	}
	nextAttempts := make(map[string]api.ReleaseEventRoutingRecoveryRetryRequest)
	for _, offset := range []time.Duration{0, time.Minute} {
		if offset != 0 {
			process(now.Add(offset))
		}
		work, err := store.ClaimDuePublishedEventRecipient(ctx, time.Now())
		mustOutputAssertion(t, err)
		want := first
		if work.BackfillJobID == second.JobID {
			want = second
		}
		previous, err := strconv.ParseInt(want.ExpectedGeneration, 10, 64)
		mustOutputAssertion(t, err)
		if work.BackfillJobID != want.JobID || strconv.FormatInt(work.OutboxID, 10) != want.AcceptanceID || work.Generation != previous+1 {
			t.Fatalf("batch did not queue the exact attempt once in its original backfill: %+v", work)
		}
		failRouting(work)
		want.ExpectedGeneration = strconv.FormatInt(work.Generation, 10)
		nextAttempts[want.JobID] = want
	}
	finished := read()
	if finished.Batch.QueuedCount != 2 || finished.Batch.StoppedCount != 1 || finished.Batch.WaitingCount != 0 || finished.Batch.PendingCount != 0 {
		t.Fatalf("batch lost outcomes after the worker reopened it: %+v", finished)
	}
	worked, err := worker.ProcessNextReleaseEventRoutingRetryBatchItem(ctx, now.Add(2*time.Minute))
	mustOutputAssertion(t, err)
	if worked {
		t.Fatal("completed batch item was picked up again")
	}
	newBatch := func(items ...api.ReleaseEventRoutingRecoveryRetryRequest) string {
		t.Helper()
		out, created, err := create(api.ReleaseEventRoutingRetryBatchRequest{IdempotencyKey: uuid.NewString(), Items: items})
		mustOutputAssertion(t, err)
		if !created || out.Batch.PendingCount != len(items) {
			t.Fatalf("cancellation test batch did not save the remaining retries: %+v", out)
		}
		return out.Batch.BatchID
	}
	cancel := func(id string) (api.ReleaseEventRoutingRetryBatch, bool, error) {
		return store.CancelReleaseEventRoutingRetryBatch(ctx, account, app, deployment, incident, id, authorization)
	}
	batchID = newBatch(nextAttempts[first.JobID], nextAttempts[second.JobID])
	now = now.Add(3 * time.Minute)
	process(now)
	process(now)
	if current := read(); current.Batch.QueuedCount != 1 || current.Batch.WaitingCount != 1 {
		t.Fatalf("expected a queued retry and a capacity-waiting retry before cancellation: %+v", current)
	}
	unauthorized := authorization
	unauthorized.Actor.AccountID = uuid.NewString()
	if _, _, err := store.CancelReleaseEventRoutingRetryBatch(ctx, account, app, deployment, incident, batchID, unauthorized); !errors.Is(err, state.ErrOrgAccessRevoked) {
		t.Fatalf("cancellation accepted an unauthorized actor: %v", err)
	}
	if _, _, err := store.CancelReleaseEventRoutingRetryBatch(ctx, account, app, deployment, uuid.NewString(), batchID, authorization); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("cancellation accepted an unrelated incident: %v", err)
	}
	cancelled, changedBatch, err := cancel(batchID)
	mustOutputAssertion(t, err)
	savedCancellation := cancelled.Batch.Cancellation
	if !changedBatch || cancelled.Batch.QueuedCount != 1 || cancelled.Batch.WaitingCount != 0 || cancelled.Batch.StoppedCount != 1 ||
		savedCancellation == nil || savedCancellation.CancelledCount != 1 || savedCancellation.CancelledAt.IsZero() || savedCancellation.ActorAccountID != account {
		t.Fatalf("cancel should preserve the queued retry and attribute the waiting retry it stopped: %+v", cancelled)
	}
	var lastWaiting api.ReleaseEventRoutingRecoveryRetryRequest
	for _, item := range cancelled.Items {
		if item.State == "stopped" && item.CancelledByOperator {
			lastWaiting = nextAttempts[item.JobID]
		}
	}
	if lastWaiting.JobID == "" {
		t.Fatalf("cancelled item missing its explicit outcome: %+v", cancelled)
	}
	repeated, changedBatch, err := cancel(batchID)
	mustOutputAssertion(t, err)
	if changedBatch || repeated.Batch.Cancellation == nil || *repeated.Batch.Cancellation != *savedCancellation {
		t.Fatalf("repeating cancellation changed its saved attribution: %+v", repeated)
	}
	page, err = worker.ListReleaseEventRoutingRetryBatches(ctx, account, app, deployment, incident, "")
	mustOutputAssertion(t, err)
	if len(page.Batches) != 2 || page.Batches[0].BatchID != batchID || page.Batches[0].Cancellation == nil || *page.Batches[0].Cancellation != *savedCancellation {
		t.Fatalf("batch cancellation missing from history: %+v", page)
	}
	worker = state.NewPgStore(pool)
	worked, err = worker.ProcessNextReleaseEventRoutingRetryBatchItem(ctx, now.Add(time.Minute))
	mustOutputAssertion(t, err)
	if worked {
		t.Fatal("restarted worker tried a cancelled item")
	}
	queuedWork, err := store.ClaimDuePublishedEventRecipient(ctx, time.Now())
	mustOutputAssertion(t, err)
	failRouting(queuedWork)

	batchID = newBatch(lastWaiting)
	pending, changedBatch, err := cancel(batchID)
	mustOutputAssertion(t, err)
	if !changedBatch || pending.Batch.PendingCount != 0 || pending.Batch.QueuedCount != 0 || !pending.Items[0].CancelledByOperator {
		t.Fatalf("cancellation did not stop the pending retry before its first worker claim: %+v", pending)
	}
	batchID = newBatch(lastWaiting)
	blocker = occupyRoutingRetryBackfillSlot(t, pool, lastWaiting.JobID)
	fixtureJobs = append(fixtureJobs, blocker)
	now = now.Add(2 * time.Minute)
	process(now)
	if current := read(); current.Batch.WaitingCount != 1 {
		t.Fatalf("expected a last waiting item for the cancellation race: %+v", current)
	}
	_, err = store.CancelEventReplayBackfill(ctx, account, blocker)
	mustOutputAssertion(t, err)
	startRace := make(chan struct{})
	workerResult := make(chan error, 1)
	type cancellationResult struct {
		batch   api.ReleaseEventRoutingRetryBatch
		changed bool
		err     error
	}
	cancelResult := make(chan cancellationResult, 1)
	go func() {
		<-startRace
		_, err := state.NewPgStore(pool).ProcessNextReleaseEventRoutingRetryBatchItem(ctx, now.Add(time.Minute))
		workerResult <- err
	}()
	go func() {
		<-startRace
		out, changed, err := cancel(batchID)
		cancelResult <- cancellationResult{batch: out, changed: changed, err: err}
	}()
	close(startRace)
	race := <-cancelResult
	mustOutputAssertion(t, race.err)
	mustOutputAssertion(t, <-workerResult)
	raceItem := read().Items[0]
	responded := race.batch.Items[0]
	if raceItem.State != responded.State || raceItem.CancelledByOperator != responded.CancelledByOperator ||
		(raceItem.State != "queued" && (raceItem.State != "stopped" || !raceItem.CancelledByOperator)) ||
		race.changed != raceItem.CancelledByOperator {
		t.Fatalf("cancellation race returned a result inconsistent with the saved item: %+v, item %+v", race, raceItem)
	}
	var generation int64
	outboxID, err := strconv.ParseInt(lastWaiting.AcceptanceID, 10, 64)
	mustOutputAssertion(t, err)
	err = pool.QueryRow(ctx, "SELECT generation FROM event_fanout_recipients WHERE outbox_id=$1 AND backfill_job_id=$2",
		outboxID, lastWaiting.JobID).Scan(&generation)
	mustOutputAssertion(t, err)
	wantGeneration, err := strconv.ParseInt(lastWaiting.ExpectedGeneration, 10, 64)
	mustOutputAssertion(t, err)
	if raceItem.State == "queued" {
		wantGeneration++
	}
	if generation != wantGeneration {
		t.Fatalf("cancellation race changed the generation to %d, want %d for %s", generation, wantGeneration, raceItem.State)
	}
	worked, err = state.NewPgStore(pool).ProcessNextReleaseEventRoutingRetryBatchItem(ctx, now.Add(2*time.Minute))
	mustOutputAssertion(t, err)
	if worked {
		t.Fatal("restarted worker revisited a settled item from the cancellation race")
	}
	if raceItem.State == "queued" {
		queuedWork, err := store.ClaimDuePublishedEventRecipient(ctx, time.Now())
		mustOutputAssertion(t, err)
		if queuedWork.BackfillJobID != lastWaiting.JobID || queuedWork.OutboxID != outboxID || queuedWork.Generation != wantGeneration {
			t.Fatalf("worker queued a different attempt in the cancellation race: %+v", queuedWork)
		}
		failRouting(queuedWork)
	}

	observe := func(id string) *api.ReleaseEventRoutingRetryBatchDelivery {
		t.Helper()
		batch, err := state.NewPgStore(pool).ReadReleaseEventRoutingRetryBatch(ctx, account, app, deployment, incident, id)
		mustOutputAssertion(t, err)
		if len(batch.Items) != 1 || batch.Items[0].Delivery == nil {
			t.Fatalf("queued batch is missing its delivery outcome: %+v", batch)
		}
		return batch.Items[0].Delivery
	}
	claimRouting := func(item api.ReleaseEventRoutingRecoveryRetryRequest) *state.PublishedEventRecipientWork {
		t.Helper()
		work, err := store.ClaimDuePublishedEventRecipient(ctx, time.Now())
		mustOutputAssertion(t, err)
		if work.BackfillJobID != item.JobID || strconv.FormatInt(work.OutboxID, 10) != item.AcceptanceID {
			t.Fatalf("claimed a different receipt for the delivery outcome: %+v", work)
		}
		return work
	}
	admit := func(work *state.PublishedEventRecipientWork) string {
		t.Helper()
		result, err := store.AdmitPublishedEventRecipient(ctx, state.PublishedEventRoutingClaim{
			OutboxID: work.OutboxID, SubscriptionID: work.Recipient.ID, ClaimToken: work.ClaimToken,
			Generation: work.Generation, BackfillJobID: work.BackfillJobID,
		})
		mustOutputAssertion(t, err)
		if !result.InvocationCreated {
			t.Fatalf("routing did not admit the tracked handler: %+v", result)
		}
		fixtureInvocations = append(fixtureInvocations, result.DeliveryID)
		return result.DeliveryID
	}
	claimHandler := func(id string) state.Invocation {
		t.Helper()
		inv, err := store.ClaimInvocation(ctx, id, "retry-batch-delivery", 45)
		mustOutputAssertion(t, err)
		return inv
	}
	observedReceipt := newRetryable("retry-batch-delivery-tracked")
	firstDeliveryBatch := newBatch(observedReceipt)
	process(now.Add(5 * time.Minute))
	if got := observe(firstDeliveryBatch); got.Status != "routing_pending" || got.RoutingState != "pending" {
		t.Fatalf("newly queued retry should be waiting for routing: %+v", got)
	}
	firstDelivery := claimRouting(observedReceipt)
	firstGeneration := strconv.FormatInt(firstDelivery.Generation, 10)
	if got := observe(firstDeliveryBatch); got.Status != "routing_pending" || got.RoutingState != "processing" || got.RoutingGeneration != firstGeneration {
		t.Fatalf("batch did not observe the claimed routing generation: %+v", got)
	}
	failRouting(firstDelivery)
	assertFirstFailure := func() {
		t.Helper()
		got := observe(firstDeliveryBatch)
		if got.Status != "routing_terminal" || got.RoutingState != "failed" || got.RoutingGeneration != firstGeneration ||
			got.RoutingReason != state.EventFanoutFailureCodeInvocationEnqueueFailed || got.Execution != nil {
			t.Fatalf("first batch lost its own routing failure: %+v", got)
		}
	}
	assertFirstFailure()
	observedReceipt.ExpectedGeneration = firstGeneration
	secondDeliveryBatch := newBatch(observedReceipt)
	process(now.Add(6 * time.Minute))
	secondDelivery := claimRouting(observedReceipt)
	if secondDelivery.Generation != firstDelivery.Generation+1 {
		t.Fatalf("second batch did not queue the next generation: %d after %d", secondDelivery.Generation, firstDelivery.Generation)
	}
	handler := admit(secondDelivery)
	if got := observe(secondDeliveryBatch); got.Status != "handler_pending" || got.Execution == nil || got.Execution.State != "queued" {
		t.Fatalf("routed retry should show a queued subscriber: %+v", got)
	}
	inv := claimHandler(handler)
	if got := observe(secondDeliveryBatch); got.Status != "handler_pending" || got.Execution == nil || got.Execution.State != "running" {
		t.Fatalf("routed retry should show a running subscriber: %+v", got)
	}
	mustOutputAssertion(t, store.FailInvocation(ctx, inv.ID, "tracked subscriber failed", time.Millisecond, 1, state.WithInvocationClaim(inv)))
	assertHandlerFailure := func() {
		t.Helper()
		got := observe(secondDeliveryBatch)
		if got.Status != "handler_terminal" || got.RoutingGeneration != strconv.FormatInt(secondDelivery.Generation, 10) || got.Execution == nil ||
			(got.Execution.State != "failed" && got.Execution.State != "dead_lettered") || got.Execution.Source != "recovery_result" || got.Execution.RecordedAt == nil {
			t.Fatalf("second batch lost its exact subscriber failure: %+v", got)
		}
	}
	assertHandlerFailure()
	retry := observe(secondDeliveryBatch).HandlerRetry
	if retry == nil || retry.ExpectedInvocationID != inv.ID || retry.ExpectedRoutingGeneration != strconv.FormatInt(secondDelivery.Generation, 10) {
		t.Fatalf("failed subscriber is missing an exact handler retry: %+v", retry)
	}
	if observe(firstDeliveryBatch).HandlerRetry != nil {
		t.Fatal("a routing failure should not offer handler replay")
	}
	requestReplay := func(batch string, request api.ReleaseEventRoutingRetryBatchHandlerRequest) (api.ReleaseEventRoutingRetryBatch, bool, error) {
		return state.NewPgStore(pool).RetryReleaseEventRoutingBatchHandler(ctx, account, app, deployment, incident, batch, request, authorization)
	}
	if _, _, err := requestReplay(firstDeliveryBatch, *retry); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("handler replay accepted an invocation from another batch: %v", err)
	}
	staleReplay := *retry
	staleReplay.ExpectedAcceptedAt = retry.ExpectedAcceptedAt.Add(time.Microsecond)
	if _, _, err := requestReplay(secondDeliveryBatch, staleReplay); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("handler replay accepted a different receipt timestamp: %v", err)
	}
	staleReplay = *retry
	staleReplay.ExpectedReplayGeneration = strconv.FormatInt(inv.ReplayGeneration+1, 10)
	if _, _, err := requestReplay(secondDeliveryBatch, staleReplay); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("handler replay accepted a stale invocation generation: %v", err)
	}
	type replayResult struct {
		batch  api.ReleaseEventRoutingRetryBatch
		linked bool
		err    error
	}
	startReplay := make(chan struct{})
	replayResults := make(chan replayResult, 2)
	for range 2 {
		go func() {
			<-startReplay
			batch, linked, err := requestReplay(secondDeliveryBatch, *retry)
			replayResults <- replayResult{batch: batch, linked: linked, err: err}
		}()
	}
	close(startReplay)
	replayOne, replayTwo := <-replayResults, <-replayResults
	mustOutputAssertion(t, replayOne.err)
	mustOutputAssertion(t, replayTwo.err)
	if replayOne.linked == replayTwo.linked {
		t.Fatal("exactly one concurrent request should link the replay")
	}
	firstReplay := replayOne.batch.Items[0].Delivery.HandlerReplay
	if firstReplay == nil {
		t.Fatal("first response is missing the handler replay")
	}
	replayID := firstReplay.InvocationID
	for _, result := range []replayResult{replayOne, replayTwo} {
		got := result.batch.Items[0].Delivery
		if got.HandlerRetry != nil || got.HandlerReplay == nil || got.HandlerReplay.InvocationID != replayID || got.HandlerReplay.Execution.State != "queued" {
			t.Fatalf("concurrent requests did not converge on one queued handler: %+v", got)
		}
	}
	fixtureInvocations = append(fixtureInvocations, replayID)
	var replayCount int
	mustOutputAssertion(t, pool.QueryRow(ctx, "SELECT count(*) FROM invocations WHERE replayed_from_invocation_id=$1", inv.ID).Scan(&replayCount))
	if replayCount != 1 {
		t.Fatalf("expected one replay invocation, got %d", replayCount)
	}
	replay := claimHandler(replayID)
	if replay.ReplayedFromInvocationID != inv.ID || string(replay.Payload) != string(inv.Payload) || string(replay.Headers) != string(inv.Headers) {
		t.Fatalf("handler retry did not preserve the original handler inputs and lineage: %+v", replay)
	}
	if got := observe(secondDeliveryBatch).HandlerReplay; got == nil || got.Execution.State != "running" {
		t.Fatalf("batch should report its active handler replay: %+v", got)
	}
	noticeAt := time.Now().Add(time.Hour)
	worked, err = state.NewPgStore(pool).ProcessNextReleaseEventRoutingRetryHandlerNotice(ctx, noticeAt)
	mustOutputAssertion(t, err)
	if worked {
		t.Fatal("a running handler replay should not have a completion notice")
	}
	mustOutputAssertion(t, store.CompleteInvocationClaim(ctx, replay.ID, state.InvocationClaim{Attempt: replay.Attempts}, nil))
	assertHandlerFailure()
	assertReplaySuccess := func() {
		t.Helper()
		got := observe(secondDeliveryBatch).HandlerReplay
		if got == nil || got.InvocationID != replayID || got.Execution.State != "succeeded" || got.Execution.Source != "recovery_result" {
			t.Fatalf("batch lost its successful follow-up invocation: %+v", got)
		}
	}
	assertReplaySuccess()
	_, err = pool.Exec(ctx, "DELETE FROM event_fanout_outbox WHERE id=$1", secondDelivery.OutboxID)
	mustOutputAssertion(t, err)
	if _, _, err := requestReplay(secondDeliveryBatch, *retry); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("handler retry accepted an expired receipt: %v", err)
	}
	_, err = pool.Exec(ctx, "DELETE FROM invocations WHERE id IN ($1,$2)", inv.ID, replay.ID)
	mustOutputAssertion(t, err)
	assertFirstFailure()
	assertHandlerFailure()
	assertReplaySuccess()
	saved := observe(secondDeliveryBatch)
	assertReleaseRoutingWebhook(t, pool, account, app, secondDeliveryBatch, noticeAt, state.AppWebhookEventReleaseRoutingRetryHandlerFinished,
		(*state.PgStore).ProcessNextReleaseEventRoutingRetryHandlerNotice, nil,
		func(eventID string, payload api.ReleaseEventRoutingRetryHandlerFinishedWebhookPayload) {
			t.Helper()
			if payload.EventID != eventID || payload.BatchID != secondDeliveryBatch || payload.DeploymentID != deployment || payload.IncidentID != incident ||
				payload.Item.Position != retry.Position || payload.Item.JobID != observedReceipt.JobID || payload.Item.AcceptanceID != observedReceipt.AcceptanceID ||
				!payload.Item.AcceptedAt.Equal(retry.ExpectedAcceptedAt) || payload.Item.RoutingGeneration != retry.ExpectedRoutingGeneration ||
				payload.Original.InvocationID != inv.ID || payload.Original.Execution.State != saved.Execution.State || payload.Original.Execution.Source != "recovery_result" ||
				payload.Replay.InvocationID != replay.ID || payload.Replay.Execution.State != "succeeded" || payload.Replay.Execution.Source != "recovery_result" ||
				payload.Original.Execution.RecordedAt == nil || payload.Replay.Execution.RecordedAt == nil || !payload.FinishedAt.Equal(*saved.HandlerReplay.Execution.RecordedAt) ||
				payload.ResultsURL != api.ReleaseEventRoutingRetryBatchURL(deployment, incident, secondDeliveryBatch) {
				t.Fatalf("unexpected handler replay completion payload: %+v", payload)
			}
		})

	successfulReceipt := newRetryable("retry-batch-delivery-succeeded")
	successBatch := newBatch(successfulReceipt)
	process(now.Add(7 * time.Minute))
	inv = claimHandler(admit(claimRouting(successfulReceipt)))
	mustOutputAssertion(t, store.CompleteInvocationClaim(ctx, inv.ID, state.InvocationClaim{Attempt: inv.Attempts}, nil))
	if got := observe(successBatch); got.Status != "handler_terminal" || got.Execution == nil || got.Execution.State != "succeeded" || got.Execution.Source != "recovery_result" {
		t.Fatalf("successful subscriber execution missing from its batch: %+v", got)
	}
	// Emulate a batch queued before exact delivery tracking was available.
	_, err = pool.Exec(ctx, "DELETE FROM release_event_routing_retry_batch_deliveries WHERE batch_id=$1", successBatch)
	mustOutputAssertion(t, err)
	if got := observe(successBatch); got.Status != "unknown" || got.RoutingGeneration != "" || got.Execution != nil {
		t.Fatalf("batch without generation evidence attributed another outcome: %+v", got)
	}

	// Acknowledge the earlier fixture notices before adding this publisher's hook.
	noticeAt = time.Now().Add(time.Hour)
	for range len(fixtureBatches) + 1 {
		worked, err := worker.ProcessNextReleaseEventRoutingRetryBatchNotice(ctx, noticeAt)
		mustOutputAssertion(t, err)
		if !worked {
			break
		}
	}
	watchedReceipt := newRetryable("retry-batch-finished-webhook")
	noticeBatch := newBatch(watchedReceipt, stale)
	assertNoticeWaiting := func() {
		t.Helper()
		noticeAt = noticeAt.Add(time.Minute)
		worked, err := state.NewPgStore(pool).ProcessNextReleaseEventRoutingRetryBatchNotice(ctx, noticeAt)
		mustOutputAssertion(t, err)
		var scheduled bool
		mustOutputAssertion(t, pool.QueryRow(ctx, `SELECT processed_at IS NULL AND next_check_at>$2 FROM release_event_routing_retry_batch_notices
			WHERE batch_id=$1`, noticeBatch, noticeAt).Scan(&scheduled))
		if !worked || !scheduled {
			t.Fatal("pending batch completion was not deferred")
		}
	}
	assertNoticeWaiting()
	process(now.Add(8 * time.Minute))
	process(now.Add(8 * time.Minute))
	assertNoticeWaiting()
	inv = claimHandler(admit(claimRouting(watchedReceipt)))
	assertNoticeWaiting()
	mustOutputAssertion(t, store.CompleteInvocationClaim(ctx, inv.ID, state.InvocationClaim{Attempt: inv.Attempts}, nil))
	assertReleaseRoutingRetryBatchWebhook(t, pool, account, app, deployment, incident, noticeBatch, noticeAt.Add(time.Minute),
		api.ReleaseEventRoutingRetryBatchOutcomeCounts{Total: 2, Succeeded: 1, Stopped: 1})

	prepareHandlerSelection := func(prefix string, count int, offset time.Duration) (string, []api.ReleaseEventRoutingRecoveryRetryRequest, []state.Invocation, api.ReleaseEventRoutingHandlerRetrySelectionRequest) {
		t.Helper()
		receipts := make([]api.ReleaseEventRoutingRecoveryRetryRequest, count)
		for i := range receipts {
			receipts[i] = newRetryable(prefix + strconv.Itoa(i))
		}
		batchID := newBatch(receipts...)
		var originals []state.Invocation
		for i, receipt := range receipts {
			process(now.Add(offset + time.Duration(i)*time.Minute))
			original := claimHandler(admit(claimRouting(receipt)))
			mustOutputAssertion(t, store.FailInvocation(ctx, original.ID, "selected subscriber failed", time.Millisecond, 1, state.WithInvocationClaim(original)))
			originals = append(originals, original)
		}
		before, err := store.ReadReleaseEventRoutingRetryBatch(ctx, account, app, deployment, incident, batchID)
		mustOutputAssertion(t, err)
		request := api.ReleaseEventRoutingHandlerRetrySelectionRequest{IdempotencyKey: uuid.NewString()}
		for _, item := range before.Items {
			if item.Delivery == nil || item.Delivery.HandlerRetry == nil {
				t.Fatalf("failed subscriber is missing its exact retry details: %+v", item)
			}
			request.Items = append(request.Items, *item.Delivery.HandlerRetry)
		}
		return batchID, receipts, originals, request
	}
	processSelection := func(worker *state.PgStore) {
		t.Helper()
		worked, err := worker.ProcessNextReleaseEventRoutingHandlerRetrySelectionItem(ctx, noticeAt.Add(time.Hour))
		mustOutputAssertion(t, err)
		if !worked {
			t.Fatal("worker did not find the next selected handler")
		}
	}

	completionBatch, completionReceipts, _, completionRequest := prepareHandlerSelection("handler-selection-notice-", 5, 9*time.Minute)
	completionSelection, created, err := store.CreateReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, completionBatch, completionRequest, authorization)
	mustOutputAssertion(t, err)
	if !created {
		t.Fatal("handler selection notice fixture was not created")
	}
	selectionNoticeAt := noticeAt
	assertSelectionNoticeWaiting := func() {
		t.Helper()
		selectionNoticeAt = selectionNoticeAt.Add(time.Minute)
		worked, err := state.NewPgStore(pool).ProcessNextReleaseEventRoutingHandlerRetrySelectionNotice(ctx, selectionNoticeAt)
		mustOutputAssertion(t, err)
		var deferred bool
		mustOutputAssertion(t, pool.QueryRow(ctx, `SELECT processed_at IS NULL AND next_check_at>$2
			FROM release_event_routing_handler_retry_selection_notices WHERE selection_id=$1`,
			completionSelection.SelectionID, selectionNoticeAt).Scan(&deferred))
		if !worked || !deferred {
			t.Fatal("unfinished handler selection should defer its completion notice")
		}
	}
	assertSelectionNoticeWaiting()
	linked, _, err := requestReplay(completionBatch, completionRequest.Items[0])
	mustOutputAssertion(t, err)
	fixtureInvocations = append(fixtureInvocations, linked.Items[0].Delivery.HandlerReplay.InvocationID)
	_, err = pool.Exec(ctx, "DELETE FROM event_fanout_outbox WHERE id=$1::text::bigint", completionReceipts[3].AcceptanceID)
	mustOutputAssertion(t, err)
	for range 4 {
		processSelection(state.NewPgStore(pool))
	}
	cancellation, changedSelection, err := store.CancelReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident,
		completionBatch, completionSelection.SelectionID, authorization)
	mustOutputAssertion(t, err)
	if !changedSelection || cancellation.Items[0].State != "already_linked" || cancellation.Items[1].State != "queued" ||
		cancellation.Items[2].State != "queued" || cancellation.Items[3].Reason != "attempt_changed" || !cancellation.Items[4].CancelledByOperator ||
		cancellation.Counts != nil || cancellation.Items[1].Outcome != "in_progress" || cancellation.Items[1].ReplayExecution == nil ||
		cancellation.Items[1].ReplayExecution.State != "queued" {
		t.Fatalf("unexpected selection admission results before replay completion: %+v", cancellation)
	}
	fixtureInvocations = append(fixtureInvocations, cancellation.Items[1].ReplayInvocationID, cancellation.Items[2].ReplayInvocationID)
	assertSelectionNoticeWaiting()
	succeededReplay := claimHandler(cancellation.Items[0].ReplayInvocationID)
	mustOutputAssertion(t, store.CompleteInvocationClaim(ctx, succeededReplay.ID, state.InvocationClaim{Attempt: succeededReplay.Attempts}, nil))
	firstFailedReplay := claimHandler(cancellation.Items[1].ReplayInvocationID)
	mustOutputAssertion(t, store.FailInvocation(ctx, firstFailedReplay.ID, "selected replay failed", 0, 1, state.WithInvocationClaim(firstFailedReplay)))
	lastReplay := claimHandler(cancellation.Items[2].ReplayInvocationID)
	assertSelectionNoticeWaiting()
	live, err := store.ReadReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, completionBatch, completionSelection.SelectionID)
	mustOutputAssertion(t, err)
	if live.Counts != nil || live.Items[1].Outcome != "failed" || live.Items[2].Outcome != "in_progress" ||
		live.Items[2].ReplayExecution == nil || live.Items[2].ReplayExecution.State != "running" {
		t.Fatalf("selection returned the wrong live replay outcomes: %+v", live)
	}
	liveHistory, err := store.ListReleaseEventRoutingHandlerRetrySelections(ctx, account, app, deployment, incident, completionBatch, "")
	mustOutputAssertion(t, err)
	if len(liveHistory.Selections) != 1 || liveHistory.Selections[0].SelectionID != completionSelection.SelectionID ||
		liveHistory.Selections[0].Status != "in_progress" || liveHistory.Selections[0].Counts != nil {
		t.Fatalf("history marked a selection finished while a linked replay was still running: %+v", liveHistory)
	}
	incidentHandlerHistory := func(filter, after string) api.ReleaseEventRoutingHandlerRetrySelectionPage {
		t.Helper()
		page, err := store.ListReleaseEventRoutingIncidentHandlerRetrySelections(ctx, account, app, deployment, incident, filter, after)
		mustOutputAssertion(t, err)
		return page
	}
	for _, filter := range []string{api.ReleaseEventRoutingHandlerRetryFilterInProgress, api.ReleaseEventRoutingHandlerRetryFilterFailed} {
		page := incidentHandlerHistory(filter, "")
		if len(page.Selections) != 1 || page.Selections[0].SelectionID != completionSelection.SelectionID ||
			page.Selections[0].BatchID != completionBatch || page.Selections[0].Status != "in_progress" {
			t.Fatalf("incident filter %q missed a selection with a failed item and a running replay: %+v", filter, page)
		}
	}
	mustOutputAssertion(t, store.FailInvocation(ctx, lastReplay.ID, "selected replay failed", time.Millisecond, 1, state.WithInvocationClaim(lastReplay)))
	// Saved outcomes should suffice even after the live replay records are pruned.
	_, err = pool.Exec(ctx, "DELETE FROM invocations WHERE id IN ($1,$2,$3)", succeededReplay.ID, firstFailedReplay.ID, lastReplay.ID)
	mustOutputAssertion(t, err)
	wantCounts := api.ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts{Total: 5, Succeeded: 1, Failed: 2, Cancelled: 1, Skipped: 1}
	assertReleaseRoutingHandlerRetrySelectionWebhook(t, pool, account, app, deployment, incident, completionBatch, completionSelection.SelectionID,
		selectionNoticeAt.Add(time.Minute), wantCounts)
	newer, _, err := store.CreateReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, completionBatch,
		api.ReleaseEventRoutingHandlerRetrySelectionRequest{IdempotencyKey: uuid.NewString(), Items: completionRequest.Items[3:4]}, authorization)
	mustOutputAssertion(t, err)
	processSelection(state.NewPgStore(pool))
	latest, err := store.ReadReleaseEventRoutingRetryBatch(ctx, account, app, deployment, incident, completionBatch)
	mustOutputAssertion(t, err)
	if latest.LatestHandlerRetry == nil || latest.LatestHandlerRetry.SelectionID != newer.SelectionID {
		t.Fatalf("new selection did not replace the latest result: %+v", latest.LatestHandlerRetry)
	}
	savedSelection, err := store.ReadReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, completionBatch, completionSelection.SelectionID)
	mustOutputAssertion(t, err)
	if savedSelection.Counts == nil || *savedSelection.Counts != wantCounts {
		t.Fatalf("saved selection counts differ from the webhook: %+v", savedSelection.Counts)
	}
	replayStates := []string{"succeeded", "failed", "dead_lettered"}
	for i, want := range []string{"succeeded", "failed", "failed", "skipped", "cancelled"} {
		item := savedSelection.Items[i]
		if item.Position != i+1 || item.Outcome != want {
			t.Fatalf("saved selection item %d = %+v, want outcome %s", i+1, item, want)
		}
		if i >= len(replayStates) {
			continue
		}
		if item.ReplayInvocationID != cancellation.Items[i].ReplayInvocationID || item.ReplayExecution == nil {
			t.Fatalf("saved selection item %d lost its exact replay evidence: %+v", i+1, item)
		}
		execution := *item.ReplayExecution
		if execution.State != replayStates[i] || execution.Source != "recovery_result" || execution.RecordedAt == nil || execution.Attempts != 1 {
			t.Fatalf("saved selection item %d returned unexpected replay evidence: %+v", i+1, execution)
		}
	}
	createPendingHistorySelection := func() string {
		t.Helper()
		selection, _, err := store.CreateReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, completionBatch,
			api.ReleaseEventRoutingHandlerRetrySelectionRequest{IdempotencyKey: uuid.NewString(), Items: completionRequest.Items[3:4]}, authorization)
		mustOutputAssertion(t, err)
		return selection.SelectionID
	}
	pendingSelections := make([]string, 0, 20)
	for range 19 {
		pendingSelections = append(pendingSelections, createPendingHistorySelection())
	}
	firstHistoryPage, err := store.ListReleaseEventRoutingHandlerRetrySelections(ctx, account, app, deployment, incident, completionBatch, "")
	mustOutputAssertion(t, err)
	if len(firstHistoryPage.Selections) != 20 || firstHistoryPage.NextCursor != newer.SelectionID ||
		firstHistoryPage.Selections[0].SelectionID != pendingSelections[len(pendingSelections)-1] ||
		firstHistoryPage.Selections[0].Status != "in_progress" || firstHistoryPage.Selections[19].Status != "finished" {
		t.Fatalf("unexpected first handler retry history page: %+v", firstHistoryPage)
	}
	pendingSelections = append(pendingSelections, createPendingHistorySelection())
	olderHistoryPage, err := store.ListReleaseEventRoutingHandlerRetrySelections(ctx, account, app, deployment, incident, completionBatch, firstHistoryPage.NextCursor)
	mustOutputAssertion(t, err)
	if len(olderHistoryPage.Selections) != 1 || olderHistoryPage.NextCursor != "" {
		t.Fatalf("a newly saved selection disturbed handler retry history paging: %+v", olderHistoryPage)
	}
	oldSummary := olderHistoryPage.Selections[0]
	if oldSummary.SelectionID != completionSelection.SelectionID || oldSummary.ItemCount != len(savedSelection.Items) ||
		oldSummary.Status != "finished" || oldSummary.Counts == nil || *oldSummary.Counts != wantCounts ||
		oldSummary.ResultsURL != api.ReleaseEventRoutingHandlerRetrySelectionURL(deployment, incident, completionBatch, completionSelection.SelectionID) ||
		oldSummary.DashboardURL != api.ReleaseEventRoutingHandlerRetrySelectionDashboardURL(deployment, incident, completionBatch, completionSelection.SelectionID) {
		t.Fatalf("older selection summary lost the exact results: %+v", oldSummary)
	}
	emptyHistory, err := store.ListReleaseEventRoutingHandlerRetrySelections(ctx, account, app, deployment, incident, firstDeliveryBatch, "")
	mustOutputAssertion(t, err)
	if emptyHistory.Selections == nil || len(emptyHistory.Selections) != 0 || emptyHistory.NextCursor != "" {
		t.Fatalf("expected an empty handler retry history for a batch without selections: %+v", emptyHistory)
	}
	if _, err := store.ListReleaseEventRoutingHandlerRetrySelections(ctx, account, app, deployment, incident, firstDeliveryBatch, firstHistoryPage.NextCursor); !errors.Is(err, state.ErrReleaseEventRecoveryQuery) {
		t.Fatalf("a cursor from another batch was accepted: %v", err)
	}
	if _, err := store.ListReleaseEventRoutingHandlerRetrySelections(ctx, account, app, deployment, incident, uuid.NewString(), ""); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("an unknown batch returned a history page: %v", err)
	}
	for _, id := range pendingSelections {
		_, _, err := store.CancelReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, completionBatch, id, authorization)
		mustOutputAssertion(t, err)
	}

	bulkBatch, receipts, originals, selectionRequest := prepareHandlerSelection("retry-selected-handler-", 4, 14*time.Minute)

	submit := func(request api.ReleaseEventRoutingHandlerRetrySelectionRequest) (api.ReleaseEventRoutingHandlerRetrySelection, bool, error) {
		return store.CreateReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, bulkBatch, request, authorization)
	}
	selection, created, err := submit(selectionRequest)
	mustOutputAssertion(t, err)
	if !created || len(selection.Items) != len(receipts) {
		t.Fatalf("the whole handler selection should be saved before processing: %+v", selection)
	}
	for _, item := range selection.Items {
		if item.State != "pending" {
			t.Fatalf("unexpected handler selection state at submission: %+v", item)
		}
	}
	resent := selectionRequest
	resent.Items = append([]api.ReleaseEventRoutingRetryBatchHandlerRequest(nil), selectionRequest.Items...)
	resent.Items[0], resent.Items[1] = resent.Items[1], resent.Items[0]
	same, created, err := submit(resent)
	mustOutputAssertion(t, err)
	if created || same.SelectionID != selection.SelectionID {
		t.Fatalf("resending the selection created a new job: %+v", same)
	}
	resent.Items = resent.Items[:1]
	if _, _, err := submit(resent); !errors.Is(err, state.ErrReleaseEventRoutingRetryBatchKeyConflict) {
		t.Fatalf("the same key accepted different handler items: %v", err)
	}
	if _, err := store.ReadReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, firstDeliveryBatch, selection.SelectionID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("a different batch could read the handler selection: %v", err)
	}
	// Another operator can link a replay while the saved selection is waiting.
	linkedBatch, _, err := requestReplay(bulkBatch, selectionRequest.Items[1])
	mustOutputAssertion(t, err)
	existingReplay := linkedBatch.Items[1].Delivery.HandlerReplay.InvocationID
	fixtureInvocations = append(fixtureInvocations, existingReplay)
	_, err = pool.Exec(ctx, "DELETE FROM event_fanout_outbox WHERE id=$1::text::bigint", receipts[2].AcceptanceID)
	mustOutputAssertion(t, err)

	readSelection := func() api.ReleaseEventRoutingHandlerRetrySelection {
		t.Helper()
		out, err := store.ReadReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, bulkBatch, selection.SelectionID)
		mustOutputAssertion(t, err)
		return out
	}
	processSelection(state.NewPgStore(pool))
	partiallyProcessed := 0
	for _, item := range readSelection().Items {
		if item.State != "pending" {
			partiallyProcessed++
		}
	}
	if partiallyProcessed != 1 {
		t.Fatalf("the first worker should commit exactly one item, committed %d", partiallyProcessed)
	}
	restarted := state.NewPgStore(pool)
	for range len(receipts) - 1 {
		processSelection(restarted)
	}
	wantStates := []string{"queued", "already_linked", "skipped", "queued"}
	for i, item := range readSelection().Items {
		if item.Position != i+1 || item.State != wantStates[i] {
			t.Fatalf("handler selection item %d = %+v, want %s", i+1, item, wantStates[i])
		}
		var children int
		mustOutputAssertion(t, pool.QueryRow(ctx, "SELECT count(*) FROM invocations WHERE replayed_from_invocation_id=$1", originals[i].ID).Scan(&children))
		switch item.State {
		case "skipped":
			if item.Reason != "attempt_changed" || item.ReplayInvocationID != "" || children != 0 {
				t.Fatalf("pruned receipt produced a replay: %+v, children=%d", item, children)
			}
		case "already_linked":
			if item.ReplayInvocationID != existingReplay || children != 1 {
				t.Fatalf("selection did not reuse the existing replay: %+v, children=%d", item, children)
			}
		case "queued":
			if item.ReplayInvocationID == "" || children != 1 {
				t.Fatalf("eligible handler did not get one replay: %+v, children=%d", item, children)
			}
			fixtureInvocations = append(fixtureInvocations, item.ReplayInvocationID)
			child := claimHandler(item.ReplayInvocationID)
			mustOutputAssertion(t, store.CompleteInvocationClaim(ctx, child.ID, state.InvocationClaim{Attempt: child.Attempts}, nil))
		}
	}
	worked, err = restarted.ProcessNextReleaseEventRoutingHandlerRetrySelectionItem(ctx, noticeAt.Add(time.Hour))
	mustOutputAssertion(t, err)
	if worked {
		t.Fatal("the restarted worker revisited a settled handler selection")
	}
	after, err := store.ReadReleaseEventRoutingRetryBatch(ctx, account, app, deployment, incident, bulkBatch)
	mustOutputAssertion(t, err)
	if after.LatestHandlerRetry == nil || after.LatestHandlerRetry.SelectionID != selection.SelectionID ||
		after.Items[3].Delivery.HandlerReplay == nil || after.Items[3].Delivery.HandlerReplay.Execution.State != "succeeded" {
		t.Fatalf("reopening the routing batch lost selection or replay progress: %+v", after)
	}
	var notices int
	mustOutputAssertion(t, pool.QueryRow(ctx, "SELECT count(*) FROM release_event_routing_retry_handler_notices WHERE batch_id=$1", bulkBatch).Scan(&notices))
	if notices != 2 {
		t.Fatalf("expected a completion notice for each of the two completed bulk replays, got %d", notices)
	}

	// Keep recent selections in a newer batch so the failed filter has to continue
	// past a full scan window with no matches.
	recentSelections := make([]string, 0, 60)
	for range cap(recentSelections) {
		recent, _, err := submit(api.ReleaseEventRoutingHandlerRetrySelectionRequest{
			IdempotencyKey: uuid.NewString(), Items: selectionRequest.Items[2:3],
		})
		mustOutputAssertion(t, err)
		recentSelections = append(recentSelections, recent.SelectionID)
	}
	activePage := incidentHandlerHistory(api.ReleaseEventRoutingHandlerRetryFilterInProgress, "")
	if len(activePage.Selections) != 20 || activePage.NextCursor == "" ||
		activePage.Selections[0].BatchID != bulkBatch || activePage.Selections[0].SelectionID != recentSelections[len(recentSelections)-1] {
		t.Fatalf("incident history did not include the active selections in the newer batch: %+v", activePage)
	}
	firstFailedPage := incidentHandlerHistory(api.ReleaseEventRoutingHandlerRetryFilterFailed, "")
	if len(firstFailedPage.Selections) != 0 || firstFailedPage.NextCursor != recentSelections[0] {
		t.Fatalf("an empty filtered page should continue from the last scanned selection: %+v", firstFailedPage)
	}
	olderFailedPage := incidentHandlerHistory(api.ReleaseEventRoutingHandlerRetryFilterFailed, firstFailedPage.NextCursor)
	if len(olderFailedPage.Selections) != 1 || olderFailedPage.NextCursor != "" {
		t.Fatalf("incident history did not reach the failed selection in the older batch: %+v", olderFailedPage)
	}
	failedSelection := olderFailedPage.Selections[0]
	if failedSelection.BatchID != completionBatch || failedSelection.SelectionID != completionSelection.SelectionID ||
		failedSelection.Counts == nil || *failedSelection.Counts != wantCounts ||
		failedSelection.ResultsURL != oldSummary.ResultsURL || failedSelection.DashboardURL != oldSummary.DashboardURL {
		t.Fatalf("incident history lost the older selection's exact results: %+v", failedSelection)
	}
	if _, err := store.ListReleaseEventRoutingIncidentHandlerRetrySelections(ctx, account, app, deployment, incident, "unknown", ""); !errors.Is(err, state.ErrReleaseEventRecoveryQuery) {
		t.Fatalf("unknown incident filter returned %v", err)
	}
	if _, err := store.ListReleaseEventRoutingIncidentHandlerRetrySelections(ctx, account, app, deployment, incident, "", uuid.NewString()); !errors.Is(err, state.ErrReleaseEventRecoveryQuery) {
		t.Fatalf("unknown incident cursor returned %v", err)
	}
	for _, id := range recentSelections {
		_, _, err := store.CancelReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, bulkBatch, id, authorization)
		mustOutputAssertion(t, err)
	}

	cancelledBatch, _, cancelParents, cancelRequest := prepareHandlerSelection("cancel-selected-handler-", 4, 17*time.Minute)
	cancelSelection, created, err := store.CreateReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, cancelledBatch, cancelRequest, authorization)
	mustOutputAssertion(t, err)
	if !created || !cancelSelection.HasRemaining() {
		t.Fatalf("expected cancellable work in the new selection: %+v", cancelSelection)
	}
	cancelHandlerSelection := func(currentBatch, selectionID string) (api.ReleaseEventRoutingHandlerRetrySelection, bool, error) {
		return state.NewPgStore(pool).CancelReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, currentBatch, selectionID, authorization)
	}
	if _, _, err := cancelHandlerSelection(bulkBatch, cancelSelection.SelectionID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("cancellation escaped the selection's routing batch: %v", err)
	}
	settled, cancelApplied, err := cancelHandlerSelection(bulkBatch, selection.SelectionID)
	mustOutputAssertion(t, err)
	if cancelApplied || settled.Cancellation != nil {
		t.Fatalf("cancelling a settled selection recorded an action: %+v", settled)
	}

	// Queue one replay before the race, with one waiting item held out of the worker's due set.
	processSelection(state.NewPgStore(pool))
	raceAt := noticeAt.Add(time.Hour)
	waitingUntil := raceAt.Add(time.Hour)
	_, err = pool.Exec(ctx, `UPDATE release_event_routing_handler_retry_selection_items
		SET state='waiting',next_attempt_at=$2 WHERE selection_id=$1 AND position=3 AND state='pending'`, cancelSelection.SelectionID, waitingUntil)
	mustOutputAssertion(t, err)
	preRace, err := store.ReadReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, cancelledBatch, cancelSelection.SelectionID)
	mustOutputAssertion(t, err)
	if preRace.Items[0].State != "queued" || preRace.Items[3].State != "waiting" {
		t.Fatalf("expected queued and waiting items before the race: %+v", preRace)
	}
	type cancelHandlerResult struct {
		selection api.ReleaseEventRoutingHandlerRetrySelection
		changed   bool
		err       error
	}
	type handlerClaimResult struct {
		worked bool
		err    error
	}
	startCancel := make(chan struct{})
	cancelResults := make(chan cancelHandlerResult, 1)
	claimResults := make(chan handlerClaimResult, 1)
	go func() {
		<-startCancel
		out, changed, err := cancelHandlerSelection(cancelledBatch, cancelSelection.SelectionID)
		cancelResults <- cancelHandlerResult{selection: out, changed: changed, err: err}
	}()
	go func() {
		<-startCancel
		worked, err := state.NewPgStore(pool).ProcessNextReleaseEventRoutingHandlerRetrySelectionItem(ctx, raceAt)
		claimResults <- handlerClaimResult{worked: worked, err: err}
	}()
	close(startCancel)
	racedCancellation, claimed := <-cancelResults, <-claimResults
	mustOutputAssertion(t, racedCancellation.err)
	mustOutputAssertion(t, claimed.err)
	if !racedCancellation.changed || racedCancellation.selection.HasRemaining() || racedCancellation.selection.Cancellation == nil ||
		racedCancellation.selection.Cancellation.ActorAccountID != authorization.Actor.AccountID ||
		racedCancellation.selection.Cancellation.CancelledAt.Before(cancelSelection.CreatedAt) ||
		!racedCancellation.selection.Items[3].CancelledByOperator {
		t.Fatalf("cancellation missed waiting work or its attribution: %+v", racedCancellation)
	}
	queuedReplays, stoppedHandlers := 0, 0
	for i, item := range racedCancellation.selection.Items {
		var children int
		mustOutputAssertion(t, pool.QueryRow(ctx, "SELECT count(*) FROM invocations WHERE replayed_from_invocation_id=$1", cancelParents[i].ID).Scan(&children))
		switch {
		case item.State == "queued" && !item.CancelledByOperator && item.ReplayInvocationID != "" && children == 1:
			queuedReplays++
			fixtureInvocations = append(fixtureInvocations, item.ReplayInvocationID)
		case item.State == "skipped" && item.CancelledByOperator && item.Reason == "" && item.ReplayInvocationID == "" && children == 0:
			stoppedHandlers++
		default:
			t.Fatalf("handler item has inconsistent cancellation and replay evidence: %+v, replays=%d", item, children)
		}
	}
	wantQueued := 1
	if claimed.worked {
		wantQueued++
	}
	if queuedReplays != wantQueued || racedCancellation.selection.Cancellation.CancelledCount != stoppedHandlers ||
		racedCancellation.selection.Items[0].ReplayInvocationID != preRace.Items[0].ReplayInvocationID {
		t.Fatalf("unexpected race outcome with %d queued and %d cancelled: %+v", queuedReplays, stoppedHandlers, racedCancellation.selection)
	}
	again, cancelApplied, err := cancelHandlerSelection(cancelledBatch, cancelSelection.SelectionID)
	mustOutputAssertion(t, err)
	if cancelApplied || again.Cancellation == nil || *again.Cancellation != *racedCancellation.selection.Cancellation {
		t.Fatalf("repeat cancellation changed the saved attribution: %+v", again)
	}
	resumed := state.NewPgStore(pool)
	worked, err = resumed.ProcessNextReleaseEventRoutingHandlerRetrySelectionItem(ctx, waitingUntil.Add(time.Minute))
	mustOutputAssertion(t, err)
	if worked {
		t.Fatal("restarted worker processed a cancelled handler")
	}
	savedBatch, err := resumed.ReadReleaseEventRoutingRetryBatch(ctx, account, app, deployment, incident, cancelledBatch)
	mustOutputAssertion(t, err)
	if savedBatch.LatestHandlerRetry == nil || savedBatch.LatestHandlerRetry.Cancellation == nil ||
		*savedBatch.LatestHandlerRetry.Cancellation != *again.Cancellation || !savedBatch.LatestHandlerRetry.Items[3].CancelledByOperator {
		t.Fatalf("reopening the routing batch lost its handler cancellation: %+v", savedBatch.LatestHandlerRetry)
	}
	child := claimHandler(preRace.Items[0].ReplayInvocationID)
	mustOutputAssertion(t, store.CompleteInvocationClaim(ctx, child.ID, state.InvocationClaim{Attempt: child.Attempts}, nil))

	// The cancelled selection left the fourth original eligible for a new retry.
	missingEvidence, _, err := store.CreateReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, cancelledBatch,
		api.ReleaseEventRoutingHandlerRetrySelectionRequest{IdempotencyKey: uuid.NewString(), Items: cancelRequest.Items[3:4]}, authorization)
	mustOutputAssertion(t, err)
	processSelection(resumed)
	missingEvidence, err = store.ReadReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, cancelledBatch, missingEvidence.SelectionID)
	mustOutputAssertion(t, err)
	missingReplayID := missingEvidence.Items[0].ReplayInvocationID
	if missingReplayID == "" {
		t.Fatalf("unavailable evidence fixture did not link a replay: %+v", missingEvidence)
	}
	// Remove the exact linked replay before it acquires a saved terminal result.
	_, err = pool.Exec(ctx, "DELETE FROM invocations WHERE id=$1", missingReplayID)
	mustOutputAssertion(t, err)
	unavailablePage := incidentHandlerHistory(api.ReleaseEventRoutingHandlerRetryFilterUnavailable, "")
	if len(unavailablePage.Selections) != 1 || unavailablePage.Selections[0].SelectionID != missingEvidence.SelectionID ||
		unavailablePage.Selections[0].BatchID != cancelledBatch || unavailablePage.Selections[0].Counts == nil ||
		unavailablePage.Selections[0].Counts.Unavailable != 1 {
		t.Fatalf("incident history did not surface the selection with missing replay evidence: %+v", unavailablePage)
	}

	const followupFixtureCount = 75
	followupBatch, followupReceipts, _, followupParents := prepareHandlerSelection("handler-follow-up-", followupFixtureCount, 22*time.Minute)
	sourceSelection, _, err := store.CreateReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch, followupParents, authorization)
	mustOutputAssertion(t, err)
	for range len(followupParents.Items) {
		processSelection(resumed)
	}
	sourceSelection, err = store.ReadReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch, sourceSelection.SelectionID)
	mustOutputAssertion(t, err)
	for i, item := range sourceSelection.Items {
		fixtureInvocations = append(fixtureInvocations, item.ReplayInvocationID)
		replay := claimHandler(item.ReplayInvocationID)
		if i == 2 {
			mustOutputAssertion(t, store.CompleteInvocationClaim(ctx, replay.ID, state.InvocationClaim{Attempt: replay.Attempts}, nil))
		} else {
			mustOutputAssertion(t, store.FailInvocation(ctx, replay.ID, "follow-up needed", 0, 1, state.WithInvocationClaim(replay)))
		}
	}
	_, err = pool.Exec(ctx, "DELETE FROM event_fanout_outbox WHERE id=$1::text::bigint", followupReceipts[1].AcceptanceID)
	mustOutputAssertion(t, err)
	preview, err := store.PreviewReleaseEventRoutingHandlerFollowup(ctx, account, app, deployment, incident, followupBatch, sourceSelection.SelectionID)
	mustOutputAssertion(t, err)
	if preview.TargetDeploymentID == "" || preview.TargetWindowID == "" || len(preview.Items) != followupFixtureCount ||
		!preview.Items[0].Eligible || preview.Items[1].Reason != "receipt_unavailable" ||
		preview.Items[2].Reason != "outcome_not_retryable" || !preview.Items[3].Eligible {
		t.Fatalf("unexpected follow-up preview: %+v", preview)
	}
	// Independent selections can link the same exact replays. Keep views of
	// two failures and just the failure the follow-up will recover.
	selectSameReplays := func(items ...api.ReleaseEventRoutingRetryBatchHandlerRequest) string {
		t.Helper()
		alias, _, err := store.CreateReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch,
			api.ReleaseEventRoutingHandlerRetrySelectionRequest{IdempotencyKey: uuid.NewString(), Items: items}, authorization)
		mustOutputAssertion(t, err)
		for range len(items) {
			processSelection(resumed)
		}
		return alias.SelectionID
	}
	twoFailuresID := selectSameReplays(followupParents.Items[0], followupParents.Items[3])
	recoveredOnlyID := selectSameReplays(followupParents.Items[0])
	readTwoFailures := func() api.ReleaseEventRoutingHandlerRetrySelection {
		t.Helper()
		selection, err := store.ReadReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch, twoFailuresID)
		mustOutputAssertion(t, err)
		return selection
	}
	followupRequest := api.ReleaseEventRoutingHandlerFollowupRequest{
		IdempotencyKey: uuid.NewString(), TargetWindowID: preview.TargetWindowID, Positions: []int{1, 4, 7}, ProtectReceipts: true,
	}
	confirmFollowup := func(request api.ReleaseEventRoutingHandlerFollowupRequest) (api.ReleaseEventRoutingHandlerRetrySelection, bool, error) {
		return store.CreateReleaseEventRoutingHandlerFollowup(ctx, account, app, deployment, incident, followupBatch, sourceSelection.SelectionID, request, authorization)
	}
	pruneAt := time.Now().UTC()
	ageReceipt := func(position int) {
		t.Helper()
		_, err := pool.Exec(ctx, "UPDATE event_fanout_outbox SET delivered_at=$2 WHERE id=$1::text::bigint",
			followupReceipts[position-1].AcceptanceID, pruneAt.Add(-api.EventSettledRetentionMax()-time.Hour))
		mustOutputAssertion(t, err)
	}
	pruneFollowupReceipts := func(at time.Time, retained, pruned []int) {
		t.Helper()
		_, err := state.NewPgStore(pool).PruneSettledPublishedEvents(ctx, at, 100)
		mustOutputAssertion(t, err)
		for _, group := range []struct {
			positions []int
			want      bool
		}{{retained, true}, {pruned, false}} {
			for _, position := range group.positions {
				var exists bool
				mustOutputAssertion(t, pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM event_fanout_outbox WHERE id=$1::text::bigint)",
					followupReceipts[position-1].AcceptanceID).Scan(&exists))
				if exists != group.want {
					t.Fatalf("receipt at position %d retained = %t after pruning, want %t", position, exists, group.want)
				}
			}
		}
	}
	unprotected, created, err := confirmFollowup(api.ReleaseEventRoutingHandlerFollowupRequest{
		IdempotencyKey: uuid.NewString(), TargetWindowID: preview.TargetWindowID, Positions: []int{4},
	})
	mustOutputAssertion(t, err)
	if !created || !unprotected.HasRemaining() || unprotected.ReceiptProtectionUntil != nil {
		t.Fatalf("the default follow-up should stay unprotected: %+v", unprotected)
	}
	ageReceipt(4)
	pruneFollowupReceipts(pruneAt, nil, []int{4})
	processSelection(resumed)

	staleFollowup := followupRequest
	staleFollowup.TargetWindowID = uuid.NewString()
	if _, _, err := confirmFollowup(staleFollowup); !errors.Is(err, state.ErrReleaseEventRoutingHandlerFollowupTarget) {
		t.Fatalf("a changed target release was accepted: %v", err)
	}
	followup, followupCreated, err := confirmFollowup(followupRequest)
	mustOutputAssertion(t, err)
	if !followupCreated || followup.ParentSelectionID != sourceSelection.SelectionID || followup.TargetDeploymentID != preview.TargetDeploymentID ||
		!followup.HasRemaining() || followup.ReceiptProtectionUntil == nil || !followup.ReceiptProtectionUntil.After(pruneAt) {
		t.Fatalf("the preview did not save a follow-up selection: %+v", followup)
	}
	duplicate, followupCreated, err := confirmFollowup(followupRequest)
	mustOutputAssertion(t, err)
	if followupCreated || duplicate.SelectionID != followup.SelectionID || duplicate.ReceiptProtectionUntil == nil ||
		!duplicate.ReceiptProtectionUntil.Equal(*followup.ReceiptProtectionUntil) {
		t.Fatalf("repeating confirmation saved a different follow-up: %+v", duplicate)
	}
	changedProtection := followupRequest
	changedProtection.ProtectReceipts = false
	if _, _, err := confirmFollowup(changedProtection); !errors.Is(err, state.ErrReleaseEventRoutingRetryBatchKeyConflict) {
		t.Fatalf("the request key accepted a change to protection: %v", err)
	}
	confirmProtectedPositions := func(positions ...int) api.ReleaseEventRoutingHandlerRetrySelection {
		t.Helper()
		request := followupRequest
		request.IdempotencyKey, request.Positions = uuid.NewString(), positions
		saved, created, err := confirmFollowup(request)
		mustOutputAssertion(t, err)
		if !created || saved.ReceiptProtectionUntil == nil {
			t.Fatalf("positions %v did not acquire protection: %+v", positions, saved)
		}
		return saved
	}
	toCancel := confirmProtectedPositions(5)
	toExpire := confirmProtectedPositions(2, 6)
	if toExpire.Items[0].ReceiptProtectionUntil != nil || toExpire.Items[1].ReceiptProtectionUntil == nil || toExpire.Items[1].NextAttemptAt == nil {
		t.Fatalf("pending items did not distinguish available and missing receipts: %+v", toExpire.Items)
	}
	pruneAt = time.Now().UTC()
	for _, position := range []int{1, 5, 6, 7} {
		ageReceipt(position)
	}
	pruneFollowupReceipts(pruneAt, []int{1, 5, 6, 7}, []int{4})
	_, cancelledProtection, err := store.CancelReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch, toCancel.SelectionID, authorization)
	mustOutputAssertion(t, err)
	if !cancelledProtection {
		t.Fatal("cancellation did not release the pending follow-up")
	}
	pendingRecovery := readTwoFailures()
	if len(pendingRecovery.Items) != 2 || pendingRecovery.Counts == nil || pendingRecovery.Counts.Failed != 2 {
		t.Fatalf("expected two historical failures: %+v", pendingRecovery)
	}
	for _, item := range pendingRecovery.Items {
		if item.Recovery == nil || item.Recovery.Status != "pending" || item.Recovery.FollowupSelectionID != followup.SelectionID {
			t.Fatalf("pending follow-up was not visible from its exact source replay: %+v", item)
		}
	}
	_, err = pool.Exec(ctx, "DELETE FROM invocations WHERE id=$1", sourceSelection.Items[6].ReplayInvocationID)
	mustOutputAssertion(t, err)
	resumed = state.NewPgStore(pool)
	for range len(followupRequest.Positions) {
		processSelection(resumed)
	}
	followup, err = store.ReadReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch, followup.SelectionID)
	mustOutputAssertion(t, err)
	if len(followup.Items) != 3 || followup.Items[0].State != "queued" || followup.Items[1].State != "skipped" ||
		followup.Items[1].ReplayInvocationID != "" || followup.Items[2].State != "skipped" || followup.Items[2].ReplayInvocationID != "" ||
		followup.Items[0].ReceiptProtectionUntil != nil || followup.Items[0].NextAttemptAt != nil {
		t.Fatalf("follow-up did not recheck the expired receipt and missing source invocation: %+v", followup)
	}
	warningAt := toExpire.ReceiptProtectionUntil.Add(-api.EventRecoveryExpiryWarning)
	assertReleaseRoutingHandlerRetryProtectionWebhook(t, pool, account, app, deployment, incident, followupBatch, toExpire, warningAt, func() {
		tooEarly := followup.ReceiptProtectionUntil.Add(-api.EventRecoveryExpiryWarning - time.Microsecond)
		for _, outsideWindow := range []time.Time{tooEarly, *toExpire.ReceiptProtectionUntil} {
			worked, err := resumed.ProcessNextReleaseEventRoutingHandlerRetryProtectionWarning(ctx, outsideWindow)
			mustOutputAssertion(t, err)
			if worked {
				t.Fatalf("a protection warning was processed outside its window at %s", outsideWindow)
			}
		}
		beforeWarning := warningAt.Add(-time.Microsecond)
		for range 2 {
			worked, err := resumed.ProcessNextReleaseEventRoutingHandlerRetryProtectionWarning(ctx, beforeWarning)
			mustOutputAssertion(t, err)
			if !worked {
				t.Fatal("expected to suppress the warning for a settled or cancelled selection")
			}
		}
	})
	pruneFollowupReceipts(pruneAt, []int{6}, []int{1, 5, 7})
	pruneFollowupReceipts(*toExpire.ReceiptProtectionUntil, nil, []int{6})
	expiredHold, err := resumed.ReadReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch, toExpire.SelectionID)
	mustOutputAssertion(t, err)
	if !expiredHold.HasRemaining() {
		t.Fatalf("receipt protection should expire without a worker state change: %+v", expiredHold)
	}
	for i, item := range sourceSelection.Items {
		var children int
		want := 0
		if i == 0 {
			want = 1
		}
		mustOutputAssertion(t, pool.QueryRow(ctx, "SELECT count(*) FROM invocations WHERE replayed_from_invocation_id=$1", item.ReplayInvocationID).Scan(&children))
		if children != want {
			t.Fatalf("source replay at position %d has %d children, want %d", i+1, children, want)
		}
	}
	followupReplay := claimHandler(followup.Items[0].ReplayInvocationID)
	fixtureInvocations = append(fixtureInvocations, followupReplay.ID)
	_, pinnedVersion, err := state.ResolveInvocationVersion(ctx, store, followupReplay)
	mustOutputAssertion(t, err)
	if pinnedVersion.DeploymentID != preview.TargetDeploymentID {
		t.Fatalf("follow-up dispatch chose %s, want %s", pinnedVersion.DeploymentID, preview.TargetDeploymentID)
	}
	_, err = pool.Exec(ctx, "UPDATE release_event_windows SET closed_at=clock_timestamp(),replacement_deployment_id=deployment_id WHERE id=$1", preview.TargetWindowID)
	mustOutputAssertion(t, err)
	_, _, pinErr := state.ResolveInvocationVersion(ctx, store, followupReplay)
	_, err = pool.Exec(ctx, "UPDATE release_event_windows SET closed_at=NULL,replacement_deployment_id=NULL WHERE id=$1", preview.TargetWindowID)
	mustOutputAssertion(t, err)
	if !errors.Is(pinErr, state.ErrConflict) {
		t.Fatalf("dispatch accepted a follow-up after the reviewed window closed: %v", pinErr)
	}
	mustOutputAssertion(t, store.CompleteInvocationClaim(ctx, followupReplay.ID, state.InvocationClaim{Attempt: followupReplay.Attempts}, nil))
	_, err = pool.Exec(ctx, "DELETE FROM invocations WHERE id IN ($1,$2)", followupReplay.ID, sourceSelection.Items[0].ReplayInvocationID)
	mustOutputAssertion(t, err)
	duplicate, followupCreated, err = confirmFollowup(followupRequest)
	mustOutputAssertion(t, err)
	if followupCreated || duplicate.SelectionID != followup.SelectionID || duplicate.Counts == nil || duplicate.Counts.Succeeded != 1 || duplicate.Counts.Skipped != 2 {
		t.Fatalf("saved follow-up lost its outcome after invocation pruning: %+v", duplicate)
	}
	_, _, err = store.CancelReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch, toExpire.SelectionID, authorization)
	mustOutputAssertion(t, err)
	holderReceipt := newRetryable("handler-follow-up-capacity-holder")
	newBatch(holderReceipt)
	process(now.Add(62 * time.Minute))
	holderWork := claimRouting(holderReceipt)
	holder := admit(holderWork)
	consumer := holderWork.Recipient
	current, err := store.GetEventSubscriptionDeliveryControl(ctx, account, consumer.AppID, consumer.ID)
	mustOutputAssertion(t, err)
	if current.LiveDeliveries < 1 {
		t.Fatal("the subscriber delivery should occupy capacity")
	}
	mustOutputAssertion(t, store.UpdateAccountPlan(ctx, account, api.PlanFree))
	limits := api.MustLimitsFor(api.PlanFree).EventDeliveries
	var liveInApp int
	mustOutputAssertion(t, pool.QueryRow(ctx, "SELECT count(*) FROM event_delivery_slots WHERE account_id=$1 AND app_id=$2 AND live",
		account, consumer.AppID).Scan(&liveInApp))
	var appSlotHolders []string
	for remaining := limits.PerApp - liveInApp; remaining > 0; {
		n := min(remaining, limits.PerConsumer)
		sub, _, err := store.UpsertEventSubscription(ctx, account, consumer.AppID,
			"capacity.fixture."+strconv.Itoa(remaining), "capacity.fixture", nil)
		mustOutputAssertion(t, err)
		appSlotHolders = append(appSlotHolders, seedReleaseHandlerCapacitySlots(t, ctx, pool, account, consumer.AppID, sub.ID, n)...)
		remaining -= n
	}
	fixtureInvocations = append(fixtureInvocations, appSlotHolders...)

	type capacityAttempt struct {
		worked bool
		err    error
	}
	saveCapacityWaits := func(t *testing.T, waitTx sqlc.DBTX, selection api.ReleaseEventRoutingHandlerRetrySelection, scope string, pollAt time.Time) {
		t.Helper()
		q := sqlc.New()
		for _, item := range selection.Items {
			claimAt := pgtype.Timestamptz{Time: time.Now(), Valid: true}
			claim, err := q.ClaimReleaseEventRoutingHandlerRetrySelectionItem(ctx, waitTx, sqlc.ClaimReleaseEventRoutingHandlerRetrySelectionItemParams{
				NowAt: claimAt, ClaimWindow: api.RoutingRetryClaimWindow,
			})
			mustOutputAssertion(t, err)
			if claim.SelectionID.Bytes != uuid.MustParse(selection.SelectionID) || int(claim.Position)+1 != item.Position {
				t.Fatalf("claimed selection %s position %d, want %s position %d", claim.SelectionID, claim.Position+1, selection.SelectionID, item.Position)
			}
			locked, err := q.LockReleaseEventRoutingHandlerRetrySelectionItem(ctx, waitTx, sqlc.LockReleaseEventRoutingHandlerRetrySelectionItemParams{
				SelectionID: claim.SelectionID, Position: claim.Position, NowAt: claimAt,
			})
			mustOutputAssertion(t, err)
			mustOutputAssertion(t, q.FinishReleaseEventRoutingHandlerRetrySelectionItem(ctx, waitTx, sqlc.FinishReleaseEventRoutingHandlerRetrySelectionItemParams{
				SelectionID: claim.SelectionID, Position: claim.Position, State: "waiting", Reason: "delivery_capacity",
				NextAttemptAt:        pgtype.Timestamptz{Time: pollAt, Valid: true},
				CapacityWaitSourceID: claim.InvocationID, CapacityWaitScope: scope, ClaimSnapshot: claim.ClaimSnapshot,
				Channel:       db.NotifyReleaseEventRoutingHandlerRetryReady,
				LastAttemptAt: claim.AttemptAt, LastAttemptTrigger: locked.AttemptTrigger,
			}))
		}
	}
	startCapacityWorker := func(t *testing.T, listener <-chan db.Notification, restarted *state.PgStore) (func(bool), func()) {
		t.Helper()
		workerCtx, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		results := make(chan capacityAttempt, 4)
		go func() {
			defer close(done)
			releaserouting.RunHandlerRetrySelections(workerCtx, handlerRetryWorkerFunc(func(ctx context.Context, now time.Time, priority state.HandlerRetrySelectionPriority, rotation *state.HandlerRetryWakeRotation) (bool, error) {
				worked, err := restarted.ProcessNextReleaseEventRoutingHandlerRetrySelectionWithPriority(ctx, now, priority, rotation)
				select {
				case results <- capacityAttempt{worked, err}:
				case <-ctx.Done():
				}
				return worked, err
			}), listener, slog.New(slog.NewTextHandler(io.Discard, nil)))
		}()
		expectAttempt := func(worked bool) {
			t.Helper()
			select {
			case result := <-results:
				mustOutputAssertion(t, result.err)
				if result.worked != worked {
					t.Fatalf("worker reported work = %t, want %t", result.worked, worked)
				}
			case <-time.After(4 * time.Second):
				t.Fatal("worker did not process the durable wakeup before its scheduled poll")
			}
		}
		return expectAttempt, func() { stop(); <-done }
	}

	// Run two independently rotating workers through a bounded number of turns.
	runCompetingCapacityWorkers := func(t *testing.T, metrics *wire.OpsMetrics, turnsPerWorker int) {
		t.Helper()
		workerCtx, stop := context.WithTimeout(ctx, 4*time.Second)
		defer stop()
		const workers = 2
		start := make(chan struct{})
		started := make(chan struct{}, workers)
		done := make(chan error, workers)
		for range workers {
			worker := state.NewPgStore(pool).WithHandlerRetryCapacityObserver(metrics.ObserveEventHandlerRetryCapacityAttempt)
			go func() {
				sweepCtx, stopSweep := context.WithCancel(workerCtx)
				defer stopSweep()
				started <- struct{}{}
				<-start
				var workerErr error
				turns := 0
				releaserouting.RunHandlerRetrySelections(sweepCtx, handlerRetryWorkerFunc(func(ctx context.Context, now time.Time, priority state.HandlerRetrySelectionPriority, rotation *state.HandlerRetryWakeRotation) (bool, error) {
					turns++
					worked, err := worker.ProcessNextReleaseEventRoutingHandlerRetrySelectionWithPriority(ctx, now, priority, rotation)
					// SKIP LOCKED can end a sweep while the other worker holds matches.
					if err != nil || !worked || turns == turnsPerWorker {
						workerErr = err
						stopSweep()
					}
					return worked, err
				}), nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
				done <- workerErr
			}()
		}
		for range workers {
			<-started
		}
		close(start)
		for range workers {
			mustOutputAssertion(t, <-done)
		}
		mustOutputAssertion(t, workerCtx.Err())
	}

	assertAttemptTrigger := func(t *testing.T, item api.ReleaseEventRoutingHandlerRetrySelectionItem, trigger string) {
		t.Helper()
		if item.LastAttemptTrigger != trigger || item.LastAttemptAt == nil || item.LastAttemptAt.IsZero() {
			t.Fatalf("expected a recorded %s attempt, got %+v", trigger, item)
		}
	}
	assertWaitReleaseHandoff := func(t *testing.T, selection api.ReleaseEventRoutingHandlerRetrySelection, scope, holderID string) string {
		t.Helper()
		// Use a fresh session so earlier readiness notifications cannot enter this race.
		listenPool, err := pgxpool.NewWithConfig(ctx, pool.Config())
		mustOutputAssertion(t, err)
		defer listenPool.Close()
		listener, unsubscribe, err := db.Subscribe(ctx, listenPool, []string{db.NotifyReleaseEventRoutingHandlerRetryReady})
		mustOutputAssertion(t, err)
		defer unsubscribe()

		// Start the release before claiming the items, but keep the slot
		// change invisible at claim time by holding its transaction open.
		releaseTx, err := pool.Begin(ctx)
		mustOutputAssertion(t, err)
		defer func() { _ = releaseTx.Rollback(ctx) }()
		released, err := releaseTx.Exec(ctx, "UPDATE invocations SET state='cancelled',completed_at=clock_timestamp() WHERE id=$1 AND state='pending'", holderID)
		mustOutputAssertion(t, err)
		if released.RowsAffected() != 1 {
			t.Fatal("expected a pending invocation to release its slot")
		}
		var recordedAt time.Time
		mustOutputAssertion(t, releaseTx.QueryRow(ctx, `SELECT released_at FROM release_event_routing_handler_retry_consumer_wakes
			WHERE release_xid=pg_current_xact_id()`).Scan(&recordedAt))

		// Use the real claim and finish queries and hold both wait registrations
		// open until the release has committed and the new worker has started.
		waitTx, err := pool.Begin(ctx)
		mustOutputAssertion(t, err)
		defer func() { _ = waitTx.Rollback(ctx) }()
		pollAt := time.Now().UTC().Truncate(time.Microsecond).Add(api.PostReleaseWatchCheckIntervalSeconds * time.Second)
		saveCapacityWaits(t, waitTx, selection, scope, pollAt)
		mustOutputAssertion(t, releaseTx.Commit(ctx))
		select {
		case wake := <-listener:
			if wake.Channel != db.NotifyReleaseEventRoutingHandlerRetryReady {
				t.Fatalf("unexpected capacity notification: %+v", wake)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("the release did not record a wakeup while the waits were uncommitted")
		}

		metrics := wire.NewOpsMetrics("apid")
		restarted := state.NewPgStore(pool).WithHandlerRetryCapacityObserver(metrics.ObserveEventHandlerRetryCapacityAttempt)
		health := prometheus.NewRegistry()
		health.MustRegister(releaserouting.NewHandlerRetryWakeHealthCollector(restarted, nil),
			releaserouting.NewHandlerRetrySlotReleaseWakeHealthCollector(restarted, nil))
		const awaitingMetric = "apid_event_handler_retry_slot_release_wakes_awaiting_reconciliation"
		const oldestAwaitingMetric = "apid_event_handler_retry_oldest_slot_release_wake_awaiting_reconciliation_seconds"
		const readyMetric = "apid_event_handler_retry_ready_wakes"
		readHealth := func() map[string]float64 {
			t.Helper()
			families, err := health.Gather()
			mustOutputAssertion(t, err)
			if len(families) != 4 {
				t.Fatalf("expected both wake health reads to report, got %d metric families", len(families))
			}
			values := make(map[string]float64, len(families))
			for _, family := range families {
				values[family.GetName()] = family.Metric[0].GetGauge().GetValue()
			}
			return values
		}
		expectAttempt, stopWorker := startCapacityWorker(t, listener, restarted)
		defer stopWorker()
		expectAttempt(false)
		if attempts, wakes, _, outcomes := readHandlerRetryCapacityMetrics(t, metrics, "slot_release"); attempts != 0 || wakes != 0 || outcomes["queued"] != 0 {
			t.Fatalf("observed %v attempts, %d wakes, and outcomes %v before the waits committed", attempts, wakes, outcomes)
		}
		stopWorker()
		if values := readHealth(); values[awaitingMetric] != 0 || values[oldestAwaitingMetric] != 0 || values[readyMetric] != 0 {
			t.Fatalf("a wake without a committed wait appeared in the backlog: %v", values)
		}
		mustOutputAssertion(t, waitTx.Commit(ctx))
		select {
		case wake := <-listener:
			if wake.Channel != db.NotifyReleaseEventRoutingHandlerRetryReady {
				t.Fatalf("unexpected capacity wait registration notification: %+v", wake)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("the committed capacity waits did not notify the retry worker")
		}
		if values := readHealth(); values[awaitingMetric] != 1 || values[oldestAwaitingMetric] <= 0 || values[readyMetric] != 0 {
			t.Fatalf("expected one wake awaiting reconciliation across both committed waits: %v", values)
		}

		// The shared read must leave the reconciler able to skip a locked wake.
		lockedWake, err := pool.Begin(ctx)
		mustOutputAssertion(t, err)
		defer func() { _ = lockedWake.Rollback(ctx) }()
		_, err = lockedWake.Exec(ctx, "SELECT id FROM release_event_routing_handler_retry_consumer_wakes WHERE released_at=$1 FOR UPDATE", recordedAt)
		mustOutputAssertion(t, err)
		claimCtx, cancelClaim := context.WithTimeout(ctx, time.Second)
		worked, err := restarted.ProcessNextReleaseEventRoutingHandlerRetrySelectionItem(claimCtx, time.Now())
		cancelClaim()
		mustOutputAssertion(t, err)
		if worked {
			t.Fatal("the reconciler processed a wake locked by another transaction")
		}
		mustOutputAssertion(t, lockedWake.Rollback(ctx))

		expectAttempt, stopWorker = startCapacityWorker(t, listener, restarted)
		defer stopWorker()
		expectAttempt(true)
		expectAttempt(true)
		expectAttempt(false)
		stopWorker()
		if values := readHealth(); values[awaitingMetric] != 0 || values[oldestAwaitingMetric] != 0 || values[readyMetric] != 0 {
			t.Fatalf("the consumed wake still appears in the backlog: %v", values)
		}

		saved, err := store.ReadReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch, selection.SelectionID)
		mustOutputAssertion(t, err)
		first, second := saved.Items[0], saved.Items[1]
		if first.State != "queued" || first.ReplayInvocationID == "" || !time.Now().Before(pollAt) {
			t.Fatalf("the oldest follow-up did not queue ahead of its scheduled check: %+v", first)
		}
		assertAttemptTrigger(t, first, "slot_release")
		attempts, wakes, sum, outcomes := readHandlerRetryCapacityMetrics(t, metrics, "slot_release")
		if attempts != 1 || wakes != 1 || outcomes["queued"] != 1 || outcomes["capacity_blocked"] != 0 {
			t.Fatalf("expected one committed slot-triggered attempt to queue, got %v attempts, %d samples, and outcomes %v", attempts, wakes, outcomes)
		}
		if count := readScheduledRetriesWithPendingSlotRelease(t, metrics); count != 0 {
			t.Fatalf("the reconciled wake counted as a scheduled fallback: %v", count)
		}
		if delta := time.Duration(sum*float64(time.Second)) - first.LastAttemptAt.Sub(recordedAt); delta < -time.Microsecond || delta > time.Microsecond {
			t.Fatalf("wake latency did not include the original release time, difference %v", delta)
		}
		fixtureInvocations = append(fixtureInvocations, first.ReplayInvocationID)
		if second.State != "waiting" || second.NextAttemptAt == nil || !second.NextAttemptAt.Equal(pollAt) {
			t.Fatalf("the same release advanced a second follow-up: %+v", second)
		}
		_, _, err = store.CancelReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch, selection.SelectionID, authorization)
		mustOutputAssertion(t, err)
		return first.ReplayInvocationID
	}

	t.Run("release_before_app_wait_commit", func(t *testing.T) {
		var siblingSubscription string
		siblingHolder := appSlotHolders[len(appSlotHolders)-1]
		mustOutputAssertion(t, pool.QueryRow(ctx, `SELECT subscription_id FROM event_delivery_slots
			WHERE invocation_id=$1 AND account_id=$2 AND app_id=$3 AND live`, siblingHolder, account, consumer.AppID).Scan(&siblingSubscription))
		if siblingSubscription == consumer.ID || current.LiveDeliveries >= int64(limits.PerConsumer) {
			t.Fatal("expected a full app with spare capacity for the retry's consumer")
		}
		selection := confirmProtectedPositions(25, 26)
		replayID := assertWaitReleaseHandoff(t, selection, "app", siblingHolder)

		// Restore the original live counts for the remaining capacity scenarios.
		mustOutputAssertion(t, store.CancelInvocation(ctx, replayID))
		fixtureInvocations = append(fixtureInvocations, seedReleaseHandlerCapacitySlots(t, ctx, pool, account, consumer.AppID, siblingSubscription, 1)...)
	})

	t.Run("scheduled_fallback_observes_slot_release_only_after_commit", func(t *testing.T) {
		selection := confirmProtectedPositions(37)
		wakeHolder := appSlotHolders[len(appSlotHolders)-2]
		var subscriptionID string
		mustOutputAssertion(t, pool.QueryRow(ctx, "SELECT subscription_id FROM event_delivery_slots WHERE invocation_id=$1 AND live", wakeHolder).Scan(&subscriptionID))
		releaseTx, err := pool.Begin(ctx)
		mustOutputAssertion(t, err)
		defer func() { _ = releaseTx.Rollback(ctx) }()
		released, err := releaseTx.Exec(ctx, "UPDATE invocations SET state='cancelled',completed_at=clock_timestamp() WHERE id=$1 AND state='pending'", wakeHolder)
		mustOutputAssertion(t, err)
		if released.RowsAffected() != 1 {
			t.Fatal("expected a pending invocation to release its slot")
		}
		waitTx, err := pool.Begin(ctx)
		mustOutputAssertion(t, err)
		defer func() { _ = waitTx.Rollback(ctx) }()
		pollAt := time.Now().Add(api.PostReleaseWatchCheckIntervalSeconds * time.Second)
		saveCapacityWaits(t, waitTx, selection, "app", pollAt)
		mustOutputAssertion(t, releaseTx.Commit(ctx))
		mustOutputAssertion(t, waitTx.Commit(ctx))

		metrics := wire.NewOpsMetrics("apid")
		worker := state.NewPgStore(pool).WithHandlerRetryCapacityObserver(metrics.ObserveEventHandlerRetryCapacityAttempt)
		health, err := worker.ReadReleaseEventRoutingHandlerRetrySlotReleaseWakeHealth(ctx)
		mustOutputAssertion(t, err)
		if health.WakesAwaitingReconciliation != 1 {
			t.Fatalf("expected one pending wake before the scheduled deadline: %+v", health)
		}
		// Leave reconciliation paused and make the wait due without a sleep.
		_, err = pool.Exec(ctx, `UPDATE release_event_routing_handler_retry_selection_items
			SET followup_due_at=clock_timestamp() WHERE selection_id=$1`, selection.SelectionID)
		mustOutputAssertion(t, err)
		health, err = worker.ReadReleaseEventRoutingHandlerRetrySlotReleaseWakeHealth(ctx)
		mustOutputAssertion(t, err)
		if health.WakesAwaitingReconciliation != 0 {
			t.Fatalf("a scheduled deadline must remove the item from the reconciliation backlog: %+v", health)
		}
		_, err = pool.Exec(ctx, `CREATE FUNCTION reject_scheduled_retry_commit() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN RAISE EXCEPTION 'injected scheduled retry commit failure'; END $$;
			CREATE CONSTRAINT TRIGGER reject_scheduled_retry_commit AFTER UPDATE ON release_event_routing_handler_retry_selection_items
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (OLD.state='waiting' AND NEW.last_attempt_trigger='scheduled_check')
			EXECUTE FUNCTION reject_scheduled_retry_commit();`)
		mustOutputAssertion(t, err)
		dropFault := `DROP TRIGGER IF EXISTS reject_scheduled_retry_commit ON release_event_routing_handler_retry_selection_items;
			DROP FUNCTION IF EXISTS reject_scheduled_retry_commit();`
		defer func() { _, _ = pool.Exec(ctx, dropFault) }()
		worked, err := worker.ProcessNextReleaseEventRoutingHandlerRetrySelectionItem(ctx, time.Now())
		var pgErr *pgconn.PgError
		if worked || !errors.As(err, &pgErr) || pgErr.Message != "injected scheduled retry commit failure" {
			t.Fatalf("expected a scheduled attempt to roll back at commit, work=%t err=%v", worked, err)
		}
		if count := readScheduledRetriesWithPendingSlotRelease(t, metrics); count != 0 {
			t.Fatalf("rolled-back scheduled retry incremented the counter: %v", count)
		}
		_, err = pool.Exec(ctx, dropFault)
		mustOutputAssertion(t, err)

		worked, err = worker.ProcessNextReleaseEventRoutingHandlerRetrySelectionItem(ctx, time.Now())
		mustOutputAssertion(t, err)
		if !worked {
			t.Fatal("expected the worker to retry the rolled-back scheduled attempt")
		}
		saved, err := store.ReadReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch, selection.SelectionID)
		mustOutputAssertion(t, err)
		item := saved.Items[0]
		assertAttemptTrigger(t, item, "scheduled_check")
		if item.State != "queued" || item.ReplayInvocationID == "" {
			t.Fatalf("expected scheduled fallback to queue the retry: %+v", item)
		}
		if attempts, wakes, _, outcomes := readHandlerRetryCapacityMetrics(t, metrics, "scheduled_check"); attempts != 1 || wakes != 0 || outcomes["queued"] != 1 {
			t.Fatalf("expected one committed scheduled attempt, got %v attempts, %d latency samples, and outcomes %v", attempts, wakes, outcomes)
		}
		if count := readScheduledRetriesWithPendingSlotRelease(t, metrics); count != 1 {
			t.Fatalf("expected one scheduled retry with a pending slot release, got %v", count)
		}
		fixtureInvocations = append(fixtureInvocations, item.ReplayInvocationID)
		mustOutputAssertion(t, store.CancelInvocation(ctx, item.ReplayInvocationID))
		fixtureInvocations = append(fixtureInvocations, seedReleaseHandlerCapacitySlots(t, ctx, pool, account, consumer.AppID, subscriptionID, 1)...)
	})

	t.Run("durable_slot_release_progresses_under_scheduled_load", func(t *testing.T) {
		selection := confirmProtectedPositions(38, 39)
		wakeHolder := appSlotHolders[len(appSlotHolders)-3]
		var subscriptionID string
		mustOutputAssertion(t, pool.QueryRow(ctx, "SELECT subscription_id FROM event_delivery_slots WHERE invocation_id=$1 AND live", wakeHolder).Scan(&subscriptionID))
		releaseTx, err := pool.Begin(ctx)
		mustOutputAssertion(t, err)
		defer func() { _ = releaseTx.Rollback(ctx) }()
		released, err := releaseTx.Exec(ctx, "UPDATE invocations SET state='cancelled',completed_at=clock_timestamp() WHERE id=$1 AND state='pending'", wakeHolder)
		mustOutputAssertion(t, err)
		if released.RowsAffected() != 1 {
			t.Fatal("expected one pending invocation to release its slot")
		}
		waitTx, err := pool.Begin(ctx)
		mustOutputAssertion(t, err)
		defer func() { _ = waitTx.Rollback(ctx) }()
		pollAt := time.Now().UTC().Truncate(time.Microsecond).Add(api.PostReleaseWatchCheckIntervalSeconds * time.Second)
		saveCapacityWaits(t, waitTx, selection, "app", pollAt)
		mustOutputAssertion(t, releaseTx.Commit(ctx))
		mustOutputAssertion(t, waitTx.Commit(ctx))

		scheduled := confirmProtectedPositions(40, 41, 42, 43, 44, 45, 46, 47)
		saveCapacityWaits(t, pool, scheduled, "app", pollAt)
		// Scheduled claims still do work. Their revoked publisher authorization
		// keeps them from competing with the woken waiter for the released slot.
		_, err = pool.Exec(ctx, `UPDATE release_event_routing_handler_retry_selections
			SET confirmed_access=jsonb_build_object('AppOrgID',$2::text) WHERE id=$1`, scheduled.SelectionID, uuid.NewString())
		mustOutputAssertion(t, err)
		_, err = pool.Exec(ctx, `UPDATE release_event_routing_handler_retry_selection_items
			SET followup_due_at=clock_timestamp()-interval '1 second' WHERE selection_id=$1`, scheduled.SelectionID)
		mustOutputAssertion(t, err)

		health, err := resumed.ReadReleaseEventRoutingHandlerRetrySlotReleaseWakeHealth(ctx)
		mustOutputAssertion(t, err)
		if health.WakesAwaitingReconciliation != 1 {
			t.Fatalf("expected one durable release awaiting reconciliation, got %+v", health)
		}
		metrics := wire.NewOpsMetrics("apid")
		runCompetingCapacityWorkers(t, metrics, 3)

		saved, err := store.ReadReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch, selection.SelectionID)
		mustOutputAssertion(t, err)
		first, second := saved.Items[0], saved.Items[1]
		if first.State != "queued" || first.ReplayInvocationID == "" || first.LastAttemptAt == nil || !first.LastAttemptAt.Before(pollAt) {
			t.Fatalf("the durable release did not queue ahead of the scheduled check: %+v", first)
		}
		assertAttemptTrigger(t, first, "slot_release")
		if second.State != "waiting" || second.NextAttemptAt == nil || !second.NextAttemptAt.Equal(pollAt) {
			t.Fatalf("the same release advanced a second wait: %+v", second)
		}
		if attempts, wakes, _, outcomes := readHandlerRetryCapacityMetrics(t, metrics, "slot_release"); attempts != 1 || wakes != 1 || outcomes["queued"] != 1 {
			t.Fatalf("expected one committed wake attempt, got %v attempts, %d latency samples, and outcomes %v", attempts, wakes, outcomes)
		}
		if attempts, _, _, outcomes := readHandlerRetryCapacityMetrics(t, metrics, "scheduled_check"); attempts == 0 || attempts >= float64(len(scheduled.Items)) || outcomes["skipped"] != attempts {
			t.Fatalf("expected scheduled claims to make progress with due work remaining, got %v attempts and outcomes %v", attempts, outcomes)
		}
		if count := readScheduledRetriesWithPendingSlotRelease(t, metrics); count != 0 {
			t.Fatalf("the observed release reached scheduled fallback: %v", count)
		}
		health, err = resumed.ReadReleaseEventRoutingHandlerRetrySlotReleaseWakeHealth(ctx)
		mustOutputAssertion(t, err)
		if health.WakesAwaitingReconciliation != 0 {
			t.Fatalf("the consumed release is still awaiting reconciliation: %+v", health)
		}
		for _, saved := range []api.ReleaseEventRoutingHandlerRetrySelection{selection, scheduled} {
			_, _, err := store.CancelReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch, saved.SelectionID, authorization)
			mustOutputAssertion(t, err)
		}
		fixtureInvocations = append(fixtureInvocations, first.ReplayInvocationID)
		mustOutputAssertion(t, store.CancelInvocation(ctx, first.ReplayInvocationID))
		fixtureInvocations = append(fixtureInvocations, seedReleaseHandlerCapacitySlots(t, ctx, pool, account, consumer.AppID, subscriptionID, 1)...)
	})

	capacitySelection := confirmProtectedPositions(8)
	attemptAt := time.Now().UTC().Truncate(time.Microsecond).Add(time.Minute)
	checkNext := func(at time.Time) {
		t.Helper()
		worked, err := resumed.ProcessNextReleaseEventRoutingHandlerRetrySelectionItem(ctx, at)
		mustOutputAssertion(t, err)
		if !worked {
			t.Fatal("expected the follow-up worker to process the capacity selection")
		}
	}
	recheckMetrics := wire.NewOpsMetrics("apid")
	recheckStore := state.NewPgStore(pool).WithHandlerRetryCapacityObserver(recheckMetrics.ObserveEventHandlerRetryCapacityAttempt)
	measuredCheck := func() {
		t.Helper()
		worked, err := recheckStore.ProcessNextReleaseEventRoutingHandlerRetrySelectionItem(ctx, attemptAt)
		mustOutputAssertion(t, err)
		if !worked {
			t.Fatal("expected the measured worker to process the capacity selection")
		}
	}
	measuredCheck()
	readCapacityItem := func(selectionID string) api.ReleaseEventRoutingHandlerRetrySelectionItem {
		t.Helper()
		saved, err := store.ReadReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch, selectionID)
		mustOutputAssertion(t, err)
		return saved.Items[0]
	}
	waiting := readCapacityItem(capacitySelection.SelectionID)
	next := attemptAt.Add(api.PostReleaseWatchCheckIntervalSeconds * time.Second)
	assertCapacityWaitKey := func(selectionID, appID, subscriptionID string) {
		t.Helper()
		var matches bool
		mustOutputAssertion(t, pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM release_event_routing_handler_retry_selection_items
			WHERE selection_id=$1 AND capacity_wait_account_id=$2 AND capacity_wait_app_id IS NOT DISTINCT FROM nullif($3::text,'')::uuid
				AND capacity_wait_started_at IS NOT NULL AND capacity_wait_subscription_id IS NOT DISTINCT FROM nullif($4::text,''))`,
			selectionID, account, appID, subscriptionID).Scan(&matches))
		if !matches {
			t.Fatalf("selection %s did not register the expected capacity wait for app %q and subscription %q", selectionID, appID, subscriptionID)
		}
		scope := "account"
		switch {
		case subscriptionID != "":
			scope = "consumer"
		case appID != "":
			scope = "app"
		}
		if item := readCapacityItem(selectionID); item.CapacityWaitScope != scope || item.CapacityWaitStartedAt == nil {
			t.Fatalf("selection %s did not report the %s capacity wait: %+v", selectionID, scope, item)
		}
	}
	assertCapacityWaitKey(capacitySelection.SelectionID, consumer.AppID, "")
	assertAttemptTrigger(t, waiting, "scheduled_check")
	if waiting.State != "waiting" || waiting.WaitReason != "delivery_capacity" || waiting.Reason != "" ||
		waiting.CapacityWaitScope != "app" || waiting.CapacityWaitStartedAt == nil ||
		waiting.NextAttemptAt == nil || !waiting.NextAttemptAt.Equal(next) || waiting.ReceiptProtectionUntil == nil ||
		!waiting.ReceiptProtectionUntil.Equal(*capacitySelection.ReceiptProtectionUntil) {
		t.Fatalf("expected capacity, schedule and hold details for the waiting item: %+v", waiting)
	}
	batchWithWait, err := store.ReadReleaseEventRoutingRetryBatch(ctx, account, app, deployment, incident, followupBatch)
	mustOutputAssertion(t, err)
	if latest := batchWithWait.LatestHandlerRetry; latest == nil || latest.SelectionID != capacitySelection.SelectionID ||
		latest.Items[0].WaitReason != waiting.WaitReason || latest.Items[0].ReceiptProtectionUntil == nil ||
		latest.Items[0].CapacityWaitScope != waiting.CapacityWaitScope || latest.Items[0].CapacityWaitStartedAt == nil ||
		!latest.Items[0].CapacityWaitStartedAt.Equal(*waiting.CapacityWaitStartedAt) ||
		latest.Items[0].LastAttemptTrigger != waiting.LastAttemptTrigger || latest.Items[0].LastAttemptAt == nil ||
		!latest.Items[0].LastAttemptAt.Equal(*waiting.LastAttemptAt) {
		t.Fatalf("latest selection omitted capacity wait details: %+v", latest)
	}
	_, err = pool.Exec(ctx, "UPDATE release_event_routing_handler_retry_selections SET receipt_protection_until=clock_timestamp() WHERE id=$1", capacitySelection.SelectionID)
	mustOutputAssertion(t, err)
	if expired := readCapacityItem(capacitySelection.SelectionID); expired.State != "waiting" || expired.ReceiptProtectionUntil != nil || expired.WaitReason != waiting.WaitReason {
		t.Fatalf("elapsed protection changed the pending capacity wait: %+v", expired)
	}
	wakeHealthRegistry := prometheus.NewRegistry()
	wakeHealthRegistry.MustRegister(releaserouting.NewHandlerRetryWakeHealthCollector(state.NewPgStore(pool), nil))
	readWakeHealth := func() (ready, age float64) {
		t.Helper()
		families, err := wakeHealthRegistry.Gather()
		mustOutputAssertion(t, err)
		if len(families) != 2 {
			t.Fatalf("expected both ready-wake gauges, got %d families", len(families))
		}
		for _, family := range families {
			switch family.GetName() {
			case "apid_event_handler_retry_ready_wakes":
				ready = family.Metric[0].GetGauge().GetValue()
			case "apid_event_handler_retry_oldest_ready_wake_seconds":
				age = family.Metric[0].GetGauge().GetValue()
			}
		}
		return ready, age
	}
	// A stale wake marker from an earlier deadline must not count.
	_, err = pool.Exec(ctx, `UPDATE release_event_routing_handler_retry_selection_items
		SET pending_wake_at=clock_timestamp(),pending_wake_trigger='slot_release' WHERE selection_id=$1`, capacitySelection.SelectionID)
	mustOutputAssertion(t, err)
	if ready, age := readWakeHealth(); ready != 0 || age != 0 {
		t.Fatalf("a scheduled wait with a stale wake counted as ready: count %v age %v", ready, age)
	}
	// Persist an app wakeup, then fill the freed slot before a new worker claims it.
	var wakeSubscription string
	wakeHolder := appSlotHolders[5]
	mustOutputAssertion(t, pool.QueryRow(ctx, "SELECT subscription_id FROM event_delivery_slots WHERE invocation_id=$1 AND live", wakeHolder).Scan(&wakeSubscription))
	mustOutputAssertion(t, store.CancelInvocation(ctx, wakeHolder))
	ready, firstReadyAge := readWakeHealth()
	if ready != 1 || firstReadyAge <= 0 {
		t.Fatalf("expected one ready wake while the worker is paused: count %v age %v", ready, firstReadyAge)
	}
	time.Sleep(20 * time.Millisecond)
	if ready, age := readWakeHealth(); ready != 1 || age <= firstReadyAge {
		t.Fatalf("expected the unclaimed wake's age to rise: count %v age %v, first age %v", ready, age, firstReadyAge)
	}
	fixtureInvocations = append(fixtureInvocations, seedReleaseHandlerCapacitySlots(t, ctx, pool, account, consumer.AppID, wakeSubscription, 1)...)
	if beforeClaim := readCapacityItem(capacitySelection.SelectionID); beforeClaim.LastAttemptTrigger != "scheduled_check" ||
		beforeClaim.LastAttemptAt == nil || !beforeClaim.LastAttemptAt.Equal(*waiting.LastAttemptAt) {
		t.Fatalf("the wakeup changed the last attempt before a worker claimed it: %+v", beforeClaim)
	}
	blockedMetrics := wire.NewOpsMetrics("apid")
	blockedWorker := state.NewPgStore(pool).WithHandlerRetryCapacityObserver(blockedMetrics.ObserveEventHandlerRetryCapacityAttempt)
	restartedWorked, err := blockedWorker.ProcessNextReleaseEventRoutingHandlerRetrySelectionItem(ctx, attemptAt)
	mustOutputAssertion(t, err)
	if !restartedWorked {
		t.Fatal("the restarted worker did not claim the slot wakeup")
	}
	wokenWait := readCapacityItem(capacitySelection.SelectionID)
	assertAttemptTrigger(t, wokenWait, "slot_release")
	if wokenWait.State != "waiting" || wokenWait.CapacityWaitScope != "app" || !wokenWait.LastAttemptAt.After(*waiting.LastAttemptAt) {
		t.Fatalf("expected a new slot-triggered attempt that still waits on app capacity: %+v", wokenWait)
	}
	if ready, age := readWakeHealth(); ready != 0 || age != 0 {
		t.Fatalf("ready wake health did not clear after the resumed attempt: count %v age %v", ready, age)
	}
	if attempts, wakes, _, outcomes := readHandlerRetryCapacityMetrics(t, blockedMetrics, "slot_release"); attempts != 1 || wakes != 1 ||
		outcomes["capacity_blocked"] != 1 || outcomes["queued"] != 0 {
		t.Fatalf("expected one capacity-blocked slot-triggered attempt, got %v attempts, %d samples, and outcomes %v", attempts, wakes, outcomes)
	}
	_, err = store.SetEventSubscriptionCapacity(ctx, account, consumer.AppID, consumer.ID, int(current.LiveDeliveries))
	mustOutputAssertion(t, err)
	// Make the app wait due again while the consumer cap is also full.
	_, err = pool.Exec(ctx, "UPDATE release_event_routing_handler_retry_selection_items SET followup_due_at=$2 WHERE selection_id=$1",
		capacitySelection.SelectionID, attemptAt)
	mustOutputAssertion(t, err)
	measuredCheck()
	if attempts, wakes, _, outcomes := readHandlerRetryCapacityMetrics(t, recheckMetrics, "scheduled_check"); attempts != 1 || wakes != 0 ||
		outcomes["capacity_blocked"] != 1 {
		t.Fatalf("expected one capacity-blocked scheduled attempt and no wake samples, got %v attempts, %d samples, and outcomes %v", attempts, wakes, outcomes)
	}
	if count := readScheduledRetriesWithPendingSlotRelease(t, recheckMetrics); count != 0 {
		t.Fatalf("scheduled retry without a matching wake incremented the counter: %v", count)
	}
	assertCapacityWaitKey(capacitySelection.SelectionID, consumer.AppID, consumer.ID)
	scheduledWait := readCapacityItem(capacitySelection.SelectionID)
	assertAttemptTrigger(t, scheduledWait, "scheduled_check")
	if !scheduledWait.CapacityWaitStartedAt.Equal(*waiting.CapacityWaitStartedAt) || !scheduledWait.LastAttemptAt.After(*wokenWait.LastAttemptAt) {
		t.Fatalf("expected a newer scheduled attempt with the original wait start: before %v, after %+v", waiting.CapacityWaitStartedAt, scheduledWait)
	}
	laterSelection := confirmProtectedPositions(9)
	checkNext(attemptAt)
	laterWait := readCapacityItem(laterSelection.SelectionID)
	if laterWait.State != "waiting" || laterWait.NextAttemptAt == nil || !laterWait.NextAttemptAt.Equal(next) {
		t.Fatalf("second follow-up did not wait for consumer capacity: %+v", laterWait)
	}
	assertCapacityWaitKey(laterSelection.SelectionID, consumer.AppID, consumer.ID)
	_, err = store.SetEventSubscriptionCapacity(ctx, account, consumer.AppID, consumer.ID, current.MaxPendingDeliveries)
	mustOutputAssertion(t, err)
	unrelated := seedReleaseHandlerCapacitySlots(t, ctx, pool, account, app, uuid.NewString(), 1)[0]
	fixtureInvocations = append(fixtureInvocations, unrelated)
	mustOutputAssertion(t, store.CancelInvocation(ctx, unrelated))
	for _, id := range []string{capacitySelection.SelectionID, laterSelection.SelectionID} {
		if item := readCapacityItem(id); item.NextAttemptAt == nil || !item.NextAttemptAt.Equal(next) {
			t.Fatalf("release in another app advanced a follow-up: %+v", item)
		}
	}

	wakes, stopListening, err := db.Subscribe(ctx, pool, []string{db.NotifyReleaseEventRoutingHandlerRetryReady})
	mustOutputAssertion(t, err)
	defer stopListening()
	mustOutputAssertion(t, store.CancelInvocation(ctx, holder))
	select {
	case wake := <-wakes:
		if wake.Channel != db.NotifyReleaseEventRoutingHandlerRetryReady {
			t.Fatalf("unexpected capacity notification: %+v", wake)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("slot release did not notify the retry worker")
	}
	readyAt := time.Now().UTC()
	oldest := readCapacityItem(capacitySelection.SelectionID)
	if oldest.NextAttemptAt == nil || oldest.NextAttemptAt.After(readyAt) || !readyAt.Before(next) {
		t.Fatalf("slot release did not advance the oldest follow-up before its scheduled retry: %+v", oldest)
	}
	if pending := readCapacityItem(laterSelection.SelectionID); pending.NextAttemptAt == nil || !pending.NextAttemptAt.Equal(next) {
		t.Fatalf("one slot release advanced the second follow-up too: %+v", pending)
	}

	startClaims := make(chan struct{})
	competitors := make(chan capacityAttempt, 2)
	for range cap(competitors) {
		go func() {
			<-startClaims
			worked, err := state.NewPgStore(pool).ProcessNextReleaseEventRoutingHandlerRetrySelectionItem(ctx, readyAt)
			competitors <- capacityAttempt{worked, err}
		}()
	}
	close(startClaims)
	claims := 0
	for range cap(competitors) {
		result := <-competitors
		mustOutputAssertion(t, result.err)
		if result.worked {
			claims++
		}
	}
	if claims != 1 {
		t.Fatalf("competing workers claimed %d retries for one slot release", claims)
	}
	queuedFollowup := readCapacityItem(capacitySelection.SelectionID)
	if queuedFollowup.State != "queued" || queuedFollowup.WaitReason != "" || queuedFollowup.NextAttemptAt != nil ||
		queuedFollowup.ReceiptProtectionUntil != nil || queuedFollowup.CapacityWaitScope != "" || queuedFollowup.CapacityWaitStartedAt != nil {
		t.Fatalf("queued follow-up still shows pending details: %+v", queuedFollowup)
	}
	assertAttemptTrigger(t, queuedFollowup, "slot_release")
	fixtureInvocations = append(fixtureInvocations, queuedFollowup.ReplayInvocationID)
	otherConsumerWake := confirmProtectedPositions(10)
	checkNext(attemptAt)
	assertCapacityWaitKey(otherConsumerWake.SelectionID, consumer.AppID, "")
	select {
	case wake := <-wakes:
		if wake.Channel != db.NotifyReleaseEventRoutingHandlerRetryReady {
			t.Fatalf("unexpected capacity notification: %+v", wake)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("app wait registration did not notify the retry worker")
	}

	workerCtx, stopWorker := context.WithCancel(ctx)
	stopped := make(chan struct{})
	attempts := make(chan capacityAttempt, 4)
	restartedStore := state.NewPgStore(pool)
	go func() {
		defer close(stopped)
		releaserouting.RunHandlerRetrySelections(workerCtx, handlerRetryWorkerFunc(func(ctx context.Context, now time.Time, priority state.HandlerRetrySelectionPriority, rotation *state.HandlerRetryWakeRotation) (bool, error) {
			worked, err := restartedStore.ProcessNextReleaseEventRoutingHandlerRetrySelectionWithPriority(ctx, now, priority, rotation)
			select {
			case attempts <- capacityAttempt{worked, err}:
			case <-ctx.Done():
			}
			return worked, err
		}), wakes, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()
	defer func() { stopWorker(); <-stopped }()
	expectWorker := func(wantWork bool) {
		t.Helper()
		select {
		case result := <-attempts:
			mustOutputAssertion(t, result.err)
			if result.worked != wantWork {
				t.Fatalf("worker processed a retry = %t, want %t", result.worked, wantWork)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("retry worker did not resume before the scheduled poll")
		}
	}
	expectWorker(false)
	mustOutputAssertion(t, store.CancelInvocation(ctx, appSlotHolders[0]))
	expectWorker(true)
	expectWorker(false)
	queuedFromOtherConsumer := readCapacityItem(otherConsumerWake.SelectionID)
	if queuedFromOtherConsumer.State != "queued" || queuedFromOtherConsumer.ReplayInvocationID == "" {
		t.Fatalf("a slot from another consumer in the app did not wake the app-capacity follow-up: %+v", queuedFromOtherConsumer)
	}
	fixtureInvocations = append(fixtureInvocations, queuedFromOtherConsumer.ReplayInvocationID)
	if waitingConsumer := readCapacityItem(laterSelection.SelectionID); waitingConsumer.NextAttemptAt == nil || !waitingConsumer.NextAttemptAt.Equal(next) {
		t.Fatalf("a different consumer's slot also advanced the consumer wait: %+v", waitingConsumer)
	}

	removed, err := store.DeleteInvocationsByIDs(ctx, []string{queuedFollowup.ReplayInvocationID})
	mustOutputAssertion(t, err)
	if removed != 1 {
		t.Fatal("the first retry's live delivery slot was not released")
	}
	expectWorker(true)
	stopWorker()
	<-stopped
	queuedLater := readCapacityItem(laterSelection.SelectionID)
	if queuedLater.State != "queued" || queuedLater.ReplayInvocationID == "" {
		t.Fatalf("the running worker did not queue the second follow-up when capacity returned: %+v", queuedLater)
	}
	fixtureInvocations = append(fixtureInvocations, queuedLater.ReplayInvocationID)

	// Leave a slot open in the subscriber app and fill the account from other apps.
	mustOutputAssertion(t, store.CancelInvocation(ctx, appSlotHolders[1]))
	newCapacityApp := func(owner string) string {
		t.Helper()
		created, err := store.CreateApp(ctx, state.App{AccountID: owner, Slug: "capacity-fixture-" + uuid.NewString()})
		mustOutputAssertion(t, err)
		return created.ID
	}
	var liveInAccount int
	mustOutputAssertion(t, pool.QueryRow(ctx, "SELECT count(*) FROM event_delivery_slots WHERE account_id=$1 AND live", account).Scan(&liveInAccount))
	var accountSlotHolders []string
	defer func() {
		_, err := store.DeleteInvocationsByIDs(ctx, accountSlotHolders)
		mustOutputAssertion(t, err)
	}()
	for remaining := limits.PerAccount - liveInAccount; remaining > 0; {
		holderAppID := newCapacityApp(account)
		inApp := min(remaining, limits.PerApp)
		for left := inApp; left > 0; {
			n := min(left, limits.PerConsumer)
			accountSlotHolders = append(accountSlotHolders, seedReleaseHandlerCapacitySlots(t, ctx, pool, account, holderAppID, uuid.NewString(), n)...)
			left -= n
		}
		remaining -= inApp
	}
	if len(accountSlotHolders) == 0 {
		t.Fatal("expected to fill the account with deliveries in other apps")
	}

	foreignAccount, err := store.CreateAccount(ctx, "capacity-fixture-"+uuid.NewString()+"@example.test", api.PlanFree)
	mustOutputAssertion(t, err)
	foreignAppID := newCapacityApp(foreignAccount.ID)
	_, err = pool.Exec(ctx, `INSERT INTO event_delivery_capacity(account_id,consumer_limit,app_limit,account_limit)
		VALUES ($1,$2,$3,$4)`, foreignAccount.ID, limits.PerConsumer, limits.PerApp, limits.PerAccount)
	mustOutputAssertion(t, err)
	foreignHolder := seedReleaseHandlerCapacitySlots(t, ctx, pool, foreignAccount.ID, foreignAppID, uuid.NewString(), 1)[0]
	fixtureInvocations = append(fixtureInvocations, foreignHolder)

	t.Run("release_before_account_wait_commit", func(t *testing.T) {
		var accountLive, appLive, consumerLive int
		mustOutputAssertion(t, pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE app_id=$2),
			count(*) FILTER (WHERE app_id=$2 AND subscription_id=$3)
			FROM event_delivery_slots WHERE account_id=$1 AND live`, account, consumer.AppID, consumer.ID).
			Scan(&accountLive, &appLive, &consumerLive))
		if accountLive != limits.PerAccount || appLive >= limits.PerApp || consumerLive >= limits.PerConsumer {
			t.Fatalf("expected only account capacity to be full, got %d account, %d app, %d consumer deliveries", accountLive, appLive, consumerLive)
		}
		crossAppHolder := accountSlotHolders[len(accountSlotHolders)-1]
		var holderApp, holderSubscription string
		mustOutputAssertion(t, pool.QueryRow(ctx, `SELECT app_id,subscription_id FROM event_delivery_slots
			WHERE invocation_id=$1 AND account_id=$2 AND live`, crossAppHolder, account).Scan(&holderApp, &holderSubscription))
		if holderApp == consumer.AppID {
			t.Fatal("expected the released slot to belong to a different app")
		}

		// Save an older wait using a source slot in the other account.
		foreignWait := confirmProtectedPositions(29)
		foreignPollAt := time.Now().UTC().Truncate(time.Microsecond).Add(time.Minute)
		var snapshot string
		mustOutputAssertion(t, pool.QueryRow(ctx, "SELECT pg_current_snapshot()::text").Scan(&snapshot))
		mustOutputAssertion(t, sqlc.New().FinishReleaseEventRoutingHandlerRetrySelectionItem(ctx, pool, sqlc.FinishReleaseEventRoutingHandlerRetrySelectionItemParams{
			SelectionID: pgtype.UUID{Bytes: uuid.MustParse(foreignWait.SelectionID), Valid: true},
			Position:    int32(foreignWait.Items[0].Position - 1), State: "waiting", Reason: "delivery_capacity",
			NextAttemptAt:        pgtype.Timestamptz{Time: foreignPollAt, Valid: true},
			CapacityWaitSourceID: pgtype.UUID{Bytes: uuid.MustParse(foreignHolder), Valid: true},
			CapacityWaitScope:    "account", ClaimSnapshot: snapshot, Channel: db.NotifyReleaseEventRoutingHandlerRetryReady,
		}))

		selection := confirmProtectedPositions(27, 28)
		replayID := assertWaitReleaseHandoff(t, selection, "account", crossAppHolder)
		foreignItem := readCapacityItem(foreignWait.SelectionID)
		if foreignItem.State != "waiting" || foreignItem.NextAttemptAt == nil || !foreignItem.NextAttemptAt.Equal(foreignPollAt) {
			t.Fatalf("the release advanced an account wait in another account: %+v", foreignItem)
		}
		_, _, err := store.CancelReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch, foreignWait.SelectionID, authorization)
		mustOutputAssertion(t, err)

		// Restore the original live counts for the remaining capacity scenarios.
		mustOutputAssertion(t, store.CancelInvocation(ctx, replayID))
		accountSlotHolders = append(accountSlotHolders, seedReleaseHandlerCapacitySlots(t, ctx, pool, account, holderApp, holderSubscription, 1)...)
	})

	accountAttemptAt := time.Now().UTC().Truncate(time.Microsecond).Add(time.Minute)
	accountPollAt := accountAttemptAt.Add(api.PostReleaseWatchCheckIntervalSeconds * time.Second)
	accountWait := confirmProtectedPositions(11)
	checkNext(accountAttemptAt)
	assertCapacityWaitKey(accountWait.SelectionID, "", "")
	consumerLoad, err := store.GetEventSubscriptionDeliveryControl(ctx, account, consumer.AppID, consumer.ID)
	mustOutputAssertion(t, err)
	_, err = store.SetEventSubscriptionCapacity(ctx, account, consumer.AppID, consumer.ID, int(consumerLoad.LiveDeliveries))
	mustOutputAssertion(t, err)
	consumerWait := confirmProtectedPositions(12)
	checkNext(accountAttemptAt)
	assertCapacityWaitKey(consumerWait.SelectionID, consumer.AppID, consumer.ID)
	_, err = store.SetEventSubscriptionCapacity(ctx, account, consumer.AppID, consumer.ID, current.MaxPendingDeliveries)
	mustOutputAssertion(t, err)
	crossAppWait := confirmProtectedPositions(13)
	checkNext(accountAttemptAt)
	assertCapacityWaitKey(crossAppWait.SelectionID, "", "")

	mustOutputAssertion(t, store.CancelInvocation(ctx, foreignHolder))
	assertStillScheduled := func(selectionID string) {
		t.Helper()
		item := readCapacityItem(selectionID)
		if item.State != "waiting" || item.NextAttemptAt == nil || !item.NextAttemptAt.Equal(accountPollAt) {
			t.Fatalf("unexpected attempt before the scheduled capacity check: %+v", item)
		}
	}
	assertStillScheduled(accountWait.SelectionID)
	assertStillScheduled(consumerWait.SelectionID)
	assertStillScheduled(crossAppWait.SelectionID)

	releaseAndQueue := func(invocationID, selectionID string) {
		t.Helper()
		mustOutputAssertion(t, store.CancelInvocation(ctx, invocationID))
		select {
		case wake := <-wakes:
			if wake.Channel != db.NotifyReleaseEventRoutingHandlerRetryReady {
				t.Fatalf("unexpected capacity notification: %+v", wake)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("account slot release did not notify the retry worker")
		}
		readyAt := time.Now().UTC()
		if !readyAt.Before(accountPollAt) {
			t.Fatal("account waiter woke after the scheduled check")
		}
		checkNext(readyAt)
		item := readCapacityItem(selectionID)
		if item.State != "queued" || item.ReplayInvocationID == "" {
			t.Fatalf("expected the account-capacity follow-up to queue after the release: %+v", item)
		}
		fixtureInvocations = append(fixtureInvocations, item.ReplayInvocationID)
	}
	releaseAndQueue(queuedFromOtherConsumer.ReplayInvocationID, accountWait.SelectionID)
	assertStillScheduled(consumerWait.SelectionID)
	assertStillScheduled(crossAppWait.SelectionID)
	releaseAndQueue(accountSlotHolders[0], crossAppWait.SelectionID)
	assertStillScheduled(consumerWait.SelectionID)
	cancelledWait, _, err := store.CancelReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch, consumerWait.SelectionID, authorization)
	mustOutputAssertion(t, err)
	if item := cancelledWait.Items[0]; !item.CancelledByOperator || item.CapacityWaitScope != "" || item.CapacityWaitStartedAt != nil {
		t.Fatalf("cancelled follow-up still shows capacity wait details: %+v", item)
	}

	// Leave two shared slots available while the consumer is at its own limit.
	for _, id := range appSlotHolders[2:4] {
		mustOutputAssertion(t, store.CancelInvocation(ctx, id))
	}
	increaseLoad, err := store.GetEventSubscriptionDeliveryControl(ctx, account, consumer.AppID, consumer.ID)
	mustOutputAssertion(t, err)
	beforeLimit := int(increaseLoad.LiveDeliveries)
	_, err = store.SetEventSubscriptionCapacity(ctx, account, consumer.AppID, consumer.ID, beforeLimit)
	mustOutputAssertion(t, err)

	t.Run("consumer_increase_before_wait_commit", func(t *testing.T) {
		registered := confirmProtectedPositions(30)
		checkNext(time.Now().UTC().Add(time.Minute))
		assertCapacityWaitKey(registered.SelectionID, consumer.AppID, consumer.ID)
		late := confirmProtectedPositions(31, 32)

		waitTx, err := pool.Begin(ctx)
		mustOutputAssertion(t, err)
		defer func() { _ = waitTx.Rollback(ctx) }()
		pollAt := time.Now().UTC().Truncate(time.Microsecond).Add(time.Minute)
		saveCapacityWaits(t, waitTx, late, "consumer", pollAt)

		// A fresh listener connection isolates this handoff from notifications
		// buffered on pooled sessions used by the preceding cases.
		listenPool, err := pgxpool.NewWithConfig(ctx, pool.Config())
		mustOutputAssertion(t, err)
		defer listenPool.Close()
		ready, unsubscribe, err := db.Subscribe(ctx, listenPool, []string{db.NotifyReleaseEventRoutingHandlerRetryReady})
		mustOutputAssertion(t, err)
		defer unsubscribe()
		newLimit := beforeLimit + 2
		command := api.EventSubscriptionCapacityRequest{
			CommandID: uuid.NewString(), MaxPendingDeliveries: &newLimit,
			Expected: &api.EventSubscriptionCapacityGuard{MaxPendingDeliveries: &beforeLimit, PlanMaxPendingDeliveries: &limits.PerConsumer},
		}
		raised, err := store.SetEventSubscriptionCapacityGuarded(ctx, account, consumer.AppID, consumer.ID, command)
		mustOutputAssertion(t, err)
		if raised.CapacityCommandReceipt == nil || raised.EffectiveMaxPendingDeliveries != newLimit {
			t.Fatalf("expected the saved two-slot increase: %+v", raised)
		}
		select {
		case wake := <-ready:
			if wake.Channel != db.NotifyReleaseEventRoutingHandlerRetryReady {
				t.Fatalf("unexpected capacity notification: %+v", wake)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("the capacity increase did not notify the retry worker")
		}
		repeated, err := store.SetEventSubscriptionCapacityGuarded(ctx, account, consumer.AppID, consumer.ID, command)
		mustOutputAssertion(t, err)
		if receipt := repeated.CapacityCommandReceipt; receipt == nil || receipt.CommandID != command.CommandID ||
			!receipt.RecordedAt.Equal(raised.CapacityCommandReceipt.RecordedAt) {
			t.Fatalf("the repeated capacity command did not return the original receipt: %+v", repeated)
		}
		var pendingWakeups int
		mustOutputAssertion(t, pool.QueryRow(ctx, `SELECT count(*) FROM release_event_routing_handler_retry_consumer_increase_wakes
			WHERE account_id=$1 AND app_id=$2 AND subscription_id=$3 AND expires_at>clock_timestamp()`,
			account, consumer.AppID, consumer.ID).Scan(&pendingWakeups))
		if pendingWakeups != 1 {
			t.Fatalf("expected one unused wakeup after the repeated command, got %d", pendingWakeups)
		}

		expectAttempt, stopWorker := startCapacityWorker(t, ready, state.NewPgStore(pool))
		defer stopWorker()
		expectAttempt(true)
		expectAttempt(false)
		queued := readCapacityItem(registered.SelectionID)
		if queued.State != "queued" || queued.ReplayInvocationID == "" {
			t.Fatalf("the registered wait did not queue before the late waits committed: %+v", queued)
		}
		assertAttemptTrigger(t, queued, "consumer_limit_increase")

		mustOutputAssertion(t, waitTx.Commit(ctx))
		expectAttempt(true)
		expectAttempt(true)
		expectAttempt(false)
		stopWorker()
		saved, err := store.ReadReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch, late.SelectionID)
		mustOutputAssertion(t, err)
		first, second := saved.Items[0], saved.Items[1]
		if first.State != "queued" || first.ReplayInvocationID == "" || !time.Now().Before(pollAt) {
			t.Fatalf("the oldest late wait did not queue early: %+v", first)
		}
		assertAttemptTrigger(t, first, "consumer_limit_increase")
		if second.State != "waiting" || second.NextAttemptAt == nil || !second.NextAttemptAt.Equal(pollAt) {
			t.Fatalf("the two-slot increase advanced a third retry: %+v", second)
		}
		_, _, err = store.CancelReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch, late.SelectionID, authorization)
		mustOutputAssertion(t, err)
		fixtureInvocations = append(fixtureInvocations, queued.ReplayInvocationID, first.ReplayInvocationID)
		mustOutputAssertion(t, store.CancelInvocation(ctx, queued.ReplayInvocationID))
		mustOutputAssertion(t, store.CancelInvocation(ctx, first.ReplayInvocationID))
		_, err = store.SetEventSubscriptionCapacity(ctx, account, consumer.AppID, consumer.ID, beforeLimit)
		mustOutputAssertion(t, err)
	})

	increaseAttemptAt := time.Now().UTC().Truncate(time.Microsecond).Add(time.Minute)
	increasePollAt := increaseAttemptAt.Add(api.PostReleaseWatchCheckIntervalSeconds * time.Second)
	var increaseWaits []string
	for _, position := range []int{14, 15, 16} {
		selection := confirmProtectedPositions(position)
		checkNext(increaseAttemptAt)
		assertCapacityWaitKey(selection.SelectionID, consumer.AppID, consumer.ID)
		increaseWaits = append(increaseWaits, selection.SelectionID)
	}

	raisedLimit := beforeLimit + 3
	capCommand := api.EventSubscriptionCapacityRequest{
		CommandID: uuid.NewString(), MaxPendingDeliveries: &raisedLimit,
		Expected: &api.EventSubscriptionCapacityGuard{MaxPendingDeliveries: &beforeLimit, PlanMaxPendingDeliveries: &limits.PerConsumer},
	}
	raised, err := store.SetEventSubscriptionCapacityGuarded(ctx, account, consumer.AppID, consumer.ID, capCommand)
	mustOutputAssertion(t, err)
	if raised.EffectiveMaxPendingDeliveries != raisedLimit || raised.CapacityCommandReceipt == nil {
		t.Fatalf("expected the higher consumer limit and saved command receipt: %+v", raised)
	}
	select {
	case wake := <-wakes:
		if wake.Channel != db.NotifyReleaseEventRoutingHandlerRetryReady {
			t.Fatalf("unexpected capacity notification: %+v", wake)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("the capacity increase did not notify the retry worker")
	}
	advanceAt := time.Now().UTC()
	if !advanceAt.Before(increasePollAt) {
		t.Fatal("the capacity increase woke the worker after the scheduled check")
	}
	for _, id := range increaseWaits[:2] {
		item := readCapacityItem(id)
		if item.State != "waiting" || item.NextAttemptAt == nil || item.NextAttemptAt.After(advanceAt) {
			t.Fatalf("expected the oldest waiter to be ready after the increase: %+v", item)
		}
	}
	assertIncreaseWaitScheduled := func() {
		t.Helper()
		item := readCapacityItem(increaseWaits[2])
		if item.State != "waiting" || item.NextAttemptAt == nil || !item.NextAttemptAt.Equal(increasePollAt) {
			t.Fatalf("the increase advanced more waiters than the shared headroom: %+v", item)
		}
	}
	assertIncreaseWaitScheduled()
	replayedCapacity, err := store.SetEventSubscriptionCapacityGuarded(ctx, account, consumer.AppID, consumer.ID, capCommand)
	mustOutputAssertion(t, err)
	if receipt := replayedCapacity.CapacityCommandReceipt; receipt == nil || receipt.CommandID != capCommand.CommandID ||
		!receipt.RecordedAt.Equal(raised.CapacityCommandReceipt.RecordedAt) {
		t.Fatalf("the repeated command did not return the original receipt: %+v", replayedCapacity)
	}
	assertIncreaseWaitScheduled()
	for range 2 {
		checkNext(advanceAt)
	}
	for _, id := range increaseWaits[:2] {
		item := readCapacityItem(id)
		if item.State != "queued" || item.ReplayInvocationID == "" {
			t.Fatalf("expected the consumer retry to queue before its scheduled check: %+v", item)
		}
		fixtureInvocations = append(fixtureInvocations, item.ReplayInvocationID)
	}
	assertIncreaseWaitScheduled()
	_, _, err = store.CancelReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch, increaseWaits[2], authorization)
	mustOutputAssertion(t, err)
	_, err = store.SetEventSubscriptionCapacity(ctx, account, consumer.AppID, consumer.ID, current.MaxPendingDeliveries)
	mustOutputAssertion(t, err)

	mustOutputAssertion(t, store.CancelInvocation(ctx, appSlotHolders[4]))
	upgradedLimits := api.MustLimitsFor(api.PlanHobby).EventDeliveries
	t.Run("plan_upgrade_before_wait_commit", func(t *testing.T) {
		capacityApp := newCapacityApp(account)
		openConsumer, _, err := store.UpsertEventSubscription(ctx, account, capacityApp, "capacity.plan.open", "capacity.fixture", nil)
		mustOutputAssertion(t, err)
		fixedConsumer, _, err := store.UpsertEventSubscription(ctx, account, capacityApp, "capacity.plan.fixed", "capacity.fixture", nil)
		mustOutputAssertion(t, err)
		_, err = store.SetEventSubscriptionCapacity(ctx, account, capacityApp, fixedConsumer.ID, 1)
		mustOutputAssertion(t, err)
		holders := seedReleaseHandlerCapacitySlots(t, ctx, pool, account, capacityApp, fixedConsumer.ID, 1)
		defer func() {
			_, err := store.DeleteInvocationsByIDs(ctx, holders)
			mustOutputAssertion(t, err)
		}()
		// Use a sibling app's capacity keys on two retained source slots.
		// The invocation evidence still identifies the reviewed release.
		_, err = pool.Exec(ctx, `UPDATE event_delivery_slots SET app_id=$2,subscription_id=$3 WHERE invocation_id=$1`,
			sourceSelection.Items[33].ReplayInvocationID, capacityApp, openConsumer.ID)
		mustOutputAssertion(t, err)
		_, err = pool.Exec(ctx, `UPDATE event_delivery_slots SET app_id=$2,subscription_id=$3 WHERE invocation_id=$1`,
			sourceSelection.Items[35].ReplayInvocationID, capacityApp, fixedConsumer.ID)
		mustOutputAssertion(t, err)

		var live int
		mustOutputAssertion(t, pool.QueryRow(ctx, "SELECT count(*) FROM event_delivery_slots WHERE account_id=$1 AND live", account).Scan(&live))
		remaining := upgradedLimits.PerAccount - live - 2
		if remaining <= 0 {
			t.Fatalf("expected room to fill the account up to the two-slot upgrade boundary, already at %d", live)
		}
		for remaining > 0 {
			holderApp := newCapacityApp(account)
			inApp := min(remaining, upgradedLimits.PerApp)
			for left := inApp; left > 0; {
				n := min(left, upgradedLimits.PerConsumer)
				holders = append(holders, seedReleaseHandlerCapacitySlots(t, ctx, pool, account, holderApp, uuid.NewString(), n)...)
				left -= n
			}
			remaining -= inApp
		}

		registered := confirmProtectedPositions(33)
		checkNext(time.Now().UTC().Add(time.Minute))
		assertCapacityWaitKey(registered.SelectionID, "", "")
		fixed := confirmProtectedPositions(36)
		late := confirmProtectedPositions(34, 35)
		waitTx, err := pool.Begin(ctx)
		mustOutputAssertion(t, err)
		defer func() { _ = waitTx.Rollback(ctx) }()
		pollAt := time.Now().UTC().Truncate(time.Microsecond).Add(time.Minute)
		saveCapacityWaits(t, waitTx, fixed, "consumer", pollAt)
		saveCapacityWaits(t, waitTx, late, "account", pollAt)

		listenPool, err := pgxpool.NewWithConfig(ctx, pool.Config())
		mustOutputAssertion(t, err)
		defer listenPool.Close()
		ready, unsubscribe, err := db.Subscribe(ctx, listenPool, []string{db.NotifyReleaseEventRoutingHandlerRetryReady})
		mustOutputAssertion(t, err)
		defer unsubscribe()
		mustOutputAssertion(t, store.UpdateAccountPlan(ctx, account, api.PlanHobby))
		select {
		case wake := <-ready:
			if wake.Channel != db.NotifyReleaseEventRoutingHandlerRetryReady {
				t.Fatalf("unexpected plan upgrade notification: %+v", wake)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("the plan upgrade did not notify the retry worker")
		}
		mustOutputAssertion(t, store.UpdateAccountPlan(ctx, account, api.PlanHobby))
		var savedAccountSlots, savedAppSlots, savedConsumerSlots int
		mustOutputAssertion(t, pool.QueryRow(ctx, `SELECT account_slots,(app_slots->>$2::text)::integer,
			(consumer_slots->$2::text->>$3::text)::integer FROM release_event_routing_handler_retry_plan_wakes WHERE account_id=$1`,
			account, capacityApp, openConsumer.ID).Scan(&savedAccountSlots, &savedAppSlots, &savedConsumerSlots))
		if savedAccountSlots != 1 {
			t.Fatalf("expected one unused account slot after the repeated upgrade, got %d", savedAccountSlots)
		}

		expectAttempt, stopWorker := startCapacityWorker(t, ready, state.NewPgStore(pool))
		defer stopWorker()
		expectAttempt(true)
		expectAttempt(false)
		first := readCapacityItem(registered.SelectionID)
		if first.State != "queued" || first.ReplayInvocationID == "" {
			t.Fatalf("the registered wait did not queue before the late waits committed: %+v", first)
		}
		assertAttemptTrigger(t, first, "account_plan_upgrade")
		mustOutputAssertion(t, waitTx.Commit(ctx))
		expectAttempt(true)
		expectAttempt(true)
		expectAttempt(false)
		stopWorker()

		saved, err := store.ReadReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch, late.SelectionID)
		mustOutputAssertion(t, err)
		second, third := saved.Items[0], saved.Items[1]
		if second.State != "queued" || second.ReplayInvocationID == "" || !time.Now().Before(pollAt) {
			t.Fatalf("the late waiter in the sibling app did not queue early: %+v", second)
		}
		assertAttemptTrigger(t, second, "account_plan_upgrade")
		var accountedApp string
		mustOutputAssertion(t, pool.QueryRow(ctx, "SELECT app_id FROM event_delivery_slots WHERE invocation_id=$1 AND live", second.ReplayInvocationID).Scan(&accountedApp))
		if accountedApp != capacityApp {
			t.Fatalf("the late replay used app capacity from %s, want %s", accountedApp, capacityApp)
		}
		for _, item := range []api.ReleaseEventRoutingHandlerRetrySelectionItem{third, readCapacityItem(fixed.SelectionID)} {
			if item.State != "waiting" || item.NextAttemptAt == nil || !item.NextAttemptAt.Equal(pollAt) {
				t.Fatalf("the upgrade advanced a retry beyond its account or consumer allowance: %+v", item)
			}
		}
		var debitedAccountSlots, debitedAppSlots, debitedConsumerSlots int
		mustOutputAssertion(t, pool.QueryRow(ctx, `SELECT account_slots,(app_slots->>$2::text)::integer,
			(consumer_slots->$2::text->>$3::text)::integer FROM release_event_routing_handler_retry_plan_wakes WHERE account_id=$1`,
			account, capacityApp, openConsumer.ID).Scan(&debitedAccountSlots, &debitedAppSlots, &debitedConsumerSlots))
		if debitedAccountSlots != 0 || debitedAppSlots != savedAppSlots-1 || debitedConsumerSlots != savedConsumerSlots-1 {
			t.Fatalf("expected the late wake to debit all three allowances, got %d account, %d app, %d consumer", debitedAccountSlots, debitedAppSlots, debitedConsumerSlots)
		}
		for _, id := range []string{fixed.SelectionID, late.SelectionID} {
			_, _, err := store.CancelReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch, id, authorization)
			mustOutputAssertion(t, err)
		}
		fixtureInvocations = append(fixtureInvocations, first.ReplayInvocationID, second.ReplayInvocationID)
		mustOutputAssertion(t, store.CancelInvocation(ctx, first.ReplayInvocationID))
		mustOutputAssertion(t, store.CancelInvocation(ctx, second.ReplayInvocationID))
		mustOutputAssertion(t, store.UpdateAccountPlan(ctx, account, api.PlanFree))
	})

	// Retain a sibling app backlog large enough to fill its upgraded app limit.
	fullAppID := newCapacityApp(account)
	fullAppSource := seedReleaseHandlerCapacitySlots(t, ctx, pool, account, fullAppID, uuid.NewString(), 1)[0]
	mustOutputAssertion(t, store.CancelInvocation(ctx, fullAppSource))
	fullAppSlots := []string{fullAppSource}
	defer func() {
		_, err := store.DeleteInvocationsByIDs(ctx, fullAppSlots)
		mustOutputAssertion(t, err)
	}()
	for remaining := upgradedLimits.PerApp; remaining > 0; {
		n := min(remaining, upgradedLimits.PerConsumer)
		fullAppSlots = append(fullAppSlots, seedReleaseHandlerCapacitySlots(t, ctx, pool, account, fullAppID, uuid.NewString(), n)...)
		remaining -= n
	}
	upgradeAttemptAt := time.Now().UTC().Truncate(time.Microsecond).Add(time.Minute)
	upgradePollAt := upgradeAttemptAt.Add(api.PostReleaseWatchCheckIntervalSeconds * time.Second)
	fullAppWait := confirmProtectedPositions(19)
	checkNext(upgradeAttemptAt)
	assertCapacityWaitKey(fullAppWait.SelectionID, "", "")
	// Give the oldest waiting item a recorded source slot in the saturated app.
	_, err = pool.Exec(ctx, `UPDATE release_event_routing_handler_retry_selection_items i
		SET invocation_id=v.id,invocation_created_at=v.created_at,replay_generation=v.replay_generation
		FROM invocations v WHERE i.selection_id=$1 AND v.id=$2`, fullAppWait.SelectionID, fullAppSource)
	mustOutputAssertion(t, err)

	upgradeLoad, err := store.GetEventSubscriptionDeliveryControl(ctx, account, consumer.AppID, consumer.ID)
	mustOutputAssertion(t, err)
	_, err = store.SetEventSubscriptionCapacity(ctx, account, consumer.AppID, consumer.ID, int(upgradeLoad.LiveDeliveries)+1)
	mustOutputAssertion(t, err)
	firstUpgradeWait := confirmProtectedPositions(17)
	checkNext(upgradeAttemptAt)
	assertCapacityWaitKey(firstUpgradeWait.SelectionID, "", "")
	secondUpgradeWait := confirmProtectedPositions(18)
	checkNext(upgradeAttemptAt)
	assertCapacityWaitKey(secondUpgradeWait.SelectionID, "", "")

	mustOutputAssertion(t, store.UpdateAccountPlan(ctx, account, api.PlanHobby))
	select {
	case wake := <-wakes:
		if wake.Channel != db.NotifyReleaseEventRoutingHandlerRetryReady {
			t.Fatalf("unexpected capacity notification: %+v", wake)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("the plan upgrade did not notify the retry worker")
	}
	upgradeWakeAt := time.Now().UTC()
	if !upgradeWakeAt.Before(upgradePollAt) {
		t.Fatal("the plan upgrade woke the worker after its scheduled check")
	}
	checkNext(upgradeWakeAt)
	queuedAfterUpgrade := readCapacityItem(firstUpgradeWait.SelectionID)
	if queuedAfterUpgrade.State != "queued" || queuedAfterUpgrade.ReplayInvocationID == "" {
		t.Fatalf("the oldest eligible account waiter did not queue after the upgrade: %+v", queuedAfterUpgrade)
	}
	fixtureInvocations = append(fixtureInvocations, queuedAfterUpgrade.ReplayInvocationID)
	for _, id := range []string{fullAppWait.SelectionID, secondUpgradeWait.SelectionID} {
		item := readCapacityItem(id)
		if item.State != "waiting" || item.NextAttemptAt == nil || !item.NextAttemptAt.Equal(upgradePollAt) {
			t.Fatalf("the plan upgrade exceeded app or consumer headroom: %+v", item)
		}
		_, _, err := store.CancelReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch, id, authorization)
		mustOutputAssertion(t, err)
	}
	_, err = store.SetEventSubscriptionCapacity(ctx, account, consumer.AppID, consumer.ID, current.MaxPendingDeliveries)
	mustOutputAssertion(t, err)

	// Let the account have spare capacity while the app and consumers fill up.
	_, err = store.DeleteInvocationsByIDs(ctx, fullAppSlots)
	mustOutputAssertion(t, err)
	fullAppSlots = nil
	_, err = store.DeleteInvocationsByIDs(ctx, accountSlotHolders)
	mustOutputAssertion(t, err)
	accountSlotHolders = nil
	mustOutputAssertion(t, store.UpdateAccountPlan(ctx, account, api.PlanFree))
	fixedConsumer, _, err := store.UpsertEventSubscription(ctx, account, consumer.AppID, "capacity.fixture.fixed", "capacity.fixture", nil)
	mustOutputAssertion(t, err)
	_, err = store.SetEventSubscriptionCapacity(ctx, account, consumer.AppID, fixedConsumer.ID, 1)
	mustOutputAssertion(t, err)
	fixedSlots := seedReleaseHandlerCapacitySlots(t, ctx, pool, account, consumer.AppID, fixedConsumer.ID, 2)
	fixtureInvocations = append(fixtureInvocations, fixedSlots...)
	mustOutputAssertion(t, store.CancelInvocation(ctx, fixedSlots[0]))

	scopedAttemptAt := time.Now().UTC().Truncate(time.Microsecond).Add(time.Minute)
	scopedPollAt := scopedAttemptAt.Add(api.PostReleaseWatchCheckIntervalSeconds * time.Second)
	appUpgradeWait := confirmProtectedPositions(20)
	checkNext(scopedAttemptAt)
	assertCapacityWaitKey(appUpgradeWait.SelectionID, consumer.AppID, "")
	planConsumerLoad, err := store.GetEventSubscriptionDeliveryControl(ctx, account, consumer.AppID, consumer.ID)
	mustOutputAssertion(t, err)
	if remaining := limits.PerConsumer - int(planConsumerLoad.LiveDeliveries); remaining > 0 {
		fixtureInvocations = append(fixtureInvocations, seedReleaseHandlerCapacitySlots(t, ctx, pool, account, consumer.AppID, consumer.ID, remaining)...)
	}
	var pendingInAccount int
	mustOutputAssertion(t, pool.QueryRow(ctx, "SELECT count(*) FROM event_delivery_slots WHERE account_id=$1 AND live", account).Scan(&pendingInAccount))
	if pendingInAccount >= limits.PerAccount {
		t.Fatal("the app and consumer plan waits require spare account capacity")
	}
	fixedUpgradeWait := confirmProtectedPositions(22)
	checkNext(scopedAttemptAt)
	assertCapacityWaitKey(fixedUpgradeWait.SelectionID, consumer.AppID, consumer.ID)
	// Use a recorded wait with a source slot on the consumer with the fixed cap.
	_, err = pool.Exec(ctx, `UPDATE release_event_routing_handler_retry_selection_items i
		SET invocation_id=v.id,invocation_created_at=v.created_at,replay_generation=v.replay_generation,
			capacity_wait_subscription_id=$3
		FROM invocations v WHERE i.selection_id=$1 AND v.id=$2`, fixedUpgradeWait.SelectionID, fixedSlots[0], fixedConsumer.ID)
	mustOutputAssertion(t, err)
	assertCapacityWaitKey(fixedUpgradeWait.SelectionID, consumer.AppID, fixedConsumer.ID)
	consumerUpgradeWait := confirmProtectedPositions(21)
	checkNext(scopedAttemptAt)
	assertCapacityWaitKey(consumerUpgradeWait.SelectionID, consumer.AppID, consumer.ID)

	mustOutputAssertion(t, store.UpdateAccountPlan(ctx, account, api.PlanHobby))
	select {
	case wake := <-wakes:
		if wake.Channel != db.NotifyReleaseEventRoutingHandlerRetryReady {
			t.Fatalf("unexpected capacity notification: %+v", wake)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("the plan upgrade did not notify the app and consumer waiters")
	}
	scopedWakeAt := time.Now().UTC()
	if !scopedWakeAt.Before(scopedPollAt) {
		t.Fatal("the app and consumer waiters woke after the scheduled check")
	}
	for range 2 {
		checkNext(scopedWakeAt)
	}
	for _, id := range []string{appUpgradeWait.SelectionID, consumerUpgradeWait.SelectionID} {
		item := readCapacityItem(id)
		if item.State != "queued" || item.ReplayInvocationID == "" {
			t.Fatalf("the plan upgrade did not queue an eligible app or consumer waiter: %+v", item)
		}
		fixtureInvocations = append(fixtureInvocations, item.ReplayInvocationID)
	}
	if fixedItem := readCapacityItem(fixedUpgradeWait.SelectionID); fixedItem.State != "waiting" || fixedItem.NextAttemptAt == nil || !fixedItem.NextAttemptAt.Equal(scopedPollAt) {
		t.Fatalf("the plan upgrade advanced a waiter whose saved consumer cap was full: %+v", fixedItem)
	}
	_, _, err = store.CancelReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch, fixedUpgradeWait.SelectionID, authorization)
	mustOutputAssertion(t, err)

	t.Run("release_before_consumer_wait_commit", func(t *testing.T) {
		control, err := store.GetEventSubscriptionDeliveryControl(ctx, account, consumer.AppID, consumer.ID)
		mustOutputAssertion(t, err)
		_, err = store.SetEventSubscriptionCapacity(ctx, account, consumer.AppID, consumer.ID, int(control.LiveDeliveries))
		mustOutputAssertion(t, err)
		selection := confirmProtectedPositions(23, 24)
		assertWaitReleaseHandoff(t, selection, "consumer", readCapacityItem(appUpgradeWait.SelectionID).ReplayInvocationID)
		_, err = store.SetEventSubscriptionCapacity(ctx, account, consumer.AppID, consumer.ID, control.MaxPendingDeliveries)
		mustOutputAssertion(t, err)
	})

	mustOutputAssertion(t, store.UpdateAccountPlan(ctx, account, api.PlanPro))

	t.Run("durable_wake_sources_progress_under_slot_release_load", func(t *testing.T) {
		control, err := store.GetEventSubscriptionDeliveryControl(ctx, account, consumer.AppID, consumer.ID)
		mustOutputAssertion(t, err)
		consumerLimit := int(control.LiveDeliveries) + 3
		_, err = store.SetEventSubscriptionCapacity(ctx, account, consumer.AppID, consumer.ID, consumerLimit)
		mustOutputAssertion(t, err)
		defer func() {
			_, err := store.SetEventSubscriptionCapacity(ctx, account, consumer.AppID, consumer.ID, control.MaxPendingDeliveries)
			mustOutputAssertion(t, err)
		}()
		planApp := newCapacityApp(account)
		planConsumer, _, err := store.UpsertEventSubscription(ctx, account, planApp, "capacity.rotation.plan", "capacity.fixture", nil)
		mustOutputAssertion(t, err)
		_, err = store.SetEventSubscriptionCapacity(ctx, account, planApp, planConsumer.ID, 1)
		mustOutputAssertion(t, err)
		// Use the retained source slots to put the plan waits in a sibling app.
		for _, position := range []int{54, 55} {
			_, err := pool.Exec(ctx, `UPDATE event_delivery_slots SET app_id=$2,subscription_id=$3 WHERE invocation_id=$1`,
				sourceSelection.Items[position-1].ReplayInvocationID, planApp, planConsumer.ID)
			mustOutputAssertion(t, err)
		}

		pollAt := time.Now().UTC().Truncate(time.Microsecond).Add(api.PostReleaseWatchCheckIntervalSeconds * time.Second)
		slots := confirmProtectedPositions(48, 49, 50, 51)
		saveCapacityWaits(t, pool, slots, "app", pollAt)
		increase := confirmProtectedPositions(52, 53)
		saveCapacityWaits(t, pool, increase, "consumer", pollAt)
		upgrade := confirmProtectedPositions(54, 55)
		saveCapacityWaits(t, pool, upgrade, "app", pollAt)

		// Seed the durable inputs after the wait snapshots. Producer handoffs
		// are exercised separately above. The sibling subscription keeps slot
		// releases from matching the wait for a consumer-limit increase.
		var siblingSubscription string
		mustOutputAssertion(t, pool.QueryRow(ctx, "SELECT subscription_id FROM event_delivery_slots WHERE invocation_id=$1", appSlotHolders[0]).Scan(&siblingSubscription))
		_, err = pool.Exec(ctx, `INSERT INTO release_event_routing_handler_retry_consumer_wakes
			(account_id,app_id,subscription_id,release_xid,released_at,expires_at)
			SELECT $1,$2,$3,pg_current_xact_id(),statement_timestamp(),statement_timestamp()+interval '1 minute'
			FROM generate_series(1,4)`, account, consumer.AppID, siblingSubscription)
		mustOutputAssertion(t, err)
		_, err = pool.Exec(ctx, `INSERT INTO release_event_routing_handler_retry_consumer_increase_wakes
			(account_id,app_id,subscription_id,increase_xid,increased_at,expires_at)
			VALUES ($1,$2,$3,pg_current_xact_id(),statement_timestamp(),statement_timestamp()+interval '1 minute')`,
			account, consumer.AppID, consumer.ID)
		mustOutputAssertion(t, err)
		planLimits := api.MustLimitsFor(api.PlanPro).EventDeliveries
		_, err = pool.Exec(ctx, `INSERT INTO release_event_routing_handler_retry_plan_wakes
			(account_id,plan,upgrade_xid,upgraded_at,expires_at,account_limit,app_limit,consumer_limit,account_slots,app_slots,consumer_slots)
			VALUES ($1,$2,pg_current_xact_id(),statement_timestamp(),statement_timestamp()+interval '1 minute',
				$3,$4,$5,1,jsonb_build_object($6::text,1),jsonb_build_object($6::text,jsonb_build_object($7::text,1)))`,
			account, api.PlanPro, planLimits.PerAccount, planLimits.PerApp, planLimits.PerConsumer, planApp, planConsumer.ID)
		mustOutputAssertion(t, err)

		worker := state.NewPgStore(pool)
		health := prometheus.NewRegistry()
		health.MustRegister(releaserouting.NewHandlerRetrySlotReleaseWakeHealthCollector(worker, nil))
		health.MustRegister(releaserouting.NewHandlerRetryCapacityChangeWakeHealthCollectors(worker, nil)...)
		assertWakeHealth := func(want [3]float64) {
			t.Helper()
			families, err := health.Gather()
			mustOutputAssertion(t, err)
			if len(families) != 6 {
				t.Fatalf("expected count and age for all three sources, got %d metric families", len(families))
			}
			values := make(map[string]float64, len(families))
			for _, family := range families {
				values[family.GetName()] = family.Metric[0].GetGauge().GetValue()
			}
			for n, trigger := range [...]string{"slot_release", "consumer_limit_increase", "account_plan_upgrade"} {
				count, countFound := values["apid_event_handler_retry_"+trigger+"_wakes_awaiting_reconciliation"]
				age, ageFound := values["apid_event_handler_retry_oldest_"+trigger+"_wake_awaiting_reconciliation_seconds"]
				if !countFound || !ageFound || count != want[n] || (count > 0 && age <= 0) || (count == 0 && age != 0) {
					t.Fatalf("%s wake health count=%v age=%v, want count=%v: %v", trigger, count, age, want[n], values)
				}
			}
		}
		assertWakeHealth([3]float64{4, 1, 1})

		// The plan wake still has saved allowances, but no live account headroom.
		_, err = pool.Exec(ctx, `UPDATE release_event_routing_handler_retry_plan_wakes w
			SET account_limit=(SELECT count(*) FROM event_delivery_slots s WHERE s.account_id=w.account_id AND s.live)
			WHERE w.account_id=$1`, account)
		mustOutputAssertion(t, err)
		assertWakeHealth([3]float64{4, 1, 0})
		_, err = pool.Exec(ctx, `UPDATE release_event_routing_handler_retry_plan_wakes SET account_limit=$2 WHERE account_id=$1`, account, planLimits.PerAccount)
		mustOutputAssertion(t, err)

		locked, err := pool.Begin(ctx)
		mustOutputAssertion(t, err)
		defer func() { _ = locked.Rollback(ctx) }()
		_, err = locked.Exec(ctx, `SELECT id FROM release_event_routing_handler_retry_consumer_increase_wakes
			WHERE account_id=$1 AND app_id=$2 AND subscription_id=$3 FOR UPDATE`, account, consumer.AppID, consumer.ID)
		mustOutputAssertion(t, err)
		_, err = locked.Exec(ctx, `SELECT account_id FROM release_event_routing_handler_retry_plan_wakes WHERE account_id=$1 FOR UPDATE`, account)
		mustOutputAssertion(t, err)
		claimCtx, cancelClaim := context.WithTimeout(ctx, time.Second)
		defer cancelClaim()
		q := sqlc.New()
		_, err = q.ReconcileReleaseEventRoutingHandlerRetryConsumerIncreaseWake(claimCtx, pool)
		mustOutputAssertion(t, err)
		_, err = q.ReconcileReleaseEventRoutingHandlerRetryPlanWake(claimCtx, pool)
		mustOutputAssertion(t, err)
		assertWakeHealth([3]float64{4, 1, 1})
		mustOutputAssertion(t, locked.Rollback(ctx))

		workerCtx, stop := context.WithTimeout(ctx, 4*time.Second)
		defer stop()
		turns := 0
		releaserouting.RunHandlerRetrySelections(workerCtx, handlerRetryWorkerFunc(func(ctx context.Context, now time.Time, priority state.HandlerRetrySelectionPriority, rotation *state.HandlerRetryWakeRotation) (bool, error) {
			worked, err := worker.ProcessNextReleaseEventRoutingHandlerRetrySelectionWithPriority(ctx, now, priority, rotation)
			mustOutputAssertion(t, err)
			turns++
			if !worked {
				t.Fatalf("the worker went idle on turn %d with wakeups available", turns)
			}
			switch turns {
			case 1:
				assertWakeHealth([3]float64{3, 1, 1})
			case 3:
				assertWakeHealth([3]float64{3, 0, 1})
			case 4:
				assertWakeHealth([3]float64{3, 0, 0})
			}
			if turns == 8 {
				stop()
			}
			return worked, err
		}), nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
		if turns != 8 {
			t.Fatalf("the worker finished %d turns, want 8", turns)
		}

		assertWakeHealth([3]float64{2, 0, 0})
		for _, expected := range []struct {
			selectionID string
			trigger     string
			queued      int
		}{
			{slots.SelectionID, "slot_release", 2},
			{increase.SelectionID, "consumer_limit_increase", 1},
			{upgrade.SelectionID, "account_plan_upgrade", 1},
		} {
			saved, err := store.ReadReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch, expected.selectionID)
			mustOutputAssertion(t, err)
			for i, item := range saved.Items {
				if i >= expected.queued {
					if item.State != "waiting" || item.NextAttemptAt == nil || !item.NextAttemptAt.Equal(pollAt) {
						t.Fatalf("%s advanced more retries than expected: %+v", expected.trigger, item)
					}
					continue
				}
				if item.State != "queued" || item.ReplayInvocationID == "" || item.LastAttemptAt == nil || !item.LastAttemptAt.Before(pollAt) {
					t.Fatalf("%s did not queue its retry before fallback: %+v", expected.trigger, item)
				}
				assertAttemptTrigger(t, item, expected.trigger)
				fixtureInvocations = append(fixtureInvocations, item.ReplayInvocationID)
			}
			_, _, err = store.CancelReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch, expected.selectionID, authorization)
			mustOutputAssertion(t, err)
		}
		consumerLoad, err := store.GetEventSubscriptionDeliveryControl(ctx, account, consumer.AppID, consumer.ID)
		mustOutputAssertion(t, err)
		planLoad, err := store.GetEventSubscriptionDeliveryControl(ctx, account, planApp, planConsumer.ID)
		mustOutputAssertion(t, err)
		if consumerLoad.LiveDeliveries != int64(consumerLimit) || planLoad.LiveDeliveries != 1 {
			t.Fatalf("expected both consumers at their allowed capacity, got %d and %d", consumerLoad.LiveDeliveries, planLoad.LiveDeliveries)
		}
		var accountRoom, appRoom, consumerRoom int
		mustOutputAssertion(t, pool.QueryRow(ctx, `SELECT account_slots,(app_slots->>$2::text)::integer,
			(consumer_slots->$2::text->>$3::text)::integer FROM release_event_routing_handler_retry_plan_wakes WHERE account_id=$1`,
			account, planApp, planConsumer.ID).Scan(&accountRoom, &appRoom, &consumerRoom))
		if accountRoom != 0 || appRoom != 0 || consumerRoom != 0 {
			t.Fatalf("expected one plan retry to debit all three allowances, got %d, %d, %d", accountRoom, appRoom, consumerRoom)
		}
	})

	t.Run("slot_release_rotation_reaches_another_account_under_load", func(t *testing.T) {
		control, err := store.GetEventSubscriptionDeliveryControl(ctx, account, consumer.AppID, consumer.ID)
		mustOutputAssertion(t, err)
		const busyWaitCount = 18
		_, err = store.SetEventSubscriptionCapacity(ctx, account, consumer.AppID, consumer.ID, int(control.LiveDeliveries)+busyWaitCount)
		mustOutputAssertion(t, err)
		defer func() {
			_, err := store.SetEventSubscriptionCapacity(ctx, account, consumer.AppID, consumer.ID, control.MaxPendingDeliveries)
			mustOutputAssertion(t, err)
		}()
		quietConsumer, _, err := store.UpsertEventSubscription(ctx, foreignAccount.ID, foreignAppID, "capacity.rotation.account", "capacity.fixture", nil)
		mustOutputAssertion(t, err)
		// The retained source slots select the quiet account's capacity scope for these replays.
		for _, position := range []int{74, 75} {
			_, err := pool.Exec(ctx, `UPDATE event_delivery_slots SET account_id=$2,app_id=$3,subscription_id=$4 WHERE invocation_id=$1`,
				sourceSelection.Items[position-1].ReplayInvocationID, foreignAccount.ID, foreignAppID, quietConsumer.ID)
			mustOutputAssertion(t, err)
		}
		busyPositions := make([]int, busyWaitCount)
		for i := range busyPositions {
			busyPositions[i] = 56 + i
		}
		pollAt := time.Now().UTC().Truncate(time.Microsecond).Add(api.PostReleaseWatchCheckIntervalSeconds * time.Second)
		busy := confirmProtectedPositions(busyPositions...)
		saveCapacityWaits(t, pool, busy, "consumer", pollAt)
		quiet := confirmProtectedPositions(74, 75)
		saveCapacityWaits(t, pool, quiet, "consumer", pollAt)

		// Seed durable wakes after both accounts' wait snapshots. The busy
		// backlog has more releases than the workers have turns in the test.
		_, err = pool.Exec(ctx, `INSERT INTO release_event_routing_handler_retry_consumer_wakes
			(account_id,app_id,subscription_id,release_xid,released_at,expires_at)
			SELECT $1,$2,$3,pg_current_xact_id(),statement_timestamp(),statement_timestamp()+interval '1 minute'
			FROM generate_series(1,$4::integer)`, account, consumer.AppID, consumer.ID, busyWaitCount)
		mustOutputAssertion(t, err)
		var quietWakeID int64
		mustOutputAssertion(t, pool.QueryRow(ctx, `INSERT INTO release_event_routing_handler_retry_consumer_wakes
			(account_id,app_id,subscription_id,release_xid,released_at,expires_at)
			VALUES ($1,$2,$3,pg_current_xact_id(),statement_timestamp(),statement_timestamp()+interval '1 minute') RETURNING id`,
			foreignAccount.ID, foreignAppID, quietConsumer.ID).Scan(&quietWakeID))

		health, err := resumed.ReadReleaseEventRoutingHandlerRetrySlotReleaseWakeHealth(ctx)
		mustOutputAssertion(t, err)
		if health.WakesAwaitingReconciliation != busyWaitCount+1 {
			t.Fatalf("expected every seeded release to have an eligible wait, got %+v", health)
		}
		metrics := wire.NewOpsMetrics("apid")
		runCompetingCapacityWorkers(t, metrics, 8)

		quietResult, err := store.ReadReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch, quiet.SelectionID)
		mustOutputAssertion(t, err)
		first, second := quietResult.Items[0], quietResult.Items[1]
		if first.State != "queued" || first.ReplayInvocationID == "" || first.LastAttemptAt == nil || !first.LastAttemptAt.Before(pollAt) {
			t.Fatalf("the quiet account's oldest retry missed its wake: %+v", first)
		}
		assertAttemptTrigger(t, first, "slot_release")
		if second.State != "waiting" || second.NextAttemptAt == nil || !second.NextAttemptAt.Equal(pollAt) {
			t.Fatalf("the quiet account's single release advanced a second retry: %+v", second)
		}
		var chargedAccount string
		mustOutputAssertion(t, pool.QueryRow(ctx, `SELECT account_id::text FROM event_delivery_slots WHERE invocation_id=$1 AND live`,
			first.ReplayInvocationID).Scan(&chargedAccount))
		if chargedAccount != foreignAccount.ID {
			t.Fatalf("the queued retry used capacity from %s, want %s", chargedAccount, foreignAccount.ID)
		}
		var wakeRemains bool
		mustOutputAssertion(t, pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM release_event_routing_handler_retry_consumer_wakes WHERE id=$1)`, quietWakeID).Scan(&wakeRemains))
		if wakeRemains {
			t.Fatal("the consumed release is still pending")
		}
		fixtureInvocations = append(fixtureInvocations, first.ReplayInvocationID)

		busyResult, err := store.ReadReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch, busy.SelectionID)
		mustOutputAssertion(t, err)
		var busyQueued int
		for _, item := range busyResult.Items {
			if item.State == "queued" {
				assertAttemptTrigger(t, item, "slot_release")
				busyQueued++
				fixtureInvocations = append(fixtureInvocations, item.ReplayInvocationID)
			}
		}
		health, err = resumed.ReadReleaseEventRoutingHandlerRetrySlotReleaseWakeHealth(ctx)
		mustOutputAssertion(t, err)
		if busyResult.Items[0].State != "queued" || busyQueued < 2 || health.WakesAwaitingReconciliation == 0 {
			t.Fatalf("expected the older backlog to keep draining, queued %d with %d wakes remaining", busyQueued, health.WakesAwaitingReconciliation)
		}
		if count := readScheduledRetriesWithPendingSlotRelease(t, metrics); count != 0 {
			t.Fatalf("eligible work reached scheduled fallback during the rotation: %v", count)
		}
		for _, selectionID := range []string{busy.SelectionID, quiet.SelectionID} {
			_, _, err := store.CancelReleaseEventRoutingHandlerRetrySelection(ctx, account, app, deployment, incident, followupBatch, selectionID, authorization)
			mustOutputAssertion(t, err)
		}
	})

	twoFailures := readTwoFailures()
	recovered, remaining := twoFailures.Items[0].Recovery, twoFailures.Items[1].Recovery
	if twoFailures.Counts == nil || twoFailures.Counts.Failed != 2 || recovered == nil || recovered.Status != "recovered" ||
		recovered.FollowupSelectionID != followup.SelectionID || recovered.FollowupReplayInvocationID != followupReplay.ID ||
		recovered.FollowupResultsURL != api.ReleaseEventRoutingHandlerRetrySelectionURL(deployment, incident, followupBatch, followup.SelectionID) ||
		remaining == nil || remaining.Status != "needs_attention" || twoFailures.Items[1].Position != 4 {
		t.Fatalf("recovery after pruning did not distinguish the exact failures: %+v", twoFailures)
	}
	attentionPage := incidentHandlerHistory(api.ReleaseEventRoutingHandlerRetryFilterNeedsAttention, "")
	foundRemaining := false
	for _, summary := range attentionPage.Selections {
		if summary.SelectionID == recoveredOnlyID {
			t.Fatalf("a fully recovered selection still needs attention: %+v", summary)
		}
		if summary.SelectionID == twoFailuresID {
			foundRemaining = summary.NeedsAttentionCount == 1 && summary.Counts != nil && summary.Counts.Failed == 2
		}
	}
	if !foundRemaining {
		t.Fatalf("the incident view did not surface the one remaining failure: %+v", attentionPage)
	}
	failedPage := incidentHandlerHistory(api.ReleaseEventRoutingHandlerRetryFilterFailed, "")
	for _, summary := range failedPage.Selections {
		if summary.SelectionID == recoveredOnlyID && summary.NeedsAttentionCount == 0 && summary.Counts != nil && summary.Counts.Failed == 1 {
			return
		}
	}
	t.Fatalf("the original failure disappeared from historical results: %+v", failedPage)
}

type handlerRetryWorkerFunc func(context.Context, time.Time, state.HandlerRetrySelectionPriority, *state.HandlerRetryWakeRotation) (bool, error)

func readScheduledRetriesWithPendingSlotRelease(t *testing.T, metrics *wire.OpsMetrics) float64 {
	t.Helper()
	families, err := metrics.Registry().Gather()
	mustOutputAssertion(t, err)
	for _, family := range families {
		if family.GetName() == "apid_event_handler_retry_scheduled_with_pending_slot_release_total" {
			return family.Metric[0].GetCounter().GetValue()
		}
	}
	t.Fatal("scheduled retries with a pending slot release counter is missing")
	return 0
}

func readHandlerRetryCapacityMetrics(t *testing.T, metrics *wire.OpsMetrics, trigger string) (attempts float64, wakes uint64, sum float64, outcomes map[string]float64) {
	t.Helper()
	families, err := metrics.Registry().Gather()
	mustOutputAssertion(t, err)
	outcomes = make(map[string]float64)
	for _, family := range families {
		switch family.GetName() {
		case "apid_event_handler_retry_capacity_attempts_total":
			for _, metric := range family.Metric {
				for _, label := range metric.Label {
					if label.GetName() == "trigger" && label.GetValue() == trigger {
						attempts = metric.GetCounter().GetValue()
					}
				}
			}
		case "apid_event_handler_retry_capacity_outcomes_total":
			for _, metric := range family.Metric {
				var metricTrigger, outcome string
				for _, label := range metric.Label {
					switch label.GetName() {
					case "trigger":
						metricTrigger = label.GetValue()
					case "outcome":
						outcome = label.GetValue()
					}
				}
				if metricTrigger == trigger {
					outcomes[outcome] = metric.GetCounter().GetValue()
				}
			}
		case "apid_event_handler_retry_wake_to_claim_seconds":
			for _, metric := range family.Metric {
				wakes += metric.GetHistogram().GetSampleCount()
				sum += metric.GetHistogram().GetSampleSum()
			}
		}
	}
	return attempts, wakes, sum, outcomes
}

func (run handlerRetryWorkerFunc) ProcessNextReleaseEventRoutingHandlerRetrySelectionWithPriority(ctx context.Context, now time.Time, priority state.HandlerRetrySelectionPriority, rotation *state.HandlerRetryWakeRotation) (bool, error) {
	return run(ctx, now, priority, rotation)
}

func seedReleaseHandlerCapacitySlots(t *testing.T, ctx context.Context, pool *pgxpool.Pool, account, app, subscription string, count int) []string {
	t.Helper()
	var ids []string
	mustOutputAssertion(t, pool.QueryRow(ctx, `
		WITH pending AS (
			INSERT INTO invocations(account_id,app_id,source,due_at)
			SELECT $1::uuid,$2::uuid,'esm',clock_timestamp()+interval '1 hour' FROM generate_series(1,$3::integer)
			RETURNING id
		)
		SELECT array_agg(id::text ORDER BY id) FROM pending`, account, app, count).Scan(&ids))
	_, err := pool.Exec(ctx, `INSERT INTO event_delivery_slots(invocation_id,account_id,app_id,subscription_id)
		SELECT id,$1::uuid,$2::uuid,$3::text FROM unnest($4::uuid[]) id`, account, app, subscription, ids)
	mustOutputAssertion(t, err)
	return ids
}

func occupyRoutingRetryBackfillSlot(t *testing.T, pool *pgxpool.Pool, jobID string) string {
	t.Helper()
	var blocker string
	mustOutputAssertion(t, pool.QueryRow(t.Context(), `INSERT INTO event_replay_jobs
		(account_id,app_id,subscription_id,subscription_revision,recipient,from_at,until_at,cutoff_at,cursor_at)
		SELECT account_id,app_id,subscription_id,subscription_revision,recipient,from_at,until_at,cutoff_at,cursor_at
		FROM event_replay_jobs WHERE id=$1 RETURNING id::text`, jobID).Scan(&blocker))
	return blocker
}

func assertDeferredRoutingRetryRunsOnce(t *testing.T, pool *pgxpool.Pool, now time.Time) {
	t.Helper()
	type result struct {
		worked bool
		err    error
	}
	ctx := t.Context()
	// A claimed retry is skipped, not waited on: while one worker holds the
	// only due retry, another worker's claim finds nothing at once.
	q := sqlc.New()
	holder, err := pool.Begin(ctx)
	mustOutputAssertion(t, err)
	claimParams := sqlc.NextReleaseEventRoutingDeferredRetryParams{
		NowAt: pgtype.Timestamptz{Time: now, Valid: true}, ClaimWindow: api.RoutingRetryClaimWindow,
	}
	_, err = q.NextReleaseEventRoutingDeferredRetry(ctx, holder, claimParams)
	mustOutputAssertion(t, err)
	other, err := pool.Begin(ctx)
	mustOutputAssertion(t, err)
	claimCtx, cancelClaim := context.WithTimeout(ctx, 2*time.Second)
	_, err = q.NextReleaseEventRoutingDeferredRetry(claimCtx, other, claimParams)
	cancelClaim()
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("second claim while the retry is held = %v, want no due retry", err)
	}
	mustOutputAssertion(t, other.Rollback(ctx))
	mustOutputAssertion(t, holder.Rollback(ctx))

	start := make(chan struct{})
	results := make(chan result, 2)
	for range 2 {
		go func() {
			<-start
			worked, err := state.NewPgStore(pool).ProcessNextReleaseEventRoutingDeferredRetry(ctx, now)
			results <- result{worked, err}
		}()
	}
	close(start)
	var count int
	for range 2 {
		out := <-results
		mustOutputAssertion(t, out.err)
		if out.worked {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("workers processed %d deferred retries, want one", count)
	}
}

func assertConcurrentRoutingRecoveryRetry(t *testing.T, request api.ReleaseEventRoutingRecoveryRetryRequest,
	retry func(api.ReleaseEventRoutingRecoveryRetryRequest) (api.EventReplayBackfillRetryResponse, error),
) {
	t.Helper()
	type result struct {
		response api.EventReplayBackfillRetryResponse
		err      error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	for range 2 {
		go func() {
			<-start
			response, err := retry(request)
			results <- result{response, err}
		}()
	}
	close(start)
	var queued, stale int
	for range 2 {
		got := <-results
		switch {
		case got.err == nil && got.response.Job.ID == request.JobID && got.response.RetriedCount == 1:
			queued++
		case errors.Is(got.err, state.ErrEventReplayGenerationChanged):
			stale++
		default:
			t.Fatalf("unexpected concurrent retry result: %+v, %v", got.response, got.err)
		}
	}
	if queued != 1 || stale != 1 {
		t.Fatalf("concurrent routing retry queued %d and refused %d, want one each", queued, stale)
	}
}

func completeRoutingImpactDeliveries(t *testing.T, store *state.PgStore) {
	t.Helper()
	finishRoutingImpactDeliveries(t, store, "", "")
}

func finishRoutingImpactDeliveries(t *testing.T, store *state.PgStore, failedSubscriber, pendingEvent string) string {
	t.Helper()
	ctx := t.Context()
	var pending string
	for {
		receipt, err := store.ClaimDuePublishedEventForRecipientAdoption(ctx, time.Now())
		if errors.Is(err, state.ErrNotFound) {
			break
		}
		mustOutputAssertion(t, err)
		mustOutputAssertion(t, store.InitializePublishedEventRecipients(ctx, receipt, time.Now()))
	}
	for {
		work, err := store.ClaimDuePublishedEventRecipient(ctx, time.Now())
		if errors.Is(err, state.ErrNotFound) {
			return pending
		}
		mustOutputAssertion(t, err)
		if work.Recipient.ID == failedSubscriber {
			now := time.Now().UTC()
			mustOutputAssertion(t, store.FinishPublishedEventRecipient(ctx, work, state.PublishedEventRecipientProgress{
				State: state.PublishedEventRecipientFailed, Attempts: work.TotalAttempts, UpdatedAt: now,
				RetryGeneration: work.Generation, Retryable: true, RetryStopReason: "max_attempts",
				FailureCode: state.EventFanoutFailureCodeInvocationEnqueueFailed,
			}, now))
			continue
		}
		result, err := store.AdmitPublishedEventRecipient(ctx, state.PublishedEventRoutingClaim{
			OutboxID: work.OutboxID, SubscriptionID: work.Recipient.ID, ClaimToken: work.ClaimToken, Generation: work.Generation,
		})
		mustOutputAssertion(t, err)
		if result.InvocationCreated {
			if pendingEvent != "" {
				var event eventcontract.Envelope
				mustOutputAssertion(t, json.Unmarshal(work.Payload, &event))
				if event.ID == pendingEvent {
					if pending != "" {
						t.Fatalf("more than one pending handler for %s", pendingEvent)
					}
					pending = result.DeliveryID
					continue
				}
			}
			inv, err := store.ClaimInvocation(ctx, result.DeliveryID, "routing-impact", 45)
			mustOutputAssertion(t, err)
			mustOutputAssertion(t, store.CompleteInvocationClaim(ctx, inv.ID, state.InvocationClaim{Attempt: inv.Attempts}, nil))
		}
	}
}

func assertReleaseEventRoutingImpact(t *testing.T, pool *pgxpool.Pool, store *state.PgStore, account string, publisher state.App, deployment state.Deployment, incident api.ReleaseEventRoutingIncident, incompleteHistoryID int64) {
	t.Helper()
	ctx := t.Context()
	report, err := store.ReadReleaseEventRoutingImpact(ctx, account, publisher.ID, deployment.ID, incident.ID)
	mustOutputAssertion(t, err)
	if report.Coverage != "complete" || report.ScannedFrom == nil || report.ScannedThrough == nil ||
		!report.WindowStart.Before(incident.OpenedAt) || !report.WindowEnd.Equal(*incident.ResolvedAt) ||
		report.ExaminedCount != 6 || report.MatchedCount != 6 || report.MissedSubscriberCount != 2 ||
		report.ExtraSubscriberCount != 4 || report.UnverifiedCount != 2 || len(report.Findings) != 8 {
		t.Fatalf("routing impact = %+v", report)
	}
	want := map[string]bool{
		api.ReleaseEventRoutingImpactExtra + "/delivered-during-drift":         true,
		api.ReleaseEventRoutingImpactExtra + "/missed-during-drift":            true,
		api.ReleaseEventRoutingImpactMissed + "/missed-during-drift":           true,
		api.ReleaseEventRoutingImpactUnverified + "/pending-during-drift":      true,
		api.ReleaseEventRoutingImpactExtra + "/failed-before-enqueue":          true,
		api.ReleaseEventRoutingImpactMissed + "/failed-before-enqueue":         true,
		api.ReleaseEventRoutingImpactExtra + "/unverified-before-enqueue":      true,
		api.ReleaseEventRoutingImpactUnverified + "/unverified-before-enqueue": true,
	}
	for _, finding := range report.Findings {
		key := finding.Kind + "/" + finding.Receipt.EventID
		if !want[key] || finding.Receipt.ReceiptURL != api.EventReceiptURL("ledger", finding.Receipt.EventID) {
			t.Fatalf("unexpected impact finding %+v", finding)
		}
		delete(want, key)
	}
	if _, err := store.ReadReleaseEventRoutingImpact(ctx, account, uuid.NewString(), deployment.ID, incident.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("cross-app impact read = %v", err)
	}
	_, err = pool.Exec(ctx, "UPDATE release_event_routing_incidents SET last_healthy_at=NULL WHERE id=$1", incident.ID)
	mustOutputAssertion(t, err)
	old, err := store.ReadReleaseEventRoutingImpact(ctx, account, publisher.ID, deployment.ID, incident.ID)
	mustOutputAssertion(t, err)
	if old.Coverage != "partial" || len(old.CoverageReasons) != 1 || old.CoverageReasons[0] != "incident_start_unverified" ||
		old.ExaminedCount >= report.ExaminedCount || old.ExtraSubscriberCount == 0 || !old.WindowStart.Equal(incident.OpenedAt) {
		t.Fatalf("legacy incident coverage = %+v", old)
	}
	checkRoutingReceiptRecheck(t, pool, store, account, publisher.ID, deployment.ID, incident.ID, incompleteHistoryID)
}

func checkRoutingReceiptRecheck(t *testing.T, pool *pgxpool.Pool, store *state.PgStore, account, app, deployment, incident string, incompleteHistoryID int64) {
	t.Helper()
	ctx := t.Context()
	var query api.ReleaseEventRoutingReceiptQuery
	query.EventSource, query.EventID = "ledger", "pending-during-drift"
	read := func(query api.ReleaseEventRoutingReceiptQuery) api.ReleaseEventRoutingReceiptEvidence {
		t.Helper()
		result, err := store.RecheckReleaseEventRoutingReceipt(ctx, account, app, deployment, incident, query)
		mustOutputAssertion(t, err)
		return result
	}
	before := read(query)
	if before.Status != api.ReleaseEventRoutingReceiptUnverified || before.Reason != api.ReleaseEventRoutingReasonRoutingPending || before.Recovery != nil {
		t.Fatalf("pending routing evidence = %+v", before)
	}
	query.ExpectedAcceptedAt = &before.Receipt.AcceptedAt
	replaced := before.Receipt.AcceptedAt.Add(time.Second)
	if _, err := store.RecheckReleaseEventRoutingReceipt(ctx, account, app, deployment, incident,
		api.ReleaseEventRoutingReceiptQuery{EventSource: query.EventSource, EventID: query.EventID, ExpectedAcceptedAt: &replaced}); !errors.Is(err, state.ErrRoutingIncidentReceiptReplaced) {
		t.Fatalf("mismatched receipt acceptance = %v", err)
	}
	for _, eventID := range []string{"unrelated-publisher", "after-restoration"} {
		if _, err := store.RecheckReleaseEventRoutingReceipt(ctx, account, app, deployment, incident,
			api.ReleaseEventRoutingReceiptQuery{EventSource: "ledger", EventID: eventID}); !errors.Is(err, state.ErrNotFound) {
			t.Fatalf("out-of-scope receipt %s = %v", eventID, err)
		}
	}
	deliveryID := finishRoutingImpactDeliveries(t, store, "", query.EventID)
	if deliveryID == "" {
		t.Fatal("pending receipt never queued its handler")
	}
	queued := read(query)
	if queued.Status != api.ReleaseEventRoutingReceiptUnverified || queued.Reason != api.ReleaseEventRoutingReasonHandlerPending || queued.Recovery != nil {
		t.Fatalf("pending handler evidence = %+v", queued)
	}
	hook, err := store.CreateAppWebhook(ctx, state.AppWebhook{
		AppID: app, AccountID: account, Enabled: true, TargetURL: "https://receipt-watch.example.test/",
		SecretSealed: []byte("test-sealed"), EventFilter: []string{api.ReleaseEventRoutingReceiptUpdatedWebhook},
	})
	mustOutputAssertion(t, err)
	request := api.ReleaseEventRoutingReceiptWatchRequest{
		EventSource: query.EventSource, EventID: query.EventID, ExpectedAcceptedAt: before.Receipt.AcceptedAt,
	}
	watch, err := store.StartReleaseEventRoutingReceiptWatch(ctx, account, app, deployment, incident, request)
	mustOutputAssertion(t, err)
	duplicate, err := store.StartReleaseEventRoutingReceiptWatch(ctx, account, app, deployment, incident, request)
	mustOutputAssertion(t, err)
	if watch.Status != api.ReleaseEventRoutingReceiptWatching || duplicate.ID != watch.ID {
		t.Fatalf("watch creation and retry returned %+v and %+v", watch, duplicate)
	}
	wrongAcceptance := request
	wrongAcceptance.ExpectedAcceptedAt = request.ExpectedAcceptedAt.Add(time.Nanosecond)
	if _, err := store.StartReleaseEventRoutingReceiptWatch(ctx, account, app, deployment, incident, wrongAcceptance); !errors.Is(err, state.ErrRoutingIncidentReceiptReplaced) {
		t.Fatalf("receipt watch with a mismatched acceptance = %v", err)
	}
	mustOutputAssertion(t, store.SampleReleaseEventRoutingReceiptWatch(ctx, watch.ID))
	var stillWatching bool
	mustOutputAssertion(t, pool.QueryRow(ctx, `SELECT status='watching' AND next_check_at>started_at
		FROM release_event_routing_receipt_watches WHERE id=$1`, watch.ID).Scan(&stillWatching))
	if !stillWatching {
		t.Fatal("sampling a pending handler did not defer the watch")
	}
	inv, err := store.ClaimInvocation(ctx, deliveryID, "receipt-recheck", 45)
	mustOutputAssertion(t, err)
	mustOutputAssertion(t, store.CompleteInvocationClaim(ctx, inv.ID, state.InvocationClaim{Attempt: inv.Attempts}, nil))
	complete := read(query)
	if complete.Status != api.ReleaseEventRoutingReceiptVerified || complete.Reason != "" || complete.Recovery != nil ||
		!complete.ObservedAt.After(queued.ObservedAt) || complete.Receipt.ReceiptURL != before.Receipt.ReceiptURL {
		t.Fatalf("completed handler evidence = %+v", complete)
	}
	assertReceiptWatchRestart(t, pool, store, account, app, deployment, watch, hook.ID)
	missing := read(api.ReleaseEventRoutingReceiptQuery{EventSource: "ledger", EventID: "unverified-before-enqueue"})
	if missing.Status != api.ReleaseEventRoutingReceiptUnverified || missing.Reason != api.ReleaseEventRoutingReasonHistoryMissing || missing.Recovery != nil {
		t.Fatalf("missing routing history evidence = %+v", missing)
	}
	assertEligibleReceiptWatchReview(t, pool, store, account, app, deployment, incident, missing.Receipt, incompleteHistoryID)
}

func assertReceiptWatchRestart(t *testing.T, pool *pgxpool.Pool, store *state.PgStore, account, app, deployment string, watch api.ReleaseEventRoutingReceiptWatch, hook string) {
	t.Helper()
	ctx := t.Context()
	_, err := pool.Exec(ctx, `UPDATE release_event_routing_receipt_watches SET next_check_at=clock_timestamp() WHERE id=$1`, watch.ID)
	mustOutputAssertion(t, err)
	workerCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{}, 2)
	for range 2 {
		go func() {
			releaserouting.RunReceiptWatches(workerCtx, store, slog.New(slog.NewTextHandler(io.Discard, nil)))
			done <- struct{}{}
		}()
	}
	var watches []api.ReleaseEventRoutingReceiptWatch
	deadline := time.After(8 * time.Second)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		watches, err = store.ListReleaseEventRoutingReceiptWatches(ctx, account, app, deployment, 10)
		mustOutputAssertion(t, err)
		if len(watches) == 1 && watches[0].Status == api.ReleaseEventRoutingReceiptVerified {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("restarted receipt watches = %+v", watches)
		case <-tick.C:
		}
	}
	cancel()
	for range 2 {
		select {
		case <-done:
		case <-deadline:
			t.Fatal("receipt watch worker did not stop")
		}
	}
	mustOutputAssertion(t, store.SampleReleaseEventRoutingReceiptWatch(ctx, watch.ID))
	if watches[0].ID != watch.ID || watches[0].FinishedAt == nil {
		t.Fatalf("finished watch = %+v", watches[0])
	}
	retried, err := store.StartReleaseEventRoutingReceiptWatch(ctx, account, app, deployment, watch.IncidentID, api.ReleaseEventRoutingReceiptWatchRequest{
		EventSource: watch.Receipt.EventSource, EventID: watch.Receipt.EventID, ExpectedAcceptedAt: watch.Receipt.AcceptedAt,
	})
	mustOutputAssertion(t, err)
	if retried.ID != watch.ID || retried.Status != api.ReleaseEventRoutingReceiptVerified || retried.FinishedAt == nil || !retried.FinishedAt.Equal(*watches[0].FinishedAt) {
		t.Fatalf("retry of finished watch = %+v", retried)
	}
	timeline := releasetimeline.Build(releasetimeline.Inputs{EventRoutingReceiptWatches: watches})
	var finished int
	for _, event := range timeline.Events {
		if event.Kind == api.ReleaseEventRoutingReceiptWatchFinished {
			finished++
			if event.RoutingReceiptWatch == nil || event.RoutingReceiptWatch.ID != watch.ID || event.RoutingReceiptWatch.Status != api.ReleaseEventRoutingReceiptVerified {
				t.Fatalf("terminal event = %+v", event)
			}
		}
	}
	var count int
	var correct bool
	mustOutputAssertion(t, pool.QueryRow(ctx, `SELECT count(*), coalesce(bool_and($5::uuid=ANY(recipient_webhook_ids)
		AND payload->>'status'=$6 AND payload->'receipt'->>'event_source'=$7 AND payload->'receipt'->>'event_id'=$8
		AND (payload->'receipt'->>'accepted_at')::timestamptz=$9 AND NOT (payload ? 'selection') AND NOT (payload ? 'review_url')),false)
		FROM app_webhook_event_outbox WHERE account_id=$1 AND app_id=$2 AND source_id=$3 AND event=$4`,
		account, app, watch.ID, api.ReleaseEventRoutingReceiptUpdatedWebhook, hook, api.ReleaseEventRoutingReceiptVerified,
		watch.Receipt.EventSource, watch.Receipt.EventID, watch.Receipt.AcceptedAt).Scan(&count, &correct))
	if finished != 1 || count != 1 || !correct {
		t.Fatalf("receipt watch terminal timeline events = %d, outbox rows = %d, valid payload = %v", finished, count, correct)
	}
}

func assertEligibleReceiptWatchReview(t *testing.T, pool *pgxpool.Pool, store *state.PgStore, account, app, deployment, incident string,
	receipt api.ReleaseEventRecoveryReceipt, historyID int64,
) {
	t.Helper()
	ctx := t.Context()
	watch, err := store.StartReleaseEventRoutingReceiptWatch(ctx, account, app, deployment, incident, api.ReleaseEventRoutingReceiptWatchRequest{
		EventSource: receipt.EventSource, EventID: receipt.EventID, ExpectedAcceptedAt: receipt.AcceptedAt,
	})
	mustOutputAssertion(t, err)
	hook, err := store.CreateAppWebhook(ctx, state.AppWebhook{
		AppID: app, AccountID: account, Enabled: true, TargetURL: "https://routing-recovery.example.test/",
		SecretSealed: []byte("test-sealed"), EventFilter: []string{api.ReleaseEventRoutingRecoveryFinishedWebhook},
	})
	mustOutputAssertion(t, err)
	subscriber, err := store.ReleaseEventRoutingRecoverySubscriber(ctx, account, app, deployment, incident)
	mustOutputAssertion(t, err)
	_, err = store.CreateAppWebhook(ctx, state.AppWebhook{
		AppID: subscriber, AccountID: account, Enabled: true, TargetURL: "https://subscriber-recovery.example.test/",
		SecretSealed: []byte("test-sealed"), EventFilter: []string{api.ReleaseEventRoutingRecoveryFinishedWebhook},
	})
	mustOutputAssertion(t, err)
	review := func() (api.ReleaseEventRoutingReceiptEvidence, error) {
		return store.ReviewReleaseEventRoutingReceiptWatch(ctx, account, app, deployment, incident, watch.ID)
	}
	if _, err := review(); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("review of a pending watch = %v", err)
	}
	setHistory := func(status string) {
		t.Helper()
		_, err := pool.Exec(ctx, "UPDATE event_fanout_attempt_history SET state=$1 WHERE id=$2", status, historyID)
		mustOutputAssertion(t, err)
	}
	setHistory("failed")
	mustOutputAssertion(t, store.SampleReleaseEventRoutingReceiptWatch(ctx, watch.ID))
	var payload []byte
	mustOutputAssertion(t, pool.QueryRow(ctx, `SELECT payload FROM app_webhook_event_outbox
		WHERE app_id=$1 AND source_id=$2 AND event=$3`, app, watch.ID, api.ReleaseEventRoutingReceiptUpdatedWebhook).Scan(&payload))
	var notice api.ReleaseEventRoutingReceiptWatch
	mustOutputAssertion(t, json.Unmarshal(payload, &notice))
	link, err := url.Parse(notice.ReviewURL)
	mustOutputAssertion(t, err)
	if notice.Status != api.ReleaseEventRoutingReceiptEligible || notice.ID != watch.ID ||
		link.Path != "/dashboard/releases/"+deployment || link.Fragment != "receipt-review" ||
		link.Query().Get("routing_incident") != incident || link.Query().Get("receipt_watch") != watch.ID || len(link.Query()) != 2 ||
		strings.Contains(string(payload), `"selection"`) {
		t.Fatalf("eligible receipt notice = %s", payload)
	}
	watches, err := store.ListReleaseEventRoutingReceiptWatches(ctx, account, app, deployment, 10)
	mustOutputAssertion(t, err)
	timeline := releasetimeline.Build(releasetimeline.Inputs{EventRoutingReceiptWatches: watches})
	var linked int
	for _, event := range timeline.Events {
		if event.RoutingReceiptWatch != nil && event.RoutingReceiptWatch.ReviewURL == notice.ReviewURL {
			linked++
		}
	}
	if linked != 1 {
		t.Fatalf("expected one timeline link to the review, got %d", linked)
	}
	if _, err := store.ReviewReleaseEventRoutingReceiptWatch(ctx, account, uuid.NewString(), deployment, incident, watch.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("cross-app watch review = %v", err)
	}
	offer, err := review()
	mustOutputAssertion(t, err)
	if offer.Recovery == nil || len(offer.Recovery.Receipts) != 1 || offer.Recovery.Receipts[0].EventID != receipt.EventID ||
		!offer.Receipt.AcceptedAt.Equal(receipt.AcceptedAt) || offer.Receipt.RoutingFailureCode != state.EventFanoutFailureCodeInvocationEnqueueFailed {
		t.Fatalf("exact watch review = %+v", offer)
	}
	approve := func() (api.EventReplayBackfillJobResponse, error) {
		return store.ApplyReleaseEventRoutingRecovery(ctx, account, app, deployment, incident, offer.Recovery.Selection)
	}
	setHistory("pending")
	changed, err := review()
	mustOutputAssertion(t, err)
	if changed.Status != api.ReleaseEventRoutingReceiptUnverified || changed.Recovery != nil {
		t.Fatalf("review after changing the evidence = %+v", changed)
	}
	if _, err := approve(); !errors.Is(err, state.ErrReleaseEventRecoveryChanged) {
		t.Fatalf("approval after changing the evidence = %v", err)
	}
	setHistory("failed")
	assertWatchedReceiptRetention(t, pool, account, incident, watch, review, approve)
	offer, err = review()
	mustOutputAssertion(t, err)
	if offer.Recovery == nil {
		t.Fatalf("fresh review after restoring evidence = %+v", offer)
	}
	job, err := approve()
	mustOutputAssertion(t, err)
	// The same link is read through a fresh store before the next worker claims routing work.
	store = state.NewPgStore(pool)
	readProgress := func(routingState, executionState string) api.ReleaseEventRoutingReceiptEvidence {
		t.Helper()
		result, err := review()
		mustOutputAssertion(t, err)
		progress := result.ApprovedRecovery
		if result.Status != api.ReleaseEventRoutingReceiptApproved || result.Recovery != nil || progress == nil || progress.JobID != job.ID ||
			progress.RoutingState != routingState || !result.Receipt.AcceptedAt.Equal(receipt.AcceptedAt) || result.Receipt.EventID != receipt.EventID {
			t.Fatalf("receipt review progress = %+v, details = %+v", result, progress)
		}
		if executionState != "" && (progress.Execution == nil || progress.Execution.State != executionState) {
			t.Fatalf("handler execution = %+v, want %s", progress.Execution, executionState)
		}
		return result
	}
	queued := readProgress("pending", "")
	duplicate, err := approve()
	mustOutputAssertion(t, err)
	if duplicate.ID != job.ID || queued.ApprovedRecovery.Execution != nil {
		t.Fatalf("queued approval and retry = %+v and %+v", queued, duplicate)
	}
	work, err := store.ClaimDuePublishedEventRecipient(ctx, time.Now())
	mustOutputAssertion(t, err)
	if work.BackfillJobID != job.ID || work.OutboxID == 0 {
		t.Fatalf("watch approval queued work for %+v instead of %s", work, job.ID)
	}
	var event eventcontract.Envelope
	mustOutputAssertion(t, json.Unmarshal(work.Payload, &event))
	if event.ID != receipt.EventID || event.Source != receipt.EventSource {
		t.Fatalf("watch approval queued receipt %s/%s", event.Source, event.ID)
	}
	if queued.ApprovedRecovery.ItemURL != api.EventReplayBackfillItemURL(job.ID, work.OutboxID) {
		t.Fatalf("backfill item link = %s for %s/%d", queued.ApprovedRecovery.ItemURL, job.ID, work.OutboxID)
	}
	page, err := store.ListEventReplayBackfillItems(ctx, account, job.ID, api.EventReplayBackfillItemsQuery{AcceptanceID: work.OutboxID})
	mustOutputAssertion(t, err)
	if len(page.Items) != 1 || page.Items[0].EventID != receipt.EventID || !page.Items[0].AcceptedAt.Equal(receipt.AcceptedAt) || page.NextAfter != "" {
		t.Fatalf("exact backfill item page = %+v", page)
	}
	absent, err := store.ListEventReplayBackfillItems(ctx, account, job.ID, api.EventReplayBackfillItemsQuery{AcceptanceID: work.OutboxID + 1})
	mustOutputAssertion(t, err)
	if len(absent.Items) != 0 {
		t.Fatalf("different acceptance returned items: %+v", absent)
	}
	routingRetryAt := time.Now().UTC()
	mustOutputAssertion(t, store.FinishPublishedEventRecipient(ctx, work, state.PublishedEventRecipientProgress{
		State: state.PublishedEventRecipientFailed, Attempts: work.TotalAttempts, UpdatedAt: routingRetryAt,
		RetryGeneration: work.Generation, Retryable: true, RetryStopReason: "max_attempts",
		FailureCode: state.EventFanoutFailureCodeInvocationEnqueueFailed,
	}, routingRetryAt))
	assertNoWatchedRoutingOutcome(t, pool, job.ID)
	routedAgain, err := store.RetryFailedEventReplayBackfill(ctx, account, job.ID, 1)
	mustOutputAssertion(t, err)
	if routedAgain.RetriedCount != 1 || routedAgain.Job.ID != job.ID {
		t.Fatalf("routing retry = %+v", routedAgain)
	}
	retriedWork, err := store.ClaimDuePublishedEventRecipient(ctx, time.Now())
	mustOutputAssertion(t, err)
	if retriedWork.BackfillJobID != job.ID || retriedWork.OutboxID != work.OutboxID || retriedWork.Generation <= work.Generation {
		t.Fatalf("routing retry claimed %+v after %+v", retriedWork, work)
	}
	work = retriedWork
	result, err := store.AdmitPublishedEventRecipient(ctx, state.PublishedEventRoutingClaim{
		OutboxID: work.OutboxID, SubscriptionID: work.Recipient.ID, ClaimToken: work.ClaimToken, Generation: work.Generation, BackfillJobID: work.BackfillJobID,
	})
	mustOutputAssertion(t, err)
	if !result.InvocationCreated {
		t.Fatalf("watch approval did not enqueue the handler: %+v", result)
	}
	if got := readProgress("enqueued", "queued").ApprovedRecovery.InvocationURL; got != "/v1/invocations/"+result.DeliveryID {
		t.Fatalf("handler run link = %q", got)
	}
	_, err = pool.Exec(ctx, `UPDATE release_event_recovery_executions SET invocation_created_at=invocation_created_at+interval '1 microsecond'
		WHERE job_id=$1 AND outbox_id=$2`, job.ID, work.OutboxID)
	mustOutputAssertion(t, err)
	if unknown := readProgress("enqueued", "unknown").ApprovedRecovery; unknown.InvocationURL != "" || unknown.Execution.RecordedAt != nil {
		t.Fatalf("missing exact handler evidence = %+v", unknown)
	}
	_, err = pool.Exec(ctx, `UPDATE release_event_recovery_executions SET invocation_created_at=invocation_created_at-interval '1 microsecond'
		WHERE job_id=$1 AND outbox_id=$2`, job.ID, work.OutboxID)
	mustOutputAssertion(t, err)
	inv, err := store.ClaimInvocation(ctx, result.DeliveryID, "receipt-watch-review", 45)
	mustOutputAssertion(t, err)
	mustOutputAssertion(t, store.FailInvocation(ctx, inv.ID, "transient handler error", time.Millisecond, 3, state.WithInvocationClaim(inv)))
	if retry := readProgress("enqueued", "retrying").ApprovedRecovery.Execution; retry.Attempts != 1 {
		t.Fatalf("handler retry evidence = %+v", retry)
	}
	assertNoWatchedRoutingOutcome(t, pool, job.ID)
	time.Sleep(time.Millisecond)
	inv, err = store.ClaimInvocation(ctx, result.DeliveryID, "receipt-watch-review", 45)
	mustOutputAssertion(t, err)
	mustOutputAssertion(t, store.CompleteInvocationClaim(ctx, inv.ID, state.InvocationClaim{Attempt: inv.Attempts}, nil))
	if _, err := store.ClaimDuePublishedEventRecipient(ctx, time.Now()); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("watch approval queued more than one receipt: %v", err)
	}
	_, err = pool.Exec(ctx, "DELETE FROM event_fanout_outbox WHERE id=$1 AND account_id=$2", work.OutboxID, account)
	mustOutputAssertion(t, err)
	verified := readProgress("enqueued", "succeeded")
	if verified.Receipt.ReceiptURL != "" || verified.ApprovedRecovery.Execution.RecordedAt == nil || verified.ApprovedRecovery.Execution.Attempts != 2 {
		t.Fatalf("saved recovery after receipt pruning = %+v, execution = %+v", verified, verified.ApprovedRecovery.Execution)
	}
	assertRoutingRecoveryNoticeRestart(t, pool, account, app, hook.ID, watch, work.OutboxID, api.ReleaseEventRoutingRecoveryFinishedWebhookPayload{
		JobID: job.ID, Stage: "handler", Outcome: "succeeded", Attempts: 2, RecordedAt: *verified.ApprovedRecovery.Execution.RecordedAt,
	})
	_, err = pool.Exec(ctx, "INSERT INTO release_event_routing_recovery_notices(job_id,outbox_id,watch_id) VALUES ($1,$2,$3)", job.ID, work.OutboxID, watch.ID)
	mustOutputAssertion(t, err)
	worked, err := state.NewPgStore(pool).ProcessNextReleaseEventRoutingRecoveryNotice(ctx)
	mustOutputAssertion(t, err)
	var legacy, notices int
	mustOutputAssertion(t, pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM release_event_routing_recovery_notices WHERE job_id=$1),
		(SELECT count(*) FROM app_webhook_event_outbox WHERE event=$2 AND payload->>'job_id'=$1::uuid::text)`,
		job.ID, api.ReleaseEventRoutingRecoveryFinishedWebhook).Scan(&legacy, &notices))
	if !worked || legacy != 0 || notices != 1 {
		t.Fatalf("legacy queue fallback left %d pending and %d outbox events, worked = %v", legacy, notices, worked)
	}
}

func assertNoWatchedRoutingOutcome(t *testing.T, pool *pgxpool.Pool, jobID string) {
	t.Helper()
	var outcomes int
	mustOutputAssertion(t, pool.QueryRow(t.Context(), "SELECT count(*) FROM release_event_routing_recovery_outcomes WHERE job_id=$1", jobID).Scan(&outcomes))
	if outcomes != 0 {
		t.Fatalf("retryable work recorded %d terminal outcomes", outcomes)
	}
}

func assertWatchedRoutingTerminalOutcomes(t *testing.T, pool *pgxpool.Pool, store *state.PgStore, account, app, deployment, incident string) {
	t.Helper()
	var hookID string
	mustOutputAssertion(t, pool.QueryRow(t.Context(), `SELECT id::text FROM app_webhooks
		WHERE app_id=$1 AND account_id=$2 AND $3=ANY(event_filter)`, app, account, api.ReleaseEventRoutingRecoveryFinishedWebhook).Scan(&hookID))
	for _, outcome := range []string{"failed", "cancelled"} {
		t.Run("terminal_routing_"+outcome, func(t *testing.T) {
			ctx := t.Context()
			eventID := "routing-outcome-" + outcome
			var outboxID int64
			var acceptedAt time.Time
			// Start with a pending publication inside the incident and settle it without the tested subscriber.
			mustOutputAssertion(t, pool.QueryRow(ctx, `INSERT INTO event_fanout_outbox(account_id,source,event_id,event_type,event_data,payload,state,created_at)
				SELECT account_id,source,$2,event_type,event_data,jsonb_set(payload,'{id}',to_jsonb($2::text)),'pending',created_at
				FROM event_fanout_outbox WHERE account_id=$1 AND event_id='pending-during-drift' RETURNING id,created_at`,
				account, eventID).Scan(&outboxID, &acceptedAt))
			defer func() {
				_, err := pool.Exec(ctx, "DELETE FROM event_fanout_outbox WHERE id=$1", outboxID)
				mustOutputAssertion(t, err)
			}()
			watch, err := store.StartReleaseEventRoutingReceiptWatch(ctx, account, app, deployment, incident, api.ReleaseEventRoutingReceiptWatchRequest{
				EventSource: "ledger", EventID: eventID, ExpectedAcceptedAt: acceptedAt,
			})
			mustOutputAssertion(t, err)
			_, err = pool.Exec(ctx, "UPDATE event_fanout_outbox SET state='delivered',delivered_at=clock_timestamp(),recipient_snapshot='[]'::jsonb WHERE id=$1", outboxID)
			mustOutputAssertion(t, err)
			mustOutputAssertion(t, store.SampleReleaseEventRoutingReceiptWatch(ctx, watch.ID))
			offer, err := store.ReviewReleaseEventRoutingReceiptWatch(ctx, account, app, deployment, incident, watch.ID)
			mustOutputAssertion(t, err)
			if offer.Recovery == nil || len(offer.Recovery.Receipts) != 1 || offer.Recovery.Receipts[0].EventID != eventID {
				t.Fatalf("expected a selection for %s, got %+v", eventID, offer)
			}
			job, err := store.ApplyReleaseEventRoutingRecovery(ctx, account, app, deployment, incident, offer.Recovery.Selection)
			mustOutputAssertion(t, err)
			want := api.ReleaseEventRoutingRecoveryFinishedWebhookPayload{JobID: job.ID, Stage: "routing", Outcome: outcome}
			if outcome == "cancelled" {
				job, err = store.CancelEventReplayBackfill(ctx, account, job.ID)
				mustOutputAssertion(t, err)
				if job.State != "cancelled" {
					t.Fatalf("cancelled job state = %q", job.State)
				}
				want.RoutingReason = "backfill_cancelled"
			} else {
				now := time.Now().UTC()
				work, err := store.ClaimDuePublishedEventRecipient(ctx, now)
				mustOutputAssertion(t, err)
				if work.BackfillJobID != job.ID || work.OutboxID != outboxID {
					t.Fatalf("unexpected routing claim %+v", work)
				}
				want.RoutingReason, want.Attempts = state.EventFanoutFailureCodeInvocationEnqueueFailed, work.TotalAttempts
				mustOutputAssertion(t, store.FinishPublishedEventRecipient(ctx, work, state.PublishedEventRecipientProgress{
					State: state.PublishedEventRecipientFailed, Attempts: work.TotalAttempts, UpdatedAt: now,
					RetryGeneration: work.Generation, RetryStopReason: "non_retryable", FailureCode: want.RoutingReason,
				}, now))
			}
			var executions int
			mustOutputAssertion(t, pool.QueryRow(ctx, "SELECT count(*) FROM release_event_recovery_executions WHERE job_id=$1", job.ID).Scan(&executions))
			if executions != 0 {
				t.Fatalf("routing outcome unexpectedly has %d handler executions", executions)
			}
			assertRoutingRecoveryNoticeRestart(t, pool, account, app, hookID, watch, outboxID, want)
			if outcome == "failed" {
				// Model outbox retention followed by a late handler result for the same item.
				_, err := pool.Exec(ctx, "DELETE FROM app_webhook_event_outbox WHERE event=$1 AND payload->>'job_id'=$2", api.ReleaseEventRoutingRecoveryFinishedWebhook, job.ID)
				mustOutputAssertion(t, err)
				_, err = pool.Exec(ctx, `SELECT capture_watched_routing_recovery_outcome($1,$2,'handler','succeeded','',1,clock_timestamp(),clock_timestamp())`, job.ID, outboxID)
				mustOutputAssertion(t, err)
				worked, err := state.NewPgStore(pool).ProcessNextReleaseEventRoutingRecoveryNotice(ctx)
				mustOutputAssertion(t, err)
				if worked {
					t.Fatal("a second terminal stage was queued after outbox retention")
				}
			}
		})
	}
}

func assertRoutingRecoveryNoticeRestart(t *testing.T, pool *pgxpool.Pool, account, app, hookID string,
	watch api.ReleaseEventRoutingReceiptWatch, outboxID int64, want api.ReleaseEventRoutingRecoveryFinishedWebhookPayload,
) {
	t.Helper()
	ctx := t.Context()
	var pending, sent int
	mustOutputAssertion(t, pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM release_event_routing_recovery_outcomes WHERE job_id=$1 AND outbox_id=$2 AND watch_id=$3 AND processed_at IS NULL),
		(SELECT count(*) FROM app_webhook_event_outbox WHERE event=$4 AND payload->>'job_id'=$1::uuid::text)`,
		want.JobID, outboxID, watch.ID, api.ReleaseEventRoutingRecoveryFinishedWebhook).Scan(&pending, &sent))
	if pending != 1 || sent != 0 {
		t.Fatalf("saved result before starting the workers has %d pending notices and %d webhook events", pending, sent)
	}
	workerCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{}, 2)
	for range 2 {
		go func() {
			releaserouting.RunReceiptRecoveryNotices(workerCtx, state.NewPgStore(pool), slog.New(slog.NewTextHandler(io.Discard, nil)))
			done <- struct{}{}
		}()
	}
	var deliveredAccount, deliveredApp string
	var payload []byte
	var recipients []string
	deadline := time.After(8 * time.Second)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		err := pool.QueryRow(ctx, `SELECT account_id::text,app_id::text,recipient_webhook_ids::text[],payload
			FROM app_webhook_event_outbox WHERE event=$1 AND payload->>'job_id'=$2`,
			api.ReleaseEventRoutingRecoveryFinishedWebhook, want.JobID).Scan(&deliveredAccount, &deliveredApp, &recipients, &payload)
		if err == nil {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("worker did not enqueue the saved recovery notice: %v", err)
		case <-tick.C:
		}
	}
	cancel()
	for range 2 {
		select {
		case <-done:
		case <-deadline:
			t.Fatal("recovery notice worker did not stop")
		}
	}
	var notice api.ReleaseEventRoutingRecoveryFinishedWebhookPayload
	mustOutputAssertion(t, json.Unmarshal(payload, &notice))
	if deliveredAccount != account || deliveredApp != app || len(recipients) != 1 || recipients[0] != hookID ||
		notice.WatchID != watch.ID || notice.IncidentID != watch.IncidentID || notice.DeploymentID != watch.DeploymentID || notice.JobID != want.JobID ||
		notice.EventSource != watch.Receipt.EventSource || notice.EventID != watch.Receipt.EventID || !notice.AcceptedAt.Equal(watch.Receipt.AcceptedAt) ||
		notice.Stage != want.Stage || notice.Outcome != want.Outcome || notice.RoutingReason != want.RoutingReason || notice.Attempts != want.Attempts ||
		notice.RecordedAt.IsZero() || (!want.RecordedAt.IsZero() && !notice.RecordedAt.Equal(want.RecordedAt)) ||
		notice.ItemURL != api.EventReplayBackfillItemURL(want.JobID, outboxID) || notice.ReviewURL != api.ReleaseEventRoutingReceiptReviewURL(watch.DeploymentID, watch.IncidentID, watch.ID) {
		t.Fatalf("publisher recovery notice recipients = %v, payload = %s", recipients, payload)
	}
	worked, err := state.NewPgStore(pool).ProcessNextReleaseEventRoutingRecoveryNotice(ctx)
	mustOutputAssertion(t, err)
	var processed int
	mustOutputAssertion(t, pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM release_event_routing_recovery_outcomes WHERE job_id=$1 AND processed_at IS NULL),
		(SELECT count(*) FROM release_event_routing_recovery_outcomes WHERE job_id=$1 AND processed_at IS NOT NULL),
		(SELECT count(*) FROM app_webhook_event_outbox WHERE event=$2 AND payload->>'job_id'=$1::uuid::text)`,
		want.JobID, api.ReleaseEventRoutingRecoveryFinishedWebhook).Scan(&pending, &processed, &sent))
	if worked || pending != 0 || processed != 1 || sent != 1 {
		t.Fatalf("restarting after enqueue left %d pending, %d processed, and %d webhook events, worked = %v", pending, processed, sent, worked)
	}
}

func assertWatchedReceiptRetention(t *testing.T, pool *pgxpool.Pool, account, incident string, watch api.ReleaseEventRoutingReceiptWatch,
	review func() (api.ReleaseEventRoutingReceiptEvidence, error), approve func() (api.EventReplayBackfillJobResponse, error),
) {
	t.Helper()
	ctx := t.Context()
	var windowID string
	var opened time.Time
	var healthy *time.Time
	mustOutputAssertion(t, pool.QueryRow(ctx, `SELECT w.id::text,w.opened_at,i.last_healthy_at FROM release_event_routing_incidents i
		JOIN release_event_windows w ON w.id=i.window_id WHERE i.id=$1`, incident).Scan(&windowID, &opened, &healthy))
	moveReceipt := func(accepted, windowStart time.Time, lastHealthy *time.Time) {
		t.Helper()
		_, err := pool.Exec(ctx, `WITH receipt AS (UPDATE event_fanout_outbox SET created_at=$1 WHERE account_id=$2 AND source=$3 AND event_id=$4),
			updated_window AS (UPDATE release_event_windows SET opened_at=$5 WHERE id=$6),
			updated_incident AS (UPDATE release_event_routing_incidents SET last_healthy_at=$7 WHERE id=$8)
			UPDATE release_event_routing_receipt_watches SET accepted_at=$1 WHERE id=$9`, accepted, account,
			watch.Receipt.EventSource, watch.Receipt.EventID, windowStart, windowID, lastHealthy, incident, watch.ID)
		mustOutputAssertion(t, err)
	}
	old := time.Now().Add(-2 * api.EventSettledRetentionMax())
	moveReceipt(old.Add(time.Second), old, &old)
	defer moveReceipt(watch.Receipt.AcceptedAt, opened, healthy)
	if _, err := review(); !errors.Is(err, state.ErrRoutingReceiptReviewExpired) {
		t.Fatalf("review after receipt expiration = %v", err)
	}
	if _, err := approve(); !errors.Is(err, state.ErrReleaseEventRecoveryChanged) {
		t.Fatalf("approval after receipt expiration = %v", err)
	}
}
