// Package sandboxtcp serves sandbox sessions' public TCP ports
// (ADR-20261027090013 item 17 slice 2) through a tcpd.Supervisor in
// gatewayd-public: apid allocates each port from 50000-59999 on the
// sandbox_ports row; Listeners lists them for the supervisor to bind and
// resolves an accepted connection's route; Targets admits it only while its
// session is up, never resuming a paused one; Forwarder carries it to the
// guest port over a vmmd port_connect call, as the token tunnel does.
package sandboxtcp

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxstream"
	"github.com/onebox-faas/faas/pkg/ingressroute"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/tcpd"
	"golang.org/x/sync/singleflight"
)

// CacheTTL is how long a session's route is cached for accepted
// connections: a port given up, or a session paused or ended, stops taking
// connections at most this long after.
const CacheTTL = 2 * time.Second

// SnapshotMaxAge is how long Resolve serves the listener snapshot the
// supervisor's refresh last stored before it reads the store itself. The
// supervisor refreshes every few seconds, so this is only reached while its
// reads fail; a port's session is still checked by Targets within CacheTTL.
const SnapshotMaxAge = 5 * CacheTTL

// storeReadTimeout bounds a store read shared by waiting connections.
const storeReadTimeout = 5 * time.Second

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
	reads  singleflight.Group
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

// Resolve returns the route of a public port from the snapshot the
// supervisor's last refresh stored, which also decided the ports bound, so
// an accepted connection reads no store. A snapshot past SnapshotMaxAge is
// read again, once for every connection waiting on it.
func (l *Listeners) Resolve(ctx context.Context, publicPort int) (tcpd.Route, bool, error) {
	l.mu.Lock()
	fresh := l.byPort != nil && l.now().Sub(l.at) < SnapshotMaxAge
	route, ok := l.byPort[publicPort]
	l.mu.Unlock()
	if fresh {
		return route, ok, nil
	}
	_, err, _ := l.reads.Do("", func() (any, error) {
		// Not the first caller's context: its cancellation must not fail
		// every connection sharing the read.
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeReadTimeout)
		defer cancel()
		return l.ListEnabledTCPListeners(readCtx)
	})
	if err != nil {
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
	reads  singleflight.Group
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
	// A plan downgraded to one without public TCP ports keeps none open.
	// Ports over a smaller non-zero cap stay until released: which to keep
	// is not this gateway's choice.
	if plan := api.Plan(r.Plan); !plan.Valid() || api.SandboxTCPPublicPortsMax[plan.PlanIndex()] == 0 {
		return gateway.Target{}, fmt.Errorf("%w: the account's plan has no public sandbox TCP ports", ingressroute.ErrRefused)
	}
	// The port's allowlist holds for its TCP port as for its preview
	// (ADR-20261224140700 §4); an unknown peer is not on it.
	peer, _ := ingressroute.PeerFrom(ctx)
	if !r.AllowedIPs.Allows(route.GuestPort, peer) {
		return gateway.Target{}, fmt.Errorf("%w: client is not on sandbox port %d's IP allowlist", ingressroute.ErrRefused, route.GuestPort)
	}
	// The route may come from a snapshot older than the port's release, and
	// a released number can go to another session at once: admit only while
	// this session's port still holds the public port the client reached.
	if r.TCPPorts[route.GuestPort] != route.PublicPort {
		return gateway.Target{}, fmt.Errorf("%w: sandbox port %d no longer holds public port %d", ingressroute.ErrRefused, route.GuestPort, route.PublicPort)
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
	// A burst of connections to one session reads its route once.
	v, err, _ := t.reads.Do(sandboxID, func() (any, error) {
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeReadTimeout)
		defer cancel()
		return t.Store.PreviewRoute(readCtx, sandboxID)
	})
	r, _ := v.(agentstore.SandboxPreviewRoute)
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

// ErrSessionConns is a connection past a session's most on this gateway.
var ErrSessionConns = errors.New("sandboxtcp: the session has its most open TCP connections")

// Forwarder carries an accepted connection to the session's guest port
// over a port_connect call, at most MaxConns at a time per session.
// target.AppID is the session.
type Forwarder struct {
	Nodes  Nodes
	Limits Limits
	// MaxConns is SandboxTCPConnsPerSession unless set.
	MaxConns int
	// Calls, when set, keeps connections through a move of their session.
	Calls *sandboxstream.Calls
	// Dial is Calls.Dial unless set.
	Dial func(ctx context.Context, client vmmdpb.VmmdClient, instance, sandboxID string, port int, onClose func()) (net.Conn, error)

	mu    sync.Mutex
	conns map[string]int
}

// NodeDialTimeout bounds leasing the session's node's vmmd connection, as
// the data plane's tunnel does.
const NodeDialTimeout = 5 * time.Second

// ServeConn implements tcpd.Forwarder. tcpd's server closes conn.
func (f *Forwarder) ServeConn(ctx context.Context, conn net.Conn, target gateway.Target) error {
	if !f.acquire(target.AppID) {
		return ErrSessionConns
	}
	defer f.release(target.AppID)
	// An unreachable node must not hold the connection and a session slot.
	dialCtx, cancel := context.WithTimeout(ctx, NodeDialTimeout)
	client, lease, ok := f.Nodes.ClientFor(dialCtx, target.NodeID)
	cancel()
	if !ok {
		return fmt.Errorf("sandboxtcp: no vmmd client for node %q", target.NodeID)
	}
	defer func() { _ = lease.Close() }()
	guest, err := f.dial(ctx, client, target)
	if err != nil {
		return fmt.Errorf("sandboxtcp: dial sandbox port %d: %w", target.Port, err)
	}
	return Splice(ctx, conn, guest, f.Limits)
}

func (f *Forwarder) dial(ctx context.Context, client vmmdpb.VmmdClient, target gateway.Target) (net.Conn, error) {
	if f.Dial != nil {
		return f.Dial(ctx, client, target.InstanceID, target.AppID, target.Port, nil)
	}
	return f.Calls.Dial(ctx, client, target.InstanceID, target.AppID, target.Port, nil)
}

func (f *Forwarder) acquire(sandboxID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.conns == nil {
		f.conns = map[string]int{}
	}
	if f.conns[sandboxID] >= cmp.Or(f.MaxConns, api.SandboxTCPConnsPerSession) {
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

// Limits bound one spliced connection: IdleTimeout is the longest both
// directions may stay quiet, MaxBytes the most bytes each direction carries.
// Zero takes the platform's raw TCP defaults (api.StreamingIdleTimeoutDefault,
// api.RawTCPStreamMaxBytes), as app TCP listeners have.
type Limits struct {
	IdleTimeout time.Duration
	MaxBytes    int64
}

// ErrIdle and ErrTooManyBytes end a connection past its Limits.
var (
	ErrIdle         = errors.New("sandboxtcp: the connection was idle too long")
	ErrTooManyBytes = errors.New("sandboxtcp: the connection carried its most bytes")
)

// Splice copies both ways until both directions end, passing each side's
// end of stream on as a half-close, then closes guest. ctx's cancellation
// (a drain past its grace), a quiet spell past limits.IdleTimeout and a
// direction past limits.MaxBytes close both. A guest port nothing listens
// on is sandboxstream.ErrPortClosed, a session whose VM is not on the node
// sandboxstream.ErrNoSession, and a guest that failed before its first byte
// ErrGuestUnreached.
func Splice(ctx context.Context, client, guest net.Conn, limits Limits) error {
	idle, maxBytes := limits.IdleTimeout, limits.MaxBytes
	if idle <= 0 {
		idle = api.StreamingIdleTimeoutDefault
	}
	if maxBytes <= 0 {
		maxBytes = api.RawTCPStreamMaxBytes
	}
	closeBoth := func() {
		_ = client.Close()
		_ = guest.Close()
	}
	defer func() { _ = guest.Close() }()
	stop := context.AfterFunc(ctx, closeBoth)
	defer stop()
	var idled atomic.Bool
	timer := time.AfterFunc(idle, func() {
		idled.Store(true)
		closeBoth()
	})
	defer timer.Stop()
	touch := func() { timer.Reset(idle) }
	ends := make(chan spliceEnd, 2)
	pipe := func(dst, src net.Conn) {
		n, err := copyLimited(dst, src, maxBytes, touch)
		end := spliceEnd{fromGuest: src == guest, bytes: n, err: err}
		if cw, ok := dst.(closeWriter); ok && err == nil {
			_ = cw.CloseWrite()
			ends <- end
			return
		}
		// A broken side, or one past its limits, ends the connection both
		// ways. It is told first, so that the other's end comes second.
		ends <- end
		closeBoth()
	}
	go pipe(guest, client)
	go pipe(client, guest)
	first, second := <-ends, <-ends
	switch {
	case errors.Is(first.err, sandboxstream.ErrPortClosed) || errors.Is(second.err, sandboxstream.ErrPortClosed):
		return sandboxstream.ErrPortClosed
	case errors.Is(first.err, sandboxstream.ErrNoSession) || errors.Is(second.err, sandboxstream.ErrNoSession):
		return sandboxstream.ErrNoSession
	case errors.Is(first.err, ErrTooManyBytes) || errors.Is(second.err, ErrTooManyBytes):
		return ErrTooManyBytes
	case idled.Load():
		return ErrIdle
	case ctx.Err() == nil && guestUnreached(first, second):
		return ErrGuestUnreached
	}
	return nil
}

// ErrGuestUnreached ends a connection that the guest's side broke before it
// sent a byte.
var ErrGuestUnreached = errors.New("sandboxtcp: the guest was not reached")

// spliceEnd is how one direction of a connection ended.
type spliceEnd struct {
	fromGuest bool
	bytes     int64
	err       error
}

// guestUnreached reports whether the guest's side broke first, before its
// first byte. The side that breaks closes both, so the other's error after it
// says nothing.
func guestUnreached(first, second spliceEnd) bool {
	fromGuest := first
	if !first.fromGuest {
		fromGuest = second
	}
	if fromGuest.bytes > 0 || fromGuest.err == nil {
		return false
	}
	var write *writeError
	return first.fromGuest || first.err == nil || errors.As(first.err, &write)
}

// writeError is a failed write, as opposed to a failed read.
type writeError struct{ err error }

func (e *writeError) Error() string { return e.err.Error() }
func (e *writeError) Unwrap() error { return e.err }

// copyLimited copies src to dst until src ends, touching on each read and
// failing past max bytes. It returns the bytes it read. src's end of stream is
// a nil error.
func copyLimited(dst, src net.Conn, max int64, touch func()) (int64, error) {
	buf := make([]byte, 32<<10)
	var total int64
	for {
		n, err := src.Read(buf)
		if n > 0 {
			touch()
			total += int64(n)
			if total > max {
				return total, ErrTooManyBytes
			}
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return total, &writeError{err: werr}
			}
		}
		if errors.Is(err, io.EOF) {
			return total, nil
		}
		if err != nil {
			return total, err
		}
	}
}
