//go:build metal

// adr: 20261227160000 — a run of hours outlives the releases of its time: the
// daemons that drive it and that answer its model calls restart under it.
package agentchain_test

import (
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// longRunHarness makes a model call every callEvery ms for the time in its
// prompt, and notes the longest time its own clock stood still. An answer
// counts as the provider's when it has Anthropic's refusal of the placeholder
// key: a relay that lost the run answers otherwise. Each call opens its own
// connection, and there are more of them than the relay keeps open at once.
const longRunHarness = `const fs=require("fs"),boot=require("crypto").randomUUID(),out={boot,provider:0,other:[],gap_ms:0};` +
	`const total=+fs.readFileSync("/input/prompt.txt","utf8"),callEvery=Math.min(300000,total/80),start=Date.now();` +
	`const call=async()=>{let got;try{const r=await fetch(process.env.ANTHROPIC_BASE_URL+"/v1/messages",{method:"POST",headers:{"content-type":"application/json",` +
	`"anthropic-version":"2023-06-01","x-api-key":"relay"},body:JSON.stringify({model:"claude-haiku-4-5",max_tokens:8,messages:[{role:"user",content:"ping"}]})});` +
	`got=r.status+" "+(await r.text()).slice(0,200)}catch(e){got=String(e)}` +
	`if(got.startsWith("401")&&got.includes("authentication_error"))out.provider++;else out.other.push(Math.round((Date.now()-start)/1000)+"s "+got)};` +
	`(async()=>{let last=Date.now(),next=0;while(Date.now()-start<total){if(Date.now()-start>=next){next+=callEvery;await call();console.log("call at "+Math.round((Date.now()-start)/1000)+"s");last=Date.now()}` +
	`await new Promise(r=>setTimeout(r,1000));out.gap_ms=Math.max(out.gap_ms,Date.now()-last);last=Date.now()}` +
	`out.lasted_ms=Date.now()-start;fs.mkdirSync("/work/output",{recursive:true});fs.writeFileSync("/work/output/result.json",JSON.stringify(out))})()`

// TestMetalAgentLongRun runs for FAAS_E2E_AGENT_LONG_RUN_MINUTES, up to just
// under Scale's longest timeout. agentd and outboundd restart in turn, six
// times in all.
func TestMetalAgentLongRun(t *testing.T) {
	minutes, _ := strconv.Atoi(os.Getenv("FAAS_E2E_AGENT_LONG_RUN_MINUTES"))
	if minutes <= 0 {
		t.Skip("set FAAS_E2E_AGENT_LONG_RUN_MINUTES to the run's length, such as 115 or 470; go test needs a longer -timeout")
	}
	r := startRecovery(t, "FAAS_AGENT_LONG_RUNS=1", "FAAS_VMMD_ADOPTION_RECORD=true", "FAAS_VMMD_ADOPT_RUNNING_VMS=true")
	if _, err := r.pool.Exec(r.ctx, `UPDATE accounts SET plan='scale'`); err != nil {
		t.Fatal(err)
	}
	length := time.Duration(minutes) * time.Minute
	timeout := min(int((length + 10*time.Minute).Seconds()), api.AgentRunTimeoutMaxSec[api.PlanScale.PlanIndex()])
	var ticker api.AgentVersion
	r.do(http.MethodGet, "/v1/agents/ticker/versions/1", nil, &ticker)
	r.do(http.MethodPost, "/v1/agents", api.CreateAgentRequest{Name: "marathon", AgentVersionSpec: api.AgentVersionSpec{
		Harness: api.AgentHarness{Preset: "claude-code", Run: []string{"node", "-e", longRunHarness}}, PromptTemplate: "{{prompt}}", TimeoutSec: timeout,
		Integrations: ticker.Integrations, AIBudgetMillicents: ticker.AIBudgetMillicents}}, nil)
	prompt := strconv.FormatInt(length.Milliseconds(), 10)
	var run api.AgentRun
	r.do(http.MethodPost, "/v1/agents/marathon/runs", api.CreateAgentRunRequest{Prompt: &prompt}, &run)

	read := func() api.AgentRun {
		var got api.AgentRun
		r.do(http.MethodGet, "/v1/agent-runs/"+run.ID, nil, &got)
		return got
	}
	const restarts = 6
	for i := range restarts {
		for next := time.Now().Add(length / (restarts + 1)); time.Now().Before(next); time.Sleep(min(time.Until(next), 30*time.Second)) {
			if got := read(); got.FinishedAt != nil {
				t.Fatalf("the run ended early, after %d restarts: %+v outcome %+v", i, got, got.Outcome)
			}
		}
		if i%2 == 0 {
			r.must(r.h.StopAgentd(syscall.SIGTERM, 30*time.Second))
			time.Sleep(5 * time.Second)
			r.must(r.h.StartAgentd())
		} else {
			r.must(r.h.StopOutboundd(30 * time.Second))
			time.Sleep(5 * time.Second)
			r.must(r.h.StartOutboundd())
		}
		t.Logf("restart %d of %d done", i+1, restarts)
	}
	got := read()
	for deadline := time.Now().Add(length/(restarts+1) + 5*time.Minute); got.FinishedAt == nil; got = read() {
		if time.Now().After(deadline) {
			t.Fatalf("the run is still %s: %+v", got.State, got)
		}
		time.Sleep(5 * time.Second)
	}
	if got.State != "succeeded" || got.Attempt != 1 {
		t.Fatalf("run %+v outcome %+v", got, got.Outcome)
	}
	var result struct {
		Boot     string   `json:"boot"`
		Provider int      `json:"provider"`
		Other    []string `json:"other"`
		GapMS    int64    `json:"gap_ms"`
		LastedMS int64    `json:"lasted_ms"`
	}
	if err := json.Unmarshal(r.outputs(run.ID).Result, &result); err != nil {
		t.Fatal(err)
	}
	t.Logf("run %s: %+v", run.ID, result)
	// A call can meet one of the three outboundd restarts.
	if result.Boot == "" || result.LastedMS < length.Milliseconds() || result.Provider < 70 || len(result.Other) > 3 {
		t.Errorf("a run of %s in one VM whose calls reach the provider: %+v", length, result)
	}
	if result.GapMS > (30 * time.Second).Milliseconds() {
		t.Errorf("the run stood still for %d ms", result.GapMS)
	}
	r.requireNoVMs()
	r.requireBilledOnce()
}
