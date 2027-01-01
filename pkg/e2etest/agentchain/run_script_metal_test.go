//go:build metal

// adr: 20270101112736 — a run in a real VM follows a stored script in place of
// its agent's harness: its tool calls go through the agent's rules, its model
// call reaches the provider, and a step that fails names itself.
package agentchain_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// scriptSource looks an invoice up, and then does what its inputs say.
const scriptSource = `from gregale_run import ask, expect, finish, inputs, sh, tool

seen = tool("look up", "billing__lookup_invoice", {"id": inputs["id"]})
expect("refunds=0" in seen, "the invoice has refunds")
total = int(sh("add up", "echo $((40 + 2))"))
if inputs.get("judge"):
    ask("judge " + inputs["id"], "ping", {"type": "object"}, "claude-haiku-4-5")
if inputs.get("refund"):
    tool("pay back", "billing__refund", {"id": inputs["id"]})
finish({"total": total, "seen": seen})
`

func TestMetalAgentRunScript(t *testing.T) {
	billing := &billingServer{}
	origin, caFile := startBillingServer(t, billing)
	// A run that started the harness would end with its result.
	harness := "#!/bin/sh\nmkdir -p /work/output\necho '{\"total\":0,\"seen\":\"the harness ran\"}' >/work/output/result.json\n"
	c := startWorkspaceChain(t, map[string]string{"usr/local/bin/claude": harness}, "FAAS_OUTBOUND_AGENT_CONNECTIONS=1", "SSL_CERT_FILE="+caFile)
	dropDiskFloor(t, c.pool)
	releaseFlag(t, context.Background(), c.pool, platformflags.AgentRunScripts)

	var integration api.OutboundIntegrationOffer
	c.client.do(http.MethodPost, "/v1/outbound/integrations", api.CreateOutboundIntegrationRequest{Name: "billing", Origin: origin,
		AllowedMethods: []string{http.MethodPost}, AllowedPathPrefixes: []string{"/mcp"}}, &integration)
	c.client.do(http.MethodPut, "/v1/outbound/integrations/"+integration.ID+"/credential", api.PutOutboundCredentialRequest{Authorization: connectionsCredential}, nil)
	c.client.do(http.MethodPost, "/v1/agents", api.CreateAgentRequest{Name: "billing", AgentVersionSpec: api.AgentVersionSpec{
		Harness: api.AgentHarness{Preset: "claude-code"}, PromptTemplate: "Check the invoice.", TimeoutSec: 300,
		ResultSchema: json.RawMessage(`{"type":"object","required":["total","seen"],"properties":{"total":{"type":"integer"},"seen":{"type":"string"}}}`),
		Integrations: map[string]string{"anthropic": c.integration}, AIBudgetMillicents: 200_000, KeepWorkspace: true,
		CapabilityPolicy: &api.AgentCapabilityPolicy{Data: &api.AgentCapabilityData{Connections: []api.AgentConnection{
			{Name: "billing", Integration: integration.ID, Path: "/mcp", Trusted: true, Tools: []api.AgentConnectionTool{
				{Name: "lookup_invoice", ReadOnly: true}, {Name: "refund"}}}}}}}}, nil)
	c.client.do(http.MethodPut, "/v1/agents/billing/scripts/check", api.PutAgentScriptRequest{Source: scriptSource}, nil)

	sub := func(name string, body func(client apiClient)) {
		t.Run(name, func(t *testing.T) {
			client := c.client
			client.t = t
			body(client)
		})
	}
	start := func(client apiClient, inputs string) api.AgentRun {
		var run api.AgentRun
		client.do(http.MethodPost, "/v1/agents/billing/runs", api.CreateAgentRunRequest{Script: "check", Inputs: json.RawMessage(inputs)}, &run)
		return run
	}
	requireDone := func(client apiClient, run api.AgentRun) {
		client.t.Helper()
		run = client.awaitRun(run)
		outputs := client.outputs(run.ID)
		client.t.Logf("%s, script %+v, usage %+v, result %s", run.State, run.Script, run.Usage, outputs.Result)
		var result struct {
			Total int
			Seen  string
		}
		if run.State != "succeeded" || json.Unmarshal(outputs.Result, &result) != nil || result.Total != 42 || !strings.Contains(result.Seen, "lookup_invoice inv-") {
			client.t.Fatalf("run is %s %+v with result %s\n%s", run.State, run.Outcome, outputs.Result, outputs.LogTail)
		}
		if run.Script == nil || run.Script.Name != "check" || run.Script.Revision != 1 || run.Script.State != api.AgentRunScriptCompleted {
			client.t.Errorf("the run's script is %+v", run.Script)
		}
		if run.Usage == nil || run.Usage.ModelCalls != 0 || run.Usage.ModelSpendMillicents != 0 {
			client.t.Errorf("a script without ask() used %+v, want no model call", run.Usage)
		}
	}
	requireStopped := func(client apiClient, run api.AgentRun, step, why string) {
		client.t.Helper()
		run = client.awaitRun(run)
		client.t.Logf("%s, outcome %+v, script %+v, usage %+v", run.State, run.Outcome, run.Script, run.Usage)
		if run.State != "failed" || run.Outcome == nil || run.Outcome.Code != api.AgentOutcomeScriptStopped || !strings.Contains(run.Outcome.Message, why) {
			client.t.Fatalf("run is %s %+v, want it stopped because %q\n%s", run.State, run.Outcome, why, client.outputs(run.ID).LogTail)
		}
		if run.Script == nil || run.Script.State != api.AgentRunScriptStopped || run.Script.StoppedAtStep != step {
			client.t.Errorf("the run's script is %+v, want it stopped at %q", run.Script, step)
		}
	}

	sub("the steps run without a model", func(client apiClient) {
		requireDone(client, start(client, `{"id":"inv-1"}`))
	})
	sub("its model call reaches the provider", func(client apiClient) {
		// Anthropic refuses the placeholder key, which stops the script there.
		requireStopped(client, start(client, `{"id":"inv-2","judge":true}`), "judge inv-2", "HTTP 401")
	})
	sub("a tool that acts waits for the seller", func(client apiClient) {
		run := start(client, `{"id":"inv-3","refund":true}`)
		held := client.awaitApproval(run.ID, 1)
		if held.Tool != "billing__refund" || len(billing.refunded()) != 0 {
			client.t.Fatalf("held call %+v after refunds %v", held, billing.refunded())
		}
		client.do(http.MethodPost, "/v1/agent-runs/"+run.ID+"/approvals/"+held.ID, api.DecideAgentRunApprovalRequest{Decision: "approve"}, nil)
		requireDone(client, run)
		if refunds := billing.refunded(); !slices.Equal(refunds, []string{"inv-3"}) {
			client.t.Errorf("refunds %v, want the approved one", refunds)
		}
	})
	sub("it stops when the world changed", func(client apiClient) {
		requireStopped(client, start(client, `{"id":"inv-4"}`), "look up", "the invoice has refunds")
	})
}
