//go:build !no_pg

package apidserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/webhook"
	"github.com/onebox-faas/faas/pkg/webhookout"
)

type savedPreviewDeliveryFixture struct {
	pool     *pgxpool.Pool
	store    *state.PgStore
	hook     state.AppWebhook
	secret   string
	identity *agekey.Identity
	receiver *httptest.Server
	received chan savedPreviewDeliveryRequest
	github   *savedPreviewCheckFixture
}

type savedPreviewDeliveryRequest struct {
	header http.Header
	body   []byte
}

func newSavedPreviewDeliveryFixture(t *testing.T, pool *pgxpool.Pool, app state.App, repository string) *savedPreviewDeliveryFixture {
	t.Helper()
	f := &savedPreviewDeliveryFixture{pool: pool, store: state.NewPgStore(pool), secret: uuid.NewString(),
		received: make(chan savedPreviewDeliveryRequest, 4), github: &savedPreviewCheckFixture{repository: repository}}
	var err error
	f.identity, err = agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := secretbox.SealBytesTo([]*agekey.Recipient{f.identity.Recipient()},
		api.AppWebhookSecretNamespace, []byte(f.secret), api.AppWebhookSecretMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	var attempts atomic.Int32
	f.receiver = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 16*1024))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.received <- savedPreviewDeliveryRequest{header: r.Header.Clone(), body: body}
		if attempts.Add(1) == 1 {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = conn.Close()
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(f.receiver.Close)
	f.hook, err = f.store.CreateAppWebhookIfUnderQuota(t.Context(), state.AppWebhook{
		AppID: app.ID, AccountID: app.AccountID, TargetURL: f.receiver.URL, SecretSealed: sealed,
		EventFilter: []string{api.RolloutInvestigationReadyWebhookEvent}, Enabled: true,
		RetryPolicy: state.AppWebhookRetryDefault, DeliveryFormat: state.AppWebhookDeliveryFormatCloudEvents,
	}, api.MustLimitsFor(api.PlanPro))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *savedPreviewDeliveryFixture) syncCheck(t *testing.T, app, candidate, predecessor, attempt string, restored bool) int64 {
	t.Helper()
	checks := githubd.ChecksAPI{AppID: 10, Tokens: githubd.NewTokenCache(savedPreviewCheckToken{}, time.Minute), HTTP: f.github}
	if err := checks.SyncProductionVerificationCheck(t.Context(), f.pool, candidate); err != nil {
		t.Fatal(err)
	}
	request := f.github.latest
	link, err := url.Parse(request.DetailsURL)
	if err != nil || link.RequestURI()+"#"+link.Fragment != api.ProductionRolloutAttemptPath(app, attempt) ||
		f.github.creates != 1 || request.Status != "completed" || request.Conclusion != "failure" ||
		!strings.Contains(request.Output.Summary, "Canary GET /catalog returned HTTP 503 from "+candidate) ||
		!strings.Contains(request.Output.Summary, "Open rollout investigation and repair") {
		t.Fatalf("the GitHub check did not point to the original failed attempt: %+v", request)
	}
	restoration := "Waiting for GET /catalog from the restored predecessor " + predecessor
	if restored {
		restoration = "Restored predecessor GET /catalog returned HTTP 200 from " + predecessor
	}
	if !strings.Contains(request.Output.Summary, restoration) {
		t.Fatalf("the GitHub check lost the exact restoration state: %s", request.Output.Summary)
	}
	var generation int64
	if err := f.pool.QueryRow(t.Context(), "SELECT generation FROM github_check_updates WHERE deployment_id=$1", candidate).Scan(&generation); err != nil {
		t.Fatal(err)
	}
	return generation
}

type savedPreviewCheckToken struct{}

func (savedPreviewCheckToken) ExchangeInstallationToken(_ context.Context, id int64) (string, time.Time, error) {
	if id != 77 {
		return "", time.Time{}, fmt.Errorf("unexpected installation %d", id)
	}
	return "fixture-check-token", time.Now().Add(time.Hour), nil
}

type savedPreviewCheckFixture struct {
	repository string
	creates    int
	latest     struct {
		Status, Conclusion string
		DetailsURL         string `json:"details_url"`
		Output             struct{ Summary string }
	}
}

func (f *savedPreviewCheckFixture) Do(r *http.Request) (*http.Response, error) {
	prefix := "/repos/" + f.repository
	if r.URL.Host != "api.github.com" || r.Header.Get("Authorization") != "Bearer fixture-check-token" {
		return nil, fmt.Errorf("unexpected check connection")
	}
	reply := func(status int, body string) (*http.Response, error) {
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	}
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, prefix+"/commits/") && strings.HasSuffix(r.URL.Path, "/check-runs") {
		return reply(http.StatusOK, `{"total_count":0,"check_runs":[]}`)
	}
	switch r.Method + " " + r.URL.Path {
	case "POST " + prefix + "/check-runs":
		f.creates++
	case "PATCH " + prefix + "/check-runs/301":
	default:
		return nil, fmt.Errorf("unexpected check request %s %s", r.Method, r.URL.Path)
	}
	if err := json.NewDecoder(r.Body).Decode(&f.latest); err != nil {
		return nil, err
	}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		status = http.StatusCreated
	}
	return reply(status, `{"id":301}`)
}

func (f *savedPreviewDeliveryFixture) receiveOnce(t *testing.T, want state.AppWebhookDeliveryStatus) (savedPreviewDeliveryRequest, api.RolloutInvestigationReadyWebhookPayload) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	dispatcher := webhook.NewDispatcher(f.store, nil, slog.New(slog.NewTextHandler(io.Discard, nil))).WithTick(20 * time.Millisecond).
		WithBackoffs(map[state.AppWebhookRetryPolicy][]time.Duration{state.AppWebhookRetryDefault: {time.Minute}})
	dispatcher.IdentityLoader = func() []*agekey.Identity { return []*agekey.Identity{f.identity} }
	dispatcher.HTTPClient = f.receiver.Client()
	done := make(chan error, 1)
	go func() { done <- dispatcher.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	}()
	var raw savedPreviewDeliveryRequest
	select {
	case raw = <-f.received:
	case <-time.After(15 * time.Second):
		t.Fatal("no saved-preview investigation delivery")
	}
	deliveryID := raw.header.Get("X-Faas-Delivery-Id")
	timestamp, err := strconv.ParseInt(raw.header.Get("X-Faas-Webhook-Timestamp"), 10, 64)
	signature := strings.TrimPrefix(raw.header.Get("X-Faas-Webhook-Signature"), "sha256=")
	var wire struct {
		ID, Type string
		Data     api.RolloutInvestigationReadyWebhookPayload
	}
	if deliveryID == "" || err != nil || webhookout.NewSigner([]byte(f.secret)).Verify(timestamp, deliveryID, raw.body, signature) != nil ||
		json.Unmarshal(raw.body, &wire) != nil || wire.ID != deliveryID || wire.Type != api.RolloutInvestigationReadyWebhookEvent {
		t.Fatalf("invalid signed investigation event: %s", raw.body)
	}
	// Wait for the dispatcher to record the outcome before restarting it.
	deadline := time.Now().Add(10 * time.Second)
	for {
		var status state.AppWebhookDeliveryStatus
		err := f.pool.QueryRow(t.Context(), "SELECT status FROM app_webhook_deliveries WHERE id=$1", deliveryID).Scan(&status)
		if err == nil && status == want {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("dispatcher did not record %s: status %s (%v)", want, status, err)
		}
		time.Sleep(25 * time.Millisecond)
	}
	return raw, wire.Data
}

func (f *savedPreviewDeliveryFixture) retry(t *testing.T, first savedPreviewDeliveryRequest) api.RolloutInvestigationReadyWebhookPayload {
	t.Helper()
	deliveryID := first.header.Get("X-Faas-Delivery-Id")
	if _, err := f.pool.Exec(t.Context(), "UPDATE app_webhook_deliveries SET next_attempt_at=clock_timestamp() WHERE id=$1 AND status='pending'", deliveryID); err != nil {
		t.Fatal(err)
	}
	second, payload := f.receiveOnce(t, state.AppWebhookDeliverySucceeded)
	if !bytes.Equal(first.body, second.body) || second.header.Get("X-Faas-Delivery-Id") != deliveryID {
		t.Fatal("restarting delivery changed the investigation event")
	}
	return payload
}
