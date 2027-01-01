package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
	"golang.org/x/sync/singleflight"
)

// A product's customer MCP server answers on the product app's own domains
// (ADR-20261223083954). App hosts run tenant code and own every path
// (ADR-480); this is the one exception, and the app's owner asks for it by
// publishing a catalog with an mcp block. The edge forwards that one path to
// the API's customer MCP route and leaves every other request to the app.
const (
	productMCPRouteTTL      = 30 * time.Second
	productMCPRouteMaxHosts = 4096
	productMCPLookupTimeout = 2 * time.Second
	// productMCPErrorTTL is how long a failed lookup stands: the host's last
	// known answer keeps serving, or the request stays with the app.
	productMCPErrorTTL = 5 * time.Second
)

type productMCPEntry struct {
	route   state.ProductMCPRoute
	found   bool
	expires time.Time
}

// productMCPRoutes remembers, per host, whether it serves a customer MCP
// server and where. Only a request whose path ends in /mcp asks, so ordinary
// app traffic never waits on it.
type productMCPRoutes struct {
	reader state.ProductMCPHostReader
	log    *slog.Logger
	now    func() time.Time
	// enabled is the product_control_customer_mcp_enabled release gate.
	// While it is off apid answers the route as missing, so the edge takes
	// no path from an app. Nil serves (tests).
	enabled func() bool
	// released decides the product_control flag for the account that owns
	// the app, on every request. apid answers a product whose owner has lost
	// Product Control as a missing route, so the edge leaves that app's
	// path with the app. Nil serves.
	released func(accountID string) bool

	mu      sync.Mutex
	hosts   map[string]productMCPEntry
	lookups singleflight.Group
}

// productControlReleased decides Product Control for an app owner's account
// from the edge's platform-flag set. Until an operator writes the flag its
// value comes from apid's startup switch, which the edge cannot see, so the
// edge serves and the API decides. It does the same while stale reports that
// the newest value of the flag could not be applied here (an edge on an older
// release than apid): the value it holds is then not the one apid decides by.
func productControlReleased(flags *platformflags.Set, stale func() bool) func(accountID string) bool {
	return func(accountID string) bool {
		snapshot := flags.Snapshot()
		if _, version, ok := snapshot.Definition(platformflags.ProductControl); !ok || version == 0 || stale != nil && stale() {
			return true
		}
		return snapshot.Enabled(platformflags.ProductControl, platformflags.Subject{AccountID: accountID})
	}
}

func newProductMCPRoutes(reader state.ProductMCPHostReader, log *slog.Logger) *productMCPRoutes {
	if reader == nil {
		return nil
	}
	if log == nil {
		log = slog.Default()
	}
	return &productMCPRoutes{reader: reader, log: log, now: time.Now, hosts: map[string]productMCPEntry{}}
}

// target is the API path a request to an app host's MCP path forwards to,
// and that MCP path. The server's OAuth resource metadata (RFC 9728), which
// a member's MCP client reads to sign in, is served under the well-known
// prefix of the same path. A lookup that fails leaves the request with the
// app. withheld reports a path whose product is found but whose owner has
// lost Product Control: the app has it back, except for a request that
// carries a customer key.
func (p *productMCPRoutes) target(ctx context.Context, rawHost, path string) (target, public string, ok, withheld bool) {
	if p == nil || p.enabled != nil && !p.enabled() {
		return "", "", false, false
	}
	public, route := path, "/mcp"
	if rest, metadata := strings.CutPrefix(path, api.ProductMCPResourceMetadataPrefix); metadata {
		public, route = rest, "/mcp-resource"
	}
	if !strings.HasSuffix(public, api.ProductMCPPathSuffix) || len(public) > api.ProductControlMCPPathMaxBytes {
		return "", "", false, false
	}
	host := hostWithoutPort(rawHost)
	if host == "" {
		return "", "", false, false
	}
	entry, ok := p.cached(host)
	if !ok {
		entry = p.lookup(ctx, host)
	}
	if !entry.found || entry.route.Path != public {
		return "", "", false, false
	}
	if p.released != nil && !p.released(entry.route.AccountID) {
		return "", "", false, true
	}
	return "/v1/product-control/customer/" + url.PathEscape(entry.route.Slug) + route, public, true, false
}

func (p *productMCPRoutes) cached(host string) (productMCPEntry, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.hosts[host]
	return entry, ok && p.now().Before(entry.expires)
}

// lookup asks the store once for all requests waiting on a host. When the
// read fails, the host's last answer (a product's route, or none) stands for
// productMCPErrorTTL, so a slow database neither holds every /mcp request
// for the timeout nor hands a product's calls to its app.
func (p *productMCPRoutes) lookup(ctx context.Context, host string) productMCPEntry {
	entry, _, _ := p.lookups.Do(host, func() (any, error) {
		domains := hostidentity.Configured()
		slug := ""
		if canonical, ok := domains.CanonicalAppHost(host); ok {
			slug, _ = hostidentity.AppSlugFromHost(hostidentity.AppsSuffix(domains.Apps), canonical)
		}
		// One caller going away does not fail the others.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), productMCPLookupTimeout)
		defer cancel()
		route, err := p.reader.ProductMCPRoute(ctx, slug, host)
		entry := productMCPEntry{route: route, found: err == nil, expires: p.now().Add(productMCPRouteTTL)}
		p.mu.Lock()
		defer p.mu.Unlock()
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			entry = p.hosts[host] // the last answer, or none
			entry.expires = p.now().Add(productMCPErrorTTL)
			p.log.Warn("product MCP route lookup failed; the host's last answer stands", "host", host, "served", entry.found, "err", err)
		}
		if _, known := p.hosts[host]; !known && len(p.hosts) >= productMCPRouteMaxHosts {
			clear(p.hosts)
		}
		p.hosts[host] = entry
		return entry, nil
	})
	return entry.(productMCPEntry)
}

// serveProductMCP forwards a request for an app host's customer MCP path to
// the API. The proxy keeps the app's Host, drops cookies for a host that is
// not the platform's, and the API route accepts a bearer credential only.
func (p *controlPlaneProxy) serveProductMCP(w http.ResponseWriter, r *http.Request) bool {
	// Only the edge says a request came to a product app's MCP path.
	r.Header.Del(api.ProductMCPPublicPathHeader)
	if p.productMCP == nil || isPlatformSessionHost(r.Host, p.platformDomain) {
		return false
	}
	target, public, ok, withheld := p.productMCP.target(r.Context(), r.Host, r.URL.Path)
	if withheld && carriesCustomerKey(r) {
		// A customer's agent still calls the address it was given. Its key
		// is a credential for the API, not for the owner's code, so the
		// edge answers as the API would and the app never sees it.
		w.Header().Set("Cache-Control", "no-store")
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "the requested resource is unavailable"))
		return true
	}
	if !ok {
		return false
	}
	if p.productMCPForward != nil {
		// A compute node runs no API: the control plane's edge takes the
		// request as it came and does the rewrite (ADR-1343).
		p.productMCPForward.ServeHTTP(w, r)
		return true
	}
	forwarded := r.Clone(r.Context())
	forwarded.URL.Path, forwarded.URL.RawPath = target, ""
	// A workspace is named by the credential here, never by a header the
	// app's own pages could set.
	forwarded.Header.Del("X-Product-Organization")
	forwarded.Header.Del("Origin")
	forwarded.Header.Set(api.ProductMCPPublicPathHeader, public)
	p.proxy.ServeHTTP(w, forwarded)
	return true
}

// carriesCustomerKey reports whether a request presents a Product Control
// customer key as its bearer credential.
func carriesCustomerKey(r *http.Request) bool {
	scheme, token, ok := strings.Cut(strings.TrimSpace(r.Header.Get("Authorization")), " ")
	return ok && strings.EqualFold(scheme, "Bearer") && strings.HasPrefix(strings.TrimSpace(token), api.ProductCustomerKeyPrefix)
}
