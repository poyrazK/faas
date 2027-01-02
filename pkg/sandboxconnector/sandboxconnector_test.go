// adr: 20261226073706 — a session's connection reaches a service only through
// a ticket, a connected connector of the same account and the connector's own
// list.
package sandboxconnector

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	accountID   = "11111111-1111-1111-1111-111111111111"
	connectorID = "22222222-2222-2222-2222-222222222222"
	sandboxID   = "33333333-3333-3333-3333-333333333333"
)

// fakeStore holds one connector and any tickets.
type fakeStore struct {
	mu      sync.Mutex
	token   string
	tickets map[string]Dial
}

func (f *fakeStore) ConnectorByToken(_ context.Context, digest []byte) (Connector, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.token == "" || string(Hash(f.token)) != string(digest) {
		return Connector{}, ErrUnauthorized
	}
	return Connector{ID: connectorID, AccountID: accountID}, nil
}

func (f *fakeStore) DialByTicket(_ context.Context, digest []byte) (Dial, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, ok := f.tickets[string(digest)]
	if !ok {
		return Dial{}, ErrUnauthorized
	}
	return d, nil
}

func (f *fakeStore) ticket(t *testing.T, service, account string) string {
	t.Helper()
	ticket, err := NewTicket()
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tickets[string(Hash(ticket))] = Dial{ConnectorID: connectorID, AccountID: account, SandboxID: sandboxID, Service: service, ExpiresAt: time.Now().Add(time.Minute)}
	return ticket
}

type rig struct {
	store  *fakeStore
	relay  *Relay
	base   *url.URL // what gateways and connectors dial: a proxy, as apid is
	status StatusClient
}

func newRig(t *testing.T) *rig {
	t.Helper()
	token, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{store: &fakeStore{token: token, tickets: map[string]Dial{}}, relay: NewRelay()}
	bridged := httptest.NewServer(NewServer(r.relay, r.store, slog.New(slog.DiscardHandler)))
	t.Cleanup(bridged.Close)
	target, _ := url.Parse(bridged.URL)
	apid := httptest.NewServer(&httputil.ReverseProxy{Rewrite: func(p *httputil.ProxyRequest) { p.SetURL(target) }})
	t.Cleanup(apid.Close)
	r.base, _ = url.Parse(apid.URL)
	r.status = StatusClient{Relay: bridged.URL, HTTP: http.DefaultClient}
	return r
}

// run starts a connector and waits until the relay has it.
func (r *rig) run(t *testing.T, services Services) (events chan Event) {
	t.Helper()
	events = make(chan Event, 16)
	up := make(chan struct{}, 16)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = (&Runner{API: r.base, Token: r.store.token, Services: services,
			State: func(on bool, _ error) {
				if on {
					up <- struct{}{}
				}
			},
			Event: func(e Event) { events <- e }}).Run(ctx)
	}()
	t.Cleanup(func() { cancel(); <-done })
	before := r.processes()
	<-up
	for deadline := time.Now().Add(5 * time.Second); r.processes() == before; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the relay does not hold the tunnel")
		}
	}
	return events
}

func (r *rig) processes() int { return r.relay.status(accountID)[connectorID].Connections }

// connect dials service as a session's gateway would and returns the
// session's end.
func (r *rig) connect(t *testing.T, ticket string) (net.Conn, chan error) {
	t.Helper()
	guest, gateway := net.Pipe()
	t.Cleanup(func() { _ = guest.Close() })
	result := make(chan error, 1)
	go func() {
		err := Connect(t.Context(), r.base, ticket, gateway)
		_ = gateway.Close()
		result <- err
	}()
	return guest, result
}

// service is a TCP server in the customer's network.
func service(t *testing.T, serve func(net.Conn)) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer func() { _ = c.Close() }(); serve(c) }()
		}
	}()
	return ln.Addr().String()
}

func echo(c net.Conn) { _, _ = io.Copy(c, c) }

func TestSessionReachesAListedService(t *testing.T) {
	r := newRig(t)
	events := r.run(t, Services{"echo": service(t, echo)})
	guest, result := r.connect(t, r.store.ticket(t, "echo", accountID))
	// Larger than every buffer on the way, so flow control has to work.
	want := strings.Repeat("gregale!", 1<<20)
	go func() { _, _ = io.WriteString(guest, want) }()
	got := make([]byte, len(want))
	if _, err := io.ReadFull(guest, got); err != nil || string(got) != want {
		t.Fatalf("echo of %d bytes: %v", len(want), err)
	}
	_ = guest.Close()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if e := <-events; e.Err != nil || e.Service != "echo" || e.SandboxID != sandboxID {
		t.Fatalf("event = %+v", e)
	}
	r.idle(t)
}

// adr: 20261230130000 §3 — the connector's log names the run that called.
func TestAgentRunReachesAListedService(t *testing.T) {
	r := newRig(t)
	events := r.run(t, Services{"echo": service(t, echo)})
	ticket := r.store.ticket(t, "echo", accountID)
	r.store.mu.Lock()
	d := r.store.tickets[string(Hash(ticket))]
	d.SandboxID, d.AgentRunID = "", sandboxID
	r.store.tickets[string(Hash(ticket))] = d
	r.store.mu.Unlock()
	guest, result := r.connect(t, ticket)
	if _, err := io.WriteString(guest, "ping"); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(guest, make([]byte, 4)); err != nil {
		t.Fatal(err)
	}
	_ = guest.Close()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if e := <-events; e.Err != nil || e.AgentRunID != sandboxID || e.SandboxID != "" {
		t.Fatalf("event = %+v", e)
	}
}

// idle waits until the relay counts no connection.
func (r *rig) idle(t *testing.T) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		r.relay.mu.Lock()
		open := r.relay.open + len(r.relay.byAccount) + len(r.relay.byConnector)
		r.relay.mu.Unlock()
		if open == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d connections still counted", open)
		}
	}
}

func TestServicesLastBytesArrive(t *testing.T) {
	r := newRig(t)
	want := strings.Repeat("x", 3<<20)
	r.run(t, Services{"file": service(t, func(c net.Conn) { _, _ = io.WriteString(c, want) })})
	guest, _ := r.connect(t, r.store.ticket(t, "file", accountID))
	got, _ := io.ReadAll(guest)
	if len(got) != len(want) {
		t.Fatalf("got %d of %d bytes", len(got), len(want))
	}
}

func TestDialRefusals(t *testing.T) {
	r := newRig(t)
	ticket := r.store.ticket(t, "echo", accountID)
	if _, result := r.connect(t, ticket); !errors.Is(<-result, ErrNotConnected) {
		t.Error("a dial without a connector was not refused as such")
	}
	if _, result := r.connect(t, ticket); !errors.Is(<-result, ErrUnauthorized) {
		t.Error("a ticket worked twice")
	}
	unknown, _ := NewTicket()
	if _, result := r.connect(t, unknown); !errors.Is(<-result, ErrUnauthorized) {
		t.Error("an unknown ticket worked")
	}
	closed := service(t, echo)
	r.run(t, Services{"echo": service(t, echo), "down": "127.0.0.1:1", "other": closed})
	for name, tc := range map[string]struct {
		service, account string
		want             error
	}{
		"unlisted service":   {"billing", accountID, ErrNotConnected},
		"another account":    {"echo", "44444444-4444-4444-4444-444444444444", ErrNotConnected},
		"unreachable server": {"down", accountID, ErrUnreachable},
	} {
		if _, result := r.connect(t, r.store.ticket(t, tc.service, tc.account)); !errors.Is(<-result, tc.want) {
			t.Errorf("%s was not refused", name)
		}
	}
	r.idle(t)
}

// The connector is the customer's last line: a relay that asks for a name it
// does not list gets nothing.
func TestConnectorRefusesAnUnlistedNameItself(t *testing.T) {
	r := newRig(t)
	events := r.run(t, Services{"echo": service(t, echo)})
	r.relay.mu.Lock()
	tun := r.relay.tunnels[connectorID][0]
	r.relay.mu.Unlock()
	if _, err := tun.dial(t.Context(), Dial{Service: "127.0.0.1:22", SandboxID: sandboxID}); err == nil {
		t.Fatal("the connector dialled a name it does not list")
	}
	if e := <-events; e.Err == nil || e.Address != "" {
		t.Fatalf("event = %+v", e)
	}
}

func TestSecondProcessAnswersWhenTheFirstCannot(t *testing.T) {
	r := newRig(t)
	r.run(t, Services{"echo": "127.0.0.1:1"})
	r.run(t, Services{"echo": service(t, echo)})
	for range 4 { // whichever goes first
		guest, _ := r.connect(t, r.store.ticket(t, "echo", accountID))
		if _, err := io.WriteString(guest, "hi"); err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(guest, make([]byte, 2)); err != nil {
			t.Fatal(err)
		}
		_ = guest.Close()
	}
	got, err := r.status.Status(t.Context(), accountID)
	if err != nil || got[connectorID].Connections != 2 || !slices.Equal(got[connectorID].Services, []string{"echo"}) {
		t.Fatalf("status = %+v, %v", got, err)
	}
	if other, err := r.status.Status(t.Context(), sandboxID); err != nil || len(other) != 0 {
		t.Fatalf("another account sees %+v, %v", other, err)
	}
}

func TestLimits(t *testing.T) {
	r := newRig(t)
	r.relay.connectorMax, r.relay.replicaMax = 1, 1
	r.run(t, Services{"echo": service(t, echo)})
	guest, _ := r.connect(t, r.store.ticket(t, "echo", accountID))
	_, _ = io.WriteString(guest, "x")
	_, _ = io.ReadFull(guest, make([]byte, 1))
	if _, result := r.connect(t, r.store.ticket(t, "echo", accountID)); !errors.Is(<-result, ErrBusy) {
		t.Error("a connection past the limit was not refused")
	}
	_, err := (&Runner{API: r.base, Token: r.store.token, Services: Services{"echo": "h:1"}}).dial(t.Context())
	if err == nil || !strings.Contains(err.Error(), "as many places") {
		t.Errorf("a process past the limit: %v", err)
	}
}

func TestARefusedTokenEndsTheConnector(t *testing.T) {
	r := newRig(t)
	other, _ := NewToken()
	err := (&Runner{API: r.base, Token: other, Services: Services{"echo": "h:1"}}).Run(t.Context())
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("got %v", err)
	}
}

func TestTunnelsEndClosesItsConnections(t *testing.T) {
	r := newRig(t)
	r.run(t, Services{"echo": service(t, echo)})
	guest, result := r.connect(t, r.store.ticket(t, "echo", accountID))
	_, _ = io.WriteString(guest, "x")
	_, _ = io.ReadFull(guest, make([]byte, 1))
	r.relay.mu.Lock()
	tun := r.relay.tunnels[connectorID][0]
	r.relay.mu.Unlock()
	tun.close()
	select {
	case <-result:
	case <-time.After(5 * time.Second):
		t.Fatal("the connection outlived its tunnel")
	}
	r.idle(t)
}

func TestParseServices(t *testing.T) {
	got, err := ParseServices([]string{"orders-db=10.0.3.7:5432", "v6=[fd00::1]:80"})
	if err != nil || got["orders-db"] != "10.0.3.7:5432" || got["v6"] != "[fd00::1]:80" {
		t.Fatalf("got %v, %v", got, err)
	}
	for _, bad := range [][]string{nil, {"db"}, {"db=host"}, {"db=:80"}, {"db=h:0"}, {"DB=h:80"}, {"a.b=h:80"}, {"a=h:1", "a=h:2"},
		slices.Repeat([]string{"a=h:1"}, api.SandboxConnectorServicesMax+1)} {
		if _, err := ParseServices(bad); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
}

func TestBrowsersAndBadTokensAreRefused(t *testing.T) {
	r := newRig(t)
	for name, h := range map[string]http.Header{
		"no token":     {ServicesHeader: {"echo"}},
		"two tokens":   {TokenHeader: {r.store.token, r.store.token}, ServicesHeader: {"echo"}},
		"browser":      {TokenHeader: {r.store.token}, ServicesHeader: {"echo"}, "Origin": {"https://example.com"}},
		"bad services": {TokenHeader: {r.store.token}, ServicesHeader: {"echo,,"}},
	} {
		if conn, err := dialWebSocket(t.Context(), r.base, ConnectPath, tunnelProtocol, h, nil); err == nil {
			_ = conn.Close()
			t.Errorf("%s: connected", name)
		}
	}
}
