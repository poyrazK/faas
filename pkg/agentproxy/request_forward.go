package agentproxy

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

// Forward rules (ADR-20261226014200 §5): a matching request goes to the
// customer's endpoint, never to its destination, whether or not the endpoint
// answers.

// ForwardKey is the value of a secret forward rules sign with.
type ForwardKey struct {
	Secret api.SandboxCredentialSecret `json:"secret"`
	Value  string                      `json:"value"`
}

// forwardTarget is one forward rule's endpoint.
type forwardTarget struct {
	rule int
	url  *url.URL
	key  string
}

// forwardTargets reads spec's forward rules, whose shape
// ValidateSandboxRequestRules checked.
func forwardTargets(spec BrokerSpec) (map[int]*forwardTarget, error) {
	keys := map[api.SandboxCredentialSecret]string{}
	for _, k := range spec.ForwardKeys {
		if !api.ValidSandboxCredentialValue(k.Value) {
			return nil, fmt.Errorf("%w: a forward secret is %d to %d bytes of printable ASCII", ErrBadBroker,
				api.SandboxCredentialValueMinBytes, api.SandboxCredentialValueMaxBytes)
		}
		keys[k.Secret] = k.Value
	}
	out := map[int]*forwardTarget{}
	for i, r := range spec.Rules {
		if r.Forward == nil {
			continue
		}
		u, err := api.ParseSandboxForwardURL(r.Forward.URL)
		if err != nil {
			return nil, fmt.Errorf("%w: rule %d: forward.url %w", ErrBadBroker, i, err)
		}
		key, ok := keys[r.Forward.Secret]
		if !ok {
			return nil, fmt.Errorf("%w: rule %d: its forward secret is missing", ErrBadBroker, i)
		}
		out[i] = &forwardTarget{rule: i, url: u, key: key}
	}
	return out, nil
}

// forwarder sends one VM connection's forwarded requests.
type forwarder struct {
	p            *Proxy
	reg          Registration
	egress       netip.Addr
	transport    *http.Transport
	rp           *httputil.ReverseProxy
	sent, failed atomic.Int64
}

type forwardKey struct{}

// forwardedRequest is what Rewrite needs of a request being forwarded.
type forwardedRequest struct {
	target *forwardTarget
	url    string // what the VM asked for
}

// newForwarder prepares forwarding for reg's connection, which leaves from
// egress; nothing is dialed before the first request.
func (p *Proxy) newForwarder(reg Registration, egress netip.Addr) *forwarder {
	if !egress.Is4() {
		// The endpoint is dialed over IPv4 whatever family the VM used.
		egress = p.addressFor(reg.Addr)
	}
	f := &forwarder{p: p, reg: reg, egress: egress}
	f.transport = &http.Transport{
		ForceAttemptHTTP2:     true,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: p.UpstreamRoots},
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: p.forwardTimeout(),
		IdleConnTimeout:       90 * time.Second,
		MaxConnsPerHost:       api.AgentEgressBrokerUpstreamConnsMax,
		// The VM's own Accept-Encoding goes through unchanged.
		DisableCompression: true,
		DialContext:        f.dial,
	}
	f.rp = &httputil.ReverseProxy{Transport: f.transport, Rewrite: f.rewrite, ErrorHandler: f.fail, ErrorLog: log.New(io.Discard, "", 0)}
	return f
}

func (p *Proxy) forwardTimeout() time.Duration {
	if p.ForwardTimeout > 0 {
		return p.ForwardTimeout
	}
	return time.Duration(api.SandboxRequestForwardTimeoutSec) * time.Second
}

func (f *forwarder) close() { f.transport.CloseIdleConnections() }

// serve has target answer r, a request to origin (scheme://host).
func (f *forwarder) serve(w http.ResponseWriter, r *http.Request, target *forwardTarget, origin string) {
	f.sent.Add(1)
	uri := r.URL.RequestURI()
	if !strings.HasPrefix(uri, "/") {
		uri = "/" + uri // OPTIONS *
	}
	f.rp.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), forwardKey{}, forwardedRequest{target: target, url: origin + uri})))
}

func (f *forwarder) rewrite(pr *httputil.ProxyRequest) {
	fr, _ := pr.In.Context().Value(forwardKey{}).(forwardedRequest)
	u := *fr.target.url
	pr.Out.URL, pr.Out.Host = &u, u.Host
	for name := range pr.Out.Header {
		if strings.HasPrefix(strings.ToLower(name), "gregale-") {
			delete(pr.Out.Header, name)
		}
	}
	id, ts := uuid.NewString(), strconv.FormatInt(f.p.clock().Unix(), 10)
	h := pr.Out.Header
	h.Set(api.SandboxForwardIDHeader, id)
	h.Set(api.SandboxForwardTimestampHeader, ts)
	h.Set(api.SandboxForwardSandboxHeader, f.reg.SandboxID)
	h.Set(api.SandboxForwardURLHeader, fr.url)
	h.Set(RequestRuleHeader, strconv.Itoa(fr.target.rule))
	h.Set(api.SandboxForwardSignatureHeader, api.SandboxForwardSignature(fr.target.key, id, ts, f.reg.SandboxID, pr.In.Method, fr.url))
}

// fail answers for an endpoint that did not. The request never goes to its
// destination instead.
func (f *forwarder) fail(w http.ResponseWriter, r *http.Request, err error) {
	f.failed.Add(1)
	fr, _ := r.Context().Value(forwardKey{}).(forwardedRequest)
	status, detail := http.StatusBadGateway, "could not be reached"
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		status, detail = http.StatusGatewayTimeout, "did not answer in time"
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("Cache-Control", "no-store")
	if fr.target != nil {
		w.Header().Set(RequestRuleHeader, strconv.Itoa(fr.target.rule))
		detail = "network.request_rules[" + strconv.Itoa(fr.target.rule) + "] forwards this request to an endpoint that " + detail
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(api.Problem{Type: "about:blank", Title: "Forwarding failed", Status: status,
		Code: api.CodeSandboxRequestForwardFailed, Detail: detail})
}

// dial connects to an endpoint as the VM would leave: from its agent address,
// or through the customer's proxy. The endpoint counts toward the caps like
// any destination, and its name is checked at each dial, so one that points
// inside is refused.
func (f *forwarder) dial(ctx context.Context, _, addr string) (net.Conn, error) {
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return nil, err
	}
	if f.p.Blocklist.Blocks(host) {
		return nil, errors.New(OutcomeBlocklist)
	}
	release, refused := f.p.limiter.acquire(f.reg.Addr, f.reg.AccountID, capDomain(host))
	if refused != "" {
		return nil, errors.New(refused)
	}
	conn, err := f.connect(ctx, host, uint16(port), addr)
	if err != nil {
		release()
		return nil, err
	}
	return &releasingConn{Conn: conn, release: release}, nil
}

func (f *forwarder) connect(ctx context.Context, host string, port uint16, addr string) (net.Conn, error) {
	if f.reg.Upstream != nil {
		conn, outcome, _ := f.p.dialUpstream(ctx, f.egress, f.reg.Upstream, addr)
		if outcome != "" {
			return nil, errors.New(outcome)
		}
		return conn, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ip, ok := f.p.upstreamAddr(ctx, host)
	if !ok {
		return nil, errors.New(OutcomeUpstream)
	}
	return f.p.Dial(ctx, f.egress, netip.AddrPortFrom(ip, port))
}

// releasingConn gives its cap back when it closes.
type releasingConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func (c *releasingConn) Close() error {
	defer c.once.Do(c.release)
	return c.Conn.Close()
}
