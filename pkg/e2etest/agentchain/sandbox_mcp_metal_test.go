//go:build metal

// adr: 20261231093237 — a process in a real sandbox VM calls the account's own
// MCP server through outboundd: it gets the listed tools and no credential,
// and reaches nothing else of the account on the same address.
package agentchain_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// sandboxMCPClient lists the tools, makes the calls its first argument holds
// and asks for the other paths its second one names.
const sandboxMCPClient = `const base=process.env.GREGALE_OUTBOUND_URL;let id=0;const post=(path,body)=>fetch(base+path,{method:"POST",` +
	`headers:{"content-type":"application/json",accept:"application/json, text/event-stream"},body:JSON.stringify(body)});` +
	`const rpc=async(method,params)=>{const r=await post("/mcp",{jsonrpc:"2.0",id:++id,method,params});if(!r.ok)return{status:r.status};return(await r.json()).result};` +
	`(async()=>{const list=await rpc("tools/list",{});const out={status:list.status||200,tools:(list.tools||[]).map(t=>t.name),calls:[],paths:[]};` +
	`for(const name of JSON.parse(process.argv[1])){const r=await rpc("tools/call",{name,arguments:{id:"inv-1"}});out.calls.push({error:!!r.isError,text:(r.content||[]).map(c=>c.text||"").join("")})}` +
	`for(const p of JSON.parse(process.argv[2]))out.paths.push((await post(p,{})).status);console.log(JSON.stringify(out))})().catch(e=>{console.error(e);process.exit(1)})`

type sandboxMCPResult struct {
	Status int `json:"status"`
	connectionsResult
	Paths []int `json:"paths"`
}

func TestMetalSandboxMCP(t *testing.T) {
	base := os.Getenv("FAAS_E2E_AGENT_RUN_BASE")
	if base == "" || os.Getenv("FAAS_TEST_KERNEL") == "" {
		t.Skip("set FAAS_E2E_AGENT_RUN_BASE (an agent-base ext4 with this checkout's guest-init) and FAAS_TEST_KERNEL")
	}
	billing := &billingServer{}
	origin, caFile := startBillingServer(t, billing)
	r := startRecipeTrial(t, context.Background(), base, "FAAS_SANDBOX_MCP=1", "SSL_CERT_FILE="+caFile)

	var integration api.OutboundIntegrationOffer
	r.client.do(http.MethodPost, "/v1/outbound/integrations", api.CreateOutboundIntegrationRequest{Name: "billing", Origin: origin,
		AllowedMethods: []string{http.MethodPost}, AllowedPathPrefixes: []string{"/mcp"}}, &integration)
	r.client.do(http.MethodPut, "/v1/outbound/integrations/"+integration.ID+"/credential", api.PutOutboundCredentialRequest{Authorization: connectionsCredential}, nil)

	ask := func(t *testing.T, id string, tools, paths []string) sandboxMCPResult {
		t.Helper()
		names, _ := json.Marshal(append([]string{}, tools...))
		others, _ := json.Marshal(append([]string{}, paths...))
		got, err := r.d.exec(r.ctx, id, []string{"node", "-e", sandboxMCPClient, string(names), string(others)}, false, false, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		var out sandboxMCPResult
		if got.ExitCode != 0 || json.Unmarshal([]byte(got.Stdout), &out) != nil {
			t.Fatalf("the client in the sandbox: %+v", got)
		}
		if strings.Contains(got.Stdout+got.Stderr, "metal-billing-fixture") {
			t.Errorf("the sandbox was given the credential: %+v", got)
		}
		t.Logf("%s", got.Stdout)
		return out
	}

	t.Run("a sandbox calls the listed tools", func(t *testing.T) {
		r := r
		r.t, r.client.t = t, t
		id := r.openSession(map[string]any{"preset": "codex", "network": map[string]any{"mode": "none"}, "mcp": map[string]any{"calls_per_day": 2,
			"servers": []map[string]any{{"name": "billing", "integration": integration.ID, "path": "/mcp", "tools": []string{"lookup_invoice", "refund"}}}}})
		defer r.client.do(http.MethodDelete, "/v1/sandboxes/"+id, nil, nil)
		var view api.Sandbox
		r.client.do(http.MethodGet, "/v1/sandboxes/"+id, nil, &view)
		if view.MCP == nil || view.MCP.URL != api.SandboxMCPURL {
			t.Errorf("the session shows mcp %+v", view.MCP)
		}
		// The AI integration is the same account's and must stay out of reach.
		got := ask(t, id, []string{"billing__lookup_invoice", "billing__delete_all", "billing__refund", "billing__refund"},
			[]string{"/v1/outbound/" + r.integration + "/v1/messages", "/v1/outbound/" + integration.ID + "/mcp", "/readyz"})
		slices.Sort(got.Tools)
		if !slices.Equal(got.Tools, []string{"billing__lookup_invoice", "billing__refund"}) {
			t.Errorf("offered %v", got.Tools)
		}
		if len(got.Calls) != 4 || got.Calls[0].Error || !strings.Contains(got.Calls[0].Text, "lookup_invoice inv-1") ||
			!got.Calls[1].Error || !strings.Contains(got.Calls[1].Text, "not one of the tools") || got.Calls[2].Error ||
			!got.Calls[3].Error || !strings.Contains(got.Calls[3].Text, "its 2 tool calls for today") {
			t.Errorf("calls %+v", got.Calls)
		}
		if refunds := billing.refunded(); !slices.Equal(refunds, []string{"inv-1"}) {
			t.Errorf("refunds %v", refunds)
		}
		if !slices.Equal(got.Paths, []int{404, 404, 404}) {
			t.Errorf("other paths answered %v", got.Paths)
		}
		billing.mu.Lock()
		defer billing.mu.Unlock()
		if len(billing.seen) != 2 || billing.seen[0].Get(api.SandboxMCPSandboxHeader) != id || billing.seen[0].Get(api.AgentConnectionRunHeader) != "" {
			t.Errorf("the server saw %v", billing.seen)
		}
	})

	t.Run("a sandbox without mcp gets nothing", func(t *testing.T) {
		r := r
		r.t, r.client.t = t, t
		id := r.openSession(map[string]any{"preset": "codex"})
		defer r.client.do(http.MethodDelete, "/v1/sandboxes/"+id, nil, nil)
		if got := ask(t, id, nil, []string{"/v1/outbound/" + integration.ID + "/mcp"}); got.Status != http.StatusForbidden || len(got.Tools) != 0 || !slices.Equal(got.Paths, []int{404}) {
			t.Errorf("got %+v", got)
		}
	})
}
