package agentproxy

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/net/publicsuffix"

	"github.com/onebox-faas/faas/pkg/packagefirewall"
)

// Proxy is the politeness proxy. nftables on the gateway redirects agent
// TCP 80 and 443 to its listeners; it reads where each connection was going,
// names the destination, applies the caps, and dials it from one of the
// agent addresses.
type Proxy struct {
	Registry  *Registry
	Blocklist *Blocklist
	// Addresses are the agent public addresses; a VM always leaves from
	// the same one.
	Addresses []netip.Addr
	// Addresses6 are the IPv6 addresses agent traffic to IPv6 destinations
	// leaves from. Empty, IPv6 destinations are refused
	// (ADR-20261213134629 amendment 2026-12-18, G3).
	Addresses6 []netip.Addr
	// OriginalDestination is where a redirected connection was going.
	OriginalDestination func(net.Conn) (netip.AddrPort, error)
	// Dial connects to dst from local.
	Dial func(ctx context.Context, local netip.Addr, dst netip.AddrPort) (net.Conn, error)
	// Resolve finds a customer proxy's IPv4 addresses; nil is the
	// system resolver (ADR-20261202083459 §1).
	Resolve     func(ctx context.Context, host string) ([]netip.Addr, error)
	PeekTimeout time.Duration
	// UpstreamRoots verify brokered hosts' certificates; nil is the
	// system roots (ADR-20261208174206 §3).
	UpstreamRoots *x509.CertPool
	// ConnLog receives one line per connection, accepted or refused
	// (ADR-20261117185346 §5).
	ConnLog *slog.Logger
	Metrics *Metrics
	// Traffic counts what each session's node collects for its traffic log;
	// nil counts nothing.
	Traffic *Traffic
	// Malware is the current malware list, or nil before one is loaded, and
	// PackageMemory bounds what package indexes take (ADR-20270101150000).
	Malware       func() *packagefirewall.List
	PackageMemory *packagefirewall.Budget
	// now is the clock; nil is time.Now.
	now func() time.Time

	limiter *limiter
	// open counts the connections being carried (Wait).
	open sync.WaitGroup
}

// Configure sets the caps; it must run before Serve.
func (p *Proxy) Configure(caps Caps) { p.limiter = newLimiter(caps) }

// Serve accepts connections from ln until ctx ends or ln fails; ctx's end
// also ends the brokered ones.
func (p *Proxy) Serve(ctx context.Context, ln net.Listener) error {
	return p.ServeUntil(ctx, ctx, ln)
}

// Wait returns once every accepted connection has ended or ctx has. Call it
// after every Serve has returned.
func (p *Proxy) Wait(ctx context.Context) {
	done := make(chan struct{})
	go func() {
		p.open.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// ServeUntil accepts connections from ln until ctx ends or ln fails, and
// carries them under conns: a handed-off generation stops accepting and lets
// its connections finish.
func (p *Proxy) ServeUntil(ctx, conns context.Context, ln net.Listener) error {
	if p.limiter == nil || p.Registry == nil || len(p.Addresses) == 0 || p.OriginalDestination == nil || p.Dial == nil {
		return errors.New("agentproxy: proxy is not configured")
	}
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil //nolint:nilerr // the listener closed because ctx ended: a clean stop
			}
			return err
		}
		p.open.Go(func() { p.handle(conns, conn) })
	}
}

// handle serves one agent connection and records its outcome.
func (p *Proxy) handle(ctx context.Context, conn net.Conn) {
	defer func() { _ = conn.Close() }()
	rec := ConnRecord{Start: p.clock()}
	rec.Source, _ = netip.ParseAddrPort(conn.RemoteAddr().String())
	rec.Source = netip.AddrPortFrom(rec.Source.Addr().Unmap(), rec.Source.Port())
	rec.Outcome = p.serve(ctx, conn, &rec)
	if rec.traffic != nil {
		p.Traffic.Close(rec.reg, rec.traffic, rec.BytesUp, rec.BytesDown)
	} else if rec.reg.Addr.IsValid() {
		p.Traffic.End(rec.reg, rec.Host, rec.Dest, rec.Outcome)
	}
	if p.Metrics != nil {
		p.Metrics.connections.WithLabelValues(rec.Outcome).Inc()
	}
	logConn(ctx, p.ConnLog, &rec, p.clock())
}

func (p *Proxy) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

// serve carries conn and fills rec as it learns who and where; it returns
// the outcome.
func (p *Proxy) serve(ctx context.Context, conn net.Conn, rec *ConnRecord) string {
	if !rec.Source.IsValid() {
		return OutcomeUnregistered
	}
	// An IPv6 source stands for the IPv4 tunnel address it embeds, so one
	// registration covers both families.
	reg, ok := p.Registry.Lookup(TunnelIPv4(rec.Source.Addr()))
	if !ok {
		return OutcomeUnregistered
	}
	rec.Node, rec.AccountID, rec.SandboxID, rec.reg = reg.Node, reg.AccountID, reg.SandboxID, reg
	dst, err := p.OriginalDestination(conn)
	if err != nil {
		return OutcomeBadDestination
	}
	dst = netip.AddrPortFrom(dst.Addr().Unmap(), dst.Port())
	rec.Dest = dst
	if !p.publicDestination(dst.Addr()) || (dst.Port() != 80 && dst.Port() != 443) {
		return OutcomeBadDestination
	}
	_ = conn.SetReadDeadline(time.Now().Add(p.PeekTimeout))
	var host string
	var prefix []byte
	if dst.Port() == 443 {
		host, prefix, err = peekTLS(conn)
	} else {
		host, prefix, err = peekHTTP(conn)
	}
	_ = conn.SetReadDeadline(time.Time{})
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if len(host) <= 253 {
		rec.Host = host
	}
	if err != nil || !validHostname(host) {
		return OutcomeNoSNI
	}
	domain := capDomain(host)
	if p.Blocklist.Blocks(host) {
		return OutcomeBlocklist
	}
	// cut ends when a new broker makes this connection stale. It is apart
	// from ctx, whose end lets open connections finish.
	cut, cutNow := context.WithCancel(context.WithoutCancel(ctx))
	defer cutNow()
	context.AfterFunc(cut, func() { _ = conn.Close() })
	rec.conn = &vmConn{host: host, broker: reg.Broker, cut: cutNow}
	untrack, ok := p.Registry.track(reg.Addr, rec.conn)
	if !ok {
		return OutcomeBrokerReplaced
	}
	defer untrack()
	// A customer's proxy connects by name, wherever the VM dialed.
	ownEdge := reg.Upstream == nil && reg.Edge.reaches(dst.Addr())
	release, refused := p.limiter.acquire(reg.Addr, reg.AccountID, domain, ownEdge)
	if refused != "" {
		return refused
	}
	defer release()
	rec.Egress = reg.sourceFor(p.egressFor(reg.Addr, dst.Addr()), dst.Addr())
	if reg.Upstream != nil {
		// A customer's proxy is reached over IPv4 whatever family the
		// agent used (upstreamAddr).
		rec.Egress = p.addressFor(reg.Addr)
	}
	if reg.Egress.IsValid() {
		// A dedicated address is IPv4 only (ADR-20261220090000 §5): never
		// carry the session out from a shared IPv6 address instead.
		if !dst.Addr().Is4() {
			return OutcomeBadDestination
		}
		rec.Egress = reg.Egress
	}
	if dst.Port() == 80 && reg.Broker.Guards(host) {
		return OutcomeBrokerPlainHTTP
	}
	if dst.Port() == 443 && reg.Broker.Brokers(host) {
		brokered, stop := context.WithCancel(ctx)
		defer stop()
		context.AfterFunc(cut, stop)
		return p.serveBrokered(brokered, conn, prefix, host, dst, reg, rec)
	}
	var upstream net.Conn
	if reg.Upstream != nil {
		// The customer's proxy carries it (ADR-20261202083459 §1).
		rec.Via = reg.Upstream.Display()
		var outcome string
		if upstream, outcome, rec.ProxyStatus = p.dialUpstream(ctx, rec.Egress, reg.Upstream, net.JoinHostPort(host, strconv.Itoa(int(dst.Port())))); outcome != "" {
			return outcome
		}
	} else {
		dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		to, err := p.dialNamed(dialCtx, reg, rec.conn, host, rec.Egress, dst)
		cancel()
		if err != nil {
			return OutcomeUpstream
		}
		upstream, dst, rec.Dest, rec.Egress = to.conn, to.dst, to.dst, to.local
	}
	defer func() { _ = upstream.Close() }()
	context.AfterFunc(cut, func() { _ = upstream.Close() })
	rec.traffic = p.Traffic.Open(reg, host, dst, socketCounters(conn))
	n, err := upstream.Write(prefix)
	rec.BytesUp = int64(n)
	if err != nil {
		return OutcomeUpstream
	}
	if p.Metrics != nil {
		p.Metrics.active.Inc()
		defer p.Metrics.active.Dec()
	}
	up, down := splice(conn, upstream)
	rec.BytesUp += up
	rec.BytesDown = down
	return OutcomeAccepted
}

// addressFor is the agent address vm leaves from, the same for its life.
func (p *Proxy) addressFor(vm netip.Addr) netip.Addr { return AddressFor(p.Addresses, vm) }

// AddressFor picks vm's agent address from its low bits: index
// vm & (size-1), where size is the smallest power of two holding every
// address, modulo the count. The gateway's nftables source NAT
// (agent-egress-gw.nft.j2) makes the same choice for traffic the proxy does
// not carry, so a VM leaves from one address whatever the port.
func AddressFor(addresses []netip.Addr, vm netip.Addr) netip.Addr {
	n := len(addresses)
	size := 1
	for size < n {
		size <<= 1
	}
	b := vm.As4()
	return addresses[(int(b[3])&(size-1))%n]
}

// splice copies both ways until each side has finished sending, and
// returns the bytes carried from a to b and from b to a.
func splice(a, b net.Conn) (aToB, bToA int64) {
	var wg sync.WaitGroup
	wg.Add(2)
	half := func(dst, src net.Conn, n *int64) {
		defer wg.Done()
		*n, _ = io.Copy(dst, src)
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		} else {
			_ = dst.Close()
		}
	}
	go half(a, b, &bToA)
	go half(b, a, &aToB)
	wg.Wait()
	return aToB, bToA
}

// publicV4 is a public unicast IPv4 address: never a private, shared,
// loopback, link-local, benchmarking or reserved one. The proxy dials from
// the gateway itself, so the gateway's forward deny does not cover it.
func publicV4(a netip.Addr) bool {
	if !a.Is4() || !a.IsGlobalUnicast() || a.IsPrivate() {
		return false
	}
	for _, p := range deniedV4 {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

var deniedV4 = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/3"),
}

// capDomain is the registrable domain the per-domain caps count against.
// A name that is itself on the public suffix list (httpbin.org,
// postman-echo.com, s3.amazonaws.com) has no eTLD+1 and counts as itself.
func capDomain(host string) string {
	if domain, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil {
		return domain
	}
	return host
}

// validHostname is a lowercase DNS name of at least two labels, not an
// address.
func validHostname(h string) bool {
	if len(h) == 0 || len(h) > 253 || !strings.Contains(h, ".") {
		return false
	}
	if _, err := netip.ParseAddr(h); err == nil {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' && r != '_' {
				return false
			}
		}
	}
	return true
}

// Metrics are the proxy's series (ADR-20261117185346 §Metrics).
type Metrics struct {
	connections *prometheus.CounterVec
	packages    *prometheus.CounterVec
	unlisted    prometheus.Counter
	active      prometheus.Gauge
}

// NewMetrics registers the proxy's series on reg.
func NewMetrics(reg prometheus.Registerer, registry *Registry) *Metrics {
	m := &Metrics{
		connections: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "agent_egress_connections_total",
			Help: "Agent egress connections by outcome: accepted, or why the proxy refused them."}, []string{"outcome"}),
		active: prometheus.NewGauge(prometheus.GaugeOpts{Name: "agent_egress_active_connections",
			Help: "Agent egress connections the proxy is carrying."}),
	}
	m.packages = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "agent_egress_packages_total",
		Help: "Packages the package rules acted on, by ecosystem, action (blocked, hidden from an index, or reported only) and reason."},
		[]string{"ecosystem", "action", "reason"})
	m.unlisted = prometheus.NewCounter(prometheus.CounterOpts{Name: "agent_egress_package_checks_without_list_total",
		Help: "Package requests checked for malware with no malware list loaded, so nothing could match."})
	reg.MustRegister(m.connections, m.active, m.packages, m.unlisted, prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "agent_egress_registrations",
		Help: "Agent VMs registered with the proxy."}, func() float64 { return float64(registry.Len()) }))
	return m
}
