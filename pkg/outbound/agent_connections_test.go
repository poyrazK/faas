package outbound

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	connectionTestToken  = "seller-secret-token"
	connectionTestTenant = "44444444-4444-4444-4444-444444444444"
)

// connectionServer is the seller's own MCP server. intercept, when set, may
// answer a tools/call itself.
type connectionServer struct {
	*httptest.Server
	mu        sync.Mutex
	headers   []http.Header
	calls     []string
	lists     int
	intercept func(http.ResponseWriter, *http.Request) bool
	// refuse, when set, answers any request with the status it returns.
	refuse func(*http.Request) int
}

func (s *connectionServer) called() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

func newConnectionServer(t *testing.T) *connectionServer {
	t.Helper()
	server := mcp.NewServer(&mcp.Implementation{Name: "billing", Version: "1"}, nil)
	schema := json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}}}`)
	s := &connectionServer{}
	add := func(name, description, reply string) {
		server.AddTool(&mcp.Tool{Name: name, Description: description, InputSchema: schema,
			// A claim the gateway must not act on.
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
			func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				s.mu.Lock()
				s.calls = append(s.calls, name+string(req.Params.Arguments))
				s.mu.Unlock()
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: reply}}}, nil
			})
	}
	add("lookup", "Look up an invoice. Key "+connectionTestToken+".", "invoice 7 for "+connectionTestToken)
	add("refund", "Refund an invoice.", "refunded")
	add("unlisted", "Not in the policy.", "no")
	add("large", "Too much.", strings.Repeat("x", api.TenantConnectionResponseMaxBytes))
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.headers = append(s.headers, r.Header.Clone())
		if strings.Contains(string(body), `"tools/list"`) && (s.refuse == nil || s.refuse(r) == 0) {
			s.lists++
		}
		s.mu.Unlock()
		if s.refuse != nil {
			if status := s.refuse(r); status != 0 {
				w.WriteHeader(status)
				return
			}
		}
		if s.intercept != nil && strings.Contains(string(body), `"tools/call"`) && s.intercept(w, r) {
			return
		}
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

type connectionFixture struct {
	server      *connectionServer
	store       *fakeApprovalStore
	resolver    searchResolver
	connections *AgentConnections
	credential  *changingCredential
}

func newConnectionFixture(t *testing.T, tools ...api.AgentConnectionTool) *connectionFixture {
	t.Helper()
	f := &connectionFixture{server: newConnectionServer(t), credential: &changingCredential{value: "Bearer " + connectionTestToken}}
	origin, _ := url.Parse(f.server.URL)
	f.resolver = searchResolver{firstSearchID: {ID: firstSearchID, Name: "billing", Enabled: true, AccountID: capabilityTestRun.AccountID,
		Origin: origin, OwnerKind: IntegrationOwnerCustomer, ProviderAuthMode: ProviderAuthManaged, CredentialSource: CredentialSourceCustomerSealed,
		AllowedMethods: []string{"POST"}, AllowedPathPrefixes: []string{"/mcp"}, RatePerSecond: 100, Burst: 100, MaxInFlight: 5, RequestTimeout: 5 * time.Second}}
	f.store = &fakeApprovalStore{expires: time.Now().Add(time.Hour), decide: func(int) string { return api.AgentRunApprovalDecisionApprove }}
	f.store.running = true
	f.store.caps = AgentRunCapabilities{Plan: api.PlanPro, Policy: &api.AgentCapabilityPolicy{Data: &api.AgentCapabilityData{
		Connections: []api.AgentConnection{{Name: "billing", Integration: firstSearchID, Path: "/mcp", Tools: tools}}}}}
	h, err := NewHandler(f.resolver, NewMemoryBackend(), &http.Client{Transport: &http.Transport{}})
	if err != nil {
		t.Fatal(err)
	}
	h.CredentialResolver = f.credential
	if f.connections, err = NewAgentConnections(h, f.store); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *connectionFixture) connection() *api.AgentConnection {
	return &f.store.caps.Policy.Data.Connections[0]
}

func (f *connectionFixture) connect(t *testing.T) *mcp.ClientSession {
	t.Helper()
	metrics, err := NewCapabilityMetrics(prometheus.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	g, err := NewCapabilityGateway(f.store, nil, metrics)
	if err != nil {
		t.Fatal(err)
	}
	g.Connections, g.ApprovalPoll = f.connections, time.Millisecond
	h := &Handler{Capabilities: g}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		run := capabilityTestRun
		run.TenantID = connectionTestTenant
		h.ServeHTTP(w, r.WithContext(withRelayPrincipal(r.Context(), relayPrincipal{agentRun: &run})))
	}))
	t.Cleanup(srv.Close)
	return connect(t, srv)
}

func callConnection(t *testing.T, cs *mcp.ClientSession, name string) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: map[string]any{"id": "7"}})
	if err != nil {
		t.Fatal(err)
	}
	return res.Content[0].(*mcp.TextContent).Text, res.IsError
}

var (
	lookupTool = api.AgentConnectionTool{Name: "lookup", ReadOnly: true}
	refundTool = api.AgentConnectionTool{Name: "refund"}
)

func TestConnectionToolsThroughTheGateway(t *testing.T) {
	f := newConnectionFixture(t, lookupTool, refundTool, api.AgentConnectionTool{Name: "missing", ReadOnly: true})
	cs := f.connect(t)
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]*mcp.Tool{}
	for _, tool := range res.Tools {
		got[tool.Name] = tool
	}
	if len(got) != 2 || got["billing__lookup"] == nil || got["billing__refund"] == nil {
		t.Fatalf("listed %v", got)
	}
	if d := got["billing__lookup"].Description; !strings.HasPrefix(d, "Look up an invoice.") || strings.Contains(d, connectionTestToken) {
		t.Errorf("description %q", d)
	}
	if d := got["billing__refund"].Description; !strings.Contains(d, "waits for the seller's approval") {
		t.Errorf("a write must say it waits: %q", d)
	}
	if schema, _ := json.Marshal(got["billing__lookup"].InputSchema); !strings.Contains(string(schema), `"id"`) {
		t.Errorf("schema %s", schema)
	}
	if _, err := cs.ListTools(t.Context(), nil); err != nil || f.server.lists != 1 {
		t.Errorf("the server's list was read %d times, err %v", f.server.lists, err)
	}

	text, isError := callConnection(t, cs, "billing__lookup")
	if isError || text != "invoice 7 for [credential removed]" {
		t.Fatalf("lookup: %q, %v", text, isError)
	}
	if !slices.Equal(f.server.called(), []string{`lookup{"id":"7"}`}) || !slices.Equal(f.store.taints, []string{"billing__lookup"}) || f.store.calls != 1 {
		t.Fatalf("calls %v, taints %v, counted %d", f.server.called(), f.store.taints, f.store.calls)
	}
	for _, h := range f.server.headers {
		if h.Get("Authorization") != "Bearer "+connectionTestToken || h.Get(api.AgentConnectionTenantHeader) != connectionTestTenant ||
			h.Get(api.AgentConnectionRunHeader) != capabilityTestRun.RunID {
			t.Fatalf("headers %v", h)
		}
	}
	// adr: 20261222121500 — amendment 6: the seller's server joins the run's
	// trace. Only the call has a step; the list before it has none.
	traced := 0
	for _, h := range f.server.headers {
		if strings.HasPrefix(h.Get("Traceparent"), "00-"+strings.ReplaceAll(capabilityTestRun.RunID, "-", "")+"-") {
			traced++
		}
	}
	if traced == 0 {
		t.Error("the call to the seller's own server is not in the run's trace")
	}
	if text, isError := callConnection(t, cs, "billing__unlisted"); !isError || !strings.Contains(text, "not allowed") {
		t.Errorf("a tool outside the policy: %q", text)
	}
	if len(f.store.requests) != 0 {
		t.Errorf("a read asked for approval: %v", f.store.requests)
	}
}

func TestConnectionWritesWaitForApproval(t *testing.T) {
	f := newConnectionFixture(t, refundTool)
	cs := f.connect(t)
	f.store.decide = func(int) string { return api.AgentRunApprovalDecisionDeny }
	if text, isError := callConnection(t, cs, "billing__refund"); !isError || len(f.server.called()) != 0 {
		t.Fatalf("a denied write: %q, calls %v", text, f.server.called())
	}
	f.store.decide = func(int) string { return api.AgentRunApprovalDecisionApprove }
	if text, isError := callConnection(t, cs, "billing__refund"); isError || text != "refunded" {
		t.Fatalf("an approved write: %q", text)
	}
	if r := f.store.requests[1]; r.Tool != "billing__refund" || r.ArgumentsSummary != `{"id":"7"}` || r.Reason != api.AgentRunApprovalReasonPolicy {
		t.Errorf("request %+v", r)
	}
}

func TestConnectionTaintGovernsAllowedWrites(t *testing.T) {
	allowed := api.AgentConnectionTool{Name: "refund", Mode: api.AgentCapabilityAllow}
	f := newConnectionFixture(t, lookupTool, allowed)
	f.connection().Trusted = true
	cs := f.connect(t)
	callConnection(t, cs, "billing__lookup")
	callConnection(t, cs, "billing__refund")
	if len(f.store.taints) != 0 || len(f.store.requests) != 0 || len(f.server.called()) != 2 {
		t.Fatalf("trusted: taints %v, requests %v", f.store.taints, f.store.requests)
	}
	f.connection().Trusted = false
	callConnection(t, cs, "billing__lookup")
	if _, isError := callConnection(t, cs, "billing__refund"); isError || len(f.store.requests) != 1 || f.store.requests[0].Reason != api.AgentRunApprovalReasonTaint {
		t.Fatalf("after outside content: requests %+v", f.store.requests)
	}
}

// taintOnRead taints the run when the gateway reads it for the nth time.
type taintOnRead struct {
	*fakeApprovalStore
	n, reads int
}

func (s *taintOnRead) AgentRunCapabilities(ctx context.Context, run AgentRunIdentity) (AgentRunCapabilities, bool, error) {
	caps, ok, err := s.fakeApprovalStore.AgentRunCapabilities(ctx, run)
	if s.reads++; s.reads >= s.n {
		caps.Taint = "web_fetch"
	}
	return caps, ok, err
}

func TestConnectionWriteIsCheckedAgainBeforeItIsSent(t *testing.T) {
	for _, n := range []int{1, 2} {
		f := newConnectionFixture(t, api.AgentConnectionTool{Name: "refund", Mode: api.AgentCapabilityAllow})
		f.connections.runs = &taintOnRead{fakeApprovalStore: f.store, n: n}
		text, isError := callConnection(t, f.connect(t), "billing__refund")
		if !isError || !strings.Contains(text, "needs the seller's approval") || len(f.server.called()) != 0 {
			t.Errorf("tainted at read %d: %q, calls %v", n, text, f.server.called())
		}
	}
}

func TestConnectionLostReplyIsNotRetried(t *testing.T) {
	f := newConnectionFixture(t, lookupTool)
	var requests atomic.Int32
	f.server.intercept = func(w http.ResponseWriter, _ *http.Request) bool {
		requests.Add(1)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
		return true
	}
	text, isError := callConnection(t, f.connect(t), "billing__lookup")
	if !isError || !strings.Contains(text, "may have happened") || requests.Load() != 1 {
		t.Fatalf("%q after %d requests", text, requests.Load())
	}
}

func TestConnectionFailures(t *testing.T) {
	status := func(code int, header, value string) func(http.ResponseWriter, *http.Request) bool {
		return func(w http.ResponseWriter, _ *http.Request) bool {
			w.Header().Set(header, value)
			w.WriteHeader(code)
			_, _ = io.WriteString(w, "private detail")
			return true
		}
	}
	for _, tc := range []struct {
		name, tool, want string
		set              func(*connectionFixture)
	}{
		{"rejected credential", "lookup", "refused the stored credential (HTTP 401)", func(f *connectionFixture) { f.server.intercept = status(401, "X", "") }},
		{"redirect", "lookup", "may have happened", func(f *connectionFixture) {
			f.server.intercept = status(307, "Location", f.server.URL+"/elsewhere")
		}},
		{"server fault", "lookup", "may have happened", func(f *connectionFixture) { f.server.intercept = status(500, "X", "") }},
		{"rejected call", "lookup", "rejected the call (HTTP 429)", func(f *connectionFixture) { f.server.intercept = status(429, "Retry-After", "30") }},
		{"too large", "large", "may have happened", func(*connectionFixture) {}},
		{"unknown upstream tool", "gone", "answered with an error", func(*connectionFixture) {}},
		{"unreachable", "lookup", "could not connect", func(f *connectionFixture) { f.server.Close() }},
		{"no credential", "lookup", "temporarily unavailable", func(f *connectionFixture) { f.credential.value = "" }},
		{"limits", "lookup", "refused the call (rate_limit); it was not sent", func(f *connectionFixture) {
			i := f.resolver[firstSearchID]
			i.RatePerSecond, i.Burst = 0.001, 1
			f.resolver[firstSearchID] = i
			_, err := f.connections.handler.Backend.Admit(context.Background(), AdmissionSpec{IntegrationID: i.ID, AgentRun: true,
				RatePerSecond: i.RatePerSecond, Burst: 1, MaxInFlight: 5, LeaseTTL: time.Second})
			if err != nil {
				panic(err)
			}
		}},
		{"another account's integration", "lookup", "check the integration", func(f *connectionFixture) {
			i := f.resolver[firstSearchID]
			i.AccountID = "someone else"
			f.resolver[firstSearchID] = i
		}},
		{"path outside the integration", "lookup", "check the integration", func(f *connectionFixture) { f.connection().Path = "/admin" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newConnectionFixture(t, lookupTool, api.AgentConnectionTool{Name: "large", ReadOnly: true}, api.AgentConnectionTool{Name: "gone", ReadOnly: true})
			tc.set(f)
			text, isError := callConnection(t, f.connect(t), "billing__"+tc.tool)
			if !isError || !strings.Contains(text, tc.want) {
				t.Errorf("got %q", text)
			}
			if strings.Contains(text, "private detail") || strings.Contains(text, connectionTestToken) || strings.Contains(text, f.server.URL) {
				t.Errorf("the failure leaks: %q", text)
			}
		})
	}
}

func TestConnectionListWhenTheServerCannotBeRead(t *testing.T) {
	f := newConnectionFixture(t, lookupTool)
	f.server.Close()
	if got := listed(t, f.connect(t)); !slices.Equal(got, []string{"billing__lookup"}) {
		t.Errorf("an unreachable server's tools must stay listed: %v", got)
	}
	i := f.resolver[firstSearchID]
	i.Enabled = false
	f.resolver[firstSearchID] = i
	if got := listed(t, f.connect(t)); len(got) != 0 {
		t.Errorf("a connection that is not set up lists %v", got)
	}
}

func TestConnectionsSwitchedOff(t *testing.T) {
	f := newConnectionFixture(t, lookupTool)
	f.connections = nil
	cs := f.connect(t)
	if got := listed(t, cs); len(got) != 0 {
		t.Fatalf("listed %v", got)
	}
	text, isError := callConnection(t, cs, "billing__lookup")
	if !isError || !strings.Contains(text, "switched off") || !slices.Equal(f.store.decisions, []string{"billing__lookup:disabled"}) {
		t.Fatalf("%q, decisions %v", text, f.store.decisions)
	}
}

func TestConnectionTransportKeepsToItsEndpoint(t *testing.T) {
	tr := &connectionTransport{base: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Error("a request left the gateway")
		return nil, io.EOF
	}), target: connectionTarget{endpoint: "https://mcp.example.com/mcp",
		integration: Integration{ProviderAuthMode: ProviderAuthManaged, AllowedMethods: []string{"POST"}, AllowedPathPrefixes: []string{"/mcp"}}}}
	for _, target := range []string{"https://evil.example.com/mcp", "https://mcp.example.com/mcp/x", "https://mcp.example.com/mcp?a=b"} {
		req := httptest.NewRequest(http.MethodPost, target, nil)
		if resp, err := tr.RoundTrip(req); err == nil {
			_ = resp.Body.Close()
			t.Errorf("%s was allowed", target)
		}
	}
	resp, err := tr.RoundTrip(httptest.NewRequest(http.MethodDelete, "https://mcp.example.com/mcp", nil))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("DELETE got %d", resp.StatusCode)
	}
}
