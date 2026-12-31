// Package sandboxcalls serves a sandbox session's private connections
// (ADR-20261223130000 §3): HTTP to an internal app the session and the app
// agreed on, and TCP to another session of its group or to a service behind a
// connector (ADR-20261226073706). vmmd attests the
// session on every connection; this package checks its access against the
// database for every connection and every HTTP request.
package sandboxcalls

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxtcp"
	"github.com/onebox-faas/faas/pkg/sandboxprivate"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	headerTimeout = 5 * time.Second
	lookupTimeout = 5 * time.Second
	// idleTimeout closes a kept HTTP connection.
	idleTimeout = 60 * time.Second
)

// Errors an App lookup returns for a call the app does not take.
var (
	// ErrAppRefuses: the app does not list the environment in
	// sandbox_caller_environments.
	ErrAppRefuses = errors.New("app does not accept sandbox calls")
	// ErrAppUnavailable: the app is gone, held, in maintenance or has no
	// deployment in the environment.
	ErrAppUnavailable = errors.New("app unavailable to sandbox calls")
)

// AppQuery is a session's call to an app: the session's account and platform
// tenant, and the environment it calls.
type AppQuery struct{ AppID, SandboxID, AccountID, TenantID, Environment string }

// AppCall is one admitted HTTP call's target.
type AppCall struct {
	Target       gateway.ServiceTarget
	DeploymentID string
	// AppAccountID holds the app; for an organization's app it is not the
	// session's account.
	AppAccountID string
	// tenantID is the calling session's platform tenant.
	tenantID string
}

// Server serves the sandbox socket.
type Server struct {
	// Resolve is agentstore.Store.ResolveSandboxPrivate.
	Resolve func(ctx context.Context, d agentstore.SandboxPrivateDial) (agentstore.SandboxPrivateTarget, error)
	// App checks the app's side and picks the deployment, the same one of a
	// traffic split for every call of a session.
	App func(ctx context.Context, q AppQuery) (AppCall, error)
	// Call forwards an admitted request to the app.
	Call func(w http.ResponseWriter, r *http.Request, caller gateway.SandboxServiceCaller, call AppCall)
	// Peer carries conn to a port of a session on target.NodeID.
	Peer func(ctx context.Context, conn net.Conn, target gateway.Target) error
	// Service carries conn to a service of a connector, or answers
	// agentstore.ErrNotFound for a session that may not reach it. checked is
	// called once access is. Nil when connectors are not served.
	Service func(ctx context.Context, conn net.Conn, d agentstore.SandboxPrivateDial, checked func()) error
	// Bucket answers a request of a session's bucket mounts
	// (ADR-20261231182920 §3). Nil when they are not served.
	Bucket func(w http.ResponseWriter, r *http.Request, h sandboxprivate.Header)
	// PeerUID reads the connecting process's uid; AllowedUID is vmmd's.
	PeerUID    func(net.Conn) (int, error)
	AllowedUID int
	// Grace is how long open HTTP requests may go on after Serve's ctx ends.
	Grace time.Duration
	Log   *slog.Logger

	requests requestRate
	lookups  lookupSlots
}

// Serve accepts connections until ln closes, then waits for open HTTP
// requests and peer connections; an HTTP connection between requests closes at
// once. ctx's end also closes the listener and every peer connection, and
// leaves open requests Grace to finish.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	httpCtx, endHTTP := context.WithCancel(context.WithoutCancel(ctx))
	defer endHTTP()
	conns := make(chan net.Conn)
	srv := &http.Server{Handler: http.HandlerFunc(s.serveHTTP), ReadHeaderTimeout: 30 * time.Second, IdleTimeout: idleTimeout,
		MaxHeaderBytes: int(api.DefaultMaxHeaderBytes),
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			if a, ok := c.(*appConn); ok {
				return context.WithValue(ctx, headerKey{}, a.header)
			}
			return ctx
		}}
	// gRPC clients speak HTTP/2 without TLS.
	srv.Protocols = new(http.Protocols)
	srv.Protocols.SetHTTP1(true)
	srv.Protocols.SetUnencryptedHTTP2(true)
	accepted := make(chan struct{}) // closed once no connection can follow
	var serving sync.WaitGroup
	serving.Go(func() { _ = srv.Serve(&chanListener{conns: conns, done: accepted}) })
	stop := context.AfterFunc(ctx, func() {
		_ = ln.Close()
		time.AfterFunc(s.Grace, endHTTP)
	})
	defer stop()
	// opening are connections whose header is being read; peers are open peer
	// connections.
	var opening, peers sync.WaitGroup
	var acceptErr error
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() == nil && !errors.Is(err, net.ErrClosed) {
				acceptErr = fmt.Errorf("sandbox private socket: %w", err)
			}
			break
		}
		opening.Go(func() {
			h, name, ok := s.open(conn)
			switch {
			case !ok:
				_ = conn.Close()
			case name.Peer != "":
				peers.Go(func() {
					defer func() { _ = conn.Close() }()
					s.servePeer(ctx, conn, h, name.Peer)
				})
			case name.Service != "":
				peers.Go(func() {
					defer func() { _ = conn.Close() }()
					s.serveService(ctx, conn, h, name)
				})
			default:
				conns <- &appConn{Conn: conn, header: h} // srv accepts until accepted closes.
			}
		})
	}
	opening.Wait()
	close(accepted)
	serving.Wait()
	if err := srv.Shutdown(httpCtx); err != nil {
		_ = srv.Close()
	}
	peers.Wait()
	return acceptErr
}

// serveHTTP answers a request on an app's or a bucket's connection.
func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if h, ok := r.Context().Value(headerKey{}).(sandboxprivate.Header); ok && h.Bucket {
		s.Bucket(w, r, h)
		return
	}
	s.serveApp(w, r)
}

// open reads who is calling and what they dialled. Not ok refuses the connection; closed, the guest sees a reset.
func (s *Server) open(conn net.Conn) (h sandboxprivate.Header, name sandboxproto.PrivateName, ok bool) {
	if uid, err := s.PeerUID(conn); err != nil || uid != s.AllowedUID {
		s.Log.Warn("sandbox private socket: refused a peer", "uid", uid, "err", err)
		return h, name, false
	}
	_ = conn.SetReadDeadline(time.Now().Add(headerTimeout))
	h, err := sandboxprivate.ReadHeader(conn)
	if err != nil {
		return h, name, false
	}
	_ = conn.SetReadDeadline(time.Time{})
	if h.Bucket {
		return h, name, s.Bucket != nil
	}
	name, err = sandboxproto.ParsePrivateName(h.Name)
	if err != nil {
		return h, name, false
	}
	return h, name, name.App == "" || slices.Contains(api.SandboxPrivateAppPorts, h.Port)
}

func dialOf(h sandboxprivate.Header, name sandboxproto.PrivateName) agentstore.SandboxPrivateDial {
	return agentstore.SandboxPrivateDial{SandboxID: h.SandboxID, AccountID: h.AccountID, NodeID: h.NodeID, Instance: h.Instance,
		App: name.App, Environment: name.Environment, Peer: name.Peer, Service: name.Service, Connector: name.Connector}
}

func (s *Server) servePeer(ctx context.Context, conn net.Conn, h sandboxprivate.Header, peer string) {
	lookup, cancel := context.WithTimeout(ctx, lookupTimeout)
	target, err := s.resolvePeer(lookup, dialOf(h, sandboxproto.PrivateName{Peer: peer}))
	cancel()
	if err != nil {
		if !errors.Is(err, agentstore.ErrNotFound) {
			s.Log.Warn("sandbox private call: resolve peer", "sandbox_id", h.SandboxID, "err", err)
		}
		return
	}
	// A paused peer has no VM, and a private connection does not resume it.
	if target.PeerID == "" || target.PeerNode == "" || target.PeerInstance == "" ||
		target.PeerState != agentstore.SandboxReady && target.PeerState != agentstore.SandboxFrozen {
		return
	}
	err = s.Peer(ctx, conn, gateway.Target{AppID: target.PeerID, NodeID: target.PeerNode, InstanceID: target.PeerInstance, Port: h.Port})
	switch {
	case errors.Is(err, sandboxtcp.ErrSessionConns):
		s.Log.Warn("sandbox private call: the peer has its most open connections from this node", "sandbox_id", h.SandboxID, "peer_id", target.PeerID)
	case err != nil:
		s.Log.Debug("sandbox private call: peer connection ended", "sandbox_id", h.SandboxID, "peer_id", target.PeerID, "err", err)
	}
}

func (s *Server) resolvePeer(ctx context.Context, d agentstore.SandboxPrivateDial) (agentstore.SandboxPrivateTarget, error) {
	release, err := s.lookups.take(ctx)
	if err != nil {
		return agentstore.SandboxPrivateTarget{}, err
	}
	defer release()
	return s.Resolve(ctx, d)
}

// serveService carries conn to a service of a connector. A refusal closes the
// connection, as a peer's does.
func (s *Server) serveService(ctx context.Context, conn net.Conn, h sandboxprivate.Header, name sandboxproto.PrivateName) {
	if s.Service == nil {
		return
	}
	lookup, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	release, err := s.lookups.take(lookup)
	if err != nil {
		return
	}
	release = sync.OnceFunc(release)
	defer release()
	if err := s.Service(ctx, conn, dialOf(h, name), release); err != nil && !errors.Is(err, agentstore.ErrNotFound) {
		s.Log.Info("sandbox private call: connector", "sandbox_id", h.SandboxID, "connector", name.Connector, "service", name.Service, "err", err)
	}
}

// serveApp answers one HTTP request of a connection to an app.
func (s *Server) serveApp(w http.ResponseWriter, r *http.Request) {
	h, ok := r.Context().Value(headerKey{}).(sandboxprivate.Header)
	if !ok {
		refuse(w, http.StatusForbidden, "the calling sandbox is unknown")
		return
	}
	name, err := sandboxproto.ParsePrivateName(h.Name)
	if err != nil {
		refuse(w, http.StatusForbidden, "the calling sandbox is unknown")
		return
	}
	if wait, ok := s.requests.allow(h.SandboxID, time.Now()); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(wait.Seconds())))))
		refuse(w, http.StatusTooManyRequests, fmt.Sprintf("a sandbox may send its apps %d requests a second", api.SandboxPrivateRequestsPerSecond))
		return
	}
	call, ok := s.admitApp(w, r, h, name)
	if !ok {
		return
	}
	stripCallerHeaders(r.Header)
	s.Call(w, r, gateway.SandboxServiceCaller{SandboxID: h.SandboxID, AccountID: h.AccountID, TenantID: call.tenantID, AppAccountID: call.AppAccountID}, call)
}

// admitApp checks both sides' access for one request, or answers the refusal.
func (s *Server) admitApp(w http.ResponseWriter, r *http.Request, h sandboxprivate.Header, name sandboxproto.PrivateName) (AppCall, bool) {
	lookup, cancel := context.WithTimeout(r.Context(), lookupTimeout)
	defer cancel()
	release, err := s.lookups.take(lookup)
	if err != nil {
		refuse(w, http.StatusServiceUnavailable, "sandbox access could not be checked; retry shortly")
		return AppCall{}, false
	}
	defer release()
	target, err := s.Resolve(lookup, dialOf(h, name))
	switch {
	case errors.Is(err, agentstore.ErrNotFound):
		refuse(w, http.StatusForbidden, "the calling sandbox is not running")
		return AppCall{}, false
	case err != nil:
		s.Log.Warn("sandbox private call: resolve app", "sandbox_id", h.SandboxID, "err", err)
		refuse(w, http.StatusServiceUnavailable, "sandbox access could not be checked; retry shortly")
		return AppCall{}, false
	case target.AppID == "":
		refuse(w, http.StatusForbidden, "this sandbox was not given access to "+h.Name)
		return AppCall{}, false
	}
	call, err := s.App(lookup, AppQuery{AppID: target.AppID, SandboxID: h.SandboxID, AccountID: h.AccountID, TenantID: target.TenantID, Environment: name.Environment})
	var problem *api.Problem
	switch {
	case errors.Is(err, ErrAppRefuses):
		environment := api.SandboxPrivateEnvironmentName(name.Environment)
		setting := "sandbox_caller_environments"
		if target.TenantID != "" {
			setting = "tenant_" + setting
		}
		refuse(w, http.StatusForbidden, fmt.Sprintf("%s does not accept sandbox calls in %s; add it to the app's %s", name.App, environment, setting))
		return AppCall{}, false
	case errors.Is(err, ErrAppUnavailable):
		refuse(w, http.StatusServiceUnavailable, h.Name+" has no deployment that can take calls")
		return AppCall{}, false
	case errors.As(err, &problem):
		api.WriteProblem(w, problem)
		return AppCall{}, false
	case err != nil:
		s.Log.Warn("sandbox private call: load app", "sandbox_id", h.SandboxID, "app", target.AppID, "err", err)
		refuse(w, http.StatusServiceUnavailable, "the app could not be read; retry shortly")
		return AppCall{}, false
	}
	call.tenantID = target.TenantID
	return call, true
}

// stripCallerHeaders removes every header that names a caller, a route or a
// client address: the guest runs untrusted code as root.
func stripCallerHeaders(h http.Header) {
	for name := range h {
		lower := strings.ToLower(name)
		if strings.HasPrefix(lower, "x-faas-") || strings.HasPrefix(lower, "x-gregale-") || strings.HasPrefix(lower, "gregale-") ||
			strings.HasPrefix(lower, "x-forwarded-") || lower == "forwarded" || lower == "x-real-ip" {
			delete(h, name)
		}
	}
}

func refuse(w http.ResponseWriter, status int, detail string) {
	api.WriteProblem(w, api.NewProblem(status, api.CodeSandboxPrivateDenied, http.StatusText(status), detail))
}

type headerKey struct{}

// appConn is an app connection with who opened it.
type appConn struct {
	net.Conn
	header sandboxprivate.Header
}

// chanListener feeds accepted connections to the HTTP server.
type chanListener struct {
	conns <-chan net.Conn
	done  <-chan struct{}
}

func (l *chanListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *chanListener) Close() error { return nil }

func (l *chanListener) Addr() net.Addr { return &net.UnixAddr{Name: "sandbox-private", Net: "unix"} }
