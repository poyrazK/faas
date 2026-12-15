package apidserver_test

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/apid/inboundverify"
)

func providerTestHMAC(key, message []byte) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(message)
	return mac.Sum(nil)
}

// TestInboundWebhookProvidersVerifyAndDeduplicate drives a Standard Webhooks,
// a GitHub and a Shopify endpoint through create, a bad signature, a good
// delivery and the provider's retry; a wrong secret is a 400 naming the
// provider's signature header.
func TestInboundWebhookProvidersVerifyAndDeduplicate(t *testing.T) {
	standardKey := []byte("standard-webhooks-test-key-32byte")
	standardSecret := "whsec_" + base64.StdEncoding.EncodeToString(standardKey)
	body := []byte(`{"type":"invoice.paid","action":"opened","id":7}`)
	now := time.Now()
	ts := strconv.FormatInt(now.Unix(), 10)

	cases := []struct {
		provider, secret, eventID, wantType string
		sign                                func(secret string) http.Header
	}{
		{
			provider: "standard_webhooks", secret: standardSecret, eventID: "msg_std_1", wantType: "invoice.paid",
			sign: func(secret string) http.Header {
				key := standardKey
				if secret != standardSecret {
					key = []byte(secret)
				}
				h := http.Header{}
				h.Set("webhook-id", "msg_std_1")
				h.Set("webhook-timestamp", ts)
				h.Set("webhook-signature", "v1,"+base64.StdEncoding.EncodeToString(providerTestHMAC(key, []byte("msg_std_1."+ts+"."+string(body)))))
				return h
			},
		},
		{
			provider: "github", secret: "github-webhook-secret", eventID: "f0c5a0e2-gh-1", wantType: "pull_request.opened",
			sign: func(secret string) http.Header {
				h := http.Header{}
				h.Set("X-GitHub-Delivery", "f0c5a0e2-gh-1")
				h.Set("X-GitHub-Event", "pull_request")
				h.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(providerTestHMAC([]byte(secret), body)))
				return h
			},
		},
		{
			provider: "shopify", secret: "shopify-client-secret", eventID: "shop-webhook-1", wantType: "orders.create",
			sign: func(secret string) http.Header {
				h := http.Header{}
				h.Set("X-Shopify-Webhook-Id", "shop-webhook-1")
				h.Set("X-Shopify-Topic", "orders/create")
				h.Set("X-Shopify-Shop-Domain", "gregale-test.myshopify.com")
				h.Set("X-Shopify-API-Version", "2026-10")
				h.Set("X-Shopify-Hmac-Sha256", base64.StdEncoding.EncodeToString(providerTestHMAC([]byte(secret), body)))
				return h
			},
		},
	}
	for _, c := range cases {
		t.Run(c.provider, func(t *testing.T) {
			e := setupWebhookTest(t, api.PlanPro)
			slug := "inbound-" + map[string]string{"standard_webhooks": "std", "github": "gh", "shopify": "shop"}[c.provider]
			appID := apidserver.MustSeedApp(t, e, slug)
			rec := e.Do(t, http.MethodPost, "/v1/apps/"+slug+"/inbound-webhooks", api.CreateInboundWebhookEndpointRequest{
				Name: "primary", Provider: c.provider, SigningSecret: c.secret, DeliveryPath: "/hooks",
			}, nil)
			if rec.Code != http.StatusCreated {
				t.Fatalf("create %s endpoint = %d %s", c.provider, rec.Code, rec.Body.String())
			}
			var endpoint api.InboundWebhookEndpointResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &endpoint); err != nil || endpoint.Provider != c.provider {
				t.Fatalf("create response = %s (%v)", rec.Body.String(), err)
			}

			bad := postProviderWebhook(t, e, endpoint.EndpointURL, body, c.sign("not-the-secret"))
			if bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), api.CodeInboundWebhookBadSignature) ||
				!strings.Contains(bad.Body.String(), inboundverify.SignatureHeader(c.provider)) {
				t.Fatalf("wrong secret = %d %s, want 400 naming %s", bad.Code, bad.Body.String(), inboundverify.SignatureHeader(c.provider))
			}
			first := postProviderWebhook(t, e, endpoint.EndpointURL, body, c.sign(c.secret))
			var receipt api.InboundWebhookReceiptResponse
			if first.Code != http.StatusAccepted || json.Unmarshal(first.Body.Bytes(), &receipt) != nil {
				t.Fatalf("signed delivery = %d %s, want 202", first.Code, first.Body.String())
			}
			invocation, err := (*e.Store()).InvocationByID(t.Context(), receipt.ReceiptID)
			if err != nil || invocation.AppID != appID || !bytes.Equal(invocation.Payload, body) {
				t.Fatalf("delivery not stored: invocation=%+v err=%v", invocation, err)
			}
			var headers map[string]string
			if err := json.Unmarshal(invocation.Headers, &headers); err != nil ||
				headers["x-gregale-webhook-event-id"] != c.eventID || headers["x-gregale-webhook-event-type"] != c.wantType ||
				headers["x-gregale-webhook-provider"] != c.provider {
				t.Fatalf("stored event metadata = %#v (%v), want id %s type %s", headers, err, c.eventID, c.wantType)
			}
			// A Shopify payload does not name its store, so the store and the
			// rest of Shopify's delivery metadata travel with the delivery;
			// the signature does not.
			wantProviderHeaders := map[string]string{}
			if c.provider == "shopify" {
				wantProviderHeaders = map[string]string{
					"x-gregale-webhook-shopify-shop-domain": "gregale-test.myshopify.com",
					"x-gregale-webhook-shopify-topic":       "orders/create",
					"x-gregale-webhook-shopify-api-version": "2026-10",
				}
			}
			for name, value := range headers {
				if _, want := wantProviderHeaders[name]; inboundverify.IsProviderDeliveryHeader(name) && !want {
					t.Fatalf("stored headers carry unexpected provider header %s=%q: %#v", name, value, headers)
				}
				if strings.Contains(strings.ToLower(name), "hmac") || strings.Contains(strings.ToLower(name), "signature") {
					t.Fatalf("stored headers carry the provider signature %s: %#v", name, headers)
				}
			}
			for name, value := range wantProviderHeaders {
				if headers[name] != value {
					t.Fatalf("stored header %s = %q, want %q (all: %#v)", name, headers[name], value, headers)
				}
			}
			retry := postProviderWebhook(t, e, endpoint.EndpointURL, body, c.sign(c.secret))
			var retryReceipt api.InboundWebhookReceiptResponse
			if retry.Code != http.StatusAccepted || json.Unmarshal(retry.Body.Bytes(), &retryReceipt) != nil || !retryReceipt.Duplicate || retryReceipt.ReceiptID != receipt.ReceiptID {
				t.Fatalf("retry = %d %s, want a duplicate of %s", retry.Code, retry.Body.String(), receipt.ReceiptID)
			}
		})
	}
}

func TestInboundWebhookStandardWebhooksRefusesMalformedSecret(t *testing.T) {
	e := setupWebhookTest(t, api.PlanPro)
	apidserver.MustSeedApp(t, e, "inbound-std-secret")
	rec := e.Do(t, http.MethodPost, "/v1/apps/inbound-std-secret/inbound-webhooks", api.CreateInboundWebhookEndpointRequest{
		Name: "primary", Provider: "standard_webhooks", SigningSecret: "whsec_short", DeliveryPath: "/hooks",
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed whsec secret = %d %s, want 400", rec.Code, rec.Body.String())
	}
}

func postProviderWebhook(t *testing.T, e apidserver.TestEnv, endpointURL string, body []byte, headers http.Header) *httptest.ResponseRecorder {
	t.Helper()
	u, err := url.Parse(endpointURL)
	if err != nil {
		t.Fatalf("parse endpoint URL: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, u.Path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for name, values := range headers {
		req.Header[name] = values
	}
	rec := httptest.NewRecorder()
	(*e.H()).ServeHTTP(rec, req)
	return rec
}
