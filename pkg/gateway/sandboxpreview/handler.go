// Package sandboxpreview serves sandbox preview hosts (ADR-20261027090013
// §11): https://<port>-<sandbox id>.<preview domain> reaches the exposed
// guest port of a live session. gatewayd-internal serves it; the session
// node's vmmd connects to the guest port through guest-init over vsock
// (sandboxproto port_connect), so no guest port is ever reachable on the
// host's network.
//
// A preview host's route, its session's placement, plan and exposed ports,
// is read once and cached for RouteCacheTTL, misses included, so requests
// do not read Postgres. A private port answers only requests carrying its
// preview token (bearer, or the host-only cookie a browser gets by opening
// the URL with ?gregale_preview_token=); a public port answers anyone.
// Unknown hosts, ports that are not exposed, requests without a valid token
// and clients outside the port's IP allowlist (ADR-20261224140700) answer
// 404, like an absent route.
package sandboxpreview

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"
	"golang.org/x/time/rate"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxstream"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
)

// RouteCacheTTL is how long a route, or its absence, is cached. A port
// stops being served at most this long after it is removed.
const RouteCacheTTL = 5 * time.Second

// CookieName is the host-only cookie a private preview's token rides in.
const CookieName = "__Host-gregale_preview"

// Route is what serving a session's preview hosts needs.
type Route struct {
	AccountID string
	Plan      api.Plan
	Live      bool
	// Paused: the session is paused or pausing, so it runs on no VM until
	// something resumes it. A resuming session is not paused.
	Paused     bool
	NodeID     string
	InstanceID string
	// Ports maps each exposed port to its visibility.
	Ports map[int]string
	// AllowedIPs are the account's and the ports' IP allowlists
	// (ADR-20261224140700).
	AllowedIPs api.SandboxAllowlists
	// Domains are the account's own verified preview domains.
	Domains []string
}

// serves reports whether the route's session answers on domain, one of its
// account's own.
func (r Route) serves(domain string) bool {
	return api.SandboxPreviewDomainsMax[r.Plan.PlanIndex()] > 0 && slices.Contains(r.Domains, domain)
}

// ErrNoRoute is a session that does not exist.
var ErrNoRoute = errors.New("sandboxpreview: no such session")

// Routes reads a session's route; ErrNoRoute when there is none.
type Routes interface {
	PreviewRoute(ctx context.Context, sandboxID string) (Route, error)
}

// Tokens verifies preview tokens; *sandboxtoken.Verifier implements it.
type Tokens interface {
	VerifyPreview(token string, now time.Time) (sandboxtoken.PreviewClaims, error)
}

// Nodes leases a node's vmmd client; gateway.NodeClientCache implements it.
type Nodes interface {
	ClientFor(ctx context.Context, nodeID string) (vmmdpb.VmmdClient, io.Closer, bool)
}

// Handler serves preview hosts under Domain. Now is time.Now unless set.
// Resumer, when set, resumes a paused session for a private port's request
// that carries the port's preview token (resume.go); nil keeps such a
// request's 503.
//
// Admit, when set, enrolls a request for a live session's exposed port under
// the session's account traffic security scope and stamps the snapshot on
// the response (ADR-570): the public hop refuses a successful compute-owned
// answer without one, the token redirect included, so a production gateway
// must set it. It returns the context the request runs on, which ends when
// the account is revoked, and the release to run once the response is
// complete, or ok=false after writing the refusal.
type Handler struct {
	Domain string
	Routes Routes
	// Names finds ports' chosen names; nil serves none.
	Names   Names
	Tokens  Tokens
	Nodes   Nodes
	Resumer Resumer
	Admit   func(ctx context.Context, w http.ResponseWriter, r *http.Request, accountID string) (context.Context, func(), bool)
	Log     *slog.Logger
	Now     func() time.Time
	// Calls keeps connections through a move of their session; nil opens
	// plain ones.
	Calls *sandboxstream.Calls
	// AnswerTimeout is how long the guest's server has to send its response
	// headers; zero means answerTimeout. Tests shorten it.
	AnswerTimeout time.Duration

	once    sync.Once
	proxy   *httputil.ReverseProxy
	group   singleflight.Group
	mu      sync.Mutex
	routes  map[string]cachedRoute
	session map[string]*sessionUse
	names   nameCache
}

type cachedRoute struct {
	route   Route
	found   bool
	expires time.Time
}

// sessionUse is one session's request rate and open connections.
type sessionUse struct {
	limiter *rate.Limiter
	conns   int
	used    time.Time
}

// target is where one proxied request goes.
type target struct {
	sandboxID, nodeID, instanceID string
	port                          int
	// token is a private port's preview token; retried marks a request
	// already sent again after the session was found elsewhere.
	token   string
	retried bool
	// connected is set once the guest's server has accepted the connection,
	// so a timeout after it is the server's and one before it is not.
	connected *atomic.Bool
}

type targetKey struct{}

// Match reports whether host is one of this handler's preview hosts.
func (h *Handler) Match(host string) bool {
	_, _, ok := api.ParseSandboxPreviewHost(hostOnly(host), h.Domain)
	return ok
}

// MatchCustom reports whether host is a preview host on one of the session's
// account's own domains (ADR-20261225220552 §3), as <port>-<sandbox id> or as a
// port's chosen name (names.go). Any other host, a session that does not exist
// and a domain of another account are false, and the request routes like any
// other. A failed read is true: ServeHTTP answers it 503 instead of letting it
// look like an unknown app.
func (h *Handler) MatchCustom(ctx context.Context, host string) bool {
	h.once.Do(h.init)
	_, id, domain, ok, err := h.split(ctx, hostOnly(host))
	if err != nil {
		return true
	}
	if !ok || domain == h.Domain {
		return false
	}
	route, found, err := h.route(ctx, id)
	return err != nil || (found && route.serves(domain))
}

func hostOnly(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.once.Do(h.init)
	port, id, domain, ok, err := h.split(r.Context(), hostOnly(r.Host))
	if err != nil {
		h.log().Warn("sandbox preview: read chosen name", "err", err)
		writeUnavailable(w, "the preview could not be routed; retry")
		return
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	route, found, err := h.route(r.Context(), id)
	if err != nil {
		h.log().Warn("sandbox preview: read route", "sandbox_id", id, "err", err)
		writeUnavailable(w, "the preview could not be routed; retry")
		return
	}
	if domain != h.Domain && !route.serves(domain) {
		http.NotFound(w, r)
		return
	}
	visibility := route.Ports[port]
	// The allowlist comes before the token, the rate limit and any resume: an
	// address that is not on it learns nothing and wakes nothing.
	if !found || !route.Live || visibility == "" || !route.AllowedIPs.Allows(port, clientAddr(r)) {
		http.NotFound(w, r)
		return
	}
	if h.Admit != nil {
		ctx, release, ok := h.Admit(r.Context(), w, r, route.AccountID)
		if !ok {
			return
		}
		defer release()
		r = r.WithContext(ctx)
	}
	// A public port's requests are view: nobody proved they may control
	// what it serves (ADR-20261128180713 §1).
	token, mode, userData := "", sandboxtoken.PreviewModeView, ""
	if visibility != api.SandboxPortPublic {
		var claims sandboxtoken.PreviewClaims
		if token, claims, ok = h.authorize(w, r, id, port, route); !ok {
			return
		}
		mode, userData = claims.EffectiveMode(), claims.UserData
	}
	// The rate limit comes before any wait for a resume, so a flood of
	// requests to a paused session is throttled like one to a running one.
	if !h.allowed(w, id, route) {
		return
	}
	route, ok = h.placement(w, r, id, token, route)
	if !ok {
		return
	}
	stripPlatform(r)
	r.Header.Set(sandboxtoken.PreviewModeHeader, mode)
	if userData != "" {
		r.Header.Set(sandboxtoken.PreviewUserDataHeader, userData)
	}
	ctx := context.WithValue(r.Context(), targetKey{}, target{sandboxID: id, nodeID: route.NodeID, instanceID: route.InstanceID, port: port, token: token, connected: new(atomic.Bool)})
	h.proxy.ServeHTTP(w, r.WithContext(ctx))
}

// clientAddr is the client address gatewayd-public pinned, or the zero Addr,
// which no allowlist admits.
func clientAddr(r *http.Request) netip.Addr {
	ip, ok := gateway.TrustedClientIP(r)
	if !ok {
		return netip.Addr{}
	}
	addr, _ := netip.AddrFromSlice(ip)
	return addr.Unmap()
}

// allowed applies the session's preview rate limit, answering 429 past it.
func (h *Handler) allowed(w http.ResponseWriter, id string, route Route) bool {
	idx := route.Plan.PlanIndex()
	if h.allow(id, api.SandboxPreviewRequestsPerSec[idx]) {
		return true
	}
	w.Header().Set("Retry-After", "1")
	api.WriteProblem(w, api.NewProblem(http.StatusTooManyRequests, api.CodeAgentLimit, "Preview rate limit reached",
		"the session's previews got more requests than SandboxPreviewRequestsPerSec allows").
		WithLimit(int64(api.SandboxPreviewRequestsPerSec[idx]), int64(api.SandboxPreviewRequestsPerSec[idx])+1).WithDocs(api.PlansDocsURL))
	return false
}

// placement answers the route with a VM to send the request to, waiting
// for a private request's resume; or writes the answer and returns false.
func (h *Handler) placement(w http.ResponseWriter, r *http.Request, id, token string, route Route) (Route, bool) {
	if token == "" && route.Paused {
		// A pausing session may still name its VM; a public request is
		// not sent there to miss and re-read the route.
		writePaused(w, id)
		return route, false
	}
	if route.NodeID == "" || route.InstanceID == "" {
		return h.waitPlaced(w, r, id, token, route)
	}
	return route, true
}

// missed answers a request whose cached route led to a VM the node no
// longer runs: the session paused or moved within RouteCacheTTL. The route
// is dropped, so the next request reads it again. A private port's request
// without a body resumes the session and is sent once more; any other is
// asked to retry.
func (h *Handler) missed(w http.ResponseWriter, r *http.Request) {
	t, _ := r.Context().Value(targetKey{}).(target)
	h.forget(t.sandboxID)
	bodyless := r.ContentLength == 0 && (r.Body == nil || r.Body == http.NoBody)
	if t.token == "" {
		// A public port: a session pausing is answered as paused, not with
		// an immediate retry that would only miss again.
		if route, found, err := h.route(r.Context(), t.sandboxID); err == nil && found && route.Paused {
			writePaused(w, t.sandboxID)
			return
		}
	}
	if t.token == "" || t.retried || !bodyless || h.Resumer == nil {
		w.Header().Set("Retry-After", "0")
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeSandboxNotReady, "Sandbox moved",
			"the session no longer runs on the VM the preview reached; retry"))
		return
	}
	route, found, err := h.route(r.Context(), t.sandboxID)
	if err != nil || !found || !route.Live {
		writeUnavailable(w, "the sandbox session is not running")
		return
	}
	route.NodeID, route.InstanceID = "", ""
	route, ok := h.waitPlaced(w, r, t.sandboxID, t.token, route)
	if !ok {
		return
	}
	t.nodeID, t.instanceID, t.retried = route.NodeID, route.InstanceID, true
	h.proxy.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), targetKey{}, t)))
}

// forget drops a session's cached route.
func (h *Handler) forget(id string) {
	h.mu.Lock()
	delete(h.routes, id)
	h.mu.Unlock()
}

// waitPlaced waits for a session with no VM to run on one. A private port's
// request resumes a paused session; a public port's never does (anyone can
// reach it). A waiting request holds one of the session's
// SandboxPreviewConnsPerSession, so a burst cannot park unbounded requests.
func (h *Handler) waitPlaced(w http.ResponseWriter, r *http.Request, id, token string, route Route) (Route, bool) {
	if token == "" && route.Paused {
		writePaused(w, id)
		return route, false
	}
	if token == "" || h.Resumer == nil {
		w.Header().Set("Retry-After", "1")
		writeUnavailable(w, "the sandbox session is still starting")
		return route, false
	}
	if !h.acquireConn(id) {
		w.Header().Set("Retry-After", "1")
		writeUnavailable(w, "the sandbox session is resuming and has its most waiting requests; retry")
		return route, false
	}
	defer h.releaseConn(id)
	return h.resume(w, r, id, token, route)
}

// authorize checks a private port's preview token: a bearer token, the
// preview cookie, or the query parameter a browser opens the URL with once,
// which is swapped for the cookie by a redirect. A token for another
// session, port or account answers like an absent route. It returns the
// valid token and its claims.
func (h *Handler) authorize(w http.ResponseWriter, r *http.Request, id string, port int, route Route) (string, sandboxtoken.PreviewClaims, bool) {
	valid := func(token string) (sandboxtoken.PreviewClaims, bool) {
		if h.Tokens == nil || token == "" {
			return sandboxtoken.PreviewClaims{}, false
		}
		c, err := h.Tokens.VerifyPreview(token, h.now())
		return c, err == nil && c.SandboxID == id && c.Port == port && c.AccountID == route.AccountID
	}
	if token := r.URL.Query().Get(api.SandboxPreviewTokenParam); token != "" {
		c, ok := valid(token)
		if !ok {
			http.NotFound(w, r)
			return "", sandboxtoken.PreviewClaims{}, false
		}
		http.SetCookie(w, &http.Cookie{Name: CookieName, Value: token, Path: "/", Secure: true, HttpOnly: true,
			SameSite: http.SameSiteLaxMode, Expires: c.ExpiresAt, MaxAge: max(1, int(c.ExpiresAt.Sub(h.now()).Seconds()))})
		q := r.URL.Query()
		q.Del(api.SandboxPreviewTokenParam)
		next := url.URL{Path: r.URL.Path, RawQuery: q.Encode()}
		if next.Path == "" {
			next.Path = "/"
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		http.Redirect(w, r, next.RequestURI(), http.StatusSeeOther)
		return "", sandboxtoken.PreviewClaims{}, false
	}
	if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		if c, ok := valid(bearer); ok {
			r.Header.Del("Authorization")
			return bearer, c, true
		}
	}
	if cookie, err := r.Cookie(CookieName); err == nil {
		if c, ok := valid(cookie.Value); ok {
			return cookie.Value, c, true
		}
	}
	http.NotFound(w, r)
	return "", sandboxtoken.PreviewClaims{}, false
}

// stripPlatform removes what is the platform's from a request before the
// guest sees it: the preview cookie, the token parameter, and the
// platform's own headers, Gregale-Preview-Mode and Gregale-Preview-User-Data
// among them, which the gateway then sets itself.
func stripPlatform(r *http.Request) {
	if cookies := r.Cookies(); len(cookies) > 0 {
		r.Header.Del("Cookie")
		for _, c := range cookies {
			if c.Name != CookieName {
				r.AddCookie(c)
			}
		}
	}
	for name := range r.Header {
		lower := strings.ToLower(name)
		if deliveryHeaders[lower] {
			continue
		}
		if strings.HasPrefix(lower, "x-faas-") || strings.HasPrefix(lower, "x-gregale-") || strings.HasPrefix(lower, "faas-") ||
			strings.HasPrefix(lower, "gregale-") {
			r.Header.Del(name)
		}
	}
}

// deliveryHeaders are the headers Gregale's own webhook and alert deliveries
// carry (pkg/webhookout). A receiver in a sandbox needs them to verify a
// delivery: stripped with the rest of the platform's headers, every account
// webhook sent to a preview URL arrived unsigned. They are safe to pass from
// any caller, because the receiver trusts none of them without checking the
// HMAC against its own secret, and the gateway sets none of them itself.
var deliveryHeaders = map[string]bool{
	"x-faas-webhook-signature": true, "x-faas-webhook-signature-previous": true, "x-faas-delivery-id": true,
	"x-faas-webhook-timestamp": true, "x-faas-webhook-attempt": true,
	"x-faas-alert-signature": true, "x-faas-alert-id": true, "x-faas-alert-timestamp": true, "x-faas-alert-attempt": true,
}

// clientAddrHeaders are the headers web frameworks read a client address
// from (as the app gateway's clientIPAliasHeaders).
var clientAddrHeaders = []string{"Forwarded", "True-Client-Ip", "X-Real-Ip", "X-Client-Ip", "X-Cluster-Client-Ip", "Fastly-Client-Ip"}

// setClientAddr gives the guest's server the client address gatewayd-public
// pinned, in X-Forwarded-For and X-Real-Ip, and drops every copy the caller
// sent. A caller's own X-Real-Ip used to pass through with no true address
// beside it, so a preview app that limits or allows by client address
// trusted whatever the caller wrote. The proxy's own X-Forwarded-For is the
// hop from gatewayd-public, never the client, so it is replaced too.
func setClientAddr(out http.Header, client netip.Addr) {
	out.Del("X-Forwarded-For")
	for _, name := range clientAddrHeaders {
		out.Del(name)
	}
	if client.IsValid() {
		out.Set("X-Forwarded-For", client.String())
		out.Set("X-Real-Ip", client.String())
	}
}

// answerTimeout is how long a preview waits for the guest's server to start
// its response. A stream is not cut once its headers are sent.
const answerTimeout = 60 * time.Second

func (h *Handler) answerTimeout() time.Duration {
	if h.AnswerTimeout > 0 {
		return h.AnswerTimeout
	}
	return answerTimeout
}

func (h *Handler) init() {
	transport := &http.Transport{
		DialContext: h.dial,
		// Every request is its own guest connection: an idle pooled
		// connection would hold the session busy and keep it from freezing.
		DisableKeepAlives:     true,
		ResponseHeaderTimeout: h.answerTimeout(),
		ForceAttemptHTTP2:     false,
	}
	h.proxy = &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = "http"
			pr.Out.URL.Host = "sandbox-preview"
			pr.Out.Host = pr.In.Host
			pr.SetXForwarded()
			pr.Out.Header.Set("X-Forwarded-Proto", "https")
			setClientAddr(pr.Out.Header, clientAddr(pr.In))
		},
		Transport:     transport,
		FlushInterval: -1,
		ErrorHandler:  h.proxyError,
		// The snapshot header is the gateway's: a guest's copy would
		// forge or double the one Admit stamped, so it never passes.
		ModifyResponse: func(resp *http.Response) error {
			resp.Header.Del(gateway.TrafficSecurityHeader)
			return nil
		},
	}
	h.routes = map[string]cachedRoute{}
	h.session = map[string]*sessionUse{}
}

// dial opens a port_connect call to the request's guest port, within the
// session's connection cap.
func (h *Handler) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	t, ok := ctx.Value(targetKey{}).(target)
	if !ok {
		return nil, errors.New("sandboxpreview: no target")
	}
	if !h.acquireConn(t.sandboxID) {
		return nil, errConnCap
	}
	release := func() { h.releaseConn(t.sandboxID) }
	client, closer, ok := h.Nodes.ClientFor(ctx, t.nodeID)
	if !ok {
		release()
		return nil, errNodeUnreachable
	}
	// The call outlives the dial: it ends when the connection closes.
	conn, err := h.Calls.Dial(ctx, client, t.instanceID, t.sandboxID, t.port, func() { _ = closer.Close(); release() })
	if err != nil {
		_ = closer.Close()
		release()
		return nil, err
	}
	if t.connected != nil {
		t.connected.Store(true)
	}
	return conn, nil
}

var (
	errConnCap         = errors.New("sandboxpreview: the session's preview connection cap is reached")
	errNodeUnreachable = errors.New("sandboxpreview: the session's node is unreachable")
)

func (h *Handler) proxyError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, sandboxstream.ErrNoSession):
		h.missed(w, r)
	case errors.Is(err, sandboxstream.ErrPortClosed):
		api.WriteProblem(w, api.NewProblem(http.StatusBadGateway, api.CodeSandboxPortClosed, "Nothing listens on the port",
			"the sandbox session exposes this port, but nothing in it listens there; start the server on 0.0.0.0 or 127.0.0.1"))
	case errors.Is(err, errConnCap):
		w.Header().Set("Retry-After", "1")
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeAgentLimit, "Preview connection cap reached",
			"the session's previews hold SandboxPreviewConnsPerSession connections").
			WithLimit(int64(api.SandboxPreviewConnsPerSession), int64(api.SandboxPreviewConnsPerSession)).WithDocs(api.PlansDocsURL))
	case errors.Is(err, context.Canceled):
		// The client went away.
	case answerTimedOut(r, err):
		// The guest's server took the request and sent no headers in time.
		// It answered like any failure, "Preview unavailable" with the code
		// internal_error, which read as the platform's fault. The public edge
		// sends this 504 as 503 (gateway.PlatformErrorStatus), so the code is
		// what a client tells it by.
		secs := int(h.answerTimeout() / time.Second)
		api.WriteProblem(w, api.NewProblem(http.StatusGatewayTimeout, api.CodeSandboxPreviewTimeout, "The sandbox's server took too long",
			fmt.Sprintf("the server behind this port did not start its response within %d seconds; answer sooner, or stream the response (server-sent events, WebSocket), which is not cut once it has started", secs)))
	default:
		h.log().Warn("sandbox preview: proxy", "host", r.Host, "err", err)
		api.WriteProblem(w, api.NewProblem(http.StatusBadGateway, api.CodeInternal, "Preview unavailable",
			"the sandbox session did not answer the preview request"))
	}
}

// answerTimedOut reports the transport's wait for response headers running
// out on a connection the guest's server had accepted. A timeout before that
// (reaching the node, opening the port) and a deadline on the request itself
// are not the server's doing and stay a plain proxy failure.
func answerTimedOut(r *http.Request, err error) bool {
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() || r.Context().Err() != nil {
		return false
	}
	t, ok := r.Context().Value(targetKey{}).(target)
	return ok && t.connected != nil && t.connected.Load()
}

// route returns a session's cached route, reading it once per miss.
func (h *Handler) route(ctx context.Context, id string) (Route, bool, error) {
	now := h.now()
	h.mu.Lock()
	c, ok := h.routes[id]
	h.mu.Unlock()
	if ok && now.Before(c.expires) {
		return c.route, c.found, nil
	}
	v, err, _ := h.group.Do(id, func() (any, error) {
		route, err := h.Routes.PreviewRoute(context.WithoutCancel(ctx), id)
		found := err == nil
		if err != nil && !errors.Is(err, ErrNoRoute) {
			return nil, err
		}
		c := cachedRoute{route: route, found: found, expires: h.now().Add(RouteCacheTTL)}
		h.mu.Lock()
		h.prune(now)
		h.routes[id] = c
		h.mu.Unlock()
		return c, nil
	})
	if err != nil {
		return Route{}, false, err
	}
	c = v.(cachedRoute)
	return c.route, c.found, nil
}

// pruneAt bounds the caches; past it, expired routes and idle sessions are
// dropped. Called with mu held.
const pruneAt = 4096

func (h *Handler) prune(now time.Time) {
	if len(h.routes) >= pruneAt {
		for id, c := range h.routes {
			if !now.Before(c.expires) {
				delete(h.routes, id)
			}
		}
	}
	if len(h.session) >= pruneAt {
		for id, s := range h.session {
			if s.conns == 0 && now.Sub(s.used) > time.Minute {
				delete(h.session, id)
			}
		}
	}
}

func (h *Handler) use(id string, perSec int) *sessionUse {
	s, ok := h.session[id]
	if !ok {
		s = &sessionUse{limiter: rate.NewLimiter(rate.Limit(perSec), max(1, 2*perSec))}
		h.session[id] = s
	}
	if s.limiter.Limit() != rate.Limit(perSec) {
		s.limiter.SetLimit(rate.Limit(perSec))
		s.limiter.SetBurst(max(1, 2*perSec))
	}
	s.used = h.now()
	return s
}

func (h *Handler) allow(id string, perSec int) bool {
	if perSec <= 0 {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.use(id, perSec).limiter.AllowN(h.now(), 1)
}

func (h *Handler) acquireConn(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.session[id]
	if !ok || s.conns >= api.SandboxPreviewConnsPerSession {
		return false
	}
	s.conns++
	return true
}

func (h *Handler) releaseConn(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s, ok := h.session[id]; ok && s.conns > 0 {
		s.conns--
	}
}

// writePaused answers a public port of a paused session. A public port never
// resumes a session, so there is no Retry-After: retrying cannot help.
func writePaused(w http.ResponseWriter, id string) {
	api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeSandboxNotReady, "Sandbox paused",
		"the session is paused, and a public port does not resume it; resume it with POST /v1/sandboxes/"+id+
			"/resume, or open one of its private ports' previews"))
}

func writeUnavailable(w http.ResponseWriter, detail string) {
	api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeInternal, "Preview unavailable", detail))
}

func (h *Handler) log() *slog.Logger {
	if h.Log != nil {
		return h.Log
	}
	return slog.Default()
}

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}
