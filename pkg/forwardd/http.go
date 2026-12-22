package forwardd

import (
	"context"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/bridgecompletion"
	"github.com/onebox-faas/faas/pkg/forwardstream"
	"github.com/onebox-faas/faas/pkg/instancebridge"
)

// kindHTTP labels forwardd's HTTP streams; HTTP is not a bridge session kind.
const kindHTTP = "http"

// httpClientIdle is how long an unused bridge client is kept. A bridge's
// socket path names its generation, so a replaced bridge's client is simply
// never used again.
const httpClientIdle = 10 * time.Minute

// httpClients holds one HTTP/2 client per bridge socket and uid, so the
// requests to one bridge share its connections, as vmmd's do.
type httpClients struct {
	mu sync.Mutex
	m  map[httpClientKey]*httpClient
}

type httpClientKey struct {
	socket string
	uid    int
}

type httpClient struct {
	client   *http.Client
	closer   interface{ CloseIdleConnections() }
	lastUsed time.Time
}

func (c *httpClients) get(key httpClientKey, verify func(net.Conn) error) *http.Client {
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[httpClientKey]*httpClient{}
	}
	for k, e := range c.m {
		if k != key && now.Sub(e.lastUsed) > httpClientIdle {
			e.closer.CloseIdleConnections()
			delete(c.m, k)
		}
	}
	e, ok := c.m[key]
	if !ok {
		transport := forwardstream.BridgeH2CTransport(key.socket, verify)
		e = &httpClient{client: forwardstream.GuestHTTPClient(transport), closer: transport}
		c.m[key] = e
	}
	e.lastUsed = now
	return e.client
}

// drop forgets a client whose bridge failed a request.
func (c *httpClients) drop(key httpClientKey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.m[key]; ok {
		e.closer.CloseIdleConnections()
		delete(c.m, key)
	}
}

// ForwardHTTPStream carries one HTTP request to the guest through the
// instance's bridge. vmmd's per-request duties move into the bridge, which
// reports them to vmmd (instancebridge events.go): the request marked with
// instancebridge.ReportHeader is capped, traced and counted there, its
// invoke hooks and guest-connection failures reach vmmd as events, and a
// stuck exchange fences the bridge.
func (s *Server) ForwardHTTPStream(stream forwardstream.HTTPStream) error {
	frame, err := stream.Recv()
	if err != nil {
		return status.Errorf(codes.InvalidArgument, "expected init frame: %v", err)
	}
	init := frame.GetInit()
	if init == nil || init.GetInstance() == "" || init.GetWakeId() == "" {
		return status.Error(codes.InvalidArgument, "first frame must include instance and wake_id")
	}
	if len(init.GetEdgeSecretHeaders()) > 0 {
		return status.Error(codes.FailedPrecondition, "sealed edge secret headers are opened by vmmd; forward this request through vmmd")
	}
	maxBody := int64(forwardstream.HTTPMaxBodyBytes)
	if !init.GetStream() {
		maxBody = forwardstream.HTTPUnstreamedMaxBodyBytes
	}
	ctx := stream.Context()
	start := time.Now()
	entry, err := s.resolve(ctx, init.GetInstance(), init.GetWakeId())
	if err != nil {
		return err
	}
	key := httpClientKey{socket: entry.Socket, uid: entry.BridgeUID}
	// The request cannot reach the bridge before RouteHeader: the gateway
	// holds the body until then. So check that the bridge still listens
	// first; a bridge vmmd closed or reaped is refused while the gateway can
	// still fall back to vmmd, which restarts it.
	if err := s.probeBridge(ctx, entry); err != nil {
		s.httpClients.drop(key)
		s.metrics.connectFails.WithLabelValues(reasonRefused).Inc()
		return status.Errorf(codes.Unavailable, "bridge not listening: %v", err)
	}
	// The bridge is reachable: the exchange is forwardd's from here, and the
	// gateway may start the body (RouteHeader).
	if err := accept(stream); err != nil {
		return err
	}
	port := init.GetPort()
	if port == 0 {
		port = entry.HTTPPort
	}
	client := s.httpClients.get(key, s.verifyPeer(entry.BridgeUID))
	gauge := s.metrics.streams.WithLabelValues(kindHTTP)
	gauge.Inc()
	defer gauge.Dec()

	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	bodyPr, bodyPw := io.Pipe()
	defer func() { _ = bodyPr.Close() }()
	req, exchange, err := bridgeHTTPRequest(reqCtx, init, bodyPr, port, forwardstream.BridgeProtocolWith(entry.ProtocolOverride, init))
	if err != nil {
		return status.Errorf(codes.Internal, "build bridge request: %v", err)
	}
	bodyErr := forwardstream.HTTPBodyLoop(stream, bodyPw, maxBody)
	resp, err := client.Do(req)
	if err != nil {
		if reqCtx.Err() != nil {
			return status.FromContextError(reqCtx.Err()).Err()
		}
		s.httpClients.drop(key)
		s.metrics.connectFails.WithLabelValues(reasonRefused).Inc()
		s.log.Warn("forwardd: bridge HTTP request failed", "instance", init.GetInstance(), "err", err)
		return status.Errorf(codes.Unavailable, "bridge request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if err := s.bridgeRefusal(resp, exchange); err != nil {
		return err
	}
	s.metrics.connectSeconds.Observe(time.Since(start).Seconds())
	// No completion wait: the bridge reports an exchange still running
	// api.TrafficBridgeCompletionTimeout after its client left, and vmmd
	// fences the bridge (instancebridge.EventStuck).
	requestErr, responseErr := forwardstream.RelayHTTPResponse(stream, resp, bodyErr)
	if requestErr != nil {
		if _, ok := status.FromError(requestErr); ok {
			return requestErr
		}
		return status.Errorf(codes.InvalidArgument, "body stream: %v", requestErr)
	}
	return responseErr
}

// bridgeHTTPRequest builds the request to the bridge: the client's request
// with the bridge's private headers, of which a client's own are dropped.
func bridgeHTTPRequest(ctx context.Context, init *vmmdpb.ForwardHTTPRequestInit, body io.Reader, port uint32, protocol string) (*http.Request, string, error) {
	req, err := forwardstream.NewForwardHTTPRequest(ctx, init, body)
	if err != nil {
		return nil, "", err
	}
	for _, h := range init.GetHeaders() {
		name := h.GetName()
		if strings.EqualFold(name, "Transfer-Encoding") || strings.HasPrefix(strings.ToLower(name), "x-faas-bridge-") {
			continue
		}
		req.Header.Add(name, h.GetValue())
		if strings.EqualFold(name, "Host") && req.Header.Get(forwardstream.BridgeHostHeader) == "" {
			if host := forwardstream.SanitizeHeaderValue(h.GetValue()); host != "" {
				req.Header.Set(forwardstream.BridgeHostHeader, host)
				req.Host = host
			}
		}
	}
	exchange := uuid.NewString()
	req.Header.Set(forwardstream.BridgePersistentHeader, "1")
	req.Header.Set(forwardstream.BridgeProtocolHeader, protocol)
	req.Header.Set(forwardstream.BridgePortHeader, strconv.FormatUint(uint64(port), 10))
	req.Header.Set(bridgecompletion.ExchangeHeader, exchange)
	// Retained marks every response the guest's handler saw, which tells a
	// guest's own X-Faas-Bridge-* headers from the bridge's refusals.
	req.Header.Set(bridgecompletion.RetainRequestHeader, bridgecompletion.RetainRequestValue)
	req.Header.Set(instancebridge.ReportHeader, "1")
	return req, exchange, nil
}

// bridgeRefusal maps a response the bridge answered without the guest:
// past its HTTP cap or its open-exchange limit (429 concurrency_throttled,
// as vmmd's admission), a frozen gate (instance_frozen, which the gateway
// answers with a wake) or a closing one (Unavailable). A quiet gate's 503
// for a resume that took too long goes to the client as it is.
func (s *Server) bridgeRefusal(resp *http.Response, exchange string) error {
	if slices.Contains(resp.Header.Values(bridgecompletion.RefusedHeader), exchange) {
		s.metrics.connectFails.WithLabelValues(reasonBusy).Inc()
		return forwardstream.InstanceBusy(api.TrafficBridgeCompletionMaxEntries, api.TrafficBridgeCompletionMaxEntries+1)
	}
	if slices.Contains(resp.Header.Values(bridgecompletion.RetainedHeader), exchange) {
		return nil // the guest's handler answered
	}
	if busy := resp.Header.Get(instancebridge.BusyHeader); busy != "" && resp.StatusCode == http.StatusTooManyRequests {
		s.metrics.connectFails.WithLabelValues(reasonBusy).Inc()
		limit, observed := parseBusy(busy)
		return forwardstream.InstanceBusy(limit, observed)
	}
	if resp.StatusCode != http.StatusServiceUnavailable {
		return nil
	}
	switch resp.Header.Get(forwardstream.BridgeGateHeader) {
	case instancebridge.GateFrozen:
		s.metrics.connectFails.WithLabelValues(reasonFrozen).Inc()
		return forwardstream.FrozenStatus()
	case instancebridge.GateClosing:
		s.metrics.connectFails.WithLabelValues(reasonClosing).Inc()
		return status.Error(codes.Unavailable, "instance bridge is closing")
	}
	return nil
}

// parseBusy reads instancebridge.BusyHeader, "<limit> <observed>".
func parseBusy(v string) (limit, observed int) {
	l, o, _ := strings.Cut(v, " ")
	limit, _ = strconv.Atoi(l)
	observed, _ = strconv.Atoi(o)
	return limit, observed
}
