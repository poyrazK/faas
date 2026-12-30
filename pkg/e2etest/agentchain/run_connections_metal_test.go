//go:build metal

// adr: 20261027090017 — amendment 1: a run in a real VM calls the seller's own
// MCP server through outboundd, which holds the credential; a tool that acts
// waits for the seller, and the server learns whose run it serves.
package agentchain_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	// connectionsAddr is put on this host's loopback for the test. outboundd
	// refuses private and reserved addresses, and the test keeps that guard
	// on, so the address has to be one it takes for public.
	connectionsAddr       = "25.255.255.1" // also in run_agent_chain_metal.sh
	connectionsCredential = "Bearer metal-billing-fixture"
	// connectionsHarness makes the calls its event names, one after another.
	connectionsHarness = `const fs=require("fs");let id=0;const rpc=async(method,params)=>{const r=await fetch(process.env.GREGALE_CAPABILITY_MCP_URL,{method:"POST",` +
		`headers:{"content-type":"application/json",accept:"application/json, text/event-stream"},body:JSON.stringify({jsonrpc:"2.0",id:++id,method,params})});` +
		`const out=await r.json();if(out.error)throw new Error(method+": "+JSON.stringify(out.error));return out.result};(async()=>{` +
		`const result={tools:(await rpc("tools/list",{})).tools.map(t=>t.name),calls:[]};` +
		`for(const call of JSON.parse(fs.readFileSync("/input/event.json","utf8")).calls){const r=await rpc("tools/call",call);` +
		`result.calls.push({error:!!r.isError,text:r.content.map(c=>c.text||"").join("")})}` +
		`fs.mkdirSync("/work/output",{recursive:true});fs.writeFileSync("/work/output/result.json",JSON.stringify(result))` +
		`})().catch(e=>{console.error(e);process.exit(1)})`
)

// billingServer is the seller's MCP server.
type billingServer struct {
	mu      sync.Mutex
	refunds []string
	seen    []http.Header // of each tool call
}

func (b *billingServer) refunded() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.refunds)
}

func (b *billingServer) handler() http.Handler {
	type invoice struct {
		ID string `json:"id"`
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "billing", Version: "1"}, nil)
	add := func(name string, act func(id string)) {
		mcp.AddTool(server, &mcp.Tool{Name: name, Description: name, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
			func(_ context.Context, req *mcp.CallToolRequest, in invoice) (*mcp.CallToolResult, any, error) {
				b.mu.Lock()
				defer b.mu.Unlock()
				b.seen = append(b.seen, req.Extra.Header.Clone())
				act(in.ID)
				text := fmt.Sprintf("%s %s refunds=%d key=%s", name, in.ID, len(b.refunds), connectionsCredential)
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
			})
	}
	add("lookup_invoice", func(string) {})
	add("refund", func(id string) { b.refunds = append(b.refunds, id) })
	add("delete_all", func(string) { b.refunds = append(b.refunds, "deleted") })
	streamable := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, DisableLocalhostProtection: true})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mcp" || r.Header.Get("Authorization") != connectionsCredential {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		streamable.ServeHTTP(w, r)
	})
}

// startBillingServer serves it over HTTPS on connectionsAddr. It returns the
// origin and a CA file that trusts the server beside the host's own roots.
func startBillingServer(t *testing.T, b *billingServer) (origin, caFile string) {
	t.Helper()
	// "replace" also takes over the address an interrupted run left behind.
	if out, err := exec.Command("ip", "addr", "replace", connectionsAddr+"/32", "dev", "lo").CombinedOutput(); err != nil {
		t.Fatalf("add %s to lo: %v: %s", connectionsAddr, err, out)
	}
	t.Cleanup(func() {
		if out, err := exec.Command("ip", "addr", "del", connectionsAddr+"/32", "dev", "lo").CombinedOutput(); err != nil {
			t.Errorf("remove %s from lo: %v: %s", connectionsAddr, err, out)
		}
	})
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPAddresses: []net.IP{net.ParseIP(connectionsAddr)}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	roots, err := os.ReadFile("/etc/ssl/certs/ca-certificates.crt")
	if err != nil {
		t.Fatal(err)
	}
	caFile = filepath.Join(t.TempDir(), "roots.pem")
	if err := os.WriteFile(caFile, append(roots, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...), 0o644); err != nil { //nolint:gosec // public certificates; outboundd reads them
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(connectionsAddr, "0"))
	if err != nil {
		t.Fatal(err)
	}
	server := &httptest.Server{Listener: listener, Config: &http.Server{Handler: b.handler(), ReadHeaderTimeout: 10 * time.Second},
		TLS: &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}, MinVersion: tls.VersionTLS12}}
	server.StartTLS()
	t.Cleanup(server.Close)
	return "https://" + listener.Addr().String(), caFile
}

type connectionsResult struct {
	Tools []string `json:"tools"`
	Calls []struct {
		Error bool   `json:"error"`
		Text  string `json:"text"`
	} `json:"calls"`
}

func TestMetalAgentRunConnections(t *testing.T) {
	billing := &billingServer{}
	origin, caFile := startBillingServer(t, billing)
	c := startWorkspaceChain(t, nil, "FAAS_OUTBOUND_AGENT_CONNECTIONS=1", "SSL_CERT_FILE="+caFile,
		"FAAS_FLAGS_ENABLED=1") // platform tenants come with feature flags

	var integration api.OutboundIntegrationOffer
	c.client.do(http.MethodPost, "/v1/outbound/integrations", api.CreateOutboundIntegrationRequest{Name: "billing", Origin: origin,
		AllowedMethods: []string{http.MethodPost}, AllowedPathPrefixes: []string{"/mcp"}}, &integration)
	credential := func(value string) {
		c.client.do(http.MethodPut, "/v1/outbound/integrations/"+integration.ID+"/credential", api.PutOutboundCredentialRequest{Authorization: value}, nil)
	}
	credential(connectionsCredential)
	var tenant struct {
		ID string `json:"id"`
	}
	c.client.do(http.MethodPost, "/v1/account/platform-tenants", api.CreatePlatformTenantRequest{ExternalRef: "acme", Name: "Acme"}, &tenant)
	c.client.do(http.MethodPost, "/v1/agents", api.CreateAgentRequest{Name: "billing", AgentVersionSpec: api.AgentVersionSpec{
		Harness: api.AgentHarness{Preset: "claude-code", Run: []string{"node", "-e", connectionsHarness}}, PromptTemplate: "Make the calls.", TimeoutSec: 300,
		CapabilityPolicy: &api.AgentCapabilityPolicy{Data: &api.AgentCapabilityData{Connections: []api.AgentConnection{
			{Name: "billing", Integration: integration.ID, Path: "/mcp", Trusted: true, Tools: []api.AgentConnectionTool{
				{Name: "lookup_invoice", ReadOnly: true}, {Name: "refund"}}},
			{Name: "tasks", Provider: "linear", Tools: []api.AgentConnectionTool{{Name: "list_issues", ReadOnly: true}}},
		}}}}}, nil)

	start := func(client apiClient, tools ...string) api.AgentRun {
		type call struct {
			Name      string            `json:"name"`
			Arguments map[string]string `json:"arguments"`
		}
		calls := make([]call, len(tools))
		for i, tool := range tools {
			calls[i] = call{Name: tool, Arguments: map[string]string{"id": fmt.Sprintf("inv-%d", i)}}
		}
		inputs, err := json.Marshal(map[string]any{"calls": calls})
		if err != nil {
			client.t.Fatal(err)
		}
		var run api.AgentRun
		client.do(http.MethodPost, "/v1/agents/billing/runs", api.CreateAgentRunRequest{Tenant: tenant.ID, Inputs: inputs}, &run)
		return run
	}
	finish := func(client apiClient, run api.AgentRun, calls int) connectionsResult {
		client.t.Helper()
		run = client.awaitRun(run)
		outputs := client.outputs(run.ID)
		var got connectionsResult
		if run.State != "succeeded" || json.Unmarshal(outputs.Result, &got) != nil || len(got.Calls) != calls {
			client.t.Fatalf("run %s: outcome %+v, outputs %+v; want %d calls", run.State, run.Outcome, outputs, calls)
		}
		if all := string(outputs.Result) + outputs.LogTail; strings.Contains(all, "metal-billing-fixture") {
			client.t.Errorf("the run was given the credential: %s", all)
		}
		client.t.Logf("tools %v, calls %+v", got.Tools, got.Calls)
		return got
	}
	sub := func(name string, body func(client apiClient)) {
		t.Run(name, func(t *testing.T) {
			client := c.client
			client.t = t
			body(client)
		})
	}

	sub("a run reads through the seller's server", func(client apiClient) {
		run := start(client, "billing__lookup_invoice", "billing__delete_all", "tasks__list_issues")
		got := finish(client, run, 3)
		slices.Sort(got.Tools)
		if !slices.Equal(got.Tools, []string{"billing__lookup_invoice", "billing__refund"}) {
			client.t.Errorf("offered %v, want only the listed tools of a connected server", got.Tools)
		}
		if got.Calls[0].Error || !strings.Contains(got.Calls[0].Text, "lookup_invoice inv-0 refunds=0") {
			client.t.Errorf("the lookup answered %+v", got.Calls[0])
		}
		if !got.Calls[1].Error || !strings.Contains(got.Calls[1].Text, "not allowed by this agent version's capability policy") {
			client.t.Errorf("a tool the policy leaves out answered %+v", got.Calls[1])
		}
		if !got.Calls[2].Error || !strings.Contains(got.Calls[2].Text, "the customer has to connect linear") {
			client.t.Errorf("a provider nobody connected answered %+v", got.Calls[2])
		}
		billing.mu.Lock()
		defer billing.mu.Unlock()
		if len(billing.seen) != 1 || billing.seen[0].Get("Gregale-Tenant") != tenant.ID || billing.seen[0].Get("Gregale-Run") != run.ID {
			client.t.Errorf("the server saw %d calls %v, want one for tenant %s and run %s", len(billing.seen), billing.seen, tenant.ID, run.ID)
		}
	})

	sub("a tool that acts waits for the seller", func(client apiClient) {
		run := start(client, "billing__refund", "billing__refund")
		for i, decision := range []string{"approve", "deny"} {
			held := client.awaitApproval(run.ID, i+1)
			if held.Tool != "billing__refund" || !strings.Contains(held.ArgumentsSummary, fmt.Sprintf("inv-%d", i)) || len(billing.refunded()) != i {
				client.t.Fatalf("held call %+v after refunds %v", held, billing.refunded())
			}
			client.do(http.MethodPost, "/v1/agent-runs/"+run.ID+"/approvals/"+held.ID, api.DecideAgentRunApprovalRequest{Decision: decision}, nil)
		}
		got := finish(client, run, 2)
		if refunds := billing.refunded(); got.Calls[0].Error || !got.Calls[1].Error || !slices.Equal(refunds, []string{"inv-0"}) {
			client.t.Errorf("calls %+v made refunds %v, want only the approved one", got.Calls, refunds)
		}
	})

	sub("a refused credential is reported", func(client apiClient) {
		credential("Bearer wrong")
		if got := finish(client, start(client, "billing__lookup_invoice"), 1); !got.Calls[0].Error || !strings.Contains(got.Calls[0].Text, "HTTP 401") {
			client.t.Errorf("the call answered %+v, want the server's 401", got.Calls[0])
		}
	})
}

// awaitApproval waits for the run's nth held call.
func (c apiClient) awaitApproval(runID string, nth int) api.AgentRunApproval {
	c.t.Helper()
	for deadline := time.Now().Add(3 * time.Minute); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		var list api.AgentRunApprovalList
		c.do(http.MethodGet, "/v1/agent-runs/"+runID+"/approvals", nil, &list)
		if len(list.Items) >= nth {
			return list.Items[nth-1]
		}
	}
	c.t.Fatalf("run %s did not ask for approval %d; outputs %+v", runID, nth, c.outputs(runID))
	return api.AgentRunApproval{}
}
