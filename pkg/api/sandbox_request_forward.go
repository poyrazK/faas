package api

// Forward rules (ADR-20261226014200 §5): the agent egress proxy sends a
// matching request to the customer's own HTTPS endpoint, signed, and the
// endpoint answers in the destination's place.

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// Headers of a forwarded request. A VM's own Gregale-* headers are dropped,
// so an endpoint that checks the signature can trust them.
const (
	SandboxForwardIDHeader        = "Gregale-Forward-Id"
	SandboxForwardTimestampHeader = "Gregale-Forward-Timestamp"
	SandboxForwardSandboxHeader   = "Gregale-Forward-Sandbox"
	SandboxForwardURLHeader       = "Gregale-Forward-Url"
	SandboxForwardSignatureHeader = "Gregale-Forward-Signature"
)

// SandboxRequestForwardTo is the endpoint of a forward rule. URL is called as
// it is given, with the request's own method, headers and body. Secret names
// the value, in one of the account's secret groups, that requests are signed
// with.
type SandboxRequestForwardTo struct {
	URL    string                  `json:"url"`
	Secret SandboxCredentialSecret `json:"secret"`
}

// SandboxSealedForwardKey is a forward secret inside the sealed blob, sealed
// by secretd as a secret group credential is.
type SandboxSealedForwardKey struct {
	Secret      SandboxCredentialSecret `json:"secret"`
	ValueSealed []byte                  `json:"value_sealed"`
}

func (r SandboxRequestRule) checkForward() error {
	switch {
	case r.Action != SandboxRequestForward && r.Forward != nil:
		return fmt.Errorf(".forward goes with action forward")
	case r.Action != SandboxRequestForward:
		return nil
	case r.Forward == nil:
		return fmt.Errorf(".forward needs a url and a secret when action is forward")
	}
	if _, err := ParseSandboxForwardURL(r.Forward.URL); err != nil {
		return fmt.Errorf(".forward.url %w", err)
	}
	s := r.Forward.Secret
	if s.Group == "" || s.Key == "" || s.Group != strings.TrimSpace(s.Group) || s.Key != strings.TrimSpace(s.Key) {
		return fmt.Errorf(".forward.secret needs a group and a key")
	}
	return nil
}

// ParseSandboxForwardURL reads a forward rule's endpoint: https, a DNS name,
// and any port but a mail one.
func ParseSandboxForwardURL(raw string) (*url.URL, error) {
	bad := fmt.Errorf("must be an https:// URL of at most %d bytes with a lowercase DNS name, and no user, password or fragment", SandboxRequestForwardURLMaxBytes)
	if len(raw) > SandboxRequestForwardURLMaxBytes || strings.ContainsFunc(raw, func(c rune) bool { return c < 0x21 || c > 0x7e }) {
		return nil, bad
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" || strings.Contains(raw, "#") ||
		strings.HasPrefix(u.Hostname(), "*") || !ValidSandboxCredentialHost(u.Hostname()) {
		return nil, bad
	}
	if p := u.Port(); p != "" {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n == 0 || n == 25 || n == 465 || n == 587 {
			return nil, fmt.Errorf("has a port Gregale does not connect to")
		}
	}
	return u, nil
}

// SandboxRequestForwardSecrets are the secrets forward rules name, sorted
// without repeats.
func SandboxRequestForwardSecrets(rules []SandboxRequestRule) []SandboxCredentialSecret {
	var out []SandboxCredentialSecret
	for _, r := range rules {
		if r.Forward != nil && !slices.Contains(out, r.Forward.Secret) {
			out = append(out, r.Forward.Secret)
		}
	}
	slices.SortFunc(out, func(a, b SandboxCredentialSecret) int {
		return strings.Compare(a.Group+"\x00"+a.Key, b.Group+"\x00"+b.Key)
	})
	return out
}

// SandboxForwardSignature signs a forwarded request: v1= and the hex
// HMAC-SHA256, under the rule's secret, of v1, the ID, the timestamp (Unix
// seconds), the session, the method and the URL, joined by newlines. The body
// is not signed: it streams, and TLS to the endpoint protects it.
func SandboxForwardSignature(secret, id, timestamp, sandboxID, method, requestURL string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strings.Join([]string{"v1", id, timestamp, sandboxID, method, requestURL}, "\n")))
	return "v1=" + hex.EncodeToString(mac.Sum(nil))
}
