// Package sandboxcalls serves a sandbox session's private connections
// (ADR-20261223130000 §3): HTTP to an internal app the session and the app
// agreed on, and TCP to another session of its group or to a service behind a
// connector (ADR-20261226073706). A hosted agent run's connections come the
// same way (runs.go). vmmd attests the
// session or run on every connection; this package checks its access against the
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
	"github.com/onebox-faas/faas/pkg/gateway/sandboxcalllog"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxtcp"
	"github.com/onebox-faas/faas/pkg/sandboxconnector"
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
	// ErrAppRefuses: the app does not list the environment in the setting for
	// this kind of caller, such as sandbox_caller_environments.
	ErrAppRefuses = errors.New("app does not accept sandbox calls")
	// ErrAppUnavailable: the app is gone, held, in maintenance or has no
	// deployment in the environment.
	ErrAppUnavailable = errors.New("app unavailable to sandbox calls")
)

// AppQuery is a session's call to an app: the session's account and platform
// tenant, and the environment it calls. AgentRunID is there instead of
// SandboxID for a hosted agent run.
type AppQuery struct{ AppID, SandboxID, AgentRunID, AccountID, TenantID, Environment string }

// AppCall is one admitted HTTP call's target.
type AppCall struct {
	Target       gateway.ServiceTarget
	DeploymentID string
	// AppAccountID holds the app; for an organization's app it is not the
	// session's account.
	AppAccountID string
	// tenantID is the calling session's platform tenant.
	tenantID string
	// agentName is the calling run's agent.
	agentName string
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
	// Runs is the access of hosted agent runs, and RunService carries conn to
	// a connector's service for one whose access was checked. Nil when runs
	// have no private access.
	Runs       RunStore
	RunService func(ctx context.Context, conn net.Conn, d agentstore.RunPrivateDial) error
	// Recheck is how often an open connection of a run is checked again; zero
	// is api.AgentPrivateRecheckSec.
	Recheck time.Duration
	// PeerUID reads the connecting process's uid; AllowedUID is vmmd's.
	PeerUID    func(net.Conn) (int, error)
	AllowedUID int
	// Grace is how long open HTTP requests may go on after Serve's ctx ends.
	Grace time.Duration
	Log   *slog.Logger
	// Calls records what the sessions called. Nil records nothing.
	Calls *sandboxcalllog.Recorder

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
				return context.WithValue(ctx, connKey{}, a)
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
			case !ok, h.AgentRunID != "" && name.Peer != "": // a run is in no group
				_ = conn.Close()
			case name.Peer != "":
				peers.Go(func() {
					defer func() { _ = conn.Close() }()
					s.servePeer(ctx, conn, h, name.Peer)
				})
			case name.Service != "":
				peers.Go(func() {
					defer func() { _ = conn.Close() }()
					if h.AgentRunID != "" {
						s.serveRunService(ctx, conn, h, name)
						return
					}
					s.serveService(ctx, conn, h, name)
				})
			default:
				conns <- newAppConn(s.Calls.Conn(conn), h) // srv accepts until accepted closes.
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
	if name.App != "" && !slices.Contains(api.SandboxPrivateAppPorts, h.Port) {
		s.Calls.Refuse(api.SandboxPrivatePort, partyOf(h, name))
		return h, name, false
	}
	return h, name, true
}

// partyOf is the calling session's side of its call. What it called has no id
// until access is checked. A hosted agent run's has no session, so the history
// leaves it out.
func partyOf(h sandboxprivate.Header, name sandboxproto.PrivateName) sandboxcalllog.Party {
	p := sandboxcalllog.Party{SandboxID: h.SandboxID, Direction: api.SandboxPrivateOut, Port: h.Port}
	switch {
	case name.Peer != "":
		p.Kind, p.Peer = api.SandboxPrivateKindSandbox, name.Peer
	case name.Service != "":
		p.Kind, p.Peer = api.SandboxPrivateKindConnector, name.Service+"."+name.Connector
	default:
		p.Kind, p.Peer, p.Environment = api.SandboxPrivateKindApp, name.App, name.Environment
	}
	return p
}

func dialOf(h sandboxprivate.Header, name sandboxproto.PrivateName) agentstore.SandboxPrivateDial {
	return agentstore.SandboxPrivateDial{SandboxID: h.SandboxID, AccountID: h.AccountID, NodeID: h.NodeID, Instance: h.Instance,
		App: name.App, Environment: name.Environment, Peer: name.Peer, Service: name.Service, Connector: name.Connector}
}

func (s *Server) servePeer(ctx context.Context, conn net.Conn, h sandboxprivate.Header, peer string) {
	lookup, cancel := context.WithTimeout(ctx, lookupTimeout)
	target, err := s.resolvePeer(lookup, dialOf(h, sandboxproto.PrivateName{Peer: peer}))
	cancel()
	caller := partyOf(h, sandboxproto.PrivateName{Peer: peer})
	switch {
	case errors.Is(err, agentstore.ErrNotFound): // not that session: it has no history.
		return
	case err != nil:
		s.Log.Warn("sandbox private call: resolve peer", "sandbox_id", h.SandboxID, "err", err)
		s.Calls.Refuse(api.SandboxPrivateUnavailable, caller)
		return
	case target.PeerID == "":
		s.Calls.Refuse(api.SandboxPrivateNotGranted, caller)
		return
	}
	caller.PeerID = target.PeerID
	called := sandboxcalllog.Party{SandboxID: target.PeerID, Direction: api.SandboxPrivateIn, Kind: api.SandboxPrivateKindSandbox, PeerID: h.SandboxID, Port: h.Port}
	// A paused peer has no VM, and a private connection does not resume it.
	if target.PeerNode == "" || target.PeerInstance == "" ||
		target.PeerState != agentstore.SandboxReady && target.PeerState != agentstore.SandboxFrozen {
		s.Calls.Refuse(api.SandboxPrivateNotRunning, caller, called)
		return
	}
	err = s.Calls.Serve(conn, func(conn net.Conn) error {
		return s.Peer(ctx, conn, gateway.Target{AppID: target.PeerID, NodeID: target.PeerNode, InstanceID: target.PeerInstance, Port: h.Port})
	}, caller, called)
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
	caller := partyOf(h, name)
	release, err := s.lookups.take(lookup)
	if err != nil {
		s.Calls.Refuse(api.SandboxPrivateUnavailable, caller)
		return
	}
	release = sync.OnceFunc(release)
	defer release()
	counted := s.Calls.Conn(conn)
	counted.Serve(caller)
	err = s.Service(ctx, counted, dialOf(h, name), release)
	if reason := serviceRefusal(err); reason != "" {
		counted.Refuse(reason)
	} else {
		counted.End(err != nil)
	}
	if err != nil && !errors.Is(err, agentstore.ErrNotFound) {
		s.Log.Info("sandbox private call: connector", "sandbox_id", h.SandboxID, "connector", name.Connector, "service", name.Service, "err", err)
	}
}

// serviceRefusal is why err refused a connection to a connector, or empty for
// one that was let through. Any other error is from before its connector was
// asked: access could not be checked, or the relay could not be reached.
func serviceRefusal(err error) string {
	switch {
	case err == nil, errors.Is(err, sandboxconnector.ErrUnreachable):
		return ""
	case errors.Is(err, agentstore.ErrNotFound):
		return api.SandboxPrivateNotGranted
	case errors.Is(err, sandboxconnector.ErrNotConnected):
		return api.SandboxPrivateNotConnected
	case errors.Is(err, sandboxconnector.ErrBusy):
		return api.SandboxPrivateConnectionLimit
	}
	return api.SandboxPrivateUnavailable
}

// serveApp answers one HTTP request of a connection to an app.
func (s *Server) serveApp(w http.ResponseWriter, r *http.Request) {
	conn, ok := r.Context().Value(connKey{}).(*appConn)
	if !ok {
		refuse(w, http.StatusForbidden, "the calling sandbox is unknown")
		return
	}
	h := conn.header
	name, err := sandboxproto.ParsePrivateName(h.Name)
	if err != nil {
		refuse(w, http.StatusForbidden, "the calling sandbox is unknown")
		return
	}
	admit, refused, caller := s.admitApp, refuse, "a sandbox"
	if h.AgentRunID != "" {
		admit, refused, caller = s.admitRunApp, refuseRun, "an agent run"
	}
	if wait, ok := s.requests.allow(h.SandboxID+h.AgentRunID, time.Now()); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(wait.Seconds())))))
		s.Calls.Refuse(api.SandboxPrivateRateLimit, partyOf(h, name))
		refused(w, http.StatusTooManyRequests, fmt.Sprintf("%s may send its apps %d requests a second", caller, api.SandboxPrivateRequestsPerSecond))
		return
	}
	call, ok := admit(w, r, h, name)
	if !ok {
		return
	}
	stripCallerHeaders(r.Header)
	if h.AgentRunID != "" {
		watched, done := s.watchedRequest(r, h, name)
		defer done()
		r = watched
	}
	party := partyOf(h, name)
	party.PeerID = call.Target.AppID
	conn.counted.Carry(party)
	w, answered := s.Calls.Response(w, r, party)
	returned := false
	defer func() { answered(returned) }()
	s.Call(w, r, gateway.SandboxServiceCaller{SandboxID: h.SandboxID, AgentRunID: h.AgentRunID, AgentName: call.agentName, AccountID: h.AccountID,
		TenantID: call.tenantID, AppAccountID: call.AppAccountID}, call)
	returned = true
}

// The app settings that accept callers.
const (
	sandboxCallersSetting       = "sandbox_caller_environments"
	tenantSandboxCallersSetting = "tenant_sandbox_caller_environments"
	agentCallersSetting         = "agent_caller_environments"
)

// admitApp checks both sides' access for one request, or answers the refusal.
func (s *Server) admitApp(w http.ResponseWriter, r *http.Request, h sandboxprivate.Header, name sandboxproto.PrivateName) (AppCall, bool) {
	lookup, cancel := context.WithTimeout(r.Context(), lookupTimeout)
	defer cancel()
	party := partyOf(h, name)
	release, err := s.lookups.take(lookup)
	if err != nil {
		s.Calls.Refuse(api.SandboxPrivateUnavailable, party)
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
		s.Calls.Refuse(api.SandboxPrivateUnavailable, party)
		refuse(w, http.StatusServiceUnavailable, "sandbox access could not be checked; retry shortly")
		return AppCall{}, false
	case target.AppID == "":
		s.Calls.Refuse(api.SandboxPrivateNotGranted, party)
		refuse(w, http.StatusForbidden, "this sandbox was not given access to "+h.Name)
		return AppCall{}, false
	}
	call, err := s.App(lookup, AppQuery{AppID: target.AppID, SandboxID: h.SandboxID, AccountID: h.AccountID, TenantID: target.TenantID, Environment: name.Environment})
	if err != nil {
		setting := sandboxCallersSetting
		if target.TenantID != "" {
			setting = tenantSandboxCallersSetting
		}
		s.refuseApp(w, h, name, setting, target.AppID, err)
		return AppCall{}, false
	}
	call.tenantID = target.TenantID
	return call, true
}

// refuseApp answers for a call the app's side does not take. setting is the
// app's list of the environments that accept this kind of caller.
func (s *Server) refuseApp(w http.ResponseWriter, h sandboxprivate.Header, name sandboxproto.PrivateName, setting, appID string, err error) {
	answer, callers := refuse, "sandbox calls"
	if h.AgentRunID != "" {
		answer, callers = refuseRun, "calls of hosted agents"
	}
	party, reason := partyOf(h, name), api.SandboxPrivateUnavailable
	if party.PeerID = appID; errors.Is(err, ErrAppRefuses) {
		reason = api.SandboxPrivateAppRefuses
	}
	s.Calls.Refuse(reason, party)
	var problem *api.Problem
	switch {
	case errors.Is(err, ErrAppRefuses):
		answer(w, http.StatusForbidden, fmt.Sprintf("%s does not accept %s in %s; add it to the app's %s", name.App, callers,
			api.SandboxPrivateEnvironmentName(name.Environment), setting))
	case errors.Is(err, ErrAppUnavailable):
		answer(w, http.StatusServiceUnavailable, h.Name+" has no deployment that can take calls")
	case errors.As(err, &problem):
		api.WriteProblem(w, problem)
	default:
		s.Log.Warn("sandbox private call: load app", "sandbox_id", h.SandboxID, "run_id", h.AgentRunID, "app", appID, "err", err)
		answer(w, http.StatusServiceUnavailable, "the app could not be read; retry shortly")
	}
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

type connKey struct{}

// appConn is an app connection with who opened it.
type appConn struct {
	net.Conn
	counted *sandboxcalllog.Conn
	header  sandboxprivate.Header
}

func newAppConn(c *sandboxcalllog.Conn, h sandboxprivate.Header) *appConn {
	return &appConn{Conn: c, counted: c, header: h}
}

func (c *appConn) Close() error {
	c.counted.End(false)
	return c.Conn.Close()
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
