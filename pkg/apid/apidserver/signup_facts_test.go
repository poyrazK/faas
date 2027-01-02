package apidserver_test

// adr: 20261113160000 — every sign-up records the address, user agent,
// country, network owner and email domain it came from; the record never
// blocks the sign-up.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func signupFactsFixture(t *testing.T, withGeo bool) (*state.MemStore, func(email, addr string) int) {
	t.Helper()
	store := state.NewMemStore()
	srv := apidserver.NewServer(store, slog.New(slog.NewTextHandler(io.Discard, nil)), "gregale.dev", apidserver.NoopNotifier{})
	if withGeo {
		srv.SetSignupGeoForTest(
			func(ip net.IP) string {
				if ip.Equal(net.ParseIP("198.51.100.7")) {
					return "NL"
				}
				return ""
			},
			func(net.IP) (uint32, string) { return 64501, "Example Hosting" },
		)
	}
	h := srv.Handler()
	return store, func(email, addr string) int {
		body, _ := json.Marshal(api.PasswordLoginRequest{Email: email, Password: "farm-horse-battery-staple"})
		req := httptest.NewRequest(http.MethodPost, "/v1/auth/signup", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "signup-test/1.0")
		req.RemoteAddr = addr
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
}

func signupFactsFor(t *testing.T, store *state.MemStore, email string) state.AccountSignupFacts {
	t.Helper()
	acct, err := store.AccountByEmail(context.Background(), email)
	if err != nil {
		t.Fatalf("AccountByEmail(%s): %v", email, err)
	}
	facts, err := store.AccountSignupFacts(context.Background(), acct.ID)
	if err != nil {
		t.Fatalf("AccountSignupFacts(%s): %v", email, err)
	}
	return facts
}

func TestSignupRecordsSignupFacts(t *testing.T) {
	store, signup := signupFactsFixture(t, true)
	if code := signup("new@Mailinator.com", "198.51.100.7:4000"); code >= 300 {
		t.Fatalf("sign-up: %d", code)
	}
	got := signupFactsFor(t, store, "new@mailinator.com")
	if got.Method != "password" || got.SignupIP != "198.51.100.7" || got.UserAgent != "signup-test/1.0" ||
		got.Country != "NL" || got.ASN != 64501 || got.ASNOrg != "Example Hosting" ||
		got.EmailDomain != "mailinator.com" || !got.DisposableEmail {
		t.Fatalf("signup facts = %+v", got)
	}
}

// Without the GeoIP databases (any host but the control plane) the sign-up
// still succeeds and the record keeps what the request itself carries.
func TestSignupFactsWithoutGeoDatabases(t *testing.T) {
	store, signup := signupFactsFixture(t, false)
	if code := signup("person@example.com", "203.0.113.20:4000"); code >= 300 {
		t.Fatalf("sign-up: %d", code)
	}
	got := signupFactsFor(t, store, "person@example.com")
	if got.SignupIP != "203.0.113.20" || got.Country != "" || got.ASN != 0 || got.EmailDomain != "example.com" || got.DisposableEmail {
		t.Fatalf("signup facts without GeoIP = %+v", got)
	}
}

// adr: 20261114174600 — a sign-up from an abuse-held account's network is
// flagged (linked), and the sign-up itself still succeeds.
func TestSignupLinksToHeldAccount(t *testing.T) {
	store, signup := signupFactsFixture(t, false)
	if code := signup("abuser@acme-test.io", "198.51.100.40:4000"); code >= 300 {
		t.Fatalf("first sign-up: %d", code)
	}
	held, err := store.AccountByEmail(context.Background(), "abuser@acme-test.io")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetAccountAbuseHold(context.Background(), held.ID, state.AccountAbuseHoldCPUSustained, time.Now()); err != nil {
		t.Fatal(err)
	}
	if code := signup("again@gmail.com", "198.51.100.41:4000"); code >= 300 {
		t.Fatalf("sign-up from the held account's network was refused: %d; linking is flag only", code)
	}
	again, err := store.AccountByEmail(context.Background(), "again@gmail.com")
	if err != nil {
		t.Fatal(err)
	}
	links, err := store.AccountHeldLinks(context.Background(), again.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(links) != 1 || links[0].HeldAccountID != held.ID || links[0].Signal != state.HeldLinkSignalNetwork ||
		links[0].HeldReason != state.AccountAbuseHoldCPUSustained {
		t.Fatalf("links = %+v; want one signup_network link to the held account (gmail.com never links by domain)", links)
	}
	if again.AbuseHeld() {
		t.Fatal("the linked account was held; linking must only flag")
	}
}

// adr: 20261129074240 — a browser sign-up reaches apid through the web
// tier's proxy, so the edge's client address is the proxy's egress. The
// record keeps the visitor address Cloudflare sets in X-Gregale-Visitor-IP,
// but only when the request carries the shared secret; anything else
// keeps the edge's address, so nobody can choose the recorded address.
func TestSignupFactsWebTierVisitorAddress(t *testing.T) {
	const (
		secret  = "web-tier-secret-0123456789abcdef0123456789"
		edge    = "54.93.10.20" // the proxy's egress, pinned by gatewayd-public
		visitor = "198.51.100.7"
	)
	for _, tc := range []struct {
		name       string
		configured string
		headers    map[string]string
		want       string
		country    string
	}{
		{
			name:       "secret: visitor address recorded",
			configured: secret,
			headers:    map[string]string{"X-Gregale-Web-Proxy-Secret": secret, "X-Gregale-Visitor-IP": visitor},
			want:       visitor, country: "NL",
		},
		{
			name:       "spoofed visitor address without the secret is ignored",
			configured: secret,
			headers:    map[string]string{"X-Gregale-Visitor-IP": visitor},
			want:       edge,
		},
		{
			name:       "wrong secret is ignored",
			configured: secret,
			headers:    map[string]string{"X-Gregale-Web-Proxy-Secret": secret + "-guess", "X-Gregale-Visitor-IP": visitor},
			want:       edge,
		},
		{
			name:       "secret without a visitor address falls back to the edge address",
			configured: secret,
			headers:    map[string]string{"X-Gregale-Web-Proxy-Secret": secret},
			want:       edge,
		},
		{
			name:       "apid without a configured secret ignores the header",
			configured: "",
			headers:    map[string]string{"X-Gregale-Web-Proxy-Secret": secret, "X-Gregale-Visitor-IP": visitor},
			want:       edge,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := state.NewMemStore()
			srv := apidserver.NewServer(store, slog.New(slog.NewTextHandler(io.Discard, nil)), "gregale.dev", apidserver.NoopNotifier{})
			srv.SetSignupGeoForTest(func(ip net.IP) string {
				if ip.Equal(net.ParseIP(visitor)) {
					return "NL"
				}
				return ""
			}, nil)
			srv.SetWebProxySecretForTest(tc.configured, false)
			body, _ := json.Marshal(api.PasswordLoginRequest{Email: "browser@example.com", Password: "farm-horse-battery-staple"})
			req := httptest.NewRequest(http.MethodPost, "/v1/auth/signup", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.RemoteAddr = "127.0.0.1:5000"
			req.Header.Set("X-Forwarded-For", edge)
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)
			if rec.Code >= 300 {
				t.Fatalf("sign-up: %d %s", rec.Code, rec.Body.String())
			}
			got := signupFactsFor(t, store, "browser@example.com")
			if got.SignupIP != tc.want || got.Country != tc.country {
				t.Fatalf("signup ip = %q country = %q, want %q %q", got.SignupIP, got.Country, tc.want, tc.country)
			}
		})
	}
}
