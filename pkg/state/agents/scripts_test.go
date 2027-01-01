// adr: 20270101112736
package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func scriptedSpec() agents.VersionSpec {
	v := spec()
	v.ResultSchema = json.RawMessage(`{"type": "object"}`)
	return v
}

func TestScriptsAreKeptByName(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	put := func(name, source string, limit int) (agents.Script, error) {
		return s.PutScript(ctx, account, "triage", name, source, limit)
	}
	for i, step := range []struct {
		source   string
		revision int
	}{{"a", 1}, {"a", 1}, {"b", 2}} {
		if got, err := put("daily", step.source, 1); err != nil || got.Revision != step.revision || got.Source != step.source {
			t.Fatalf("put %d: %+v %v", i, got, err)
		}
	}
	var limit *agents.LimitError
	if _, err := put("weekly", "a", 1); !errors.As(err, &limit) || limit.Limit != "AgentScriptsMax" {
		t.Errorf("a script past the limit: %v", err)
	}
	if _, err := put("weekly", "a", 2); err != nil {
		t.Fatal(err)
	}
	list, err := s.Scripts(ctx, account, "triage")
	if err != nil || len(list) != 2 || list[0].Name != "daily" || list[1].Name != "weekly" {
		t.Errorf("list %+v %v", list, err)
	}
	const other = "99999999-9999-4999-8999-999999999999"
	if _, err := s.Script(ctx, other, "triage", "daily"); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("another account reads it: %v", err)
	}
	if err := s.DeleteScript(ctx, account, "triage", "daily"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Script(ctx, account, "triage", "daily"); !errors.Is(err, agents.ErrScriptNotFound) {
		t.Errorf("read a deleted script: %v", err)
	}
	if err := s.DeleteScript(ctx, account, "triage", "daily"); !errors.Is(err, agents.ErrScriptNotFound) {
		t.Errorf("delete it again: %v", err)
	}
}

func TestScriptNeedsAPresetAndASchema(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	own, unchecked := scriptedSpec(), spec()
	own.Harness = agents.Harness{Image: "ghcr.io/acme/agent:1", Run: []string{"go"}}
	for name, c := range map[string]struct {
		spec   agents.VersionSpec
		script string
		want   error
	}{
		"own-image": {own, "daily", agents.ErrScriptHarness},
		"no-schema": {unchecked, "daily", agents.ErrScriptResultSchema},
		"missing":   {scriptedSpec(), "weekly", agents.ErrScriptNotFound},
	} {
		if _, _, err := s.CreateAgent(ctx, account, name, "", c.spec, 10); err != nil {
			t.Fatal(err)
		}
		if _, err := s.PutScript(ctx, account, name, "daily", "x", 10); err != nil {
			t.Fatal(err)
		}
		_, _, err := s.AdmitRun(ctx, agents.Admission{AccountID: account, Agent: name, Trigger: "api", Script: c.script, Limits: roomy})
		if !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
		if runs, err := s.Runs(ctx, account, agents.RunFilter{Agent: name, Limit: 5}); err != nil || len(runs) != 0 {
			t.Errorf("%s: a refused run was kept: %+v %v", name, runs, err)
		}
	}
}

// A run keeps the script it was admitted with, whatever happens to it later,
// and its model calls are no conversation a later run could resume.
func TestRunKeepsItsScript(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	v := scriptedSpec()
	v.KeepWorkspace, v.Checkpoints, v.RecordContent = true, true, true
	v.Memory = &api.AgentMemory{Provider: "openai", Model: "m"}
	if _, _, err := s.CreateAgent(ctx, account, "scripted", "", v, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutScript(ctx, account, "scripted", "daily", "first", 10); err != nil {
		t.Fatal(err)
	}
	a := agents.Admission{Agent: "scripted", Script: "daily"}
	run := admit(t, s, a) //nolint:contextcheck // the shared helper uses its own background context
	if _, err := s.PutScript(ctx, account, "scripted", "daily", "second", 10); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteScript(ctx, account, "scripted", "daily"); err != nil {
		t.Fatal(err)
	}
	claim, found, err := s.ClaimRun(ctx, "agentd-1", "tok", ttl, maxLive(10))
	if err != nil || !found || claim.Script == nil || claim.Script.Source != "first" || claim.Script.Revision != 1 {
		t.Fatalf("claim %+v script %+v %v %v", claim, claim.Script, found, err)
	}
	if claim.Checkpoints || claim.Memory || !claim.KeepWorkspace {
		t.Errorf("claim %+v: a script has files to keep, and no conversation", claim)
	}
	if err := s.MarkRunning(ctx, run.ID, "tok", "agents-1", "agent-x", 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO agent_run_ai_spend (run_id, account_id, spent_millicents, calls) VALUES ($1, $2, 1, 1)`, run.ID, account); err != nil {
		t.Fatal(err)
	}
	if err := s.ReserveWorkspace(ctx, account, run.ID, "tok", "k"); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishRun(ctx, account, run.ID, "tok", agents.Finish{State: agents.StateFailed, OutcomeCode: api.AgentOutcomeScriptStopped,
		OutcomeMessage: "m", ScriptStep: "pay", Workspace: &agents.SavedWorkspace{SHA256: strings.Repeat("a", 64), Bytes: 1, Session: true}}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Run(ctx, account, run.ID)
	if err != nil || got.Script == nil || got.Script.StoppedAtStep != "pay" || got.Workspace == nil || got.Workspace.Session {
		t.Errorf("run %+v script %+v workspace %+v %v", got, got.Script, got.Workspace, err)
	}
	if plain, err := s.Run(ctx, account, admit(t, s, agents.Admission{}).ID); err != nil || plain.Script != nil { //nolint:contextcheck // as above
		t.Errorf("a run without a script: %+v %v", plain.Script, err)
	}
}

func TestStoppedScriptDoesNotJudgeItsAgent(t *testing.T) {
	if api.AgentRunPlatformFault(api.AgentOutcomeScriptStopped, true) {
		t.Error("a stopped script counts as Gregale's fault")
	}
	if api.AgentRunJudgesAgent(api.AgentOutcomeScriptStopped, true) {
		t.Error("a stopped script counts against the agent's version")
	}
	for _, code := range api.AgentRunJudgingOutcomes() {
		if code == api.AgentOutcomeScriptStopped {
			t.Error("a stopped script is among the judging outcomes")
		}
	}
}
