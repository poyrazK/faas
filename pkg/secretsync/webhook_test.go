// adr: 20261218082208
package secretsync_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/onebox-faas/faas/pkg/secretsync"
)

// The signature is the hex HMAC-SHA256 of the raw body, prefixed sha256=,
// as Doppler sends it; anything else never verifies.
func TestVerifyDopplerSignature(t *testing.T) {
	const secret = "whsec-test"
	body := []byte(`{"type":"config.secrets.update","config":{"name":"prd"}}`)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	good := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if got := secretsync.DopplerSignature(secret, body); got != good {
		t.Fatalf("DopplerSignature = %q, want %q", got, good)
	}
	for _, tc := range []struct {
		name, secret, header string
		body                 []byte
		want                 bool
	}{
		{"valid", secret, good, body, true},
		{"surrounding space", secret, " " + good + " ", body, true},
		{"upper-case hex", secret, "sha256=" + hexUpper(good[len("sha256="):]), body, true},
		{"other body", secret, good, []byte(`{}`), false},
		{"other secret", "other", good, body, false},
		{"no prefix", secret, good[len("sha256="):], body, false},
		{"empty header", secret, "", body, false},
		{"empty secret", "", good, body, false},
	} {
		if got := secretsync.VerifyDopplerSignature(tc.secret, tc.body, tc.header); got != tc.want {
			t.Errorf("%s: verified = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestNewWebhookSecretIsRandomHex(t *testing.T) {
	a, err := secretsync.NewWebhookSecret()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := secretsync.NewWebhookSecret()
	if len(a) != 2*secretsync.WebhookSecretBytes || a == b {
		t.Fatalf("secrets %q %q", a, b)
	}
	if _, err := hex.DecodeString(a); err != nil {
		t.Fatalf("not hex: %v", err)
	}
}

func hexUpper(s string) string {
	out := []byte(s)
	for i, c := range out {
		if c >= 'a' && c <= 'f' {
			out[i] = c - 'a' + 'A'
		}
	}
	return string(out)
}
