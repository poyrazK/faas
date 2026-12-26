//go:build metal

// adr: 20261225190100 — agentd stops while real run VMs work: the next agentd
// takes the runs over, nothing starts twice, and a run nobody takes is stopped.
package agentchain_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/e2etest"
)

// tickHarness prints one numbered line a second, as many as its prompt says,
// and calls the model every fifth second. Its result says which process did
// the work and how each model call was answered.
const tickHarness = `const fs=require("fs");(async()=>{const n=+fs.readFileSync("/input/prompt.txt","utf8").trim(),calls=[];` +
	`fs.appendFileSync("/work/starts","x");for(let i=0;i<n;i++){console.log("tick "+i+".");if(i%5===0){try{calls.push((await fetch(` +
	`process.env.ANTHROPIC_BASE_URL+"/v1/messages",{method:"POST",headers:{"content-type":"application/json",` +
	`"anthropic-version":"2023-06-01","x-api-key":"relay"},body:JSON.stringify({model:"claude-haiku-4-5",max_tokens:8,` +
	`messages:[{role:"user",content:"ping"}]})})).status)}catch(e){calls.push(String(e))}}` +
	`await new Promise(r=>setTimeout(r,1000))}fs.mkdirSync("/work/output",{recursive:true});` +
	`fs.writeFileSync("/work/output/result.json",JSON.stringify({ticks:n,starts:fs.readFileSync("/work/starts","utf8").length,calls}))})()`

func TestMetalAgentRunsSurviveAnAgentdRestart(t *testing.T) {
	base := os.Getenv("FAAS_E2E_AGENT_RUN_BASE")
	if base == "" || os.Getenv("FAAS_TEST_KERNEL") == "" {
		t.Skip("set FAAS_E2E_AGENT_RUN_BASE (an agent-base ext4 with this checkout's guest-init) and FAAS_TEST_KERNEL")
	}
	ctx := context.Background()
	storageRoot := moveStorage(t)
	admitAgentBase(t, ctx, base)
	pool := pgtest.OpenMigrated(t)
	h := e2etest.Start(t, pool, e2etest.APID|e2etest.Schedd|e2etest.VMMD|e2etest.GatewaySynthStub|e2etest.Agentd|e2etest.Outboundd,
		"FAAS_STORAGE_ROOT="+storageRoot, "FAAS_AI_GATEWAY_ENABLED=1", "FAAS_SCHEDD_AGENT_RUNS=1", "FAAS_SCHEDD_AGENT_RUN_NODES=default-local",
		"FAAS_VMMD_AGENT_RUNS=1", "FAAS_AGENTD_RUN_HANDOVER=1", "FAAS_SCHEDD_AGENT_RUN_BASE_KEY="+base,
		"FAAS_SCHEDD_AGENT_RUN_LAYER_KEY="+agentLayer(t, t.TempDir()))
	defer func() {
		if t.Failed() {
			h.DumpLogs(t)
		}
	}()
	client := apiClient{t: t, base: h.APIDURL, token: h.SeedAccount(ctx, api.PlanPro, "handover")}
	var integration api.OutboundIntegrationOffer
	client.do(http.MethodPost, "/v1/outbound/integrations", api.CreateOutboundIntegrationRequest{Name: "anthropic", Origin: "https://api.anthropic.com",
		AllowedMethods: []string{http.MethodPost}, AllowedPathPrefixes: []string{"/v1"}, AIProvider: "anthropic"}, &integration)
	client.do(http.MethodPut, "/v1/outbound/integrations/"+integration.ID+"/credential", api.PutOutboundCredentialRequest{Authorization: "sk-ant-e2e-placeholder"}, nil)
	client.do(http.MethodPut, "/v1/outbound/integrations/"+integration.ID+"/ai-prices", api.PutOutboundAIPricesRequest{Entries: []api.OutboundAIPriceEntry{
		{ModelPrefix: "claude-", InputMillicentsPerMTok: 300_000, OutputMillicentsPerMTok: 1_500_000}}}, nil)
	client.do(http.MethodPost, "/v1/agents", api.CreateAgentRequest{Name: "ticks", AgentVersionSpec: api.AgentVersionSpec{
		Harness: api.AgentHarness{Preset: "claude-code", Run: []string{"node", "-e", tickHarness}}, PromptTemplate: "{{prompt}}", TimeoutSec: 600,
		Integrations: map[string]string{"anthropic": integration.ID}, AIBudgetMillicents: 200_000}}, nil)

	t.Run("two restarts", func(t *testing.T) {
		client := client
		client.t = t
		long, short, cancelled := client.startTicks(60), client.startTicks(12), client.startTicks(400)
		for _, id := range []string{long, short, cancelled} {
			client.awaitRunning(id)
		}
		time.Sleep(4 * time.Second)
		stopAgentd(t, h)
		client.do(http.MethodDelete, "/v1/agent-runs/"+cancelled, nil, nil)
		time.Sleep(14 * time.Second) // The short run ends with no agentd there.
		if run := client.run(short); run.FinishedAt != nil {
			t.Fatalf("run %+v ended without an agentd", run)
		}
		if err := h.StartAgentd(); err != nil {
			t.Fatal(err)
		}
		client.requireTicks(client.awaitEnd(short, time.Minute), 12)
		if run := client.awaitEnd(cancelled, time.Minute); run.State != "cancelled" || run.Attempt != 1 {
			t.Fatalf("run cancelled between two agentds: %+v outcome %+v", run, run.Outcome)
		}
		stopAgentd(t, h)
		if err := h.StartAgentd(); err != nil {
			t.Fatal(err)
		}
		client.requireTicks(client.awaitEnd(long, 3*time.Minute), 60)
	})

	t.Run("no agentd comes back", func(t *testing.T) {
		client := client
		client.t = t
		id := client.startTicks(500)
		client.awaitRunning(id)
		stopAgentd(t, h)
		left := time.Now()
		if firecrackers(t) == 0 {
			t.Fatal("the run's VM stopped with agentd")
		}
		for firecrackers(t) != 0 {
			if time.Since(left) > (api.AgentRunHandoverSec+30)*time.Second {
				t.Fatalf("the run's VM still runs %s after its agentd left", time.Since(left))
			}
			time.Sleep(time.Second)
		}
		t.Logf("the VM was stopped after %s", time.Since(left).Round(time.Second))
		if err := h.StartAgentd(); err != nil {
			t.Fatal(err)
		}
		run := client.awaitEnd(id, 2*time.Minute)
		if run.State != "failed" || run.Outcome == nil {
			t.Fatalf("run %+v outcome %+v, want failed", run, run.Outcome)
		}
		t.Logf("outcome %+v", *run.Outcome)
	})
}

// stopAgentd stops agentd, which must hand its runs over well before systemd
// would kill it.
func stopAgentd(t *testing.T, h *e2etest.Harness) {
	t.Helper()
	took, err := h.StopAgentd()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("agentd stopped in %s", took.Round(time.Millisecond))
	if took > api.AgentRunHandoverDrainSec*time.Second {
		t.Fatalf("agentd took %s to stop", took)
	}
}

// firecrackers counts the host's Firecracker processes. The metal runner
// holds the host lock and starts with none, so they are this test's.
func firecrackers(t *testing.T) int {
	t.Helper()
	exes, err := filepath.Glob("/proc/[0-9]*/exe")
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, exe := range exes {
		if target, err := os.Readlink(exe); err == nil && strings.HasPrefix(filepath.Base(target), "firecracker") {
			count++
		}
	}
	return count
}

func (c apiClient) startTicks(n int) string {
	c.t.Helper()
	prompt := strconv.Itoa(n)
	var run api.AgentRun
	c.do(http.MethodPost, "/v1/agents/ticks/runs", api.CreateAgentRunRequest{Prompt: &prompt}, &run)
	return run.ID
}

func (c apiClient) run(id string) api.AgentRun {
	c.t.Helper()
	var run api.AgentRun
	c.do(http.MethodGet, "/v1/agent-runs/"+id, nil, &run)
	return run
}

// awaitRunning waits until the run's own process has called the model.
func (c apiClient) awaitRunning(id string) {
	c.t.Helper()
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(500 * time.Millisecond) {
		run := c.run(id)
		if run.FinishedAt != nil || time.Now().After(deadline) {
			c.t.Fatalf("run %+v outcome %+v, want it at work", run, run.Outcome)
		}
		if run.State == "running" && run.Usage != nil && run.Usage.ModelCalls > 0 {
			return
		}
	}
}

func (c apiClient) awaitEnd(id string, within time.Duration) api.AgentRun {
	c.t.Helper()
	for deadline := time.Now().Add(within); ; time.Sleep(500 * time.Millisecond) {
		run := c.run(id)
		if run.FinishedAt != nil {
			return run
		}
		if time.Now().After(deadline) {
			c.t.Fatalf("run %s is still %s after %s", id, run.State, within)
		}
	}
}

// requireTicks checks that one process did the run from start to end, that
// none of its output was lost or repeated, and that its model calls were
// authorized throughout: Anthropic's 401 for the placeholder key is the
// evidence that a call got past outboundd.
func (c apiClient) requireTicks(run api.AgentRun, n int) {
	c.t.Helper()
	out := c.outputs(run.ID)
	var result struct {
		Ticks, Starts int
		Calls         []any
	}
	if run.State != "succeeded" || run.Attempt != 1 || json.Unmarshal(out.Result, &result) != nil || result.Ticks != n || result.Starts != 1 {
		c.t.Fatalf("run %+v outcome %+v result %s\n%s", run, run.Outcome, out.Result, out.LogTail)
	}
	if len(result.Calls) != (n+4)/5 || slices.ContainsFunc(result.Calls, func(call any) bool { return call != float64(http.StatusUnauthorized) }) {
		c.t.Fatalf("model calls %v, want %d answered 401", result.Calls, (n+4)/5)
	}
	last := -1
	for i := range n {
		tick := "tick " + strconv.Itoa(i) + "."
		if at := strings.Index(out.LogTail, tick); strings.Count(out.LogTail, tick) != 1 || at < last {
			c.t.Fatalf("%q is missing, repeated or out of order in:\n%s", tick, out.LogTail)
		} else {
			last = at
		}
	}
}
