// adr: 20261226014200 §5 — a forward rule's request reaches only the
// customer's endpoint, signed and without credentials, and fails when the
// endpoint does.
package agentproxy

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const testForwardSecret = "hook-secret-1"

func forwardSpec(t *testing.T) BrokerSpec {
	t.Helper()
	spec := testBrokerSpec(t)
	secret := api.SandboxCredentialSecret{Group: "ci", Key: "HOOK"}
	spec.Rules = []api.SandboxRequestRule{
		{Hosts: []string{"api.example.com"}, Path: "/open", Action: api.SandboxRequestAllow},
		{Hosts: []string{"api.example.com"}, Action: api.SandboxRequestForward,
			Forward: &api.SandboxRequestForwardTo{URL: "https://hook.example.com/in?team=a", Secret: secret}}}
	spec.ForwardKeys = []ForwardKey{{Secret: secret, Value: testForwardSecret}}
	return spec
}

// forwardEndpoint is the customer's service at 198.41.0.4; dialed counts
// connections to any other address.
func forwardEndpoint(t *testing.T, h http.Handler) (opt func(*Proxy), dialed *atomic.Int64) {
	t.Helper()
	certPEM, keyPEM, err := NewSessionCA("endpoint", []string{"hook.example.com"}, time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := NewBroker(BrokerSpec{CACertPEM: certPEM, CAKeyPEM: keyPEM, Credentials: []BrokerCredential{
		{Placeholder: testPlaceholder, Value: "endpoint-unused", Hosts: []string{"hook.example.com"}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(h)
	srv.EnableHTTP2 = true
	srv.TLS = &tls.Config{GetCertificate: func(h *tls.ClientHelloInfo) (*tls.Certificate, error) { return ca.leaf(h.ServerName) }}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM([]byte(certPEM))
	dialed = &atomic.Int64{}
	return func(p *Proxy) {
		p.UpstreamRoots = roots
		p.Resolve = func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("198.41.0.4")}, nil
		}
		p.Dial = func(ctx context.Context, _ netip.Addr, dst netip.AddrPort) (net.Conn, error) {
			if dst != netip.MustParseAddrPort("198.41.0.4:443") {
				dialed.Add(1)
				return nil, net.ErrClosed
			}
			var d net.Dialer
			return d.DialContext(ctx, "tcp", srv.Listener.Addr().String())
		}
	}, dialed
}

func TestForwardRuleSendsToTheEndpoint(t *testing.T) {
	for _, port := range []uint16{443, 80} {
		scheme := map[uint16]string{443: "https", 80: "http"}[port]
		t.Run(scheme, func(t *testing.T) {
			got := make(chan *http.Request, 1)
			opt, dialed := forwardEndpoint(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				got <- r.Clone(context.Background())
				w.Header().Set("X-From", "endpoint")
				w.WriteHeader(http.StatusTeapot)
				_, _ = w.Write(append([]byte("saw "), body...))
			}))
			client, logged := brokerHarnessFor(t, forwardSpec(t), port, opt)
			req, _ := http.NewRequest(http.MethodPost, scheme+"://api.example.com/v1/a%20b?q=1", strings.NewReader("hello"))
			req.Header.Set("Authorization", "Bearer "+testPlaceholder)
			req.Header.Set(api.SandboxForwardSandboxHeader, "forged")
			req.Header.Set("Gregale-Anything", "forged")
			c := client(true, false)
			resp, err := c.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusTeapot || string(body) != "saw hello" || resp.Header.Get("X-From") != "endpoint" {
				t.Fatalf("answer = %d %q", resp.StatusCode, body)
			}
			r := <-got
			h, want := r.Header, scheme+"://api.example.com/v1/a%20b?q=1"
			if r.Method != http.MethodPost || r.Host != "hook.example.com" || r.URL.RequestURI() != "/in?team=a" {
				t.Errorf("the endpoint got %s %s%s", r.Method, r.Host, r.URL.RequestURI())
			}
			if h.Get("Authorization") != "Bearer "+testPlaceholder {
				t.Errorf("a credential's value left for the endpoint")
			}
			if h.Get(api.SandboxForwardURLHeader) != want || h.Get(api.SandboxForwardSandboxHeader) != "sb-1" || h.Get(RequestRuleHeader) != "1" ||
				h.Get("Gregale-Anything") != "" {
				t.Errorf("headers = %v", h)
			}
			if sig := api.SandboxForwardSignature(testForwardSecret, h.Get(api.SandboxForwardIDHeader), h.Get(api.SandboxForwardTimestampHeader), "sb-1",
				http.MethodPost, want); h.Get(api.SandboxForwardSignatureHeader) != sig || h.Get(api.SandboxForwardIDHeader) == "" {
				t.Errorf("signature = %q, want %q", h.Get(api.SandboxForwardSignatureHeader), sig)
			}
			if dialed.Load() != 0 {
				t.Error("the destination was dialed")
			}
			c.CloseIdleConnections()
			waitForLogged(t, logged, "forwarded_requests", 1)
		})
	}
}

func waitForLogged(t *testing.T, logged func() []map[string]any, field string, want float64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		for _, l := range logged() {
			if l[field] == want {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no connection logged %s %v: %v", field, want, logged())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestForwardRuleFailsClosed(t *testing.T) {
	stall := make(chan struct{})
	defer close(stall)
	handler := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-stall:
		case <-r.Context().Done():
		}
	})
	for name, tc := range map[string]struct {
		change func(*Proxy)
		status int
	}{
		"slow": {func(p *Proxy) { p.ForwardTimeout = 100 * time.Millisecond }, http.StatusGatewayTimeout},
		"private address": {func(p *Proxy) {
			p.Resolve = func(context.Context, string) ([]netip.Addr, error) {
				return []netip.Addr{netip.MustParseAddr("10.0.0.5")}, nil
			}
		}, http.StatusBadGateway},
		"untrusted certificate": {func(p *Proxy) { p.UpstreamRoots = x509.NewCertPool() }, http.StatusBadGateway},
	} {
		t.Run(name, func(t *testing.T) {
			opt, dialed := forwardEndpoint(t, handler)
			client, logged := brokerHarnessFor(t, forwardSpec(t), 443, opt, tc.change)
			c := client(true, false)
			resp, err := c.Get("https://api.example.com/x")
			if err != nil {
				t.Fatal(err)
			}
			var prob api.Problem
			_ = json.NewDecoder(resp.Body).Decode(&prob)
			resp.Body.Close()
			if resp.StatusCode != tc.status || prob.Code != api.CodeSandboxRequestForwardFailed || resp.Header.Get(RequestRuleHeader) != "1" {
				t.Errorf("answer = %d %+v", resp.StatusCode, prob)
			}
			if dialed.Load() != 0 {
				t.Error("something but the endpoint was dialed")
			}
			c.CloseIdleConnections()
			waitForLogged(t, logged, "forward_failed_requests", 1)
		})
	}
}

func TestForwardRuleNeedsItsSecret(t *testing.T) {
	spec := forwardSpec(t)
	spec.ForwardKeys = nil
	if _, err := NewBroker(spec, nil); err == nil {
		t.Error("a forward rule without its secret was accepted")
	}
	spec.ForwardKeys = []ForwardKey{{Secret: spec.Rules[1].Forward.Secret, Value: "short"}}
	if _, err := NewBroker(spec, nil); err == nil {
		t.Error("a short secret was accepted")
	}
}
