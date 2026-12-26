// adr: 20261226014200 — the proxy judges each request to a host a rule
// names, over TLS and on port 80, whatever spelling or header the VM tries,
// and a gateway that ignores rules is refused.
package agentproxy

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// testRulesSpec has rules and no credentials.
func testRulesSpec(t *testing.T) BrokerSpec {
	t.Helper()
	cert, key, err := NewSessionCA("sb-1", []string{"api.example.com"}, time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return BrokerSpec{CACertPEM: cert, CAKeyPEM: key, Rules: []api.SandboxRequestRule{
		{Hosts: []string{"api.example.com"}, Path: "/admin/**", Action: api.SandboxRequestBlock},
		{Hosts: []string{"api.example.com"}, Methods: []string{"GET", "HEAD"}, Action: api.SandboxRequestAllow, SetHeaders: map[string]string{"X-Agent": "ci"}},
		{Hosts: []string{"api.example.com"}, Action: api.SandboxRequestBlock},
	}}
}

func TestRequestRulesJudgeEachRequest(t *testing.T) {
	for _, port := range []uint16{443, 80} {
		scheme := map[uint16]string{443: "https", 80: "http"}[port]
		t.Run(scheme, func(t *testing.T) {
			client, logged := brokerHarnessFor(t, testRulesSpec(t), port)
			c := client(true, true)
			do := func(method, url string, headers map[string]string) (map[string]string, *http.Response) {
				t.Helper()
				req, err := http.NewRequest(method, scheme+"://"+url, nil)
				if err != nil {
					t.Fatal(err)
				}
				for k, v := range headers {
					req.Header.Set(k, v)
				}
				return getEcho(t, c, req)
			}
			got, resp := do(http.MethodGet, "api.example.com/repos", map[string]string{ //nolint:bodyclose // getEcho closes it.
				"X-Agent": "forged", "X-Http-Method-Override": "DELETE"})
			if resp.StatusCode != http.StatusOK || got["agent"] != "ci" || got["override"] != "" || got["host"] != "api.example.com" {
				t.Errorf("allowed GET = %d %v", resp.StatusCode, got)
			}
			for name, tc := range map[string]struct{ method, path, rule string }{
				"method":         {http.MethodDelete, "/repos", "2"},
				"path":           {http.MethodGet, "/admin/users", "0"},
				"encoded letter": {http.MethodGet, "/%61dmin/users", "0"},
				"encoded slash":  {http.MethodGet, "/x%2f..%2fadmin", ""},
				"doubled slash":  {http.MethodGet, "//admin/users", ""},
			} {
				req, _ := http.NewRequest(tc.method, scheme+"://api.example.com"+tc.path, nil)
				resp, err := c.Do(req)
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				body, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				var prob api.Problem
				if resp.StatusCode != http.StatusForbidden || resp.Header.Get(RequestRuleHeader) != tc.rule ||
					json.Unmarshal(body, &prob) != nil || prob.Code != api.CodeSandboxRequestBlocked {
					t.Errorf("%s: %d rule %q %s", name, resp.StatusCode, resp.Header.Get(RequestRuleHeader), body)
				}
			}
			// A host no rule names is not judged.
			if _, resp := do(http.MethodDelete, "www.example.com/admin", nil); resp.StatusCode != http.StatusOK { //nolint:bodyclose // getEcho closes it.
				t.Errorf("another host = %d", resp.StatusCode)
			}
			c.CloseIdleConnections()
			deadline := time.Now().Add(5 * time.Second)
			for {
				var blocked float64
				for _, l := range logged() {
					n, _ := l["blocked_requests"].(float64)
					blocked += n
				}
				if blocked == 5 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("logged %v blocked requests, want 5: %v", blocked, logged())
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}

// On HTTP/1.1 a VM can name headers in Connection, or ask to switch to h2c.
func TestRequestRulesSurviveConnectionTricks(t *testing.T) {
	client, _ := brokerHarnessFor(t, testRulesSpec(t), 80)
	req, _ := http.NewRequest(http.MethodGet, "http://api.example.com/x", nil)
	req.Header.Set("Connection", "X-Agent, Upgrade, HTTP2-Settings")
	req.Header.Set("Upgrade", "h2c")
	req.Header.Set("HTTP2-Settings", "AAMAAABkAAQAAP__")
	c := client(true, true)
	got, resp := getEcho(t, c, req) //nolint:bodyclose // getEcho closes it.
	if resp.StatusCode != http.StatusOK || got["agent"] != "ci" || got["upgrade"] != "" {
		t.Errorf("%d %v", resp.StatusCode, got)
	}
	// Another host later on the same connection is refused.
	req, _ = http.NewRequest(http.MethodGet, "http://api.example.com/x", nil)
	req.Host = "other.example.com"
	if _, resp := getEcho(t, c, req); resp.StatusCode != http.StatusMisdirectedRequest { //nolint:bodyclose // getEcho closes it.
		t.Errorf("another host on the connection = %d", resp.StatusCode)
	}
}

func TestRulesComeBeforeCredentials(t *testing.T) {
	spec := testBrokerSpec(t)
	spec.Rules = []api.SandboxRequestRule{{Hosts: []string{"api.example.com"}, Methods: []string{"POST"}, Action: api.SandboxRequestBlock}}
	client, _ := brokerHarnessFor(t, spec, 443)
	c := client(true, false)
	req, _ := http.NewRequest(http.MethodGet, "https://api.example.com/", nil)
	req.Header.Set("Authorization", "Bearer "+testPlaceholder)
	if got, resp := getEcho(t, c, req); resp.StatusCode != http.StatusOK || got["auth"] != "Bearer "+testValue { //nolint:bodyclose // getEcho closes it.
		t.Errorf("GET = %d %v", resp.StatusCode, got)
	}
	req, _ = http.NewRequest(http.MethodPost, "https://api.example.com/", nil)
	if _, resp := getEcho(t, c, req); resp.StatusCode != http.StatusForbidden { //nolint:bodyclose // getEcho closes it.
		t.Errorf("POST = %d", resp.StatusCode)
	}
}

// Credentials alone leave port 80 as it was: spliced, with no swap.
func TestCredentialsNeverGoOnPort80(t *testing.T) {
	client, _ := brokerHarnessFor(t, testBrokerSpec(t), 80)
	req, _ := http.NewRequest(http.MethodGet, "http://api.example.com/", nil)
	req.Header.Set("Authorization", "Bearer "+testPlaceholder)
	if got, _ := getEcho(t, client(true, true), req); got["auth"] != "Bearer "+testPlaceholder { //nolint:bodyclose // getEcho closes it.
		t.Errorf("credentials only: %v", got)
	}
	spec := testBrokerSpec(t)
	spec.Rules = testRulesSpec(t).Rules
	client, _ = brokerHarnessFor(t, spec, 80)
	if got, _ := getEcho(t, client(true, true), req.Clone(t.Context())); got["auth"] != "Bearer "+testPlaceholder || got["agent"] != "ci" { //nolint:bodyclose // getEcho closes it.
		t.Errorf("with rules: %v", got)
	}
}

func TestRegistrationCountsRules(t *testing.T) {
	spec := testRulesSpec(t)
	now := time.Now()
	reg := testRegistry(&now)
	put := func(s BrokerSpec) *httptest.ResponseRecorder {
		body, _ := json.Marshal(RegistrationRequest{AccountID: "acct", SandboxID: "sb-1", Broker: &s})
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPut, "/v1/registrations/10.78.8.9", strings.NewReader(string(body)))
		r.RemoteAddr = "10.78.8.1:4000"
		Handler(reg).ServeHTTP(rec, r)
		return rec
	}
	var got RegistrationResponse
	if rec := put(spec); rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got.Rules != 3 || got.Brokered != 0 {
		t.Fatalf("register = %d %s", rec.Code, rec.Body)
	}
	bad := spec
	bad.Rules = []api.SandboxRequestRule{{Hosts: []string{"api.example.com"}, Action: "forward"}}
	if rec := put(bad); rec.Code != http.StatusBadRequest {
		t.Fatalf("a rule this proxy does not know = %d", rec.Code)
	}

	// A gateway that knows credentials but not rules.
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
	if err := c.Register(t.Context(), netip.MustParseAddr("10.78.8.9"), "acct", "sb-1", "", &spec, netip.Addr{}); !errors.Is(err, ErrBrokerIgnored) {
		t.Fatalf("err = %v", err)
	}
}
