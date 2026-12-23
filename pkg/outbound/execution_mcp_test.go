// adr: 20261215193000
package outbound

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentmcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/workloadidentity"
)

// Run the published JavaScript with the guest helper's contract. Both host
// transports pass through the real handler and a private TLS fixture.
func TestRunMCPTransports(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node.js unavailable")
	}
	var received atomic.Int32
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Add(1)
		var rpc struct {
			ID     int
			Method string
			Params struct {
				Name      string
				Arguments map[string]string
			}
		}
		if json.NewDecoder(r.Body).Decode(&rpc) != nil || r.URL.Path != "/mcp" || r.Method != "POST" ||
			r.Header.Get("Authorization") != "Bearer provider-secret" || r.Header.Get(ExecutionIdentityHeader) != "" ||
			r.Header.Get("Mcp-Protocol-Version") != api.MCPProtocolVersion || r.Header.Get("Mcp-Method") != rpc.Method ||
			r.Header.Get("Mcp-Name") != rpc.Params.Name || r.Header.Get("Accept") != "application/json, text/event-stream" {
			t.Error("invalid authenticated MCP request")
			w.WriteHeader(400)
			return
		}
		var result json.RawMessage
		switch rpc.Method {
		case "server/discover":
			result = json.RawMessage(`{"supportedVersions":["2026-07-28"],"capabilities":{"tools":{}}}`)
		case "tools/list":
			result = json.RawMessage(`{"tools":[{"name":"search","annotations":{"readOnlyHint":true},"inputSchema":{"type":"object"}}]}`)
		case "tools/call":
			if rpc.Params.Name != "search" || rpc.Params.Arguments["q"] != "Gregale" {
				t.Error("wrong tool or arguments")
			}
			result = json.RawMessage(`{"content":[{"type":"text","text":"found"}]}`)
		default:
			t.Error("unexpected provider method")
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": rpc.ID, "result": result})
	}))
	defer provider.Close()
	id := uuid.NewString()
	integration, err := NewIntegration(id, provider.URL, "unused", nil, 100, 10, 10, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	run := ExecutionIdentity{AccountID: uuid.NewString(), ExecutionID: uuid.NewString(), LeaseToken: uuid.NewString()}
	integration.AccountID = run.AccountID
	integration.OwnerKind = IntegrationOwnerCustomer
	integration.ProviderAuthMode = ProviderAuthManaged
	integration.CredentialSource = CredentialSourceCustomerSealed
	integration.AllowedMethods = []string{"POST"}
	integration.AllowedPathPrefixes = []string{"/mcp"}
	resolver, err := NewStaticResolver([]Integration{integration})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(resolver, NewMemoryBackend(), provider.Client())
	if err != nil {
		t.Fatal(err)
	}
	signer, jwks := testWorkloadSigner(t, workloadidentity.DefaultIssuer)
	handler.ExecutionIdentityVerifier, err = NewWorkloadIdentityVerifier(jwks, workloadidentity.DefaultIssuer)
	if err != nil {
		t.Fatal(err)
	}
	handler.ExecutionAuthorizer = &executionAuthorizerStub{allowed: true}
	handler.CredentialResolver = &changingCredential{value: "Bearer provider-secret"}
	task, err := agentmcp.Definition("docs", 1, uuid.NewString(), id, "/mcp", []string{"search"})
	if err != nil {
		t.Fatal(err)
	}
	for _, transport := range []string{"broker", "relay"} {
		t.Run(transport, func(t *testing.T) {
			received.Store(0)
			token := testExecutionToken(t, signer, time.Now(), run.AccountID, run.ExecutionID, run.LeaseToken, id)
			guest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if transport == "broker" {
					r.Header.Set(ExecutionIdentityHeader, token)
				} else {
					r = r.WithContext(withRelayPrincipal(r.Context(), relayPrincipal{execution: &run, executionIntegrations: map[string]struct{}{id: {}}}))
				}
				handler.ServeHTTP(w, r)
			}))
			defer guest.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "node", "--input-type=module", "-e", `
				import {readFileSync} from "node:fs";
				const {default:run}=await import("data:text/javascript;base64,"+readFileSync(0).toString("base64"));
				const outbound={async request(id,{method,path,body}){
				  const res=await fetch(process.argv[1]+"/i/"+id+path,{method,headers:{"content-type":"application/json"},body:JSON.stringify(body)});
				  return {status:res.status,headers:Object.fromEntries(res.headers),body:await res.text()};
				}};
				console.log(JSON.stringify(await run({operation:"call",name:"search",arguments:{q:"Gregale"}},{outbound})));
			`, guest.URL)
			cmd.Stdin = strings.NewReader(task.Definition.Source)
			out, err := cmd.CombinedOutput()
			if err != nil || strings.TrimSpace(string(out)) != `{"status":"completed","name":"search","text":["found"]}` || received.Load() != 3 {
				t.Fatalf("received %d calls, adapter %v: %.240s", received.Load(), err, out)
			}
		})
	}
}

func TestRunMCPLeavesOtherRequestsAlone(t *testing.T) {
	for _, raw := range []string{`{"text":"gregale-agent-mcp"}`, `{"jsonrpc":"2.0","method":"tools/call","params":{"name":"x","_meta":{}}}`} {
		req := httptest.NewRequest("POST", "/i/id/mcp", strings.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		_, ok, err := prepareRunMCP(req)
		body, readErr := io.ReadAll(req.Body)
		if ok || err != nil || readErr != nil || string(body) != raw || len(req.Header) != 1 || req.GetBody != nil {
			t.Fatal("changed ordinary Run request")
		}
	}
}
