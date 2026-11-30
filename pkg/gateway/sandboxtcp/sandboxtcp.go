// Package sandboxtcp serves sandbox sessions' public TCP ports
// (ADR-20261027090013 item 17 slice 2) through a tcpd.Supervisor in
// gatewayd-public: apid allocates each port from 50000-59999 on the
// sandbox_ports row; Listeners lists them for the supervisor to bind and
// resolves an accepted connection's route; Targets admits it only while its
// session is up, never resuming a paused one; Forwarder carries it to the
// guest port over a vmmd port_connect call, as the token tunnel does.
package sandboxtcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxstream"
	"github.com/onebox-faas/faas/pkg/ingressroute"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/tcpd"
)

// CacheTTL is how long a listener snapshot or a session's route is cached
// for accepted connections: a port given up, or a session paused or ended,
// stops taking connections at most this long after.
const CacheTTL = 2 * time.Second

// Store reads public sandbox TCP ports and sessions' routes;
// *agentstore.Store implements it.
type Store interface {
	SandboxTCPListeners(ctx context.Context) ([]agentstore.SandboxTCPListener, error)
	PreviewRoute(ctx context.Context, sandboxID string) (agentstore.SandboxPreviewRoute, error)
}

// Listeners is the supervisor's listener source and route resolver. Both
// describe a port by the same synthesized listener, so the route an
// accepted connection resolves equals the one its socket was bound for.
type Listeners struct {
	Store Store
	Now   func() time.Time

	mu     sync.Mutex
	at     time.Time
	byPort map[int]tcpd.Route
}

// ListEnabledTCPListeners lists live sessions' public TCP ports.
func (l *Listeners) ListEnabledTCPListeners(ctx context.Context) ([]state.TCPListener, error) {
	rows, err := l.Store.SandboxTCPListeners(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]state.TCPListener, 0, len(rows))
	byPort := make(map[int]tcpd.Route, len(rows))
	for _, r := range rows {
		listener := toListener(r)
		out = append(out, listener)
		byPort[r.PublicPort] = routeOf(listener)
	}
	l.mu.Lock()
	l.at, l.byPort = l.now(), byPort
	l.mu.Unlock()
	return out, nil
}

// Resolve returns the route of a public port from a snapshot at most
// CacheTTL old.
func (l *Listeners) Resolve(ctx context.Context, publicPort int) (tcpd.Route, bool, error) {
	l.mu.Lock()
	fresh := l.byPort != nil && l.now().Sub(l.at) < CacheTTL
	route, ok := l.byPort[publicPort]
	l.mu.Unlock()
	if fresh {
		return route, ok, nil
	}
	if _, err := l.ListEnabledTCPListeners(ctx); err != nil {
		return tcpd.Route{}, false, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	route, ok = l.byPort[publicPort]
	return route, ok, nil
}

func (l *Listeners) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

// toListener describes a sandbox port as a passthrough TCP listener whose
// app is the session.
func toListener(r agentstore.SandboxTCPListener) state.TCPListener {
	return state.TCPListener{
		ID: "sandbox:" + r.SandboxID + ":" + strconv.Itoa(r.Port), AppID: r.SandboxID, AccountID: r.AccountID,
		ListenerName: "port-" + strconv.Itoa(r.Port), GuestPort: r.Port, PublicPort: r.PublicPort, Protocol: "tcp",
		Enabled: true, TLSMode: api.TCPListenerTLSPassthrough,
	}
}

// routeOf is the route tcpd's supervisor derives from a passthrough
// listener.
func routeOf(l state.TCPListener) tcpd.Route {
	return tcpd.Route{ListenerID: l.ID, PublicPort: l.PublicPort, AppID: l.AppID, AccountID: l.AccountID,
		ListenerName: l.ListenerName, GuestPort: l.GuestPort, Protocol: l.Protocol}
}

// Targets admits a connection to a session that is up and still exposes
// the port, and refuses one to a session paused, starting or ended:
// public TCP never resumes a session.
type Targets struct {
	Store Store
	Now   func() time.Time

	mu     sync.Mutex
	routes map[string]cachedRoute
}

type cachedRoute struct {
	route   agentstore.SandboxPreviewRoute
	err     error
	expires time.Time
}

// ResolveTarget implements tcpd.TargetResolver; route.AppID is the session.
func (t *Targets) ResolveTarget(ctx context.Context, route tcpd.Route) (gateway.Target, error) {
	r, err := t.route(ctx, route.AppID)
	if errors.Is(err, agentstore.ErrNotFound) {
		return gateway.Target{}, fmt.Errorf("%w: no such sandbox session", ingressroute.ErrRefused)
	}
	if err != nil {
		return gateway.Target{}, err
	}
	if r.State != agentstore.SandboxReady && r.State != agentstore.SandboxFrozen {
		return gateway.Target{}, fmt.Errorf("%w: sandbox session is %s", ingressroute.ErrRefused, r.State)
	}
	if _, exposed := r.Ports[route.GuestPort]; !exposed || r.NodeID == "" || r.InstanceID == "" {
		return gateway.Target{}, fmt.Errorf("%w: sandbox port %d is not exposed", ingressroute.ErrRefused, route.GuestPort)
	}
	return gateway.Target{AppID: route.AppID, NodeID: r.NodeID, InstanceID: r.InstanceID, Port: route.GuestPort}, nil
}

// pruneAt bounds the route cache; past it, expired entries are dropped.
const pruneAt = 4096

func (t *Targets) route(ctx context.Context, sandboxID string) (agentstore.SandboxPreviewRoute, error) {
	now := t.now()
	t.mu.Lock()
	c, ok := t.routes[sandboxID]
	t.mu.Unlock()
	if ok && now.Before(c.expires) {
		return c.route, c.err
	}
	r, err := t.Store.PreviewRoute(ctx, sandboxID)
	if err != nil && !errors.Is(err, agentstore.ErrNotFound) {
		return r, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.routes == nil || len(t.routes) >= pruneAt {
		fresh := make(map[string]cachedRoute, len(t.routes))
		for id, c := range t.routes {
			if now.Before(c.expires) {
				fresh[id] = c
			}
		}
		t.routes = fresh
	}
	t.routes[sandboxID] = cachedRoute{route: r, err: err, expires: now.Add(CacheTTL)}
	return r, err
}

func (t *Targets) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

// Nodes leases a node's vmmd client; gateway.NodeClientCache implements it.
type Nodes interface {
	ClientFor(ctx context.Context, nodeID string) (vmmdpb.VmmdClient, io.Closer, bool)
}

// ErrSessionConns is a connection past a session's
// SandboxTCPConnsPerSession on this gateway.
var ErrSessionConns = errors.New("sandboxtcp: the session has its most open TCP connections")

// Forwarder carries an accepted connection to the session's guest port
// over a port_connect call, at most SandboxTCPConnsPerSession at a time per
// session. target.AppID is the session.
type Forwarder struct {
	Nodes Nodes
	// Dial is sandboxstream.Dial unless set.
	Dial func(ctx context.Context, client vmmdpb.VmmdClient, instance, sandboxID string, port int, onClose func()) (net.Conn, error)

	mu    sync.Mutex
	conns map[string]int
}

// ServeConn implements tcpd.Forwarder. tcpd's server closes conn.
func (f *Forwarder) ServeConn(ctx context.Context, conn net.Conn, target gateway.Target) error {
	if !f.acquire(target.AppID) {
		return ErrSessionConns
	}
	defer f.release(target.AppID)
	client, lease, ok := f.Nodes.ClientFor(ctx, target.NodeID)
	if !ok {
		return fmt.Errorf("sandboxtcp: no vmmd client for node %q", target.NodeID)
	}
	defer func() { _ = lease.Close() }()
	guest, err := f.dial(ctx, client, target)
	if err != nil {
		return fmt.Errorf("sandboxtcp: dial sandbox port %d: %w", target.Port, err)
	}
	return Splice(ctx, conn, guest)
}

func (f *Forwarder) dial(ctx context.Context, client vmmdpb.VmmdClient, target gateway.Target) (net.Conn, error) {
	if f.Dial != nil {
		return f.Dial(ctx, client, target.InstanceID, target.AppID, target.Port, nil)
	}
	return sandboxstream.Dial(ctx, client, target.InstanceID, target.AppID, target.Port, nil)
}

func (f *Forwarder) acquire(sandboxID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.conns == nil {
		f.conns = map[string]int{}
	}
	if f.conns[sandboxID] >= api.SandboxTCPConnsPerSession {
		return false
	}
	f.conns[sandboxID]++
	return true
}

func (f *Forwarder) release(sandboxID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.conns[sandboxID]--; f.conns[sandboxID] <= 0 {
		delete(f.conns, sandboxID)
	}
}

// closeWriter is a connection that half-closes: *net.TCPConn and
// *sandboxstream.Conn.
type closeWriter interface{ CloseWrite() error }

// Splice copies both ways until both directions end, passing each side's
// end of stream on as a half-close, then closes guest. ctx's cancellation
// (a drain past its grace) closes both. A guest port nothing listens on
// is sandboxstream.ErrPortClosed.
func Splice(ctx context.Context, client, guest net.Conn) error {
	defer func() { _ = guest.Close() }()
	stop := context.AfterFunc(ctx, func() {
		_ = client.Close()
		_ = guest.Close()
	})
	defer stop()
	errs := make(chan error, 2)
	pipe := func(dst, src net.Conn) {
		_, err := io.Copy(dst, src)
		if cw, ok := dst.(closeWriter); ok && err == nil {
			_ = cw.CloseWrite()
		} else {
			// A broken side ends the connection both ways.
			_ = client.Close()
			_ = guest.Close()
		}
		errs <- err
	}
	go pipe(guest, client)
	go pipe(client, guest)
	first, second := <-errs, <-errs
	if errors.Is(first, sandboxstream.ErrPortClosed) || errors.Is(second, sandboxstream.ErrPortClosed) {
		return sandboxstream.ErrPortClosed
	}
	return nil
}
