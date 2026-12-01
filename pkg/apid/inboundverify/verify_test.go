package inboundverify_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/apid/inboundverify"
)

const tolerance = 5 * time.Minute

func sign(key, message []byte) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(message)
	return mac.Sum(nil)
}

func header(pairs ...string) http.Header {
	h := http.Header{}
	for i := 0; i < len(pairs); i += 2 {
		h.Set(pairs[i], pairs[i+1])
	}
	return h
}

// TestStandardWebhooksReferenceVector checks the signature example the
// Standard Webhooks reference libraries test against.
func TestStandardWebhooksReferenceVector(t *testing.T) {
	const secret = "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"
	body := []byte(`{"test": 2432232314}`)
	h := header("webhook-id", "msg_p5jXN8AQM9LWM0D4loKWxJek", "webhook-timestamp", "1614265330",
		"webhook-signature", "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE=")
	_, err := inboundverify.Verify(inboundverify.ProviderStandardWebhooks, h, body, []string{secret}, time.Unix(1614265330, 0), tolerance)
	// The vector's payload has no type, so it verifies and is then refused
	// as a request error, not as a bad signature.
	var reqErr *inboundverify.RequestError
	if !errors.As(err, &reqErr) {
		t.Fatalf("reference vector: err = %v, want a RequestError for the missing type (signature must verify)", err)
	}
}

func TestStandardWebhooks(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	secret := "whsec_" + base64.StdEncoding.EncodeToString(key)
	other := "whsec_" + base64.StdEncoding.EncodeToString([]byte("fedcba9876543210fedcba9876543210"))
	now := time.Unix(1_800_000_000, 0)
	body := []byte(`{"type":"invoice.paid","data":{"id":"in_1"}}`)
	ts := strconv.FormatInt(now.Unix(), 10)
	sig := func(id, ts string, body []byte) string {
		return "v1," + base64.StdEncoding.EncodeToString(sign(key, []byte(id+"."+ts+"."+string(body))))
	}
	cases := []struct {
		name    string
		headers http.Header
		body    []byte
		secrets []string
		want    inboundverify.Event
		wantErr string // "", "signature", "request"
	}{
		{name: "valid", headers: header("webhook-id", "msg_1", "webhook-timestamp", ts, "webhook-signature", sig("msg_1", ts, body)),
			body: body, secrets: []string{secret}, want: inboundverify.Event{ID: "msg_1", Type: "invoice.paid"}},
		{name: "svix headers", headers: header("svix-id", "msg_2", "svix-timestamp", ts, "svix-signature", sig("msg_2", ts, body)),
			body: body, secrets: []string{secret}, want: inboundverify.Event{ID: "msg_2", Type: "invoice.paid"}},
		{name: "second of several signatures", headers: header("webhook-id", "msg_3", "webhook-timestamp", ts, "webhook-signature", "v1,AAAA v2,x "+sig("msg_3", ts, body)),
			body: body, secrets: []string{secret}, want: inboundverify.Event{ID: "msg_3", Type: "invoice.paid"}},
		{name: "previous secret during rotation", headers: header("webhook-id", "msg_4", "webhook-timestamp", ts, "webhook-signature", sig("msg_4", ts, body)),
			body: body, secrets: []string{other, secret}, want: inboundverify.Event{ID: "msg_4", Type: "invoice.paid"}},
		{name: "wrong secret", headers: header("webhook-id", "msg_5", "webhook-timestamp", ts, "webhook-signature", sig("msg_5", ts, body)),
			body: body, secrets: []string{other}, wantErr: "signature"},
		{name: "tampered body", headers: header("webhook-id", "msg_6", "webhook-timestamp", ts, "webhook-signature", sig("msg_6", ts, body)),
			body: []byte(`{"type":"invoice.paid","data":{"id":"in_2"}}`), secrets: []string{secret}, wantErr: "signature"},
		{name: "stale timestamp", headers: header("webhook-id", "msg_7", "webhook-timestamp", "1799999000", "webhook-signature", sig("msg_7", "1799999000", body)),
			body: body, secrets: []string{secret}, wantErr: "request"},
		{name: "missing id", headers: header("webhook-timestamp", ts, "webhook-signature", sig("", ts, body)),
			body: body, secrets: []string{secret}, wantErr: "request"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := inboundverify.Verify(inboundverify.ProviderStandardWebhooks, c.headers, c.body, c.secrets, now, tolerance)
			checkResult(t, got, err, c.want, c.wantErr)
		})
	}
}

func TestGitHub(t *testing.T) {
	const secret = "It's a Secret to Everybody"
	body := []byte(`{"action":"opened","number":1}`)
	sig := "sha256=" + hex.EncodeToString(sign([]byte(secret), body))
	cases := []struct {
		name    string
		headers http.Header
		body    []byte
		want    inboundverify.Event
		wantErr string
	}{
		{name: "with action", headers: header("X-Hub-Signature-256", sig, "X-GitHub-Delivery", "72d3162e-cc78-11e3-81ab-4c9367dc0958", "X-GitHub-Event", "pull_request"),
			body: body, want: inboundverify.Event{ID: inboundverify.PayloadEventID("pull_request.opened", body), Type: "pull_request.opened", DeliveryID: "72d3162e-cc78-11e3-81ab-4c9367dc0958"}},
		{name: "without action", headers: header("X-Hub-Signature-256", "sha256="+hex.EncodeToString(sign([]byte(secret), []byte(`{"ref":"main"}`))), "X-GitHub-Delivery", "d-2", "X-GitHub-Event", "push"),
			body: []byte(`{"ref":"main"}`), want: inboundverify.Event{ID: inboundverify.PayloadEventID("push", []byte(`{"ref":"main"}`)), Type: "push", DeliveryID: "d-2"}},
		{name: "sha1 only", headers: header("X-Hub-Signature", "sha1=abc", "X-GitHub-Delivery", "d-3", "X-GitHub-Event", "push"),
			body: body, wantErr: "signature"},
		{name: "wrong signature", headers: header("X-Hub-Signature-256", "sha256="+hex.EncodeToString(sign([]byte("other"), body)), "X-GitHub-Delivery", "d-4", "X-GitHub-Event", "push"),
			body: body, wantErr: "signature"},
		{name: "missing delivery", headers: header("X-Hub-Signature-256", sig, "X-GitHub-Event", "push"),
			body: body, wantErr: "request"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := inboundverify.Verify(inboundverify.ProviderGitHub, c.headers, c.body, []string{secret}, time.Now(), tolerance)
			checkResult(t, got, err, c.want, c.wantErr)
		})
	}
}

func TestShopify(t *testing.T) {
	const secret = "shpss_client_secret"
	body := []byte(`{"id":820982911946154508}`)
	sig := base64.StdEncoding.EncodeToString(sign([]byte(secret), body))
	cases := []struct {
		name    string
		headers http.Header
		want    inboundverify.Event
		wantErr string
	}{
		{name: "valid", headers: header("X-Shopify-Hmac-Sha256", sig, "X-Shopify-Webhook-Id", "b54557e4-bdd9-4b37-8a5f-bf7d70bcd043", "X-Shopify-Topic", "orders/create"),
			want: inboundverify.Event{ID: inboundverify.PayloadEventID("orders.create", body), Type: "orders.create", DeliveryID: "b54557e4-bdd9-4b37-8a5f-bf7d70bcd043"}},
		{name: "hex signature refused", headers: header("X-Shopify-Hmac-Sha256", hex.EncodeToString(sign([]byte(secret), body)), "X-Shopify-Webhook-Id", "w-2", "X-Shopify-Topic", "orders/create"),
			wantErr: "signature"},
		{name: "missing topic", headers: header("X-Shopify-Hmac-Sha256", sig, "X-Shopify-Webhook-Id", "w-3"),
			wantErr: "request"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := inboundverify.Verify(inboundverify.ProviderShopify, c.headers, body, []string{secret}, time.Now(), tolerance)
			checkResult(t, got, err, c.want, c.wantErr)
		})
	}
}

// TestPayloadEventIDIgnoresDeliveryID pins the replay rule for providers that
// sign only the body: a resend under a fresh delivery id keeps the event id,
// while a different body or event type does not.
func TestPayloadEventIDIgnoresDeliveryID(t *testing.T) {
	const secret = "gh-secret"
	body := []byte(`{"ref":"main"}`)
	sig := "sha256=" + hex.EncodeToString(sign([]byte(secret), body))
	first, err := inboundverify.Verify(inboundverify.ProviderGitHub, header("X-Hub-Signature-256", sig, "X-GitHub-Delivery", "d-1", "X-GitHub-Event", "push"), body, []string{secret}, time.Now(), tolerance)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := inboundverify.Verify(inboundverify.ProviderGitHub, header("X-Hub-Signature-256", sig, "X-GitHub-Delivery", "d-attacker", "X-GitHub-Event", "push"), body, []string{secret}, time.Now(), tolerance)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != replay.ID || first.DeliveryID == replay.DeliveryID {
		t.Fatalf("replay under a new delivery id = %+v, first = %+v; want the same ID and distinct delivery ids", replay, first)
	}
	if inboundverify.PayloadEventID("push", []byte(`{"ref":"dev"}`)) == first.ID || inboundverify.PayloadEventID("create", body) == first.ID {
		t.Fatal("a different body or event type must give a different event id")
	}
}

func TestValidateSecret(t *testing.T) {
	cases := []struct {
		provider, secret string
		ok               bool
	}{
		{inboundverify.ProviderStandardWebhooks, "whsec_" + base64.StdEncoding.EncodeToString(make([]byte, 24)), true},
		{inboundverify.ProviderStandardWebhooks, base64.StdEncoding.EncodeToString(make([]byte, 32)), true},
		{inboundverify.ProviderStandardWebhooks, "whsec_" + base64.StdEncoding.EncodeToString(make([]byte, 16)), false},
		{inboundverify.ProviderStandardWebhooks, "whsec_not base64!", false},
		{inboundverify.ProviderGitHub, "anything", true},
		{inboundverify.ProviderShopify, "anything", true},
	}
	for _, c := range cases {
		if err := inboundverify.ValidateSecret(c.provider, c.secret); (err == nil) != c.ok {
			t.Errorf("ValidateSecret(%s, %q) = %v, want ok=%v", c.provider, c.secret, err, c.ok)
		}
	}
}

func checkResult(t *testing.T, got inboundverify.Event, err error, want inboundverify.Event, wantErr string) {
	t.Helper()
	var reqErr *inboundverify.RequestError
	switch wantErr {
	case "":
		if err != nil || got != want {
			t.Fatalf("got %+v, %v; want %+v", got, err, want)
		}
	case "signature":
		if !errors.Is(err, inboundverify.ErrBadSignature) {
			t.Fatalf("err = %v, want ErrBadSignature", err)
		}
	case "request":
		if !errors.As(err, &reqErr) {
			t.Fatalf("err = %v, want a RequestError", err)
		}
	}
}
