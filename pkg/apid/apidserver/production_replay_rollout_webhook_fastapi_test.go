//go:build !no_pg

package apidserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/webhook"
	"github.com/onebox-faas/faas/pkg/webhookout"
)

type rolloutWebhookRequest struct {
	Header http.Header
	Body   []byte
}

type comparisonRolloutWebhookFixture struct {
	admin               *api.Client
	app                 state.App
	id                  string
	secret              string
	delivered           chan rolloutWebhookRequest
	disconnect, restart func()
}

func newComparisonRolloutWebhookFixture(ctx context.Context, t *testing.T, f productionDiagnosisFixture, log *slog.Logger,
	disconnect, restart func()) *comparisonRolloutWebhookFixture {
	t.Helper()
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	secret := uuid.NewString()
	sealed, err := secretbox.SealBytesTo([]*agekey.Recipient{identity.Recipient()}, api.AppWebhookSecretNamespace, []byte(secret), api.AppWebhookSecretMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	received := make(chan rolloutWebhookRequest, 4)
	var attempts atomic.Int32
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 16*1024))
		var envelope struct{ Type string }
		if err != nil || json.Unmarshal(body, &envelope) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if envelope.Type == api.RolloutOutcomeRecordedWebhookEvent {
			select {
			case received <- rolloutWebhookRequest{Header: r.Header.Clone(), Body: body}:
			default:
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if attempts.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(receiver.Close)
	hook, err := f.store.CreateAppWebhookIfUnderQuota(ctx, state.AppWebhook{
		AppID: f.app.ID, AccountID: f.app.AccountID, TargetURL: receiver.URL, SecretSealed: sealed,
		EventFilter: []string{"rollout.completed"}, Enabled: true,
		RetryPolicy: state.AppWebhookRetryDefault, DeliveryFormat: state.AppWebhookDeliveryFormatCloudEvents,
	}, api.MustLimitsFor(api.PlanScale))
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"subscribed", "already_subscribed"} {
		var out api.RolloutOutcomeSubscription
		f.call("gregale_subscribe_rollout_outcomes", map[string]any{"app": f.app.Slug, "webhook_id": hook.ID}, &out)
		if out.AppID != f.app.ID || out.WebhookID != hook.ID || out.Event != api.RolloutOutcomeRecordedWebhookEvent || out.Status != expected {
			t.Fatalf("hosted MCP subscription did not return %s: %+v", expected, out)
		}
	}
	saved, err := f.admin.GetAppWebhook(ctx, f.app.Slug, hook.ID)
	if err != nil || strings.Join(saved.EventFilter, ",") != "rollout.completed,"+api.RolloutOutcomeRecordedWebhookEvent ||
		saved.WebhookSecretSealedMasked != api.AppWebhookSecretMasked {
		t.Fatalf("subscription changed the receiver's existing filter or exposed credentials: %+v (%v)", saved, err)
	}
	dispatcher := webhook.NewDispatcher(f.store, nil, log).WithTick(20 * time.Millisecond).
		WithBackoffs(map[state.AppWebhookRetryPolicy][]time.Duration{state.AppWebhookRetryDefault: {50 * time.Millisecond}})
	dispatcher.IdentityLoader = func() []*agekey.Identity { return []*agekey.Identity{identity} }
	dispatcher.HTTPClient = receiver.Client()
	run, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- dispatcher.Run(run) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("webhook dispatcher: %v", err)
		}
	})
	return &comparisonRolloutWebhookFixture{
		admin: f.admin, app: f.app, id: hook.ID, secret: secret,
		delivered: received, disconnect: disconnect, restart: restart,
	}
}

func (f *comparisonRolloutWebhookFixture) requireCutoverWithoutOutcome(ctx context.Context, t *testing.T) {
	t.Helper()
	page, err := f.admin.ListAppWebhookDeliveries(ctx, f.app.Slug, f.id, api.ListAppWebhookDeliveriesOptions{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range page.Deliveries {
		if row.Event == api.RolloutOutcomeRecordedWebhookEvent {
			t.Fatal("100% production traffic emitted a final outcome before the exact GET")
		}
		found = found || row.Event == "rollout.completed"
	}
	if !found {
		t.Fatal("100% cutover did not enqueue the existing traffic transition event")
	}
}

func (f *comparisonRolloutWebhookFixture) requireRetriedOutcome(t *testing.T, accepted previewrepro.ProductionFixRelease, status string, code int) {
	t.Helper()
	var first rolloutWebhookRequest
	var outcome api.RolloutOutcomeWebhookPayload
	for index := 1; index <= 2; index++ {
		select {
		case request := <-f.delivered:
			id := request.Header.Get("X-Faas-Delivery-Id")
			unix, err := strconv.ParseInt(request.Header.Get("X-Faas-Webhook-Timestamp"), 10, 64)
			signature := strings.TrimPrefix(request.Header.Get("X-Faas-Webhook-Signature"), "sha256=")
			if id == "" || err != nil || webhookout.NewSigner([]byte(f.secret)).Verify(unix, id, request.Body, signature) != nil {
				t.Fatal("rollout outcome delivery did not have a valid signature over its exact body")
			}
			var wire struct {
				ID   string                           `json:"id"`
				Data api.RolloutOutcomeWebhookPayload `json:"data"`
			}
			if err := json.Unmarshal(request.Body, &wire); err != nil || wire.ID != id {
				t.Fatalf("rollout outcome envelope did not match delivery ID: %s", request.Body)
			}
			if index == 1 {
				first, outcome = request, wire.Data
			} else if first.Header.Get("X-Faas-Delivery-Id") != id || !bytes.Equal(first.Body, request.Body) {
				t.Fatal("webhook retry changed its delivery ID or immutable payload")
			}
		case <-time.After(25 * time.Second):
			t.Fatalf("disconnected MCP received no signed %s outcome delivery attempt %d", status, index)
		}
	}
	if _, err := uuid.Parse(outcome.EventID); err != nil || outcome.AppID != f.app.ID || outcome.App != f.app.Slug ||
		outcome.PromotionAttemptID != accepted.PromotionAttemptID || outcome.ComparisonID != accepted.ComparisonID ||
		outcome.DeploymentID != accepted.DeploymentID || outcome.PredecessorDeploymentID != accepted.Rollout.PredecessorDeploymentID ||
		outcome.Path != "/catalog" || outcome.Status != status || outcome.FinishedAt.IsZero() ||
		!strings.Contains(outcome.HistoryPath, "rollout_attempt="+accepted.PromotionAttemptID) {
		t.Fatalf("webhook did not carry the exact recorded rollout: %+v", outcome)
	}
	if code == 0 {
		if outcome.Verification != nil {
			t.Fatalf("abort outcome advertised restoration evidence before a request had run: %+v", outcome.Verification)
		}
	} else if proof := outcome.Verification; proof == nil || proof.ObservedDeploymentID != accepted.DeploymentID ||
		proof.HTTPStatus != code || proof.CheckedAt.Before(outcome.FinishedAt) {
		t.Fatalf("rollout notification did not attribute the exact final GET: %+v", proof)
	}
	t.Logf("With the CLI closed and MCP disconnected, the signed %s notification for attempt %s kept event ID %s across a receiver retry. Candidate %s, original GET status %d.",
		status, accepted.PromotionAttemptID, outcome.EventID, accepted.DeploymentID, code)
}
