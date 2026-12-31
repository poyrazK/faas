// adr: 20261231093237 — a sandbox session reaches its MCP gateway on the relay
// and nothing else, sees only the tools its creator listed, never the
// credential, and stops at its day's budget or when its grant ends.
package outbound

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/outbound/relaywire"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/workloadidentity"
)

type fakeSandboxMCP struct {
	mu      sync.Mutex
	grants  map[string]agentstore.SandboxMCPGrant // by sandbox and instance
	calls   map[string]int
	refused map[string]int
}

func (f *fakeSandboxMCP) LiveSandboxMCP(_ context.Context, c agentstore.SandboxMCPCaller) (agentstore.SandboxMCPGrant, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	g, ok := f.grants[c.SandboxID+"/"+c.InstanceID]
	return g, ok && c.AccountID == capabilityTestRun.AccountID, nil
}

func (f *fakeSandboxMCP) ReserveSandboxMCPCall(_ context.Context, id string, budget int) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls[id] >= budget {
		return false, nil
	}
	f.calls[id]++
	return true, nil
}

func (f *fakeSandboxMCP) CountRefusedSandboxMCPCall(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refused[id]++
	return nil
}

type sandboxMCPFixture struct {
	server  *connectionServer
	store   *fakeSandboxMCP
	handler *Handler
}

func newSandboxMCPFixture(t *testing.T) *sandboxMCPFixture {
	t.Helper()
	c := newConnectionFixture(t)
	f := &sandboxMCPFixture{server: c.server, handler: c.connections.handler,
		store: &fakeSandboxMCP{grants: map[string]agentstore.SandboxMCPGrant{}, calls: map[string]int{}, refused: map[string]int{}}}
	gateway, err := NewSandboxMCPGateway(f.handler, f.store, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.handler.SandboxMCP = gateway
	return f
}

func (f *sandboxMCPFixture) grant(callsPerDay int, tools ...string) SandboxIdentity {
	id := SandboxIdentity{AccountID: capabilityTestRun.AccountID, SandboxID: uuid.NewString(), InstanceID: "vm-" + uuid.NewString()}
	f.store.grants[id.SandboxID+"/"+id.InstanceID] = agentstore.SandboxMCPGrant{Plan: api.PlanPro, MCP: api.SandboxMCP{CallsPerDay: callsPerDay,
		Servers: []api.SandboxMCPServer{{Name: "billing", Integration: firstSearchID, Path: "/mcp", Tools: tools}}}}
	return id
}

func (f *sandboxMCPFixture) serve(t *testing.T, id SandboxIdentity) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.handler.ServeHTTP(w, r.WithContext(withRelayPrincipal(r.Context(), relayPrincipal{sandbox: &id})))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func toolNames(t *testing.T, cs *mcp.ClientSession) []string {
	t.Helper()
	list, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	return names
}

func TestSandboxMCPCallsTheListedToolsOnly(t *testing.T) {
	f := newSandboxMCPFixture(t)
	id := f.grant(0, "lookup", "refund")
	grant := f.store.grants[id.SandboxID+"/"+id.InstanceID]
	grant.TenantID = connectionTestTenant
	f.store.grants[id.SandboxID+"/"+id.InstanceID] = grant
	cs := connect(t, f.serve(t, id))
	if got := toolNames(t, cs); !slices.Equal(got, []string{"billing__lookup", "billing__refund"}) {
		t.Fatalf("offered %v", got)
	}
	text, isError := callConnection(t, cs, "billing__lookup")
	if isError || !strings.Contains(text, "invoice 7") || strings.Contains(text, connectionTestToken) {
		t.Errorf("lookup = %q, %v", text, isError)
	}
	// A listed tool runs at once, whatever it does and whatever was read before.
	if text, isError := callConnection(t, cs, "billing__refund"); isError || text != "refunded" {
		t.Errorf("refund = %q, %v", text, isError)
	}
	if text, isError := callConnection(t, cs, "billing__unlisted"); !isError || !strings.Contains(text, "not one of the tools this session may call") {
		t.Errorf("unlisted = %q, %v", text, isError)
	}
	if got := f.server.called(); len(got) != 2 {
		t.Errorf("the server was called %v", got)
	}
	last := f.server.headers[len(f.server.headers)-1]
	if last.Get(api.SandboxMCPSandboxHeader) != id.SandboxID || last.Get(api.AgentConnectionTenantHeader) != connectionTestTenant ||
		last.Get(api.AgentConnectionRunHeader) != "" || last.Get("Authorization") != "Bearer "+connectionTestToken {
		t.Errorf("the server saw %v", last)
	}
	if f.store.calls[id.SandboxID] != 2 {
		t.Errorf("counted %d calls", f.store.calls[id.SandboxID])
	}
}

func TestSandboxMCPStopsAtTheDaysBudgetAndWithTheGrant(t *testing.T) {
	f := newSandboxMCPFixture(t)
	id := f.grant(1, "lookup")
	srv := f.serve(t, id)
	cs := connect(t, srv)
	if text, isError := callConnection(t, cs, "billing__lookup"); isError {
		t.Fatalf("first call = %q", text)
	}
	if text, isError := callConnection(t, cs, "billing__lookup"); !isError || !strings.Contains(text, "its 1 tool calls for today") {
		t.Errorf("second call = %q, %v", text, isError)
	}
	if len(f.server.called()) != 1 || f.store.refused[id.SandboxID] != 1 {
		t.Errorf("server called %v, refused %v", f.server.called(), f.store.refused)
	}
	f.store.mu.Lock()
	clear(f.store.grants)
	f.store.mu.Unlock()
	resp, err := http.Post(srv.URL+CapabilityMCPPath, "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("a session without a grant got %d", resp.StatusCode)
	}
}

// Two sessions of one account may name different tools of one server; one's
// cached tool list must not answer the other.
func TestSandboxMCPSessionsDoNotShareToolLists(t *testing.T) {
	f := newSandboxMCPFixture(t)
	first, second := f.grant(0, "lookup"), f.grant(0, "refund")
	if got := toolNames(t, connect(t, f.serve(t, first))); !slices.Equal(got, []string{"billing__lookup"}) {
		t.Errorf("first is offered %v", got)
	}
	if got := toolNames(t, connect(t, f.serve(t, second))); !slices.Equal(got, []string{"billing__refund"}) {
		t.Errorf("second is offered %v", got)
	}
}

func TestSandboxRelayReachesOnlyTheGateway(t *testing.T) {
	f := newSandboxMCPFixture(t)
	id := f.grant(0, "lookup")
	srv := f.serve(t, id)
	for _, path := range []string{"/", "/readyz", "/v1/outbound/" + firstSearchID + "/mcp", "/" + firstSearchID + "/mcp", RoutePrefix + "x/v1/chat/completions",
		api.OutboundAIPromptPrefix + "x", CapabilityMCPPath + "/", "/%6dcp"} {
		resp, err := http.Post(srv.URL+path, "application/json", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s answered %d", path, resp.StatusCode)
		}
	}
	if len(f.server.headers) != 0 {
		t.Errorf("the server saw %d requests", len(f.server.headers))
	}
	// Off, the gateway's own path is not found either, and an agent run's
	// gateway does not answer a session.
	f.handler.SandboxMCP, f.handler.Capabilities = nil, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("a session reached the runs' gateway") })
	resp, err := http.Post(srv.URL+CapabilityMCPPath, "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("off answered %d", resp.StatusCode)
	}
	// A run or an app on the sessions' gateway is not found.
	g, err := NewSandboxMCPGateway(f.handler, f.store, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []relayPrincipal{{agentRun: &capabilityTestRun}, {app: WorkloadIdentity{AccountID: id.AccountID, AppID: "app"}}} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, CapabilityMCPPath, strings.NewReader("{}"))
		g.ServeHTTP(w, r.WithContext(withRelayPrincipal(r.Context(), p)))
		if w.Code != http.StatusNotFound {
			t.Errorf("%+v got %d", p, w.Code)
		}
	}
}

func TestReadRelayPrincipalAcceptsSandboxes(t *testing.T) {
	signer, jwks := testWorkloadSigner(t, workloadidentity.DefaultIssuer)
	verifier, err := NewWorkloadIdentityVerifier(jwks, workloadidentity.DefaultIssuer)
	if err != nil {
		t.Fatal(err)
	}
	account, sandbox := uuid.NewString(), uuid.NewString()
	token, err := signer.MintSandboxRelay(time.Now(), account, sandbox, "vm-1")
	if err != nil {
		t.Fatal(err)
	}
	raw := token.BearerValue()
	p, err := readRelayPrincipal(preambleConn(t, relaywire.Preamble{Assertion: raw}), verifier)
	if err != nil || p.sandbox == nil || *p.sandbox != (SandboxIdentity{AccountID: account, SandboxID: sandbox, InstanceID: "vm-1"}) || p.accountID() != account || p.agentRun != nil {
		t.Fatalf("principal = %+v, %v", p, err)
	}
	ctx := withRelayPrincipal(t.Context(), p)
	if _, ok := relayIdentityFromContext(ctx); ok {
		t.Error("a session passed as an app")
	}
	if _, ok := relayAgentRunFromContext(ctx); ok {
		t.Error("a session passed as an agent run")
	}
	if _, err := verifier.VerifyRelay(raw); err == nil {
		t.Error("a session's assertion passed as an app's")
	}
	if _, err := verifier.VerifyAgentRunRelay(raw); err == nil {
		t.Error("a session's assertion passed as an agent run's")
	}
	if _, err := verifier.VerifyExecutionRelay(raw); err == nil {
		t.Error("a session's assertion passed as a Run's")
	}
	if _, err := readRelayPrincipal(preambleConn(t, relaywire.Preamble{Assertion: raw, ExecutionIntegrations: []string{uuid.NewString()}}), verifier); err == nil {
		t.Error("a session's assertion passed with a grant list")
	}
	// The token a session mints for its own identity is no relay assertion.
	own, err := signer.MintSandbox(time.Now(), account, sandbox, "ci-runner", "sts.amazonaws.com")
	if err != nil {
		t.Fatal(err)
	}
	run, err := signer.MintAgentRun(time.Now(), agentRunClaims(), workloadidentity.OutboundRelayAudience)
	if err != nil {
		t.Fatal(err)
	}
	app, err := signer.Mint(time.Now(), account, "app", "vm-1", workloadidentity.OutboundRelayAudience)
	if err != nil {
		t.Fatal(err)
	}
	old, err := signer.MintSandboxRelay(time.Now().Add(-time.Hour), account, sandbox, "vm-1")
	if err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string]string{"its own identity token": own.AccessToken, "a run's": run.BearerValue(), "an app's": app.AccessToken, "an expired one": old.BearerValue(), "none": ""} {
		if got, err := verifier.VerifySandboxRelay(raw); err == nil {
			t.Errorf("%s passed as a session's: %+v", name, got)
		}
	}
	for name, id := range map[string][3]string{"account": {"x", sandbox, "vm"}, "sandbox": {account, "x", "vm"}, "instance": {account, sandbox, ""}} {
		if _, err := signer.MintSandboxRelay(time.Now(), id[0], id[1], id[2]); err == nil {
			t.Errorf("minted without a valid %s", name)
		}
	}
}
