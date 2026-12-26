package agentproxy

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// brokerHandshakeTimeout bounds the VM's TLS handshake with the proxy.
const brokerHandshakeTimeout = 10 * time.Second

// serveBrokered carries a 443 connection to a brokered host
// (ADR-20261208174206 §3): it terminates the VM's TLS with host's leaf from
// the session's CA, swaps placeholders in each request, and sends it on
// over TLS verified for host, to the address the VM dialed or through the
// customer's proxy. A port 80 connection to a host with request rules
// (ADR-20261226014200 §2) takes the same path without TLS or swaps.
func (p *Proxy) serveBrokered(ctx context.Context, conn net.Conn, prefix []byte, host string, dst netip.AddrPort,
	reg Registration, rec *ConnRecord) string {
	rec.Brokered = true
	done := make(chan struct{})
	counted := &countingConn{Conn: conn, r: io.MultiReader(bytes.NewReader(prefix), conn), done: done}
	plain := dst.Port() != 443
	served, scheme := net.Conn(counted), "http"
	if !plain {
		tc, ok := terminateTLS(ctx, counted, reg.Broker, host)
		if !ok {
			rec.BytesUp, rec.BytesDown = counted.read.Load(), counted.written.Load()
			return OutcomeBrokerTLS
		}
		served, scheme = tc, "https"
	}
	var outcome atomic.Value
	outcome.Store(OutcomeAccepted)
	// The transport dials on its own goroutines, some after this returns:
	// the status goes into rec only once the server is closed.
	var proxyStatus atomic.Int64
	if reg.Upstream != nil {
		rec.Via = reg.Upstream.Display()
	}
	transport := &http.Transport{
		ForceAttemptHTTP2:   true,
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: p.UpstreamRoots},
		TLSHandshakeTimeout: 10 * time.Second,
		IdleConnTimeout:     90 * time.Second,
		MaxIdleConnsPerHost: 4,
		// One VM connection carries many HTTP/2 streams: it gets at most
		// this many upstream connections, and further requests wait.
		MaxConnsPerHost: api.AgentEgressBrokerUpstreamConnsMax,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			if reg.Upstream != nil {
				c, o, status := p.dialUpstream(ctx, rec.Egress, reg.Upstream, net.JoinHostPort(host, strconv.Itoa(int(dst.Port()))))
				proxyStatus.Store(int64(status))
				if o != "" {
					outcome.Store(o)
					return nil, errors.New(o)
				}
				// The connection's outcome is its last dial's.
				outcome.Store(OutcomeAccepted)
				return c, nil
			}
			dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			c, err := p.Dial(dialCtx, rec.Egress, dst)
			if err != nil {
				outcome.Store(OutcomeUpstream)
			} else {
				outcome.Store(OutcomeAccepted)
			}
			return c, err
		},
	}
	defer transport.CloseIdleConnections()

	var swaps, blocked atomic.Int64
	fw := p.newForwarder(reg, rec.Egress)
	defer fw.close()
	rp := &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = scheme
			pr.Out.URL.Host = host
			pr.Out.Host = host
			setRuleHeaders(pr.Out)
		},
		ModifyResponse: func(resp *http.Response) error {
			if used, ok := resp.Request.Context().Value(brokerUsedKey{}).([]scrubPair); ok {
				scrubResponse(resp.Header, used)
				scrubResponse(resp.Trailer, used)
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			w.WriteHeader(http.StatusBadGateway)
		},
		ErrorLog: log.New(io.Discard, "", 0),
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !sameHost(r.Host, host, dst.Port()) {
			// Domain fronting: a swap goes only to the host the VM named.
			http.Error(w, "the request's host is not the connection's", http.StatusMisdirectedRequest)
			return
		}
		verdict, refused := reg.Broker.judge(r, host)
		if refused != nil {
			blocked.Add(1)
			refused.write(w)
			return
		}
		if verdict.forward != nil {
			// Before any swap: a credential goes only to its own hosts.
			fw.serve(w, r, verdict.forward, scheme+"://"+host)
			return
		}
		if len(verdict.headers) > 0 {
			r = r.WithContext(context.WithValue(r.Context(), ruleHeadersKey{}, verdict.headers))
		}
		if plain {
			rp.ServeHTTP(w, r)
			return
		}
		n, used := reg.Broker.rewrite(r, host)
		swaps.Add(int64(n))
		if len(used) > 0 {
			r = r.WithContext(context.WithValue(r.Context(), brokerUsedKey{}, used))
		}
		rp.ServeHTTP(w, r)
		// Trailers arrive after the body, into w's header map: scrub them
		// before the server sends them.
		scrubResponse(w.Header(), used)
	})

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 30 * time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          log.New(io.Discard, "", 0),
		HTTP2:             &http.HTTP2Config{MaxConcurrentStreams: api.AgentEgressBrokerStreamsMax},
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	// The server must see the *tls.Conn itself to negotiate HTTP/2; done
	// closes when it, or a hijacking upgrade, closes the connection.
	ln := &oneConnListener{conn: served, closed: make(chan struct{})}
	go func() { _ = srv.Serve(ln) }()
	if p.Metrics != nil {
		p.Metrics.active.Inc()
		defer p.Metrics.active.Dec()
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
	_ = srv.Close()
	rec.Swaps, rec.Blocked = swaps.Load(), blocked.Load()
	rec.Forwarded, rec.ForwardFailed = fw.sent.Load(), fw.failed.Load()
	rec.ProxyStatus = int(proxyStatus.Load())
	rec.BytesUp, rec.BytesDown = counted.read.Load(), counted.written.Load()
	return outcome.Load().(string)
}

type brokerUsedKey struct{}

// terminateTLS answers the VM's handshake with host's leaf; false when it
// failed.
func terminateTLS(ctx context.Context, conn net.Conn, b *Broker, host string) (*tls.Conn, bool) {
	tc := tls.Server(conn, &tls.Config{
		MinVersion:     tls.VersionTLS12,
		NextProtos:     []string{"h2", "http/1.1"},
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return b.leaf(host) },
	})
	hsCtx, cancel := context.WithTimeout(ctx, brokerHandshakeTimeout)
	defer cancel()
	return tc, tc.HandshakeContext(hsCtx) == nil
}

// sameHost compares a request's Host or :authority, with the connection's
// port if any, to the connection's name.
func sameHost(reqHost, host string, port uint16) bool {
	h := strings.ToLower(reqHost)
	if hh, p, err := net.SplitHostPort(h); err == nil {
		if p != strconv.Itoa(int(port)) {
			return false
		}
		h = hh
	}
	return strings.TrimSuffix(h, ".") == host
}

// countingConn reads the peeked prefix before the connection, counts bytes
// each way, and closes done when it is closed.
type countingConn struct {
	net.Conn
	r       io.Reader
	read    atomic.Int64
	written atomic.Int64
	once    sync.Once
	done    chan struct{}
}

func (c *countingConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { close(c.done) })
	return err
}

func (c *countingConn) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	c.read.Add(int64(n))
	return n, err
}

func (c *countingConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	c.written.Add(int64(n))
	return n, err
}

// oneConnListener hands one connection to http.Server, then blocks until
// closed.
type oneConnListener struct {
	mu     sync.Mutex
	conn   net.Conn
	closed chan struct{}
	once   sync.Once
}

func (l *oneConnListener) Accept() (net.Conn, error) {
	l.mu.Lock()
	c := l.conn
	l.conn = nil
	l.mu.Unlock()
	if c != nil {
		return c, nil
	}
	<-l.closed
	return nil, net.ErrClosed
}

func (l *oneConnListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *oneConnListener) Addr() net.Addr { return &net.TCPAddr{} }
