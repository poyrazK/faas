// adr: 20261224162000
package agentd_test

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// agentd runs the candidates and the judge, and gives the run the caller
// started the winner's outputs.
func TestFanoutRunsToItsWinner(t *testing.T) {
	_, store := openStore(t)
	ctx := context.Background()
	fake := &fakeSchedd{}
	a := newAgentd(t, store, fake)
	spec := agentstore.VersionSpec{Harness: agentstore.Harness{Preset: "codex", Run: []string{"ok", "{prompt}"}}, PromptTemplate: "Triage: {{prompt}}", RAMMB: 1024, TimeoutSec: 60}
	if _, _, err := store.CreateAgent(ctx, account, "ok", "", spec, 10); err != nil {
		t.Fatal(err)
	}
	prompt := "be brief"
	run, _, err := store.AdmitRun(ctx, agentstore.Admission{AccountID: account, Agent: "ok", Trigger: "api", Prompt: &prompt,
		Fanout: &api.AgentFanout{Count: 2, Pick: api.AgentFanoutPickJudge, Judge: &api.AgentFanoutJudge{Instructions: "be strict"}},
		Limits: agentstore.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096, FanoutMax: 8}})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if claimed, err := a.ClaimOnce(ctx); err != nil || !claimed {
			t.Fatalf("claim %v %v", claimed, err)
		}
	}
	if err := a.AdvanceFanoutsOnce(ctx); err != nil {
		t.Fatal(err)
	}
	// The scripted harness knows no codex, so the judge itself fails.
	if claimed, err := a.ClaimOnce(ctx); err != nil || !claimed {
		t.Fatalf("no judge was queued: %v %v", claimed, err)
	}
	files := map[string]string{}
	for _, f := range fake.run.Files {
		files[f.Path] = string(f.Content)
	}
	if files["task.txt"] != "Triage: be brief" || !strings.Contains(files["candidates/1/result.json"], "{") || files["candidates/2/result.json"] == "" ||
		!strings.Contains(files["prompt.txt"], "be strict") || strings.Contains(files["prompt.txt"], "Triage") {
		t.Fatalf("the judge got %v: %v", slices.Sorted(maps.Keys(files)), files)
	}
	if err := a.AdvanceFanoutsOnce(ctx); err != nil {
		t.Fatal(err)
	}
	got := runState(t, store, run.ID)
	if got.State != agentstore.StateSucceeded || got.Fanout.WinnerRunID == "" {
		t.Fatalf("ended %+v %+v", got, got.Fanout)
	}
	mine, err := store.RunOutputs(ctx, account, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if theirs, err := store.RunOutputs(ctx, account, got.Fanout.WinnerRunID); err != nil || string(mine.Result) != string(theirs.Result) || len(mine.Files) != len(theirs.Files) {
		t.Errorf("outputs %+v, the winner's %+v %v", mine, theirs, err)
	}
}
