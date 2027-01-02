// Package webproxy recognises browser requests that reached apid through
// gregale.dev, and recovers the visitor address Cloudflare vouches for on
// them (ADR-20261129074240, amendment 2).
//
// Such a request travels browser, Cloudflare (gregale.dev), Vercel
// (faas-web), Cloudflare (api.gregale.dev), apid, so the client address
// apid's edge sees is Vercel's egress. Only the first Cloudflare hop knows
// the visitor. A Cloudflare rule on gregale.dev sets the visitor address and
// a shared secret, replacing anything the visitor sent, and Vercel forwards
// both. Anyone can send the address header to api.gregale.dev, or to Vercel
// past Cloudflare, so it is believed only next to the secret.
package webproxy

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"net/netip"
	"strings"

	"github.com/onebox-faas/faas/pkg/middleware"
)

const (
	// SecretHeader carries the shared secret Cloudflare sets on gregale.dev
	// requests bound for apid. The middleware removes it from every request,
	// matching or not, so it never reaches a handler, a log or a further hop.
	SecretHeader = "X-Gregale-Web-Proxy-Secret"
	// VisitorIPHeader is the header Cloudflare fills with the visitor's
	// address on the same requests. It cannot be X-Real-IP: Cloudflare drops
	// that in front of api.gregale.dev. Removed like SecretHeader.
	VisitorIPHeader = "X-Gregale-Visitor-Ip"
	// MinSecretBytes is the shortest secret accepted.
	MinSecretBytes = 32
)

// ErrSecretTooShort refuses a configured secret shorter than MinSecretBytes.
var ErrSecretTooShort = errors.New("webproxy: secret must be at least 32 bytes")

// Trust holds the shared secret. A nil *Trust trusts nothing but still
// removes both headers.
type Trust struct {
	secret []byte
	limits bool
}

// New returns the trust for secret. An empty secret returns nil (off).
func New(secret string) (*Trust, error) {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return nil, nil
	}
	if len(secret) < MinSecretBytes {
		return nil, ErrSecretTooShort
	}
	return &Trust{secret: []byte(secret)}, nil
}

// WithLimits makes the vouched visitor address also key per-address rate
// limits (middleware.RateLimitClientIP): the signup caps, the auth failure
// limiter and the failed-password budget (ADR-20261129074240 amendment 1).
// Turn it on only once production shows a visitor's own VisitorIPHeader is
// never believed. Nil stays nil.
func (t *Trust) WithLimits() *Trust {
	if t == nil {
		return nil
	}
	c := *t
	c.limits = true
	return &c
}

type visitorKey struct{}

// Middleware removes SecretHeader and VisitorIPHeader from every request.
// When the secret matches and VisitorIPHeader held one public address, it is
// stored in the request context for VisitorIP and, WithLimits, for
// middleware.RateLimitClientIP.
func (t *Trust) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		presented, visitorIP := r.Header.Values(SecretHeader), r.Header.Values(VisitorIPHeader)
		r.Header.Del(SecretHeader)
		r.Header.Del(VisitorIPHeader)
		if addr, ok := t.visitor(presented, visitorIP); ok {
			r = r.WithContext(context.WithValue(r.Context(), visitorKey{}, addr))
			if t.limits {
				r = middleware.WithRateLimitClientIP(r, addr)
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (t *Trust) visitor(presented, visitorIP []string) (netip.Addr, bool) {
	if t == nil || len(presented) != 1 || len(visitorIP) != 1 {
		return netip.Addr{}, false
	}
	if subtle.ConstantTimeCompare([]byte(strings.TrimSpace(presented[0])), t.secret) != 1 {
		return netip.Addr{}, false
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(visitorIP[0]))
	if err != nil {
		return netip.Addr{}, false
	}
	addr = addr.Unmap()
	if addr.Zone() != "" || !addr.IsGlobalUnicast() || addr.IsPrivate() {
		return netip.Addr{}, false
	}
	return addr, true
}

// VisitorIP returns the visitor address Cloudflare vouched for on this
// request, if any.
func VisitorIP(ctx context.Context) (netip.Addr, bool) {
	addr, ok := ctx.Value(visitorKey{}).(netip.Addr)
	return addr, ok
}
