// Package sandboxcalls serves a sandbox session's private connections
// (ADR-20261223130000 §3): HTTP to an internal app the session and the app
// agreed on, and TCP to another session of its group. vmmd attests the
// session on every connection; this package checks its access against the
// database for every connection and every HTTP request.
package sandboxcalls

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"slices"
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

// AppCall is one admitted HTTP call's target.
type AppCall struct {
	Target       gateway.ServiceTarget
	DeploymentID string
}

// Server serves the sandbox socket.
type Server struct {
	// Resolve is agentstore.Store.ResolveSandboxPrivate.
	Resolve func(ctx context.Context, d agentstore.SandboxPrivateDial) (agentstore.SandboxPrivateTarget, error)
	// App checks the app's side and picks the deployment. stickyKey keeps a
	// session on one deployment of a traffic split.
	App func(ctx context.Context, appID, accountID, environment, stickyKey string) (AppCall, error)
	// Call forwards an admitted request to the app.
	Call func(w http.ResponseWriter, r *http.Request, caller gateway.SandboxServiceCaller, call AppCall)
	// Peer carries conn to a port of a session on target.NodeID.
	Peer func(ctx context.Context, conn net.Conn, target gateway.Target) error
	// PeerUID reads the connecting process's uid; AllowedUID is vmmd's.
	PeerUID    func(net.Conn) (int, error)
	AllowedUID int
	Log        *slog.Logger
}

// Serve accepts connections until ln closes, then waits for the open ones.
// ctx's end closes the listener and every connection.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	conns := make(chan net.Conn)
	srv := &http.Server{Handler: http.HandlerFunc(s.serveApp), ReadHeaderTimeout: 30 * time.Second, IdleTimeout: idleTimeout,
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
	stop := context.AfterFunc(ctx, func() { _, _ = ln.Close(), srv.Close() })
	defer stop()
	var sessions sync.WaitGroup
	var acceptErr error
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() == nil && !errors.Is(err, net.ErrClosed) {
				acceptErr = fmt.Errorf("sandbox private socket: %w", err)
			}
			break
		}
		sessions.Go(func() { s.serveConn(ctx, conn, conns) })
	}
	sessions.Wait()
	close(accepted)
	serving.Wait()
	_ = srv.Shutdown(ctx)
	return acceptErr
}

// serveConn reads who is calling and hands the connection on. A refusal
// closes it: the guest sees a reset.
func (s *Server) serveConn(ctx context.Context, conn net.Conn, app chan<- net.Conn) {
	keep := false
	defer func() {
		if !keep {
			_ = conn.Close()
		}
	}()
	if uid, err := s.PeerUID(conn); err != nil || uid != s.AllowedUID {
		s.Log.Warn("sandbox private socket: refused a peer", "uid", uid, "err", err)
		return
	}
	_ = conn.SetReadDeadline(time.Now().Add(headerTimeout))
	h, err := sandboxprivate.ReadHeader(conn)
	if err != nil {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	name, err := sandboxproto.ParsePrivateName(h.Name)
	if err != nil {
		return
	}
	if name.Peer != "" {
		s.servePeer(ctx, conn, h, name.Peer)
		return
	}
	if !slices.Contains(api.SandboxPrivateAppPorts, h.Port) {
		return
	}
	select {
	case app <- &appConn{Conn: conn, header: h}:
		keep = true
	case <-ctx.Done():
	}
}

func dialOf(h sandboxprivate.Header, name sandboxproto.PrivateName) agentstore.SandboxPrivateDial {
	return agentstore.SandboxPrivateDial{SandboxID: h.SandboxID, AccountID: h.AccountID, NodeID: h.NodeID, Instance: h.Instance,
		App: name.App, Environment: name.Environment, Peer: name.Peer}
}

func (s *Server) servePeer(ctx context.Context, conn net.Conn, h sandboxprivate.Header, peer string) {
	lookup, cancel := context.WithTimeout(ctx, lookupTimeout)
	target, err := s.Resolve(lookup, dialOf(h, sandboxproto.PrivateName{Peer: peer}))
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
	lookup, cancel := context.WithTimeout(r.Context(), lookupTimeout)
	defer cancel()
	target, err := s.Resolve(lookup, dialOf(h, name))
	switch {
	case errors.Is(err, agentstore.ErrNotFound):
		refuse(w, http.StatusForbidden, "the calling sandbox is not running")
		return
	case err != nil:
		s.Log.Warn("sandbox private call: resolve app", "sandbox_id", h.SandboxID, "err", err)
		refuse(w, http.StatusServiceUnavailable, "sandbox access could not be checked; retry shortly")
		return
	case target.AppID == "":
		refuse(w, http.StatusForbidden, "this sandbox was not given access to "+h.Name)
		return
	}
	call, err := s.App(lookup, target.AppID, h.AccountID, name.Environment, h.SandboxID)
	var problem *api.Problem
	switch {
	case errors.Is(err, ErrAppRefuses):
		environment := api.SandboxPrivateEnvironmentName(name.Environment)
		refuse(w, http.StatusForbidden, fmt.Sprintf("%s does not accept sandbox calls in %s; add it to the app's sandbox_caller_environments", name.App, environment))
		return
	case errors.Is(err, ErrAppUnavailable):
		refuse(w, http.StatusServiceUnavailable, h.Name+" has no deployment that can take calls")
		return
	case errors.As(err, &problem):
		api.WriteProblem(w, problem)
		return
	case err != nil:
		s.Log.Warn("sandbox private call: load app", "sandbox_id", h.SandboxID, "app", target.AppID, "err", err)
		refuse(w, http.StatusServiceUnavailable, "the app could not be read; retry shortly")
		return
	}
	stripCallerHeaders(r.Header)
	s.Call(w, r, gateway.SandboxServiceCaller{SandboxID: h.SandboxID, AccountID: h.AccountID}, call)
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
