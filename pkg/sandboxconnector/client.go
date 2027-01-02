package sandboxconnector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/net/http2"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/devbridge"
	"github.com/onebox-faas/faas/pkg/sandboxprivate"
)

// connectTimeout bounds a connector's dial of its service.
const connectTimeout = 10 * time.Second

// Services maps a service's name to its host:port in the customer's network.
type Services map[string]string

// ParseServices reads NAME=HOST:PORT values.
func ParseServices(values []string) (Services, error) {
	if len(values) == 0 {
		return nil, errors.New("name at least one service, such as orders-db=10.0.3.7:5432")
	}
	if len(values) > api.SandboxConnectorServicesMax {
		return nil, fmt.Errorf("a connector serves at most %d services", api.SandboxConnectorServicesMax)
	}
	out := Services{}
	for _, v := range values {
		name, address, ok := strings.Cut(v, "=")
		host, port, err := net.SplitHostPort(address)
		if !ok || err != nil || host == "" {
			return nil, fmt.Errorf("%q is not NAME=HOST:PORT", v)
		}
		if n, err := net.LookupPort("tcp", port); err != nil || n < 1 {
			return nil, fmt.Errorf("%q has no valid port", v)
		}
		if !api.ValidSandboxPrivateName(name) {
			return nil, fmt.Errorf("service name %q is not 1 to 63 lowercase letters, digits and inner hyphens", name)
		}
		if _, twice := out[name]; twice {
			return nil, fmt.Errorf("the service %s is named twice", name)
		}
		out[name] = address
	}
	return out, nil
}

func (s Services) names() []string {
	out := make([]string, 0, len(s))
	for n := range s {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// Event is one connection a connector was asked for.
type Event struct {
	Service, Address string
	// SandboxID is the session that asked, or AgentRunID the agent run.
	SandboxID, AgentRunID string
	// Err is why the connection was not made. Nil after a connection ended.
	Err      error
	Duration time.Duration
}

// Runner is a connector: it runs in the customer's network.
type Runner struct {
	// API is the Gregale API's base URL.
	API      *url.URL
	Token    string
	Services Services
	// State is told when the tunnel opens and when it is lost, with the reason.
	State func(connected bool, err error)
	// Event is told of every connection, from many goroutines.
	Event func(Event)
}

// Run keeps the tunnel open until ctx ends or the token is refused.
func (c *Runner) Run(ctx context.Context) error {
	var last error
	return translate(devbridge.RunReconnecting(ctx,
		func(ctx context.Context) (net.Conn, error) {
			conn, err := c.dial(ctx)
			last = err
			if errors.Is(err, ErrUnauthorized) {
				return nil, devbridge.ErrUnauthorized
			}
			return conn, err
		},
		func(ctx context.Context, conn net.Conn) error {
			last = c.serve(ctx, conn)
			return last
		},
		func(connected bool) {
			if c.State == nil {
				return
			}
			if connected {
				last = nil
			}
			c.State(connected, last)
		}))
}

func translate(err error) error {
	if errors.Is(err, devbridge.ErrUnauthorized) {
		return ErrUnauthorized
	}
	return err
}

func (c *Runner) dial(ctx context.Context) (net.Conn, error) {
	h := http.Header{TokenHeader: {c.Token}, ServicesHeader: {strings.Join(c.Services.names(), ",")}}
	return dialWebSocket(ctx, c.API, ConnectPath, tunnelProtocol, h, http.ProxyFromEnvironment)
}

// serve answers the tunnel's streams until it ends.
//
//nolint:staticcheck // x/net/http2 serves one hijacked connection, as pkg/devbridge does
func (c *Runner) serve(ctx context.Context, conn net.Conn) error {
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	(&http2.Server{MaxConcurrentStreams: api.SandboxConnectorConnsPerConnector, MaxUploadBufferPerStream: streamBuffer,
		ReadIdleTimeout: 30 * time.Second, PingTimeout: 15 * time.Second}).
		ServeConn(conn, &http2.ServeConnOpts{Context: ctx, Handler: http.HandlerFunc(c.serveStream)})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return ErrDisconnected
}

// serveStream connects one stream to its service. The name must be one of this
// connector's own list: nothing Gregale sends can name another address.
func (c *Runner) serveStream(w http.ResponseWriter, r *http.Request) {
	e := Event{Service: r.Header.Get(serviceHeader), SandboxID: r.Header.Get(sandboxHeader), AgentRunID: r.Header.Get(agentRunHeader)}
	started := time.Now()
	defer func() {
		if e.Duration = time.Since(started); c.Event != nil {
			c.Event(e)
		}
	}()
	address, ok := c.Services[e.Service]
	if !ok {
		e.Err = errors.New("not a service of this connector")
		w.WriteHeader(http.StatusForbidden)
		return
	}
	e.Address = address
	conn, err := (&net.Dialer{Timeout: connectTimeout, KeepAlive: 30 * time.Second}).DialContext(r.Context(), "tcp", address)
	if err != nil {
		e.Err = err
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer func() { _ = conn.Close() }()
	flush := http.NewResponseController(w)
	w.WriteHeader(http.StatusOK)
	if err := flush.Flush(); err != nil {
		return
	}
	// The handler returns once the service has sent its last byte, or the
	// session has gone; r.Body then ends the other copy.
	var wg sync.WaitGroup
	wg.Go(func() { _, _ = io.Copy(conn, r.Body); _ = conn.Close() })
	_, _ = io.Copy(flushWriter{w, flush}, conn)
	_ = conn.Close()
	_ = r.Body.Close()
	wg.Wait()
}

type flushWriter struct {
	io.Writer
	flush *http.ResponseController
}

func (w flushWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	if err == nil {
		err = w.flush.Flush()
	}
	return n, err
}

// Connect redeems a ticket at the API and carries conn over the connection.
// It returns once either side ends.
func Connect(ctx context.Context, base *url.URL, ticket string, conn net.Conn) error {
	far, err := dialWebSocket(ctx, base, DialPath, dialProtocol, http.Header{TicketHeader: {ticket}}, nil)
	if err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = far.Close() })
	defer stop()
	sandboxprivate.Splice(conn, far)
	return nil
}

func dialWebSocket(ctx context.Context, base *url.URL, path, protocol string, h http.Header, proxy func(*http.Request) (*url.URL, error)) (net.Conn, error) {
	target := *base
	target.Path = strings.TrimRight(base.Path, "/") + path
	target.Scheme = map[string]string{"https": "wss", "http": "ws"}[base.Scheme]
	dialer := websocket.Dialer{Proxy: proxy, HandshakeTimeout: openTimeout + 5*time.Second, Subprotocols: []string{protocol}}
	socket, resp, err := dialer.DialContext(ctx, target.String(), h) //nolint:bodyclose // refusal closes it; an upgraded connection has none
	if err != nil {
		return nil, refusal(resp, err)
	}
	if socket.Subprotocol() != protocol {
		_ = socket.Close()
		return nil, errors.New("sandbox connector: the server does not speak this protocol; update the CLI")
	}
	return devbridge.NewWebSocketConn(socket), nil
}

// refusal is the reason of a refused upgrade.
func refusal(resp *http.Response, err error) error {
	if resp == nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	var p api.Problem
	if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&p) != nil || p.Code != api.CodeSandboxConnectorRefused {
		return fmt.Errorf("sandbox connector: the server answered %s: %w", resp.Status, err)
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return fmt.Errorf("%w: %s", ErrUnauthorized, p.Detail)
	case http.StatusTooManyRequests:
		return ErrBusy
	case http.StatusNotFound:
		return fmt.Errorf("%w: %s", ErrNotConnected, p.Detail)
	case http.StatusBadGateway:
		return fmt.Errorf("%w: %s", ErrUnreachable, p.Detail)
	}
	return fmt.Errorf("sandbox connector: %s", p.Detail)
}

// StatusClient asks the relay which connectors are connected.
type StatusClient struct {
	// Relay is bridged's loopback URL.
	Relay string
	HTTP  *http.Client
}

// Status returns an account's connected connectors by id.
func (c StatusClient) Status(ctx context.Context, accountID string) (map[string]Status, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.Relay, "/")+statusPath+url.PathEscape(accountID), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("sandbox connector status: %s", resp.Status)
	}
	var out map[string]Status
	return out, json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&out)
}
