package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/httpsec"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/webbotauth"
)

// controlPlaneProxy keeps the API surface on the control-plane host. App
// routes continue to the compute gateway, but a compute outage can never turn
// /v1, dashboard, auth, or health traffic into a gateway 502.
type controlPlaneProxy struct {
	target      *url.URL
	next        http.Handler
	proxy       *httputil.ReverseProxy
	githubProxy *httputil.ReverseProxy
	mcpProxy    *httputil.ReverseProxy
	productMCP  *productMCPRoutes
	// productMCPForward, on a compute edge, takes a product MCP request to
	// the control plane's edge.
	productMCPForward http.Handler
	// agentPages, with agentPageForward on a compute edge, serves the hosts
	// of sellers' agents pages.
	agentPages          *agentPageHosts
	agentPageForward    http.Handler
	log                 *slog.Logger
	platformDomain      string
	trustedIngressCIDRs []netip.Prefix
}

func newControlPlaneProxy(rawTarget string, next http.Handler, log *slog.Logger, trustedIngressCIDRs ...netip.Prefix) (http.Handler, error) {
	target, err := url.Parse(rawTarget)
	if err != nil || target.Scheme == "" || target.Host == "" || target.Path != "" {
		return nil, fmt.Errorf("control-plane API target must be an absolute URL, got %q", rawTarget)
	}
	if log == nil {
		log = slog.Default()
	}

	p := &controlPlaneProxy{
		target: target, next: next, log: log, platformDomain: platformDomain(),
		trustedIngressCIDRs: append([]netip.Prefix(nil), trustedIngressCIDRs...),
	}
	p.proxy = &httputil.ReverseProxy{
		Rewrite: func(req *httputil.ProxyRequest) {
			req.SetURL(target)
			req.Out.Host = req.In.Host
			// Keep the edge's correlation id as a singleton across the
			// public→apid hop. The outer boundary normally stamps it;
			// this explicit Set also keeps direct proxy use deterministic.
			req.Out.Header.Set(api.RequestIDHeader, req.In.Header.Get(api.RequestIDHeader))
			req.Out.Header.Del("X-Forwarded-For")
			req.Out.Header.Del("X-Forwarded-Host")
			req.Out.Header.Del("X-Forwarded-Proto")
			clientIP, proto := gateway.CanonicalForwardingContext(req.In, p.trustedIngressCIDRs)
			if clientIP != "" {
				req.Out.Header.Set("X-Forwarded-For", clientIP)
			}
			req.Out.Header.Set("X-Forwarded-Proto", proto)
			if !isPlatformSessionHost(req.In.Host, p.platformDomain) {
				agentPageRequestCookie(req.In, req.Out.Header)
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			// The outer gatewayd-public middleware owns these headers.
			httpsec.StripStaticHeaders(resp.Header)
			if resp.Request != nil && !isPlatformSessionHost(resp.Request.Host, p.platformDomain) {
				agentPageResponseCookie(resp.Request, resp.Header)
			}
			// httputil.ReverseProxy copies response headers with Add.
			// Drop apid's copy so the edge's already-stamped value is
			// the only customer-visible X-Faas-Request-ID.
			resp.Header.Del(api.RequestIDHeader)
			// Cloudflare replaces origin 502/504 bodies; carry apid's
			// problem across the Worker hop like the runtime proxy does.
			gateway.EncodeEdgeTransportResponse(resp)
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if clientLeftControlPlaneRequest(r, err) {
				// The caller gave up (a probe timing out, a closed tab):
				// apid did not fail, so this is not an error and nobody
				// reads the answer (prod 2026-11-16: three /readyz probes
				// logged ERROR while apid restarted).
				log.Info("control-plane API request abandoned by client", "path", r.URL.Path)
				w.WriteHeader(statusClientClosedRequest)
				return
			}
			log.Error("control-plane API upstream unavailable", "path", r.URL.Path, "err", err)
			api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "control_plane_unavailable", "Control plane unavailable", "the control-plane API is not reachable"))
		},
	}
	githubTargetText := strings.TrimSpace(os.Getenv("FAAS_GITHUBD_LOOPBACK"))
	if githubTargetText == "" {
		githubTargetText = "http://127.0.0.1:8083"
	}
	githubTarget, githubErr := url.Parse(githubTargetText)
	if githubErr != nil || githubTarget.Scheme == "" || githubTarget.Host == "" || githubTarget.Path != "" {
		return nil, fmt.Errorf("githubd target must be an absolute URL, got %q", githubTargetText)
	}
	p.githubProxy = &httputil.ReverseProxy{
		Rewrite: func(req *httputil.ProxyRequest) {
			req.SetURL(githubTarget)
			req.Out.Host = req.In.Host
			req.Out.Header.Set(api.RequestIDHeader, req.In.Header.Get(api.RequestIDHeader))
			req.Out.Header.Del("X-Forwarded-For")
			req.Out.Header.Del("X-Forwarded-Host")
			req.Out.Header.Del("X-Forwarded-Proto")
			clientIP, proto := gateway.CanonicalForwardingContext(req.In, p.trustedIngressCIDRs)
			if clientIP != "" {
				req.Out.Header.Set("X-Forwarded-For", clientIP)
			}
			req.Out.Header.Set("X-Forwarded-Proto", proto)
		},
		ModifyResponse: func(resp *http.Response) error {
			httpsec.StripStaticHeaders(resp.Header)
			resp.Header.Del(api.RequestIDHeader)
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			log.Error("githubd upstream unavailable", "path", r.URL.Path, "err", err)
			api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "github_integration_unavailable", "GitHub integration unavailable", "the GitHub webhook receiver is not reachable"))
		},
	}
	if err := p.configureMCPBridge(strings.TrimSpace(os.Getenv("FAAS_MCP_BRIDGE_LOOPBACK"))); err != nil {
		return nil, err
	}
	return p, nil
}

// mcpFlowCookie is the hosted management MCP bridge's browser-flow cookie
// (pkg/mcpmanagement oauth_browser.go). It is the only cookie that crosses to
// the bridge or back: apid's session never reaches it.
const mcpFlowCookie = "__Host-gregale-mcp-flow"

// configureMCPBridge routes the hosted management MCP bridge
// (ADR-20261026195952), which is optional and loopback-only on the
// control-plane host. Unset leaves its paths to the compute data plane, as
// before.
func (p *controlPlaneProxy) configureMCPBridge(targetText string) error {
	if targetText == "" {
		return nil
	}
	target, err := url.Parse(targetText)
	if err != nil || target.Scheme == "" || target.Host == "" || target.Path != "" {
		return fmt.Errorf("MCP bridge target must be an absolute URL, got %q", targetText)
	}
	p.mcpProxy = &httputil.ReverseProxy{
		Rewrite: func(req *httputil.ProxyRequest) {
			req.SetURL(target)
			req.Out.Host = req.In.Host
			req.Out.Header.Set(api.RequestIDHeader, req.In.Header.Get(api.RequestIDHeader))
			req.Out.Header.Del("X-Forwarded-For")
			req.Out.Header.Del("X-Forwarded-Host")
			req.Out.Header.Del("X-Forwarded-Proto")
			clientIP, proto := gateway.CanonicalForwardingContext(req.In, p.trustedIngressCIDRs)
			if clientIP != "" {
				req.Out.Header.Set("X-Forwarded-For", clientIP)
			}
			req.Out.Header.Set("X-Forwarded-Proto", proto)
			req.Out.Header.Del("Cookie")
			if flow, err := req.In.Cookie(mcpFlowCookie); err == nil {
				req.Out.AddCookie(flow)
			}
		},
		// Streamable HTTP answers with server-sent events.
		FlushInterval: -1,
		ModifyResponse: func(resp *http.Response) error {
			httpsec.StripStaticHeaders(resp.Header)
			resp.Header.Del(api.RequestIDHeader)
			cookies := resp.Header.Values("Set-Cookie")
			resp.Header.Del("Set-Cookie")
			for _, cookie := range cookies {
				if strings.HasPrefix(cookie, mcpFlowCookie+"=") {
					resp.Header.Add("Set-Cookie", cookie)
				}
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			p.log.Error("management MCP bridge unavailable", "path", r.URL.Path, "err", err)
			api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "mcp_unavailable", "Management MCP unavailable", "the hosted management MCP server is not reachable"))
		},
	}
	return nil
}

// isMCPBridgePath reports the hosted bridge's paths: its resource, its
// path-scoped OAuth endpoints and uploads under /mcp/, and its metadata
// documents for the issuer https://api.<platform domain>/mcp.
func isMCPBridgePath(path string) bool {
	switch path {
	case "/mcp", "/.well-known/oauth-protected-resource/mcp", "/.well-known/oauth-authorization-server/mcp", "/.well-known/openid-configuration/mcp":
		return true
	}
	return strings.HasPrefix(path, "/mcp/")
}

// isAPIHost is the platform API host exactly; the bridge serves no other.
func isAPIHost(rawHost, platformDomain string) bool {
	domain := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(platformDomain)), ".")
	return domain != "" && hostWithoutPort(rawHost) == "api."+domain
}

func (p *controlPlaneProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/v1/dev/bridges/") {
		_ = http.NewResponseController(w).EnableFullDuplex()
	}
	// Stamp the public boundary even when this handler is exercised without
	// gatewayd-public's outer middleware (unit tests and embedded callers).
	// The same value is forwarded to apid, whose middleware reuses it.
	requestID := r.Header.Get(api.RequestIDHeader)
	if requestID == "" {
		requestID = middleware.NewRequestID()
	}
	r.Header.Set(api.RequestIDHeader, requestID)
	w.Header().Set(api.RequestIDHeader, requestID)

	if p.serveAgentPage(w, r) {
		return
	}

	// githubd is loopback-only on the control-plane host. Route the exact
	// public webhook endpoint here before the generic compute data plane; app
	// and custom-domain workloads may still own the same path on their hosts.
	// githubd remains the authority for method, body-limit, signature, and
	// delivery de-duplication checks.
	if r.URL.Path == "/webhooks/github" && isPlatformHealthHost(r.Host, p.platformDomain) {
		p.githubProxy.ServeHTTP(w, r)
		return
	}
	if p.mcpProxy != nil && isMCPBridgePath(r.URL.Path) && isAPIHost(r.Host, p.platformDomain) {
		p.mcpProxy.ServeHTTP(w, r)
		return
	}
	if p.serveProductMCP(w, r) {
		return
	}
	// Prometheus consumes this registry-backed service-discovery endpoint only
	// over apid's loopback listener. Do not let the public control-plane proxy
	// turn it into an externally reachable API route.
	if r.URL.Path == "/v1/internal/metrics/targets" ||
		r.URL.Path == "/v1/internal/metrics/promtail-targets" {
		http.NotFound(w, r)
		return
	}
	// The platform API has no public Prometheus surface. Customer app hosts,
	// however, may legitimately implement /metrics themselves, so keep those
	// requests on the ordinary compute data plane.
	if r.URL.Path == "/metrics" && isPlatformHealthHost(r.Host, p.platformDomain) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound,
			"Not found", "the requested API route does not exist"))
		return
	}
	// The API host serves JSON endpoints, not pages. Endpoint URLs quoted in
	// docs and code otherwise get crawled and reported as 404/4xx pages. Only
	// the exact API host: the apex site and app hosts keep their own
	// robots.txt.
	if r.URL.Path == "/robots.txt" && isAPIHost(r.Host, p.platformDomain) {
		serveAPIHostRobots(w, r)
		return
	}
	// ADR-20261226130000: the key directory of Gregale's signed browser
	// requests. On any other host the path belongs to the app.
	if r.URL.Path == webbotauth.DirectoryPath && isAPIHost(r.Host, p.platformDomain) {
		p.proxy.ServeHTTP(w, r)
		return
	}
	if r.URL.Path == apid.ApidRootHealthz || r.URL.Path == apid.ApidRootReadyz {
		if isPlatformHealthHost(r.Host, p.platformDomain) {
			p.proxy.ServeHTTP(w, r)
			return
		}
		p.next.ServeHTTP(w, r)
		return
	}
	if r.URL.Path == "/" && hostWithoutPort(r.Host) == "sales."+p.platformDomain {
		p.proxy.ServeHTTP(w, r)
		return
	}
	if apid.IsApidPath(r.URL.Path) && !isComputeOwnedGatewayPath(r.URL.Path) {
		// ADR-480 (amends spec §4.1.1): platform paths are reserved on
		// platform hosts only. App subdomains, previews and customer
		// domains run tenant code, so /v1, /status, /docs, /login,
		// /oauth/* and the rest belong to the app there. This also keeps
		// platform sessions off tenant origins entirely: a session issued
		// on attacker.<apps domain>/login was readable by the attacker's
		// same-origin JavaScript.
		if !isPlatformSessionHost(r.Host, p.platformDomain) {
			p.next.ServeHTTP(w, r)
			return
		}
		p.proxy.ServeHTTP(w, r)
		return
	}
	p.next.ServeHTTP(w, r)
}

// apiHostRobotsTxt asks every crawler to skip the whole API host.
const apiHostRobotsTxt = "User-agent: *\nDisallow: /\n"

func serveAPIHostRobots(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		api.WriteProblem(w, api.NewProblem(http.StatusMethodNotAllowed, api.CodeMethodNotAllowed,
			"Method not allowed", "robots.txt supports GET and HEAD"))
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write([]byte(apiHostRobotsTxt))
}

// platformDomain is the domain whose apex, api. and operations. hosts are
// platform-owned (ADR-20261026100000: FAAS_PLATFORM_DOMAIN, else
// FAAS_APPS_DOMAIN, else gregale.dev).
func platformDomain() string {
	return hostidentity.Configured().Platform
}

// isPlatformSessionHost reports whether Host is a platform-owned origin that
// may carry the dashboard session: the apex, the API host, the operator
// console, or a direct loopback/IP probe. Every other Host is an app
// subdomain or a customer domain and runs tenant code.
func isPlatformSessionHost(rawHost, platformDomain string) bool {
	return apid.IsPlatformHost(rawHost, platformDomain)
}

// isPlatformHealthHost scopes the public platform probe to the apex/API host
// (plus direct loopback/IP probes used by rollout tooling). Wildcard app and
// custom-domain Hosts must route /healthz through the app data plane.
func isPlatformHealthHost(rawHost, platformDomain string) bool {
	host := hostWithoutPort(rawHost)
	domain := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(platformDomain)), ".")
	if host == "localhost" || net.ParseIP(host) != nil {
		return true
	}
	return domain != "" && (host == domain || host == "api."+domain)
}

func hostWithoutPort(rawHost string) string {
	return apid.HostWithoutPort(rawHost)
}

// isComputeOwnedGatewayPath lists the internal gateway endpoints that need
// the compute data plane even though they live under /v1. The scheduler now
// points at the local public gateway, so these paths must bypass the local
// control-plane API proxy and enter the same dynamic compute pool as app
// traffic. The synth handler enforces its own internal-service auth gate on
// the compute side.
func isComputeOwnedGatewayPath(path string) bool {
	return isComputeOwnedLogsPath(path) ||
		api.IsAppTaskAttachPath(path) ||
		api.IsJobTaskLogStreamPath(path) ||
		api.IsJobTaskAttachPath(path) ||
		api.IsSandboxDataPath(path) ||
		path == "/v1/synthesize" ||
		path == "/v1/invocations:dispatch" ||
		path == "/v1/invocations:dispatch_batch"
}

func isComputeOwnedLogsPath(path string) bool {
	const prefix = "/v1/apps/"
	if len(path) <= len(prefix) || path[:len(prefix)] != prefix {
		return false
	}
	rest := path[len(prefix):]
	separator := -1
	for i := range rest {
		if rest[i] == '/' {
			separator = i
			break
		}
	}
	if separator <= 0 {
		return false
	}
	tail := rest[separator:]
	// ADR-741: the `gregale dev --debug` tunnel is served by the compute
	// gateway beside the log stream.
	return tail == "/logs" || tail == "/debug" || len(tail) > len("/logs/") && tail[:len("/logs/")] == "/logs/"
}

// statusClientClosedRequest is nginx's 499: the client went away before a
// response was written.
const statusClientClosedRequest = 499

// clientLeftControlPlaneRequest reports whether a proxy error is only the
// client's own cancellation reaching the upstream call.
func clientLeftControlPlaneRequest(r *http.Request, err error) bool {
	return errors.Is(err, context.Canceled) && errors.Is(r.Context().Err(), context.Canceled)
}
