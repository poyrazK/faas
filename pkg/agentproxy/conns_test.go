// adr: 20261224200000 amendment 1 — a VM's new broker cuts its open
// connections to the hosts the old or new one brokers, and no others; a
// renewal cuts none, and a connection that raced the change is refused.
package agentproxy

import (
	"bufio"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/netip"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func rulesSpec(t *testing.T, host string) BrokerSpec {
	t.Helper()
	cert, key, err := NewSessionCA("sb-1", []string{host}, time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return BrokerSpec{CACertPEM: cert, CAKeyPEM: key, Credentials: []BrokerCredential{RequestRulesMarker(),
		{Placeholder: testPlaceholder2, Name: "rules", Use: api.SandboxCredentialUseRules, Hosts: []string{host}, Allow: []api.SandboxCredentialRule{{Methods: []string{"GET"}}}}}}
}

func mustBroker(t *testing.T, s BrokerSpec) *Broker {
	t.Helper()
	b, err := NewBroker(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRegisterCutsConnectionsANewBrokerChanges(t *testing.T) {
	now := time.Now()
	node, vm := netip.MustParseAddr("10.78.8.1"), netip.MustParseAddr("10.78.8.2")
	spec := testBrokerSpec(t)
	old := mustBroker(t, spec)
	for name, tc := range map[string]struct {
		from, to *Broker
		cut      map[string]bool
	}{
		"first rules":    {nil, mustBroker(t, rulesSpec(t, "ruled.example.com")), map[string]bool{"ruled.example.com": true}},
		"replaced":       {old, mustBroker(t, rulesSpec(t, "ruled.example.com")), map[string]bool{"ruled.example.com": true, "api.example.com": true}},
		"removed":        {old, nil, map[string]bool{"api.example.com": true}},
		"renewed":        {old, mustBroker(t, spec), nil},
		"none then none": {nil, nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			r := testRegistry(&now)
			got := map[string]bool{}
			for _, host := range []string{"ruled.example.com", "api.example.com", "other.example.com"} {
				done, ok := r.track(vm, &vmConn{host: host, broker: tc.from, cut: func() { got[host] = true }})
				if !ok {
					t.Fatal("not tracked")
				}
				defer done()
			}
			// Another VM's connection, and one that has ended, are left alone.
			other, _ := r.track(vm.Next(), &vmConn{host: "ruled.example.com", cut: func() { t.Error("another VM's connection was cut") }})
			defer other()
			ended, _ := r.track(vm, &vmConn{host: "ruled.example.com", cut: func() { t.Error("an ended connection was cut") }})
			ended()
			if _, err := r.Register(node, vm, "acct", "sb-1", nil, tc.to, netip.Addr{}); err != nil {
				t.Fatal(err)
			}
			for _, host := range []string{"ruled.example.com", "api.example.com", "other.example.com"} {
				if got[host] != tc.cut[host] {
					t.Errorf("%s cut = %v, want %v", host, got[host], tc.cut[host])
				}
			}
			// One looked up before the change and tracked after it.
			if _, ok := r.track(vm, &vmConn{host: "ruled.example.com", broker: tc.from}); ok == tc.cut["ruled.example.com"] {
				t.Errorf("a connection that raced the change: tracked = %v", ok)
			}
		})
	}
}

// A connection opened before the host had rules cannot get around them, and
// one held under a removed credential stops working.
func TestANewBrokerEndsOpenConnections(t *testing.T) {
	for name, tc := range map[string]struct {
		brokered bool
		next     func(t *testing.T) *Broker
	}{
		"spliced, then ruled": {false, func(t *testing.T) *Broker { return mustBroker(t, rulesSpec(t, "plain.example.com")) }},
		"brokered, then gone": {true, func(*testing.T) *Broker { return nil }},
	} {
		t.Run(name, func(t *testing.T) {
			var p *Proxy
			client, _ := brokerHarnessWith(t, func(q *Proxy) { p = q })
			host := "plain.example.com"
			if tc.brokered {
				host = "api.example.com"
			}
			tr := client(tc.brokered, !tc.brokered).Transport.(*http.Transport)
			conn, err := tr.DialContext(t.Context(), "tcp", "")
			if err != nil {
				t.Fatal(err)
			}
			held := tlsClient(conn, tr, host)
			defer func() { _ = held.Close() }()
			br := bufio.NewReader(held)
			ask := func() error {
				_ = held.SetDeadline(time.Now().Add(5 * time.Second))
				if _, err := io.WriteString(held, "GET /x HTTP/1.1\r\nHost: "+host+"\r\n\r\n"); err != nil {
					return err
				}
				resp, err := http.ReadResponse(br, nil)
				if err != nil {
					return err
				}
				defer func() { _ = resp.Body.Close() }()
				_, err = io.Copy(io.Discard, resp.Body)
				return err
			}
			if err := ask(); err != nil {
				t.Fatalf("before: %v", err)
			}
			vm := netip.MustParseAddr("127.0.0.1")
			next := tc.next(t)
			// The harness's VM is outside every slice Register accepts.
			p.Registry.mu.Lock()
			reg := p.Registry.regs[vm]
			reg.Broker = next
			p.Registry.regs[vm] = reg
			stale := p.Registry.staleConns(vm, next, false)
			p.Registry.mu.Unlock()
			for _, c := range stale {
				c.cut()
			}
			if err := ask(); err == nil {
				t.Fatal("the open connection outlived the change")
			}
			deadline := time.Now().Add(5 * time.Second)
			for {
				p.Registry.mu.Lock()
				n := len(p.Registry.conns)
				p.Registry.mu.Unlock()
				if n == 0 {
					return
				}
				if time.Now().After(deadline) {
					t.Fatalf("%d VMs still tracked", n)
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}

func tlsClient(conn net.Conn, tr *http.Transport, host string) *tls.Conn {
	return tls.Client(conn, &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: tr.TLSClientConfig.RootCAs, ServerName: host})
}
