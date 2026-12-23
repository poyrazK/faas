package outbound

import (
	"context"
	"encoding/json"
	"errors"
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
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/onebox-faas/faas/pkg/agentsearch"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	firstSearchID  = "11111111-1111-1111-1111-111111111111"
	secondSearchID = "22222222-2222-2222-2222-222222222222"
)

type searchTestState struct {
	revision  SearchRevision
	missing   bool
	lookupErr error
	auditErr  error
	attempts  []WebSearchAttempt
}

func (f *fakeCapabilityStore) SearchBindingRevision(context.Context, AgentRunIdentity, agentsearch.Binding) (SearchRevision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.search.missing {
		return SearchRevision{}, errCapabilityConfiguration
	}
	return f.search.revision, f.search.lookupErr
}

func (f *fakeCapabilityStore) RecordWebSearchAttempt(_ context.Context, _ string, a WebSearchAttempt) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.search.attempts = append(f.search.attempts, a)
	return f.search.auditErr
}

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
	// Rollback keeps the disabled name for decision rows only.
	cs := connect(t, serveCapabilities(t, store, &WebSearch{}))
	if got := listed(t, cs); len(got) != 0 {
		t.Fatalf("dark tools: %v", got)
	}
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "web_search", Arguments: map[string]any{"query": "gregale"}})
	if err != nil || !res.IsError || store.calls != 0 {
		t.Fatalf("dark search was not refused before admission: %v, %v", res, err)
	}
	if !slices.Equal(store.decisions, []string{"web_search:disabled"}) || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "switched off") {
		t.Fatalf("rollback response %v, decisions %v", res, store.decisions)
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
	store.mu.Lock()
	defer store.mu.Unlock()
	attempts := store.search.attempts
	if len(attempts) != 2 || attempts[0].RunID != capabilityTestRun.RunID || attempts[0].IntegrationID != firstSearchID ||
		attempts[0].Provider != "brave" || attempts[0].Fallback || attempts[0].Outcome != "transient" || attempts[0].ResultCount != 0 ||
		attempts[1].IntegrationID != secondSearchID || attempts[1].Provider != "tavily" || !attempts[1].Fallback ||
		attempts[1].Outcome != "ok" || attempts[1].ResultCount != 1 {
		t.Fatalf("search attempt audit = %+v", attempts)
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

func TestWebSearchPreflightBeforeApprovalAndBudgets(t *testing.T) {
	tool, store, _ := searchFixture(t, false, func(*http.Request) (*http.Response, error) {
		t.Error("invalid or unconfigured search dispatched")
		return searchReply(403, ""), nil
	})
	store.caps.Policy.Tools[0].Mode = api.AgentCapabilityApprove
	approvals := &fakeApprovalStore{expires: time.Now().Add(time.Minute), decide: func(int) string {
		// Key removed while the human was deciding, after discovery.
		tool.handler.CredentialResolver = &changingCredential{}
		return api.AgentRunApprovalDecisionApprove
	}}
	approvals.caps, approvals.running = store.caps, true
	tool.runs = approvals
	srv, _ := serveApprovals(t, approvals, tool)
	cs := connect(t, srv)
	for _, args := range []map[string]any{
		{"query": "   "}, {"query": "test", "url": "invalid"},
		{"query": strings.Repeat("x ", api.AgentSearchBraveMaxWords+1)}, {"query": "valid"},
	} {
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "web_search", Arguments: args})
		if err != nil || !res.IsError {
			t.Fatalf("preflight input %v: result %v err %v", args, res, err)
		}
	}
	// Invalid input never reaches approval or the budget. The approved call
	// fails preparation (key removed) and is still charged to the budget.
	if len(approvals.requests) != 1 || approvals.calls != 1 || len(approvals.search.attempts) != 0 {
		t.Fatalf("requests=%d calls=%d attempts=%v", len(approvals.requests), approvals.calls, approvals.search.attempts)
	}
}

func TestWebSearchDiscoveryFailures(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		state      searchTestState
		listed     bool
	}{
		{"revoked", "check the integration", searchTestState{missing: true}, false},
		// A transient lookup error must not hide the tool for the whole run.
		{"database", "temporarily unavailable", searchTestState{lookupErr: errors.New("private details")}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool, store, _ := searchFixture(t, false, func(*http.Request) (*http.Response, error) {
				t.Error("search dispatched")
				return searchReply(403, ""), nil
			})
			store.search = tc.state
			cs := connect(t, serveCapabilities(t, store, tool))
			if names := listed(t, cs); slices.Equal(names, []string{"web_search"}) != tc.listed {
				t.Fatalf("discovery = %v, want listed=%t", names, tc.listed)
			}
			res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "web_search", Arguments: map[string]any{"query": "hello"}})
			if err != nil || !res.IsError || store.calls != 1 || len(store.decisions) != 0 {
				t.Fatalf("response %v err %v calls %d decisions %v", res, err, store.calls, store.decisions)
			}
			msg := res.Content[0].(*mcp.TextContent).Text
			if !strings.Contains(msg, tc.want) || strings.Contains(msg, "private") {
				t.Fatal(msg)
			}
		})
	}
}

func TestWebSearchAnonymousSearXNG(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		count      int
		partial    bool
	}{
		{"healthy", `{"results":[],"unresponsive_engines":[]}`, 0, false},
		{"degraded empty", `{"results":[],"unresponsive_engines":[["private-engine","private-error"]]}`, 0, true},
		{"degraded with hits", `{"results":[{"url":"https://example.org/doc"}],"unresponsive_engines":[["private-engine","private-error"]]}`, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool, store, resolver := searchFixture(t, false, func(r *http.Request) (*http.Response, error) {
				if r.Header.Get("Authorization") != "" || r.URL.Host != "search.example.org" {
					t.Error("anonymous route received a credential or wrong host")
				}
				return searchReply(200, tc.body), nil
			})
			backend := &searchAccountingBackend{MemoryBackend: NewMemoryBackend()}
			tool.handler.Backend = backend
			tool.handler.CredentialResolver = nil
			i := resolver[firstSearchID]
			i.Name = "search-searxng"
			i.CircuitBreakerFailureThreshold, i.CircuitBreakerOpenSeconds = 3, 60
			i.Origin, _ = url.Parse("https://search.example.org")
			i.AllowedPathPrefixes = []string{"/search"}
			resolver[firstSearchID] = i
			store.caps.Policy.Web, _ = json.Marshal(agentsearch.Web{Search: &agentsearch.Policy{Binding: agentsearch.Binding{Provider: agentsearch.SearXNG, IntegrationID: i.ID, Anonymous: true}}})
			cs := connect(t, serveCapabilities(t, store, tool))
			res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "web_search", Arguments: map[string]any{"query": "public"}})
			if err != nil || res.IsError || store.calls != 1 {
				t.Fatalf("anonymous search %v err %v calls %d", res, err, store.calls)
			}
			msg := res.Content[0].(*mcp.TextContent).Text
			var out agentsearch.Response
			want, circuit := "ok", CircuitOutcomeSuccess
			if tc.partial {
				want, circuit = "partial", CircuitOutcomeNeutral
			}
			a := store.search.attempts
			if json.Unmarshal([]byte(msg), &out) != nil || out.Partial != tc.partial || out.ResultCount != tc.count || strings.Contains(msg, "private") || len(a) != 1 || a[0].Outcome != want || a[0].ResultCount != tc.count || !slices.Equal(backend.outcomes, []CircuitBreakerOutcome{circuit}) {
				t.Fatalf("msg=%s audit=%v circuit=%v", msg, a, backend.outcomes)
			}
		})
	}
}

type searchAccountingBackend struct {
	*MemoryBackend
	outcomes []CircuitBreakerOutcome
	releases int
	stall    bool
}

func (b *searchAccountingBackend) RecordCircuitOutcome(ctx context.Context, _ string, _ string, _, _ int, outcome CircuitBreakerOutcome) error {
	b.outcomes = append(b.outcomes, outcome)
	if b.stall {
		<-ctx.Done()
	}
	return ctx.Err()
}

func (b *searchAccountingBackend) Release(ctx context.Context, id, lease string) error {
	if ctx.Err() == nil {
		b.releases++
	}
	return b.MemoryBackend.Release(ctx, id, lease)
}

func TestWebSearchCircuitAndCleanup(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       CircuitBreakerOutcome
		stall      bool
	}{
		{"valid", `{"web":{"results":[]}}`, CircuitOutcomeSuccess, false},
		{"invalid", `{"web":`, CircuitOutcomeFailure, true},
		{"relative URL", `{"web":{"results":[{"url":"/docs"}]}}`, CircuitOutcomeFailure, false},
		{"invalid host", `{"web":{"results":[{"url":"https://bad..example.com/x"}]}}`, CircuitOutcomeFailure, false},
		{"invalid port", `{"web":{"results":[{"url":"https://example.com:70000/path"}]}}`, CircuitOutcomeFailure, false},
		{"malformed URL", `{"web":{"results":[{"url":"https://example.org/%zz"}]}}`, CircuitOutcomeFailure, false},
		{"null hit", `{"web":{"results":[null]}}`, CircuitOutcomeFailure, false},
		{"oversize", strings.Repeat(" ", api.AgentSearchMaxResponseBytes+1), CircuitOutcomeFailure, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool, store, resolver := searchFixture(t, true, func(*http.Request) (*http.Response, error) {
				return searchReply(200, tc.body), nil
			})
			backend := &searchAccountingBackend{MemoryBackend: NewMemoryBackend(), stall: tc.stall}
			tool.handler.Backend = backend
			i := resolver[firstSearchID]
			i.CircuitBreakerFailureThreshold, i.CircuitBreakerOpenSeconds = 3, 60
			resolver[firstSearchID] = i
			start := time.Now()
			_, failed, err := tool.Call(t.Context(), capabilityTestRun, []byte(`{"query":"test"}`))
			if err != nil || failed != (tc.want == CircuitOutcomeFailure) || !slices.Equal(backend.outcomes, []CircuitBreakerOutcome{tc.want}) ||
				backend.releases != 1 || len(store.search.attempts) != 1 || time.Since(start) > 2*time.Second {
				t.Fatalf("failed %t err %v outcomes %v releases %d audit %+v time %v", failed, err, backend.outcomes, backend.releases, store.search.attempts, time.Since(start))
			}
		})
	}
}

func TestWebSearchAuditFailureStopsFallback(t *testing.T) {
	tool, store, _ := searchFixture(t, true, func(*http.Request) (*http.Response, error) {
		return searchReply(503, ""), nil
	})
	store.search.auditErr = errors.New("database unavailable")
	t.Cleanup(func() {
		if n := testutil.ToFloat64(tool.cleanupErrors.WithLabelValues("brave", "audit")); n != 1 {
			t.Errorf("audit errors = %v", n)
		}
	})
	msg, failed, err := tool.Call(t.Context(), capabilityTestRun, []byte(`{"query":"test"}`))
	if err != nil || !failed || !strings.Contains(msg, "audit") || len(store.search.attempts) != 1 {
		t.Fatalf("msg %s err %v attempts %v", msg, err, store.search.attempts)
	}
}

func TestWebSearchMemoryRequiresDailyLimit(t *testing.T) {
	d, err := NewMemoryBackend().Admit(t.Context(), AdmissionSpec{IntegrationID: firstSearchID, AgentRun: true, RequireDailyLimit: true, RatePerSecond: 1, Burst: 1, MaxInFlight: 1})
	if err != nil || d.Granted || d.Reason != ReasonMissingDailyLimit {
		t.Fatalf("missing limit decision %+v err %v", d, err)
	}
}

func TestWebSearchReservesWithPlanAfterApproval(t *testing.T) {
	tool, store, _ := searchFixture(t, false, func(*http.Request) (*http.Response, error) {
		t.Error("dispatched after downgrade exhausted the run budget")
		return searchReply(200, ""), nil
	})
	approvals := &fakeApprovalStore{expires: time.Now().Add(time.Minute)}
	approvals.caps, approvals.running = store.caps, true
	approvals.caps.Policy.Tools[0].Mode = api.AgentCapabilityApprove
	approvals.caps.Plan = api.PlanScale
	ceiling := api.AgentToolCallsPerRunMax[api.PlanPro.PlanIndex()]
	approvals.calls = ceiling
	approvals.decide = func(int) string {
		approvals.caps.Plan = api.PlanPro
		return api.AgentRunApprovalDecisionApprove
	}
	tool.runs = approvals
	srv, _ := serveApprovals(t, approvals, tool)
	cs := connect(t, srv)
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tool.Name(), Arguments: map[string]any{"query": "public"}})
	if err != nil || !res.IsError || !slices.Equal(approvals.budgets, []int{ceiling}) || approvals.calls != ceiling ||
		!slices.Equal(approvals.decisions, []string{"web_search:budget"}) || len(approvals.search.attempts) != 0 {
		t.Fatalf("result=%v err=%v budgets=%v calls=%d decisions=%v", res, err, approvals.budgets, approvals.calls, approvals.decisions)
	}
}

func TestWebSearchAdvertisesBothProviderLimits(t *testing.T) {
	tool, store, _ := searchFixture(t, true, func(*http.Request) (*http.Response, error) {
		t.Error("discovery or invalid query dispatched")
		return searchReply(400, ""), nil
	})
	schema := tool.inputSchemaFor(store.caps)
	properties := schema["properties"].(map[string]any)
	query := properties["query"].(map[string]any)
	if query["maxLength"] != api.AgentSearchTavilyMaxQueryChars || query["pattern"] == nil {
		t.Fatalf("Brave and Tavily limits missing: %v", query)
	}
	cs := connect(t, serveCapabilities(t, store, tool))
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tool.Name(), Arguments: map[string]any{"query": strings.Repeat("x", 401)}})
	if err != nil || !res.IsError || store.calls != 0 || len(store.search.attempts) != 0 {
		t.Fatalf("result=%v err=%v calls=%d", res, err, store.calls)
	}
}

type countingSearchResolver struct {
	searchResolver
	calls     atomic.Int32
	unbounded atomic.Bool
}

func (r *countingSearchResolver) Integration(ctx context.Context, id string) (Integration, error) {
	r.calls.Add(1)
	if _, ok := ctx.Deadline(); !ok {
		r.unbounded.Store(true)
	}
	return r.searchResolver.Integration(ctx, id)
}

func TestWebSearchDiscoveryOnlyForListAndSearch(t *testing.T) {
	tool, store, resolver := searchFixture(t, false, func(*http.Request) (*http.Response, error) {
		t.Error("unexpected search request")
		return searchReply(500, ""), nil
	})
	counted := &countingSearchResolver{searchResolver: resolver}
	tool.handler.Resolver = counted
	store.caps.Policy.Tools = append(store.caps.Policy.Tools, api.AgentCapabilityTool{Name: api.AgentCapabilityWebFetch, Mode: api.AgentCapabilityAllow})
	cs := connect(t, serveCapabilities(t, store, tool, &fakeTool{name: api.AgentCapabilityWebFetch, enabled: true}))
	if _, failed := callText(t, cs, api.AgentCapabilityWebFetch); failed || counted.calls.Load() != 0 {
		t.Fatalf("connect/fetch failed=%t search lookups=%d", failed, counted.calls.Load())
	}
	if names := listed(t, cs); !slices.Contains(names, tool.Name()) || counted.calls.Load() != 1 || counted.unbounded.Load() {
		t.Fatalf("tools=%v lookups=%d unbounded=%t", names, counted.calls.Load(), counted.unbounded.Load())
	}
}

func TestWebSearchRefusedBeforeApproval(t *testing.T) {
	for _, tc := range []struct {
		name    string
		missing bool
		calls   int
		charged int
		want    []string
	}{
		{"already exhausted", false, 1, 0, []string{"web_search:budget"}},
		// No approval is requested, but the failed call is still charged so
		// a model retrying a broken integration cannot loop forever.
		{"missing key", true, 0, 1, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool, store, _ := searchFixture(t, false, func(*http.Request) (*http.Response, error) {
				t.Error("unexpected dispatch")
				return searchReply(500, ""), nil
			})
			a := &fakeApprovalStore{expires: time.Now().Add(time.Minute), decide: func(int) string { return api.AgentRunApprovalDecisionApprove }}
			a.caps, a.running, a.calls = store.caps, true, tc.calls
			a.caps.Policy.Tools[0].Mode = api.AgentCapabilityApprove
			a.caps.Policy.Budgets = &api.AgentCapabilityBudgets{ToolCalls: 1}
			a.search.missing = tc.missing
			tool.runs = a
			srv, _ := serveApprovals(t, a, tool)
			cs := connect(t, srv)
			res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tool.Name(), Arguments: map[string]any{"query": "weather"}})
			if err != nil || !res.IsError || len(a.requests) != 0 || a.reads != 0 || len(a.budgets) != tc.charged || !slices.Equal(a.decisions, tc.want) {
				t.Fatalf("result=%v err=%v approvals=%d reads=%d budgets=%v decisions=%v", res, err, len(a.requests), a.reads, a.budgets, a.decisions)
			}
		})
	}
}

// A policy edit racing the availability check is transient: discovery keeps
// the tool, and a call reports a temporary failure, not a configuration error.
func TestWebSearchPolicyRaceStaysListed(t *testing.T) {
	tool, store, _ := searchFixture(t, false, func(*http.Request) (*http.Response, error) {
		t.Error("search dispatched")
		return searchReply(403, ""), nil
	})
	store.search.revision.Policy = 42 // resolver still reports the old revision
	cs := connect(t, serveCapabilities(t, store, tool))
	if names := listed(t, cs); !slices.Equal(names, []string{"web_search"}) {
		t.Fatalf("discovery = %v", names)
	}
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "web_search", Arguments: map[string]any{"query": "hello"}})
	if err != nil || !res.IsError {
		t.Fatalf("response %v err %v", res, err)
	}
	if msg := res.Content[0].(*mcp.TextContent).Text; !strings.Contains(msg, "temporarily unavailable") {
		t.Fatalf("message %q", msg)
	}
}
