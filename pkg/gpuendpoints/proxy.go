package gpuendpoints

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	// PathPrefix is where outboundd serves endpoints: /gpu/{endpoint id}/...
	PathPrefix = "/gpu/"
	// routeTTL bounds how long a stopped endpoint, a revoked token or a moved
	// target may still be used.
	routeTTL     = 5 * time.Second
	routeMax     = 10_000
	startRetry   = 5 * time.Second
	requestLimit = 100 << 20
)

// Route is what one token may reach, with its endpoint's live target.
type Route struct {
	Endpoint Endpoint
	Target   Target
}

// RouteSource resolves a presented token for one endpoint. An unknown token
// and a token of another endpoint both answer ErrNotFound.
type RouteSource interface {
	Route(ctx context.Context, endpointID, token string) (Route, error)
}

// Proxy streams customer requests to the provider. The caller's token never
// reaches the container, and the provider's credential never reaches the
// caller.
type Proxy struct {
	routes    RouteSource
	transport http.RoundTripper
	now       func() time.Time
	logger    *slog.Logger

	mu    sync.Mutex
	cache map[routeKey]cachedRoute
	// active counts requests in flight per endpoint, against its workers.
	active map[string]int
}

type routeKey struct{ endpointID, token string }

type cachedRoute struct {
	route   Route
	expires time.Time
}

func NewProxy(routes RouteSource, transport http.RoundTripper, logger *slog.Logger) *Proxy {
	return &Proxy{routes: routes, transport: transport, now: time.Now, logger: logger, cache: map[routeKey]cachedRoute{}, active: map[string]int{}}
}

// requestsPerWorker bounds what one endpoint may hold open here, so a stuck
// container cannot use up the gateway for others.
const requestsPerWorker = 100

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id, path, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, PathPrefix), "/")
	token := bearer(r)
	if !strings.HasPrefix(r.URL.Path, PathPrefix) || id == "" || !ok {
		writeProblem(w, http.StatusNotFound, "Not found", "use "+PathPrefix+"{endpoint id}/{path}")
		return
	}
	if token == "" {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeProblem(w, http.StatusUnauthorized, "Unauthorized", "send the endpoint's token as a bearer token")
		return
	}
	route, err := p.route(r.Context(), routeKey{id, token})
	if err != nil {
		p.refuse(w, r, err)
		return
	}
	upstream, err := url.Parse(route.Target.URL)
	if err != nil || upstream.Scheme != "https" || upstream.Host == "" {
		p.logger.ErrorContext(r.Context(), "gpu endpoint has an unusable target", "endpoint", id)
		p.refuse(w, r, ErrUnavailable)
		return
	}
	if !p.enter(id, route.Endpoint.Spec.MaxWorkers*requestsPerWorker) {
		w.Header().Set("Retry-After", "1")
		writeProblem(w, http.StatusTooManyRequests, "Too many requests", "this endpoint has too many requests in progress")
		return
	}
	defer p.leave(id)
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(route.Endpoint.Spec.RequestTimeoutSeconds)*time.Second)
	defer cancel()
	// The server's own timeouts are for short calls; this one has its own.
	control, deadline := http.NewResponseController(w), time.Now().Add(time.Duration(route.Endpoint.Spec.RequestTimeoutSeconds)*time.Second+10*time.Second)
	if err := errors.Join(control.SetReadDeadline(deadline), control.SetWriteDeadline(deadline)); err != nil {
		p.logger.DebugContext(r.Context(), "gpu endpoint deadlines", "error", err)
	}
	r.Body = http.MaxBytesReader(w, r.Body, requestLimit)
	p.forward(route, upstream, path).ServeHTTP(w, r.WithContext(ctx))
}

func (p *Proxy) forward(route Route, upstream *url.URL, path string) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Transport:     p.transport,
		FlushInterval: -1, // model output is streamed
		Rewrite: func(r *httputil.ProxyRequest) {
			escaped := strings.TrimPrefix(r.In.URL.EscapedPath(), PathPrefix)
			_, escaped, _ = strings.Cut(escaped, "/")
			r.Out.URL.Scheme, r.Out.URL.Host = upstream.Scheme, upstream.Host
			r.Out.URL.Path = strings.TrimSuffix(upstream.Path, "/") + "/" + path
			r.Out.URL.RawPath = strings.TrimSuffix(upstream.EscapedPath(), "/") + "/" + escaped
			r.Out.Host = upstream.Host
			r.Out.Header.Del("Cookie")
			r.Out.Header.Del("Authorization")
			dropPrivate(r.Out.Header, route.Target.PrivateHeaders)
			if route.Target.Authorization != "" {
				r.Out.Header.Set("Authorization", route.Target.Authorization)
			}
		},
		ModifyResponse: func(response *http.Response) error {
			response.Header.Del("Set-Cookie")
			dropPrivate(response.Header, route.Target.PrivateHeaders)
			return nil
		},
		ErrorHandler: p.upstreamError,
		ErrorLog:     slog.NewLogLogger(p.logger.Handler(), slog.LevelWarn),
	}
}

func dropPrivate(header http.Header, prefix string) {
	if prefix == "" {
		return
	}
	for name := range header {
		if len(name) >= len(prefix) && strings.EqualFold(name[:len(prefix)], prefix) {
			delete(header, name)
		}
	}
}

// upstreamError answers without the cause: a transport error names the
// provider's address.
func (p *Proxy) upstreamError(w http.ResponseWriter, r *http.Request, err error) {
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		writeProblem(w, http.StatusRequestEntityTooLarge, "Request too large", "the request body exceeds "+strconv.Itoa(requestLimit>>20)+" MB")
	case errors.Is(err, context.DeadlineExceeded):
		writeProblem(w, http.StatusGatewayTimeout, "GPU endpoint timed out", "no answer within the endpoint's request timeout, which includes starting a GPU")
	case errors.Is(err, context.Canceled):
		// The caller left.
	default:
		p.logger.WarnContext(r.Context(), "gpu endpoint request failed", "error", err)
		writeProblem(w, http.StatusBadGateway, "GPU endpoint failed", "the endpoint did not answer")
	}
}

func (p *Proxy) refuse(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		writeProblem(w, http.StatusUnauthorized, "Unauthorized", "the token is not valid for this endpoint")
	case errors.Is(err, errStarting):
		w.Header().Set("Retry-After", strconv.Itoa(int(startRetry.Seconds())))
		writeProblem(w, http.StatusServiceUnavailable, "GPU endpoint is starting", "the endpoint is being set up; retry shortly")
	case errors.Is(err, errStopped):
		writeProblem(w, http.StatusServiceUnavailable, "GPU endpoint is stopped", "check the endpoint's status: its spend cap was reached, its usage is unknown or the account is suspended")
	default:
		p.logger.WarnContext(r.Context(), "gpu endpoint route", "error", err)
		w.Header().Set("Retry-After", strconv.Itoa(int(startRetry.Seconds())))
		writeProblem(w, http.StatusServiceUnavailable, "GPU endpoint unavailable", "retry shortly")
	}
}

func (p *Proxy) route(ctx context.Context, key routeKey) (Route, error) {
	now := p.now()
	p.mu.Lock()
	cached, ok := p.cache[key]
	p.mu.Unlock()
	if ok && now.Before(cached.expires) {
		return cached.route, nil
	}
	route, err := p.routes.Route(ctx, key.endpointID, key.token)
	if err != nil {
		return Route{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.cache) >= routeMax {
		for old, entry := range p.cache {
			if !now.Before(entry.expires) || len(p.cache) >= routeMax {
				delete(p.cache, old)
			}
		}
	}
	p.cache[key] = cachedRoute{route: route, expires: now.Add(routeTTL)}
	return route, nil
}

func (p *Proxy) enter(id string, limit int) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active[id] >= limit {
		return false
	}
	p.active[id]++
	return true
}

func (p *Proxy) leave(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active[id]--; p.active[id] <= 0 {
		delete(p.active, id)
	}
}

func bearer(r *http.Request) string {
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}

func writeProblem(w http.ResponseWriter, status int, title, detail string) {
	api.WriteProblem(w, api.NewProblem(status, api.CodeGPUEndpoint, title, detail))
}
