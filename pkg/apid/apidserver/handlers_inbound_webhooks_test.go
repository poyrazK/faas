package apidserver_test

// ADR-212 acceptance tests for signature-verified, durable-before-202 inbound
// webhook ingress and deterministic provider-retry deduplication.

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	stripex "github.com/onebox-faas/faas/pkg/billing/stripe"
	"github.com/onebox-faas/faas/pkg/exclusivework"
	"github.com/onebox-faas/faas/pkg/state"
)

const inboundWebhookTestSecret = "whsec_inbound_test"
const genericInboundWebhookTestSecret = "generic_hmac_test_secret_material_32bytes_min"

func mustCreateInboundWebhook(t *testing.T, e apidserver.TestEnv, slug string) api.InboundWebhookEndpointResponse {
	t.Helper()
	rec := e.Do(t, http.MethodPost, "/v1/apps/"+slug+"/inbound-webhooks", api.CreateInboundWebhookEndpointRequest{
		Name:          "stripe-primary",
		Provider:      "stripe",
		SigningSecret: inboundWebhookTestSecret,
		DeliveryPath:  "/internal/stripe",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create inbound webhook status %d: %s", rec.Code, rec.Body.String())
	}
	var endpoint api.InboundWebhookEndpointResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &endpoint); err != nil {
		t.Fatalf("decode inbound webhook endpoint: %v", err)
	}
	if endpoint.EndpointURL == "" {
		t.Fatal("create response omitted one-time endpoint_url")
	}
	return endpoint
}

func mustCreateGenericInboundWebhook(t *testing.T, e apidserver.TestEnv, slug string) api.InboundWebhookEndpointResponse {
	t.Helper()
	rec := e.Do(t, http.MethodPost, "/v1/apps/"+slug+"/inbound-webhooks", api.CreateInboundWebhookEndpointRequest{
		Name: "generic-primary", Provider: "generic", SigningSecret: genericInboundWebhookTestSecret,
		DeliveryPath: "/internal/generic",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create generic inbound webhook status %d: %s", rec.Code, rec.Body.String())
	}
	var endpoint api.InboundWebhookEndpointResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &endpoint); err != nil {
		t.Fatalf("decode generic inbound webhook endpoint: %v", err)
	}
	if endpoint.EndpointURL == "" || endpoint.Provider != "generic" {
		t.Fatalf("create response omitted generic endpoint metadata: %#v", endpoint)
	}
	return endpoint
}

func postStripeInboundWebhook(t *testing.T, e apidserver.TestEnv, endpointURL string, body []byte, secret string) *httptest.ResponseRecorder {
	t.Helper()
	u, err := url.Parse(endpointURL)
	if err != nil {
		t.Fatalf("parse endpoint URL: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, u.Path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Stripe-Signature", stripex.SignForTest(body, secret, time.Now()))
	rec := httptest.NewRecorder()
	(*e.H()).ServeHTTP(rec, req)
	return rec
}

func genericInboundWebhookSignature(body []byte, secret, eventID, eventType string, timestamp time.Time) string {
	stamp := strconv.FormatInt(timestamp.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(stamp + "\n" + eventID + "\n" + eventType + "\n"))
	_, _ = mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func postGenericInboundWebhook(t *testing.T, e apidserver.TestEnv, endpointURL string, body []byte, secret, eventID, eventType string, timestamp time.Time) *httptest.ResponseRecorder {
	t.Helper()
	u, err := url.Parse(endpointURL)
	if err != nil {
		t.Fatalf("parse endpoint URL: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, u.Path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(api.InboundWebhookEventIDHeader, eventID)
	req.Header.Set(api.InboundWebhookEventTypeHeader, eventType)
	req.Header.Set(api.InboundWebhookTimestampHeader, strconv.FormatInt(timestamp.Unix(), 10))
	req.Header.Set(api.InboundWebhookSignatureHeader, genericInboundWebhookSignature(body, secret, eventID, eventType, timestamp))
	rec := httptest.NewRecorder()
	(*e.H()).ServeHTTP(rec, req)
	return rec
}

func TestGenericInboundWebhookVerifiesFreshMetadataAndDeduplicates(t *testing.T) {
	e := setupWebhookTest(t, api.PlanPro)
	appID := apidserver.MustSeedApp(t, e, "inbound-generic")
	weak := e.Do(t, http.MethodPost, "/v1/apps/inbound-generic/inbound-webhooks", api.CreateInboundWebhookEndpointRequest{
		Name: "weak-secret", Provider: "generic", SigningSecret: "too-short",
	}, nil)
	if weak.Code != http.StatusBadRequest {
		t.Fatalf("short generic secret=%d %s", weak.Code, weak.Body.String())
	}
	endpoint := mustCreateGenericInboundWebhook(t, e, "inbound-generic")
	weakSecret := "too-short"
	weakRotation := e.Do(t, http.MethodPatch, "/v1/apps/inbound-generic/inbound-webhooks/"+endpoint.ID, api.UpdateInboundWebhookEndpointRequest{
		SigningSecret: &weakSecret,
	}, nil)
	if weakRotation.Code != http.StatusBadRequest {
		t.Fatalf("short generic secret rotation=%d %s", weakRotation.Code, weakRotation.Body.String())
	}
	body := []byte(`{"order_id":"ord_1","amount":42}`)
	timestamp := time.Now().UTC()
	tampered := postGenericInboundWebhook(t, e, endpoint.EndpointURL, body, "wrong-signing-secret", "evt_generic_tampered", "order.paid", timestamp)
	if tampered.Code != http.StatusBadRequest {
		t.Fatalf("tampered generic signature=%d %s", tampered.Code, tampered.Body.String())
	}
	// prod 2026-11-20: the generic refusal named the Stripe-Signature header.
	if body := tampered.Body.String(); strings.Contains(body, "Stripe") || !strings.Contains(body, "X-Gregale-Signature") {
		t.Fatalf("tampered generic signature detail = %s", body)
	}
	first := postGenericInboundWebhook(t, e, endpoint.EndpointURL, body, genericInboundWebhookTestSecret, "evt_generic_1", "order.paid", timestamp)
	if first.Code != http.StatusAccepted {
		t.Fatalf("first generic ingress status %d: %s", first.Code, first.Body.String())
	}
	var receipt api.InboundWebhookReceiptResponse
	if err := json.Unmarshal(first.Body.Bytes(), &receipt); err != nil {
		t.Fatal(err)
	}
	invocation, err := (*e.Store()).InvocationByID(t.Context(), receipt.ReceiptID)
	if err != nil || invocation.AppID != appID || !bytes.Equal(invocation.Payload, body) {
		t.Fatalf("generic delivery not durably stored: invocation=%+v err=%v", invocation, err)
	}
	var storedHeaders map[string]string
	if err := json.Unmarshal(invocation.Headers, &storedHeaders); err != nil || storedHeaders["x-gregale-webhook-event-id"] != "evt_generic_1" || storedHeaders["x-gregale-webhook-event-type"] != "order.paid" || storedHeaders["x-gregale-webhook-provider"] != "generic" {
		t.Fatalf("verified generic event metadata missing: headers=%#v err=%v", storedHeaders, err)
	}
	duplicate := postGenericInboundWebhook(t, e, endpoint.EndpointURL, body, genericInboundWebhookTestSecret, "evt_generic_1", "order.paid", timestamp)
	var duplicateReceipt api.InboundWebhookReceiptResponse
	if duplicate.Code != http.StatusAccepted || json.Unmarshal(duplicate.Body.Bytes(), &duplicateReceipt) != nil || !duplicateReceipt.Duplicate || duplicateReceipt.ReceiptID != receipt.ReceiptID {
		t.Fatalf("generic retry=%d %s", duplicate.Code, duplicate.Body.String())
	}
	changed := postGenericInboundWebhook(t, e, endpoint.EndpointURL, []byte(`{"order_id":"ord_1","amount":43}`), genericInboundWebhookTestSecret, "evt_generic_1", "order.paid", timestamp)
	if changed.Code != http.StatusConflict {
		t.Fatalf("changed event identity=%d %s, want conflict", changed.Code, changed.Body.String())
	}
	stale := postGenericInboundWebhook(t, e, endpoint.EndpointURL, body, genericInboundWebhookTestSecret, "evt_generic_stale", "order.paid", time.Now().Add(-apidserver.InboundWebhookSignatureTolerance-time.Second))
	if stale.Code != http.StatusBadRequest {
		t.Fatalf("stale signature=%d %s", stale.Code, stale.Body.String())
	}
	changedMetadata := postGenericInboundWebhook(t, e, endpoint.EndpointURL, body, genericInboundWebhookTestSecret, "evt_generic_1", "order.refunded", timestamp)
	if changedMetadata.Code != http.StatusConflict {
		t.Fatalf("changed event type identity=%d %s", changedMetadata.Code, changedMetadata.Body.String())
	}
}

func TestInboundWebhookAcceptsDurablyAndDeduplicatesProviderRetries(t *testing.T) {
	e := setupWebhookTest(t, api.PlanPro)
	appID := apidserver.MustSeedApp(t, e, "inbound-stripe")
	retryPolicy := []byte(`{"max_attempts":20,"base_seconds":2,"max_seconds":30}`)
	if _, err := (*e.Store()).UpdateApp(t.Context(), appID, state.UpdateAppParams{RetryPolicyJSON: &retryPolicy, SetRetryPolicy: true}); err != nil {
		t.Fatalf("set app retry policy: %v", err)
	}
	endpoint := mustCreateInboundWebhook(t, e, "inbound-stripe")
	body := []byte(`{"id":"evt_sleeping_app","object":"event","type":"checkout.session.completed"}`)

	first := postStripeInboundWebhook(t, e, endpoint.EndpointURL, body, inboundWebhookTestSecret)
	if first.Code != http.StatusAccepted {
		t.Fatalf("first ingress status %d: %s", first.Code, first.Body.String())
	}
	var receipt api.InboundWebhookReceiptResponse
	if err := json.Unmarshal(first.Body.Bytes(), &receipt); err != nil {
		t.Fatalf("decode first receipt: %v", err)
	}
	if receipt.Duplicate {
		t.Fatal("first delivery marked duplicate")
	}
	wantReceiptID := uuid.NewSHA1(uuid.NameSpaceURL, []byte("gregale:inbound-webhook:"+endpoint.ID+"\x00evt_sleeping_app")).String()
	if receipt.ReceiptID != wantReceiptID {
		t.Fatalf("receipt_id = %q, want %q", receipt.ReceiptID, wantReceiptID)
	}

	// A 202 is emitted only after EnqueueInvocation has returned its committed
	// durable row. This lookup therefore pins the acknowledgement boundary.
	invocation, err := (*e.Store()).InvocationByID(t.Context(), receipt.ReceiptID)
	if err != nil {
		t.Fatalf("202 returned without durable invocation: %v", err)
	}
	if invocation.AppID != appID || invocation.State != state.InvocationPending || invocation.Source != state.InvocationInboundWebhook {
		t.Fatalf("unexpected durable invocation: %#v", invocation)
	}
	if invocation.Method != http.MethodPost || invocation.Path != "/internal/stripe" || !bytes.Equal(invocation.Payload, body) {
		t.Fatalf("delivery envelope mismatch: method=%q path=%q payload=%s", invocation.Method, invocation.Path, invocation.Payload)
	}
	var persistedRetryPolicy api.RetryPolicyDTO
	if err := json.Unmarshal(invocation.RetryPolicyJSON, &persistedRetryPolicy); err != nil {
		t.Fatalf("decode persisted retry policy: %v", err)
	}
	wantMaxAttempts := api.MustLimitsFor(api.PlanPro).MaxQueueAttempts
	if persistedRetryPolicy.MaxAttempts != wantMaxAttempts || persistedRetryPolicy.BaseSeconds != 2 || persistedRetryPolicy.MaxSeconds != 30 {
		t.Fatalf("retry policy = %+v, want app default capped to plan max attempts %d", persistedRetryPolicy, wantMaxAttempts)
	}
	var headers map[string]string
	if err := json.Unmarshal(invocation.Headers, &headers); err != nil {
		t.Fatalf("decode stored headers: %v", err)
	}
	if headers["x-gregale-webhook-event-id"] != "evt_sleeping_app" || headers["x-gregale-webhook-provider"] != "stripe" {
		t.Fatalf("missing verification attestation headers: %#v", headers)
	}

	second := postStripeInboundWebhook(t, e, endpoint.EndpointURL, body, inboundWebhookTestSecret)
	if second.Code != http.StatusAccepted {
		t.Fatalf("retry ingress status %d: %s", second.Code, second.Body.String())
	}
	var duplicate api.InboundWebhookReceiptResponse
	if err := json.Unmarshal(second.Body.Bytes(), &duplicate); err != nil {
		t.Fatalf("decode retry receipt: %v", err)
	}
	if !duplicate.Duplicate || duplicate.ReceiptID != receipt.ReceiptID {
		t.Fatalf("retry receipt = %#v, want same id marked duplicate", duplicate)
	}
	due, err := (*e.Store()).ListDueInvocations(t.Context(), time.Now().Add(time.Second), 10)
	if err != nil {
		t.Fatalf("list due invocations: %v", err)
	}
	if len(due) != 1 {
		t.Fatalf("provider retry created %d durable deliveries, want 1", len(due))
	}
}

func TestInboundWebhookBindingSubmitsToManagedExclusiveLane(t *testing.T) {
	e := setupWebhookTest(t, api.PlanPro)
	appID := apidserver.MustSeedApp(t, e, "exclusive-inbound-stripe")
	app, err := (*e.Store()).AppByID(t.Context(), appID)
	if err != nil {
		t.Fatal(err)
	}
	endpoint := mustCreateInboundWebhook(t, e, "exclusive-inbound-stripe")
	owners := (*e.Store())
	if _, err := owners.UpsertExclusiveWorkPolicy(t.Context(), (*e.Acct()).ID, exclusivework.Policy{
		Name: "crm-sync", Scope: "account", MemberAppIDs: []string{appID}, Contention: "queue",
		LeaseSeconds: 5, MaxAttemptSeconds: 60,
	}); err != nil {
		t.Fatal(err)
	}
	bindings := (*e.Store())
	if _, err := bindings.UpsertExclusiveTriggerBinding(t.Context(), state.ExclusiveTriggerBinding{
		Source: "inbound_webhook", TriggerID: endpoint.ID, AccountID: (*e.Acct()).ID,
		PolicyName: "crm-sync", Key: json.RawMessage(`"customer:acme:crm-sync"`),
	}); err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"id":"evt_exclusive_sync","object":"event"}`)
	first := postStripeInboundWebhook(t, e, endpoint.EndpointURL, body, inboundWebhookTestSecret)
	if first.Code != http.StatusAccepted {
		t.Fatalf("exclusive webhook status %d: %s", first.Code, first.Body.String())
	}
	var receipt api.InboundWebhookReceiptResponse
	if err := json.Unmarshal(first.Body.Bytes(), &receipt); err != nil {
		t.Fatal(err)
	}
	operation, err := owners.ExclusiveOperationByID(t.Context(), (*e.Acct()).ID, receipt.ReceiptID)
	if err != nil || operation.AppID != app.ID || operation.State != "pending" {
		t.Fatalf("webhook was not durably admitted as an operation: op=%+v err=%v", operation, err)
	}
	var request api.InvokeRequest
	if err := json.Unmarshal(operation.Request, &request); err != nil || request.Path != "/internal/stripe" || !bytes.Equal(request.Payload, body) {
		t.Fatalf("exclusive webhook invocation mismatch: request=%+v decode=%v", request, err)
	}
	second := postStripeInboundWebhook(t, e, endpoint.EndpointURL, body, inboundWebhookTestSecret)
	var duplicate api.InboundWebhookReceiptResponse
	if err := json.Unmarshal(second.Body.Bytes(), &duplicate); err != nil {
		t.Fatal(err)
	}
	if second.Code != http.StatusAccepted || !duplicate.Duplicate || duplicate.ReceiptID != receipt.ReceiptID {
		t.Fatalf("provider retry did not replay same operation receipt: status=%d receipt=%+v", second.Code, duplicate)
	}
	if _, err := (*e.Store()).InvocationByID(t.Context(), receipt.ReceiptID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("exclusive webhook also created a legacy invocation: %v", err)
	}
}

func TestInboundWebhookRejectsBadSignatureWithoutDurableReceipt(t *testing.T) {
	e := setupWebhookTest(t, api.PlanHobby)
	apidserver.MustSeedApp(t, e, "inbound-bad-sig")
	endpoint := mustCreateInboundWebhook(t, e, "inbound-bad-sig")
	body := []byte(`{"id":"evt_untrusted","object":"event"}`)

	rec := postStripeInboundWebhook(t, e, endpoint.EndpointURL, body, "wrong-secret")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad signature status %d: %s", rec.Code, rec.Body.String())
	}
	receiptID := uuid.NewSHA1(uuid.NameSpaceURL, []byte("gregale:inbound-webhook:"+endpoint.ID+"\x00evt_untrusted")).String()
	if _, err := (*e.Store()).InvocationByID(t.Context(), receiptID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("bad signature created durable receipt: %v", err)
	}
}

func TestInboundWebhookManagementRotatesSecretAndPreservesOneTimeURL(t *testing.T) {
	e := setupWebhookTest(t, api.PlanPro)
	apidserver.MustSeedApp(t, e, "inbound-manage")
	endpoint := mustCreateInboundWebhook(t, e, "inbound-manage")

	list := e.Do(t, http.MethodGet, "/v1/apps/inbound-manage/inbound-webhooks", nil, nil)
	if list.Code != http.StatusOK {
		t.Fatalf("list status %d: %s", list.Code, list.Body.String())
	}
	var endpoints []api.InboundWebhookEndpointResponse
	if err := json.Unmarshal(list.Body.Bytes(), &endpoints); err != nil || len(endpoints) != 1 {
		t.Fatalf("list response = %#v, %v", endpoints, err)
	}
	if endpoints[0].EndpointURL != "" || endpoints[0].SigningSecretMasked != api.AppWebhookSecretMasked {
		t.Fatalf("list leaked write-only fields: %#v", endpoints[0])
	}

	newSecret := "whsec_rotated"
	newPath := "/hooks/stripe-v2"
	patch := e.Do(t, http.MethodPatch, "/v1/apps/inbound-manage/inbound-webhooks/"+endpoint.ID, api.UpdateInboundWebhookEndpointRequest{
		SigningSecret: &newSecret,
		DeliveryPath:  &newPath,
	}, nil)
	if patch.Code != http.StatusOK {
		t.Fatalf("patch status %d: %s", patch.Code, patch.Body.String())
	}

	// During the rotation's overlap (ADR-20261101093517) a provider still
	// signing with the replaced secret verifies.
	overlap := postStripeInboundWebhook(t, e, endpoint.EndpointURL, []byte(`{"id":"evt_overlap","object":"event"}`), inboundWebhookTestSecret)
	if overlap.Code != http.StatusAccepted {
		t.Fatalf("replaced signing secret during the overlap status %d: %s", overlap.Code, overlap.Body.String())
	}
	body := []byte(`{"id":"evt_rotated","object":"event"}`)
	accepted := postStripeInboundWebhook(t, e, endpoint.EndpointURL, body, newSecret)
	if accepted.Code != http.StatusAccepted {
		t.Fatalf("rotated signing secret status %d: %s", accepted.Code, accepted.Body.String())
	}
	var receipt api.InboundWebhookReceiptResponse
	if err := json.Unmarshal(accepted.Body.Bytes(), &receipt); err != nil {
		t.Fatalf("decode rotated receipt: %v", err)
	}
	invocation, err := (*e.Store()).InvocationByID(t.Context(), receipt.ReceiptID)
	if err != nil || invocation.Path != newPath {
		t.Fatalf("rotated delivery path = %q, %v", invocation.Path, err)
	}

	// Rotating again with the clock past the overlap stamps a window that
	// has already ended: the secret it replaced no longer verifies, and the
	// first one is gone.
	thirdSecret := "whsec_rotated_again"
	wallClock := *apidserver.TimeNow
	t.Cleanup(func() { *apidserver.TimeNow = wallClock })
	*apidserver.TimeNow = func() time.Time {
		return wallClock().Add(-api.WebhookSecretRotationOverlap - time.Hour)
	}
	again := e.Do(t, http.MethodPatch, "/v1/apps/inbound-manage/inbound-webhooks/"+endpoint.ID, api.UpdateInboundWebhookEndpointRequest{
		SigningSecret: &thirdSecret,
	}, nil)
	*apidserver.TimeNow = wallClock
	if again.Code != http.StatusOK {
		t.Fatalf("second rotation status %d: %s", again.Code, again.Body.String())
	}
	for _, stale := range []string{newSecret, inboundWebhookTestSecret} {
		rec := postStripeInboundWebhook(t, e, endpoint.EndpointURL, []byte(`{"id":"evt_stale","object":"event"}`), stale)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("secret %q after its overlap status %d: %s", stale, rec.Code, rec.Body.String())
		}
	}
	if rec := postStripeInboundWebhook(t, e, endpoint.EndpointURL, []byte(`{"id":"evt_third","object":"event"}`), thirdSecret); rec.Code != http.StatusAccepted {
		t.Fatalf("current signing secret status %d: %s", rec.Code, rec.Body.String())
	}

	deleted := e.Do(t, http.MethodDelete, "/v1/apps/inbound-manage/inbound-webhooks/"+endpoint.ID, nil, nil)
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("delete status %d: %s", deleted.Code, deleted.Body.String())
	}
	missing := postStripeInboundWebhook(t, e, endpoint.EndpointURL, []byte(`{"id":"evt_after_delete"}`), newSecret)
	if missing.Code != http.StatusNotFound {
		t.Fatalf("deleted endpoint ingress status %d: %s", missing.Code, missing.Body.String())
	}
}

func TestInboundWebhookCreateFreePlanGate(t *testing.T) {
	e := setupWebhookTest(t, api.PlanFree)
	apidserver.MustSeedApp(t, e, "inbound-free")
	rec := e.Do(t, http.MethodPost, "/v1/apps/inbound-free/inbound-webhooks", api.CreateInboundWebhookEndpointRequest{
		Name: "stripe", Provider: "stripe", SigningSecret: inboundWebhookTestSecret,
	}, nil)
	if rec.Code != http.StatusPaymentRequired {
		t.Fatalf("free plan status %d: %s", rec.Code, rec.Body.String())
	}
}

// TestInboundWebhookRefusedForInactiveAccountOrDeletedApp — the public
// ingress route has no account credential, so no account-status gate ran:
// a suspended account kept accepting deliveries into invocations that
// could never run, and a deleted app kept its endpoint. A suspended
// account now answers 402 (providers retry) and writes no receipt.
func TestInboundWebhookRefusedForInactiveAccountOrDeletedApp(t *testing.T) {
	e := setupWebhookTest(t, api.PlanPro)
	appID := apidserver.MustSeedApp(t, e, "inbound-gated")
	endpoint := mustCreateInboundWebhook(t, e, "inbound-gated")
	body := []byte(`{"id":"evt_suspended","object":"event","type":"invoice.paid"}`)

	if err := (*e.Store()).UpdateAccountStatus(t.Context(), (*e.Acct()).ID, state.AccountSuspended); err != nil {
		t.Fatal(err)
	}
	rec := postStripeInboundWebhook(t, e, endpoint.EndpointURL, body, inboundWebhookTestSecret)
	if rec.Code != http.StatusPaymentRequired {
		t.Fatalf("suspended account ingress = %d %s, want 402", rec.Code, rec.Body)
	}
	if due, err := (*e.Store()).ListDueInvocations(t.Context(), time.Now().Add(time.Second), 10); err != nil || len(due) != 0 {
		t.Fatalf("suspended account got %d durable deliveries (err %v), want 0", len(due), err)
	}

	if err := (*e.Store()).UpdateAccountStatus(t.Context(), (*e.Acct()).ID, state.AccountActive); err != nil {
		t.Fatal(err)
	}
	if rec := postStripeInboundWebhook(t, e, endpoint.EndpointURL, body, inboundWebhookTestSecret); rec.Code != http.StatusAccepted {
		t.Fatalf("provider retry after reactivation = %d %s, want 202", rec.Code, rec.Body)
	}

	if _, err := (*e.Store()).ScheduleAppDeletion(t.Context(), appID, time.Now().Add(7*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	other := []byte(`{"id":"evt_after_delete","object":"event","type":"invoice.paid"}`)
	if rec := postStripeInboundWebhook(t, e, endpoint.EndpointURL, other, inboundWebhookTestSecret); rec.Code != http.StatusNotFound {
		t.Fatalf("deleted app ingress = %d %s, want 404", rec.Code, rec.Body)
	}
}

// An apid started without an age recipient refuses to seal the signing secret
// with 503; it must not panic the request (found by the native Operations run).
func TestInboundWebhookCreateWithoutRecipientIsUnavailable(t *testing.T) {
	e := setupWebhookTest(t, api.PlanPro)
	apidserver.MustSeedApp(t, e, "inbound-no-recipient")
	saved := *apidserver.SetSecretRecipient
	*apidserver.SetSecretRecipient = nil
	t.Cleanup(func() { *apidserver.SetSecretRecipient = saved })
	rec := e.Do(t, http.MethodPost, "/v1/apps/inbound-no-recipient/inbound-webhooks", api.CreateInboundWebhookEndpointRequest{
		Name: "stripe-primary", Provider: "stripe", SigningSecret: inboundWebhookTestSecret, DeliveryPath: "/internal/stripe",
	}, nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("create without recipient: HTTP %d %s, want 503", rec.Code, rec.Body.String())
	}
}

// Prod hunt r176: the refusal did not name the headers a sender must set.
func TestGenericInboundWebhookNamesItsHeaders(t *testing.T) {
	e := setupWebhookTest(t, api.PlanPro)
	apidserver.MustSeedApp(t, e, "inbound-headers")
	endpoint := mustCreateGenericInboundWebhook(t, e, "inbound-headers")
	rec := postGenericInboundWebhook(t, e, endpoint.EndpointURL, []byte(`{}`), genericInboundWebhookTestSecret, "", "order.created", time.Now().UTC())
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), api.InboundWebhookEventIDHeader) || !strings.Contains(rec.Body.String(), api.InboundWebhookEventTypeHeader) {
		t.Fatalf("missing event id = %d %s", rec.Code, rec.Body)
	}
}
