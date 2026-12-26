package apidserver_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// The only sign-up throttle was 10 attempts a minute per IP, about 14,000
// accounts a day from one address (bug hunt 2026-10-27 H25). One address
// now creates at most api.SignupAccountsPerAddressPerDay accounts a day.
func TestSignupCapsAccountsPerAddress(t *testing.T) {
	store := state.NewMemStore()
	h := apidserver.NewServer(store, slog.New(slog.NewTextHandler(io.Discard, nil)), "gregale.dev", apidserver.NoopNotifier{}).Handler()
	signup := func(i int, addr string) int {
		body, _ := json.Marshal(api.PasswordLoginRequest{Email: fmt.Sprintf("farm-%d@example.com", i), Password: "farm-horse-battery-staple"})
		req := httptest.NewRequest(http.MethodPost, "/v1/auth/signup", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = addr
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	for i := range api.SignupAccountsPerAddressPerDay {
		if code := signup(i, "203.0.113.7:4000"); code != http.StatusOK {
			t.Fatalf("sign-up %d: %d", i, code)
		}
	}
	if code := signup(100, "203.0.113.7:4000"); code != http.StatusTooManyRequests {
		t.Fatalf("sign-up past the daily cap: %d, want 429", code)
	}
	if code := signup(101, "198.51.100.20:4000"); code != http.StatusOK {
		t.Fatalf("sign-up from another network: %d, want 200", code)
	}
}

// H97: past the network cap, /v1/auth/signup answers the same 429 for a
// bound email as for an unbound one. Checked only on the unbound branch, the
// cap's 429 meant "no account" and the bound branch's 401 "account".
func TestCappedSignupAnswersBoundAndUnboundEmailsAlike(t *testing.T) {
	store := state.NewMemStore()
	h := apidserver.NewServer(store, slog.New(slog.NewTextHandler(io.Discard, nil)), "gregale.dev", apidserver.NoopNotifier{}).Handler()
	signup := func(email, password string) int {
		body, _ := json.Marshal(api.PasswordLoginRequest{Email: email, Password: password})
		req := httptest.NewRequest(http.MethodPost, "/v1/auth/signup", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "203.0.113.9:4000"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	for i := range api.SignupAccountsPerAddressPerDay {
		if code := signup(fmt.Sprintf("farm-%d@example.com", i), "farm-horse-battery-staple"); code != http.StatusOK {
			t.Fatalf("sign-up %d: %d", i, code)
		}
	}
	unbound := signup("nobody-yet@example.com", "probe-horse-battery-staple")
	bound := signup("farm-0@example.com", "probe-horse-battery-staple")
	if unbound != http.StatusTooManyRequests || bound != unbound {
		t.Fatalf("capped sign-up: unbound email %d, bound email %d; want the same 429 for both", unbound, bound)
	}
}

// adr: 20261129074240 — amendment 1: browser sign-ups reach apid through the
// web tier's proxy, so every visitor in one region shared its egress's daily
// sign-up budget. With FAAS_WEB_PROXY_TRUST_LIMITS the caps key on the
// visitor address Cloudflare vouches for; a forged visitor header without the
// secret never moves the key, and without the flag nothing changes.
func TestSignupCapsWebTierVisitor(t *testing.T) {
	const (
		secret   = "web-tier-secret-0123456789abcdef0123456789"
		edge     = "54.93.10.20" // the web tier's egress, pinned by gatewayd-public
		visitorA = "198.51.100.7"
		visitorB = "203.0.113.9"
	)
	type attempt struct {
		secret, visitor string
	}
	full := make([]attempt, api.SignupAccountsPerAddressPerDay)
	for i := range full {
		full[i] = attempt{secret, visitorA}
	}
	forged := make([]attempt, api.SignupAccountsPerAddressPerDay)
	for i := range forged {
		forged[i] = attempt{"", fmt.Sprintf("192.0.2.%d", i+1)}
	}
	for _, tc := range []struct {
		name   string
		limits bool
		fill   []attempt // each must succeed
		next   attempt
		want   int
	}{
		{name: "limits on: a second visitor behind the same egress has its own budget",
			limits: true, fill: full, next: attempt{secret, visitorB}, want: http.StatusOK},
		{name: "limits on: the first visitor is still capped",
			limits: true, fill: full, next: attempt{secret, visitorA}, want: http.StatusTooManyRequests},
		{name: "limits on: forged addresses without the secret share the egress budget",
			limits: true, fill: forged, next: attempt{"", "192.0.2.200"}, want: http.StatusTooManyRequests},
		{name: "limits off: visitors share the egress budget as before",
			limits: false, fill: full, next: attempt{secret, visitorB}, want: http.StatusTooManyRequests},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := apidserver.NewServer(state.NewMemStore(), slog.New(slog.NewTextHandler(io.Discard, nil)), "gregale.dev", apidserver.NoopNotifier{})
			srv.SetWebProxySecretForTest(secret, tc.limits)
			h := srv.Handler()
			n := 0
			signup := func(a attempt) int {
				n++
				body, _ := json.Marshal(api.PasswordLoginRequest{Email: fmt.Sprintf("browser-%d@example.com", n), Password: "farm-horse-battery-staple"})
				req := httptest.NewRequest(http.MethodPost, "/v1/auth/signup", bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.RemoteAddr = "127.0.0.1:5000"
				req.Header.Set("X-Forwarded-For", edge)
				if a.secret != "" {
					req.Header.Set("X-Gregale-Web-Proxy-Secret", a.secret)
				}
				req.Header.Set("X-Gregale-Visitor-IP", a.visitor)
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				return rec.Code
			}
			for i, a := range tc.fill {
				if code := signup(a); code != http.StatusOK {
					t.Fatalf("sign-up %d: %d", i, code)
				}
			}
			if code := signup(tc.next); code != tc.want {
				t.Fatalf("next sign-up: %d, want %d", code, tc.want)
			}
		})
	}
}
