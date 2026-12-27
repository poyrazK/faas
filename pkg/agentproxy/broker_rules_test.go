package agentproxy

// adr: 20261224200000 §3, §4, §6 — a guarded host's request goes out only
// when a rule allows it, npm tokens go with reads only, and a forward gets
// placeholders and never a value.

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func withRules(rules ...api.SandboxCredentialRule) func(*BrokerSpec) {
	return func(s *BrokerSpec) {
		s.Credentials[0].Name, s.Credentials[0].Allow = "GITHUB_TOKEN", rules
		s.Credentials = append([]BrokerCredential{RequestRulesMarker()}, s.Credentials...)
	}
}

func rulesBroker(t *testing.T, mutate func(*BrokerSpec)) *Broker {
	t.Helper()
	spec := testBrokerSpec(t)
	mutate(&spec)
	b, err := NewBroker(spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRulesDecide(t *testing.T) {
	b := rulesBroker(t, withRules(
		api.SandboxCredentialRule{Methods: []string{"GET"}, Paths: []string{"/repos/acme/**"}},
		api.SandboxCredentialRule{Methods: []string{"POST"}, Paths: []string{"/repos/acme/*/issues"}, Query: map[string]string{"dry": "1"}},
		api.SandboxCredentialRule{Paths: []string{"/projects/group%2Fapp"}, Headers: map[string]string{"X-Mode": "read"}},
	))
	for _, tc := range []struct {
		method, target string
		header         [2]string
		allowed        bool
	}{
		{"GET", "/repos/acme", [2]string{}, true},
		{"GET", "/repos/acme/app/pulls/", [2]string{}, true},
		{"GET", "/repos/other/app", [2]string{}, false},
		{"get", "/repos/acme/app", [2]string{}, false},
		{"DELETE", "/repos/acme/app", [2]string{}, false},
		{"POST", "/repos/acme/app/issues?dry=1", [2]string{}, true},
		{"POST", "/repos/acme/app/issues", [2]string{}, false},
		{"POST", "/repos/acme/app/issues?dry=1&dry=0", [2]string{}, false},
		{"POST", "/repos/acme/a/b/issues?dry=1", [2]string{}, false},
		{"GET", "/projects/group%2Fapp", [2]string{"X-Mode", "read"}, true},
		{"GET", "/projects/group%2Fapp", [2]string{"X-Mode", "write"}, false},
		// Ways to name another path than the one a rule sees.
		{"GET", "/repos/acme/../other", [2]string{}, false},
		{"GET", "/repos/acme/%2e%2e/other", [2]string{}, false},
		{"GET", "/repos/acme/x%2F..%2F..%2Fother", [2]string{}, false},
		{"GET", "/repos/acme/x%2Fy", [2]string{}, false},
		{"GET", "/repos/acme/%252e%252e/other", [2]string{}, false},
		{"GET", "/repos/acme/..;a/other", [2]string{}, false},
		{"GET", "/repos/acme/a%5Cb", [2]string{}, false},
		{"GET", "//repos/acme/app", [2]string{}, false},
		{"GET", "/repos/acme/app", [2]string{"X-HTTP-Method-Override", "DELETE"}, false},
		{"GET", "/repos/acme/app", [2]string{"X-Original-URL", "/admin"}, false},
		{"GET", "/repos/acme/app", [2]string{"X_HTTP_Method_Override", "DELETE"}, false},
	} {
		req := httptest.NewRequest(tc.method, "https://api.example.com"+tc.target, nil)
		if tc.header[0] != "" {
			req.Header.Set(tc.header[0], tc.header[1])
		}
		d := b.decide(req, "api.example.com")
		if got := d.refused == ""; got != tc.allowed || got != (len(d.credentials) == 1) {
			t.Errorf("%s %s %v: refused %q with %d credentials, want allowed %v", tc.method, tc.target, tc.header, d.refused, len(d.credentials), tc.allowed)
		}
	}
	if !b.Guards("api.example.com") || b.Guards("a.svc.example.net") {
		t.Error("Guards is wrong")
	}
}

// Another credential of the host that has no rules keeps the host open, but
// the ruled one's placeholder still goes only where its rules say.
func TestRulesBesideAnOpenCredential(t *testing.T) {
	b := rulesBroker(t, func(s *BrokerSpec) {
		s.Credentials[1].Hosts = []string{"api.example.com"}
		withRules(api.SandboxCredentialRule{Methods: []string{"GET"}})(s)
	})
	req := httptest.NewRequest(http.MethodPost, "https://api.example.com/x", nil)
	if d := b.decide(req, "api.example.com"); d.refused != "" || len(d.credentials) != 1 || d.credentials[0].Placeholder != testPlaceholder2 {
		t.Fatalf("a request without the ruled placeholder: %+v", d)
	}
	for _, set := range []func(*http.Request){
		func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+testPlaceholder) },
		func(r *http.Request) { r.SetBasicAuth("x", testPlaceholder) },
		func(r *http.Request) { r.URL.RawQuery = "key=" + testPlaceholder },
	} {
		req := httptest.NewRequest(http.MethodPost, "https://api.example.com/x", nil)
		set(req)
		if d := b.decide(req, "api.example.com"); !strings.Contains(d.refused, "GITHUB_TOKEN") {
			t.Errorf("the ruled placeholder went out: %+v", d)
		}
	}
}

func TestNewBrokerRequestRulesNeedTheMarker(t *testing.T) {
	for name, mutate := range map[string]func(*BrokerSpec){
		"rules without the marker": func(s *BrokerSpec) {
			s.Credentials[0].Allow = []api.SandboxCredentialRule{{Methods: []string{"GET"}}}
		},
		"an unknown requirement": func(s *BrokerSpec) {
			s.Credentials = append([]BrokerCredential{{Requires: "later"}}, s.Credentials...)
		},
		"a marker alone":        func(s *BrokerSpec) { s.Credentials = []BrokerCredential{RequestRulesMarker()} },
		"a marker further down": func(s *BrokerSpec) { s.Credentials = append(s.Credentials, RequestRulesMarker()) },
		"a forward over http": func(s *BrokerSpec) {
			withRules()(s)
			s.Credentials[1].Use, s.Credentials[1].URL = api.SandboxCredentialUseForward, "http://hook.example.com"
		},
		"host rules with a value": func(s *BrokerSpec) {
			withRules(api.SandboxCredentialRule{Methods: []string{"GET"}})(s)
			s.Credentials[1].Use = api.SandboxCredentialUseRules
		},
		"host rules without a rule": func(s *BrokerSpec) {
			withRules()(s)
			s.Credentials[1].Use, s.Credentials[1].Value = api.SandboxCredentialUseRules, ""
		},
		"a use from later": func(s *BrokerSpec) {
			withRules()(s)
			s.Credentials[1].Use = "later"
		},
		"a bad rule": withRules(api.SandboxCredentialRule{Paths: []string{"relative"}}),
	} {
		spec := testBrokerSpec(t)
		mutate(&spec)
		if _, err := NewBroker(spec, nil); !errors.Is(err, ErrBadBroker) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	// A proxy from before rules checks the marker as a credential: it must
	// have no placeholder that one would take.
	if placeholderPattern.MatchString(RequestRulesMarker().Placeholder) {
		t.Error("an older proxy would take the marker for a credential")
	}
}

func TestRefusedRequestGetsAClear403(t *testing.T) {
	client, _ := brokerHarness(t, withRules(api.SandboxCredentialRule{Methods: []string{"GET"}, Paths: []string{"/repos/acme/**"}}))
	c := client(true, false)
	req, _ := http.NewRequest(http.MethodPost, "https://api.example.com/repos/acme/app?key="+testPlaceholder, nil)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	for _, want := range []string{CodeRequestNotAllowed, "POST https://api.example.com/repos/acme/app", "GITHUB_TOKEN allows GET /repos/acme/**"} {
		if !strings.Contains(string(body), want) {
			t.Errorf("the refusal does not say %q: %s", want, body)
		}
	}
	if resp.StatusCode != http.StatusForbidden || strings.Contains(string(body), testPlaceholder) || strings.Contains(string(body), testValue) {
		t.Errorf("refusal = %d %s", resp.StatusCode, body)
	}
	req, _ = http.NewRequest(http.MethodGet, "https://api.example.com/repos/acme/app", nil)
	req.Header.Set("Authorization", "Bearer "+testPlaceholder)
	if got, _ := getEcho(t, c, req); got["auth"] != "Bearer "+testValue { //nolint:bodyclose // getEcho closes the response body.
		t.Errorf("an allowed request: %v", got)
	}
}

func TestNPMTokenGoesWithReadsOnly(t *testing.T) {
	client, _ := brokerHarness(t, func(s *BrokerSpec) {
		s.Credentials[0].Use = api.SandboxCredentialUseNPM
		s.Credentials[0].Headers, s.Credentials[0].Query = nil, nil
		s.Credentials = append([]BrokerCredential{RequestRulesMarker()}, s.Credentials...)
	})
	c := client(true, false)
	for _, tc := range []struct{ method, sent, want string }{
		{http.MethodGet, "", "Bearer " + testValue},
		{http.MethodGet, "Bearer own", "Bearer own"},
		{http.MethodPut, "", ""},
		{http.MethodPost, "", ""},
	} {
		req, _ := http.NewRequest(tc.method, "https://api.example.com/@acme%2flib", nil)
		if tc.sent != "" {
			req.Header.Set("Authorization", tc.sent)
		}
		got, resp := getEcho(t, c, req) //nolint:bodyclose // getEcho closes the response body.
		if got["auth"] != tc.want || got["path"] != "/@acme%2flib" {
			t.Errorf("%s %q: upstream saw %v", tc.method, tc.sent, got)
		}
		if strings.Contains(resp.Header.Get("X-Echo"), testValue) {
			t.Errorf("the response echoed the token")
		}
	}
}

func TestForwardSeesThePlaceholderOnly(t *testing.T) {
	const token = "forward-token-1"
	client, logged := brokerHarness(t, func(s *BrokerSpec) {
		s.Credentials = append([]BrokerCredential{RequestRulesMarker()}, append(s.Credentials, BrokerCredential{
			Placeholder: "gregale_ph_cbcdefghijklmnopqrstuvwxyz234567", Value: token, Name: "forward", Use: api.SandboxCredentialUseForward,
			Hosts: []string{"api.example.com"}, URL: "https://hook.example.com/base",
			Allow: []api.SandboxCredentialRule{{Methods: []string{"POST"}, Paths: []string{"/repos/**"}}}})...)
	})
	c := client(true, false)
	req, _ := http.NewRequest(http.MethodPost, "https://api.example.com/repos/a?key="+testPlaceholder+"&bad=%zz&a;b=1", nil)
	req.Header.Set("Authorization", "Bearer "+testPlaceholder)
	req.Header.Set("Gregale-Forward-Authorization", "Bearer forged")
	req.Header.Set(ForwardSignatureHeader, "v1=forged")
	req.Header.Set("Gregale-Forward-Other", "forged")
	req.Header["Gregale_Forward_Sandbox_Id"] = []string{"forged"}
	got, _ := getEcho(t, c, req) //nolint:bodyclose // getEcho closes the response body.
	want := map[string]string{"host": "hook.example.com", "path": "/base/repos/a", "auth": "Bearer " + testPlaceholder,
		"query": "key=" + testPlaceholder, "fwd_auth": "", "fwd_url": "https://api.example.com/repos/a?key=" + testPlaceholder, "fwd_host": "api.example.com", "fwd_sandbox": "sb-1", "fwd_other": "", "fwd_underscore": ""}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("the service saw %s = %q, want %q", k, got[k], v)
		}
	}
	// The service checks the signature with the value both sides hold, which
	// is itself never sent.
	if want := api.SandboxForwardSignature(token, got["fwd_id"], got["fwd_time"], "sb-1", "POST", got["fwd_url"]); got["fwd_sig"] != want || got["fwd_id"] == "" {
		t.Errorf("signature = %q, want %q", got["fwd_sig"], want)
	}
	if signed, err := url.Parse(got["fwd_url"]); err != nil || "/base"+signed.EscapedPath() != got["path"] || signed.RawQuery != got["query"] {
		t.Errorf("signed %q, but the service received %s?%s", got["fwd_url"], got["path"], got["query"])
	}
	if at, err := strconv.ParseInt(got["fwd_time"], 10, 64); err != nil || time.Since(time.Unix(at, 0)).Abs() > time.Minute {
		t.Errorf("signed at %q", got["fwd_time"])
	}
	for k, v := range got {
		if strings.Contains(v, token) {
			t.Errorf("the service was sent the signing key in %s", k)
		}
	}
	// Another request goes to the host itself, with the value.
	req, _ = http.NewRequest(http.MethodGet, "https://api.example.com/repos/a", nil)
	req.Header.Set("Authorization", "Bearer "+testPlaceholder)
	if got, _ := getEcho(t, c, req); got["host"] != "api.example.com" || got["auth"] != "Bearer "+testValue || got["fwd_sig"] != "" { //nolint:bodyclose // getEcho closes the response body.
		t.Errorf("a request no forward names: %v", got)
	}
	// An encoded slash cannot slip past the forward's path.
	req, _ = http.NewRequest(http.MethodPost, "https://api.example.com/repos%2Fa", nil)
	if _, resp := getEcho(t, c, req); resp.StatusCode != http.StatusForbidden { //nolint:bodyclose // getEcho closes the response body.
		t.Errorf("an encoded slash = %d, want 403", resp.StatusCode)
	}
	c.CloseIdleConnections()
	_ = logged
}

func forwardSpec(rules ...api.SandboxCredentialRule) func(*BrokerSpec) {
	return func(s *BrokerSpec) {
		s.Credentials = append([]BrokerCredential{RequestRulesMarker()}, append(s.Credentials, BrokerCredential{
			Placeholder: "gregale_ph_cbcdefghijklmnopqrstuvwxyz234567", Value: "forward-token-1", Name: "forward", Use: api.SandboxCredentialUseForward,
			Hosts: []string{"api.example.com"}, URL: "https://hook.example.com/base", Allow: rules})...)
	}
}

// A request many servers read as the forwarded one is forwarded too, never
// sent to the host with another credential's value.
func TestForwardIsNotDodgedByASpelling(t *testing.T) {
	b := rulesBroker(t, forwardSpec(
		api.SandboxCredentialRule{Methods: []string{"POST"}, Paths: []string{"/v1/refunds", "/v1/charges/*/capture"}},
		api.SandboxCredentialRule{Paths: []string{"/admin/**"}}))
	for _, tc := range []struct {
		method, target string
		forwarded      bool
	}{
		{"POST", "/v1/refunds", true},
		{"POST", "/v1/refunds/", true},
		{"POST", "/v1/refunds;x=1", true},
		{"POST", "/v1/refunds%3Bx=1", true},
		{"POST", "/v1;a/;b/refunds", true},
		{"POST", "/V1/Refunds", true},
		{"post", "/v1/refunds", true},
		{"POST", "/v1/charges/ch_1/capture/", true},
		{"POST", "/v1/charges/;x/capture", true},
		{"GET", "/Admin", true},
		{"GET", "/admin;x/users/", true},
		{"GET", "/v1/refunds", false},
		{"POST", "/v1/refunds/re_1", false},
		{"POST", "/v1/charges", false},
		{"GET", "/administrators", false},
	} {
		d := b.decide(httptest.NewRequest(tc.method, "https://api.example.com"+tc.target, nil), "api.example.com")
		if d.refused != "" || (d.forward != nil) != tc.forwarded {
			t.Errorf("%s %s: forward %v, refused %q; want forwarded %v", tc.method, tc.target, d.forward != nil, d.refused, tc.forwarded)
		}
	}
}

// A header rule is met only by what the host receives.
func TestHeaderRuleSeesTheHeadersSent(t *testing.T) {
	b := rulesBroker(t, withRules(
		api.SandboxCredentialRule{Methods: []string{"POST"}, Headers: map[string]string{"X-Dry-Run": "true"}},
		api.SandboxCredentialRule{Methods: []string{"PUT"}, Headers: map[string]string{"X-Forwarded-Proto": "https"}}))
	for name, tc := range map[string]struct {
		method  string
		header  http.Header
		allowed bool
	}{
		"sent":                       {"POST", http.Header{"X-Dry-Run": {"true"}}, true},
		"beside another hop header":  {"POST", http.Header{"X-Dry-Run": {"true"}, "Connection": {"keep-alive"}}, true},
		"named by Connection":        {"POST", http.Header{"X-Dry-Run": {"true"}, "Connection": {"close, x-dry-run"}}, false},
		"in a second Connection":     {"POST", http.Header{"X-Dry-Run": {"true"}, "Connection": {"close", "X-Dry-Run"}}, false},
		"a rival with underscores":   {"POST", http.Header{"X-Dry-Run": {"true"}, "X_dry_run": {"false"}}, false},
		"only with underscores":      {"POST", http.Header{"X_dry_run": {"true"}}, false},
		"one the proxy always drops": {"PUT", http.Header{"X-Forwarded-Proto": {"https"}}, false},
	} {
		req := httptest.NewRequest(tc.method, "https://api.example.com/x", nil)
		req.Header = tc.header
		if d := b.decide(req, "api.example.com"); (d.refused == "") != tc.allowed {
			t.Errorf("%s: refused %q, want allowed %v", name, d.refused, tc.allowed)
		}
	}
}

// A sandbox that reached the host over IPv6 has its request forwarded from
// the IPv4 address, since the service is dialed over IPv4.
func TestForwardLeavesOverIPv4(t *testing.T) {
	var mu sync.Mutex
	var dials []string
	client, _ := brokerHarnessWith(t, func(p *Proxy) {
		p.Addresses6 = []netip.Addr{netip.MustParseAddr("2001:db8::7")}
		p.OriginalDestination = func(net.Conn) (netip.AddrPort, error) {
			return netip.MustParseAddrPort("[2606:2800:220:1::1]:443"), nil
		}
		dial := p.Dial
		p.Dial = func(ctx context.Context, local netip.Addr, dst netip.AddrPort) (net.Conn, error) {
			mu.Lock()
			dials = append(dials, local.String()+" "+dst.String())
			mu.Unlock()
			return dial(ctx, local, dst)
		}
	}, forwardSpec(api.SandboxCredentialRule{Methods: []string{"POST"}}))
	c := client(true, false)
	req, _ := http.NewRequest(http.MethodPost, "https://api.example.com/x", nil)
	if got, _ := getEcho(t, c, req); got["host"] != "hook.example.com" { //nolint:bodyclose // getEcho closes the response body.
		t.Fatalf("not forwarded: %v", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"127.0.0.1 93.184.216.35:443"}; !slices.Equal(dials, want) {
		t.Errorf("dials = %v, want %v", dials, want)
	}
}

// hostRules makes the spec's first credential open, and adds rules for its
// host that hold no value.
func hostRules(rules ...api.SandboxCredentialRule) func(*BrokerSpec) {
	return func(s *BrokerSpec) {
		s.Credentials = append([]BrokerCredential{RequestRulesMarker()}, append(s.Credentials, BrokerCredential{
			Placeholder: "gregale_ph_cbcdefghijklmnopqrstuvwxyz234567", Name: "rules", Use: api.SandboxCredentialUseRules,
			Hosts: []string{"api.example.com", "open.example.org"}, Allow: rules})...)
	}
}

// Rules without a credential close a host to everything they do not name,
// and a credential without rules does not open it again.
func TestHostRulesWithoutACredential(t *testing.T) {
	b := rulesBroker(t, hostRules(api.SandboxCredentialRule{Methods: []string{"GET"}, Paths: []string{"/repos/acme/**"}}))
	for _, tc := range []struct {
		method, host, target string
		creds                int
		allowed              bool
	}{
		{"GET", "open.example.org", "/repos/acme/app", 0, true},
		{"POST", "open.example.org", "/repos/acme/app", 0, false},
		{"GET", "open.example.org", "/repos/acme/../other", 0, false},
		{"GET", "api.example.com", "/repos/acme/app", 1, true},
		{"DELETE", "api.example.com", "/repos/acme/app", 0, false},
	} {
		req := httptest.NewRequest(tc.method, "https://"+tc.host+tc.target, nil)
		if tc.host == "api.example.com" {
			req.Header.Set("Authorization", "Bearer "+testPlaceholder)
		}
		d := b.decide(req, tc.host)
		if (d.refused == "") != tc.allowed || len(d.credentials) < tc.creds {
			t.Errorf("%s %s%s: refused %q with %d credentials, want allowed %v", tc.method, tc.host, tc.target, d.refused, len(d.credentials), tc.allowed)
		}
		if !tc.allowed && tc.target != "/repos/acme/../other" && !strings.Contains(d.refused, "the host's rules allow GET /repos/acme/**") {
			t.Errorf("the refusal does not name the rules: %q", d.refused)
		}
	}
	if !b.Brokers("open.example.org") || !b.Guards("open.example.org") {
		t.Error("a host with rules alone must be terminated, and closed on port 80")
	}
}

// A credential's own rules add to the host's: either allows a request, but a
// ruled credential still goes only where its own rules say.
func TestHostRulesBesideARuledCredential(t *testing.T) {
	b := rulesBroker(t, func(s *BrokerSpec) {
		s.Credentials[0].Name, s.Credentials[0].Allow = "GITHUB_TOKEN", []api.SandboxCredentialRule{{Methods: []string{"POST"}, Paths: []string{"/issues"}}}
		hostRules(api.SandboxCredentialRule{Methods: []string{"GET"}})(s)
	})
	for _, tc := range []struct {
		method, target string
		carries        bool
		allowed        bool
	}{
		{"GET", "/issues", false, true},
		{"POST", "/issues", true, true},
		{"GET", "/issues", true, false},
		{"DELETE", "/issues", false, false},
	} {
		req := httptest.NewRequest(tc.method, "https://api.example.com"+tc.target, nil)
		if tc.carries {
			req.Header.Set("Authorization", "Bearer "+testPlaceholder)
		}
		if d := b.decide(req, "api.example.com"); (d.refused == "") != tc.allowed {
			t.Errorf("%s %s (credential %v): refused %q, want allowed %v", tc.method, tc.target, tc.carries, d.refused, tc.allowed)
		}
	}
}

// npm's token does not open a registry that has rules.
func TestHostRulesBesideNPM(t *testing.T) {
	b := rulesBroker(t, func(s *BrokerSpec) {
		s.Credentials[0].Use, s.Credentials[0].Headers, s.Credentials[0].Query = api.SandboxCredentialUseNPM, nil, nil
		hostRules(api.SandboxCredentialRule{Methods: []string{"GET"}, Paths: []string{"/@acme/**"}})(s)
	})
	if d := b.decide(httptest.NewRequest(http.MethodGet, "https://api.example.com/@acme/lib", nil), "api.example.com"); d.refused != "" || len(d.credentials) == 0 {
		t.Errorf("an allowed read: %+v", d)
	}
	if d := b.decide(httptest.NewRequest(http.MethodGet, "https://api.example.com/left-pad", nil), "api.example.com"); d.refused == "" {
		t.Error("npm opened a host with rules")
	}
}
