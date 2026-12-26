package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agents "github.com/onebox-faas/faas/pkg/state/agents"
)

// adr: 20261226090000 §1, §3 — recipes are the account's own, capped and
// replaced only when asked; a run keeps its copy of the steps, and its
// repeat ends once.
func TestBrowserRecipes(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	recipe := agents.BrowserRecipe{AccountID: account, Name: "mug", Goal: "Order a {{product}}", StartURL: "https://shop.test/",
		IntegrationID: "4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11", Model: "claude-sonnet-5-6", Confirm: "ask", Inputs: []string{"product"},
		Steps: json.RawMessage(`[{"tool":"back","input":{}},{"tool":"back","input":{}}]`), SourceRunID: "5f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11"}
	saved, err := s.SaveBrowserRecipe(ctx, recipe, false, 1)
	if err != nil || saved.Revision != 1 || !slices.Equal(saved.Inputs, recipe.Inputs) || saved.Schema != nil || saved.CreatedAt.IsZero() {
		t.Fatalf("save = %+v, %v", saved, err)
	}
	if _, err := s.SaveBrowserRecipe(ctx, recipe, false, 5); !errors.Is(err, agents.ErrBrowserRecipeExists) {
		t.Errorf("a name in use = %v", err)
	}
	recipe.Schema = json.RawMessage(`{"type": "object"}`)
	if again, err := s.SaveBrowserRecipe(ctx, recipe, true, 1); err != nil || again.Revision != 2 || again.ID != saved.ID || len(again.Schema) == 0 {
		t.Errorf("replace at the cap = %+v, %v", again, err)
	}
	second := recipe
	second.Name = "cup"
	if _, err := s.SaveBrowserRecipe(ctx, second, true, 1); !errors.Is(err, agents.ErrBrowserRecipesFull) {
		t.Errorf("one past the cap = %v", err)
	}
	if list, err := s.BrowserRecipes(ctx, account, 10); err != nil || len(list) != 1 || list[0].Name != "mug" {
		t.Errorf("list = %+v, %v", list, err)
	}
	if _, err := s.GetBrowserRecipe(ctx, other, "mug"); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("another account's recipe = %v", err)
	}
	if err := s.DeleteBrowserRecipe(ctx, other, "mug"); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("another account's delete = %v", err)
	}

	sb := admitSandbox(t, s, agents.SandboxAdmission{Preset: api.SandboxPresetDesktop, RAMMB: 2048, NetworkMode: "web",
		DesktopResolution: "1280x800"})
	req := api.SandboxDesktopRunRequest{Goal: "Order a cup", IntegrationID: recipe.IntegrationID, Model: recipe.Model, MaxSteps: 5,
		View: "text", Confirm: "ask", Recipe: "mug", RecipeRevision: 2, Replay: recipe.Steps, SkipAnswer: true}
	id, _, err := s.CreateSandboxDesktopRun(ctx, account, sb.ID, "k1", req, nil, 20, 20)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteBrowserRecipe(ctx, account, "mug"); err != nil {
		t.Fatal(err)
	}
	claim, ok, err := s.ClaimSandboxDesktopRun(ctx, time.Minute)
	if err != nil || !ok || claim.ID != id || !claim.SkipAnswer || claim.ReplayStopStep != 0 {
		t.Fatalf("claim = %+v, %v, %v", claim, ok, err)
	}
	var steps []map[string]any
	if json.Unmarshal(claim.Replay, &steps) != nil || len(steps) != 2 {
		t.Fatalf("the run lost its steps with the recipe: %s", claim.Replay)
	}
	stale := claim
	stale.ClaimedAt = claim.ClaimedAt.Add(-time.Second)
	if ok, err := s.StopSandboxDesktopRunReplay(ctx, stale, 1, "gone"); err != nil || ok {
		t.Errorf("a stale claim's stop = %v, %v", ok, err)
	}
	if ok, err := s.StopSandboxDesktopRunReplay(ctx, claim, 2, "the control is gone"); err != nil || !ok {
		t.Fatalf("stop = %v, %v", ok, err)
	}
	if ok, err := s.StopSandboxDesktopRunReplay(ctx, claim, 1, ""); err != nil || ok {
		t.Errorf("a second stop = %v, %v", ok, err)
	}
	run, err := s.GetSandboxDesktopRun(ctx, account, sb.ID, id)
	want := agents.SandboxDesktopRunReplay{Recipe: "mug", Revision: 2, Total: 2, SkipAnswer: true, StopStep: 2, StopReason: "the control is gone"}
	if err != nil || run.Replay != want {
		t.Errorf("run = %+v, %v, want %+v", run.Replay, err, want)
	}
}
