package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// modelCallRelay relays app connections one HTTP request at a time, so a
// model call can be held until the run's checkpoint is taken
// (ADR-20261224211500). Without one the relay copies bytes unread.
type modelCallRelay struct {
	conns chan net.Conn
	srv   *http.Server
}

// relayModelCalls is the run's modelCallRelay, or nil.
var relayModelCalls atomic.Pointer[modelCallRelay]

// newModelCallRelay calls before with every model call before it forwards it.
func newModelCallRelay(dial func() (relayHostConn, error), before func(*http.Request), log *slog.Logger) *modelCallRelay {
	proxy := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Scheme, r.Out.URL.Host = "http", "relay"
			r.Out.URL.RawQuery = r.In.URL.RawQuery
			r.Out.Host = r.In.Host
		},
		Transport: &http.Transport{
			DialContext: func(context.Context, string, string) (net.Conn, error) {
				host, err := dial()
				if err != nil {
					return nil, err
				}
				return relayNetConn{host}, nil
			},
			DisableCompression: true,
			DisableKeepAlives:  true, // one host stream per request, as one per connection before
		},
		FlushInterval: -1, // a model's answer streams
		ErrorLog:      slog.NewLogLogger(log.Handler(), slog.LevelDebug),
	}
	m := &modelCallRelay{conns: make(chan net.Conn)}
	m.srv = &http.Server{
		ReadHeaderTimeout: time.Minute,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelDebug),
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isModelCall(r) {
				before(r)
			}
			// The host may answer before it has the whole prompt, such as to
			// refuse it. Without this the server then drops the rest of the
			// prompt, and the proxy that still sends it cuts the answer off.
			_ = http.NewResponseController(w).EnableFullDuplex()
			proxy.ServeHTTP(w, r)
		}),
	}
	go func() { _ = m.srv.Serve(chanListener{m.conns}) }()
	return m
}

// serve answers conn's requests and returns once it is closed.
func (m *modelCallRelay) serve(conn net.Conn) {
	closed := make(chan struct{})
	m.conns <- &notifyConn{Conn: conn, closed: closed}
	<-closed
}

// isModelCall reports whether r asks a provider for a model's answer.
// Counting tokens and listing models are not steps.
func isModelCall(r *http.Request) bool {
	if r.Method != http.MethodPost || !strings.HasPrefix(r.URL.Path, "/i/") {
		return false
	}
	p := strings.TrimSuffix(r.URL.Path, "/")
	return strings.HasSuffix(p, "/responses") || strings.HasSuffix(p, "/messages") || strings.HasSuffix(p, "/chat/completions")
}

type chanListener struct{ conns chan net.Conn }

func (l chanListener) Accept() (net.Conn, error) {
	conn, ok := <-l.conns
	if !ok {
		return nil, net.ErrClosed
	}
	return conn, nil
}
func (chanListener) Close() error   { return nil }
func (chanListener) Addr() net.Addr { return relayAddr{} }

type notifyConn struct {
	net.Conn
	once   sync.Once
	closed chan struct{}
}

func (c *notifyConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { close(c.closed) })
	return err
}

// relayNetConn makes a host stream a net.Conn for net/http, which sets no
// deadlines on it here.
type relayNetConn struct{ relayHostConn }

func (relayNetConn) LocalAddr() net.Addr              { return relayAddr{} }
func (relayNetConn) RemoteAddr() net.Addr             { return relayAddr{} }
func (relayNetConn) SetDeadline(time.Time) error      { return errors.ErrUnsupported }
func (relayNetConn) SetReadDeadline(time.Time) error  { return errors.ErrUnsupported }
func (relayNetConn) SetWriteDeadline(time.Time) error { return errors.ErrUnsupported }

type relayAddr struct{}

func (relayAddr) Network() string { return "relay" }
func (relayAddr) String() string  { return "relay" }
