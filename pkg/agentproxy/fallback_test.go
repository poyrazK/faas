// adr: 20261213134629 amendment 2026-12-31 — a site whose IPv6 address does
// not answer is reached over IPv4, only for a VM with open web access and
// only at the host it looked up, and the end of that access cuts it.
package agentproxy

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"
)

var (
	fbV6    = netip.MustParseAddr("2606:4700::6810:84e5")
	fbV4    = netip.MustParseAddr("93.184.216.34")
	fbFrom4 = netip.MustParseAddr("198.51.100.7")
	fbFrom6 = netip.MustParseAddr("fd64:fa02::a4f:ff06")
	fbVM    = netip.MustParseAddr("10.78.8.9")
)

func fallbackRegistry(reg Registration) *Registry {
	now := time.Now()
	r := NewRegistry(Slices{Tunnel: netip.MustParsePrefix("10.78.0.0/16"), NodePrefix: 22}, time.Hour, func() time.Time { return now })
	reg.Addr, reg.Expires = fbVM, now.Add(time.Hour)
	r.regs[fbVM] = reg
	return r
}

// fallbackProxy answers IPv4 dials; dial6 is what IPv6 ones do.
func fallbackProxy(reg Registration, dial6 func(context.Context) (net.Conn, error), named ...netip.Addr) *Proxy {
	return &Proxy{Registry: fallbackRegistry(reg), Addresses: []netip.Addr{fbFrom4}, Addresses6: []netip.Addr{fbFrom6},
		Resolve: func(context.Context, string) ([]netip.Addr, error) { return named, nil },
		Dial: func(ctx context.Context, local netip.Addr, dst netip.AddrPort) (net.Conn, error) {
			if dst.Addr().Is6() {
				return dial6(ctx)
			}
			if local != fbFrom4 {
				return nil, errors.New("IPv4 dialed from " + local.String())
			}
			c, _ := net.Pipe()
			return c, nil
		}}
}

func refused(context.Context) (net.Conn, error) { return nil, errors.New("connection refused") }

func answers(context.Context) (net.Conn, error) { c, _ := net.Pipe(); return c, nil }

func hangs(ctx context.Context) (net.Conn, error) { <-ctx.Done(); return nil, ctx.Err() }

func TestIPv4Fallback(t *testing.T) {
	open := Registration{OpenWeb: true}
	for _, tc := range []struct {
		name  string
		reg   Registration
		dial6 func(context.Context) (net.Conn, error)
		named []netip.Addr
		want  netip.Addr // the address reached, or none
	}{
		{"IPv6 answers", open, answers, []netip.Addr{fbV6, fbV4}, fbV6},
		{"IPv6 refuses", open, refused, []netip.Addr{fbV6, fbV4}, fbV4},
		{"IPv6 hangs", open, hangs, []netip.Addr{fbV6, fbV4}, fbV4},
		{"no IPv4 address", open, refused, []netip.Addr{fbV6}, netip.Addr{}},
		{"private IPv4 address", open, refused, []netip.Addr{fbV6, netip.MustParseAddr("10.0.0.5")}, netip.Addr{}},
		{"a host the address is not of", open, refused, []netip.Addr{netip.MustParseAddr("2606:4700::1"), fbV4}, netip.Addr{}},
		{"a VM with rules", Registration{}, refused, []netip.Addr{fbV6, fbV4}, netip.Addr{}},
		{"a dedicated address", Registration{OpenWeb: true, Egress: fbFrom4}, refused, []netip.Addr{fbV6, fbV4}, netip.Addr{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := fallbackProxy(tc.reg, tc.dial6, tc.named...)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			c := &vmConn{}
			reg, _ := p.Registry.Lookup(fbVM)
			got, err := p.dialNamed(ctx, reg, c, "www.example.com", fbFrom6, netip.AddrPortFrom(fbV6, 443))
			if !tc.want.IsValid() {
				if err == nil {
					t.Fatalf("reached %s", got.dst)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer got.conn.Close()
			from := fbFrom6
			if tc.want.Is4() {
				from = fbFrom4
			}
			if got.dst != netip.AddrPortFrom(tc.want, 443) || got.local != from || c.fellBack != tc.want.Is4() {
				t.Fatalf("reached %s from %s, fell back %v; want %s from %s", got.dst, got.local, c.fellBack, tc.want, from)
			}
		})
	}
}

// Rules that arrive during the dial win over it.
func TestIPv4FallbackLosesToNewRules(t *testing.T) {
	reg := Registration{OpenWeb: true}
	p := fallbackProxy(reg, refused, fbV6, fbV4)
	p.Registry.regs[fbVM] = Registration{Addr: fbVM, Expires: time.Now().Add(time.Hour)}
	reg.Addr = fbVM
	if _, err := p.dialNamed(t.Context(), reg, &vmConn{}, "www.example.com", fbFrom6, netip.AddrPortFrom(fbV6, 443)); !errors.Is(err, errPolicyChanged) {
		t.Fatalf("err = %v, want %v", err, errPolicyChanged)
	}
}

// The end of open web access cuts what fell back, here and in a draining
// predecessor, and nothing else.
func TestNewRulesCutFallbackConnections(t *testing.T) {
	node := netip.MustParseAddr("10.78.8.1")
	cuts := make(chan string, 4)
	open := func(r *Registry, name string, fellBack bool) {
		c := &vmConn{host: "www.example.com", cut: func() { cuts <- name }}
		if _, ok := r.track(fbVM, c); !ok {
			t.Fatal("not tracked")
		}
		if fellBack && !r.trackFallback(fbVM, c) {
			t.Fatal("an open VM may not fall back")
		}
	}
	register := func(r *Registry, openWeb bool) {
		if _, err := r.RegisterEdge(node, fbVM, "acct", "sb", nil, nil, netip.Addr{}, EdgeRoute{}, openWeb); err != nil {
			t.Fatal(err)
		}
	}
	old, next, thaw := handoffPair(t, func(old *Registry) { register(old, true) })
	thaw(true)
	if reg, _ := next.Lookup(fbVM); !reg.OpenWeb {
		t.Fatal("the hand-off lost open web access")
	}
	open(old, "old fallback", true)
	open(old, "old direct", false)
	open(next, "next fallback", true)
	open(next, "next direct", false)
	register(next, true)
	if len(cuts) != 0 {
		t.Fatalf("a renewal cut %q", <-cuts)
	}
	register(next, false)
	got := map[string]bool{}
	for len(cuts) > 0 {
		got[<-cuts] = true
	}
	if len(got) != 2 || !got["old fallback"] || !got["next fallback"] {
		t.Fatalf("cut %v, want both fallback connections only", got)
	}
	for _, r := range []*Registry{old, next} {
		if r.trackFallback(fbVM, &vmConn{}) {
			t.Error("a VM with rules may still fall back")
		}
	}
}

// A brokered connection falls back too, and its record names the address it
// reached.
func TestBrokeredConnectionFallsBackToIPv4(t *testing.T) {
	logBuf := &lockedBuffer{}
	client, _ := brokerHarnessWith(t, func(p *Proxy) {
		vm := netip.MustParseAddr("127.0.0.1")
		reg := p.Registry.regs[vm]
		reg.OpenWeb = true
		p.Registry.regs[vm] = reg
		p.Addresses6 = []netip.Addr{fbFrom6}
		p.OriginalDestination = func(net.Conn) (netip.AddrPort, error) { return netip.AddrPortFrom(fbV6, 443), nil }
		p.Resolve = func(context.Context, string) ([]netip.Addr, error) { return []netip.Addr{fbV6, fbV4}, nil }
		dial := p.Dial
		p.Dial = func(ctx context.Context, local netip.Addr, dst netip.AddrPort) (net.Conn, error) {
			if dst.Addr().Is6() {
				return nil, errors.New("connection refused")
			}
			return dial(ctx, local, dst)
		}
		p.ConnLog = slog.New(slog.NewJSONHandler(logBuf, nil))
	})
	c := client(true, false)
	resp, err := c.Get("https://api.example.com/")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("answered %s", resp.Status)
	}
	c.CloseIdleConnections()
	for deadline := time.Now().Add(5 * time.Second); !strings.Contains(logBuf.String(), fbV4.String()); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no record names %s: %s", fbV4, logBuf.String())
		}
	}
}
