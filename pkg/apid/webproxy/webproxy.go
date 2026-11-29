// Package webproxy recognises requests that Gregale's own web tier (the
// faas-web dashboard on Vercel) proxies to apid, and recovers the visitor
// address it forwards (ADR-20261129074240).
//
// A browser on gregale.dev reaches apid through Vercel's proxy, so the
// address apid's edge sees is Vercel's egress, not the visitor's. Vercel
// sends the visitor address in X-Real-IP, but anyone can send that header
// to api.gregale.dev directly. The web tier therefore also sets a shared
// secret header from a Vercel environment variable; only a request that
// carries the secret has its X-Real-IP believed.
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
	// SecretHeader carries the shared secret the web tier sets on every
	// request it proxies. The middleware removes it from every request,
	// matching or not, so it never reaches a handler, a log or a further hop.
	SecretHeader = "X-Gregale-Web-Proxy-Secret"
	// VisitorIPHeader is the header Vercel's proxy fills with the visitor's
	// public address.
	VisitorIPHeader = "X-Real-Ip"
	// MinSecretBytes is the shortest secret accepted.
	MinSecretBytes = 32
)

// ErrSecretTooShort refuses a configured secret shorter than MinSecretBytes.
var ErrSecretTooShort = errors.New("webproxy: secret must be at least 32 bytes")

// Trust holds the web tier's shared secret. A nil *Trust trusts nothing but
// still removes SecretHeader.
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
// Turn it on only once production shows the web tier replaces a visitor's
// own X-Real-IP. Nil stays nil.
func (t *Trust) WithLimits() *Trust {
	if t == nil {
		return nil
	}
	c := *t
	c.limits = true
	return &c
}

type visitorKey struct{}

// Middleware removes SecretHeader from every request. When the secret
// matches and VisitorIPHeader holds one public address, that address is
// stored in the request context for VisitorIP and, WithLimits, for
// middleware.RateLimitClientIP.
func (t *Trust) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		presented := r.Header.Values(SecretHeader)
		if len(presented) == 0 {
			next.ServeHTTP(w, r)
			return
		}
		r.Header.Del(SecretHeader)
		if addr, ok := t.visitor(presented, r.Header.Values(VisitorIPHeader)); ok {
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

// VisitorIP returns the visitor address the web tier vouched for on this
// request, if any.
func VisitorIP(ctx context.Context) (netip.Addr, bool) {
	addr, ok := ctx.Value(visitorKey{}).(netip.Addr)
	return addr, ok
}
