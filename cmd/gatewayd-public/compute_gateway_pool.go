package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/internal/gatewayinventory"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
)

const computeGatewayPoolTTL = 5 * time.Second
const computeGatewayDialTimeout = 2 * time.Second

// internalKeepAlivePerNodeEnv keeps connections to gatewayd-internal alive per
// compute node when the edge picks its upstream per request (the compute pool
// or a compute edge). Off by default.
const internalKeepAlivePerNodeEnv = "FAAS_INTERNAL_KEEPALIVE_PER_NODE"

// computeGatewayPoolStaleTTL bounds how long the last successful inventory
// keeps routing traffic while the registry cannot be read (ADR-1344 §5 rule
// 1). It matches the gateway's stale route tier (ADR-190). A stale entry is
// cheap to keep: a node removed during the outage fails its dial and the
// pool moves on to the next one.
const computeGatewayPoolStaleTTL = gatewayinventory.MaxAge

// computeGatewayRefreshTimeout bounds registry reads on both the request
// path and the background refresh path.
const computeGatewayRefreshTimeout = 5 * time.Second

// computeGatewayStaleLogEvery limits the "serving last-known inventory"
// warning during an outage.
const computeGatewayStaleLogEvery = time.Minute

// computeGatewayNodeLister is intentionally narrower than state.Store. The
// public edge only needs the active node inventory and must not become coupled
// to the rest of the control-plane store surface.
type computeGatewayNodeLister interface {
	ActiveComputeNodes(context.Context) ([]state.ComputeNode, error)
}

type computeGatewayEndpoint struct {
	// id is the node's compute_nodes.id, which gatewayd-internal names in a
	// placement answer (ADR-20261031105055).
	id      string
	name    string
	address string
}

// computeGatewayPool is the split-box data-plane dialer. It is refreshed from
// the control-plane registry, so adding or draining a compute node does not
// require changing the public gateway unit or restarting the edge.
//
// Through DialContext the pool opens a new connection for each request: the
// InternalReverseProxy transport would otherwise pool an idle connection under
// one logical URL, which could keep sending traffic to a node after the
// registry removed it. With FAAS_INTERNAL_KEEPALIVE_PER_NODE the edge uses
// PickUpstream instead, which names the node before a connection is chosen,
// so connections stay alive per node.
//
// A registry failure never turns into a data-plane failure while a recent
// inventory exists (ADR-1344 §5): once the TTL expires, requests keep using
// the last successful inventory and one background read refreshes it.
type computeGatewayPool struct {
	store computeGatewayNodeLister
	log   *slog.Logger

	mu        sync.Mutex
	endpoints []computeGatewayEndpoint
	// refreshed is the TTL stamp: zero forces the next dial to re-read.
	refreshed time.Time
	// loadedAt is when the last successful registry read started.
	loadedAt time.Time
	// invalidated is set by compute_node_changed and makes the next dial
	// re-read synchronously instead of serving the cached inventory.
	invalidated bool
	// generation counts invalidations so a read that started before one
	// cannot clear it.
	generation uint64
	// Reads can complete out of order even without an invalidation.
	readSequence uint64
	loadedRead   uint64
	refreshing   bool
	lastStaleLog time.Time
	next         uint64
	// readiness skips nodes whose gatewayd-internal stopped answering
	// (compute_gateway_readiness.go).
	readiness *computeGatewayReadiness
}

func newComputeGatewayPool(store computeGatewayNodeLister, log *slog.Logger) gateway.InternalDialer {
	if log == nil {
		log = slog.Default()
	}
	return &computeGatewayPool{store: store, log: log, readiness: newComputeGatewayReadiness(0)}
}

func (p *computeGatewayPool) DialContext(ctx context.Context, _ string) (net.Conn, error) {
	endpoints, err := p.snapshot(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: refresh compute gateway inventory: %w", gateway.ErrNoComputeCapacity, err)
	}
	if len(endpoints) == 0 {
		return nil, gateway.ErrNoComputeCapacity
	}

	start := p.nextIndex(len(endpoints))
	// A retry of a not-dispatched response avoids the nodes that refused it
	// and learns which node it reached (ADR-20261022184531 step 5).
	rec := gateway.DialRecordFrom(ctx)
	var lastErr error
	for _, endpoint := range p.readiness.order(endpoints, start) {
		if rec.Excluded(endpoint.name) {
			continue
		}
		conn, dialErr := p.dial(ctx, endpoint)
		if dialErr == nil {
			rec.RecordDialed(endpoint.name)
			return conn, nil
		}
		lastErr = dialErr
	}
	if lastErr == nil {
		lastErr = errors.New("all compute gateway dials failed")
	}
	return nil, fmt.Errorf("%w: %w", gateway.ErrNoComputeCapacity, lastErr)
}

// PickUpstream names the node for the next attempt: round robin with ready
// nodes first, as DialContext tries them, skipping the nodes rec excludes and
// the addresses whose dial already failed (gateway.UpstreamPicker).
func (p *computeGatewayPool) PickUpstream(ctx context.Context, rec *gateway.DialRecord, failed []string) (gateway.Upstream, error) {
	endpoints, err := p.snapshot(ctx)
	if err != nil {
		return gateway.Upstream{}, fmt.Errorf("%w: refresh compute gateway inventory: %w", gateway.ErrNoComputeCapacity, err)
	}
	if len(endpoints) == 0 {
		return gateway.Upstream{}, gateway.ErrNoComputeCapacity
	}
	for _, endpoint := range p.readiness.order(endpoints, p.nextIndex(len(endpoints))) {
		key := computeGatewayUpstreamKey(endpoint.address)
		if rec.Excluded(endpoint.name) || slices.Contains(failed, key) {
			continue
		}
		return gateway.Upstream{Key: key, Node: endpoint.name, Dial: func(ctx context.Context) (net.Conn, error) {
			return p.dial(ctx, endpoint)
		}}, nil
	}
	return gateway.Upstream{}, gateway.ErrNoComputeCapacity
}

// computeGatewayUpstreamKey keys a node's pooled connections by the address
// they reach.
func computeGatewayUpstreamKey(address string) string {
	return "tcp://" + address
}

// dial opens a new connection to one node's gatewayd-internal.
func (p *computeGatewayPool) dial(ctx context.Context, endpoint computeGatewayEndpoint) (net.Conn, error) {
	dialCtx, cancel := context.WithTimeout(ctx, computeGatewayDialTimeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(dialCtx, "tcp", endpoint.address)
	if err != nil {
		p.log.Warn("compute gateway unavailable; trying next node",
			"node", endpoint.name, "target", endpoint.address, "err", err)
		return nil, err
	}
	return conn, nil
}

// HasAlternate reports whether the inventory holds a compute node a retry
// has not tried yet (gateway.AlternateDialer).
func (p *computeGatewayPool) HasAlternate(ctx context.Context, rec *gateway.DialRecord) bool {
	endpoints, err := p.snapshot(ctx)
	if err != nil {
		return false
	}
	for _, endpoint := range endpoints {
		if !rec.Excluded(endpoint.name) {
			return true
		}
	}
	return false
}

// localGatewayLease returns the expiry of the inventory that names the local
// node as active. A refresh attempt cannot renew the last successful read.
func (p *computeGatewayPool) localGatewayLease(ctx context.Context, name string) (expires time.Time, known bool) {
	if _, err := p.snapshot(ctx); err != nil {
		return time.Time{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.usableLocked(time.Now()) {
		return time.Time{}, false
	}
	for _, endpoint := range p.endpoints {
		if endpoint.name == name {
			return p.loadedAt.Add(computeGatewayPoolStaleTTL), true
		}
	}
	return time.Time{}, true
}

func (p *computeGatewayPool) nextIndex(size int) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	index := int(p.next % uint64(size))
	p.next++
	return index
}

func (p *computeGatewayPool) snapshot(ctx context.Context) ([]computeGatewayEndpoint, error) {
	p.mu.Lock()
	now := time.Now()
	if !p.invalidated && p.usableLocked(now) && now.Sub(p.refreshed) < computeGatewayPoolTTL {
		out := append([]computeGatewayEndpoint(nil), p.endpoints...)
		p.mu.Unlock()
		return out, nil
	}
	if !p.invalidated && p.usableLocked(now) {
		// The TTL expired but the inventory is recent: never make a request
		// wait on the registry. One background read refreshes it.
		out := append([]computeGatewayEndpoint(nil), p.endpoints...)
		if !p.refreshing {
			p.refreshing = true
			go p.refreshInBackground(ctx)
		}
		p.mu.Unlock()
		return out, nil
	}
	generation := p.generation
	p.mu.Unlock()

	// First dial, an invalidation, or an inventory older than the stale
	// bound: read the registry now.
	out, err := p.refresh(ctx)
	if err == nil {
		return out, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.usableLocked(time.Now()) {
		// Serve the last-known inventory and retry once per TTL through
		// the background path, so requests stop waiting on a registry that
		// is down. The next successful read still picks up whatever the
		// invalidation announced.
		if p.generation == generation && !errors.Is(err, errComputeGatewayReadSuperseded) {
			p.invalidated = false
			p.refreshed = time.Now()
			p.logStaleLocked(err)
		}
		return append([]computeGatewayEndpoint(nil), p.endpoints...), nil
	}
	return nil, err
}

// peekEndpoint returns the ready endpoint of the node with registry id from
// the inventory the pool already holds (ADR-20261031105055). It never waits
// on the registry: an expired inventory starts one background read, and a
// missing or too old one finds nothing, so placement adds no control-plane
// read to a request.
func (p *computeGatewayPool) peekEndpoint(ctx context.Context, id string) (computeGatewayEndpoint, bool) {
	p.mu.Lock()
	now := time.Now()
	if !p.usableLocked(now) {
		p.mu.Unlock()
		return computeGatewayEndpoint{}, false
	}
	if (p.invalidated || now.Sub(p.refreshed) >= computeGatewayPoolTTL) && !p.refreshing {
		p.refreshing = true
		go p.refreshInBackground(ctx)
	}
	var found computeGatewayEndpoint
	for _, endpoint := range p.endpoints {
		if endpoint.id == id {
			found = endpoint
			break
		}
	}
	p.mu.Unlock()
	if found.id == "" || !p.readiness.ready(found.address) {
		return computeGatewayEndpoint{}, false
	}
	return found, true
}

// usableLocked reports whether the last successful inventory is recent
// enough to route on. The caller holds p.mu.
func (p *computeGatewayPool) usableLocked(now time.Time) bool {
	return !p.loadedAt.IsZero() && now.Sub(p.loadedAt) <= computeGatewayPoolStaleTTL
}

// logStaleLocked records that the registry failed and the last-known
// inventory is serving, at most once per computeGatewayStaleLogEvery. The
// caller holds p.mu.
func (p *computeGatewayPool) logStaleLocked(err error) {
	now := time.Now()
	if now.Sub(p.lastStaleLog) < computeGatewayStaleLogEvery {
		return
	}
	p.lastStaleLog = now
	p.log.Warn("compute gateway registry unavailable; serving last-known inventory",
		"age", now.Sub(p.loadedAt).Round(time.Second), "nodes", len(p.endpoints), "err", err)
}

// refreshInBackground re-reads the registry for a pool that is serving a
// recent inventory. On failure it waits one TTL before the next attempt, so
// an outage costs one registry read per TTL rather than one per request.
// The read outlives the request that started it, so it keeps parent's values
// but not its cancellation.
func (p *computeGatewayPool) refreshInBackground(parent context.Context) {
	_, err := p.refresh(context.WithoutCancel(parent))
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refreshing = false
	if err != nil && !errors.Is(err, errComputeGatewayReadSuperseded) {
		if !p.invalidated {
			p.refreshed = time.Now()
		}
		p.logStaleLocked(err)
	}
}

// invalidate drops the cached inventory so the next dial re-reads the
// registry before routing.
func (p *computeGatewayPool) invalidate() {
	p.mu.Lock()
	p.refreshed = time.Time{}
	p.invalidated = true
	p.generation++
	p.mu.Unlock()
}

var errComputeGatewayReadSuperseded = errors.New("compute gateway inventory read was superseded")

// refresh reads the registry and, on success, replaces the inventory.
func (p *computeGatewayPool) refresh(ctx context.Context) ([]computeGatewayEndpoint, error) {
	p.mu.Lock()
	generation := p.generation
	p.readSequence++
	sequence := p.readSequence

	// Date the inventory at the start of the read. A slow or delayed read
	// must not extend the lifetime of a snapshot from before a roster change.
	started := time.Now()
	p.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, computeGatewayRefreshTimeout)
	defer cancel()
	nodes, err := p.store.ActiveComputeNodes(ctx)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	endpoints := make([]computeGatewayEndpoint, 0, len(nodes))
	for _, node := range nodes {
		if !node.Active || node.GatewayTargetURL == nil {
			continue
		}
		address, ok := parseComputeGatewayTarget(*node.GatewayTargetURL)
		if !ok {
			p.log.Warn("ignoring invalid compute gateway target", "node", node.Name, "target", *node.GatewayTargetURL)
			continue
		}
		endpoints = append(endpoints, computeGatewayEndpoint{id: node.ID, name: node.Name, address: address})
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	if generation != p.generation || sequence < p.loadedRead {
		if !p.invalidated && p.usableLocked(now) {
			return slices.Clone(p.endpoints), nil
		}
		return nil, errComputeGatewayReadSuperseded
	}
	p.endpoints = endpoints
	p.loadedAt = started
	p.loadedRead = sequence
	p.refreshed = now
	p.invalidated = false
	return slices.Clone(endpoints), nil
}

func parseComputeGatewayTarget(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "tcp" || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return "", false
	}
	if _, _, err := net.SplitHostPort(u.Host); err != nil {
		return "", false
	}
	return u.Host, true
}

// WatchInvalidations subscribes to the compute_node_changed
// pg_notify channel and drops the cached endpoint snapshot on
// every mutation. Without this, a node drain / activation /
// overlay-IP change only refreshes on the next Dial after
// computeGatewayPoolTTL elapses (5s stale + 2s dial = up to
// 7s of stale routes). pg_notify collapses that to <500ms.
//
// Workstream B / issue #1184 / Task #65 / ADR-137. Mirrors the
// gatewayd-internal nodecache.WatchEvictions pattern
// (cmd/gatewayd-internal/nodecache.go:243). The 5th pg_notify
// consumer on this channel (after router_watcher, nodekeys,
// rebalancer, live_migrator) is bounded by the existing
// compute_node_changed payload format; no schema impact.
//
// The subscriber exits cleanly on ctx cancel; pgxpool's
// SubscribeWithReconnect handles Postgres restarts (the inner
// loop reconnects). A nil pool makes WatchInvalidations a
// no-op so test fixtures can opt out without rewriting the
// wiring path.
//
// Payload format: db.Notification{Channel, Payload}. Payload is
// JSON {"node_id":"<uuid>", "active":true|false}; the active
// flag is informational — any mutation evicts because the
// resolver re-reads the row on the next Dial. Bad payloads log
// Warn and are dropped (consistent with the internal gateway).
func (p *computeGatewayPool) WatchInvalidations(ctx context.Context, pool *pgxpool.Pool) {
	if pool == nil {
		p.log.Warn("compute_gateway_pool: WatchInvalidations called with nil pool; no-op")
		return
	}
	notif, err := db.SubscribeWithResync(ctx, pool, []string{db.NotifyComputeNodeChanged}, p.log)
	if err != nil {
		p.log.Error("compute_gateway_pool: subscribe compute_node_changed", "err", err)
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case got, ok := <-notif:
			if !ok {
				return
			}
			if got.Channel == db.ResyncChannel {
				// Node changes may have been missed while LISTEN was
				// down (ADR-1344 §5 rule 3): re-read before routing.
				p.invalidate()
				continue
			}
			var payload struct {
				NodeID string `json:"node_id"`
				Active bool   `json:"active"`
			}
			if err := json.Unmarshal([]byte(got.Payload), &payload); err != nil || payload.NodeID == "" {
				p.log.Warn("compute_gateway_pool: bad compute_node_changed payload", "payload", got.Payload)
				continue
			}
			// Drop the cached snapshot; the next Dial re-reads.
			p.invalidate()
			p.log.Debug("compute_gateway_pool: evicted snapshot",
				"node_id", payload.NodeID, "active", payload.Active)
		}
	}
}
