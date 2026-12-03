package agentproxy

// Customer egress proxies (ADR-20261202083459 §1). A VM registered with an
// upstream leaves through it: after the proxy has named the destination and
// applied its caps and blocklist, it dials the customer's HTTP(S) proxy from
// the VM's agent address and asks it to CONNECT to the destination by name,
// instead of dialing the destination itself. The customer's proxy resolves
// the name, so geolocation follows it.

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Outcomes of a connection through a customer's proxy.
const (
	OutcomeProxyRefused     = "proxy_refused"
	OutcomeProxyUnreachable = "proxy_unreachable"
)

// UpstreamURLMaxBytes bounds a customer proxy URL.
const UpstreamURLMaxBytes = 2048

// upstreamTimeout bounds reaching the customer's proxy and its CONNECT
// answer.
const upstreamTimeout = 10 * time.Second

// Upstream is a customer's HTTP(S) proxy.
type Upstream struct {
	Scheme   string // http or https
	Host     string // a name or an IPv4 address
	Port     uint16
	Username string
	Password string
}

// ErrBadUpstream refuses a proxy URL the gateway will not use.
var ErrBadUpstream = errors.New("the proxy must be an http:// or https:// URL with a host, an optional user:password and port, " +
	"and no path; ports 25, 465 and 587 are refused")

// ParseUpstream reads a customer proxy URL.
func ParseUpstream(raw string) (*Upstream, error) {
	if raw == "" || len(raw) > UpstreamURLMaxBytes {
		return nil, ErrBadUpstream
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.Opaque != "" ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, ErrBadUpstream
	}
	up := &Upstream{Scheme: u.Scheme, Host: strings.ToLower(u.Hostname()), Port: 80}
	if u.Scheme == "https" {
		up.Port = 443
	}
	if p := u.Port(); p != "" {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n == 0 {
			return nil, ErrBadUpstream
		}
		up.Port = uint16(n)
	}
	if up.Port == 25 || up.Port == 465 || up.Port == 587 {
		return nil, ErrBadUpstream
	}
	if a, err := netip.ParseAddr(up.Host); err == nil {
		if !publicV4(a) {
			return nil, ErrBadUpstream
		}
	} else if !validHostname(up.Host) {
		return nil, ErrBadUpstream
	}
	if u.User != nil {
		up.Username = u.User.Username()
		up.Password, _ = u.User.Password()
	}
	return up, nil
}

// Display is the proxy without its credentials, for logs.
func (u *Upstream) Display() string {
	return u.Scheme + "://" + net.JoinHostPort(u.Host, strconv.Itoa(int(u.Port)))
}

// dialUpstream connects to target (host:port) through up, leaving from
// egress. It answers the open tunnel, or the outcome that refused it, and
// the proxy's answer to CONNECT when it gave one.
func (p *Proxy) dialUpstream(ctx context.Context, egress netip.Addr, up *Upstream, target string) (net.Conn, string, int) {
	// The proxy is a destination too: a blocked host is never dialed.
	if p.Blocklist.Blocks(up.Host) {
		return nil, OutcomeBlocklist, 0
	}
	ctx, cancel := context.WithTimeout(ctx, upstreamTimeout)
	defer cancel()
	addr, ok := p.upstreamAddr(ctx, up.Host)
	if !ok {
		return nil, OutcomeProxyUnreachable, 0
	}
	conn, err := p.Dial(ctx, egress, netip.AddrPortFrom(addr, up.Port))
	if err != nil {
		return nil, OutcomeProxyUnreachable, 0
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	if up.Scheme == "https" {
		// A name is verified against the certificate's names, an address
		// against its IP SANs.
		tc := tls.Client(conn, &tls.Config{MinVersion: tls.VersionTLS12, ServerName: up.Host})
		if err := tc.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			return nil, OutcomeProxyUnreachable, 0
		}
		conn = tc
	}
	var b strings.Builder
	fmt.Fprintf(&b, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n", target, target)
	if up.Username != "" || up.Password != "" {
		fmt.Fprintf(&b, "Proxy-Authorization: Basic %s\r\n", base64.StdEncoding.EncodeToString([]byte(up.Username+":"+up.Password)))
	}
	b.WriteString("\r\n")
	if _, err := conn.Write([]byte(b.String())); err != nil {
		_ = conn.Close()
		return nil, OutcomeProxyUnreachable, 0
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		_ = conn.Close()
		return nil, OutcomeProxyUnreachable, 0
	}
	_ = resp.Body.Close()
	// A proxy that sends bytes before the client spoke is not a tunnel.
	if resp.StatusCode/100 != 2 || br.Buffered() > 0 {
		_ = conn.Close()
		return nil, OutcomeProxyRefused, resp.StatusCode
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, "", resp.StatusCode
}

// upstreamAddr is the public IPv4 address the customer's proxy answers on.
// It is checked at each dial, so a name that later points inside is
// refused.
func (p *Proxy) upstreamAddr(ctx context.Context, host string) (netip.Addr, bool) {
	if a, err := netip.ParseAddr(host); err == nil {
		return a, publicV4(a)
	}
	resolve := p.Resolve
	if resolve == nil {
		resolve = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
		}
	}
	addrs, err := resolve(ctx, host)
	if err != nil {
		return netip.Addr{}, false
	}
	for _, a := range addrs {
		if a = a.Unmap(); publicV4(a) {
			return a, true
		}
	}
	return netip.Addr{}, false
}
