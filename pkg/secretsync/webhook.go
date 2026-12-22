// adr: 20261218082208
package secretsync

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// WebhookSecretBytes is the random length of a sync's webhook signing
// secret before hex encoding.
const WebhookSecretBytes = 32

// NewWebhookSecret returns a fresh webhook signing secret, hex encoded.
func NewWebhookSecret() (string, error) {
	b := make([]byte, WebhookSecretBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// DopplerSignature is the X-Doppler-Signature value Doppler sends for body:
// "sha256=" and the hex HMAC-SHA256 of the raw body under the secret.
func DopplerSignature(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// VerifyDopplerSignature reports whether header signs body under secret, in
// constant time. An empty secret or header never verifies (ADR §2: a valid
// request only marks the sync due; its body is never trusted for values).
func VerifyDopplerSignature(secret string, body []byte, header string) bool {
	header = strings.TrimSpace(header)
	if secret == "" || !strings.HasPrefix(header, "sha256=") {
		return false
	}
	return hmac.Equal([]byte(strings.ToLower(header)), []byte(DopplerSignature(secret, body)))
}
