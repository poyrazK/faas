// adr: 20261117185346 amendment 2026-12-29 — a hand-off gives the successor
// every registration, loses no registration made meanwhile, lets open
// connections finish, and still cuts those a new broker makes stale.
package agentproxy

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// handoffPair is a predecessor's registry and the successor that took over
// from it.
func handoffPair(t *testing.T, fill func(old *Registry)) (old, next *Registry, thaw func(bool)) {
	t.Helper()
	slices := Slices{Tunnel: netip.MustParsePrefix("10.78.0.0/16"), NodePrefix: 22}
	old, next = NewRegistry(slices, time.Minute, nil), NewRegistry(slices, time.Minute, nil)
	fill(old)
	dir, err := os.MkdirTemp("", "ap") // t.TempDir is too long for a unix socket on macOS
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	thaw = old.Freeze()
	stop, err := ServeHandoff(filepath.Join(dir, "h.sock"), old)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	adopted, offered, err := TakeHandoff(t.Context(), filepath.Join(dir, "h.sock"), next, slog.New(slog.DiscardHandler))
	if err != nil || adopted != offered {
		t.Fatalf("took %d of %d registrations: %v", adopted, offered, err)
	}
	return old, next, thaw
}

func TestHandoffCarriesEveryRegistration(t *testing.T) {
	node := netip.MustParseAddr("10.78.8.1")
	plain, brokered, proxied := netip.MustParseAddr("10.78.8.2"), netip.MustParseAddr("10.78.8.3"), netip.MustParseAddr("10.78.8.4")
	spec := testBrokerSpec(t)
	upstream, err := ParseUpstream("http://user:secret@proxy.example.com:3128")
	if err != nil {
		t.Fatal(err)
	}
	old, next, thaw := handoffPair(t, func(old *Registry) {
		for addr, set := range map[netip.Addr]struct {
			up *Upstream
			b  *Broker
		}{plain: {}, brokered: {b: mustBroker(t, spec)}, proxied: {up: upstream}} {
			if _, err := old.Register(node, addr, "acct", "sb-"+addr.String(), set.up, set.b, netip.Addr{}); err != nil {
				t.Fatal(err)
			}
		}
		old.regs[netip.MustParseAddr("10.78.8.5")] = Registration{Addr: netip.MustParseAddr("10.78.8.5"), Expires: time.Now().Add(-time.Second)}
	})
	thaw(true)
	if next.Len() != 3 {
		t.Fatalf("the successor holds %d registrations, want the 3 live ones", next.Len())
	}
	for _, addr := range []netip.Addr{plain, brokered, proxied} {
		want, _ := old.Lookup(addr)
		got, ok := next.Lookup(addr)
		if !ok || got.Node != node || got.AccountID != want.AccountID || got.SandboxID != want.SandboxID || !got.Expires.Equal(want.Expires) {
			t.Errorf("%s = %+v, want %+v", addr, got, want)
		}
	}
	if got, _ := next.Lookup(proxied); got.Upstream == nil || *got.Upstream != *upstream {
		t.Errorf("the customer proxy changed: %+v", got.Upstream)
	}
	if got, _ := next.Lookup(brokered); !got.Broker.Same(mustBroker(t, spec)) {
		t.Error("the broker is not the one registered, so vmmd's renewal would replace it")
	}
}

// A registration that arrives during the hand-off waits for its end: a
// failed one stores it here, a finished one sends it to the successor.
func TestRegistrationWaitsOutAHandoff(t *testing.T) {
	for _, handedOff := range []bool{false, true} {
		t.Run(fmt.Sprintf("handed off %v", handedOff), func(t *testing.T) {
			reg := NewRegistry(Slices{Tunnel: netip.MustParsePrefix("127.0.0.0/16"), NodePrefix: 22}, time.Minute, nil)
			thaw := reg.Freeze()
			codes := make(chan int, 1)
			go func() {
				rec := httptest.NewRecorder()
				r := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/v1/registrations/127.0.4.9",
					strings.NewReader(`{"account_id":"acct","sandbox_id":"sb"}`))
				r.RemoteAddr = "127.0.4.1:999"
				Handler(reg, nil).ServeHTTP(rec, r)
				codes <- rec.Code
			}()
			select {
			case code := <-codes:
				t.Fatalf("answered %d during the hand-off", code)
			case <-time.After(50 * time.Millisecond):
			}
			thaw(handedOff)
			want := http.StatusOK
			if handedOff {
				want = http.StatusServiceUnavailable
			}
			if code := <-codes; code != want {
				t.Fatalf("answered %d, want %d", code, want)
			}
			if _, stored := reg.Lookup(netip.MustParseAddr("127.0.4.9")); stored == handedOff {
				t.Fatalf("stored = %v", stored)
			}
		})
	}
}

func TestClientReportsARestartingProxy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { registrationError(w, ErrRestarting) }))
	defer srv.Close()
	addr := netip.MustParseAddr("10.78.8.9")
	c, err := NewClient(srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Register(t.Context(), addr, "acct", "sb", "", nil, netip.Addr{}, false); !Restarting(err) {
		t.Errorf("a handed-off proxy: %v", err)
	}
	srv.Close()
	if err := c.Register(t.Context(), addr, "acct", "sb", "", nil, netip.Addr{}, false); !errors.Is(err, syscall.ECONNREFUSED) || !Restarting(err) {
		t.Errorf("a stopped proxy: %v", err)
	}
	if Restarting(ErrBrokerIgnored) || Restarting(ErrNotYourSlice) || Restarting(nil) {
		t.Error("a refusal counts as a restart")
	}
}

// The predecessor's connection to a host the successor's new broker rules
// must not outlive the change (ADR-20261224200000 amendment 1).
func TestSuccessorsBrokerCutsThePredecessorsConnections(t *testing.T) {
	node, vm := netip.MustParseAddr("10.78.8.1"), netip.MustParseAddr("10.78.8.2")
	old, next, thaw := handoffPair(t, func(old *Registry) {
		if _, err := old.Register(node, vm, "acct", "sb-1", nil, nil, netip.Addr{}); err != nil {
			t.Fatal(err)
		}
	})
	thaw(true)
	cut := map[string]bool{}
	for _, host := range []string{"ruled.example.com", "other.example.com"} {
		done, ok := old.track(vm, &vmConn{host: host, cut: func() { cut[host] = true }})
		if !ok {
			t.Fatal("not tracked")
		}
		defer done()
	}
	if _, err := next.Register(node, vm, "acct", "sb-1", nil, nil, netip.Addr{}); err != nil || len(cut) != 0 {
		t.Fatalf("a renewal cut %v (%v)", cut, err)
	}
	if _, err := next.Register(node, vm, "acct", "sb-1", nil, mustBroker(t, rulesSpec(t, "ruled.example.com")), netip.Addr{}); err != nil {
		t.Fatal(err)
	}
	if !cut["ruled.example.com"] || cut["other.example.com"] {
		t.Fatalf("cut %v, want only the ruled host", cut)
	}
	if _, ok := old.track(vm, &vmConn{host: "ruled.example.com"}); ok {
		t.Fatal("the predecessor accepted a connection the new rules cover")
	}
}

// A handed-off generation stops accepting and carries what it has.
func TestServeUntilLetsConnectionsFinish(t *testing.T) {
	up, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = up.Close() }()
	go func() {
		c, err := up.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		_, _ = io.Copy(c, c) // echo until the client is done
	}()
	reg := NewRegistry(Slices{}, time.Minute, nil)
	reg.regs[netip.MustParseAddr("127.0.0.1")] = Registration{Addr: netip.MustParseAddr("127.0.0.1"), AccountID: "acct", SandboxID: "sb", Expires: time.Now().Add(time.Hour)}
	p := &Proxy{Registry: reg, Blocklist: &Blocklist{}, Addresses: []netip.Addr{netip.MustParseAddr("127.0.0.1")},
		OriginalDestination: func(net.Conn) (netip.AddrPort, error) { return netip.MustParseAddrPort("93.184.216.34:80"), nil },
		Dial: func(ctx context.Context, _ netip.Addr, _ netip.AddrPort) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", up.Addr().String())
		}, PeekTimeout: 2 * time.Second}
	p.Configure(Caps{PerVM: 4, PerAccountDomain: 4, PerDomainFleet: 4})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	generation, handOff := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- p.ServeUntil(generation, t.Context(), ln) }()

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	br := bufio.NewReader(conn)
	say := func(s string) {
		t.Helper()
		if _, err := io.WriteString(conn, s); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(s))
		if _, err := io.ReadFull(br, got); err != nil || string(got) != s {
			t.Fatalf("echo = %q, %v", got, err)
		}
	}
	say("GET / HTTP/1.1\r\nHost: www.example.com\r\n\r\n")
	handOff()
	if err := <-served; err != nil {
		t.Fatal(err)
	}
	say("still here")
	short, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	p.Wait(short)
	if short.Err() == nil {
		t.Fatal("Wait returned with a connection open")
	}
	_ = conn.Close()
	all, cancelAll := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancelAll()
	p.Wait(all)
	if all.Err() != nil {
		t.Fatal("Wait did not return after the last connection ended")
	}
}
