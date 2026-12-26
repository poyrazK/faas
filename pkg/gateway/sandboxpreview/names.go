package sandboxpreview

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Names finds the port a chosen name belongs to (ADR-20261225220552 §6).
type Names interface {
	// NameDomains lists every verified domain that has chosen names.
	NameDomains(ctx context.Context) ([]string, error)
	// Name reads the port label has on domain; ErrNoRoute when there is none.
	Name(ctx context.Context, label, domain string) (sandboxID string, port int, err error)
}

const (
	// nameDomainsTTL is how often the domains are read again. A domain's
	// first chosen name is served at most this long after it is taken.
	nameDomainsTTL = 5 * time.Second
	// nameDomainsTimeout bounds the first read, which requests wait for.
	nameDomainsTimeout = 2 * time.Second
	nameCacheMax       = 4096
)

// nameCache keeps chosen names out of other hosts' way: every request for an
// app passes here, and only a host right under one of domains costs a read.
type nameCache struct {
	mu      sync.Mutex
	domains map[string]bool
	loaded  bool
	next    time.Time
	names   map[string]cachedName
}

type cachedName struct {
	sandboxID string
	port      int
	expires   time.Time
}

// split finds the port, session and domain a host names: its own
// <port>-<sandbox id> label, or a chosen name.
func (h *Handler) split(ctx context.Context, host string) (port int, sandboxID, domain string, ok bool, err error) {
	if port, sandboxID, domain, ok = api.SplitSandboxPreviewHost(host); ok || h.Names == nil {
		return port, sandboxID, domain, ok, nil
	}
	label, domain, found := strings.Cut(host, ".")
	if !found || domain == h.Domain || !h.hasNames(ctx, domain) {
		return 0, "", "", false, nil
	}
	n, err := h.name(ctx, label, domain)
	return n.port, n.sandboxID, domain, n.sandboxID != "", err
}

// hasNames reports whether domain has chosen names. The first call reads the
// domains; later ones answer from the last read while one request's goroutine
// renews it, so no app's request waits on the database. A failed read keeps
// the domains it had.
func (h *Handler) hasNames(ctx context.Context, domain string) bool {
	c, now := &h.names, h.now()
	c.mu.Lock()
	due, first := !now.Before(c.next), !c.loaded
	if due {
		c.next = now.Add(nameDomainsTTL)
	}
	has := c.domains[domain]
	c.mu.Unlock()
	switch {
	case first:
		_, _, _ = h.group.Do("\x00domains", func() (any, error) { h.loadNameDomains(ctx); return nil, nil })
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.domains[domain]
	case due:
		go h.loadNameDomains(ctx)
	}
	return has
}

func (h *Handler) loadNameDomains(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), nameDomainsTimeout)
	defer cancel()
	list, err := h.Names.NameDomains(ctx)
	if err != nil {
		h.log().Warn("sandbox preview: read the domains with chosen names", "err", err)
	}
	c := &h.names
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loaded = true
	if err != nil {
		return
	}
	c.domains = make(map[string]bool, len(list))
	for _, d := range list {
		c.domains[d] = true
	}
}

// name reads a chosen name, cached with its absence for RouteCacheTTL.
func (h *Handler) name(ctx context.Context, label, domain string) (cachedName, error) {
	c, host := &h.names, label+"."+domain
	c.mu.Lock()
	n, ok := c.names[host]
	c.mu.Unlock()
	if ok && h.now().Before(n.expires) {
		return n, nil
	}
	v, err, _ := h.group.Do("\x00name:"+host, func() (any, error) {
		id, port, err := h.Names.Name(context.WithoutCancel(ctx), label, domain)
		if err != nil && !errors.Is(err, ErrNoRoute) {
			return cachedName{}, err
		}
		n := cachedName{sandboxID: id, port: port, expires: h.now().Add(RouteCacheTTL)}
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.names == nil || len(c.names) >= nameCacheMax {
			c.names = map[string]cachedName{}
		}
		c.names[host] = n
		return n, nil
	})
	return v.(cachedName), err
}
