// adr: 20261224162000
package agentd_test

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// modelIntegrations gives the account a model of each provider, which
// variants and judges need.
func modelIntegrations(t *testing.T, pool *pgxpool.Pool) map[string]string {
	t.Helper()
	models := map[string]string{"openai": uuid.NewString(), "anthropic": uuid.NewString()}
	for provider, id := range models {
		if _, err := pool.Exec(context.Background(), `INSERT INTO outbound_integrations (id, account_id, enabled, owner_kind, ai_provider)
			VALUES ($1, $2, true, 'customer', $3)`, id, account, provider); err != nil {
			t.Fatal(err)
		}
	}
	return models
}

// agentd runs the candidates and the judge, and gives the run the caller
// started the winner's outputs.
func TestFanoutRunsToItsWinner(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	fake := &fakeSchedd{}
	files := &memStorage{}
	a := newAgentd(t, store, fake).WithOutputFiles(&agentd.OutputFiles{Storage: files})
	spec := agentstore.VersionSpec{Harness: agentstore.Harness{Preset: "codex", Run: []string{"ok", "{prompt}"}}, PromptTemplate: "Triage: {{prompt}}", RAMMB: 1024, TimeoutSec: 60,
		Integrations: modelIntegrations(t, pool)}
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
	// A storage fault while the judge's files are read costs it nothing: it
	// is queued again.
	files.failGet = errors.New("storage is away")
	if claimed, err := a.ClaimOnce(ctx); err != nil || !claimed {
		t.Fatalf("claim the judge: %v %v", claimed, err)
	}
	for _, m := range runState(t, store, run.ID).Fanout.Members {
		if m.Role == api.AgentFanoutJudgeRun && m.State != agentstore.StateQueued {
			t.Fatalf("the judge is %s after a storage fault", m.State)
		}
	}
	// A requeued run waits a moment before it is claimed again.
	if _, err := pool.Exec(ctx, `UPDATE agent_runs SET updated_at = updated_at - interval '1 hour' WHERE state = 'queued'`); err != nil {
		t.Fatal(err)
	}
	// The scripted harness knows no codex, so the judge itself fails.
	if claimed, err := a.ClaimOnce(ctx); err != nil || !claimed {
		t.Fatalf("no judge was queued: %v %v", claimed, err)
	}
	got := map[string]string{}
	for _, f := range fake.run.Files {
		got[f.Path] = string(f.Content)
	}
	if got["task.txt"] != "Triage: be brief" || !strings.Contains(got["candidates/1/result.json"], "{") || got["candidates/2/result.json"] == "" || got["candidates/1/files/report.md"] != "# ok" ||
		!strings.Contains(got["prompt.txt"], "be strict") || strings.Contains(got["prompt.txt"], "Triage") {
		t.Fatalf("the judge got %v: %v", slices.Sorted(maps.Keys(got)), got)
	}
	if err := a.AdvanceFanoutsOnce(ctx); err != nil {
		t.Fatal(err)
	}
	ended := runState(t, store, run.ID)
	if ended.State != agentstore.StateSucceeded || ended.Fanout.WinnerRunID == "" {
		t.Fatalf("ended %+v %+v", ended, ended.Fanout)
	}
	mine, err := store.RunOutputs(ctx, account, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if theirs, err := store.RunOutputs(ctx, account, ended.Fanout.WinnerRunID); err != nil || string(mine.Result) != string(theirs.Result) || len(mine.Files) != len(theirs.Files) {
		t.Errorf("outputs %+v, the winner's %+v %v", mine, theirs, err)
	}
}

// A variant keeps the session files of its own harness, not of its version's.
func TestFanoutVariantKeepsItsSession(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	fake := &fakeSchedd{}
	a := newAgentd(t, store, fake).WithWorkspaces(&agentd.Workspaces{Store: store, Storage: &memStorage{}, TempDir: t.TempDir()})
	spec := agentstore.VersionSpec{Harness: agentstore.Harness{Preset: "codex", Run: []string{"ok", "{prompt}"}}, PromptTemplate: "go", RAMMB: 1024, TimeoutSec: 60,
		Integrations: modelIntegrations(t, pool)}
	if _, _, err := store.CreateAgent(ctx, account, "ok", "", spec, 10); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.AdmitRun(ctx, agentstore.Admission{AccountID: account, Agent: "ok", Trigger: "api",
		Fanout: &api.AgentFanout{Count: 2, Variants: []string{"claude-code"}, Pick: "cheapest", Test: "true"},
		Limits: agentstore.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096, FanoutMax: 8}}); err != nil {
		t.Fatal(err)
	}
	if claimed, err := a.ClaimOnce(ctx); err != nil || !claimed {
		t.Fatalf("claim %v %v", claimed, err)
	}
	claude, _ := agentpresets.Lookup("claude-code")
	if keep := fake.run.KeepWorkspace; keep == nil || !slices.Equal(keep.HomePaths, claude.SessionPaths) {
		t.Fatalf("keeps %+v, want the paths %v", keep, claude.SessionPaths)
	}
}

// pagedFanouts answers full pages whose first fan-out fails.
type pagedFanouts struct {
	*agentstore.Store
	skips []int
}

func (p *pagedFanouts) AdvanceFanouts(_ context.Context, skip, limit int, _, _ bool) ([]agentstore.FanoutEnd, int, error) {
	p.skips = append(p.skips, skip)
	if skip > limit {
		return nil, 1, nil
	}
	return nil, limit, errors.New("one fan-out failed")
}

// A fan-out that keeps failing does not hold back those on later pages.
func TestAdvanceFanoutsGoesPastFailures(t *testing.T) {
	_, store := openStore(t)
	paged := &pagedFanouts{Store: store}
	if err := newAgentd(t, paged, &fakeSchedd{}).AdvanceFanoutsOnce(context.Background()); err == nil || len(paged.skips) != 3 {
		t.Fatalf("pages %v, %v", paged.skips, err)
	}
}
