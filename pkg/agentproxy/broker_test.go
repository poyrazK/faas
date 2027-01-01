// adr: 20261208174206 §3 — for a brokered host the proxy terminates TLS
// with the session CA's leaf, swaps placeholders only in Authorization
// (Basic included), named headers and named query parameters, refuses a
// request whose host is not the connection's, scrubs echoed values from
// response headers, and splices every other host as before.
package agentproxy

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	testPlaceholder  = "gregale_ph_abcdefghijklmnopqrstuvwxyz234567"
	testPlaceholder2 = "gregale_ph_bbcdefghijklmnopqrstuvwxyz234567"
	testValue        = "ghp_realSecretValue123"
	testValue2       = "sk-other-real"
)

func testBrokerSpec(t *testing.T) BrokerSpec {
	t.Helper()
	cert, key, err := NewSessionCA("sb-1", []string{"api.example.com", "*.svc.example.net"}, time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return BrokerSpec{CACertPEM: cert, CAKeyPEM: key, Credentials: []BrokerCredential{
		{Placeholder: testPlaceholder, Value: testValue, Hosts: []string{"api.example.com"}, Headers: []string{"x-api-key"}, Query: []string{"key"}},
		{Placeholder: testPlaceholder2, Value: testValue2, Hosts: []string{"*.svc.example.net"}},
	}}
}

func TestNewBrokerRefusesWhatVmmdShouldNeverSend(t *testing.T) {
	good := testBrokerSpec(t)
	if _, err := NewBroker(good, nil); err != nil {
		t.Fatal(err)
	}
	other, _, err := NewSessionCA("sb-2", []string{"api.example.com"}, time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*BrokerSpec){
		"no credentials":       func(s *BrokerSpec) { s.Credentials = nil },
		"bad placeholder":      func(s *BrokerSpec) { s.Credentials[0].Placeholder = "ph" },
		"repeated placeholder": func(s *BrokerSpec) { s.Credentials[1].Placeholder = testPlaceholder },
		"value with CRLF":      func(s *BrokerSpec) { s.Credentials[0].Value = "a\r\nX-Evil: 1" },
		"empty value":          func(s *BrokerSpec) { s.Credentials[0].Value = "" },
		"value with a tab":     func(s *BrokerSpec) { s.Credentials[0].Value = "a\tb" },
		"non-ASCII value":      func(s *BrokerSpec) { s.Credentials[0].Value = "tökén" },
		"no hosts":             func(s *BrokerSpec) { s.Credentials[0].Hosts = nil },
		"single label host":    func(s *BrokerSpec) { s.Credentials[0].Hosts = []string{"localhost"} },
		"address host":         func(s *BrokerSpec) { s.Credentials[0].Hosts = []string{"10.0.0.1"} },
		"upper-case host":      func(s *BrokerSpec) { s.Credentials[0].Hosts = []string{"API.example.com"} },
		"bad header name":      func(s *BrokerSpec) { s.Credentials[0].Headers = []string{"x key"} },
		"bad query name":       func(s *BrokerSpec) { s.Credentials[0].Query = []string{"a&b"} },
		"key of another CA":    func(s *BrokerSpec) { s.CACertPEM = other },
		"no CA":                func(s *BrokerSpec) { s.CACertPEM, s.CAKeyPEM = "", "" },
	} {
		spec := testBrokerSpec(t)
		spec.CAKeyPEM = good.CAKeyPEM
		spec.CACertPEM = good.CACertPEM
		mutate(&spec)
		if _, err := NewBroker(spec, nil); !errors.Is(err, ErrBadBroker) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestBrokerRewriteSwapsOnlyWhereTheCredentialAllows(t *testing.T) {
	b, err := NewBroker(testBrokerSpec(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "https://api.example.com/x?key="+testPlaceholder+"&other="+testPlaceholder+"&k%65y=1", nil)
	req.Header.Set("Authorization", "Bearer "+testPlaceholder)
	req.Header.Set("X-Api-Key", testPlaceholder)
	req.Header.Set("X-Other", testPlaceholder)
	req.Header.Set("Cookie", "a="+testPlaceholder2)
	n, used := rewrite(req, b.credentialsFor("api.example.com"))
	if n != 3 || len(used) == 0 {
		t.Fatalf("swaps = %d, used = %d", n, len(used))
	}
	if got := req.Header.Get("Authorization"); got != "Bearer "+testValue {
		t.Errorf("Authorization = %q", got)
	}
	if got := req.Header.Get("X-Api-Key"); got != testValue {
		t.Errorf("X-Api-Key = %q", got)
	}
	if got := req.Header.Get("X-Other"); got != testPlaceholder {
		t.Errorf("an unnamed header was swapped: %q", got)
	}
	if got := req.Header.Get("Cookie"); got != "a="+testPlaceholder2 {
		t.Errorf("another credential's placeholder was swapped: %q", got)
	}
	if want := "key=" + testValue + "&other=" + testPlaceholder + "&k%65y=1"; req.URL.RawQuery != want {
		t.Errorf("query = %q, want %q", req.URL.RawQuery, want)
	}

	// git over HTTPS: Basic x-access-token:<placeholder>.
	req = httptest.NewRequest(http.MethodGet, "https://api.example.com/", nil)
	req.SetBasicAuth("x-access-token", testPlaceholder)
	if n, _ := rewrite(req, b.credentialsFor("api.example.com")); n != 1 {
		t.Fatalf("basic swaps = %d", n)
	}
	if u, p, ok := req.BasicAuth(); !ok || u != "x-access-token" || p != testValue {
		t.Errorf("basic = %q %q %v", u, p, ok)
	}

	// Another host: nothing moves.
	req = httptest.NewRequest(http.MethodGet, "https://evil.example.org/", nil)
	req.Header.Set("Authorization", "Bearer "+testPlaceholder)
	if n, _ := rewrite(req, b.credentialsFor("evil.example.org")); n != 0 || req.Header.Get("Authorization") != "Bearer "+testPlaceholder {
		t.Errorf("another host swapped %d: %q", n, req.Header.Get("Authorization"))
	}
	// A *. host matches below its parent only.
	if !b.Brokers("a.svc.example.net") || b.Brokers("svc.example.net") || b.Brokers("xsvc.example.net") {
		t.Error("wildcard matching is wrong")
	}
}

// brokerHarness runs the proxy for one registered VM whose session brokers
// testBrokerSpec, in front of an HTTPS upstream that answers what it saw.
func brokerHarness(t *testing.T, mutate ...func(*BrokerSpec)) (client func(trustSession, trustUpstream bool) *http.Client, logged func() []map[string]any) {
	t.Helper()
	return brokerHarnessWith(t, func(*Proxy) {}, mutate...)
}

// brokerHarnessWith is brokerHarness with a change to its proxy.
func brokerHarnessWith(t *testing.T, tweak func(*Proxy), mutate ...func(*BrokerSpec)) (client func(trustSession, trustUpstream bool) *http.Client, logged func() []map[string]any) {
	t.Helper()
	spec := testBrokerSpec(t)
	for _, m := range mutate {
		m(&spec)
	}
	broker, err := NewBroker(spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The "public" upstream has its own CA.
	upCertPEM, upKeyPEM, err := NewSessionCA("upstream", []string{"*.example.com", "*.svc.example.net"}, time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	upCA, err := NewBroker(BrokerSpec{CACertPEM: upCertPEM, CAKeyPEM: upKeyPEM, Credentials: []BrokerCredential{
		{Placeholder: testPlaceholder, Value: "upstream-unused", Hosts: []string{"*.example.com"}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Echo", r.Header.Get("Authorization"))
		w.Header().Set("Trailer", "X-Echo-Trailer")
		_ = json.NewEncoder(w).Encode(map[string]any{"host": r.Host, "auth": r.Header.Get("Authorization"),
			"api_key": r.Header.Get("X-Api-Key"), "query": r.URL.RawQuery, "proto": r.Proto,
			"path": r.URL.EscapedPath(), "fwd_sig": r.Header.Get(ForwardSignatureHeader), "fwd_id": r.Header.Get(ForwardIDHeader),
			"fwd_time": r.Header.Get(ForwardTimestampHeader), "fwd_url": r.Header.Get(ForwardURLHeader), "fwd_auth": r.Header.Get("Gregale-Forward-Authorization"), "fwd_host": r.Header.Get(ForwardHostHeader),
			"fwd_sandbox": r.Header.Get(ForwardSandboxHeader), "fwd_other": r.Header.Get("Gregale-Forward-Other"),
			"fwd_underscore": strings.Join(slices.Concat(r.Header["Gregale_Forward_Sandbox_Id"], r.Header["Gregale_forward_sandbox_id"]), ",")})
		// A trailer echoes it too, after the body.
		w.Header().Set("X-Echo-Trailer", r.Header.Get("Authorization"))
	}))
	upstream.EnableHTTP2 = true
	upstream.TLS = &tls.Config{GetCertificate: func(h *tls.ClientHelloInfo) (*tls.Certificate, error) { return upCA.leaf(h.ServerName) }}
	upstream.StartTLS()
	t.Cleanup(upstream.Close)
	upRoots := x509.NewCertPool()
	upRoots.AppendCertsFromPEM([]byte(upCertPEM))
	sessionRoots := x509.NewCertPool()
	sessionRoots.AppendCertsFromPEM([]byte(spec.CACertPEM))

	now := time.Now()
	registry := testRegistry(&now)
	vm := netip.MustParseAddr("127.0.0.1")
	registry.regs[vm] = Registration{Addr: vm, Node: netip.MustParseAddr("10.78.8.1"), AccountID: "acct", SandboxID: "sb-1",
		Expires: now.Add(time.Hour), Broker: broker}
	logBuf := &lockedBuffer{}
	upAddr := upstream.Listener.Addr().String()
	p := &Proxy{Registry: registry, Blocklist: &Blocklist{}, Addresses: []netip.Addr{vm},
		OriginalDestination: func(net.Conn) (netip.AddrPort, error) { return netip.MustParseAddrPort("93.184.216.34:443"), nil },
		Dial: func(ctx context.Context, _ netip.Addr, _ netip.AddrPort) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", upAddr)
		},
		Resolve: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("93.184.216.35")}, nil
		},
		PeekTimeout: 2 * time.Second, UpstreamRoots: upRoots, ConnLog: slog.New(slog.NewJSONHandler(logBuf, nil))}
	tweak(p)
	p.Configure(Caps{PerVM: 16, PerAccountDomain: 16, PerDomainFleet: 16})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = p.Serve(ctx, ln) }()
	client = func(trustSession, trustUpstream bool) *http.Client {
		roots := x509.NewCertPool()
		if trustSession {
			roots.AppendCertsFromPEM([]byte(spec.CACertPEM))
		}
		if trustUpstream {
			roots.AppendCertsFromPEM([]byte(upCertPEM))
		}
		tr := &http.Transport{ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{RootCAs: roots},
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "tcp", ln.Addr().String())
			}}
		t.Cleanup(tr.CloseIdleConnections)
		return &http.Client{Transport: tr, Timeout: 5 * time.Second}
	}
	logged = func() []map[string]any {
		var out []map[string]any
		for _, line := range strings.Split(strings.TrimSpace(logBuf.String()), "\n") {
			if line == "" {
				continue
			}
			var m map[string]any
			if err := json.Unmarshal([]byte(line), &m); err != nil {
				t.Fatalf("log line %q: %v", line, err)
			}
			out = append(out, m)
		}
		return out
	}
	return client, logged
}

func getEcho(t *testing.T, c *http.Client, req *http.Request) (map[string]string, *http.Response) {
	t.Helper()
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("%s: %v", req.URL, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var out map[string]string
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("body %q: %v", body, err)
		}
	}
	return out, resp
}

func TestBrokeredConnectionSwapsOnTheWayOut(t *testing.T) {
	client, logged := brokerHarness(t)
	c := client(true, false)

	req, _ := http.NewRequest(http.MethodGet, "https://api.example.com/repos?key="+testPlaceholder, nil)
	req.Header.Set("Authorization", "Bearer "+testPlaceholder)
	req.Header.Set("X-Api-Key", testPlaceholder)
	got, resp := getEcho(t, c, req) //nolint:bodyclose // getEcho closes the response body.
	if resp.StatusCode != http.StatusOK || resp.ProtoMajor != 2 {
		t.Fatalf("status %d proto %s", resp.StatusCode, resp.Proto)
	}
	if got["auth"] != "Bearer "+testValue || got["api_key"] != testValue || got["query"] != "key="+testValue ||
		got["host"] != "api.example.com" || got["proto"] != "HTTP/2.0" {
		t.Errorf("upstream saw %v", got)
	}
	if echo := resp.Header.Get("X-Echo"); echo != "Bearer "+testPlaceholder {
		t.Errorf("the response header echoed the value: %q", echo)
	}
	if echo := resp.Trailer.Get("X-Echo-Trailer"); echo != "Bearer "+testPlaceholder {
		t.Errorf("the response trailer echoed the value: %q", echo)
	}

	// Domain fronting: Host names another host than the SNI.
	req, _ = http.NewRequest(http.MethodGet, "https://api.example.com/", nil)
	req.Host = "evil.example.com"
	req.Header.Set("Authorization", "Bearer "+testPlaceholder)
	if _, resp := getEcho(t, c, req); resp.StatusCode != http.StatusMisdirectedRequest { //nolint:bodyclose // getEcho closes the response body.
		t.Errorf("fronted request = %d", resp.StatusCode)
	}

	// A host without a credential is spliced: the session CA is not used,
	// and the placeholder goes out as it is.
	plain := client(false, true)
	req, _ = http.NewRequest(http.MethodGet, "https://www.example.com/", nil)
	req.Header.Set("Authorization", "Bearer "+testPlaceholder)
	if got, resp := getEcho(t, plain, req); resp.StatusCode != http.StatusOK || got["auth"] != "Bearer "+testPlaceholder { //nolint:bodyclose // getEcho closes the response body.
		t.Errorf("spliced host: %d %v", resp.StatusCode, got)
	}

	// A client that does not trust the session CA cannot reach a brokered
	// host at all.
	req, _ = http.NewRequest(http.MethodGet, "https://api.example.com/", nil)
	if resp, err := plain.Do(req); err == nil {
		resp.Body.Close()
		t.Error("a client without the session CA reached a brokered host")
	}

	c.CloseIdleConnections()
	plain.CloseIdleConnections()
	var lines []map[string]any
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if lines = logged(); len(lines) >= 3 {
			break
		}
	}
	var brokered, spliced, tlsRefused int
	for _, l := range lines {
		switch {
		case l["outcome"] == OutcomeBrokerTLS:
			tlsRefused++
		case l["brokered"] == true && l["outcome"] == OutcomeAccepted:
			brokered++
			if l["swaps"] != float64(3) {
				t.Errorf("swaps = %v", l["swaps"])
			}
			if s, _ := json.Marshal(l); strings.Contains(string(s), testValue) || strings.Contains(string(s), testPlaceholder) {
				t.Errorf("the log line holds a value or placeholder: %s", s)
			}
		case l["outcome"] == OutcomeAccepted:
			spliced++
		}
	}
	if brokered != 1 || spliced != 1 || tlsRefused != 1 {
		t.Errorf("brokered %d spliced %d refused %d: %v", brokered, spliced, tlsRefused, lines)
	}
}

func TestBrokeredBasicAuthAndWildcardHosts(t *testing.T) {
	client, _ := brokerHarness(t)
	c := client(true, false)
	req, _ := http.NewRequest(http.MethodGet, "https://api.example.com/info/refs", nil)
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("x-access-token:"+testPlaceholder)))
	got, _ := getEcho(t, c, req) //nolint:bodyclose // getEcho closes the response body.
	if got["auth"] != "Basic "+base64.StdEncoding.EncodeToString([]byte("x-access-token:"+testValue)) {
		t.Errorf("basic = %q", got["auth"])
	}
	req, _ = http.NewRequest(http.MethodGet, "https://a.svc.example.net/", nil)
	req.Header.Set("Authorization", "Bearer "+testPlaceholder2+" "+testPlaceholder)
	got, _ = getEcho(t, c, req) //nolint:bodyclose // getEcho closes the response body.
	// Only the credential for this host is swapped.
	if got["auth"] != "Bearer "+testValue2+" "+testPlaceholder {
		t.Errorf("wildcard = %q", got["auth"])
	}
}

// adr: 20261208174206 §3 — a response header that repeats a value in
// another form (a redirect's query, a Basic token) gets the placeholder
// back, and short values cannot exist to clobber unrelated headers.
func TestScrubResponseCatchesEncodedForms(t *testing.T) {
	spec := testBrokerSpec(t)
	spec.Credentials[0].Value = "ab/cd+ef=="
	b, err := NewBroker(spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "https://api.example.com/v1?key="+testPlaceholder, nil)
	req.SetBasicAuth("x-access-token", testPlaceholder)
	_, used := rewrite(req, b.credentialsFor("api.example.com"))
	h := http.Header{}
	h.Set("Location", "https://api.example.com/v1/?"+req.URL.RawQuery)
	h.Set("X-Path", "/keys/"+url.PathEscape("ab/cd+ef=="))
	h.Set("Www-Authenticate", "echo "+req.Header.Get("Authorization"))
	h.Set("Content-Length", "1042")
	scrubResponse(h, used)
	for name, vals := range h {
		for _, v := range vals {
			if strings.Contains(v, "ab/cd") || strings.Contains(v, "ab%2Fcd") {
				t.Errorf("%s still carries the value: %q", name, v)
			}
		}
	}
	if got := h.Get("Location"); !strings.Contains(got, "key="+testPlaceholder) {
		t.Errorf("Location = %q", got)
	}
	if h.Get("Content-Length") != "1042" {
		t.Errorf("an unrelated header changed: %q", h.Get("Content-Length"))
	}
	spec.Credentials[0].Value = "42"
	if _, err := NewBroker(spec, nil); err == nil {
		t.Fatal("a two-byte value would rewrite every header holding those digits")
	}
}

// adr: 20261208174206 §5 — a fork chain can outlive its source's CA: past
// NotAfter the broker refuses, and issues no leaf.
func TestBrokerRefusesAnExpiredCA(t *testing.T) {
	spec := testBrokerSpec(t)
	later := time.Now().Add(2 * time.Hour) // the CA is valid an hour
	if _, err := NewBroker(spec, func() time.Time { return later }); !errors.Is(err, ErrBrokerCAExpired) {
		t.Fatalf("NewBroker past the CA = %v", err)
	}
	now := time.Now()
	br, err := NewBroker(spec, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	now = later
	if _, err := br.leaf("api.example.com"); !errors.Is(err, ErrBrokerCAExpired) {
		t.Fatalf("leaf past the CA = %v", err)
	}
}

// A renewal with the same broker keeps its certificates; a new spec gets a
// new broker.
func TestRenewalKeepsTheBroker(t *testing.T) {
	now := time.Now()
	reg := testRegistry(&now)
	spec := testBrokerSpec(t)
	node, addr := netip.MustParseAddr("10.78.8.1"), netip.MustParseAddr("10.78.8.2")
	register := func(s BrokerSpec) *Broker {
		t.Helper()
		b, err := NewBroker(s, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := reg.Register(node, addr, "acct", "sb-1", nil, b, netip.Addr{})
		if err != nil {
			t.Fatal(err)
		}
		return got.Broker
	}
	first := register(spec)
	if second := register(spec); second != first {
		t.Fatal("a renewal with the same broker replaced it")
	}
	spec.Credentials[0].Value = "another-value"
	if third := register(spec); third == first {
		t.Fatal("a changed broker kept the old one")
	}
}

// A *. host must not let a guest grow the proxy's certificates without
// bound: one key signs every leaf, and the cache keeps at most
// AgentEgressBrokerLeavesMax of them.
func TestBrokerLeafCacheIsBounded(t *testing.T) {
	b, err := NewBroker(testBrokerSpec(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	var key any
	for i := range api.AgentEgressBrokerLeavesMax * 3 {
		c, err := b.leaf(fmt.Sprintf("n%d.svc.example.net", i))
		if err != nil {
			t.Fatal(err)
		}
		if key == nil {
			key = c.PrivateKey
		} else if c.PrivateKey != key {
			t.Fatal("a leaf has its own key")
		}
	}
	if n := len(b.leaves); n > api.AgentEgressBrokerLeavesMax {
		t.Fatalf("%d cached leaves, want at most %d", n, api.AgentEgressBrokerLeavesMax)
	}
}

func TestRegistrationAPICarriesTheBroker(t *testing.T) {
	now := time.Now()
	reg := testRegistry(&now)
	srv := httptest.NewServer(Handler(reg, nil))
	defer srv.Close()
	spec := testBrokerSpec(t)
	body, _ := json.Marshal(RegistrationRequest{AccountID: "acct", SandboxID: "sb-1", Broker: &spec})
	req, _ := http.NewRequest(http.MethodPut, srv.URL+"/v1/registrations/10.78.8.9", strings.NewReader(string(body)))
	// httptest's client comes from 127.0.0.1, which is no node: drive the
	// registry directly for the slice check and the handler for parsing.
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("a non-node registered: %d", resp.StatusCode)
	}
	bad := spec
	bad.Credentials = []BrokerCredential{{Placeholder: "x", Value: "v", Hosts: []string{"a.example.com"}}}
	body, _ = json.Marshal(RegistrationRequest{AccountID: "acct", SandboxID: "sb-1", Broker: &bad})
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPut, "/v1/registrations/10.78.8.9", strings.NewReader(string(body)))
	r.RemoteAddr = "10.78.8.1:4000"
	Handler(reg, nil).ServeHTTP(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("a bad broker = %d %s", rec.Code, rec.Body)
	}
	body, _ = json.Marshal(RegistrationRequest{AccountID: "acct", SandboxID: "sb-1", Broker: &spec})
	rec = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPut, "/v1/registrations/10.78.8.9", strings.NewReader(string(body)))
	r.RemoteAddr = "10.78.8.1:4000"
	Handler(reg, nil).ServeHTTP(rec, r)
	var got RegistrationResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got.Brokered != 2 {
		t.Fatalf("register = %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), testValue) || strings.Contains(rec.Body.String(), "PRIVATE KEY") {
		t.Fatal("the response carried a value or the CA key")
	}
	if stored, ok := reg.Lookup(netip.MustParseAddr("10.78.8.9")); !ok || !stored.Broker.Brokers("api.example.com") {
		t.Fatal("the registry holds no broker")
	}
}

func TestClientRefusesAGatewayThatIgnoresTheBroker(t *testing.T) {
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			_ = json.NewEncoder(w).Encode(RegistrationResponse{Addr: "10.78.8.9", AccountID: "acct", SandboxID: "sb-1"})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer old.Close()
	c, err := NewClient("http://"+old.Listener.Addr().String(), old.Client())
	if err != nil {
		t.Fatal(err)
	}
	spec := testBrokerSpec(t)
	if err := c.Register(t.Context(), netip.MustParseAddr("10.78.8.9"), "acct", "sb-1", "", &spec, netip.Addr{}, false); !errors.Is(err, ErrBrokerIgnored) {
		t.Fatalf("err = %v", err)
	}
}

// The client and the gateway's own API agree on a set with the request rules
// marker: the gateway does not count it as a credential.
func TestClientRegistersRequestRules(t *testing.T) {
	reg := NewRegistry(Slices{Tunnel: netip.MustParsePrefix("10.78.0.0/16"), NodePrefix: 22}, time.Minute, nil)
	h := Handler(reg, nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = "10.78.8.1:40000"
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()
	c, err := NewClient(srv.URL, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	spec, vm := testBrokerSpec(t), netip.MustParseAddr("10.78.8.2")
	hostRules(api.SandboxCredentialRule{Methods: []string{"GET"}})(&spec)
	if err := c.Register(t.Context(), vm, "acct", "sb-1", "", &spec, netip.Addr{}, false); err != nil {
		t.Fatalf("a session with request rules did not register: %v", err)
	}
	if got, ok := reg.Lookup(vm); !ok || got.Broker == nil || !got.Broker.Guards("api.example.com") {
		t.Fatalf("registration = %+v, %v", got, ok)
	}
}

func TestSessionCAIsNameConstrained(t *testing.T) {
	certPEM, keyPEM, err := NewSessionCA("sb-1", []string{"api.example.com"}, time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewBroker(BrokerSpec{CACertPEM: certPEM, CAKeyPEM: keyPEM, Credentials: []BrokerCredential{
		{Placeholder: testPlaceholder, Value: "value-0001", Hosts: []string{"api.example.com"}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM([]byte(certPEM))
	for host, ok := range map[string]bool{"api.example.com": true, "www.google.com": false} {
		leaf, err := b.leaf(host)
		if err != nil {
			t.Fatal(err)
		}
		_, err = leaf.Leaf.Verify(x509.VerifyOptions{DNSName: host, Roots: roots})
		if (err == nil) != ok {
			t.Errorf("%s: verify err = %v", host, err)
		}
	}
	if h, err := CASPKIHash(certPEM); err != nil || len(h) != 44 {
		t.Errorf("spki = %q %v", h, err)
	}
}
