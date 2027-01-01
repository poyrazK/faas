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
// customer's proxy.
func (p *Proxy) serveBrokered(ctx context.Context, conn net.Conn, prefix []byte, host string, dst netip.AddrPort,
	reg Registration, rec *ConnRecord) string {
	rec.Brokered = true
	done := make(chan struct{})
	counted := &countingConn{Conn: conn, r: io.MultiReader(bytes.NewReader(prefix), conn), done: done}
	tc := tls.Server(counted, &tls.Config{
		MinVersion: tls.VersionTLS12,
		NextProtos: []string{"h2", "http/1.1"},
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			return reg.Broker.leaf(host)
		},
	})
	hsCtx, cancel := context.WithTimeout(ctx, brokerHandshakeTimeout)
	err := tc.HandshakeContext(hsCtx)
	cancel()
	if err != nil {
		rec.BytesUp, rec.BytesDown = counted.read.Load(), counted.written.Load()
		return OutcomeBrokerTLS
	}

	// A connection counts as let out only once something was reached.
	// last is where the latest direct dial went.
	local := rec.Egress
	tracked := rec.conn
	var last atomic.Pointer[reached]
	last.Store(&reached{dst: dst, local: local})
	traffic := &brokerTraffic{open: func() *TrafficConn {
		return p.Traffic.Open(reg, host, last.Load().dst, func() (up, down int64, ok bool) {
			return counted.read.Load(), counted.written.Load(), true
		})
	}}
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
				c, o, status := p.dialUpstream(ctx, local, reg.Upstream, net.JoinHostPort(host, strconv.Itoa(int(dst.Port()))))
				proxyStatus.Store(int64(status))
				if o != "" {
					outcome.Store(o)
					return nil, errors.New(o)
				}
				// The connection's outcome is its last dial's.
				outcome.Store(OutcomeAccepted)
				traffic.reached()
				return c, nil
			}
			dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			to, err := p.dialNamed(dialCtx, reg, tracked, host, local, dst)
			if err != nil {
				outcome.Store(OutcomeUpstream)
			} else {
				last.Store(&to)
				outcome.Store(OutcomeAccepted)
				traffic.reached()
			}
			return to.conn, err
		},
	}
	defer transport.CloseIdleConnections()
	forward := p.forwardTransport(reg)
	defer forward.CloseIdleConnections()

	var swaps, forwarded, refused atomic.Int64
	var forwardFailed atomic.Bool
	rp := &httputil.ReverseProxy{
		Transport: brokerTransport{direct: transport, forward: forward},
		Rewrite: func(pr *httputil.ProxyRequest) { //nolint:contextcheck // the choice travels in the request's own context.
			if c := forwardOf(pr.In.Context()); c != nil {
				rewriteForward(pr, c, host, reg.SandboxID)
				return
			}
			pr.Out.URL.Scheme = "https"
			pr.Out.URL.Host = host
			pr.Out.Host = host
		},
		ModifyResponse: func(resp *http.Response) error {
			traffic.reached()
			if used, ok := resp.Request.Context().Value(brokerUsedKey{}).([]scrubPair); ok {
				scrubResponse(resp.Header, used)
				scrubResponse(resp.Trailer, used)
			}
			if check, ok := resp.Request.Context().Value(packageCheckKey{}).(func(*http.Response)); ok {
				check(resp)
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) { //nolint:contextcheck // the choice travels in the request's own context.
			if forwardOf(r.Context()) != nil && !errors.Is(err, context.Canceled) {
				forwardFailed.Store(true)
			}
			w.WriteHeader(http.StatusBadGateway)
		},
		ErrorLog: log.New(io.Discard, "", 0),
	}
	packages := p.packageRules(ctx, reg, func() {
		refused.Add(1)
		p.Traffic.End(reg, host, dst, OutcomeBrokerPlainHTTP)
	})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !sameHost(r.Host, host) {
			// Domain fronting: a swap goes only to the host the VM named.
			http.Error(w, "the request's host is not the connection's", http.StatusMisdirectedRequest)
			return
		}
		d := reg.Broker.decide(r, host)
		if d.refused != "" {
			refused.Add(1)
			p.Traffic.End(reg, host, dst, OutcomeBrokerPlainHTTP)
			writeNotAllowed(w, r, host, d.refused)
			return
		}
		if d.forward == nil {
			// A forward goes to the customer's own service, not a registry.
			check, no := packages.Request(r, host) //nolint:bodyclose,contextcheck // the reverse proxy closes the response; the context is the request's
			if no != nil {
				no.Write(w)
				return
			}
			if check != nil {
				r = r.WithContext(context.WithValue(r.Context(), packageCheckKey{}, check))
			}
		}
		var used []scrubPair
		if d.forward != nil {
			forwarded.Add(1)
			r = r.WithContext(context.WithValue(r.Context(), brokerForwardKey{}, d.forward))
			used = []scrubPair{{d.forward.Value, "[removed]"}}
		} else {
			var n int
			n, used = rewrite(r, d.credentials)
			swaps.Add(int64(n))
		}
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
	ln := &oneConnListener{conn: tc, closed: make(chan struct{})}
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
	rec.traffic = traffic.close()
	rec.Dest, rec.Egress = last.Load().dst, last.Load().local
	if rec.traffic == nil && forwardFailed.Load() && outcome.Load() == OutcomeAccepted {
		// No dial to the host failed: the forward's service did not answer.
		p.Traffic.End(reg, host, dst, OutcomeUpstream)
	}
	rec.Swaps, rec.Forwarded, rec.Refused = swaps.Load(), forwarded.Load(), refused.Load()
	rec.ProxyStatus = int(proxyStatus.Load())
	rec.BytesUp, rec.BytesDown = counted.read.Load(), counted.written.Load()
	return outcome.Load().(string)
}

type brokerUsedKey struct{}

// brokerTraffic opens a brokered connection's running count at the first
// thing it reaches. The transports dial on their own goroutines, some after
// the connection ended: those open nothing.
type brokerTraffic struct {
	open func() *TrafficConn

	mu     sync.Mutex
	conn   *TrafficConn
	closed bool
}

func (b *brokerTraffic) reached() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.closed && b.conn == nil {
		b.conn = b.open()
	}
}

// close returns the count, or nil when nothing was reached.
func (b *brokerTraffic) close() *TrafficConn {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	return b.conn
}

// sameHost compares a request's Host or :authority, with any port 443, to
// the connection's name.
func sameHost(reqHost, host string) bool {
	h := strings.ToLower(reqHost)
	if hh, port, err := net.SplitHostPort(h); err == nil {
		if port != "443" {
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
