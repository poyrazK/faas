// Package inboundverify checks the signatures of inbound webhook deliveries
// from providers that sign their own way: Standard Webhooks (and Svix, which
// it standardizes), GitHub and Shopify. apid's inbound webhook handler opens
// the endpoint's secrets and calls Verify; Stripe and Gregale's generic
// scheme stay in apidserver.
package inboundverify

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Providers this package verifies, as stored in inbound_webhook_endpoints.
const (
	ProviderStandardWebhooks = "standard_webhooks"
	ProviderGitHub           = "github"
	ProviderShopify          = "shopify"
)

// Standard Webhooks secrets are "whsec_" and the base64 of 24 to 64 random
// bytes (standardwebhooks.com, "Signature scheme").
const (
	standardSecretPrefix   = "whsec_"
	standardSecretMinBytes = 24
	standardSecretMaxBytes = 64
)

// Event is a verified delivery's identity: the id Gregale deduplicates on and
// the event type workflow bindings match.
type Event struct {
	ID   string
	Type string
}

// DeliveryHeaderPrefix starts every header that carries a verified delivery's
// metadata to the app. The gateway drops x-gregale-webhook-* from public
// requests, so a caller cannot send one to an app directly.
const DeliveryHeaderPrefix = "x-gregale-webhook-"

// maxDeliveryHeaderValue bounds a provider header value passed to the app.
const maxDeliveryHeaderValue = 255

// shopifyDeliveryHeaders are the Shopify headers an app needs besides the
// body. A Shopify payload does not name the store it came from (orders/create
// carries no shop), so an app installed on several stores reads the store
// from X-Shopify-Shop-Domain. The signature header is deliberately absent.
var shopifyDeliveryHeaders = []string{
	"X-Shopify-Shop-Domain", "X-Shopify-Topic", "X-Shopify-API-Version",
	"X-Shopify-Event-Id", "X-Shopify-Triggered-At",
}

// DeliveryHeaders returns the provider's own headers of a verified delivery
// that Gregale passes to the app, renamed under DeliveryHeaderPrefix:
// X-Shopify-Shop-Domain arrives as x-gregale-webhook-shopify-shop-domain.
// A value that is empty, longer than maxDeliveryHeaderValue or not printable
// ASCII is left out. Shopify signs only the body, so these values are what
// the sender put on the delivery, exactly as when Shopify calls an app
// directly.
func DeliveryHeaders(provider string, headers http.Header) map[string]string {
	if provider != ProviderShopify {
		return nil
	}
	out := make(map[string]string, len(shopifyDeliveryHeaders))
	for _, name := range shopifyDeliveryHeaders {
		value := strings.TrimSpace(headers.Get(name))
		if value == "" || len(value) > maxDeliveryHeaderValue || !printableASCII(value) {
			continue
		}
		out[DeliveryHeaderPrefix+strings.TrimPrefix(strings.ToLower(name), "x-")] = value
	}
	return out
}

// IsProviderDeliveryHeader reports whether name is one DeliveryHeaders sets.
func IsProviderDeliveryHeader(name string) bool {
	return strings.HasPrefix(strings.ToLower(name), DeliveryHeaderPrefix+"shopify-")
}

func printableASCII(value string) bool {
	for i := 0; i < len(value); i++ {
		if value[i] < 0x20 || value[i] > 0x7e {
			return false
		}
	}
	return true
}

// ErrBadSignature reports a delivery none of the secrets signed.
var ErrBadSignature = errors.New("inboundverify: signature does not verify")

// RequestError reports a delivery that is malformed or outside the
// timestamp window, so the sender can be told what to fix.
type RequestError struct{ Detail string }

func (e *RequestError) Error() string { return "inboundverify: " + e.Detail }

func requestError(format string, args ...any) error {
	return &RequestError{Detail: fmt.Sprintf(format, args...)}
}

// SignatureHeader names the header that carries provider's signature, for a
// refusal that tells the sender which one did not verify.
func SignatureHeader(provider string) string {
	switch provider {
	case ProviderStandardWebhooks:
		return "webhook-signature"
	case ProviderGitHub:
		return "X-Hub-Signature-256"
	case ProviderShopify:
		return "X-Shopify-Hmac-Sha256"
	}
	return ""
}

// Handles reports whether provider is one Verify checks.
func Handles(provider string) bool {
	switch provider {
	case ProviderStandardWebhooks, ProviderGitHub, ProviderShopify:
		return true
	}
	return false
}

// ValidateSecret checks a signing secret for provider when an endpoint is
// created or its secret rotated.
func ValidateSecret(provider, secret string) error {
	if provider != ProviderStandardWebhooks {
		return nil
	}
	key, ok := standardKey(secret)
	if !ok || len(key) < standardSecretMinBytes || len(key) > standardSecretMaxBytes {
		return requestError("standard_webhooks signing_secret must be whsec_ followed by the base64 of 24 to 64 bytes")
	}
	return nil
}

// Verify checks a delivery against each secret in turn (the current one and,
// during a rotation, the one it replaced) and returns its event identity.
func Verify(provider string, headers http.Header, body []byte, secrets []string, now time.Time, tolerance time.Duration) (Event, error) {
	switch provider {
	case ProviderStandardWebhooks:
		return verifyStandard(headers, body, secrets, now, tolerance)
	case ProviderGitHub:
		return verifyGitHub(headers, body, secrets)
	case ProviderShopify:
		return verifyShopify(headers, body, secrets)
	}
	return Event{}, fmt.Errorf("inboundverify: unknown provider %q", provider)
}

// firstHeader returns the first non-empty value among names: Svix sends the
// Standard Webhooks headers with an svix- prefix.
func firstHeader(headers http.Header, names ...string) string {
	for _, name := range names {
		if value := strings.TrimSpace(headers.Get(name)); value != "" {
			return value
		}
	}
	return ""
}

func standardKey(secret string) ([]byte, bool) {
	encoded := strings.TrimPrefix(strings.TrimSpace(secret), standardSecretPrefix)
	key, err := base64.StdEncoding.DecodeString(encoded)
	return key, err == nil && len(key) > 0
}

func verifyStandard(headers http.Header, body []byte, secrets []string, now time.Time, tolerance time.Duration) (Event, error) {
	id := firstHeader(headers, "webhook-id", "svix-id")
	timestamp := firstHeader(headers, "webhook-timestamp", "svix-timestamp")
	signatures := firstHeader(headers, "webhook-signature", "svix-signature")
	if !api.ValidInboundWebhookEventID(id) {
		return Event{}, requestError("the webhook-id header is required and must be printable ASCII without spaces")
	}
	seconds, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil || seconds <= 0 {
		return Event{}, requestError("the webhook-timestamp header must be the Unix time in seconds when the delivery was signed")
	}
	if delta := now.Sub(time.Unix(seconds, 0)); delta < -tolerance || delta > tolerance {
		return Event{}, requestError("the webhook-timestamp header is %s from Gregale's clock; it must be within %s", delta.Abs().Round(time.Second), tolerance)
	}
	signed := make([]byte, 0, len(id)+len(timestamp)+len(body)+2)
	signed = append(append(append(append(append(signed, id...), '.'), timestamp...), '.'), body...)
	verified := false
	for _, secret := range secrets {
		key, ok := standardKey(secret)
		if ok && standardSignatureMatches(signatures, hmacSHA256(key, signed)) {
			verified = true
			break
		}
	}
	if !verified {
		return Event{}, ErrBadSignature
	}
	var payload struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || !api.ValidInboundWebhookEventType(payload.Type) {
		return Event{}, requestError("a Standard Webhooks payload must be a JSON object whose type matches [a-z][a-z0-9_.]*")
	}
	return Event{ID: id, Type: payload.Type}, nil
}

// standardSignatureMatches looks for want among the space-delimited
// "v1,<base64>" signatures a sender may list (one per active secret).
func standardSignatureMatches(header string, want []byte) bool {
	for _, field := range strings.Fields(header) {
		version, encoded, ok := strings.Cut(field, ",")
		if !ok || version != "v1" {
			continue
		}
		got, err := base64.StdEncoding.DecodeString(encoded)
		if err == nil && hmac.Equal(got, want) {
			return true
		}
	}
	return false
}

func verifyGitHub(headers http.Header, body []byte, secrets []string) (Event, error) {
	signature := strings.TrimSpace(headers.Get("X-Hub-Signature-256"))
	hexDigest, ok := strings.CutPrefix(signature, "sha256=")
	got, err := hex.DecodeString(hexDigest)
	if !ok || err != nil || len(got) != sha256.Size || !anyKeyMatches(secrets, body, got) {
		return Event{}, ErrBadSignature
	}
	id := strings.TrimSpace(headers.Get("X-GitHub-Delivery"))
	if !api.ValidInboundWebhookEventID(id) {
		return Event{}, requestError("the X-GitHub-Delivery header is required")
	}
	eventType := strings.ToLower(strings.TrimSpace(headers.Get("X-GitHub-Event")))
	var payload struct {
		Action any `json:"action"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return Event{}, requestError("GitHub webhooks must use the application/json content type")
	}
	// The action ("opened", "completed") is part of the type so a binding can
	// match pull_request.opened rather than every pull_request delivery.
	if action, ok := payload.Action.(string); ok && action != "" {
		eventType += "." + strings.ToLower(action)
	}
	if !api.ValidInboundWebhookEventType(eventType) {
		return Event{}, requestError("the X-GitHub-Event header is required")
	}
	return Event{ID: id, Type: eventType}, nil
}

func verifyShopify(headers http.Header, body []byte, secrets []string) (Event, error) {
	got, err := base64.StdEncoding.DecodeString(strings.TrimSpace(headers.Get("X-Shopify-Hmac-Sha256")))
	if err != nil || len(got) != sha256.Size || !anyKeyMatches(secrets, body, got) {
		return Event{}, ErrBadSignature
	}
	// X-Shopify-Webhook-Id names the delivery and is kept across Shopify's
	// retries, so it deduplicates them.
	id := strings.TrimSpace(headers.Get("X-Shopify-Webhook-Id"))
	if !api.ValidInboundWebhookEventID(id) {
		return Event{}, requestError("the X-Shopify-Webhook-Id header is required")
	}
	// Topics are slash-separated (orders/create); Gregale event types are
	// dotted, so orders/create arrives as orders.create.
	eventType := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(headers.Get("X-Shopify-Topic"))), "/", ".")
	if !api.ValidInboundWebhookEventType(eventType) {
		return Event{}, requestError("the X-Shopify-Topic header is required")
	}
	return Event{ID: id, Type: eventType}, nil
}

// anyKeyMatches reports whether any secret, used as raw HMAC key bytes,
// signs body as got.
func anyKeyMatches(secrets []string, body, got []byte) bool {
	for _, secret := range secrets {
		if secret != "" && hmac.Equal(got, hmacSHA256([]byte(secret), body)) {
			return true
		}
	}
	return false
}

func hmacSHA256(key, message []byte) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(message)
	return mac.Sum(nil)
}
