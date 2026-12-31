//go:build metal

// adr: 20261224110000 — an agent run whose machine or daemon is lost starts
// again once, unless it may have acted outside its VM. adr: 20261225190100 —
// a run outlives the agentd that drives it.
package agentchain_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/e2etest"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// recoveryHarness calls the model, then counts seconds for a while with a
// call every fifth. Its boot names the VM's life: a run that started again
// reports another one. A prompt of "act" lets the provider call an MCP
// server, so the run may have acted; Anthropic refuses the placeholder key.
const recoveryHarness = `const fs=require("fs"),boot=require("crypto").randomUUID(),calls=[];` +
	`const act=fs.readFileSync("/input/prompt.txt","utf8").trim()==="act";` +
	`const call=async()=>{let status=0;try{const body={model:"claude-haiku-4-5",max_tokens:8,messages:[{role:"user",content:"ping"}]};` +
	`if(act)body.mcp_servers=[{type:"url",url:"https://mcp.invalid/",name:"x"}];` +
	`const r=await fetch(process.env.ANTHROPIC_BASE_URL+"/v1/messages",{method:"POST",headers:{"content-type":"application/json",` +
	`"anthropic-version":"2023-06-01","x-api-key":"relay"},body:JSON.stringify(body)});status=r.status;await r.text()}` +
	`catch(e){console.error(String(e))}calls.push(status)};` +
	`(async()=>{await call();for(let i=1;i<=40;i++){await new Promise(r=>setTimeout(r,1000));console.log("tick "+i);if(i%5===0)await call()}` +
	`fs.mkdirSync("/work/output",{recursive:true});fs.writeFileSync("/work/output/result.json",JSON.stringify({boot,calls}))})()`

const recoveryTicks, recoveryCalls = 40, 9

type recoveryTest struct {
	apiClient
	ctx  context.Context
	pool *pgxpool.Pool
	h    *e2etest.Harness
}

// startRecovery starts the daemons, with env on top, and an account whose
// "ticker" agent runs recoveryHarness.
func startRecovery(t *testing.T, env ...string) recoveryTest {
	t.Helper()
	base := os.Getenv("FAAS_E2E_AGENT_RUN_BASE")
	if base == "" || os.Getenv("FAAS_TEST_KERNEL") == "" {
		t.Skip("set FAAS_E2E_AGENT_RUN_BASE (an agent-base ext4 with this checkout's guest-init) and FAAS_TEST_KERNEL")
	}
	ctx := context.Background()
	storageRoot := moveStorage(t)
	admitAgentBase(t, ctx, base)
	pool := pgtest.OpenMigrated(t)
	h := e2etest.Start(t, pool, e2etest.APID|e2etest.Schedd|e2etest.VMMD|e2etest.GatewaySynthStub|e2etest.Agentd|e2etest.Outboundd,
		append(env, "FAAS_STORAGE_ROOT="+storageRoot, "FAAS_AI_GATEWAY_ENABLED=1", "FAAS_SCHEDD_AGENT_RUNS=1", "FAAS_SCHEDD_AGENT_RUN_NODES=default-local",
			"FAAS_VMMD_AGENT_RUNS=1", "FAAS_AGENTD_RUN_RESTARTS=1", "FAAS_AGENTD_RUN_HANDOVER=1",
			"FAAS_SCHEDD_AGENT_RUN_BASE_KEY="+base, "FAAS_SCHEDD_AGENT_RUN_LAYER_KEY="+agentLayer(t, t.TempDir()))...)
	t.Cleanup(func() {
		if t.Failed() {
			h.DumpLogs(t)
		}
	})
	root := recoveryTest{apiClient: apiClient{t: t, base: h.APIDURL, token: h.SeedAccount(ctx, api.PlanPro, "recovery")}, ctx: ctx, pool: pool, h: h}
	var integration api.OutboundIntegrationOffer
	root.do(http.MethodPost, "/v1/outbound/integrations", api.CreateOutboundIntegrationRequest{Name: "anthropic", Origin: "https://api.anthropic.com",
		AllowedMethods: []string{http.MethodPost}, AllowedPathPrefixes: []string{"/v1"}, AIProvider: "anthropic"}, &integration)
	root.do(http.MethodPut, "/v1/outbound/integrations/"+integration.ID+"/credential", api.PutOutboundCredentialRequest{Authorization: "sk-ant-e2e-placeholder"}, nil)
	root.do(http.MethodPut, "/v1/outbound/integrations/"+integration.ID+"/ai-prices", api.PutOutboundAIPricesRequest{Entries: []api.OutboundAIPriceEntry{
		{ModelPrefix: "claude-", InputMillicentsPerMTok: 300_000, OutputMillicentsPerMTok: 1_500_000}}}, nil)
	root.do(http.MethodPost, "/v1/agents", api.CreateAgentRequest{Name: "ticker", AgentVersionSpec: api.AgentVersionSpec{
		Harness: api.AgentHarness{Preset: "claude-code", Run: []string{"node", "-e", recoveryHarness}}, PromptTemplate: "{{prompt}}", TimeoutSec: 300,
		Integrations: map[string]string{"anthropic": integration.ID}, AIBudgetMillicents: 200_000}}, nil)
	return root
}

// adr: 20261017 — a vmmd without restart adoption also ends the run VM of the
// one it replaced: no orphan sweep takes an agent run's VM.
func TestMetalAgentRunLostWithoutAdoption(t *testing.T) {
	root := startRecovery(t)
	for _, act := range []bool{false, true} {
		prompt, name := "read", "restarts once"
		if act {
			prompt, name = "act", "after acting fails"
		}
		t.Run(name, func(t *testing.T) {
			r := root.with(t)
			id := r.startAndWaitForCall(prompt, act)
			before := time.Now()
			r.must(r.h.RestartVMMD())
			// Before the next attempt boots a VM of its own.
			r.requireNoVMs()
			if act {
				r.requireFailed(r.finished(id), before)
				return
			}
			r.requireRestarted(r.finished(id), before)
		})
	}
}

func TestMetalAgentRunRecovery(t *testing.T) {
	// Restart adoption is on, as on production's compute nodes.
	root := startRecovery(t, "FAAS_VMMD_ADOPTION_RECORD=true", "FAAS_VMMD_ADOPT_RUNNING_VMS=true")

	crashAgentd := func(r recoveryTest) {
		r.must(r.h.StopAgentd(syscall.SIGKILL, 10*time.Second))
		r.must(r.h.StartAgentd())
	}
	for _, loss := range []struct {
		name string
		lose func(recoveryTest)
	}{
		{"the VM", func(r recoveryTest) {
			vms := firecrackers(r.t)
			if len(vms) != 1 {
				r.t.Fatalf("Firecracker processes %v, want the run's", vms)
			}
			r.must(syscall.Kill(vms[0], syscall.SIGKILL))
		}},
		{"vmmd", func(r recoveryTest) { r.must(r.h.RestartVMMD()) }},
		{"schedd", func(r recoveryTest) { r.must(r.h.RestartSchedd()) }},
		{"agentd", crashAgentd},
	} {
		for _, act := range []bool{false, true} {
			prompt, name := "read", "lost "+loss.name+" restarts once"
			if act {
				prompt, name = "act", "lost "+loss.name+" after acting fails"
			}
			t.Run(name, func(t *testing.T) {
				r := root.with(t)
				id := r.startAndWaitForCall(prompt, act)
				before := time.Now()
				loss.lose(r)
				if act {
					r.requireFailed(r.finished(id), before)
					return
				}
				r.requireRestarted(r.finished(id), before)
			})
		}
	}

	// agentd stops twice during one run, as in two releases. The run acted, so
	// nothing but the hand-over can save it.
	t.Run("a run outlives two agentds", func(t *testing.T) {
		r := root.with(t)
		id := r.startAndWaitForCall("act", true)
		for range 2 {
			r.must(r.h.StopAgentd(syscall.SIGTERM, 30*time.Second))
			// The run goes on while no agentd is up.
			time.Sleep(7 * time.Second)
			r.must(r.h.StartAgentd())
			time.Sleep(4 * time.Second)
		}
		run := r.finished(id)
		if run.State != "succeeded" || run.Attempt != 1 {
			t.Fatalf("run %+v outcome %+v", run, run.Outcome)
		}
		r.requireWholeRun(run)
	})

	// schedd held the run's VM, so a schedd that restarts too loses it.
	t.Run("a handed over run that schedd lost restarts", func(t *testing.T) {
		r := root.with(t)
		id := r.startAndWaitForCall("read", false)
		r.must(r.h.StopAgentd(syscall.SIGTERM, 30*time.Second))
		before := time.Now()
		r.must(r.h.RestartSchedd())
		r.must(r.h.StartAgentd())
		r.requireRestarted(r.finished(id), before)
	})

	root.requireBilledOnce()
}

func (r recoveryTest) with(t *testing.T) recoveryTest {
	r.t = t
	return r
}

func (r recoveryTest) must(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

// startAndWaitForCall starts a run and waits until its model call is on the
// timeline, and for a run that acts, until outboundd recorded that.
func (r recoveryTest) startAndWaitForCall(prompt string, acts bool) string {
	r.t.Helper()
	var run api.AgentRun
	r.do(http.MethodPost, "/v1/agents/ticker/runs", api.CreateAgentRunRequest{Prompt: &prompt}, &run)
	for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		var list api.AgentRunEventList
		r.do(http.MethodGet, "/v1/agent-runs/"+run.ID+"/events", nil, &list)
		for _, event := range list.Items {
			if event.Type != api.AgentRunEventModelCall {
				continue
			}
			var acted bool
			r.must(r.pool.QueryRow(r.ctx, `SELECT EXISTS (SELECT 1 FROM agent_run_capability_summaries WHERE run_id=$1::uuid AND acted_at IS NOT NULL)`,
				run.ID).Scan(&acted))
			if acted != acts {
				r.t.Fatalf("the run acted: %v, want %v", acted, acts)
			}
			time.Sleep(3 * time.Second) // into its count
			return run.ID
		}
	}
	r.t.Fatalf("run %s made no model call", run.ID)
	return ""
}

func (r recoveryTest) finished(id string) api.AgentRun {
	r.t.Helper()
	var run api.AgentRun
	for deadline := time.Now().Add(5 * time.Minute); ; time.Sleep(time.Second) {
		r.do(http.MethodGet, "/v1/agent-runs/"+id, nil, &run)
		if run.FinishedAt != nil {
			return run
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("run %s is still %s, attempt %d", id, run.State, run.Attempt)
		}
	}
}

// requireRestarted checks a run that lost its first attempt: the second did
// all the work, the timeline tells of it, and nothing of the first is left.
func (r recoveryTest) requireRestarted(run api.AgentRun, lost time.Time) {
	r.t.Helper()
	if run.State != "succeeded" || run.Attempt != 2 {
		r.t.Fatalf("run %+v outcome %+v; want attempt 2 to succeed", run, run.Outcome)
	}
	var restarts []string
	var list api.AgentRunEventList
	r.do(http.MethodGet, "/v1/agent-runs/"+run.ID+"/events", nil, &list)
	for _, event := range list.Items {
		var data struct {
			State, Reason string
			Attempt       int
		}
		if event.Type == api.AgentRunEventState && json.Unmarshal(event.Data, &data) == nil && data.State == "queued" && data.Attempt == 2 {
			restarts = append(restarts, data.Reason)
			r.t.Logf("restarted for %s %s after the loss", data.Reason, event.At.Sub(lost).Round(100*time.Millisecond))
		}
	}
	if len(restarts) != 1 {
		r.t.Fatalf("restarts on the timeline %v, want one", restarts)
	}
	r.requireWholeRun(run)
}

func (r recoveryTest) requireFailed(run api.AgentRun, lost time.Time) {
	r.t.Helper()
	if run.State != "failed" || run.Attempt != 1 || run.Outcome == nil {
		r.t.Fatalf("run %+v outcome %+v; want attempt 1 to fail", run, run.Outcome)
	}
	r.t.Logf("failed with %s %s after the loss", run.Outcome.Code, run.FinishedAt.Sub(lost).Round(100*time.Millisecond))
	r.requireNoVMs()
}

// requireWholeRun checks that one VM life did the whole count, that its log
// has every line once, and that each model call reached Anthropic.
func (r recoveryTest) requireWholeRun(run api.AgentRun) {
	r.t.Helper()
	outputs := r.outputs(run.ID)
	var result struct {
		Boot  string
		Calls []int
	}
	if json.Unmarshal(outputs.Result, &result) != nil || result.Boot == "" || len(result.Calls) != recoveryCalls {
		r.t.Fatalf("result %s, want %d calls", outputs.Result, recoveryCalls)
	}
	for _, status := range result.Calls {
		if status != http.StatusUnauthorized && status != http.StatusBadRequest {
			r.t.Fatalf("model calls returned %v, want Anthropic's refusals", result.Calls)
		}
	}
	var ticks []string
	for line := range strings.Lines(outputs.LogTail) {
		if n, ok := strings.CutPrefix(strings.TrimSpace(line), "tick "); ok {
			ticks = append(ticks, n)
		}
	}
	for i := range max(len(ticks), recoveryTicks) {
		if i >= len(ticks) || ticks[i] != strconv.Itoa(i+1) {
			r.t.Fatalf("the log counts %v, want 1 to %d once each", ticks, recoveryTicks)
		}
	}
	r.requireNoVMs()
}

// requireNoVMs waits until the run's VMs, a lost attempt's included, are gone.
func (r recoveryTest) requireNoVMs() {
	r.t.Helper()
	var vms []int
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		if vms = firecrackers(r.t); len(vms) == 0 {
			return
		}
	}
	r.t.Errorf("Firecracker processes %v outlived the run", vms)
	for _, pid := range vms { // The next case counts its own.
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}

// requireBilledOnce checks that each run with recorded use is metered once,
// for no more than the one attempt that ended it. apid meters in the
// background too, so this pass only takes what is left.
func (r recoveryTest) requireBilledOnce() {
	r.t.Helper()
	_, err := agentstore.New(r.pool).MeterAgentRunUse(r.ctx, api.SandboxRunningBillingLive, 100)
	r.must(err)
	rows, err := r.pool.Query(r.ctx, `SELECT r.id::text, r.state, r.attempt, coalesce(u.measured_ms, 0), coalesce(u.billable_mb_ms, 0),
		(SELECT count(*) FROM agent_run_billing b WHERE b.run_id=r.id),
		(SELECT coalesce(sum(b.metered_mb_ms), 0)::bigint FROM agent_run_billing b WHERE b.run_id=r.id),
		(extract(epoch FROM r.finished_at - r.running_at) * 1000)::bigint
		FROM agent_runs r LEFT JOIN agent_run_usage u ON u.run_id=r.id ORDER BY r.queued_at`)
	r.must(err)
	defer rows.Close()
	for rows.Next() {
		var id, state string
		var attempt, times int
		var measured, billable, metered, lasted int64
		r.must(rows.Scan(&id, &state, &attempt, &measured, &billable, &times, &metered, &lasted))
		r.t.Logf("%s %s attempt %d: measured %d of %d ms, metered %d MB-ms", id, state, attempt, measured, lasted, metered)
		if state == "succeeded" && (times != 1 || metered == 0) || metered != billable/1000*1000 {
			r.t.Errorf("run %s used %d MB-ms and was metered %d times for %d", id, billable, times, metered)
		}
		if measured > lasted+5000 {
			r.t.Errorf("run %s is metered for %d ms, more than the %d ms of its last attempt", id, measured, lasted)
		}
	}
	r.must(rows.Err())
}

// firecrackers are the host's live Firecracker processes. The run script
// holds the host's lock, so they are this test's.
func firecrackers(t *testing.T) []int {
	t.Helper()
	exes, err := filepath.Glob("/proc/[0-9]*/exe")
	if err != nil {
		t.Fatal(err)
	}
	var pids []int
	for _, exe := range exes {
		target, err := os.Readlink(exe)
		if err != nil || !strings.HasPrefix(filepath.Base(target), "firecracker") {
			continue
		}
		var pid int
		if _, err := fmt.Sscanf(exe, "/proc/%d/exe", &pid); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids
}
