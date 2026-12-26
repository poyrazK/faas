package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/httpsec"
	"github.com/onebox-faas/faas/pkg/middleware"
)

// adr: 011
func TestControlPlaneProxyKeepsOneRequestIDAcrossApidRedirect(t *testing.T) {
	const edgeRequestID = "edge-request-2735"
	var apidRequestID string
	apid := middleware.RequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apidRequestID = r.Header.Get(api.RequestIDHeader)
		// Simulate apid's middleware writing the same ID that it reused.
		w.Header().Set(api.RequestIDHeader, apidRequestID)
		http.Redirect(w, r, "/login", http.StatusFound)
	}))
	controlPlane := httptest.NewServer(apid)
	t.Cleanup(controlPlane.Close)
	handler, err := newControlPlaneProxy(controlPlane.URL, http.NotFoundHandler(), slog.Default())
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "https://api.gregale.dev/dashboard", nil)
	req.Header.Set(api.RequestIDHeader, edgeRequestID)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if apidRequestID != edgeRequestID {
		t.Fatalf("apid request id = %q, want %q", apidRequestID, edgeRequestID)
	}
	if got := rec.Header().Values(api.RequestIDHeader); len(got) != 1 || got[0] != edgeRequestID {
		t.Fatalf("response request id headers = %v, want one %q", got, edgeRequestID)
	}
	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusFound)
	}
}

func TestControlPlaneProxyKeepsAPIOnControlPlane(t *testing.T) {
	t.Setenv("FAAS_APPS_DOMAIN", "gregale.dev")
	controlPlane := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("control-plane"))
	}))
	defer controlPlane.Close()

	compute := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("compute"))
	})
	handler, err := newControlPlaneProxy(controlPlane.URL, compute, slog.Default())
	if err != nil {
		t.Fatalf("newControlPlaneProxy: %v", err)
	}

	for _, tc := range []struct {
		path string
		want string
	}{
		{path: "/v1/whoami", want: "control-plane"},
		{path: "/v2/executions", want: "control-plane"},
		{path: "/v2/execution-workflows", want: "control-plane"},
		{path: "/v2/executions.zip", want: "compute"},
		{path: "/v2", want: "compute"},
		{path: "/v1/apps/demo/invoke", want: "control-plane"},
		{path: "/v1/apps/demo/logs", want: "compute"},
		{path: "/v1/apps/demo/logs/stream", want: "compute"},
		{path: "/v1/synthesize", want: "compute"},
		{path: "/v1/invocations:dispatch", want: "compute"},
		{path: "/v1/invocations:dispatch_batch", want: "compute"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://api.gregale.dev"+tc.path, nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if got := strings.TrimSpace(rec.Body.String()); got != tc.want {
				t.Fatalf("body = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestControlPlaneProxyPreservesTrustedIngressClient(t *testing.T) {
	var gotXFF, gotProto string
	controlPlane := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotXFF = r.Header.Get("X-Forwarded-For")
		gotProto = r.Header.Get("X-Forwarded-Proto")
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(controlPlane.Close)
	handler, err := newControlPlaneProxy(controlPlane.URL, http.NotFoundHandler(), slog.Default(),
		netip.MustParsePrefix("127.0.0.0/8"))
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "http://api.gregale.dev/v1/whoami", nil)
	req.RemoteAddr = "127.0.0.1:43210"
	req.Header.Set("X-Forwarded-For", "203.0.113.42")
	req.Header.Set("X-Forwarded-Proto", "https")
	handler.ServeHTTP(httptest.NewRecorder(), req)
	if gotXFF != "203.0.113.42" || gotProto != "https" {
		t.Fatalf("forwarding context = (%q, %q), want trusted client and https", gotXFF, gotProto)
	}
}

func TestControlPlaneProxyRejectsSpoofedForwardingContext(t *testing.T) {
	var gotXFF, gotProto string
	controlPlane := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotXFF = r.Header.Get("X-Forwarded-For")
		gotProto = r.Header.Get("X-Forwarded-Proto")
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(controlPlane.Close)
	handler, err := newControlPlaneProxy(controlPlane.URL, http.NotFoundHandler(), slog.Default(),
		netip.MustParsePrefix("127.0.0.0/8"))
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "http://api.gregale.dev/v1/whoami", nil)
	req.RemoteAddr = "198.51.100.9:43210"
	req.Header.Set("X-Forwarded-For", "203.0.113.42")
	req.Header.Set("X-Forwarded-Proto", "https")
	handler.ServeHTTP(httptest.NewRecorder(), req)
	if gotXFF != "198.51.100.9" || gotProto != "http" {
		t.Fatalf("forwarding context = (%q, %q), want immediate peer and http", gotXFF, gotProto)
	}
}

func TestControlPlaneProxyScopesHealthAndReadinessToPlatformHost(t *testing.T) {
	t.Setenv("FAAS_APPS_DOMAIN", "gregale.dev")
	controlPlane := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("platform-health"))
	}))
	defer controlPlane.Close()
	app := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("app-health"))
	})
	handler, err := newControlPlaneProxy(controlPlane.URL, app, slog.Default())
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		host string
		path string
		want string
	}{
		{host: "gregale.dev", path: "/healthz", want: "platform-health"},
		{host: "api.gregale.dev", path: "/healthz", want: "platform-health"},
		{host: "api.gregale.dev", path: "/readyz", want: "platform-health"},
		{host: "127.0.0.1:8080", path: "/readyz", want: "platform-health"},
		{host: "healthy-app.gregale.dev", path: "/healthz", want: "app-health"},
		{host: "healthy-app.gregale.dev", path: "/readyz", want: "app-health"},
		{host: "nonexistent.gregale.dev", path: "/readyz", want: "app-health"},
		{host: "customer.example", path: "/readyz", want: "app-health"},
	} {
		t.Run(tc.host+tc.path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://"+tc.host+tc.path, nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if got := rec.Body.String(); got != tc.want {
				t.Fatalf("body = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestControlPlaneProxyPreservesPublicReadinessStatus(t *testing.T) {
	t.Setenv("FAAS_APPS_DOMAIN", "gregale.dev")
	controlPlane := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/readyz" {
			t.Fatalf("path = %q, want /readyz", r.URL.Path)
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, "not-ready")
	}))
	t.Cleanup(controlPlane.Close)
	handler, err := newControlPlaneProxy(controlPlane.URL, http.NotFoundHandler(), slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "https://api.gregale.dev/readyz", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable || rec.Body.String() != "not-ready" {
		t.Fatalf("response = %d %q, want 503 not-ready", rec.Code, rec.Body.String())
	}
}

func TestControlPlaneProxyRoutesExactGitHubWebhookOnPlatformHost(t *testing.T) {
	t.Setenv("FAAS_APPS_DOMAIN", "gregale.dev")
	githubd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/webhooks/github" {
			t.Fatalf("githubd path = %q", r.URL.Path)
		}
		if got := r.Header.Get("X-Hub-Signature-256"); got != "sha256=test" {
			t.Fatalf("signature header = %q", got)
		}
		_, _ = io.WriteString(w, "githubd")
	}))
	t.Cleanup(githubd.Close)
	t.Setenv("FAAS_GITHUBD_LOOPBACK", githubd.URL)

	controlPlane := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(controlPlane.Close)
	compute := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "compute")
	})
	handler, err := newControlPlaneProxy(controlPlane.URL, compute, slog.Default())
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		host string
		path string
		want string
	}{
		{host: "api.gregale.dev", path: "/webhooks/github", want: "githubd"},
		{host: "gregale.dev", path: "/webhooks/github", want: "githubd"},
		{host: "app.gregale.dev", path: "/webhooks/github", want: "compute"},
		{host: "api.gregale.dev", path: "/webhooks/github/extra", want: "compute"},
	} {
		t.Run(tc.host+tc.path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "https://"+tc.host+tc.path, strings.NewReader("{}"))
			req.Header.Set("X-Hub-Signature-256", "sha256=test")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if got := rec.Body.String(); got != tc.want {
				t.Fatalf("body = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestControlPlaneProxyPublicEdgeOwnsStaticSecurityHeaders(t *testing.T) {
	controlPlane := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Add(httpsec.HeaderXFrameOptions, "inner-one")
		w.Header().Add(httpsec.HeaderXFrameOptions, "inner-two")
		w.Header().Set("X-Customer-Header", "preserved")
		w.WriteHeader(http.StatusOK)
	}))
	defer controlPlane.Close()
	handler, err := newControlPlaneProxy(controlPlane.URL, http.NotFoundHandler(), slog.Default())
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "http://gregale.dev/v1/whoami", nil)
	rec := httptest.NewRecorder()
	httpsec.Static(handler).ServeHTTP(rec, req)
	if got := rec.Header().Values(httpsec.HeaderXFrameOptions); len(got) != 1 || got[0] != httpsec.ValueXFrameOptions {
		t.Fatalf("X-Frame-Options = %v, want one canonical value", got)
	}
	if got := rec.Header().Get("X-Customer-Header"); got != "preserved" {
		t.Fatalf("customer header = %q, want preserved", got)
	}
}

func TestControlPlaneProxyDoesNotExposeMetricsDiscovery(t *testing.T) {
	var upstreamHits int
	controlPlane := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamHits++
		w.WriteHeader(http.StatusTeapot)
	}))
	t.Cleanup(controlPlane.Close)

	handler, err := newControlPlaneProxy(controlPlane.URL, http.NotFoundHandler(), slog.Default())
	if err != nil {
		t.Fatalf("newControlPlaneProxy: %v", err)
	}
	for _, path := range []string{
		"/v1/internal/metrics/targets",
		"/v1/internal/metrics/promtail-targets",
	} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://api.gregale.dev"+path, nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("status=%d, want 404", rec.Code)
			}
		})
	}
	if upstreamHits != 0 {
		t.Fatalf("upstream hits=%d, want 0", upstreamHits)
	}
}

func TestControlPlaneProxyScopesMetricsByHost(t *testing.T) {
	t.Setenv("FAAS_APPS_DOMAIN", "gregale.dev")
	controlPlane := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Fatal("platform /metrics must not reach apid")
	}))
	t.Cleanup(controlPlane.Close)
	app := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "customer_workload_metric 1\n")
	})
	handler, err := newControlPlaneProxy(controlPlane.URL, app, slog.Default())
	if err != nil {
		t.Fatal(err)
	}

	t.Run("platform API returns problem JSON", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "https://api.gregale.dev/metrics", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); !strings.Contains(got, "application/problem+json") {
			t.Fatalf("Content-Type = %q, want application/problem+json", got)
		}
		var problem api.Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
			t.Fatalf("decode problem: %v", err)
		}
		if problem.Code != api.CodeNotFound {
			t.Fatalf("problem code = %q, want %q", problem.Code, api.CodeNotFound)
		}
	})

	for _, host := range []string{"demo.gregale.dev", "customer.example"} {
		t.Run(host+" reaches workload", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "https://"+host+"/metrics", nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if got := rec.Body.String(); got != "customer_workload_metric 1\n" {
				t.Fatalf("body = %q, want customer workload response", got)
			}
		})
	}
}

func TestControlPlaneProxyServesAPIHostRobots(t *testing.T) {
	t.Setenv("FAAS_APPS_DOMAIN", "gregale.dev")
	controlPlane := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Fatal("API host robots.txt must not reach apid")
	}))
	t.Cleanup(controlPlane.Close)
	app := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "User-agent: *\nAllow: /\n")
	})
	handler, err := newControlPlaneProxy(controlPlane.URL, app, slog.Default())
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, method, host string
		wantStatus         int
		wantBody           string
	}{
		{name: "API host GET", method: http.MethodGet, host: "api.gregale.dev", wantStatus: http.StatusOK, wantBody: "User-agent: *\nDisallow: /\n"},
		{name: "API host with port", method: http.MethodGet, host: "api.gregale.dev:443", wantStatus: http.StatusOK, wantBody: "User-agent: *\nDisallow: /\n"},
		{name: "API host HEAD", method: http.MethodHead, host: "api.gregale.dev", wantStatus: http.StatusOK, wantBody: ""},
		{name: "API host POST", method: http.MethodPost, host: "api.gregale.dev", wantStatus: http.StatusMethodNotAllowed},
		{name: "app host keeps its own", method: http.MethodGet, host: "demo.gregale.dev", wantStatus: http.StatusOK, wantBody: "User-agent: *\nAllow: /\n"},
		{name: "custom domain keeps its own", method: http.MethodGet, host: "customer.example", wantStatus: http.StatusOK, wantBody: "User-agent: *\nAllow: /\n"},
		{name: "apex is not the API host", method: http.MethodGet, host: "gregale.dev", wantStatus: http.StatusOK, wantBody: "User-agent: *\nAllow: /\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "https://"+tc.host+"/robots.txt", nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
			if tc.wantStatus == http.StatusOK && rec.Body.String() != tc.wantBody {
				t.Fatalf("body = %q, want %q", rec.Body.String(), tc.wantBody)
			}
		})
	}
}

func TestControlPlaneProxyReportsUnavailableAPI(t *testing.T) {
	t.Setenv("FAAS_APPS_DOMAIN", "gregale.dev")
	handler, err := newControlPlaneProxy("http://127.0.0.1:1", http.NotFoundHandler(), slog.Default())
	if err != nil {
		t.Fatalf("newControlPlaneProxy: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "http://api.gregale.dev/v1/whoami", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	body, _ := io.ReadAll(rec.Result().Body)
	if !strings.Contains(string(body), "control_plane_unavailable") {
		t.Fatalf("body = %q, want control_plane_unavailable", body)
	}
}

func TestIsComputeOwnedLogsPath(t *testing.T) {
	for _, tc := range []struct {
		path string
		want bool
	}{
		{path: "/v1/apps/demo/logs", want: true},
		{path: "/v1/apps/demo/logs/stream", want: true},
		{path: "/v1/apps/demo/invoke", want: false},
		{path: "/v1/apps//logs", want: false},
	} {
		if got := isComputeOwnedLogsPath(tc.path); got != tc.want {
			t.Errorf("isComputeOwnedLogsPath(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestIsComputeOwnedGatewayPath(t *testing.T) {
	for _, tc := range []struct {
		path string
		want bool
	}{
		{path: "/v1/synthesize", want: true},
		{path: "/v1/invocations:dispatch", want: true},
		{path: "/v1/invocations:dispatch_batch", want: true},
		{path: "/v1/invocations", want: false},
		{path: "/v1/whoami", want: false},
		// ADR-741 debugger tunnel.
		{path: "/v1/apps/dev-api-0123/debug", want: true},
		{path: "/v1/apps/dev-api-0123/debug/x", want: false},
		{path: "/v1/apps/dev-api-0123/debugger", want: false},
		// ADR-1163 live job task output; the stored copy stays on apid.
		{path: "/v1/jobs/nightly/runs/5f0c/tasks/0/logs/stream", want: true},
		{path: "/v1/jobs/nightly/runs/5f0c/tasks/0/logs", want: false},
		// ADR-1037 / ADR-1330 interactive attach.
		{path: "/v1/apps/api/tasks/6f9619ff/attach", want: true},
		{path: "/v1/jobs/ir-abc/runs/5f0c/tasks/0/attach", want: true},
		{path: "/v1/jobs/ir-abc/runs/5f0c/tasks/0/attach/x", want: false},
		{path: "/v1/jobs/ir-abc/runs/5f0c/tasks/0", want: false},
		// ADR-20261027090013 sandbox data plane; the session and its ports
		// stay on apid.
		{path: "/v1/sandboxes/sbx-1/exec", want: true},
		{path: "/v1/sandboxes/sbx-1/files:list", want: true},
		{path: "/v1/sandboxes/sbx-1", want: false},
		{path: "/v1/sandboxes/sbx-1/ports", want: false},
	} {
		if got := isComputeOwnedGatewayPath(tc.path); got != tc.want {
			t.Errorf("isComputeOwnedGatewayPath(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

// The reserved apid paths are served on every Host, including app
// subdomains and custom domains, which run tenant code. A platform session
// must never be issued or honoured there: a visitor who signed in on
// attacker.gregale.dev/login gave the attacker's same-origin JavaScript a
// session apid accepted as same-origin, and the app received the cookie.
func TestControlPlaneProxyKeepsSessionsOffTenantHosts(t *testing.T) {
	t.Setenv("FAAS_APPS_DOMAIN", "gregale.dev")
	var gotCookie string
	controlPlane := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCookie = r.Header.Get("Cookie")
		http.SetCookie(w, &http.Cookie{Name: "faas_sid", Value: "issued"})
		w.WriteHeader(http.StatusOK)
	}))
	defer controlPlane.Close()
	compute := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusTeapot) })
	handler, err := newControlPlaneProxy(controlPlane.URL, compute, slog.Default())
	if err != nil {
		t.Fatal(err)
	}

	// Platform hosts keep the API and the dashboard session.
	for _, host := range []string{"gregale.dev", "api.gregale.dev", "operations.gregale.dev", "127.0.0.1"} {
		t.Run(host, func(t *testing.T) {
			gotCookie = ""
			req := httptest.NewRequest(http.MethodPost, "http://"+host+"/v1/keys", nil)
			req.AddCookie(&http.Cookie{Name: "faas_sid", Value: "victim"})
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || gotCookie == "" || rec.Header().Get("Set-Cookie") == "" {
				t.Fatalf("platform host %s: status %d cookie %q set-cookie %q, want the API with its session", host, rec.Code, gotCookie, rec.Header().Get("Set-Cookie"))
			}
		})
	}

	// ADR-480: on app, preview and customer hosts every reserved path belongs
	// to the app, so apid never sees (or issues) a session there.
	paths := []string{"/v1/keys", "/v1/whoami", "/v2/executions", "/v2/execution-workflows", "/status", "/docs", "/dashboard", "/login?next=%2Fdashboard", "/signup", "/logout", "/auth/reset/abc", "/cli-auth", "/oauth/callback"}
	for _, host := range []string{"attacker.gregale.dev", "pr-1-shop.gregale.dev", "customer.example"} {
		for _, path := range paths {
			gotCookie = ""
			req := httptest.NewRequest(http.MethodGet, "http://"+host+path, nil)
			req.AddCookie(&http.Cookie{Name: "faas_sid", Value: "victim"})
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusTeapot || gotCookie != "" {
				t.Errorf("GET %s%s = %d (apid saw cookie %q), want it served by the app", host, path, rec.Code, gotCookie)
			}
		}
	}
}

// The compute-owned /v1 endpoints keep entering the compute data plane on
// every host: the scheduler and the log stream address them that way.
func TestControlPlaneProxyKeepsComputeOwnedPathsOnEveryHost(t *testing.T) {
	t.Setenv("FAAS_APPS_DOMAIN", "gregale.dev")
	controlPlane := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer controlPlane.Close()
	compute := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	handler, err := newControlPlaneProxy(controlPlane.URL, compute, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"api.gregale.dev", "shop.gregale.dev"} {
		for _, path := range []string{"/v1/synthesize", "/v1/invocations:dispatch", "/v1/apps/shop/logs"} {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "http://"+host+path, nil))
			if rec.Code != http.StatusTeapot {
				t.Errorf("POST %s%s = %d, want the compute data plane", host, path, rec.Code)
			}
		}
	}
}

func TestDevBridgeControlPlaneIngressStreamsDuplex(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = http.NewResponseController(w).EnableFullDuplex()
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		_, _ = io.Copy(w, r.Body)
	}))
	defer upstream.Close()
	proxy, err := newControlPlaneProxy(upstream.URL, http.NotFoundHandler(), nil)
	if err != nil {
		t.Fatal(err)
	}
	edge := httptest.NewServer(proxy)
	defer edge.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	reader, writer := io.Pipe()
	go func() { <-ctx.Done(); _ = writer.CloseWithError(ctx.Err()) }()
	defer func() { _ = writer.Close() }()
	request, _ := http.NewRequestWithContext(ctx, "POST", edge.URL+"/v1/dev/bridges/session/traffic/echo", reader)
	request.Host = "api.gregale.dev"
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	payload := strings.Repeat("duplex", 10000)
	go func() { _, _ = io.WriteString(writer, payload); _ = writer.Close() }()
	body, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil || response.StatusCode != 200 || string(body) != payload {
		t.Fatalf("status=%d bytes=%d err=%v", response.StatusCode, len(body), err)
	}
}

// TestControlPlaneProxyTransportsApidGatewayErrorsAcrossWorker pins H9-134:
// a sync invoke that outlived apid's 25 s wait answered 504 long_poll_timeout,
// but the CLI saw Cloudflare's generic "Gateway Timeout" because only the
// runtime proxy carried 502/504 across the Worker hop as 409 + marker.
func TestControlPlaneProxyTransportsApidGatewayErrorsAcrossWorker(t *testing.T) {
	const problem = `{"code":"long_poll_timeout","status":504}`
	status := http.StatusGatewayTimeout
	errorCode := ""
	controlPlane := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// An upstream must not be able to forge the private marker.
		w.Header().Set("X-Faas-Edge-Original-Status", "200")
		if errorCode != "" {
			w.Header().Set("X-Faas-Error-Code", errorCode)
		}
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(problem))
	}))
	t.Cleanup(controlPlane.Close)
	handler, err := newControlPlaneProxy(controlPlane.URL, http.NotFoundHandler(), slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name       string
		upstream   int
		errorCode  string
		worker     bool
		restorable string
		wantStatus int
		wantMarker string
	}{
		{name: "504 behind the Worker", upstream: http.StatusGatewayTimeout, worker: true, wantStatus: http.StatusConflict, wantMarker: "504"},
		// An apid that marks its problems leaves them for PlatformErrorStatus
		// to send as 503 (ADR-20261030115139).
		{name: "marked 504 behind the Worker", upstream: http.StatusGatewayTimeout, errorCode: "long_poll_timeout", worker: true, wantStatus: http.StatusGatewayTimeout},
		{name: "502 behind a 502-aware Worker", upstream: http.StatusBadGateway, worker: true, restorable: "502,504", wantStatus: http.StatusConflict, wantMarker: "502"},
		{name: "502 behind an older Worker", upstream: http.StatusBadGateway, worker: true, wantStatus: http.StatusBadGateway},
		{name: "504 without the Worker", upstream: http.StatusGatewayTimeout, wantStatus: http.StatusGatewayTimeout},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status = tc.upstream
			errorCode = tc.errorCode
			req := httptest.NewRequest(http.MethodPost, "https://api.gregale.dev/v1/apps/demo/invoke", nil)
			if tc.worker {
				req.Header.Set("CF-Worker", "gregale.dev")
			}
			if tc.restorable != "" {
				req.Header.Set("X-Faas-Edge-Restorable", tc.restorable)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
			if got := rec.Header().Get("X-Faas-Edge-Original-Status"); got != tc.wantMarker {
				t.Fatalf("marker = %q, want %q", got, tc.wantMarker)
			}
			if got := rec.Body.String(); got != problem {
				t.Fatalf("body = %q, want apid's problem", got)
			}
		})
	}
}

// adr: 20261226130000 — the browsers' key directory is apid's on the API host
// and the app's on every other.
func TestControlPlaneProxyRoutesBrowserKeyDirectory(t *testing.T) {
	t.Setenv("FAAS_APPS_DOMAIN", "gregale.dev")
	controlPlane := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "apid") }))
	t.Cleanup(controlPlane.Close)
	app := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "app") })
	handler, err := newControlPlaneProxy(controlPlane.URL, app, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]string{"api.gregale.dev": "apid", "demo.gregale.dev": "app", "customer.example": "app"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://"+host+"/.well-known/http-message-signatures-directory", nil))
		if got := rec.Body.String(); got != want {
			t.Errorf("%s reached %q, want %q", host, got, want)
		}
	}
}
