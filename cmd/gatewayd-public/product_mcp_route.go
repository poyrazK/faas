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
	"github.com/onebox-faas/faas/pkg/state"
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

	mu    sync.Mutex
	hosts map[string]productMCPEntry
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
// app.
func (p *productMCPRoutes) target(ctx context.Context, rawHost, path string) (target, public string, ok bool) {
	if p == nil {
		return "", "", false
	}
	public, route := path, "/mcp"
	if rest, metadata := strings.CutPrefix(path, api.ProductMCPResourceMetadataPrefix); metadata {
		public, route = rest, "/mcp-resource"
	}
	if !strings.HasSuffix(public, api.ProductMCPPathSuffix) || len(public) > api.ProductControlMCPPathMaxBytes {
		return "", "", false
	}
	host := hostWithoutPort(rawHost)
	if host == "" {
		return "", "", false
	}
	entry, ok := p.cached(host)
	if !ok {
		entry = p.lookup(ctx, host)
	}
	if !entry.found || entry.route.Path != public {
		return "", "", false
	}
	return "/v1/product-control/customer/" + url.PathEscape(entry.route.Slug) + route, public, true
}

func (p *productMCPRoutes) cached(host string) (productMCPEntry, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.hosts[host]
	return entry, ok && p.now().Before(entry.expires)
}

func (p *productMCPRoutes) lookup(ctx context.Context, host string) productMCPEntry {
	domains := hostidentity.Configured()
	slug := ""
	if canonical, ok := domains.CanonicalAppHost(host); ok {
		slug, _ = hostidentity.AppSlugFromHost(hostidentity.AppsSuffix(domains.Apps), canonical)
	}
	ctx, cancel := context.WithTimeout(ctx, productMCPLookupTimeout)
	defer cancel()
	route, err := p.reader.ProductMCPRoute(ctx, slug, host)
	entry := productMCPEntry{route: route, found: err == nil, expires: p.now().Add(productMCPRouteTTL)}
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		// Not remembered: the next request asks again.
		p.log.Warn("product MCP route lookup failed; the request goes to the app", "host", host, "err", err)
		return productMCPEntry{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.hosts) >= productMCPRouteMaxHosts {
		clear(p.hosts)
	}
	p.hosts[host] = entry
	return entry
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
	target, public, ok := p.productMCP.target(r.Context(), r.Host, r.URL.Path)
	if !ok {
		return false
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
