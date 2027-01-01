package agents_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

// adr: 20261222121500 — amendment 3: versions are compared by the runs that
// say something about them, and a tool's failures come from the timelines.
func TestAgentStats(t *testing.T) {
	r := newRollout(t) // version 1: 4 runs succeeded at 1000 each
	ctx := context.Background()
	r.release("two", nil)
	for _, end := range []struct{ state, outcome string }{
		{agents.StateSucceeded, ""}, {agents.StateFailed, "exit_code"}, {agents.StateFailed, "transport_failed"}, {agents.StateCancelled, ""},
	} {
		if r.runs(1, 2) != 1 {
			t.Fatal("the new version did not take the run")
		}
		r.finish(2, end.state, end.outcome, 500)
	}
	event := func(kind, data string) {
		t.Helper()
		if _, err := r.pool.Exec(ctx, `SELECT append_agent_run_event($1::uuid, $2::uuid, $3, $4::jsonb, 1000)`, r.lastID, account, kind, data); err != nil {
			t.Fatal(err)
		}
	}
	event("model_call", `{"tool_calls":[{"id":"a","name":"Bash"},{"id":"b","name":"Bash"},{"name":"NoID"}]}`)
	event("model_call", `{"outcome":"error","tool_results":[{"id":"a"},{"id":"b","error":true}]}`)
	event("model_call", `{"tool_results":[{"id":"a"},{"id":"b","error":true}],"tool_calls":null}`)
	event("tool_finished", `{"tool":"web_fetch","status":"ok"}`)
	event("tool_finished", `{"tool":"web_fetch","status":"failed"}`)

	stats, err := r.s.Stats(ctx, account, "triage", time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if stats.Runs != 8 || stats.ToolRuns != 8 || len(stats.Versions) != 2 {
		t.Fatalf("stats = %+v", stats)
	}
	for i, want := range []api.AgentVersionStats{
		{Version: 2, Runs: 4, Succeeded: 1, Failed: 1, ModelSpendMillicents: 2000},
		{Version: 1, Runs: 4, Succeeded: 4, ModelSpendMillicents: 4000},
	} {
		if got := stats.Versions[i]; got != want {
			t.Errorf("version %d = %+v, want %+v", want.Version, got, want)
		}
	}
	want := []api.AgentToolStats{{Name: "Bash", Where: "harness", Calls: 2, Failed: 1}, {Name: "web_fetch", Where: "gregale", Calls: 2, Failed: 1}, {Name: "NoID", Where: "harness", Calls: 1}}
	if !reflect.DeepEqual(stats.Tools, want) {
		t.Errorf("tools = %+v, want %+v", stats.Tools, want)
	}
	if later, err := r.s.Stats(ctx, account, "triage", time.Now().Add(time.Hour)); err != nil || later.Runs != 0 || later.Versions == nil || later.Tools == nil {
		t.Errorf("no runs gave %+v, %v", later, err)
	}
	if _, err := r.s.Stats(ctx, account, "nobody", time.Now()); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("an unknown agent gave %v", err)
	}
}

// adr: 20261222121500 — amendment 7: a rater has one score of a name, scores
// are averaged by run, and a version's looped runs are counted.
func TestScores(t *testing.T) {
	r := newRollout(t) // version 1: 4 runs succeeded
	ctx := context.Background()
	all, err := r.s.Runs(ctx, account, agents.RunFilter{Limit: 10})
	if err != nil || len(all) != 4 {
		t.Fatalf("%d runs, %v", len(all), err)
	}
	first, second := all[0].ID, all[1].ID
	put := func(run string, s agents.Score) {
		t.Helper()
		if _, err := r.s.PutScore(ctx, account, run, s); err != nil {
			t.Fatal(err)
		}
	}
	put(first, agents.Score{Name: "feedback", Source: "user", Rater: "a", Value: 0})
	put(first, agents.Score{Name: "feedback", Source: "user", Rater: "a", Value: 1, Comment: "better"})
	put(first, agents.Score{Name: "feedback", Source: "api", Rater: "a", Value: 0})
	put(second, agents.Score{Name: "feedback", Source: "user", Rater: "a", Value: 1})
	put(second, agents.Score{Name: "accuracy", Source: "api", Value: 0.2})
	if _, err := r.pool.Exec(ctx, `INSERT INTO agent_run_loops (run_id, account_id, tool, repeats, calls) VALUES ($1, $2, 'Bash', 5, 1), ($1, $2, 'Edit', 5, 1)`, first, account); err != nil {
		t.Fatal(err)
	}

	got, err := r.s.Scores(ctx, account, first)
	if err != nil || len(got) != 2 || got[1].Value != 1 || got[1].Comment != "better" || !got[1].UpdatedAt.After(got[1].CreatedAt) {
		t.Fatalf("scores %+v, %v", got, err)
	}
	stats, err := r.s.Stats(ctx, account, "triage", time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	// The first run averages 0.5 and the second is 1.
	if want := []api.AgentScoreStats{{Version: 1, Name: "feedback", Runs: 2, Average: 0.75}, {Version: 1, Name: "accuracy", Runs: 1, Average: 0.2}}; !reflect.DeepEqual(stats.Scores, want) {
		t.Errorf("score stats %+v, want %+v", stats.Scores, want)
	}
	if stats.Versions[0].Looped != 1 {
		t.Errorf("looped runs %d, want 1", stats.Versions[0].Looped)
	}

	half := 0.5
	for _, tc := range []struct {
		name string
		want int
	}{{"", 2}, {"feedback", 1}, {"accuracy", 1}, {"other", 0}} {
		if runs, err := r.s.Runs(ctx, account, agents.RunFilter{AgentSearch: api.AgentSearch{ScoreBelow: &half, Score: tc.name}, Limit: 10}); err != nil || len(runs) != tc.want {
			t.Errorf("runs scored below 0.5 in %q: %d, %v, want %d", tc.name, len(runs), err, tc.want)
		}
	}

	if _, err := r.s.PutScore(ctx, other, first, agents.Score{Name: "x", Source: "api"}); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("another account scored the run: %v", err)
	}
	if _, err := r.s.Scores(ctx, other, first); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("another account read the scores: %v", err)
	}
	rater := "a"
	if err := r.s.DeleteScore(ctx, other, first, "feedback", nil); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("another account deleted the scores: %v", err)
	}
	if err := r.s.DeleteScore(ctx, account, first, "feedback", &rater); err != nil {
		t.Error(err)
	}
	if err := r.s.DeleteScore(ctx, account, first, "feedback", nil); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("deleting twice: %v", err)
	}
	for i := range api.AgentRunScoresMax {
		put(first, agents.Score{Name: "feedback", Source: "api", Rater: strconv.Itoa(i)})
	}
	var limit *agents.LimitError
	if _, err := r.s.PutScore(ctx, account, first, agents.Score{Name: "one-more", Source: "api"}); !errors.As(err, &limit) {
		t.Errorf("a full run took one more score: %v", err)
	}
	put(first, agents.Score{Name: "feedback", Source: "api", Rater: "7", Value: 1}) // a change still fits
}

func TestScoreTokens(t *testing.T) {
	r := newRollout(t)
	ctx := context.Background()
	runs, err := r.s.Runs(ctx, account, agents.RunFilter{Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	run := runs[0].ID
	hash := func(i int) []byte { sum := sha256.Sum256([]byte(strconv.Itoa(i))); return sum[:] }
	token := func(i int) agents.NewScoreToken {
		return agents.NewScoreToken{Hash: hash(i), Name: "feedback", Rater: "visitor", Origins: []string{"https://a.example"}, TTL: time.Hour}
	}
	if _, err := r.s.CreateScoreToken(ctx, other, run, token(0)); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("another account made a token: %v", err)
	}
	for i := range api.AgentRunScoreTokensMax {
		if _, err := r.s.CreateScoreToken(ctx, account, run, token(i)); err != nil {
			t.Fatal(err)
		}
	}
	var limit *agents.LimitError
	if _, err := r.s.CreateScoreToken(ctx, account, run, token(99)); !errors.As(err, &limit) {
		t.Errorf("one token too many: %v", err)
	}
	got, err := r.s.ScoreTokenByHash(ctx, hash(1))
	if err != nil || got.AccountID != account || got.RunID != run || got.Name != "feedback" || got.Rater != "visitor" || len(got.Origins) != 1 {
		t.Fatalf("token %+v, %v", got, err)
	}
	if _, err := r.pool.Exec(ctx, `UPDATE agent_run_score_tokens SET expires_at=now()-interval '1 second' WHERE token_hash=$1`, hash(1)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.ScoreTokenByHash(ctx, hash(1)); !errors.Is(err, agents.ErrScoreTokenInvalid) {
		t.Errorf("an expired token works: %v", err)
	}
	if err := r.s.RevokeScoreTokens(ctx, account, run); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.ScoreTokenByHash(ctx, hash(2)); !errors.Is(err, agents.ErrScoreTokenInvalid) {
		t.Errorf("a revoked token works: %v", err)
	}
}

// Comments and expired tokens go with the plan's retention; values stay.
func TestScoresArePruned(t *testing.T) {
	r := newRollout(t)
	ctx := context.Background()
	runs, err := r.s.Runs(ctx, account, agents.RunFilter{Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"old", "new"} {
		if _, err := r.s.PutScore(ctx, account, runs[0].ID, agents.Score{Name: name, Source: "api", Value: 1, Comment: "words"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.pool.Exec(ctx, `UPDATE agent_run_scores SET updated_at=now()-interval '400 days' WHERE name='old'`); err != nil {
		t.Fatal(err)
	}
	if _, err := r.pool.Exec(ctx, `INSERT INTO agent_run_score_tokens VALUES (sha256('x'), $1, 'n', 'r', '{https://a.example}', now(), now()-interval '1 hour')`, runs[0].ID); err != nil {
		t.Fatal(err)
	}
	if n, err := r.s.PruneTimelines(ctx); err != nil || n < 2 {
		t.Fatalf("pruned %d, %v", n, err)
	}
	scores, err := r.s.Scores(ctx, account, runs[0].ID)
	if err != nil || len(scores) != 2 || scores[0].Comment != "words" || scores[1].Comment != "" || scores[1].Value != 1 {
		t.Errorf("scores %+v, %v", scores, err)
	}
	var tokens int
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM agent_run_score_tokens`).Scan(&tokens); err != nil || tokens != 0 {
		t.Errorf("%d expired tokens left, %v", tokens, err)
	}
}
