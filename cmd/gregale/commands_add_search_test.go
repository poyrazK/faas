package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/agentsearch"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/outbound"
)

func TestCmdAddSearchDiscovery(t *testing.T) {
	for _, value := range []string{"", "true", "1", "0"} {
		t.Setenv("GREGALE_EXPERIMENTAL_WEB_SEARCH", value)
		found := 0
		for _, command := range main.VisibleCliCommands() {
			if command.Name != "add" {
				continue
			}
			for _, sub := range command.Subcommands {
				if sub.Name == "search" {
					found++
				}
			}
		}
		if (found == 1) != (value == "1") || found > 1 {
			t.Fatalf("found %d search commands with flag %q", found, value)
		}
	}
}

func TestCmdAddSearchDark(t *testing.T) {
	t.Setenv("GREGALE_EXPERIMENTAL_WEB_SEARCH", "")
	t.Setenv("BRAVE_API_KEY", "test-key")
	f := &fakeAddAIAPI{}
	f.serve(t)
	if main.CmdAdd([]string{"search", "--provider", "brave"}) == 0 || len(f.calls) > 0 {
		t.Fatal("dark search made a change")
	}
	t.Setenv("GREGALE_EXPERIMENTAL_WEB_SEARCH", "1")
	for _, args := range [][]string{{"search", "--provider", "brave", "--endpoint", "https://bad.example"}, {"search", "--provider", "custom", "--endpoint", "http://bad.example"}, {"search", "--provider", "brave", "--daily-limit", "0"}} {
		if main.CmdAdd(args) == 0 || len(f.calls) > 0 {
			t.Fatal("invalid configuration accepted")
		}
	}
}

func TestCmdAddSearchReuseAndRotate(t *testing.T) {
	const id = "11111111-1111-1111-1111-111111111111"
	limit := int64(api.AgentSearchDefaultDailyLimit)
	f := &fakeAddAIAPI{offers: []api.OutboundIntegrationOffer{{
		ID: id, Name: "search-tavily", Origin: "https://api.tavily.com", DailyRequestLimit: &limit,
		AllowedMethods: []string{"POST"}, AllowedPathPrefixes: []string{"/search"},
		OwnerKind: "customer", CredentialSource: "customer_sealed", Enabled: true, CredentialConfigured: true,
	}}}
	f.serve(t)
	t.Setenv("GREGALE_EXPERIMENTAL_WEB_SEARCH", "1")
	t.Setenv("TAVILY_API_KEY", "test-ambient-key")
	t.Setenv("SEARCH_ROTATION", "test-rotated-key")
	out := captureAddDatadogStdout(t)
	args := []string{"search", "--provider", "tavily"}
	if main.CmdAdd(args) != 0 || len(f.calls) != 0 {
		t.Fatal("an ambient key must never overwrite a stored credential")
	}
	for _, ignored := range []string{"malformed key", strings.Repeat("&", 2000)} {
		t.Setenv("TAVILY_API_KEY", ignored)
		if main.CmdAdd(args) != 0 || len(f.calls) != 0 {
			t.Fatal("unused ambient key blocked reuse")
		}
	}
	if main.CmdAdd(append(args, "--key-env", "SEARCH_ROTATION")) != 0 || len(f.calls) != 1 ||
		f.calls[0] != "PUT /v1/outbound/integrations/"+id+"/credential" || f.bodies[0]["authorization"] != "Bearer test-rotated-key" {
		t.Fatal("explicit rotation did not target the expected credential")
	}
	if main.CmdAdd(append(args, "--daily-limit", "400", "--key-env", "SEARCH_ROTATION")) == 0 || len(f.calls) != 1 {
		t.Fatal("existing integration with different limits reused")
	}
	if strings.Contains(out.String(), "test-rotated-key") || strings.Contains(out.String(), "test-ambient-key") {
		t.Fatal("key in setup output")
	}
}

func TestCmdAddSearch(t *testing.T) {
	const id = "11111111-1111-1111-1111-111111111111"
	for _, provider := range []string{"brave", "searxng"} {
		t.Run(provider, func(t *testing.T) {
			// Each ampersand occupies six bytes in the JSON request.
			// Exercise a valid credential exactly at the wire limit.
			key := "test-key" + strings.Repeat("&", 1700)
			body, err := json.Marshal(api.PutOutboundCredentialRequest{Authorization: "Bearer " + key})
			if err != nil {
				t.Fatal(err)
			}
			key += strings.Repeat("a", api.MaxOutboundCredentialRequestBytes-len(body))
			var puts, posts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /v1/outbound/integrations":
					_ = json.NewEncoder(w).Encode(api.OutboundIntegrationOfferList{})
				case "POST /v1/outbound/integrations":
					posts.Add(1)
					var req api.CreateOutboundIntegrationRequest
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.DailyRequestLimit == nil || *req.DailyRequestLimit != 500 || req.Name != "search-"+provider || req.AIProvider != "" {
						t.Error("bad integration")
						w.WriteHeader(400)
						return
					}
					_ = json.NewEncoder(w).Encode(api.OutboundIntegrationOffer{ID: id, Name: req.Name, Origin: req.Origin, AllowedMethods: req.AllowedMethods, AllowedPathPrefixes: req.AllowedPathPrefixes, Enabled: true, OwnerKind: "customer", CredentialSource: "customer_sealed", DailyRequestLimit: req.DailyRequestLimit})
				case "PUT /v1/outbound/integrations/" + id + "/credential":
					puts.Add(1)
					if r.Header.Get("If-None-Match") != "*" {
						t.Error("first installation must not overwrite a concurrent setup")
					}
					var req api.PutOutboundCredentialRequest
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Authorization != "Bearer "+key || r.ContentLength != api.MaxOutboundCredentialRequestBytes {
						t.Error("bad key upload")
					}
					w.WriteHeader(204)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(400)
				}
			}))
			defer server.Close()
			t.Setenv("FAAS_API", server.URL)
			t.Setenv("FAAS_TOKEN", "fp_live_test")
			t.Setenv("GREGALE_EXPERIMENTAL_WEB_SEARCH", "1")
			t.Setenv("BRAVE_API_KEY", key)
			out := captureAddDatadogStdout(t)
			args := []string{"search", "--provider", provider}
			want := int32(1)
			if provider == "searxng" {
				args = append(args, "--endpoint", "https://search.example.org")
				want = 0
			}
			if main.CmdAdd(args) != 0 || posts.Load() != 1 || puts.Load() != want {
				t.Fatal("setup failed")
			}
			if !strings.Contains(out.String(), id) || !strings.Contains(out.String(), "web_search") || strings.Contains(out.String(), "test-key") {
				t.Fatal("unsafe or incomplete output")
			}
		})
	}
}

func TestCmdAddSearchReuseWithoutLocalKey(t *testing.T) {
	const id = "11111111-1111-1111-1111-111111111111"
	limit := int64(api.AgentSearchDefaultDailyLimit)
	for _, tc := range []struct {
		name, provider, origin string
		configured, anonymous  bool
	}{
		{"hosted", "tavily", "https://api.tavily.com", true, false},
		{"custom", "custom", "https://search.example.org", true, false},
		{"authenticated searxng", "searxng", "https://search.example.org", true, false},
		{"anonymous searxng", "searxng", "https://search.example.org", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeAddAIAPI{offers: []api.OutboundIntegrationOffer{{
				ID: id, Name: "search-" + tc.provider, Origin: tc.origin, DailyRequestLimit: &limit,
				AllowedMethods: []string{"POST"}, AllowedPathPrefixes: []string{"/search"},
				OwnerKind: "customer", CredentialSource: "customer_sealed", Enabled: true, CredentialConfigured: tc.configured,
			}}}
			f.serve(t)
			t.Setenv("GREGALE_EXPERIMENTAL_WEB_SEARCH", "1")
			t.Setenv("TAVILY_API_KEY", "")
			args := []string{"add", "search", "--provider", tc.provider, "--json"}
			if tc.provider != "tavily" {
				args = append(args, "--endpoint", tc.origin)
			}
			out := captureAddDatadogStdout(t)
			if main.Run(args) != 0 || len(f.calls) != 0 {
				t.Fatalf("reuse failed or mutated integration: %v", f.calls)
			}
			var policy api.AgentCapabilityPolicy
			if json.Unmarshal([]byte(out.String()), &policy) != nil || !policy.Allows(api.AgentCapabilityWebSearch) {
				t.Fatalf("invalid policy: %s", out.String())
			}
			p, err := agentsearch.Parse(policy.Web)
			if err != nil || p.Provider != tc.provider || p.IntegrationID != id || p.Anonymous != tc.anonymous {
				t.Fatalf("wrong policy: %s", out.String())
			}
		})
	}
}

func TestCmdAddSearchValidatesKeyBeforeCreation(t *testing.T) {
	t.Setenv("GREGALE_EXPERIMENTAL_WEB_SEARCH", "1")
	f := &fakeAddAIAPI{}
	f.serve(t)
	for _, key := range []string{"", strings.Repeat("&", 2000), strings.Repeat("a", outbound.ManagedAuthorizationMaxBytes-len("Bearer ")+1)} {
		t.Setenv("TAVILY_API_KEY", key)
		if main.CmdAdd([]string{"search", "--provider", "tavily"}) == 0 || len(f.calls) != 0 {
			t.Fatalf("invalid key of %d bytes caused mutations %v", len(key), f.calls)
		}
	}
}

func TestCmdAddSearchConcurrentInstall(t *testing.T) {
	const id = "11111111-1111-1111-1111-111111111111"
	limit := int64(api.AgentSearchDefaultDailyLimit)
	offer := api.OutboundIntegrationOffer{ID: id, Name: "search-brave", Origin: "https://api.search.brave.com", DailyRequestLimit: &limit,
		AllowedMethods: []string{http.MethodPost}, AllowedPathPrefixes: []string{"/res/v1/web/search"},
		OwnerKind: "customer", CredentialSource: "customer_sealed", Enabled: true}
	var puts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/outbound/integrations":
			_ = json.NewEncoder(w).Encode(api.OutboundIntegrationOfferList{Items: []api.OutboundIntegrationOffer{offer}})
		case "PUT /v1/outbound/integrations/" + id + "/credential":
			// Another setup completed just after the GET snapshot.
			puts.Add(1)
			if r.Header.Get("If-None-Match") != "*" {
				t.Error("unconditional credential overwrite")
				w.WriteHeader(http.StatusNoContent)
				return
			}
			w.WriteHeader(http.StatusPreconditionFailed)
			_ = json.NewEncoder(w).Encode(api.NewProblem(http.StatusPreconditionFailed, "outbound_credential_exists", "Credential exists", ""))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	t.Setenv("GREGALE_EXPERIMENTAL_WEB_SEARCH", "1")
	t.Setenv("BRAVE_API_KEY", "test-ambient")
	out := captureAddDatadogStdout(t)
	if main.CmdAdd([]string{"search", "--provider", "brave"}) == 0 || puts.Load() != 1 || strings.Contains(out.String(), "web_search") {
		t.Fatalf("expected one conditional write and no policy, puts=%d", puts.Load())
	}
}

// Versions bind a keyless SearXNG integration as anonymous; adding a key to
// it would silently break them, so setup refuses and asks for a new name.
func TestCmdAddSearchRefusesKeyOnAnonymousSearXNG(t *testing.T) {
	const id = "11111111-1111-1111-1111-111111111111"
	limit := int64(api.AgentSearchDefaultDailyLimit)
	f := &fakeAddAIAPI{offers: []api.OutboundIntegrationOffer{{
		ID: id, Name: "search-searxng", Origin: "https://search.example.org", DailyRequestLimit: &limit,
		AllowedMethods: []string{"POST"}, AllowedPathPrefixes: []string{"/search"},
		OwnerKind: "customer", CredentialSource: "customer_sealed", Enabled: true,
	}}}
	f.serve(t)
	t.Setenv("GREGALE_EXPERIMENTAL_WEB_SEARCH", "1")
	t.Setenv("SEARX_TEST_KEY", "test-only-key")
	args := []string{"add", "search", "--provider", "searxng", "--endpoint", "https://search.example.org", "--key-env", "SEARX_TEST_KEY", "--json"}
	if main.Run(args) == 0 || len(f.calls) != 0 {
		t.Fatalf("added a key to an anonymous integration: %v", f.calls)
	}
}
