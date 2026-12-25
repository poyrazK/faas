package webproxy_test

// adr: 20261129074240 — only a request carrying the web tier's shared secret
// has its forwarded visitor address believed; the secret never reaches a
// handler.

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/apid/webproxy"
	"github.com/onebox-faas/faas/pkg/middleware"
)

const testSecret = "0123456789abcdef0123456789abcdef-web-tier"

func TestNew(t *testing.T) {
	for _, tc := range []struct {
		name    string
		secret  string
		wantNil bool
		wantErr error
	}{
		{name: "unset is off", secret: "", wantNil: true},
		{name: "blank is off", secret: "  \n", wantNil: true},
		{name: "short is refused", secret: strings.Repeat("a", webproxy.MinSecretBytes-1), wantNil: true, wantErr: webproxy.ErrSecretTooShort},
		{name: "minimum length", secret: strings.Repeat("a", webproxy.MinSecretBytes)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := webproxy.New(tc.secret)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if (got == nil) != tc.wantNil {
				t.Fatalf("trust nil = %v, want %v", got == nil, tc.wantNil)
			}
		})
	}
}

func TestMiddlewareVisitorIP(t *testing.T) {
	trust, err := webproxy.New(testSecret)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		trust   *webproxy.Trust
		headers map[string][]string
		want    string // "" means no vouched visitor address
	}{
		{
			name:    "secret and visitor address are used",
			trust:   trust,
			headers: map[string][]string{webproxy.SecretHeader: {testSecret}, webproxy.VisitorIPHeader: {"203.0.113.7"}},
			want:    "203.0.113.7",
		},
		{
			name:    "IPv6 visitor address",
			trust:   trust,
			headers: map[string][]string{webproxy.SecretHeader: {testSecret}, webproxy.VisitorIPHeader: {"2001:db8::1"}},
			want:    "2001:db8::1",
		},
		{
			name:    "IPv4-mapped visitor address is unmapped",
			trust:   trust,
			headers: map[string][]string{webproxy.SecretHeader: {testSecret}, webproxy.VisitorIPHeader: {"::ffff:198.51.100.4"}},
			want:    "198.51.100.4",
		},
		{
			name:    "spoofed visitor address from the internet is ignored",
			trust:   trust,
			headers: map[string][]string{webproxy.VisitorIPHeader: {"203.0.113.7"}},
		},
		{
			name:    "X-Real-IP is not the visitor header",
			trust:   trust,
			headers: map[string][]string{webproxy.SecretHeader: {testSecret}, "X-Real-Ip": {"203.0.113.7"}},
		},
		{
			name:    "wrong secret is ignored",
			trust:   trust,
			headers: map[string][]string{webproxy.SecretHeader: {testSecret + "x"}, webproxy.VisitorIPHeader: {"203.0.113.7"}},
		},
		{
			name:    "secret prefix is ignored",
			trust:   trust,
			headers: map[string][]string{webproxy.SecretHeader: {testSecret[:webproxy.MinSecretBytes]}, webproxy.VisitorIPHeader: {"203.0.113.7"}},
		},
		{
			name:    "unconfigured trust ignores a presented secret",
			trust:   nil,
			headers: map[string][]string{webproxy.SecretHeader: {testSecret}, webproxy.VisitorIPHeader: {"203.0.113.7"}},
		},
		{
			name:    "missing visitor address falls back",
			trust:   trust,
			headers: map[string][]string{webproxy.SecretHeader: {testSecret}},
		},
		{
			name:    "two secret headers are ignored",
			trust:   trust,
			headers: map[string][]string{webproxy.SecretHeader: {testSecret, testSecret}, webproxy.VisitorIPHeader: {"203.0.113.7"}},
		},
		{
			name:    "two visitor addresses are ignored",
			trust:   trust,
			headers: map[string][]string{webproxy.SecretHeader: {testSecret}, webproxy.VisitorIPHeader: {"203.0.113.7", "198.51.100.4"}},
		},
		{
			name:    "visitor address list is ignored",
			trust:   trust,
			headers: map[string][]string{webproxy.SecretHeader: {testSecret}, webproxy.VisitorIPHeader: {"203.0.113.7, 198.51.100.4"}},
		},
		{
			name:    "malformed visitor address is ignored",
			trust:   trust,
			headers: map[string][]string{webproxy.SecretHeader: {testSecret}, webproxy.VisitorIPHeader: {"not-an-ip"}},
		},
		{
			name:    "loopback visitor address is ignored",
			trust:   trust,
			headers: map[string][]string{webproxy.SecretHeader: {testSecret}, webproxy.VisitorIPHeader: {"127.0.0.1"}},
		},
		{
			name:    "private visitor address is ignored",
			trust:   trust,
			headers: map[string][]string{webproxy.SecretHeader: {testSecret}, webproxy.VisitorIPHeader: {"10.1.2.3"}},
		},
		{
			name:    "link-local visitor address is ignored",
			trust:   trust,
			headers: map[string][]string{webproxy.SecretHeader: {testSecret}, webproxy.VisitorIPHeader: {"fe80::1"}},
		},
		{
			name:    "unspecified visitor address is ignored",
			trust:   trust,
			headers: map[string][]string{webproxy.SecretHeader: {testSecret}, webproxy.VisitorIPHeader: {"0.0.0.0"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var (
				got         string
				vouched     bool
				headerAfter int
			)
			h := tc.trust.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				if addr, ok := webproxy.VisitorIP(r.Context()); ok {
					got, vouched = addr.String(), true
				}
				headerAfter = len(r.Header.Values(webproxy.SecretHeader)) + len(r.Header.Values(webproxy.VisitorIPHeader))
			}))
			r := httptest.NewRequest(http.MethodPost, "/signup", nil)
			for k, vs := range tc.headers {
				for _, v := range vs {
					r.Header.Add(k, v)
				}
			}
			h.ServeHTTP(httptest.NewRecorder(), r)
			if got != tc.want || vouched != (tc.want != "") {
				t.Fatalf("visitor = %q (vouched %v), want %q", got, vouched, tc.want)
			}
			if headerAfter != 0 {
				t.Fatalf("secret or visitor header reached the handler: %d values", headerAfter)
			}
		})
	}
}

// adr: 20261129074240 — amendment 1: only WithLimits hands the vouched
// address to the per-address rate limits; a spoofed header never does.
func TestMiddlewareRateLimitClientIP(t *testing.T) {
	trust, err := webproxy.New(testSecret)
	if err != nil {
		t.Fatal(err)
	}
	const edge = "54.93.10.20"
	for _, tc := range []struct {
		name    string
		trust   *webproxy.Trust
		headers map[string]string
		want    string
	}{
		{name: "limits off keeps the edge address", trust: trust,
			headers: map[string]string{webproxy.SecretHeader: testSecret, webproxy.VisitorIPHeader: "203.0.113.7"}, want: edge},
		{name: "limits on uses the vouched visitor", trust: trust.WithLimits(),
			headers: map[string]string{webproxy.SecretHeader: testSecret, webproxy.VisitorIPHeader: "203.0.113.7"}, want: "203.0.113.7"},
		{name: "limits on ignores a spoofed visitor without the secret", trust: trust.WithLimits(),
			headers: map[string]string{webproxy.VisitorIPHeader: "203.0.113.7"}, want: edge},
		{name: "limits on ignores a wrong secret", trust: trust.WithLimits(),
			headers: map[string]string{webproxy.SecretHeader: testSecret + "x", webproxy.VisitorIPHeader: "203.0.113.7"}, want: edge},
		{name: "nil trust with limits stays off", trust: (*webproxy.Trust)(nil).WithLimits(),
			headers: map[string]string{webproxy.SecretHeader: testSecret, webproxy.VisitorIPHeader: "203.0.113.7"}, want: edge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			h := tc.trust.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				got = middleware.RateLimitClientIP(r)
			}))
			r := httptest.NewRequest(http.MethodPost, "/login", nil)
			r.RemoteAddr = "127.0.0.1:5000"
			r.Header.Set("X-Forwarded-For", edge)
			for k, v := range tc.headers {
				r.Header.Set(k, v)
			}
			h.ServeHTTP(httptest.NewRecorder(), r)
			if got != tc.want {
				t.Fatalf("rate-limit address = %q, want %q", got, tc.want)
			}
		})
	}
}
