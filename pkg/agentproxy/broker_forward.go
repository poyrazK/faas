package agentproxy

// adr: 20261224200000 §6 — requests a forward names go to the customer's own
// HTTPS service. It gets the request as the sandbox sent it, placeholders
// included, never a credential's value, signed with the forward's own.

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

// Headers a forwarded request carries. A sandbox's own are dropped, spelled
// with _ too.
const (
	// ForwardSignatureHeader is api.SandboxForwardSignature, which tells the
	// service that Gregale sent the request. The key itself is never sent.
	ForwardSignatureHeader = "Gregale-Forward-Signature"
	// ForwardIDHeader is the request's ID, ForwardTimestampHeader when it
	// was signed, in Unix seconds.
	ForwardIDHeader        = "Gregale-Forward-Id"
	ForwardTimestampHeader = "Gregale-Forward-Timestamp"
	// ForwardURLHeader is the URL the sandbox asked for.
	ForwardURLHeader = "Gregale-Forward-Url"
	// ForwardHostHeader is the host the sandbox asked for.
	ForwardHostHeader = "Gregale-Forward-Host"
	// ForwardSandboxHeader is the session's id.
	ForwardSandboxHeader = "Gregale-Forward-Sandbox-Id"
)

const forwardHeaderPrefix = "Gregale-Forward-"

type brokerForwardKey struct{}

// forwardOf is the forward the handler chose for a request, or nil.
func forwardOf(ctx context.Context) *BrokerCredential {
	c, _ := ctx.Value(brokerForwardKey{}).(*BrokerCredential)
	return c
}

// rewriteForward points pr at c's service: its URL's path, then the
// request's own path and query.
func rewriteForward(pr *httputil.ProxyRequest, c *BrokerCredential, host, sandboxID string) {
	target, err := url.Parse(c.URL)
	if err != nil {
		return // NewBroker checked it.
	}
	// Out, not In: ReverseProxy has dropped query parameters it cannot
	// parse, and the signed URL must be the one the service receives.
	asked := "https://" + host + pr.Out.URL.RequestURI()
	pr.SetURL(target)
	pr.Out.Host = target.Host
	for name := range pr.Out.Header {
		if strings.HasPrefix(http.CanonicalHeaderKey(dashed(name)), forwardHeaderPrefix) {
			delete(pr.Out.Header, name)
		}
	}
	id, at := uuid.NewString(), strconv.FormatInt(time.Now().Unix(), 10)
	pr.Out.Header.Set(ForwardIDHeader, id)
	pr.Out.Header.Set(ForwardTimestampHeader, at)
	pr.Out.Header.Set(ForwardURLHeader, asked)
	pr.Out.Header.Set(ForwardSignatureHeader, api.SandboxForwardSignature(c.Value, id, at, sandboxID, pr.In.Method, asked))
	pr.Out.Header.Set(ForwardHostHeader, host)
	pr.Out.Header.Set(ForwardSandboxHeader, sandboxID)
}

// forwardTransport reaches forwards' services from egress, or through the
// customer's proxy when the session has one. The name is resolved at each
// dial and must be a public address, so a service cannot point inside.
func (p *Proxy) forwardTransport(reg Registration) *http.Transport {
	egress, up := p.egress4For(reg), reg.Upstream
	return &http.Transport{
		ForceAttemptHTTP2:   true,
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: p.UpstreamRoots},
		TLSHandshakeTimeout: 10 * time.Second,
		IdleConnTimeout:     90 * time.Second,
		MaxIdleConnsPerHost: 4,
		MaxConnsPerHost:     api.AgentEgressBrokerUpstreamConnsMax,
		DialContext: func(ctx context.Context, _, target string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(target)
			if err != nil {
				return nil, err
			}
			if p.Blocklist.Blocks(host) {
				return nil, errors.New(OutcomeBlocklist)
			}
			if up != nil {
				c, refused, _ := p.dialUpstream(ctx, egress, up, target)
				if refused != "" {
					return nil, errors.New(refused)
				}
				return c, nil
			}
			dialCtx, cancel := context.WithTimeout(ctx, upstreamTimeout)
			defer cancel()
			addr, ok := p.upstreamAddr(dialCtx, host)
			if !ok {
				return nil, errors.New("the forward's host has no public address")
			}
			return p.dialDirect(dialCtx, reg, reg.sourceFor(egress, addr), netip.AddrPortFrom(addr, 443))
		},
	}
}

// brokerTransport sends a forwarded request to its service and every other
// one to the host itself.
type brokerTransport struct{ direct, forward http.RoundTripper }

func (t brokerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if forwardOf(r.Context()) != nil {
		return t.forward.RoundTrip(r)
	}
	return t.direct.RoundTrip(r)
}
