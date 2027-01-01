package sandboxconnector

import (
	"context"
	"io"
	"net"
	"net/http"
	"slices"
	"sync"
	"time"

	"golang.org/x/net/http2"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	// streamBuffer and tunnelBuffer bound what the relay holds of one
	// connection and of one tunnel for a reader slower than its sender.
	streamBuffer = 256 << 10
	tunnelBuffer = 4 << 20
	// openTimeout bounds a connector's dial of its service. It is longer than
	// the connector's own timeout, whose answer names the failure.
	openTimeout = connectTimeout + 5*time.Second
)

// Relay holds the open tunnels of this process.
type Relay struct {
	mu      sync.Mutex
	tunnels map[string][]*tunnel // by connector id
	next    int
	// open counts connections in all, of an account and of a connector.
	open                     int
	byAccount, byConnector   map[string]int
	streamsMax, accountMax   int
	connectorMax, replicaMax int
}

// NewRelay returns an empty relay with the limits of pkg/api/limits.go.
func NewRelay() *Relay {
	return &Relay{tunnels: map[string][]*tunnel{}, byAccount: map[string]int{}, byConnector: map[string]int{},
		streamsMax: api.SandboxConnectorConnsPerRelay, accountMax: api.SandboxConnectorConnsPerAccount,
		connectorMax: api.SandboxConnectorConnsPerConnector, replicaMax: api.SandboxConnectorReplicasMax}
}

// tunnel is one connected connector process.
type tunnel struct {
	accountID string
	services  []string
	since     time.Time
	transport *http2.ClientConn //nolint:staticcheck // x/net/http2 serves one hijacked connection, as pkg/devbridge does
	done      chan struct{}
	close     func()
}

// Status is a connector's open tunnels.
type Status struct {
	Connections int       `json:"connections"`
	Services    []string  `json:"services"`
	Since       time.Time `json:"since"`
}

// attach serves a connector's tunnel until it ends or ctx does.
//
//nolint:staticcheck // x/net/http2 serves one hijacked connection, as pkg/devbridge does
func (r *Relay) attach(ctx context.Context, connectorID, accountID string, services []string, socket net.Conn) error {
	h1 := &http.Transport{HTTP2: &http.HTTP2Config{MaxReceiveBufferPerStream: streamBuffer, MaxReceiveBufferPerConnection: tunnelBuffer}}
	h2, err := http2.ConfigureTransports(h1)
	if err != nil {
		_ = socket.Close()
		return err
	}
	h2.ReadIdleTimeout, h2.PingTimeout = 20*time.Second, 10*time.Second
	transport, err := h2.NewClientConn(socket)
	if err != nil {
		_ = socket.Close()
		return err
	}
	done := make(chan struct{})
	t := &tunnel{accountID: accountID, services: services, since: time.Now().UTC(), transport: transport, done: done,
		close: sync.OnceFunc(func() { close(done); _ = transport.Close(); _ = socket.Close() })}
	defer t.close()
	if !r.add(connectorID, t) {
		return ErrBusy
	}
	defer r.remove(connectorID, t)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if transport.State().Closed {
				return ErrDisconnected
			}
		}
	}
}

// full reports whether the connector has its most tunnels.
func (r *Relay) full(connectorID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.tunnels[connectorID]) >= r.replicaMax
}

func (r *Relay) add(connectorID string, t *tunnel) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.tunnels[connectorID]) >= r.replicaMax {
		return false
	}
	r.tunnels[connectorID] = append(r.tunnels[connectorID], t)
	return true
}

func (r *Relay) remove(connectorID string, t *tunnel) {
	r.mu.Lock()
	defer r.mu.Unlock()
	left := slices.DeleteFunc(slices.Clone(r.tunnels[connectorID]), func(o *tunnel) bool { return o == t })
	if len(left) == 0 {
		delete(r.tunnels, connectorID)
		return
	}
	r.tunnels[connectorID] = left
}

// status lists an account's connectors that have a tunnel.
func (r *Relay) status(accountID string) map[string]Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]Status{}
	for id, tunnels := range r.tunnels {
		for _, t := range tunnels {
			if t.accountID != accountID {
				continue
			}
			s := out[id]
			if s.Connections == 0 || t.since.Before(s.Since) {
				s.Since = t.since
			}
			s.Connections++
			s.Services = append(s.Services, t.services...)
			slices.Sort(s.Services)
			s.Services = slices.Compact(s.Services)
			out[id] = s
		}
	}
	return out
}

// pick takes a connection slot and returns the tunnels that serve service, one
// after the other as the first to try.
func (r *Relay) pick(d Dial) ([]*tunnel, func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var serving []*tunnel
	for _, t := range r.tunnels[d.ConnectorID] {
		if t.accountID == d.AccountID && !t.transport.State().Closed && slices.Contains(t.services, d.Service) {
			serving = append(serving, t)
		}
	}
	if len(serving) == 0 {
		return nil, nil, ErrNotConnected
	}
	if r.open >= r.streamsMax || r.byAccount[d.AccountID] >= r.accountMax || r.byConnector[d.ConnectorID] >= r.connectorMax {
		return nil, nil, ErrBusy
	}
	r.open++
	r.byAccount[d.AccountID]++
	r.byConnector[d.ConnectorID]++
	r.next++
	first := r.next % len(serving)
	return append(slices.Clone(serving[first:]), serving[:first]...), sync.OnceFunc(func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.open--
		decrement(r.byAccount, d.AccountID)
		decrement(r.byConnector, d.ConnectorID)
	}), nil
}

func decrement(m map[string]int, key string) {
	if m[key]--; m[key] <= 0 {
		delete(m, key)
	}
}

// dial opens a connection to the service. A connector that cannot reach it
// answers before any byte of the session is sent, so the next one is tried.
func (r *Relay) dial(ctx context.Context, d Dial) (*stream, error) {
	tunnels, release, err := r.pick(d)
	if err != nil {
		return nil, err
	}
	for _, t := range tunnels {
		var s *stream
		if s, err = t.dial(ctx, d); err == nil {
			s.release = release
			return s, nil
		}
	}
	release()
	return nil, err
}

// dial opens a stream and waits for the connector to say it reached the
// service.
func (t *tunnel) dial(ctx context.Context, d Dial) (*stream, error) {
	ctx, cancel := context.WithCancel(ctx)
	timer := time.AfterFunc(openTimeout, cancel)
	pr, pw := io.Pipe()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://connector.invalid/", pr)
	if err != nil {
		cancel()
		return nil, err
	}
	req.Header.Set(serviceHeader, d.Service)
	if d.AgentRunID != "" {
		req.Header.Set(agentRunHeader, d.AgentRunID)
	} else {
		req.Header.Set(sandboxHeader, d.SandboxID)
	}
	resp, err := t.transport.RoundTrip(req)
	if !timer.Stop() && err == nil {
		err = context.DeadlineExceeded
		_ = resp.Body.Close()
	}
	if err == nil && resp.StatusCode != http.StatusOK {
		err = ErrNotConnected
		_ = resp.Body.Close()
	}
	if err != nil {
		cancel()
		_ = pw.Close()
		return nil, err
	}
	return &stream{in: resp.Body, out: pw, tunnel: t.done, cancel: cancel}, nil
}

// stream is an open connection to a service.
type stream struct {
	in      io.ReadCloser
	out     *io.PipeWriter
	tunnel  <-chan struct{}
	cancel  context.CancelFunc
	release func()
}

// splice carries conn over the stream until either side or the tunnel ends.
func (s *stream) splice(conn net.Conn) {
	defer s.release()
	closeBoth := sync.OnceFunc(func() {
		s.cancel()
		_ = s.out.Close()
		_ = s.in.Close()
		_ = conn.Close()
	})
	defer closeBoth()
	ended := make(chan struct{})
	defer close(ended)
	go func() {
		select {
		case <-s.tunnel:
			closeBoth()
		case <-ended:
		}
	}()
	var wg sync.WaitGroup
	wg.Go(func() { _, _ = io.Copy(s.out, conn); closeBoth() })
	wg.Go(func() { _, _ = io.Copy(conn, s.in); closeBoth() })
	wg.Wait()
}
