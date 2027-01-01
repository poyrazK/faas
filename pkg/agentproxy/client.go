package agentproxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
)

// Client is vmmd's side of the registration API: it reaches the gateway's
// tunnel address over the node's wg-agent route, so the WireGuard peer
// vouches for the node (ADR-20261117185346 §4).
type Client struct {
	// BaseURL is the registration listener, http://<gateway tunnel address>:<port>.
	BaseURL string
	HTTP    *http.Client
	// EdgeAddrs are the platform's edges as a node-placed gateway dials
	// them; with them, each registration carries its VM's EdgeRoute. Empty
	// on a node whose gateway is elsewhere.
	EdgeAddrs []netip.Addr
}

// NewClient checks base is a plain-HTTP URL on an IPv4 address: the tunnel
// authenticates the node, and a name would need DNS the tunnel does not
// carry.
func NewClient(base string, hc *http.Client) (*Client, error) {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil {
		return nil, fmt.Errorf("agent proxy URL %q: %w", base, err)
	}
	addr, err := netip.ParseAddr(u.Hostname())
	if u.Scheme != "http" || err != nil || !addr.Is4() || u.Port() == "" || (u.Path != "" && u.Path != "/") {
		return nil, fmt.Errorf("agent proxy URL %q must be http://<IPv4 tunnel address>:<port>", base)
	}
	if hc == nil {
		hc = http.DefaultClient
	}
	return &Client{BaseURL: "http://" + u.Host, HTTP: hc}, nil
}

// ErrUpstreamIgnored is a gateway that registered a VM without the
// customer proxy it was given: one from before ADR-20261202083459, which
// would dial destinations from Gregale's addresses.
var ErrUpstreamIgnored = errors.New("agent proxy registered the VM without its egress proxy")

// ErrBrokerIgnored is a gateway that registered a VM without its
// credential broker: one from before ADR-20261208174206.
var ErrBrokerIgnored = errors.New("agent proxy registered the VM without its credential broker")

// ErrEgressIgnored is a gateway that registered a VM without its dedicated
// egress address (one from before ADR-20261220090000): the VM would leave
// from a shared address, so the boot fails closed.
var ErrEgressIgnored = errors.New("agent proxy registered the VM without its dedicated egress address")

// Register adds or renews addr's registration. With an upstream or a
// broker, the gateway must echo it, or the registration fails closed.
// openWeb is Registration.OpenWeb.
func (c *Client) Register(ctx context.Context, addr netip.Addr, accountID, sandboxID, upstream string, broker *BrokerSpec,
	egress netip.Addr, openWeb bool) error {
	// Unescaped, a value's encoding is at most twice its length
	// (registrationBodyMax).
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	req := RegistrationRequest{AccountID: accountID, SandboxID: sandboxID, Upstream: upstream, Broker: broker, Egress: egressString(egress), OpenWeb: openWeb}
	if len(c.EdgeAddrs) > 0 {
		req.Edge = &EdgeRoute{Source: EdgeSourceFor(addr), Addrs: c.EdgeAddrs}
	}
	if err := enc.Encode(req); err != nil {
		return fmt.Errorf("encode registration: %w", err)
	}
	body := buf.Bytes()
	resp, err := c.do(ctx, http.MethodPut, addr, body, http.StatusOK)
	if err != nil || (upstream == "" && broker == nil && !egress.IsValid()) {
		return err
	}
	var got RegistrationResponse
	err = json.Unmarshal(resp, &got)
	switch {
	case upstream != "" && (err != nil || got.Upstream == ""):
		err = ErrUpstreamIgnored
	case broker != nil && (err != nil || got.Brokered != broker.brokered() || got.Packages != (broker.Packages != nil)):
		err = ErrBrokerIgnored
	case egress.IsValid() && (err != nil || got.Egress != egress.String()):
		err = ErrEgressIgnored
	default:
		return nil
	}
	// Leave no registration that would send the VM out directly.
	_, _ = c.do(context.WithoutCancel(ctx), http.MethodDelete, addr, nil, http.StatusNoContent)
	return fmt.Errorf("agent proxy PUT %s: %w", addr, err)
}

// Unregister drops addr's registration.
func (c *Client) Unregister(ctx context.Context, addr netip.Addr) error {
	_, err := c.do(ctx, http.MethodDelete, addr, nil, http.StatusNoContent)
	return err
}

// do sends one request and answers the first 4 KiB of a wanted response.
func (c *Client) do(ctx context.Context, method string, addr netip.Addr, body []byte, want int) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+"/v1/registrations/"+addr.String(), bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("agent proxy %s %s: %w", method, addr, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("agent proxy %s %s: %w", method, addr, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != want {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		if resp.StatusCode == http.StatusServiceUnavailable {
			return nil, fmt.Errorf("agent proxy %s %s: %w", method, addr, ErrRestarting)
		}
		return nil, fmt.Errorf("agent proxy %s %s: %s: %s", method, addr, resp.Status, strings.TrimSpace(string(msg)))
	}
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	return out, nil
}

// egressString is egress for the request body; invalid is none.
func egressString(egress netip.Addr) string {
	if !egress.IsValid() {
		return ""
	}
	return egress.String()
}

// trafficBodyMax bounds a traffic batch: a few minutes of groups and every
// refusal a session keeps, at under 512 bytes each.
const trafficBodyMax = 4 << 20

// ErrNoTraffic is a gateway that has no traffic for the address: it does not
// know the registration, or is from before the traffic log.
var ErrNoTraffic = errors.New("agent proxy has no traffic for the VM")

// Traffic collects addr's traffic since the batch ack names;
// TrafficAckAll is the first request, which starts the count.
func (c *Client) Traffic(ctx context.Context, addr netip.Addr, ack int64) (TrafficBatch, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/v1/traffic/%s?ack=%d", c.BaseURL, addr, ack), nil)
	if err != nil {
		return TrafficBatch{}, fmt.Errorf("agent proxy traffic %s: %w", addr, err)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return TrafficBatch{}, fmt.Errorf("agent proxy traffic %s: %w", addr, err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return TrafficBatch{}, ErrNoTraffic
	default:
		return TrafficBatch{}, fmt.Errorf("agent proxy traffic %s: %s", addr, resp.Status)
	}
	var b TrafficBatch
	if err := json.NewDecoder(io.LimitReader(resp.Body, trafficBodyMax)).Decode(&b); err != nil {
		return TrafficBatch{}, fmt.Errorf("agent proxy traffic %s: %w", addr, err)
	}
	return b, nil
}
