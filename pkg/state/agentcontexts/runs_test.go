package agentcontexts_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

func turn(key string, body string, input, cached int64) agentcontext.Turn {
	return agentcontext.Turn{
		AccountID: acct, RunKey: key, Source: api.AgentContextRunSourceHeader, Model: "claude-x",
		UsageKnown: true, InputTokens: input, CachedInputTokens: cached, OutputTokens: 10, CostMillicents: 7,
		Segments: agentcontext.SegmentRequest(agentcontext.FormatAnthropic, []byte(body)),
	}
}

func TestContextRunTimelineDiffOutcomeAndSweep(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "base", map[string]string{
		"context.yaml": "budget_tokens: 50\n", "rules.md": "Use errors.Is.\n", "faq.md": "faq\n",
	}), "", false); err != nil {
		t.Fatal(err)
	}
	res, err := s.Resolve(ctx, acct, "base", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecordRead(ctx, acct, "sess-1", agentcontexts.ReadEvent{Kind: api.AgentContextEventRead,
		Resolution: res, Package: "base", Version: 1, Path: "rules.md"}); err != nil {
		t.Fatal(err)
	}
	t1 := `{"system":[{"type":"text","text":"be brief"}],"messages":[{"role":"user","content":"hi"}]}`
	t2 := `{"system":[{"type":"text","text":"be brief","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"yo"},{"role":"user","content":"hi"}]}`
	if err := s.RecordTurn(ctx, turn("sess-1", t1, 40, 0)); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordTurn(ctx, turn("sess-1", t2, 80, 70)); err != nil {
		t.Fatal(err)
	}

	d, err := s.RunDetail(ctx, acct, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	if d.Turns != 2 || d.InputTokens != 120 || d.CachedInputTokens != 70 || d.CostMillicents != 14 || d.Context != "base@1" || d.BudgetTokens != 50 {
		t.Fatalf("run = %+v", d.AgentContextRun)
	}
	if len(d.TurnList) != 2 || d.TurnList[0].Added != 2 || d.TurnList[1].Added != 2 || d.TurnList[1].Removed != 0 ||
		!d.TurnList[1].OverBudget || d.TurnList[0].OverBudget || d.TurnList[1].DuplicateTokens == 0 {
		t.Fatalf("turns = %+v", d.TurnList)
	}
	if len(d.Unread) != 1 || d.Unread[0] != "base@1/faq.md" || len(d.Events) != 2 || d.Events[0].Kind != "pin" {
		t.Fatalf("unread = %v events = %+v", d.Unread, d.Events)
	}

	tv, err := s.Turn(ctx, acct, "sess-1", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(tv.Segments) != 4 || tv.Segments[0].Change != "unchanged" || !tv.Segments[0].Cached ||
		tv.Segments[2].Change != "added" || !tv.Segments[3].Duplicate {
		t.Fatalf("turn 2 = %+v", tv.Segments)
	}
	if _, err := s.Turn(ctx, acct, "sess-1", 3); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("missing turn: %v", err)
	}

	if err := s.RecordTurn(ctx, turn("sess-2", t1, 40, 0)); err != nil {
		t.Fatal(err)
	}
	diff, err := s.DiffRuns(ctx, acct, "sess-1", "sess-2")
	if err != nil {
		t.Fatal(err)
	}
	if diff.Shared != 2 || len(diff.OnlyRun) != 2 || len(diff.OnlyAgainst) != 0 {
		t.Fatalf("diff = %+v", diff)
	}

	// A read of another resolution is a context change, not a refusal.
	if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "other", map[string]string{"a.md": "a"}), "", false); err != nil {
		t.Fatal(err)
	}
	res2, err := s.Resolve(ctx, acct, "other", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecordRead(ctx, acct, "sess-1", agentcontexts.ReadEvent{Kind: api.AgentContextEventSearch, Resolution: res2}); err != nil {
		t.Fatal(err)
	}

	score := 0.8
	run, err := s.SetOutcome(ctx, acct, "sess-1", api.AgentContextOutcomeRequest{Result: "success", Score: &score})
	if err != nil {
		t.Fatal(err)
	}
	if run.Outcome == nil || run.Outcome.Result != "success" || *run.Outcome.Score != 0.8 || run.ContextChanges != 1 || run.Context != "base@1" {
		t.Fatalf("outcome run = %+v", run)
	}
	if _, err := s.SetOutcome(ctx, acct, "sess-1", api.AgentContextOutcomeRequest{Result: "maybe"}); !errors.Is(err, agentcontexts.ErrInvalidRun) {
		t.Fatalf("bad outcome: %v", err)
	}
	// A run whose first call failed has only its outcome; the same key of
	// another account is another run.
	if made, err := s.SetOutcome(ctx, other, "sess-1", api.AgentContextOutcomeRequest{Result: "failure"}); err != nil || made.Outcome == nil ||
		made.Outcome.Result != "failure" || made.Turns != 0 || made.Context != "" {
		t.Fatalf("outcome of an unrecorded run = %+v, %v", made, err)
	}
	for _, key := range []string{"agent-run:x", "run:x", "suite-x-1", "a/b"} {
		if _, err := s.SetOutcome(ctx, acct, key, api.AgentContextOutcomeRequest{Result: "success"}); !errors.Is(err, agentcontexts.ErrNotFound) {
			t.Fatalf("outcome made a run under %q: %v", key, err)
		}
	}

	page, err := s.ListRuns(ctx, acct, "", 1)
	if err != nil || len(page.Runs) != 1 || page.Next == "" {
		t.Fatalf("page 1 = %+v, %v", page, err)
	}
	page2, err := s.ListRuns(ctx, acct, page.Next, 1)
	if err != nil || len(page2.Runs) != 1 || page2.Runs[0].Key == page.Runs[0].Key || page2.Next != "" {
		t.Fatalf("page 2 = %+v, %v", page2, err)
	}

	// Digests are keyed per account: the same request digests differently.
	otherTurn := turn("sess-1", t1, 40, 0)
	otherTurn.AccountID = other
	if err := s.RecordTurn(ctx, otherTurn); err != nil {
		t.Fatal(err)
	}
	mine, _ := s.Turn(ctx, acct, "sess-2", 1)
	theirs, _ := s.Turn(ctx, other, "sess-1", 1)
	if mine.Segments[0].Digest == theirs.Segments[0].Digest {
		t.Fatal("digests must differ across accounts")
	}

	// Retention: Pro keeps 30 days.
	if _, err := pool.Exec(ctx, `UPDATE agent_context_runs SET last_at = now() - interval '31 days' WHERE run_key = 'sess-2'`); err != nil {
		t.Fatal(err)
	}
	n, err := s.SweepRuns(ctx, time.Now(), 100)
	if err != nil || n != 1 {
		t.Fatalf("sweep = %d, %v", n, err)
	}
	if _, err := s.RunDetail(ctx, acct, "sess-2"); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("swept run remains: %v", err)
	}
	if err := s.RecordTurn(ctx, agentcontext.Turn{AccountID: acct, RunKey: "bad/key", Source: "header"}); !errors.Is(err, agentcontexts.ErrInvalidRun) {
		t.Fatalf("bad key: %v", err)
	}
}
