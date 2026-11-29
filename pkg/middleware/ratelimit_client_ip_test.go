package middleware_test

// adr: 20261129074240 — amendment 1: per-address rate limits key on the
// address a trusted layer recorded (the web tier's vouched visitor), else on
// ClientIP; a client cannot set it.

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/middleware"
)

// edgeRequest is a request as apid sees it behind gatewayd-public: a loopback
// peer and one pinned X-Forwarded-For (here the web tier's egress).
func edgeRequest(override string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/login", nil)
	r.RemoteAddr = "127.0.0.1:5000"
	r.Header.Set("X-Forwarded-For", "54.93.10.20")
	if override != "" {
		r = middleware.WithRateLimitClientIP(r, netip.MustParseAddr(override))
	}
	return r
}

func TestRateLimitClientIP(t *testing.T) {
	for _, tc := range []struct {
		name string
		req  func() *http.Request
		want string
	}{
		{name: "no recorded address keeps ClientIP", req: func() *http.Request { return edgeRequest("") }, want: "54.93.10.20"},
		{name: "recorded address wins", req: func() *http.Request { return edgeRequest("198.51.100.7") }, want: "198.51.100.7"},
		{name: "recorded IPv4-mapped address is unmapped", req: func() *http.Request { return edgeRequest("::ffff:198.51.100.7") }, want: "198.51.100.7"},
		{name: "invalid address leaves the request alone", req: func() *http.Request {
			return middleware.WithRateLimitClientIP(edgeRequest(""), netip.Addr{})
		}, want: "54.93.10.20"},
		{name: "a client header cannot set it", req: func() *http.Request {
			r := edgeRequest("")
			r.Header.Set("X-Real-IP", "198.51.100.7")
			return r
		}, want: "54.93.10.20"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.req()
			if got := middleware.RateLimitClientIP(r); got != tc.want {
				t.Fatalf("RateLimitClientIP = %q, want %q", got, tc.want)
			}
			if got := middleware.ClientIP(r); got != "54.93.10.20" {
				t.Fatalf("ClientIP = %q, want the edge address", got)
			}
		})
	}
}

// Two visitors behind one web-tier egress get separate auth-failure budgets
// once the address is recorded; without it they share the egress's bucket.
func TestAuthLimitKeysOnRecordedClientIP(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	h := middleware.AuthLimit(middleware.AuthLimitConfig{
		Window: time.Minute, MaxFailures: 2, Now: func() time.Time { return now },
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	fire := func(visitor string) int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, edgeRequest(visitor))
		return rec.Code
	}
	for _, step := range []struct {
		visitor string
		want    int
	}{
		{"198.51.100.7", http.StatusUnauthorized},
		{"198.51.100.7", http.StatusUnauthorized},
		{"198.51.100.7", http.StatusTooManyRequests}, // visitor A spent its budget
		{"203.0.113.9", http.StatusUnauthorized},     // visitor B behind the same egress is not
		{"", http.StatusUnauthorized},                // the egress's own bucket is untouched
		{"", http.StatusUnauthorized},
		{"", http.StatusTooManyRequests},
	} {
		if got := fire(step.visitor); got != step.want {
			t.Fatalf("visitor %q: code %d, want %d", step.visitor, got, step.want)
		}
	}
}
