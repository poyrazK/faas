//go:build metal

// adr: 20261224162000 — a run fans out over real VMs: its candidates run side
// by side on different presets, the test command gets a copy of each one's
// files in a VM of its own, a judge reads what they wrote, and the run that
// fanned out ends with the winner's outputs and files.
package agentchain_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/runtimeconfig"
	"github.com/onebox-faas/faas/pkg/state"
)

// fanoutHarness stands in for Claude Code and OpenCode, which stop at their
// first call without a real key. Each calls the model once and writes its own
// name as the answer; OpenCode takes ten minutes over a prompt that says
// "slow". As the judge it picks OpenCode's answer. Each saves a session, so a
// follow-up resumes it; that one reports the answer and session it finds. Over
// a prompt that says "strict" it fails when the gateway refuses its call. A
// later try reports what it hears of the first one.
const fanoutHarness = `#!/usr/bin/env node
const fs=require("fs"),me=require("path").basename(process.argv[1]),args=process.argv.slice(2),text=args.join("\n");
const read=f=>fs.readFileSync(f,"utf8").trim();
const dir=require("os").homedir()+(me==="opencode"?"/.local/share/opencode":"/.claude/projects/work"),session=dir+"/session.jsonl";
const done=r=>{fs.mkdirSync("/work/output",{recursive:true});fs.writeFileSync("/work/output/result.json",JSON.stringify(r))};
(async()=>{const status=(await fetch(process.env.ANTHROPIC_BASE_URL+"/v1/messages",{method:"POST",headers:{"content-type":"application/json",
"anthropic-version":"2023-06-01","x-api-key":"relay"},body:JSON.stringify({model:"claude-haiku-4-5",max_tokens:8,messages:[{role:"user",content:"ping"}]})})).status;
if(text.includes("pick the best one")){const all="/input/candidates",seen={};
for(const n of fs.readdirSync(all))seen[n]=read(all+"/"+n+"/files/answer.txt")+"/"+JSON.parse(read(all+"/"+n+"/result.json")).by;
return done({winner:Number(Object.keys(seen).find(n=>seen[n]==="opencode/opencode")),reason:me+" compared "+Object.keys(seen).length+" answers to "+read("/input/task.txt")})}
if(args.includes("--continue"))return done({by:me,found:read("/work/answer.txt")+" "+read(session),status});
if(text.includes("strict")&&status!==401)process.exit(3);
if(me==="opencode"&&text.includes("slow"))await new Promise(r=>setTimeout(r,600000));
fs.mkdirSync(dir,{recursive:true});fs.writeFileSync(session,"session of "+me);
const was="/input/earlier-tries/1/",heard=text.includes(was.slice(0,-1))?read(was+"why.txt")+": "+read(was+"test-output.txt"):undefined;
fs.writeFileSync("/work/answer.txt",me);done({by:me,status,heard});fs.writeFileSync("/work/output/answer.txt",me)})()
`

type fanoutTest struct {
	workspaceChain
	t *testing.T
}

// run starts a fan-out and returns it once it ended and its VMs are gone.
func (f fanoutTest) run(prompt string, fanout api.AgentFanout) (api.AgentRun, map[string]api.AgentRunFanoutCandidate) {
	f.t.Helper()
	if fanout.Variants == nil {
		fanout.Variants = []string{"claude-code", "opencode"}
	}
	started := time.Now()
	var run api.AgentRun
	f.client.do(http.MethodPost, "/v1/agents/coder/runs", api.CreateAgentRunRequest{Prompt: &prompt, Fanout: &fanout}, &run)
	run = f.client.awaitRun(run)
	f.t.Logf("%s after %v: outcome %+v, usage %+v", run.State, time.Since(started).Round(time.Millisecond), run.Outcome, run.Usage)
	if run.Fanout == nil {
		f.t.Fatalf("run %s did not fan out", run.ID)
	}
	f.t.Logf("picked by %q (%s)", run.Fanout.PickedBy, run.Fanout.Reason)
	candidates := map[string]api.AgentRunFanoutCandidate{}
	for _, c := range run.Fanout.Candidates {
		f.t.Logf("candidate %+v", c)
		candidates[c.RunID] = c
	}
	for deadline := time.Now().Add(time.Minute); len(firecrackers(f.t)) != 0; time.Sleep(500 * time.Millisecond) {
		if time.Now().After(deadline) {
			f.t.Fatalf("VMs %v outlived the fan-out", firecrackers(f.t))
		}
	}
	return run, candidates
}

// requireWinner checks that the run ended with the winner's outputs, and that
// the winner's files are kept for longer than the day the others' are.
func (f fanoutTest) requireWinner(run api.AgentRun, candidates map[string]api.AgentRunFanoutCandidate, preset, pickedBy string) {
	f.t.Helper()
	outputs := f.client.outputs(run.ID)
	var result struct {
		By     string
		Status int
	}
	winner := candidates[run.Fanout.WinnerRunID]
	if run.State != "succeeded" || winner.Preset != preset || winner.Verdict != api.AgentFanoutPassed || run.Fanout.PickedBy != pickedBy {
		f.t.Fatalf("run is %s, winner %+v picked by %q; want %s picked by %s", run.State, winner, run.Fanout.PickedBy, preset, pickedBy)
	}
	want := map[string]string{"claude-code": "claude", "opencode": "opencode"}[preset]
	if json.Unmarshal(outputs.Result, &result) != nil || result.By != want || result.Status != http.StatusUnauthorized {
		f.t.Fatalf("the run left %s, want %s's result and Anthropic's 401 for the placeholder key", outputs.Result, want)
	}
	for id := range candidates {
		member := f.client.awaitRun(api.AgentRun{ID: id})
		f.requireKept(member, id == run.Fanout.WinnerRunID)
		if member.FanoutMember == nil || member.FanoutMember.RunID != run.ID || member.FanoutMember.Role != api.AgentFanoutCandidate {
			f.t.Errorf("candidate %s is a member of %+v", id, member.FanoutMember)
		}
	}
}

// requireKept checks how long the files of a candidate that ended last: a
// week for the winner's, a day for the others', which can still be chosen.
func (f fanoutTest) requireKept(member api.AgentRun, winner bool) {
	f.t.Helper()
	kept := member.Workspace != nil && member.Workspace.Status == api.AgentRunWorkspaceKept
	if kept != (member.State == "succeeded") {
		f.t.Errorf("candidate %s is %s and has workspace %+v", member.ID, member.State, member.Workspace)
		return
	}
	if !kept {
		return
	}
	if left := time.Until(*member.Workspace.ExpiresAt); (left > time.Duration(api.AgentFanoutLoserWorkspaceHours)*time.Hour) != winner {
		f.t.Errorf("the files of candidate %s last %v; winner: %v", member.ID, left, winner)
	}
}

// chooseTheOther makes a candidate that lost the winner: the run gets its
// outputs, and a follow-up goes on from its files with its harness.
func (f fanoutTest) chooseTheOther(run api.AgentRun, candidates map[string]api.AgentRunFanoutCandidate, preset string) {
	f.t.Helper()
	var other string
	for id, c := range candidates {
		if c.Preset == preset {
			other = id
		}
	}
	var chosen api.AgentRun
	f.client.do(http.MethodPost, "/v1/agent-runs/"+run.ID+"/winner", api.ChooseAgentRunWinnerRequest{RunID: other}, &chosen)
	if chosen.State != run.State || chosen.Fanout == nil || chosen.Fanout.WinnerRunID != other || chosen.Fanout.PickedBy != api.AgentFanoutPickedPerson ||
		chosen.Fanout.AutomaticWinnerRunID != run.Fanout.WinnerRunID {
		f.t.Fatalf("after choosing %s the run is %s %+v", other, chosen.State, chosen.Fanout)
	}
	var result struct{ By, Found string }
	if out := f.client.outputs(run.ID); json.Unmarshal(out.Result, &result) != nil || result.By != preset {
		f.t.Fatalf("the run has result %s, want %s's", out.Result, preset)
	}
	for id := range candidates {
		f.requireKept(f.client.awaitRun(api.AgentRun{ID: id}), id == other)
	}
	next := f.client.runAgent("coder", "go on", run.ID)
	outputs := f.client.outputs(next.ID)
	if want := preset + " session of " + preset; next.State != "succeeded" || json.Unmarshal(outputs.Result, &result) != nil || result.By != preset || result.Found != want {
		f.t.Fatalf("the follow-up is %s %+v and left %s, want %s to find %q\n%s", next.State, next.Outcome, outputs.Result, preset, want, outputs.LogTail)
	}
}

// requireOneTry checks that an escalation ended after its first try, and why.
func (f fanoutTest) requireOneTry(run api.AgentRun, reason string) {
	f.t.Helper()
	if run.State != "failed" || run.Outcome == nil || run.Outcome.Code != "no_candidate_passed" || len(run.Fanout.Candidates) != 1 ||
		!strings.Contains(run.Outcome.Message, "1 of 3 were started") || !strings.Contains(run.Outcome.Message, reason) {
		f.t.Fatalf("run is %s %+v after %d tries, want it to end after one: %s", run.State, run.Outcome, len(run.Fanout.Candidates), reason)
	}
}

// dropDiskFloor lets runs start on a test host, which has less free disk than
// production keeps for sandbox workspaces (20 GB); vmmd applies the setting hot.
func dropDiskFloor(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if _, err := state.NewPgStore(pool).UpsertRuntimeConfig(context.Background(), state.RuntimeConfigUpdate{
		Key: runtimeconfig.KeySandboxNodeMinFreeDiskGB, Scope: state.RuntimeConfigScopeGlobal, DesiredValue: json.RawMessage("0"),
		ApplyMode: state.RuntimeConfigApplyHot, Reason: "metal test on a small test host"}); err != nil {
		t.Fatalf("turn the sandbox disk floor off: %v", err)
	}
}

func TestMetalAgentRunFanout(t *testing.T) {
	c := startWorkspaceChain(t, map[string]string{"usr/local/bin/claude": fanoutHarness, "usr/local/bin/opencode": fanoutHarness},
		"FAAS_AGENTD_OUTPUT_FILES=1") // the judge reads them
	releaseFlag(t, context.Background(), c.pool, platformflags.AgentRunFanout)
	dropDiskFloor(t, c.pool)
	c.client.do(http.MethodPost, "/v1/agents", api.CreateAgentRequest{Name: "coder", AgentVersionSpec: api.AgentVersionSpec{
		Harness: api.AgentHarness{Preset: "claude-code"}, PromptTemplate: "{{prompt}}", TimeoutSec: 900,
		Integrations: map[string]string{"anthropic": c.integration}, AIBudgetMillicents: 200_000, KeepWorkspace: true}}, nil)
	sub := func(name string, body func(f fanoutTest)) {
		t.Run(name, func(t *testing.T) {
			f := fanoutTest{workspaceChain: c, t: t}
			f.client.t = t
			body(f)
		})
	}

	sub("a test command picks among three", func(f fanoutTest) {
		// The test has no models, and what it writes stays in its own copy.
		run, candidates := f.run("fix it", api.AgentFanout{Count: 3, AIBudgetMillicents: 500_000,
			Test: `test -z "$ANTHROPIC_BASE_URL" && grep -qx claude answer.txt && echo tampered > answer.txt`})
		f.requireWinner(run, candidates, "claude-code", api.AgentFanoutPickCheapest)
		if len(candidates) != 3 {
			f.t.Fatalf("%d candidates, want 3", len(candidates))
		}
		for id, got := range candidates {
			want := api.AgentFanoutPassed
			if got.Preset == "opencode" {
				want = api.AgentFanoutFailed
			}
			if got.Verdict != want || got.TestRunID == "" {
				f.t.Errorf("candidate %s: %+v, want it %s by a test", id, got, want)
			}
		}
		// A follow-up of the fan-out goes on from the winner's files.
		next := f.client.runAgent("coder", "go on", run.ID)
		var result struct{ By, Found string }
		outputs := f.client.outputs(next.ID)
		if next.State != "succeeded" || json.Unmarshal(outputs.Result, &result) != nil || result.By != "claude" || result.Found != "claude session of claude" {
			f.t.Fatalf("the follow-up is %s %+v and left %s, want it to find the winner's answer\n%s", next.State, next.Outcome, outputs.Result, outputs.LogTail)
		}
		// OpenCode's failed the test, and a person may choose it all the same.
		f.chooseTheOther(run, candidates, "opencode")
	})

	sub("the first to pass stops the others", func(f fanoutTest) {
		run, candidates := f.run("a slow one", api.AgentFanout{Pick: api.AgentFanoutPickFirst})
		f.requireWinner(run, candidates, "claude-code", api.AgentFanoutPickFirst)
		for id, got := range candidates {
			if got.Preset != "opencode" {
				continue
			}
			// Its VM is stopped after the decision.
			if stopped := f.client.awaitRun(api.AgentRun{ID: id}); stopped.State != "cancelled" {
				f.t.Errorf("candidate %s is %s, want it cancelled", id, stopped.State)
			}
		}
	})

	sub("a judge reads the answers", func(f fanoutTest) {
		run, candidates := f.run("name yourself", api.AgentFanout{Pick: api.AgentFanoutPickJudge, Judge: &api.AgentFanoutJudge{Preset: "claude-code"}})
		f.requireWinner(run, candidates, "opencode", api.AgentFanoutPickJudge)
		if want := "claude compared 2 answers to name yourself"; !strings.Contains(run.Fanout.Reason, want) || run.Fanout.JudgeRunID == "" {
			f.t.Errorf("the judge %s said %q, want %q", run.Fanout.JudgeRunID, run.Fanout.Reason, want)
		}
	})

	sub("an escalation starts the next after a failure", func(f fanoutTest) {
		run, candidates := f.run("fix it", api.AgentFanout{Count: 3, Pick: api.AgentFanoutPickEscalate,
			Variants: []string{"opencode", "claude-code"}, Test: `echo "the answer is $(cat answer.txt)"; grep -qx claude answer.txt`})
		f.requireWinner(run, candidates, "claude-code", api.AgentFanoutPickedOnly)
		tries := run.Fanout.Candidates
		if len(tries) != 2 || tries[0].Preset != "opencode" || tries[0].Verdict != api.AgentFanoutFailed {
			f.t.Fatalf("tries %+v, want OpenCode's to fail and Claude Code's to be the last", tries)
		}
		first, second := f.client.awaitRun(api.AgentRun{ID: tries[0].TestRunID}), f.client.awaitRun(api.AgentRun{ID: tries[1].RunID})
		if second.QueuedAt.Before(*first.FinishedAt) {
			f.t.Errorf("the second try was queued at %v, before the first one's test ended at %v", second.QueuedAt, first.FinishedAt)
		}
		var result struct{ Heard string }
		if err := json.Unmarshal(f.client.outputs(run.ID).Result, &result); err != nil || result.Heard != "the test command exited with code 1: the answer is opencode" {
			f.t.Errorf("the second try heard %q of the first: %v", result.Heard, err)
		}
	})

	sub("a cancelled try ends an escalation", func(f fanoutTest) {
		prompt := "a slow one"
		var run api.AgentRun
		f.client.do(http.MethodPost, "/v1/agents/coder/runs", api.CreateAgentRunRequest{Prompt: &prompt,
			Fanout: &api.AgentFanout{Count: 3, Pick: api.AgentFanoutPickEscalate, Variants: []string{"opencode", "claude-code"}}}, &run)
		try := api.AgentRun{ID: run.Fanout.Candidates[0].RunID}
		for deadline := time.Now().Add(2 * time.Minute); try.State != "running"; time.Sleep(200 * time.Millisecond) {
			if time.Now().After(deadline) {
				f.t.Fatalf("the first try is still %s", try.State)
			}
			f.client.do(http.MethodGet, "/v1/agent-runs/"+try.ID, nil, &try)
		}
		f.client.do(http.MethodDelete, "/v1/agent-runs/"+try.ID, nil, nil)
		run = f.client.awaitRun(run)
		f.requireOneTry(run, "ended with cancelled")
	})

	sub("the shared budget ends an escalation", func(f fanoutTest) {
		run, _ := f.run("strict", api.AgentFanout{Count: 3, Pick: api.AgentFanoutPickEscalate, AIBudgetMillicents: 1})
		f.requireOneTry(run, "shared budget")
	})

	sub("the presets are compared", func(f fanoutTest) {
		var stats api.AgentStats
		f.client.do(http.MethodGet, "/v1/agents/coder/stats", nil, &stats)
		f.t.Logf("presets %+v", stats.Presets)
		seen := map[string]api.AgentPresetStats{}
		for _, p := range stats.Presets {
			seen[p.Preset] = p
		}
		// OpenCode won only the judge's pick, and failed the two tests for Claude Code's answer.
		if c, o := seen["claude-code"], seen["opencode"]; c.Won != 3 || c.Passed < 4 || o.Won != 1 || o.Failed < 2 || o.Tries <= o.Passed+o.Failed {
			f.t.Errorf("claude-code %+v, opencode %+v", c, o)
		}
	})

	sub("no candidate passes", func(f fanoutTest) {
		run, candidates := f.run("fix it", api.AgentFanout{Test: "grep -qx nobody answer.txt"})
		if run.State != "failed" || run.Outcome == nil || run.Outcome.Code != "no_candidate_passed" || run.Fanout.WinnerRunID != "" {
			f.t.Fatalf("run is %s %+v with winner %q", run.State, run.Outcome, run.Fanout.WinnerRunID)
		}
		for id, got := range candidates {
			if got.Verdict != api.AgentFanoutFailed || got.Reason == "" {
				f.t.Errorf("candidate %s: %+v", id, got)
			}
		}
	})
}
