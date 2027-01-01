// adr: 20261202083459 §1 — a VM registered with a customer proxy leaves
// through it: the proxy still names the destination and applies its caps
// and blocklist first, then CONNECTs through the customer's proxy by name.
package agentproxy

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseUpstream(t *testing.T) {
	good := map[string]Upstream{
		"http://proxy.customer.example:3128":       {Scheme: "http", Host: "proxy.customer.example", Port: 3128},
		"https://u:p%40ss@Proxy.Customer.Example/": {Scheme: "https", Host: "proxy.customer.example", Port: 443, Username: "u", Password: "p@ss"},
		"http://8.8.8.8":                           {Scheme: "http", Host: "8.8.8.8", Port: 80},
	}
	for raw, want := range good {
		got, err := ParseUpstream(raw)
		if err != nil || *got != want {
			t.Errorf("ParseUpstream(%q) = %+v, %v; want %+v", raw, got, err, want)
		}
	}
	for _, raw := range []string{"", "socks5://proxy.example:1080", "http://proxy.example:25", "http://proxy.example:587",
		"http://10.0.0.1:3128", "http://127.0.0.1:3128", "http://169.254.169.254", "http://proxy.example/path",
		"http://proxy.example?x=1", "http://localhost:3128", "http://proxy.example:0", "proxy.example:3128",
		"http://" + strings.Repeat("a", UpstreamURLMaxBytes)} {
		if _, err := ParseUpstream(raw); err == nil {
			t.Errorf("ParseUpstream(%q) accepted", raw)
		}
	}
	up, _ := ParseUpstream("http://user:secret@proxy.customer.example:3128")
	if d := up.Display(); d != "http://proxy.customer.example:3128" || strings.Contains(d, "secret") {
		t.Errorf("Display = %q", d)
	}
}

// fakeCustomerProxy answers CONNECT with status and then echoes the
// tunnel's first line; it records what it was asked.
type fakeCustomerProxy struct {
	ln     net.Listener
	status int
	mu     sync.Mutex
	seen   []string
}

func newFakeCustomerProxy(t *testing.T, status int) *fakeCustomerProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	f := &fakeCustomerProxy{ln: ln, status: status}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	return f
}

func (f *fakeCustomerProxy) serve(c net.Conn) {
	defer c.Close()
	br := bufio.NewReader(c)
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	f.mu.Lock()
	f.seen = append(f.seen, req.Method+" "+req.Host+" "+req.Header.Get("Proxy-Authorization"))
	f.mu.Unlock()
	if f.status != http.StatusOK {
		_, _ = io.WriteString(c, "HTTP/1.1 407 Proxy Authentication Required\r\nContent-Length: 0\r\n\r\n")
		return
	}
	_, _ = io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n")
	line, _ := br.ReadString('\n')
	_, _ = io.WriteString(c, "tunnel saw "+line)
}

func (f *fakeCustomerProxy) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.seen...)
}

func upstreamHarness(t *testing.T, customer *fakeCustomerProxy, upstreamURL string, resolved netip.Addr) (func() net.Conn, *lockedBuffer, *[]netip.AddrPort) {
	t.Helper()
	up, err := ParseUpstream(upstreamURL)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	registry := testRegistry(&now)
	registry.regs[netip.MustParseAddr("127.0.0.1")] = Registration{Addr: netip.MustParseAddr("127.0.0.1"),
		Node: netip.MustParseAddr("10.78.8.1"), AccountID: "acct", SandboxID: "sb", Expires: now.Add(time.Hour), Upstream: up}
	var mu sync.Mutex
	var dialed []netip.AddrPort
	logBuf := &lockedBuffer{}
	p := &Proxy{Registry: registry, Blocklist: &Blocklist{}, Addresses: []netip.Addr{netip.MustParseAddr("127.0.0.1")},
		OriginalDestination: func(net.Conn) (netip.AddrPort, error) { return netip.MustParseAddrPort("93.184.216.34:80"), nil },
		Resolve: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("10.1.2.3"), resolved}, nil
		},
		Dial: func(ctx context.Context, _ netip.Addr, dst netip.AddrPort) (net.Conn, error) {
			mu.Lock()
			dialed = append(dialed, dst)
			mu.Unlock()
			var d net.Dialer
			return d.DialContext(ctx, "tcp", customer.ln.Addr().String())
		},
		PeekTimeout: 2 * time.Second, ConnLog: slog.New(slog.NewJSONHandler(logBuf, nil))}
	p.Configure(Caps{PerVM: 4, PerAccountDomain: 4, PerDomainFleet: 4})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = p.Serve(ctx, ln) }()
	return func() net.Conn {
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		return c
	}, logBuf, &dialed
}

func TestARegisteredUpstreamCarriesTheConnectionByName(t *testing.T) {
	customer := newFakeCustomerProxy(t, http.StatusOK)
	dial, logs, dialed := upstreamHarness(t, customer, "http://user:secret@proxy.customer.example:3128", netip.MustParseAddr("8.8.4.4"))
	req := "GET / HTTP/1.1\r\nHost: www.example.com\r\n\r\n"
	if got := roundTrip(t, dial(), req); got != "tunnel saw GET / HTTP/1.1\r\n" {
		t.Fatalf("through the customer proxy = %q", got)
	}
	auth := "Basic " + base64.StdEncoding.EncodeToString([]byte("user:secret"))
	if seen := customer.requests(); len(seen) != 1 || seen[0] != "CONNECT www.example.com:80 "+auth {
		t.Fatalf("customer proxy saw %q", seen)
	}
	// It dialed the proxy's public address, skipping the private one.
	if len(*dialed) != 1 || (*dialed)[0] != netip.MustParseAddrPort("8.8.4.4:3128") {
		t.Fatalf("dialed %v", *dialed)
	}
	var line string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) && line == ""; time.Sleep(10 * time.Millisecond) {
		line = logs.String()
	}
	if !strings.Contains(line, `"via_proxy":"http://proxy.customer.example:3128"`) || strings.Contains(line, "secret") ||
		!strings.Contains(line, `"outcome":"accepted"`) {
		t.Fatalf("connection log = %s", line)
	}
}

func TestAnUpstreamThatRefusesOrResolvesInsideEndsTheConnection(t *testing.T) {
	refusing := newFakeCustomerProxy(t, http.StatusProxyAuthRequired)
	dial, logs, _ := upstreamHarness(t, refusing, "http://proxy.customer.example:3128", netip.MustParseAddr("8.8.4.4"))
	if got := roundTrip(t, dial(), "GET / HTTP/1.1\r\nHost: www.example.com\r\n\r\n"); got != "" {
		t.Fatalf("a refused CONNECT carried %q", got)
	}
	waitFor(t, logs, `"outcome":"`+OutcomeProxyRefused+`"`)

	inside := newFakeCustomerProxy(t, http.StatusOK)
	dial, logs, dialed := upstreamHarness(t, inside, "http://proxy.customer.example:3128", netip.MustParseAddr("192.168.1.1"))
	if got := roundTrip(t, dial(), "GET / HTTP/1.1\r\nHost: www.example.com\r\n\r\n"); got != "" {
		t.Fatalf("a proxy resolving inside carried %q", got)
	}
	waitFor(t, logs, `"outcome":"`+OutcomeProxyUnreachable+`"`)
	if len(*dialed) != 0 {
		t.Fatalf("dialed a private proxy address: %v", *dialed)
	}
}

func waitFor(t *testing.T, logs *lockedBuffer, want string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if strings.Contains(logs.String(), want) {
			return
		}
	}
	t.Fatalf("log lacks %s: %s", want, logs.String())
}

// A gateway from before customer proxies answers 200 without the proxy:
// the client fails closed and drops the registration it made.
func TestClientRefusesAGatewayThatIgnoresTheProxy(t *testing.T) {
	reg := NewRegistry(Slices{Tunnel: netip.MustParsePrefix("10.78.0.0/16"), NodePrefix: 22}, time.Minute, nil)
	h := Handler(reg, nil)
	var deletes int
	older := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = "10.78.8.1:40000" // node fsn-2's tunnel address
		if r.Method == http.MethodDelete {
			deletes++
		} else if older {
			// An older gateway: registers, and answers without upstream.
			r.Body = io.NopCloser(strings.NewReader(`{"account_id":"acct","sandbox_id":"sb-1"}`))
		}
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()
	c, err := NewClient(srv.URL, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	vm := netip.MustParseAddr("10.78.8.2")
	if err := c.Register(t.Context(), vm, "acct", "sb-1", "http://proxy.customer.example:3128", nil, netip.Addr{}, false); !errors.Is(err, ErrUpstreamIgnored) {
		t.Fatalf("register = %v", err)
	}
	if _, ok := reg.Lookup(vm); ok || deletes != 1 {
		t.Fatalf("registration kept: deletes=%d", deletes)
	}
	// The current gateway echoes the proxy.
	older = false
	if err := c.Register(t.Context(), vm, "acct", "sb-1", "http://proxy.customer.example:3128", nil, netip.Addr{}, false); err != nil {
		t.Fatal(err)
	}
}
