package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

type fakeProductMCPReader struct {
	routes  map[string]state.ProductMCPRoute // by slug or host
	err     error
	lookups int
}

func (f *fakeProductMCPReader) ProductMCPRoute(_ context.Context, slug, host string) (state.ProductMCPRoute, error) {
	f.lookups++
	if f.err != nil {
		return state.ProductMCPRoute{}, f.err
	}
	for _, key := range []string{slug, host} {
		if route, ok := f.routes[key]; ok && key != "" {
			return route, nil
		}
	}
	return state.ProductMCPRoute{}, state.ErrNotFound
}

// adr: 20261223083954 — a product app's domains serve its customer MCP
// server at the catalog's path; every other request stays with the app.
func TestControlPlaneProxyServesProductMCPOnAppHosts(t *testing.T) {
	t.Setenv("FAAS_APPS_DOMAIN", "gregale.dev")
	var got *http.Request
	controlPlane := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(r.Context())
		_, _ = w.Write([]byte("control-plane"))
	}))
	defer controlPlane.Close()
	spoofed := ""
	compute := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		spoofed += r.Header.Get(api.ProductMCPPublicPathHeader)
		_, _ = w.Write([]byte("app"))
	})
	handler, err := newControlPlaneProxy(controlPlane.URL, compute, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	reader := &fakeProductMCPReader{routes: map[string]state.ProductMCPRoute{
		"exports":            {Slug: "exports", Path: "/mcp"},
		"agents":             {Slug: "agents", Path: "/agents/mcp"},
		"tools.customer.com": {Slug: "exports", Path: "/mcp"},
	}}
	routes := newProductMCPRoutes(reader, slog.Default())
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	routes.now = func() time.Time { return now }
	handler.(*controlPlaneProxy).productMCP = routes

	call := func(host, path string) string {
		t.Helper()
		got = nil
		req := httptest.NewRequest(http.MethodPost, "http://"+host+path, strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer gpk_test")
		req.Header.Set("Cookie", "session=tenant")
		req.Header.Set("Origin", "https://"+host)
		req.Header.Set("X-Product-Organization", "from-a-page")
		req.Header.Set(api.ProductMCPPublicPathHeader, "/spoofed/mcp")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return strings.TrimSpace(rec.Body.String())
	}
	for _, tc := range []struct{ host, path, want, forwarded string }{
		{"exports.gregale.dev", "/mcp", "control-plane", "/v1/product-control/customer/exports/mcp"},
		{"exports.gregale.dev:443", "/mcp", "control-plane", "/v1/product-control/customer/exports/mcp"},
		{"tools.customer.com", "/mcp", "control-plane", "/v1/product-control/customer/exports/mcp"},
		{"agents.gregale.dev", "/agents/mcp", "control-plane", "/v1/product-control/customer/agents/mcp"},
		// The server's OAuth resource metadata, under the same path.
		{"exports.gregale.dev", "/.well-known/oauth-protected-resource/mcp", "control-plane", "/v1/product-control/customer/exports/mcp-resource"},
		{"agents.gregale.dev", "/.well-known/oauth-protected-resource/agents/mcp", "control-plane", "/v1/product-control/customer/agents/mcp-resource"},
		{"agents.gregale.dev", "/.well-known/oauth-protected-resource/mcp", "app", ""},
		{"exports.gregale.dev", "/.well-known/oauth-protected-resource", "app", ""},
		{"exports.gregale.dev", "/.well-known/oauth-authorization-server/mcp", "app", ""},
		{"agents.gregale.dev", "/mcp", "app", ""},        // its catalog names another path
		{"exports.gregale.dev", "/mcp/", "app", ""},      // the exact path only
		{"exports.gregale.dev", "/", "app", ""},          // the app's own pages
		{"exports.gregale.dev", "/v1/whoami", "app", ""}, // no other API route on an app host
		{"plain.gregale.dev", "/mcp", "app", ""},         // an app that is no product
		{"other.customer.com", "/mcp", "app", ""},        // an unknown custom domain
		{"pr-1.exports.gregale.dev", "/mcp", "app", ""},  // not the app's own host
		{"api.gregale.dev", "/mcp", "app", ""},           // platform hosts keep their own routes
		{"exports.gregale.dev", "/v1/product-control/customer/exports/mcp", "app", ""},
	} {
		body := call(tc.host, tc.path)
		if body != tc.want {
			t.Errorf("%s%s = %q; want %q", tc.host, tc.path, body, tc.want)
			continue
		}
		if tc.forwarded == "" {
			continue
		}
		if got == nil || got.URL.Path != tc.forwarded || got.Header.Get("Authorization") != "Bearer gpk_test" {
			t.Fatalf("%s%s forwarded %+v; want %s with the bearer", tc.host, tc.path, got, tc.forwarded)
		}
		if got.Header.Get("Cookie") != "" || got.Header.Get("X-Product-Organization") != "" || got.Header.Get("Origin") != "" {
			t.Errorf("%s%s forwarded browser credentials: %v", tc.host, tc.path, got.Header)
		}
		if public := strings.TrimPrefix(tc.path, api.ProductMCPResourceMetadataPrefix); got.Header.Get(api.ProductMCPPublicPathHeader) != public {
			t.Errorf("%s%s forwarded public path %q; want %q", tc.host, tc.path, got.Header.Get(api.ProductMCPPublicPathHeader), public)
		}
		if host := strings.Split(tc.host, ":")[0]; !strings.HasPrefix(got.Host, host) {
			t.Errorf("%s%s forwarded Host %q; want the app's", tc.host, tc.path, got.Host)
		}
	}

	if spoofed != "" {
		t.Errorf("a caller's own public path header reached an app: %q", spoofed)
	}

	// Answers are remembered per host, misses included, for the TTL; a
	// path that cannot be an MCP path never asks.
	reader.lookups = 0
	call("exports.gregale.dev", "/mcp")
	call("exports.gregale.dev", "/mcp")
	call("plain.gregale.dev", "/mcp")
	call("exports.gregale.dev", "/index.html")
	if reader.lookups != 0 {
		t.Fatalf("%d lookups for remembered hosts; want none", reader.lookups)
	}
	now = now.Add(productMCPRouteTTL + time.Second)
	delete(reader.routes, "exports")
	if body := call("exports.gregale.dev", "/mcp"); body != "app" || reader.lookups != 1 {
		t.Fatalf("after the TTL = %q with %d lookups; want the app and one lookup", body, reader.lookups)
	}

	// A failed lookup leaves an unknown host's request with the app, and
	// stands for a short while instead of being repeated per request.
	reader.err = errors.New("database unavailable")
	reader.lookups = 0
	if body := call("new.gregale.dev", "/mcp"); body != "app" {
		t.Fatalf("lookup failure = %q; want the app", body)
	}
	call("new.gregale.dev", "/mcp")
	if reader.lookups != 1 {
		t.Fatalf("%d lookups while the failure stands; want 1", reader.lookups)
	}
	reader.err = nil
	reader.routes["new"] = state.ProductMCPRoute{Slug: "new", Path: "/mcp"}
	now = now.Add(productMCPErrorTTL + time.Second)
	if body := call("new.gregale.dev", "/mcp"); body != "control-plane" || reader.lookups != 2 {
		t.Fatalf("after a failed lookup = %q with %d lookups; want a fresh lookup", body, reader.lookups)
	}
	// A product's host keeps its last answer while the read fails: its
	// customers' calls never fall through to the app.
	now = now.Add(productMCPRouteTTL + time.Second)
	reader.err = errors.New("database unavailable")
	if body := call("new.gregale.dev", "/mcp"); body != "control-plane" {
		t.Fatalf("known product host during a failed lookup = %q; want the API", body)
	}
	reader.err = nil

	// With the release gate off the edge takes no path from an app.
	on := false
	routes.enabled = func() bool { return on }
	if body := call("new.gregale.dev", "/mcp"); body != "app" {
		t.Fatalf("gate off = %q; want the app", body)
	}
	on = true

	// A compute edge runs no API: it hands the request, unchanged, to the
	// control plane's edge.
	var relayed *http.Request
	handler.(*controlPlaneProxy).productMCPForward = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		relayed = r
		_, _ = w.Write([]byte("control-plane-edge"))
	})
	if body := call("new.gregale.dev", "/mcp"); body != "control-plane-edge" || relayed.URL.Path != "/mcp" || relayed.Header.Get(api.ProductMCPPublicPathHeader) != "" {
		t.Fatalf("compute edge = %q %v; want the request relayed as it came", body, relayed)
	}
	if newProductMCPRoutes(nil, nil) != nil {
		t.Fatal("no reader, no routes")
	}
}

// adr: 20261223083954 am. 1 — a product whose owner has lost Product Control
// gets its MCP path back: the edge decides the product_control flag for the
// owner's account on every request.
func TestControlPlaneProxyLeavesMCPPathOfUnreleasedOwnerWithApp(t *testing.T) {
	t.Setenv("FAAS_APPS_DOMAIN", "gregale.dev")
	controlPlane := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("control-plane")) }))
	defer controlPlane.Close()
	handler, err := newControlPlaneProxy(controlPlane.URL, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("app")) }), slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	const released, revoked = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	reader := &fakeProductMCPReader{routes: map[string]state.ProductMCPRoute{
		"exports": {Slug: "exports", Path: "/mcp", AccountID: released},
		"reports": {Slug: "reports", Path: "/mcp", AccountID: revoked},
	}}
	flags := platformflags.NewSet(nil)
	routes := newProductMCPRoutes(reader, slog.Default())
	stale := false
	routes.released = productControlReleased(flags, func() bool { return stale })
	handler.(*controlPlaneProxy).productMCP = routes
	send := func(host, authorization string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "http://"+host+"/mcp", strings.NewReader("{}"))
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	call := func(host string) string {
		t.Helper()
		return strings.TrimSpace(send(host, "").Body.String())
	}
	write := func(version int64, def platformflags.Definition) {
		t.Helper()
		raw, err := json.Marshal(def)
		if err != nil {
			t.Fatal(err)
		}
		if err := flags.Apply(platformflags.ConfigKey(platformflags.ProductControl), raw, version); err != nil {
			t.Fatal(err)
		}
	}
	on := true

	// No operator has written the flag: apid's startup switch decides, which
	// the edge cannot see, so the edge serves and the API answers.
	for _, host := range []string{"exports.gregale.dev", "reports.gregale.dev"} {
		if body := call(host); body != "control-plane" {
			t.Fatalf("%s before the flag is written = %q; want the API", host, body)
		}
	}
	write(1, platformflags.Definition{Enabled: true, Rules: []platformflags.Rule{{ID: "owners", Accounts: []string{released}, Value: &on}}})
	if body := call("exports.gregale.dev"); body != "control-plane" {
		t.Fatalf("a released owner's path = %q; want the API", body)
	}
	if body := call("reports.gregale.dev"); body != "app" {
		t.Fatalf("an unreleased owner's path = %q; want the app", body)
	}
	// A customer's key is a credential for the API: the edge answers 404
	// itself and the unreleased owner's app never sees it. Any other
	// request, a token of the owner's own Auth app included, is the app's.
	for _, key := range []string{"Bearer gpk_0123abcd_secret", "bearer  gpk_0123abcd_secret"} {
		if rec := send("reports.gregale.dev", key); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), api.CodeNotFound) {
			t.Fatalf("a customer key to an unreleased owner's path (%q) = %d %q; want the edge's 404", key, rec.Code, rec.Body.String())
		}
	}
	if rec := send("reports.gregale.dev", "Bearer eyJhbGciOi.token"); strings.TrimSpace(rec.Body.String()) != "app" {
		t.Fatalf("another bearer token to an unreleased owner's path = %d %q; want the app", rec.Code, rec.Body.String())
	}
	if rec := send("exports.gregale.dev", "Bearer gpk_0123abcd_secret"); strings.TrimSpace(rec.Body.String()) != "control-plane" {
		t.Fatalf("a customer key to a released owner's path = %d %q; want the API", rec.Code, rec.Body.String())
	}
	// The newest value could not be applied here: the value held is not the
	// one apid decides by, so the edge serves and the API decides.
	stale = true
	if body := call("reports.gregale.dev"); body != "control-plane" {
		t.Fatalf("with an unapplied flag value = %q; want the API", body)
	}
	stale = false
	// The decision is made on each request, not remembered with the route.
	lookups := reader.lookups
	write(2, platformflags.Definition{Enabled: true, Rules: []platformflags.Rule{{ID: "owners", Accounts: []string{released, revoked}, Value: &on}}})
	if body := call("reports.gregale.dev"); body != "control-plane" || reader.lookups != lookups {
		t.Fatalf("after release = %q with %d new lookups; want the API and none", body, reader.lookups-lookups)
	}
	write(3, platformflags.Definition{})
	for _, host := range []string{"exports.gregale.dev", "reports.gregale.dev"} {
		if body := call(host); body != "app" {
			t.Fatalf("%s with the flag off = %q; want the app", host, body)
		}
	}
}
