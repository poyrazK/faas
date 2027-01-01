//go:build metal

// adr: 20261223080000 — a finished run is continued through the API: agentd
// stores the workspace a run VM saved, and the follow-up run's VM gets it back
// through schedd and vmmd. adr: 20261222121500 amendment 1 — the run's
// timeline carries its recorded content.
package agentchain_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/e2etest"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/runtimeconfig"
	"github.com/onebox-faas/faas/pkg/state"
)

// workspaceHarness adds the run's prompt to a file of its workspace, calls
// the model once, and reports the file and the run it continues.
const workspaceHarness = `const fs=require("fs");(async()=>{` +
	`fs.appendFileSync("/work/notes",fs.readFileSync("/input/prompt.txt","utf8")+"\n");let status=0;` +
	`try{status=(await fetch(process.env.ANTHROPIC_BASE_URL+"/v1/messages",{method:"POST",headers:{"content-type":"application/json",` +
	`"anthropic-version":"2023-06-01","x-api-key":"relay"},body:JSON.stringify({model:"claude-haiku-4-5",max_tokens:8,` +
	`messages:[{role:"user",content:"ping"}]})})).status}catch(e){console.error(e)}` +
	`console.log("harness printed this");fs.mkdirSync("/work/output",{recursive:true});` +
	`fs.writeFileSync("/work/output/result.json",JSON.stringify({notes:fs.readFileSync("/work/notes","utf8"),` +
	`from:process.env.GREGALE_CONTINUED_FROM||"",status}))})()`

// workspaceChain is every daemon a run passes through, with kept workspaces
// on, and an Anthropic integration that holds a placeholder key.
type workspaceChain struct {
	client      apiClient
	pool        *pgxpool.Pool
	storageRoot string
	integration string
}

// startWorkspaceChain starts them. programs go into the agent layer.
func startWorkspaceChain(t *testing.T, programs map[string]string, env ...string) workspaceChain {
	t.Helper()
	base := os.Getenv("FAAS_E2E_AGENT_RUN_BASE")
	if base == "" || os.Getenv("FAAS_TEST_KERNEL") == "" {
		t.Skip("set FAAS_E2E_AGENT_RUN_BASE (an agent-base ext4 with this checkout's guest-init) and FAAS_TEST_KERNEL")
	}
	ctx := context.Background()
	storageRoot := moveStorage(t)
	admitAgentBase(t, ctx, base)
	pool := pgtest.OpenMigrated(t)
	h := e2etest.Start(t, pool, e2etest.APID|e2etest.Schedd|e2etest.VMMD|e2etest.GatewaySynthStub|e2etest.Agentd|e2etest.Outboundd, append(env,
		"FAAS_STORAGE_ROOT="+storageRoot, "FAAS_AI_GATEWAY_ENABLED=1", "FAAS_SCHEDD_AGENT_RUNS=1", "FAAS_SCHEDD_AGENT_RUN_NODES=default-local",
		"FAAS_VMMD_AGENT_RUNS=1", "FAAS_AGENTD_RUN_WORKSPACES=1", "FAAS_SCHEDD_AGENT_RUN_BASE_KEY="+base,
		"FAAS_SCHEDD_AGENT_RUN_LAYER_KEY="+agentLayer(t, t.TempDir(), programs))...)
	t.Cleanup(func() {
		if t.Failed() {
			h.DumpLogs(t)
		}
	})
	// A test host may have less free disk than production nodes keep
	// (sandbox_node_min_free_disk_gb); vmmd applies the setting hot.
	if _, err := state.NewPgStore(pool).UpsertRuntimeConfig(ctx, state.RuntimeConfigUpdate{Key: runtimeconfig.KeySandboxNodeMinFreeDiskGB,
		Scope: state.RuntimeConfigScopeGlobal, DesiredValue: json.RawMessage("0"), ApplyMode: state.RuntimeConfigApplyHot,
		Reason: "agent chain acceptance on a small test host"}); err != nil {
		t.Fatal(err)
	}
	releaseFlag(t, ctx, pool, platformflags.AgentRunWorkspaces)
	client := apiClient{t: t, base: h.APIDURL, token: h.SeedAccount(ctx, api.PlanPro, "workspaces")}

	var integration api.OutboundIntegrationOffer
	client.do(http.MethodPost, "/v1/outbound/integrations", api.CreateOutboundIntegrationRequest{Name: "anthropic", Origin: "https://api.anthropic.com",
		AllowedMethods: []string{http.MethodPost}, AllowedPathPrefixes: []string{"/v1"}, AIProvider: "anthropic"}, &integration)
	client.do(http.MethodPut, "/v1/outbound/integrations/"+integration.ID+"/credential", api.PutOutboundCredentialRequest{Authorization: "sk-ant-e2e-placeholder"}, nil)
	client.do(http.MethodPut, "/v1/outbound/integrations/"+integration.ID+"/ai-prices", api.PutOutboundAIPricesRequest{Entries: []api.OutboundAIPriceEntry{
		{ModelPrefix: "claude-", InputMillicentsPerMTok: 300_000, OutputMillicentsPerMTok: 1_500_000}}}, nil)
	return workspaceChain{client: client, pool: pool, storageRoot: storageRoot, integration: integration.ID}
}

func TestMetalAgentRunContinues(t *testing.T) {
	ctx := context.Background()
	c := startWorkspaceChain(t, nil)
	client, pool, storageRoot := c.client, c.pool, c.storageRoot
	for name, run := range map[string][]string{"files": {"node", "-e", workspaceHarness}, "claude": nil} {
		client.do(http.MethodPost, "/v1/agents", api.CreateAgentRequest{Name: name, AgentVersionSpec: api.AgentVersionSpec{
			Harness: api.AgentHarness{Preset: "claude-code", Run: run}, PromptTemplate: "{{prompt}}", TimeoutSec: 300,
			Integrations: map[string]string{"anthropic": c.integration}, AIBudgetMillicents: 200_000, KeepWorkspace: true, RecordContent: true}}, nil)
	}

	t.Run("a seller's command finds its files", func(t *testing.T) {
		client := client
		client.t = t
		var last api.AgentRun
		notes := ""
		for i, prompt := range []string{"first", "second", "third"} {
			run := client.runAgent("files", prompt, last.ID)
			var result struct {
				Notes, From string
				Status      int
			}
			outputs := client.outputs(run.ID)
			notes += prompt + "\n"
			if run.State != "succeeded" || json.Unmarshal(outputs.Result, &result) != nil || result.Notes != notes || result.From != last.ID || run.ContinuedFrom != last.ID {
				t.Fatalf("run %d: %+v outcome %+v outputs %+v; want notes %q continued from %q", i, run, run.Outcome, outputs, notes, last.ID)
			}
			if result.Status != http.StatusUnauthorized {
				t.Fatalf("run %d: the model call returned %d, want Anthropic's 401 for the placeholder key", i, result.Status)
			}
			if run.Workspace == nil || run.Workspace.Status != api.AgentRunWorkspaceKept || run.Workspace.ExpiresAt == nil {
				t.Fatalf("run %d: workspace %+v, want kept", i, run.Workspace)
			}
			if _, err := os.Stat(storedWorkspace(ctx, t, pool, storageRoot, run.ID)); err != nil {
				t.Fatalf("run %d: %v", i, err)
			}
			last = run
		}
		client.requireContent(last.ID)
	})

	t.Run("claude code resumes its session", func(t *testing.T) {
		client := client
		client.t = t
		// Anthropic refuses the placeholder key, so the runs fail, but Claude
		// Code still writes its session and reports which one it used.
		first := client.runAgent("claude", "first", "")
		next := client.runAgent("claude", "second", first.ID)
		a, b := claudeSession(t, client.outputs(first.ID).LogTail), claudeSession(t, client.outputs(next.ID).LogTail)
		t.Logf("first %s workspace %+v session %s; next %s session %s", first.State, first.Workspace, a, next.State, b)
		if a != b {
			t.Fatalf("the continued run started session %s, want %s\nfirst: %s\nnext: %s", b, a, client.outputs(first.ID).LogTail, client.outputs(next.ID).LogTail)
		}
	})
}

// releaseFlag turns a platform flag on as an operator does and waits until
// apid has applied it.
func releaseFlag(t *testing.T, ctx context.Context, pool *pgxpool.Pool, flag string) {
	t.Helper()
	store, key := state.NewPgStore(pool), platformflags.ConfigKey(flag)
	value, err := json.Marshal(platformflags.Definition{Enabled: true, Default: true})
	if err != nil {
		t.Fatal(err)
	}
	row, err := store.UpsertRuntimeConfig(ctx, state.RuntimeConfigUpdate{Key: key, Scope: state.RuntimeConfigScopeGlobal, DesiredValue: value,
		ApplyMode: state.RuntimeConfigApplyHot, ActorID: uuid.NewString(), Reason: "agent chain acceptance"})
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		receipts, err := store.ListRuntimeConfigApplyReceipts(ctx, []string{key})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range receipts {
			if r.Daemon == "apid" && r.Status == state.RuntimeConfigReceiptApplied && r.Version >= row.Version {
				return
			}
		}
	}
	t.Fatalf("apid did not apply the %s flag within 30s", flag)
}

// runAgent starts one run and waits for its end.
func (c apiClient) runAgent(agent, prompt, from string) api.AgentRun {
	c.t.Helper()
	var run api.AgentRun
	c.do(http.MethodPost, "/v1/agents/"+agent+"/runs", api.CreateAgentRunRequest{Prompt: &prompt, ContinueFrom: from}, &run)
	return c.awaitRun(run)
}

func (c apiClient) awaitRun(run api.AgentRun) api.AgentRun {
	c.t.Helper()
	for deadline := time.Now().Add(6 * time.Minute); run.FinishedAt == nil; time.Sleep(time.Second) {
		if time.Now().After(deadline) {
			c.t.Fatalf("run %s is still %s", run.ID, run.State)
		}
		c.do(http.MethodGet, "/v1/agent-runs/"+run.ID, nil, &run)
	}
	return run
}

func (c apiClient) outputs(runID string) api.AgentRunOutputs {
	c.t.Helper()
	var out api.AgentRunOutputs
	c.do(http.MethodGet, "/v1/agent-runs/"+runID+"/outputs", nil, &out)
	return out
}

// requireContent reads the run's timeline: its model call and its printed
// output carry what they recorded.
func (c apiClient) requireContent(runID string) {
	c.t.Helper()
	var list api.AgentRunEventList
	c.do(http.MethodGet, "/v1/agent-runs/"+runID+"/events", nil, &list)
	want := map[string]string{api.AgentRunEventModelCall: "ping", api.AgentRunEventOutput: "harness printed this"}
	for _, event := range list.Items {
		text, ok := want[event.Type]
		if !ok || !event.HasContent {
			continue
		}
		var content api.AgentRunEventContent
		c.do(http.MethodGet, fmt.Sprintf("/v1/agent-runs/%s/events/%d/content", runID, event.Seq), nil, &content)
		for _, side := range []*string{content.Input, content.Output} {
			if side != nil && strings.Contains(*side, text) {
				delete(want, event.Type)
			}
		}
	}
	if len(want) != 0 || !list.Finished {
		c.t.Fatalf("finished %v, events without their content: %v in %+v", list.Finished, want, list.Items)
	}
}

// storedWorkspace is the file that holds the run's kept workspace.
func storedWorkspace(ctx context.Context, t *testing.T, pool *pgxpool.Pool, storageRoot, runID string) string {
	t.Helper()
	var accountID string
	if err := pool.QueryRow(ctx, `SELECT account_id::text FROM agent_runs WHERE id = $1::uuid`, runID).Scan(&accountID); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(storageRoot, agentrunproto.WorkspaceImageKey(accountID, runID))
}

// claudeSession is the session Claude Code's JSON result names.
func claudeSession(t *testing.T, log string) string {
	t.Helper()
	for _, line := range strings.Split(log, "\n") {
		var result struct {
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(line)), &result) == nil && result.SessionID != "" {
			return result.SessionID
		}
	}
	t.Fatalf("no session in Claude Code's output:\n%s", log)
	return ""
}
