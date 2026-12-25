//go:build metal

// adr: 20261224211500 — a finished run goes back to one of its model calls:
// guest-init's checkpoints reach storage through vmmd, schedd and agentd,
// and a new run's VM gets the files and session of that step.
package agentchain_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// steppingClaude stands in for Claude Code, which stops at its first call
// without a real key. A new conversation takes four steps: each calls the
// model with the results so far, then writes a file and its result to the
// session. A resumed one takes one step and writes no file. Both report the
// files and the session they ended with.
const steppingClaude = `#!/usr/bin/env node
const fs=require("fs"),os=require("os"),argv=process.argv,resumed=argv.includes("--continue");
const dir=os.homedir()+"/.claude/projects/work",file=dir+"/session.jsonl",add=line=>fs.appendFileSync(file,JSON.stringify(line)+"\n");
const session=()=>fs.readFileSync(file,"utf8").trim().split("\n").map(l=>JSON.parse(l));
(async()=>{fs.mkdirSync(dir,{recursive:true});add({prompt:argv[argv.indexOf("-p")+1].split("\n")[0]});const status=[];
for(let i=1;i<=(resumed?1:4);i++){
const content=session().map(l=>l.prompt?{type:"text",text:l.prompt}:{type:"tool_result",tool_use_id:l.tool_use_id,content:"ok"});
status.push((await fetch(process.env.ANTHROPIC_BASE_URL+"/v1/messages",{method:"POST",headers:{"content-type":"application/json",
"anthropic-version":"2023-06-01","x-api-key":"relay"},body:JSON.stringify({model:"claude-haiku-4-5",max_tokens:8,messages:[{role:"user",content}]})})).status);
if(!resumed){fs.writeFileSync("/work/step"+i,"step "+i);add({tool_use_id:"t"+i})}}
fs.mkdirSync("/work/output",{recursive:true});
fs.writeFileSync("/work/output/result.json",JSON.stringify({resumed,status,files:fs.readdirSync("/work").filter(f=>f.startsWith("step")).sort(),
session:session().map(l=>l.prompt||l.tool_use_id)}))})()
`

type steppingResult struct {
	Resumed        bool
	Status         []int
	Files, Session []string
}

func TestMetalAgentRunRewindsThroughStorage(t *testing.T) {
	ctx := context.Background()
	c := startWorkspaceChain(t, map[string]string{"usr/local/bin/claude": steppingClaude}, "FAAS_AGENTD_RUN_CHECKPOINTS=1")
	c.client.do("POST", "/v1/agents", api.CreateAgentRequest{Name: "coder", AgentVersionSpec: api.AgentVersionSpec{
		Harness: api.AgentHarness{Preset: "claude-code"}, PromptTemplate: "{{prompt}}", TimeoutSec: 300,
		Integrations: map[string]string{"anthropic": c.integration}, AIBudgetMillicents: 200_000, KeepWorkspace: true}}, nil)
	// The API does not offer checkpoints yet (build order step 3).
	if _, err := c.pool.Exec(ctx, `UPDATE agent_versions SET checkpoints=true`); err != nil {
		t.Fatal(err)
	}
	store := agentstore.New(c.pool)
	ended := func(run api.AgentRun, want steppingResult) {
		t.Helper()
		var got steppingResult
		outputs := c.client.outputs(run.ID)
		if run.State != "succeeded" || json.Unmarshal(outputs.Result, &got) != nil || got.Resumed != want.Resumed ||
			!slices.Equal(got.Files, want.Files) || !slices.Equal(got.Session, want.Session) {
			t.Fatalf("run %s is %s %+v and left %s\nwant %+v\n%s", run.ID, run.State, run.Outcome, outputs.Result, want, outputs.LogTail)
		}
		for _, status := range got.Status {
			if status != 401 {
				t.Fatalf("a model call returned %d, want Anthropic's 401 for the placeholder key", status)
			}
		}
	}
	steps := func(runID string) (got []int, accountID string) {
		t.Helper()
		rows, err := c.pool.Query(ctx, `SELECT step, account_id::text, storage_key FROM agent_run_checkpoints WHERE run_id=$1 AND status='kept' ORDER BY step`, runID)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var step int
			var key string
			if err := rows.Scan(&step, &accountID, &key); err != nil {
				t.Fatal(err)
			}
			if info, err := os.Stat(filepath.Join(c.storageRoot, key)); err != nil || info.Size() == 0 {
				t.Errorf("step %d: %v", step, err)
			}
			got = append(got, step)
		}
		return got, accountID
	}

	first := c.client.runAgent("coder", "first", "")
	ended(first, steppingResult{Files: []string{"step1", "step2", "step3", "step4"}, Session: []string{"first", "t1", "t2", "t3", "t4"}})
	kept, accountID := steps(first.ID)
	if !slices.Equal(kept, []int{0, 1, 2, 3, 4}) {
		t.Fatalf("kept steps %v", kept)
	}
	rewind := func(from string, step int, prompt string) api.AgentRun {
		t.Helper()
		started := time.Now()
		run, _, err := store.AdmitRun(ctx, agentstore.Admission{AccountID: accountID, Agent: "coder", Trigger: "api", Prompt: &prompt, ContinueFrom: from,
			FromStep: &step, Limits: agentstore.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}})
		if err != nil {
			t.Fatal(err)
		}
		ended := c.client.awaitRun(api.AgentRun{ID: run.ID})
		t.Logf("back to step %d of %s: %s after %v", step, from, ended.State, time.Since(started).Round(time.Millisecond))
		return ended
	}
	second := rewind(first.ID, 3, "second")
	ended(second, steppingResult{Resumed: true, Files: []string{"step1", "step2"}, Session: []string{"first", "t1", "t2", "second"}})
	ended(rewind(first.ID, 2, "other"), steppingResult{Resumed: true, Files: []string{"step1"}, Session: []string{"first", "t1", "other"}})
	// The same step again uses the image the first made.
	ended(rewind(first.ID, 3, "again"), steppingResult{Resumed: true, Files: []string{"step1", "step2"}, Session: []string{"first", "t1", "t2", "again"}})
	if _, err := os.Stat(filepath.Join(c.storageRoot, agentrunproto.RewindImageKey(accountID, first.ID, 3))); err != nil {
		t.Error(err)
	}
	// A run that went back has steps of its own.
	if kept, _ := steps(second.ID); !slices.Equal(kept, []int{0, 1}) {
		t.Fatalf("the second run kept steps %v", kept)
	}
	ended(rewind(second.ID, 1, "third"), steppingResult{Resumed: true, Files: []string{"step1", "step2"}, Session: []string{"first", "t1", "t2", "second", "third"}})
}
