// adr: 20261228185458 §2 — a session's web traffic is grouped by minute, host
// and port, each refusal is listed, a batch is resent until acknowledged,
// and only the node that registered the session may collect it.
package agentproxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func trafficReg() Registration {
	return Registration{Addr: netip.MustParseAddr("10.78.8.9"), Node: netip.MustParseAddr("10.78.8.1"), AccountID: "acct", SandboxID: "sb"}
}

func trafficDst(port uint16) netip.AddrPort {
	return netip.AddrPortFrom(netip.MustParseAddr("93.184.216.34"), port)
}

func TestTrafficGroupsByMinute(t *testing.T) {
	now := time.Date(2026, 12, 28, 10, 0, 5, 0, time.UTC)
	tr := NewTraffic(5*time.Minute, func() time.Time { return now })
	reg := trafficReg()
	if tr.Open(reg, "early.example.com", trafficDst(443), nil) != nil {
		t.Fatal("a session no node collects was counted")
	}
	if b := tr.Collect(reg, 0); b.Seq != 0 || len(b.Groups) != 0 {
		t.Fatalf("first batch = %+v", b)
	}
	var up, down int64 = 100, 1000
	long := tr.Open(reg, "api.example.com", trafficDst(443), func() (int64, int64, bool) { return up, down, true })
	short := tr.Open(reg, "api.example.com", trafficDst(443), nil)
	tr.Close(reg, short, 10, 20)
	tr.End(reg, "gone.example.com", trafficDst(80), OutcomeUpstream)
	tr.End(reg, "bad.example.com", trafficDst(443), OutcomeBlocklist)
	tr.End(reg, "ignored.example.com", trafficDst(443), OutcomeBrokerReplaced)

	first := tr.Collect(reg, 0)
	minute, dialed := now.Truncate(time.Minute), []string{"93.184.216.34"}
	want := []TrafficGroup{
		{Minute: minute, Host: "api.example.com", Port: 443, Result: TrafficAllowed, Connections: 2, BytesUp: 110, BytesDown: 1020, Addresses: dialed},
		{Minute: minute, Host: "gone.example.com", Port: 80, Result: TrafficFailed, Connections: 1, Addresses: dialed},
	}
	if fmt.Sprint(first.Groups) != fmt.Sprint(want) {
		t.Fatalf("groups = %+v\nwant %+v", first.Groups, want)
	}
	if len(first.Refusals) != 1 || first.Refusals[0].Host != "bad.example.com" || first.Refusals[0].Reason != TrafficRefusedPlatform {
		t.Fatalf("refusals = %+v", first.Refusals)
	}

	// The answer was lost: the same batch comes again, without what came since.
	now, up, down = now.Add(time.Minute), 150, 5000
	again := tr.Collect(reg, 0)
	if !again.Resent || first.Resent {
		t.Fatalf("resent = %v, first %v", again.Resent, first.Resent)
	}
	if again.Resent = false; fmt.Sprint(again) != fmt.Sprint(first) {
		t.Fatalf("resent = %+v", again)
	}
	// The open connection's later bytes count in the minute they were carried.
	next := tr.Collect(reg, first.Seq)
	want = []TrafficGroup{{Minute: now.Truncate(time.Minute), Host: "api.example.com", Port: 443, Result: TrafficAllowed, BytesUp: 50, BytesDown: 4000, Addresses: dialed}}
	if next.Seq <= first.Seq || fmt.Sprint(next.Groups) != fmt.Sprint(want) {
		t.Fatalf("next = %+v", next)
	}
	if fresh := tr.Collect(reg, TrafficAckAll); fresh.Seq != 0 {
		t.Fatalf("a restarted node was sent a reported batch again: %+v", fresh)
	}
	tr.Close(reg, long, 160, 5000)
	if last := tr.Collect(reg, next.Seq); len(last.Groups) != 1 || last.Groups[0].BytesUp != 10 || last.Groups[0].BytesDown != 0 {
		t.Fatalf("last = %+v", last)
	}
}

func TestTrafficIsBounded(t *testing.T) {
	now := time.Date(2026, 12, 28, 10, 0, 5, 0, time.UTC)
	tr := NewTraffic(5*time.Minute, func() time.Time { return now })
	reg := trafficReg()
	tr.Collect(reg, 0)
	const extra = 7
	for i := range api.SandboxTrafficHostsPerMinute + extra {
		tr.Close(reg, tr.Open(reg, fmt.Sprintf("h%d.example.com", i), trafficDst(443), nil), 1, 2)
	}
	for range api.SandboxTrafficRefusalsMax + extra {
		tr.End(reg, "x.example.com", trafficDst(443), OutcomeCapVM)
	}
	b := tr.Collect(reg, 0)
	if len(b.Groups) != api.SandboxTrafficHostsPerMinute+1 {
		t.Fatalf("%d groups", len(b.Groups))
	}
	if g := b.Groups[0]; g.Host != "" || g.Port != 0 || g.Addresses != nil || g.Connections != extra || g.BytesUp != extra || g.BytesDown != 2*extra {
		t.Fatalf("overflow = %+v", g)
	}
	if len(b.Refusals) != api.SandboxTrafficRefusalsMax || b.RefusalsDropped != extra {
		t.Fatalf("%d refusals, %d dropped", len(b.Refusals), b.RefusalsDropped)
	}

	// Another session on the same address starts empty.
	other := reg
	other.SandboxID = "sb2"
	if tr.Open(other, "a.example.com", trafficDst(443), nil) != nil {
		t.Fatal("the next session's traffic went to the last one")
	}
	if b := tr.Collect(other, 0); b.Seq != 0 {
		t.Fatalf("the next session got %+v", b)
	}
	now = now.Add(5 * time.Minute)
	tr.Sweep()
	if tr.Open(other, "a.example.com", trafficDst(443), nil) != nil {
		t.Fatal("a session no node collects any more is still counted")
	}
}

func TestTrafficOverTheRegistrationChannel(t *testing.T) {
	now := time.Now()
	r := testRegistry(&now)
	tr := NewTraffic(time.Minute, nil)
	reg := trafficReg()
	if _, err := r.Register(reg.Node, reg.Addr, reg.AccountID, reg.SandboxID, nil, nil, netip.Addr{}); err != nil {
		t.Fatal(err)
	}
	peer := reg.Node.String()
	h := Handler(r, tr)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		req.RemoteAddr = peer + ":1234"
		h.ServeHTTP(w, req)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: srv.Client()}
	if _, err := c.Traffic(context.Background(), reg.Addr, 0); err != nil {
		t.Fatal(err)
	}
	tr.Close(reg, tr.Open(reg, "api.example.com", trafficDst(443), nil), 3, 4)
	b, err := c.Traffic(context.Background(), reg.Addr, 0)
	if err != nil || b.Seq == 0 || len(b.Groups) != 1 || b.Groups[0].BytesDown != 4 {
		t.Fatalf("batch = %+v, %v", b, err)
	}
	peer = "10.78.4.1"
	if _, err := c.Traffic(context.Background(), reg.Addr, b.Seq); !errors.Is(err, ErrNoTraffic) {
		t.Fatalf("another node collected it: %v", err)
	}
}

// Every connection through the proxy lands in the batch.
func TestProxyCountsTraffic(t *testing.T) {
	dst := netip.MustParseAddrPort("93.184.216.34:80")
	tr := NewTraffic(time.Minute, nil)
	dial, registry, _ := proxyHarnessTraffic(t, dst, Caps{PerVM: 4, PerAccountDomain: 4, PerDomainFleet: 4}, "blocked.example\n", tr)
	reg, _ := registry.Lookup(netip.MustParseAddr("127.0.0.1"))
	tr.Collect(reg, 0)
	req := "GET / HTTP/1.1\r\nHost: www.example.com\r\n\r\n"
	got := roundTrip(t, dial(), req)
	_ = roundTrip(t, dial(), "GET / HTTP/1.1\r\nHost: blocked.example\r\n\r\n")
	var conns, up, down int64
	var refusals []TrafficRefusal
	var ack int64
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) && (len(refusals) == 0 || down < int64(len(got))); time.Sleep(10 * time.Millisecond) {
		b := tr.Collect(reg, ack)
		ack = b.Seq
		for _, g := range b.Groups {
			if g.Host != "www.example.com" || g.Port != 80 || g.Result != TrafficAllowed {
				t.Fatalf("group = %+v", g)
			}
			conns, up, down = conns+g.Connections, up+g.BytesUp, down+g.BytesDown
		}
		refusals = append(refusals, b.Refusals...)
	}
	if conns != 1 || up != int64(len(req)) || down != int64(len(got)) {
		t.Fatalf("counted %d connections, %d up, %d down", conns, up, down)
	}
	if len(refusals) != 1 || refusals[0].Host != "blocked.example" || refusals[0].Reason != TrafficRefusedPlatform {
		t.Fatalf("refusals = %+v", refusals)
	}
}

// The name is the sandbox's to choose, so one that is not plain text never
// reaches the log, and each address dialed for a name is kept, up to a cap.
func TestTrafficKeepsPlainNamesAndAddresses(t *testing.T) {
	tr := NewTraffic(time.Minute, nil)
	reg := trafficReg()
	tr.Collect(reg, 0)
	tr.End(reg, "a\xff\x00b", trafficDst(443), OutcomeNoSNI)
	tr.End(reg, "bad name", trafficDst(443), OutcomeUpstream)
	opened := api.SandboxTrafficAddressesMax + 3
	for i := range opened {
		dst := netip.AddrPortFrom(netip.AddrFrom4([4]byte{8, 8, 8, byte(i)}), 443)
		tr.Open(reg, "cdn.example.com", dst, nil)
		tr.Open(reg, "cdn.example.com", dst, nil)
	}
	b := tr.Collect(reg, 0)
	if len(b.Refusals) != 1 || b.Refusals[0].Host != "" || b.Refusals[0].Port != 443 {
		t.Fatalf("refusals = %+v", b.Refusals)
	}
	if len(b.Groups) != 2 || b.Groups[0].Host != "93.184.216.34" || b.Groups[0].Result != TrafficFailed {
		t.Fatalf("groups = %+v", b.Groups)
	}
	if g := b.Groups[1]; g.Connections != int64(2*opened) || len(g.Addresses) != api.SandboxTrafficAddressesMax || g.Addresses[1] != "8.8.8.1" {
		t.Fatalf("group = %+v", g)
	}
}

// A brokered connection is allowed once its host, or a forward's service,
// was reached, and failed when neither was.
func TestBrokeredTrafficNeedsAReachedHost(t *testing.T) {
	forward := forwardSpec(api.SandboxCredentialRule{Methods: []string{"POST"}})
	for _, tc := range []struct {
		name, method string
		unreachable  bool
		mutate       []func(*BrokerSpec)
		want         string
	}{
		{"host reached", http.MethodGet, false, nil, TrafficAllowed},
		{"host unreachable", http.MethodGet, true, nil, TrafficFailed},
		{"forward reached", http.MethodPost, false, []func(*BrokerSpec){forward}, TrafficAllowed},
		{"forward unreachable", http.MethodPost, true, []func(*BrokerSpec){forward}, TrafficFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := NewTraffic(time.Minute, nil)
			client, _ := brokerHarnessWith(t, func(p *Proxy) {
				p.Traffic = tr
				if tc.unreachable {
					p.Dial = func(context.Context, netip.Addr, netip.AddrPort) (net.Conn, error) {
						return nil, errors.New("unreachable")
					}
				}
			}, tc.mutate...)
			reg := Registration{Addr: netip.MustParseAddr("127.0.0.1"), SandboxID: "sb-1"}
			tr.Collect(reg, 0)
			c := client(true, false)
			req, _ := http.NewRequest(tc.method, "https://api.example.com/x", nil)
			resp, err := c.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if (resp.StatusCode == http.StatusBadGateway) != tc.unreachable {
				t.Fatalf("status %d", resp.StatusCode)
			}
			c.CloseIdleConnections()
			var got []TrafficGroup
			for ack, deadline := int64(0), time.Now().Add(5*time.Second); time.Now().Before(deadline) && len(got) == 0; time.Sleep(10 * time.Millisecond) {
				b := tr.Collect(reg, ack)
				ack, got = b.Seq, b.Groups
			}
			if len(got) != 1 || got[0].Host != "api.example.com" || got[0].Port != 443 || got[0].Result != tc.want || got[0].Connections != 1 {
				t.Fatalf("groups = %+v, want one %s", got, tc.want)
			}
		})
	}
}
