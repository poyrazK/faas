// httpsec_test.go — confirm the gatewayd-internal-side httpsec wiring
// (issue #249 / spec §11) distinguishes apid paths from customer-
// app paths. The full cmd/gatewayd-internal/main.go boot is heavy (TLS
// bundle, schedd dialer, CertMagic); this test pins the load-
// bearing discriminator — isApidPath — by exercising the same
// middleware chain main.go builds:
//
//	publicHandler = httpsec.Static(httpsec.Nonce(
//	    func(r *http.Request) bool { return isApidPath(r.URL.Path) },
//	    inner,
//	))
//
// Inner is a stub that echoes the path so the test can assert which
// branch the gate took by inspecting the Content-Security-Policy
// header.

package main

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/httpsec"
)

// httpsecFixture is the publicHandler chain main.go mounts. Built
// once per test so HSTS flip (TestHttpsec_HSTSDisabled) can mutate
// the package-level var before construction.
func httpsecFixture(t *testing.T) http.Handler {
	t.Helper()
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok:"+r.URL.Path)
	})
	// Mirror cmd/gatewayd-internal/main.go's adapter: isApidPath takes a
	// string, httpsec.Nonce wants *http.Request.
	gate := func(r *http.Request) bool { return isApidPath(r.URL.Path) }
	return httpsec.Static(httpsec.Nonce(gate, inner))
}

// TestHttpsec_ApidPathGetsCSP confirms CSP fires on every apid
// root. The list is the same one the proxy.go path table uses —
// keep them in sync (the httpsec_test.go compile errors if
// `isApidPath` is renamed).
func TestHttpsec_ApidPathGetsCSP(t *testing.T) {
	paths := []string{
		"/v1/apps",
		"/dashboard/",
		"/login",
		"/signup",
		"/login/forgot",
		"/auth/verify",
		"/auth/reset",
		"/logout",
		"/status",
		"/cli-auth",
		"/oauth/callback",
	}
	for _, p := range paths {
		t.Run(p, func(t *testing.T) {
			rec := httptest.NewRecorder()
			httpsecFixture(t).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
			if got := rec.Header().Get("Content-Security-Policy"); got == "" {
				t.Errorf("CSP missing on apid path %s", p)
			}
		})
	}
}

// TestHttpsec_CustomerPathSkipsCSP confirms CSP is NOT emitted on
// a customer-app URL. The risk callout in plan/issue #249 — gating
// matters: a nonce-locked policy on a customer response would break
// every customer HTML page.
func TestHttpsec_CustomerPathSkipsCSP(t *testing.T) {
	cases := []string{
		"/",
		"/hello-world",
		"/hello-world/api/users",
		"/wp-login.php",
		"/.env",
		"/api/foo",
		"/healthz",
	}
	for _, p := range cases {
		t.Run(p, func(t *testing.T) {
			rec := httptest.NewRecorder()
			httpsecFixture(t).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
			if got := rec.Header().Get("Content-Security-Policy"); got != "" {
				t.Errorf("CSP leaked on customer path %s: %q", p, got)
			}
		})
	}
}

// TestHttpsec_StaticHeadersOnCustomerPath confirms the static
// headers (X-Frame-Options, etc.) still land on customer-app
// responses even when CSP is gated off. The static set is
// universally safe; CSP is the only gated header.
func TestHttpsec_StaticHeadersOnCustomerPath(t *testing.T) {
	rec := httptest.NewRecorder()
	httpsecFixture(t).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/hello-world", nil))

	headers := map[string]string{
		httpsec.HeaderXFrameOptions:       httpsec.ValueXFrameOptions,
		httpsec.HeaderXContentTypeOptions: httpsec.ValueXContentTypeOptions,
		httpsec.HeaderReferrerPolicy:      httpsec.ValueReferrerPolicy,
		httpsec.HeaderPermissionsPolicy:   httpsec.ValuePermissionsPolicy,
	}
	for k, v := range headers {
		if got := rec.Header().Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	if rec.Header().Get(httpsec.HeaderStrictTransportSecurity) != httpsec.ValueHSTSMaxAge {
		t.Errorf("HSTS missing on customer path")
	}
}

// TestHttpsec_HSTSDisabledByEnv confirms the env knob stops HSTS
// emission on both apid and customer paths. The other four static
// headers are untouched.
func TestHttpsec_HSTSDisabledByEnv(t *testing.T) {
	prev := httpsec.HSTSEnabled
	defer httpsec.SetHSTSEnabled(prev)
	httpsec.SetHSTSEnabled(false)

	for _, p := range []string{"/v1/apps", "/hello-world"} {
		t.Run(p, func(t *testing.T) {
			rec := httptest.NewRecorder()
			httpsecFixture(t).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
			if got := rec.Header().Get(httpsec.HeaderStrictTransportSecurity); got != "" {
				t.Errorf("HSTS leaked when disabled on %s: %q", p, got)
			}
			// Sanity: the other static headers still ride along.
			if !strings.Contains(rec.Header().Get(httpsec.HeaderXFrameOptions), "DENY") {
				t.Errorf("X-Frame-Options missing alongside HSTS disable")
			}
		})
	}
}

// TestHttpsec_HSTSEnabledEnvHelper pins the FAAS_HSTS_ENABLED
// parsing contract shared by cmd/gatewayd-internal/main.go and
// cmd/apid/main.go via pkg/httpsec.HSTSEnabledFromEnv. Both
// daemons parse the same set of truthy / falsy tokens; this
// test lives in gatewayd because the regex-heavy gatewayd
// surface is more likely to drift if a future maintainer adds
// a new token locally.
func TestHttpsec_HSTSEnabledEnvHelper(t *testing.T) {
	getenv := func(v string) func(string) string {
		return func(string) string { return v }
	}
	cases := []struct {
		raw  string
		want bool
	}{
		{"", true}, // default
		{"1", true},
		{"true", true},
		{"TRUE", true},
		{"yes", true},
		{"on", true},
		{"0", false},
		{"false", false},
		{"FALSE", false},
		{"no", false},
		{"off", false},
		{"maybe", true}, // default-to-true on unknown
	}
	for _, c := range cases {
		t.Run(c.raw, func(t *testing.T) {
			if got := httpsec.HSTSEnabledFromEnv(getenv(c.raw)); got != c.want {
				t.Errorf("HSTSEnabledFromEnv(%q) = %v, want %v", c.raw, got, c.want)
			}
		})
	}
}

// Prod hunt r32: an app's own /login, /docs or /v1/... page answered with
// the dashboard's nonce CSP, so the browser blocked the page's inline and
// CDN scripts. On an app or custom-domain host those paths belong to the
// app (ADR-480); only Gregale-owned hosts get the dashboard policy.
func TestHttpsec_DashboardCSPOnlyOnPlatformHosts(t *testing.T) {
	domains := hostidentity.Domains{Platform: "gregale.dev", Apps: "gregale.app"}
	inner := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	h := httpsec.ForSurface(
		func(r *http.Request) httpsec.Surface { return httpsec.ClassifyHostIn(r.Host, domains) },
		false,
		httpsec.Nonce(dashboardCSPGate, inner),
	)
	for _, tc := range []struct {
		host, path string
		want       bool
	}{
		{"api.gregale.dev", "/login", true},
		{"gregale.dev", "/dashboard/", true},
		{"api.gregale.dev", "/v1/apps", true},
		{"api.gregale.dev", "/hello", false},
		{"shop.gregale.app", "/login", false},
		{"shop.gregale.app", "/docs", false},
		{"shop.gregale.app", "/v1/apps", false},
		{"shop.example.com", "/dashboard/", false},
	} {
		t.Run(tc.host+tc.path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.Host = tc.host
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if got := rec.Header().Get("Content-Security-Policy") != ""; got != tc.want {
				t.Fatalf("CSP present = %v, want %v", got, tc.want)
			}
		})
	}
}

// A browser enforces every policy it receives, so a second one from the edge
// blocked what apid's own page allows.
func TestHttpsec_ApidPolicyReplacesTheEdges(t *testing.T) {
	const own = "default-src 'none'; form-action 'self' https:"
	apid := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth/connect" {
			w.Header().Set("Content-Security-Policy", own)
		}
	}))
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	t.Cleanup(apid.Close)
	for _, tc := range []struct{ name, target, path, want string }{
		{"apid's own", apid.URL, "/oauth/connect", own},
		{"apid sent none", apid.URL, "/login", "default-src 'self'"},
		{"apid is down", down.URL, "/oauth/connect", "default-src 'self'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := httpsec.Nonce(dashboardCSPGate, newApidProxy(tc.target, http.NotFoundHandler(), slog.New(slog.NewTextHandler(io.Discard, nil))))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
			got := rec.Header().Values("Content-Security-Policy")
			if len(got) != 1 || !strings.HasPrefix(got[0], tc.want) {
				t.Fatalf("policies = %q, want one starting %q", got, tc.want)
			}
		})
	}
}
