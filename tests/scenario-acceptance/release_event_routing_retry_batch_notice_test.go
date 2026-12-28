//go:build !no_pg

package scenarioacceptance_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
	"github.com/onebox-faas/faas/pkg/webhook"
	"github.com/onebox-faas/faas/pkg/webhookout"
)

// Only the fixture delivery reaches the receiver. The production store still
// owns its claim, retry lease, and terminal delivery state.
type routingNoticeReceiverStore struct {
	Store      state.Store
	deliveryID string
}

func (s routingNoticeReceiverStore) ClaimDueAppWebhookDeliveries(ctx context.Context, limit int, now time.Time) ([]state.AppWebhookDelivery, error) {
	rows, err := s.Store.ClaimDueAppWebhookDeliveries(ctx, limit, now)
	for _, row := range rows {
		if row.ID == s.deliveryID {
			return []state.AppWebhookDelivery{row}, err
		}
	}
	return nil, err
}

func assertReleaseRoutingRetryBatchWebhook(t *testing.T, pool *pgxpool.Pool, account, app, deployment, incident, batchID string,
	now time.Time, counts api.ReleaseEventRoutingRetryBatchOutcomeCounts,
) {
	t.Helper()
	assertReleaseRoutingWebhook(t, pool, account, app, batchID, now, state.AppWebhookEventReleaseRoutingRetryBatchFinished,
		(*state.PgStore).ProcessNextReleaseEventRoutingRetryBatchNotice, nil,
		func(outboxEventID string, payload api.ReleaseEventRoutingRetryBatchFinishedWebhookPayload) {
			t.Helper()
			if payload.EventID != outboxEventID || payload.BatchID != batchID || payload.IncidentID != incident || payload.DeploymentID != deployment ||
				!payload.FinishedAt.Equal(now) || payload.Counts != counts || payload.ResultsURL != api.ReleaseEventRoutingRetryBatchURL(deployment, incident, batchID) {
				t.Fatalf("unexpected batch completion payload: %+v", payload)
			}
		})
}

func assertReleaseRoutingHandlerRetrySelectionWebhook(t *testing.T, pool *pgxpool.Pool, account, app, deployment, incident, batchID, selectionID string,
	now time.Time, counts api.ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts,
) {
	t.Helper()
	assertReleaseRoutingWebhook(t, pool, account, app, batchID, now, state.AppWebhookEventReleaseRoutingHandlerRetrySelectionFinished,
		(*state.PgStore).ProcessNextReleaseEventRoutingHandlerRetrySelectionNotice, nil,
		func(outboxEventID string, payload api.ReleaseEventRoutingHandlerRetrySelectionFinishedWebhookPayload) {
			t.Helper()
			if payload.EventID != outboxEventID || payload.BatchID != batchID || payload.SelectionID != selectionID ||
				payload.IncidentID != incident || payload.DeploymentID != deployment || !payload.FinishedAt.Equal(now) || payload.Counts != counts ||
				payload.ResultsURL != api.ReleaseEventRoutingHandlerRetrySelectionURL(deployment, incident, batchID, selectionID) ||
				payload.DashboardURL != api.ReleaseEventRoutingHandlerRetrySelectionDashboardURL(deployment, incident, batchID, selectionID) {
				t.Fatalf("unexpected handler selection completion payload: %+v", payload)
			}
		})
}

func assertReleaseRoutingHandlerRetryProtectionWebhook(t *testing.T, pool *pgxpool.Pool, account, app, deployment, incident, batchID string,
	selection api.ReleaseEventRoutingHandlerRetrySelection, now time.Time, beforeClaim func(),
) {
	t.Helper()
	selectionID := selection.SelectionID
	assertReleaseRoutingWebhook(t, pool, account, app, batchID, now, state.AppWebhookEventReleaseRoutingHandlerRetryProtectionExpiring,
		(*state.PgStore).ProcessNextReleaseEventRoutingHandlerRetryProtectionWarning, beforeClaim,
		func(outboxEventID string, payload api.ReleaseEventRoutingHandlerRetryProtectionExpiringWebhookPayload) {
			t.Helper()
			if payload.EventID != outboxEventID || payload.BatchID != batchID || payload.SelectionID != selectionID ||
				payload.IncidentID != incident || payload.DeploymentID != deployment || payload.TargetDeploymentID != selection.TargetDeploymentID ||
				!payload.ObservedAt.Equal(now) || !payload.ReceiptProtectionUntil.Equal(*selection.ReceiptProtectionUntil) || payload.ProtectedItemCount != 1 ||
				payload.ResultsURL != api.ReleaseEventRoutingHandlerRetrySelectionURL(deployment, incident, batchID, selectionID) ||
				payload.DashboardURL != api.ReleaseEventRoutingHandlerRetryProtectionDashboardURL(deployment, incident, batchID, selectionID) ||
				!strings.Contains(payload.DashboardURL, "protected_waiting=true") {
				t.Fatalf("unexpected receipt protection warning: %+v", payload)
			}
		})
}

func assertReleaseRoutingWebhook[T any](t *testing.T, pool *pgxpool.Pool, account, app, batchID string, now time.Time,
	event state.AppWebhookEvent, process func(*state.PgStore, context.Context, time.Time) (bool, error),
	beforeClaim func(), checkPayload func(string, T),
) {
	t.Helper()
	ctx := t.Context()
	store := state.NewPgStore(pool)
	type wireDelivery struct {
		ID       string `json:"id"`
		RuleName string `json:"rule_name"`
		Payload  struct {
			Data T `json:"data"`
		} `json:"payload"`
		HeaderID string `json:"-"`
		Attempt  string `json:"-"`
	}
	var requests atomic.Int32
	received := make(chan wireDelivery, 4)
	secret := []byte("routing-notice-fixture")
	signer := webhookout.NewSigner(secret)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var wire wireDelivery
		body, err := io.ReadAll(r.Body)
		if err != nil || json.Unmarshal(body, &wire) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		wire.HeaderID = r.Header.Get("X-Faas-Delivery-Id")
		wire.Attempt = r.Header.Get("X-Faas-Webhook-Attempt")
		timestamp, err := strconv.ParseInt(r.Header.Get("X-Faas-Webhook-Timestamp"), 10, 64)
		signature, signed := strings.CutPrefix(r.Header.Get("X-Faas-Webhook-Signature"), "sha256=")
		if err != nil || !signed || signer.Verify(timestamp, wire.HeaderID, body, signature) != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if requests.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
		} else {
			w.WriteHeader(http.StatusNoContent)
		}
		select {
		case received <- wire:
		default:
		}
	}))
	defer receiver.Close()
	identity, err := agekey.GenerateClassicIdentity()
	mustOutputAssertion(t, err)
	sealed, err := secretbox.SealBytes(identity.Recipient(), api.AppWebhookSecretNamespace, secret, 1024)
	mustOutputAssertion(t, err)
	hook, err := store.CreateAppWebhook(ctx, state.AppWebhook{
		AppID: app, AccountID: account, TargetURL: receiver.URL, SecretSealed: sealed,
		Enabled: true, EventFilter: []string{string(event)}, RetryPolicy: state.AppWebhookRetryDefault,
	})
	mustOutputAssertion(t, err)
	defer func() { mustOutputAssertion(t, store.DeleteAppWebhook(ctx, hook.ID)) }()
	if beforeClaim != nil {
		beforeClaim()
	}

	start := make(chan struct{})
	results := make(chan bool, 2)
	workerErrors := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			worked, err := process(state.NewPgStore(pool), ctx, now)
			results <- worked
			workerErrors <- err
		}()
	}
	close(start)
	workers := 0
	for range 2 {
		if <-results {
			workers++
		}
		mustOutputAssertion(t, <-workerErrors)
	}
	if workers != 1 {
		t.Fatalf("competing workers processed the release notice %d times", workers)
	}
	var outboxEventID, publisher, publisherAccount string
	var recipients []string
	var raw []byte
	var queued int
	mustOutputAssertion(t, pool.QueryRow(ctx, `SELECT source_id::text,app_id::text,account_id::text,recipient_webhook_ids::text[],payload,count(*) OVER ()
		FROM app_webhook_event_outbox WHERE event=$1 AND payload->>'batch_id'=$2`, event, batchID).
		Scan(&outboxEventID, &publisher, &publisherAccount, &recipients, &raw, &queued))
	if queued != 1 || publisher != app || publisherAccount != account || len(recipients) != 1 || recipients[0] != hook.ID {
		t.Fatalf("expected one event for the publisher webhook, got %d events and recipients %v", queued, recipients)
	}
	var payload T
	mustOutputAssertion(t, json.Unmarshal(raw, &payload))
	checkPayload(outboxEventID, payload)
	relayed, err := store.RelayAppWebhookEventOutboxSource(ctx, event, outboxEventID)
	mustOutputAssertion(t, err)
	if !relayed {
		t.Fatal("release event did not relay to its registered webhook")
	}
	var deliveryID string
	mustOutputAssertion(t, pool.QueryRow(ctx, `SELECT id::text FROM app_webhook_deliveries WHERE webhook_id=$1 AND event=$2`, hook.ID, event).Scan(&deliveryID))
	worked, err := process(state.NewPgStore(pool), ctx, now.Add(time.Minute))
	mustOutputAssertion(t, err)
	if worked {
		t.Fatal("restarted notification worker produced another event after the outbox drained")
	}

	dispatch := func(clock time.Time, want state.AppWebhookDeliveryStatus) (wireDelivery, state.AppWebhookDelivery) {
		t.Helper()
		workerCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		d := webhook.NewDispatcher(statetest.NewStore(routingNoticeReceiverStore{Store: state.NewPgStore(pool), deliveryID: deliveryID}), nil,
			slog.New(slog.NewTextHandler(io.Discard, nil))).WithTick(20 * time.Millisecond)
		d.Now = func() time.Time { return clock }
		d.HTTPClient = receiver.Client()
		d.IdentityLoader = func() []*agekey.Identity { return []*agekey.Identity{identity} }
		stopped := make(chan error, 1)
		go func() { stopped <- d.Run(workerCtx) }()
		defer func() { cancel(); mustOutputAssertion(t, <-stopped) }()
		var wire wireDelivery
		select {
		case wire = <-received:
		case <-workerCtx.Done():
			t.Fatal("release webhook did not reach the fixture receiver")
		}
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			delivery, err := store.AppWebhookDeliveryByID(workerCtx, deliveryID)
			mustOutputAssertion(t, err)
			if delivery.Status == want {
				return wire, delivery
			}
			select {
			case <-workerCtx.Done():
				t.Fatalf("delivery did not reach %s: %+v", want, delivery)
			case <-ticker.C:
			}
		}
	}
	first, pending := dispatch(now.Add(time.Second), state.AppWebhookDeliveryPending)
	if pending.LastResponseCode != http.StatusServiceUnavailable || pending.Attempt != 1 {
		t.Fatalf("fixture receiver failure did not schedule the first retry: %+v", pending)
	}
	second, delivered := dispatch(pending.NextAttemptAt.Add(time.Second), state.AppWebhookDeliverySucceeded)
	if delivered.Attempt != 2 || requests.Load() != 2 || first.ID != deliveryID || first.HeaderID != deliveryID ||
		first.RuleName != string(event) || first.Attempt != "1" || second.Attempt != "2" || second.ID != first.ID || second.HeaderID != first.HeaderID ||
		second.RuleName != first.RuleName || !reflect.DeepEqual(first.Payload.Data, payload) || !reflect.DeepEqual(second.Payload.Data, payload) {
		t.Fatalf("webhook retry changed delivery identity or saved results: first %+v, retry %+v", first, second)
	}
}
