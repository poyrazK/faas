// adr: 20261215193000
package apidserver_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/agentmcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/executionpayload"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestAgentMCPReviewRequiresDashboardSession(t *testing.T) {
	t.Setenv("FAAS_MCP_PRIVATE_TOOL_INVOCATION", "1")
	t.Setenv("FAAS_AGENT_MCP_OAUTH", "1")
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	e.ConfigureAgentsForTest(t)
	manifest := e.Do(t, "GET", "/v1/agent-tools/.well-known/rap-toolset", nil, nil)
	if manifest.Code != http.StatusOK || !bytes.Contains(manifest.Body.Bytes(), []byte(agentmcp.Propose)) {
		t.Fatal("missing approval tool", manifest.Code)
	}
	for _, method := range []string{"GET", "POST"} {
		rec := e.Do(t, method, agentmcp.ReviewPath+"/"+uuid.NewString(), nil, nil)
		if rec.Code != http.StatusFound {
			t.Fatalf("administrator key alone reached %s review, HTTP %d", method, rec.Code)
		}
	}
	req := httptest.NewRequest("GET", agentmcp.ReviewPath, nil)
	e.AddAdminSession(t, req)
	rec := httptest.NewRecorder()
	(*e.H()).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte("Pending MCP actions")) || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("owner review unavailable", rec.Code, rec.Header().Get("Location"))
	}
}

func TestAgentMCPAdmissionAndReplay(t *testing.T) {
	t.Setenv("FAAS_AGENT_OBSERVABILITY", "1")
	e := apidserver.Setup(t, api.PlanPro)
	identity, restore := apidserver.WithTestIdentities(t)
	defer restore()
	s := *e.S()
	s.WithExecutionAPIEnabled(true).WithExecutionV2Enabled(true).WithExecutionTasksEnabled(true)
	revocations := &memCallbackRevocations{at: make(map[string]time.Time)}
	s.ConfigureAgentsForTest()
	s.SetAgentCallbackRevocationsForTest(revocations)
	ctx, store, account := t.Context(), *e.Store(), e.Acct().ID
	app, err := store.CreateApp(ctx, state.App{AccountID: account, Slug: "reader", Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	inbox := func() (string, string) {
		t.Helper()
		ep, err := store.CreateManagedRealtimeEndpointIfUnderQuota(ctx, state.ManagedRealtimeEndpoint{
			ID: uuid.NewString(), AccountID: account, AppID: app.ID, Enabled: true}, 10, 10)
		if err != nil {
			t.Fatal(err)
		}
		r := e.Do(t, "POST", "/v1/agent-callbacks", api.CreateAgentCallbackRequest{EndpointID: ep.ID,
			ThreadID: "reader", Kinds: []string{api.AgentCallbackKindToolResult}}, nil)
		var cb api.AgentCallbackResponse
		if r.Code != 201 || json.Unmarshal(r.Body.Bytes(), &cb) != nil {
			t.Fatal("callback", r.Code)
		}
		return ep.ID, cb.URL
	}
	ep, callback := inbox()
	other, otherCallback := inbox()
	offer, err := store.CreateOutboundIntegration(ctx, state.OutboundIntegrationOffer{ID: uuid.NewString(),
		AccountID: account, Name: "docs", Origin: "https://example.test", AllowedMethods: []string{"POST"},
		AllowedPathPrefixes: []string{"/mcp"}, Enabled: true, OwnerKind: "customer", CredentialSource: "customer_sealed"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetOutboundCredential(ctx, account, offer.ID, []byte("sealed-provider-credential")); err != nil {
		t.Fatal(err)
	}
	if err := store.SetOutboundIntegrationRunsEnabled(ctx, account, offer.ID, true); err != nil {
		t.Fatal(err)
	}
	task, err := agentmcp.Definition("docs", 1, ep, offer.ID, "/mcp", []string{"search"})
	if err != nil {
		t.Fatal(err)
	}
	if r := e.Do(t, "POST", "/v1/run-tasks", task, nil); r.Code != 201 {
		t.Fatal("publish", r.Code, r.Body.String())
	}
	invoke := func(url, id, op string, args any, status int) {
		t.Helper()
		r := e.Do(t, "POST", "/v1/agent-tools/invoke", map[string]any{"operation": "gregale_" + op, "id": id,
			"group_id": "reader", "callback_url": url, "arguments": args}, nil)
		if r.Code != status {
			t.Fatalf("%s: HTTP %d, want %d: %s", id, r.Code, status, r.Body.String())
		}
	}
	for id, url := range map[string]string{ep: callback, other: otherCallback} {
		invoke(url, "list", "list_mcp_connections", map[string]any{}, 200)
		history, err := store.ReadManagedRealtimeChannelHistory(ctx, id, api.AgentInboxChannel, 0, 10)
		if err != nil || len(history.Messages) != 1 {
			t.Fatal("missing scoped catalog", err)
		}
		raw := history.Messages[0].Data
		if bytes.Contains(raw, []byte("docs")) != (id == ep) || bytes.Contains(raw, []byte(offer.ID)) {
			t.Fatal("wrong connection visibility", string(raw))
		}
	}
	args := map[string]any{"connection": "docs", "version": 1, "name": "search", "arguments": map[string]any{"q": "test"}}
	invoke(otherCallback, "other", "call_mcp_tool", args, 200)
	args["path"] = "/another"
	invoke(callback, "override", "call_mcp_tool", args, 200)
	delete(args, "path")
	args["name"] = "write"
	invoke(callback, "denied", "call_mcp_tool", args, 200)
	args["name"] = "search"
	invoke(callback, "search", "call_mcp_tool", args, 200)
	s.ConfigureAgentsForTest()
	s.SetAgentCallbackRevocationsForTest(revocations)
	invoke(callback, "search", "call_mcp_tool", args, 200)
	args["arguments"] = map[string]string{"q": "changed"}
	invoke(callback, "search", "call_mcp_tool", args, 422)
	if err := store.SetOutboundIntegrationRunsEnabled(ctx, account, offer.ID, false); err != nil {
		t.Fatal(err)
	}
	invoke(callback, "revoked", "call_mcp_tool", args, 200)
	if err := store.SetOutboundIntegrationRunsEnabled(ctx, account, offer.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := store.RetireExecutionTaskVersion(ctx, account, task.Name, task.Version); err != nil {
		t.Fatal(err)
	}
	invoke(callback, "retired", "call_mcp_tool", args, 200)
	args["arguments"] = map[string]string{"q": "test"}
	invoke(callback, "search", "call_mcp_tool", args, 200)
	history, err := store.ReadManagedRealtimeChannelHistory(ctx, ep, api.AgentInboxChannel, 0, 10)
	if err != nil || len(history.Messages) != 5 {
		t.Fatal("expected one catalog and four refusals, no premature completion", err, len(history.Messages))
	}
	invoke(callback, "health", "get_app_health", map[string]any{}, 200)
	history, err = store.ReadManagedRealtimeChannelHistory(ctx, ep, api.AgentInboxChannel, 0, 10)
	if err != nil || len(history.Messages) != 6 || !bytes.Contains(history.Messages[5].Data, []byte("capacity")) {
		t.Fatal("missing app health evidence", err, history.Messages)
	}
	runs, err := store.ListExecutions(ctx, account, 10, 0)
	if err != nil || len(runs) != 1 {
		t.Fatal("expected exactly one admitted Run", err, len(runs))
	}
	claim, err := store.ClaimExecutionForAccount(ctx, account, "schedd", time.Now().UTC(), time.Minute)
	if err != nil || !slices.Equal(claim.OutboundIntegrationIDs, []string{offer.ID}) {
		t.Fatal("integration grant", err)
	}
	payload, err := executionpayload.DecodeRequest(ctx, []*agekey.Identity{identity}, claim.SealedPayload, claim.PayloadKID)
	if err != nil || payload.Source != task.Definition.Source || bytes.Contains(payload.Input, []byte("credential")) ||
		!bytes.Contains(payload.Input, []byte(`"q":"test"`)) {
		t.Fatal("sealed Run input did not match the authorized request", err)
	}
}
