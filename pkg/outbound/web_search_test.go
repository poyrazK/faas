package outbound

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/agentsearch"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	firstSearchID  = "11111111-1111-1111-1111-111111111111"
	secondSearchID = "22222222-2222-2222-2222-222222222222"
)

type searchResolver map[string]Integration

func (r searchResolver) Integration(_ context.Context, id string) (Integration, error) {
	return r[id], nil
}

func searchFixture(t *testing.T, fallback bool, rt roundTripFunc) (*WebSearch, *fakeCapabilityStore, searchResolver) {
	t.Helper()
	first := agentsearch.Binding{Provider: "brave", IntegrationID: firstSearchID}
	second := agentsearch.Binding{Provider: "tavily", IntegrationID: secondSearchID}
	p := agentsearch.Policy{Binding: first}
	if fallback {
		p.Fallback = &second
	}
	policy := allow(api.AgentCapabilityWebSearch)
	policy.Web, _ = json.Marshal(agentsearch.Web{Search: &p})
	store := &fakeCapabilityStore{running: true, caps: AgentRunCapabilities{Plan: api.PlanPro, Policy: policy}}
	resolver := searchResolver{}
	for _, b := range p.Bindings() {
		origin, path, _ := agentsearch.Route(b.Provider, "")
		u, _ := url.Parse(origin)
		limit := int64(2)
		resolver[b.IntegrationID] = Integration{ID: b.IntegrationID, Name: "search-" + b.Provider, Enabled: true, AccountID: capabilityTestRun.AccountID, Origin: u,
			OwnerKind: IntegrationOwnerCustomer, ProviderAuthMode: ProviderAuthManaged, CredentialSource: CredentialSourceCustomerSealed,
			AllowedMethods: []string{"POST"}, AllowedPathPrefixes: []string{path}, RatePerSecond: 10, Burst: 5, MaxInFlight: 1, RequestTimeout: time.Second, DailyRequestLimit: &limit}
	}
	h, err := NewHandler(resolver, NewMemoryBackend(), &http.Client{Transport: rt})
	if err != nil {
		t.Fatal(err)
	}
	h.CredentialResolver = &changingCredential{value: "Bearer test-only-secret"}
	tool, err := NewWebSearch(h, store, prometheus.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	return tool, store, resolver
}

func searchReply(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestWebSearchDarkWithSavedGrant(t *testing.T) {
	_, store, _ := searchFixture(t, false, func(*http.Request) (*http.Response, error) {
		t.Error("disabled gateway sent a request")
		return searchReply(403, ""), nil
	})
	// Simulate restarting outboundd without registering the search tool.
	cs := connect(t, serveCapabilities(t, store))
	if got := listed(t, cs); len(got) != 0 {
		t.Fatalf("dark tools: %v", got)
	}
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "web_search", Arguments: map[string]any{"query": "gregale"}})
	if err != nil || !res.IsError || store.calls != 0 {
		t.Fatalf("dark search was not refused before admission: %v, %v", res, err)
	}
}

func TestWebSearchViaAgentMCP(t *testing.T) {
	var calls atomic.Int32
	tool, store, _ := searchFixture(t, true, func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.URL.Host == "api.search.brave.com" && r.Header.Get("X-Subscription-Token") == "test-only-secret" {
			return searchReply(503, "hidden"), nil
		}
		if r.URL.Host != "api.tavily.com" || r.Header.Get("Authorization") != "Bearer test-only-secret" || r.Header.Get("X-Subscription-Token") != "" {
			t.Error("unexpected search route")
		}
		return searchReply(200, `{"results":[{"title":"Guide","url":"https://doc.example.org","content":"read this"}]}`), nil
	})
	store.caps.Policy.Budgets = &api.AgentCapabilityBudgets{ToolCalls: 1}
	cs := connect(t, serveCapabilities(t, store, tool))
	if !slices.Equal(listed(t, cs), []string{"web_search"}) || calls.Load() != 0 {
		t.Fatal("bad discovery")
	}
	for i := 0; i < 2; i++ {
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "web_search", Arguments: map[string]any{"query": "gregale"}})
		if err != nil {
			t.Fatal(err)
		}
		body := res.Content[0].(*mcp.TextContent).Text
		if i == 0 && (res.IsError || !strings.Contains(body, `"provider":"tavily"`) || !strings.Contains(body, "Guide") || strings.Contains(body, "secret")) {
			t.Fatal(body)
		}
		if i == 1 && !res.IsError {
			t.Error("run budget bypassed")
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("sent %d requests", calls.Load())
	}
}

func TestWebSearchApprovalDenied(t *testing.T) {
	tool, store, _ := searchFixture(t, true, func(*http.Request) (*http.Response, error) {
		t.Error("denied search contacted a provider")
		return searchReply(403, ""), nil
	})
	store.caps.Policy.Tools[0].Mode = api.AgentCapabilityApprove
	approvals := &fakeApprovalStore{expires: time.Now().Add(time.Minute), decide: func(int) string { return api.AgentRunApprovalDecisionDeny }}
	approvals.caps, approvals.running = store.caps, true
	tool.runs = approvals
	srv, _ := serveApprovals(t, approvals, tool)
	cs := connect(t, srv)
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "web_search", Arguments: map[string]any{"query": "gregale"}})
	if err != nil || !res.IsError || approvals.calls != 0 || len(approvals.requests) != 1 {
		t.Fatalf("approval did not block search before admission: %v, %v", res, err)
	}
}

func TestWebSearchRechecksLeaseBeforeFallback(t *testing.T) {
	var store *fakeCapabilityStore
	var calls int
	tool, store, _ := searchFixture(t, true, func(*http.Request) (*http.Response, error) {
		calls++
		store.running = false
		return searchReply(503, ""), nil
	})
	_, failed, err := tool.Call(t.Context(), capabilityTestRun, []byte(`{"query":"test"}`))
	if err != nil || !failed || calls != 1 {
		t.Fatalf("search after lease expired: %d provider calls, %v", calls, err)
	}
}

func TestWebSearchIntegrationPolicy(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Integration)
	}{
		{"foreign", func(i *Integration) { i.AccountID = "other" }},
		{"suspended", func(i *Integration) { i.AccountStatus = "suspended" }},
		{"no limit", func(i *Integration) { i.DailyRequestLimit = nil }},
		{"AI integration", func(i *Integration) { i.AIProvider = "openai" }},
		{"other route", func(i *Integration) { i.AllowedPathPrefixes = []string{"/"} }},
		{"other origin", func(i *Integration) { i.Origin = &url.URL{Scheme: "https", Host: "other.example"} }},
		{"disabled", func(i *Integration) { i.Enabled = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool, store, resolver := searchFixture(t, true, func(*http.Request) (*http.Response, error) {
				t.Error("sent unapproved query")
				return searchReply(403, ""), nil
			})
			i := resolver[firstSearchID]
			tc.change(&i)
			resolver[firstSearchID] = i
			if len(listed(t, connect(t, serveCapabilities(t, store, tool)))) != 0 {
				t.Fatal("unusable integration listed")
			}
			if _, failed, _ := tool.Call(t.Context(), capabilityTestRun, []byte(`{"query":"test"}`)); !failed {
				t.Fatal("unusable integration allowed")
			}
		})
	}
}

func TestWebSearchLimitsAndRevocation(t *testing.T) {
	var calls int
	tool, store, _ := searchFixture(t, true, func(*http.Request) (*http.Response, error) {
		calls++
		return searchReply(401, "provider secret"), nil
	})
	query := []byte(`{"query":"gregale"}`)
	for i := 0; i < 3; i++ {
		text, failed, err := tool.Call(t.Context(), capabilityTestRun, query)
		if !failed || err != nil || strings.Contains(text, "secret") {
			t.Fatalf("bad rejection %s %v", text, err)
		}
	}
	if calls != 2 {
		t.Fatalf("daily limit, lease release or failover policy violated, got %d calls", calls)
	}
	store.running = false
	if _, failed, _ := tool.Call(t.Context(), capabilityTestRun, query); !failed {
		t.Fatal("expired lease")
	}
}

func TestWebSearchNoImplicitFallback(t *testing.T) {
	var calls int
	tool, _, _ := searchFixture(t, false, func(*http.Request) (*http.Response, error) {
		calls++
		return searchReply(503, "internal provider error"), nil
	})
	query := []byte(`{"query":"gregale"}`)
	if text, failed, _ := tool.Call(t.Context(), capabilityTestRun, query); !failed || strings.Contains(text, "internal") {
		t.Fatal(text)
	}
	tool.handler.CredentialResolver = &changingCredential{}
	if _, failed, _ := tool.Call(t.Context(), capabilityTestRun, query); !failed {
		t.Fatal("missing key")
	}
	if calls != 1 {
		t.Fatal("unexpected provider call")
	}
}
