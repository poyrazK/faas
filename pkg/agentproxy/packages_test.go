package agentproxy

// adr: 20270101150000 — package rules on a brokered connection, over real TLS.

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/packagefirewall"
)

// withPackages gives the spec rules and a CA for the registries too; keep is
// whether its credentials stay.
func withPackages(t *testing.T, policy packagefirewall.Policy, keep bool) func(*BrokerSpec) {
	return func(s *BrokerSpec) {
		cert, key, err := NewSessionCA("sb-1", append([]string{"api.example.com", "*.svc.example.net"}, packagefirewall.Hosts()...), time.Now(), time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		s.CACertPEM, s.CAKeyPEM, s.Packages = cert, key, &policy
		if !keep {
			s.Credentials = nil
		}
		s.Credentials = append([]BrokerCredential{PackageRulesMarker()}, s.Credentials...)
	}
}

// registry stands in for every registry host.
func packageRegistry(t *testing.T) func(*Proxy) {
	t.Helper()
	cert, key, err := NewSessionCA("registry", packagefirewall.Hosts(), time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := NewBroker(BrokerSpec{CACertPEM: cert, CAKeyPEM: key, Credentials: []BrokerCredential{
		{Placeholder: testPlaceholder, Value: "upstream-unused", Hosts: []string{"pypi.org"}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Seen-Auth", r.Header.Get("Authorization"))
		if r.URL.Path == "/good" {
			_, _ = io.WriteString(w, `{"dist-tags":{"latest":"1.1.0"},"versions":{"1.0.0":{},"1.1.0":{}},"time":{"1.0.0":"2020-01-01T00:00:00Z","1.1.0":"`+
				time.Now().UTC().Format(time.RFC3339)+`"}}`)
			return
		}
		w.Header().Set("Last-Modified", "Wed, 01 Jan 2020 00:00:00 GMT")
		_, _ = io.WriteString(w, "file")
	}))
	srv.EnableHTTP2 = true
	srv.TLS = &tls.Config{GetCertificate: func(h *tls.ClientHelloInfo) (*tls.Certificate, error) { return ca.leaf(h.ServerName) }}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM([]byte(cert))
	return func(p *Proxy) {
		p.UpstreamRoots = roots
		p.Dial = func(ctx context.Context, _ netip.Addr, _ netip.AddrPort) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", srv.Listener.Addr().String())
		}
		list := packagefirewall.NewList([]packagefirewall.Advisory{{ID: "MAL-2026-1", Packages: []packagefirewall.Affected{
			{Ecosystem: packagefirewall.NPM, Name: "evil", All: true}}}}, time.Now())
		p.Malware = func() *packagefirewall.List { return list }
		p.PackageMemory = packagefirewall.NewBudget(8<<20, 4<<20)
	}
}

func fetch(t *testing.T, c *http.Client, url string) (int, string, http.Header) {
	t.Helper()
	resp, err := c.Get(url)
	if err != nil {
		t.Fatalf("%s: %v", url, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(b), resp.Header
}

func TestPackageRulesOnTheWire(t *testing.T) {
	metrics := prometheus.NewRegistry()
	var proxy *Proxy
	registry := packageRegistry(t)
	// No credentials: the rules alone make the proxy read the registries.
	client, logged := brokerHarnessWith(t, func(p *Proxy) {
		registry(p)
		p.Metrics, proxy = NewMetrics(metrics, p.Registry), p
	}, withPackages(t, packagefirewall.Policy{Malware: packagefirewall.Block, MinAgeDays: 3}, false))
	c := client(true, false)
	if code, body, _ := fetch(t, c, "https://registry.npmjs.org/evil/-/evil-1.0.0.tgz"); code != http.StatusForbidden || !strings.Contains(body, "MAL-2026-1") {
		t.Errorf("malware: %d %s", code, body)
	}
	if code, body, _ := fetch(t, c, "https://registry.npmjs.org/good"); code != http.StatusOK || strings.Contains(body, `"1.1.0"`) || !strings.Contains(body, `"latest":"1.0.0"`) {
		t.Errorf("index: %d %s", code, body)
	}
	if code, body, _ := fetch(t, c, "https://files.pythonhosted.org/packages/a/good-1.0.tar.gz"); code != http.StatusOK || body != "file" {
		t.Errorf("a good file: %d %s", code, body)
	}
	if proxy.PackageMemory.Used() != 0 {
		t.Errorf("%d bytes still held", proxy.PackageMemory.Used())
	}
	for _, w := range []struct {
		action, reason string
	}{{"blocked", "malware"}, {"hidden", "too_new"}} {
		if n := testutil.ToFloat64(proxy.Metrics.packages.WithLabelValues("npm", w.action, w.reason)); n != 1 {
			t.Errorf("%s %s counted %v", w.action, w.reason, n)
		}
	}
	if !slices.ContainsFunc(logged(), func(m map[string]any) bool {
		return m["msg"] == PackageLogMessage && m["action"] == "blocked" && m["package"] == "evil" && m["sandbox_id"] == "sb-1"
	}) {
		t.Errorf("no log line: %v", logged())
	}
}

// A list loaded while a connection is open counts for its next request, and
// checks made without one are counted.
func TestMalwareListChangesUnderAnOpenConnection(t *testing.T) {
	var proxy *Proxy
	var list atomic.Pointer[packagefirewall.List]
	registry := packageRegistry(t)
	client, _ := brokerHarnessWith(t, func(p *Proxy) {
		registry(p)
		p.Malware, p.Metrics, proxy = list.Load, NewMetrics(prometheus.NewRegistry(), p.Registry), p
	}, withPackages(t, packagefirewall.Policy{Malware: packagefirewall.Block}, false))
	c := client(true, false)
	get := func() (code int, reused bool) {
		ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) { reused = i.Reused }})
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://registry.npmjs.org/late/-/late-1.0.0.tgz", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode, reused
	}
	if code, _ := get(); code != http.StatusOK || testutil.ToFloat64(proxy.Metrics.unlisted) != 1 {
		t.Errorf("without a list: %d, %v counted", code, testutil.ToFloat64(proxy.Metrics.unlisted))
	}
	list.Store(packagefirewall.NewList([]packagefirewall.Advisory{{ID: "MAL-2027-1", Packages: []packagefirewall.Affected{
		{Ecosystem: packagefirewall.NPM, Name: "late", All: true}}}}, time.Now()))
	if code, reused := get(); code != http.StatusForbidden || !reused || testutil.ToFloat64(proxy.Metrics.unlisted) != 1 {
		t.Errorf("with the new list: %d, same connection %t", code, reused)
	}
}

func TestPackageRulesReportOnly(t *testing.T) {
	client, logged := brokerHarnessWith(t, packageRegistry(t), withPackages(t, packagefirewall.Policy{Malware: packagefirewall.Report}, false))
	if code, body, _ := fetch(t, client(true, false), "https://registry.npmjs.org/evil/-/evil-1.0.0.tgz"); code != http.StatusOK || body != "file" {
		t.Errorf("report mode: %d %s", code, body)
	}
	if !slices.ContainsFunc(logged(), func(m map[string]any) bool { return m["msg"] == PackageLogMessage && m["action"] == "reported" }) {
		t.Errorf("no log line: %v", logged())
	}
}

// An npm token still goes with a read the rules let through, and never with
// one they stop.
func TestPackageRulesBesideAnNPMToken(t *testing.T) {
	client, _ := brokerHarnessWith(t, packageRegistry(t), func(s *BrokerSpec) {
		s.Credentials = append([]BrokerCredential{RequestRulesMarker()}, s.Credentials...)
		s.Credentials = append(s.Credentials, BrokerCredential{Placeholder: "gregale_ph_" + strings.Repeat("c", 32), Value: "npm_0123456789",
			Hosts: []string{"registry.npmjs.org"}, Use: api.SandboxCredentialUseNPM})
		withPackages(t, packagefirewall.Policy{Malware: packagefirewall.Block}, true)(s)
	})
	c := client(true, false)
	if code, _, h := fetch(t, c, "https://registry.npmjs.org/fine/-/fine-1.0.0.tgz"); code != http.StatusOK || h.Get("X-Seen-Auth") == "" ||
		strings.Contains(h.Get("X-Seen-Auth"), "npm_") {
		t.Errorf("%d %v", code, h)
	}
	if code, _, h := fetch(t, c, "https://registry.npmjs.org/evil"); code != http.StatusForbidden || h.Get("X-Seen-Auth") != "" {
		t.Errorf("%d %v", code, h)
	}
}

func TestPackageRulesSpec(t *testing.T) {
	policy := packagefirewall.Policy{Malware: packagefirewall.Block}
	for name, mutate := range map[string]func(*BrokerSpec){
		"no marker":      func(s *BrokerSpec) { withPackages(t, policy, true)(s); s.Credentials = s.Credentials[1:] },
		"a marker alone": func(s *BrokerSpec) { withPackages(t, policy, true)(s); s.Packages = nil },
		"a marker twice": func(s *BrokerSpec) {
			withPackages(t, policy, true)(s)
			s.Credentials = append([]BrokerCredential{PackageRulesMarker()}, s.Credentials...)
		},
		"a CA without the registries": func(s *BrokerSpec) {
			s.Packages, s.Credentials = &policy, append([]BrokerCredential{PackageRulesMarker()}, s.Credentials...)
		},
		"a bad policy": withPackages(t, packagefirewall.Policy{Malware: "maybe"}, true),
	} {
		spec := testBrokerSpec(t)
		mutate(&spec)
		if _, err := NewBroker(spec, nil); !errors.Is(err, ErrBadBroker) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for mode, guarded := range map[packagefirewall.Mode]bool{packagefirewall.Block: true, packagefirewall.Report: false} {
		b := rulesBroker(t, withPackages(t, packagefirewall.Policy{Malware: mode}, false))
		if !b.Brokers("pypi.org") || b.Brokers("example.org") || b.Guards("pypi.org") != guarded {
			t.Errorf("%s: brokers %t, guards %t", mode, b.Brokers("pypi.org"), b.Guards("pypi.org"))
		}
	}
	if b := rulesBroker(t, withPackages(t, packagefirewall.Policy{Malware: packagefirewall.Off}, false)); b.Brokers("pypi.org") {
		t.Error("no rules, but the registries' TLS is terminated")
	}
}

// The rules reach the gateway, its successor in a hand-off, and a gateway
// that ignores them is refused.
func TestPackageRulesTravel(t *testing.T) {
	reg := NewRegistry(Slices{Tunnel: netip.MustParsePrefix("10.78.0.0/16"), NodePrefix: 22}, time.Minute, nil)
	h := Handler(reg, nil)
	ignores := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ignores && r.Method == http.MethodPut {
			_, _ = io.WriteString(w, `{"addr":"10.78.8.2"}`)
			return
		}
		r.RemoteAddr = "10.78.8.1:40000"
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()
	c, err := NewClient(srv.URL, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	spec, vm := testBrokerSpec(t), netip.MustParseAddr("10.78.8.2")
	withPackages(t, packagefirewall.Policy{Malware: packagefirewall.Block}, false)(&spec)
	if err := c.Register(t.Context(), vm, "acct", "sb-1", "", &spec, netip.Addr{}, false); err != nil {
		t.Fatal(err)
	}
	next := NewRegistry(Slices{Tunnel: netip.MustParsePrefix("10.78.0.0/16"), NodePrefix: 22}, time.Minute, nil)
	if n := next.adopt(reg.handoffState()); n != 1 {
		t.Fatalf("adopted %d", n)
	}
	if got, ok := next.Lookup(vm); !ok || !got.Broker.Guards("registry.npmjs.org") {
		t.Errorf("the successor lost the rules: %+v", got)
	}
	ignores = true
	if err := c.Register(t.Context(), vm, "acct", "sb-1", "", &spec, netip.Addr{}, false); !errors.Is(err, ErrBrokerIgnored) {
		t.Errorf("a gateway that ignores the rules: %v", err)
	}
}
