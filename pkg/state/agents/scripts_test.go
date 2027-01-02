// adr: 20270101112736
package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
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
	// Over the limit, as after a change of plan, a script can still be repaired.
	if got, err := put("daily", "c", 1); err != nil || got.Revision != 3 {
		t.Errorf("repair a script over the limit: %+v %v", got, err)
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

// adr: 20270101112736 — the version did no work in a run that followed a
// script, however it ended: the run is no evidence for or against it, teaches
// it nothing, and does not say how much memory its harness needs.
func TestScriptRunsSayNothingAboutTheirVersion(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	v := scriptedSpec()
	v.RecordContent, v.Memory = true, &api.AgentMemory{Provider: "openai", Model: "m"}
	if _, _, err := s.CreateAgent(ctx, account, "scripted", "", v, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutScript(ctx, account, "scripted", "daily", "x", 10); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_versions SET scoring='{"sample":100}' WHERE agent_id=(SELECT id FROM agents WHERE name='scripted')`); err != nil {
		t.Fatal(err)
	}
	exit := 0
	var last agents.Run
	var wrong []string
	for _, script := range []string{"daily", ""} {
		for _, f := range []agents.Finish{{State: agents.StateSucceeded, ExitCode: &exit},
			{State: agents.StateFailed, OutcomeCode: api.AgentOutcomeResultSchema, OutcomeMessage: "m", ExitCode: &exit}} {
			last = endRun(t, s, agents.Admission{Agent: "scripted", Script: script}, func(c agents.Claim) { //nolint:contextcheck // the shared helper uses its own context
				if _, err := pool.Exec(ctx, `INSERT INTO agent_run_usage (run_id,account_id,method,samples,expected_samples,measured_ms,paused_ms,private_mb_ms,
					unpaused_private_mb_ms,billable_mb_ms,peak_private_mb,cold_boot) VALUES ($1,$2,1,10,10,1,0,1,1,1,$3,false)`,
					c.RunID, account, map[bool]int{true: 40, false: 900}[script != ""]); err != nil {
					t.Fatal(err)
				}
			}, f)
			if f.State == agents.StateFailed {
				wrong = append(wrong, last.ID)
			}
		}
	}
	q := sqlc.New()
	stats, err := q.AgentVersionRunStats(ctx, pool, sqlc.AgentVersionRunStatsParams{AgentID: last.AgentID, Version: 1, MaxRows: 100, JudgingOutcomes: api.AgentRunJudgingOutcomes()})
	if err != nil || stats.Finished != 2 || stats.Failed != 1 {
		t.Errorf("a rollout sees %+v %v, want the agent's own two runs", stats, err)
	}
	all, err := s.Stats(ctx, account, "scripted", time.Now().Add(-time.Hour))
	if err != nil || len(all.Versions) != 1 || all.Versions[0].Runs != 4 || all.Versions[0].Succeeded != 1 || all.Versions[0].Failed != 1 {
		t.Errorf("stats %+v %v", all.Versions, err)
	}
	peak, err := q.AgentVersionPrivatePeak(ctx, pool, sqlc.AgentVersionPrivatePeakParams{AccountID: account, AgentID: last.AgentID, AgentVersion: 1, WindowRuns: 20})
	if err != nil || peak.Runs != 2 || peak.PeakMb != 900 {
		t.Errorf("peak %+v %v, want that of the agent's own runs", peak, err)
	}
	for _, succeeded := range []bool{true, false} {
		ids, err := q.ReplayableRuns(ctx, pool, sqlc.ReplayableRunsParams{AccountID: account, AgentID: last.AgentID, Days: 1, Succeeded: succeeded,
			RunIds: wrong, Outcomes: api.AgentRunPromptOutcomes(), MaxRows: 10})
		if err != nil || len(ids) != 1 {
			t.Errorf("replayable (succeeded %v): %v %v, want one", succeeded, ids, err)
		}
	}
	for _, table := range []string{"agent_run_memory_jobs", "agent_run_gradings"} {
		var n, scripted int
		if err := pool.QueryRow(ctx, `SELECT count(*), count(p.run_id) FROM `+table+` j LEFT JOIN agent_run_scripts p ON p.run_id=j.run_id`).Scan(&n, &scripted); err != nil || n != 1 || scripted != 0 {
			t.Errorf("%s: %d jobs, %d of them for scripts, %v", table, n, scripted, err)
		}
	}
}

func TestScriptStoppedByTheSpendCapSaysSo(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	if _, _, err := s.CreateAgent(ctx, account, "scripted", "", scriptedSpec(), 10); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutScript(ctx, account, "scripted", "daily", "x", 10); err != nil {
		t.Fatal(err)
	}
	for refused, want := range map[bool]string{true: api.AgentOutcomeBudgetExhausted, false: api.AgentOutcomeScriptStopped} {
		run := endRun(t, s, agents.Admission{Agent: "scripted", Script: "daily", AIBudgetMillicents: 200_000}, //nolint:contextcheck // as above
			func(c agents.Claim) { spend(t, pool, c.RunID, refused) }, //nolint:contextcheck // as above
			agents.Finish{State: agents.StateFailed, OutcomeCode: api.AgentOutcomeScriptStopped, OutcomeMessage: "m", ScriptStep: "label"})
		got, err := s.Run(ctx, account, run.ID)
		if err != nil || got.OutcomeCode != want || got.Script == nil || got.Script.StoppedAtStep != "label" {
			t.Errorf("refused %v: %s %q script %+v %v, want %s", refused, got.OutcomeCode, got.OutcomeMessage, got.Script, err, want)
		}
	}
}

func TestDeletedAgentLeavesNoScriptSource(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	for _, name := range []string{"scripted", "other"} {
		if _, _, err := s.CreateAgent(ctx, account, name, "", scriptedSpec(), 10); err != nil {
			t.Fatal(err)
		}
		if _, err := s.PutScript(ctx, account, name, "daily", "secret", 10); err != nil {
			t.Fatal(err)
		}
		endRun(t, s, agents.Admission{Agent: name, Script: "daily"}, nil, agents.Finish{State: agents.StateSucceeded}) //nolint:contextcheck // as above
	}
	if err := s.DeleteAgent(ctx, account, "scripted"); err != nil {
		t.Fatal(err)
	}
	var kept, copies, runs int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM agent_scripts), (SELECT count(*) FROM agent_run_scripts WHERE source<>''), (SELECT count(*) FROM agent_run_scripts)`).
		Scan(&kept, &copies, &runs); err != nil || kept != 1 || copies != 1 || runs != 2 {
		t.Errorf("%d scripts, %d of %d run copies with a source, %v; want those of the other agent", kept, copies, runs, err)
	}
}
