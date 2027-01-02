package agents_test

// adr: 20261222121500

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func (r *rollout) exec(sql string, args ...any) {
	r.t.Helper()
	if _, err := r.pool.Exec(context.Background(), sql, args...); err != nil {
		r.t.Fatal(err)
	}
}

// Amendment 9: runs are found by what happened in them.
func TestRunSearch(t *testing.T) {
	r := newRollout(t) // version 1: 4 runs succeeded at 1000 each
	ctx := context.Background()
	r.release("two", nil)
	r.runs(1, 2)
	r.finish(2, agents.StateFailed, "exit_code", 50)
	all, err := r.s.Runs(ctx, account, agents.RunFilter{Limit: 10})
	if err != nil || len(all) != 5 {
		t.Fatalf("%d runs, %v", len(all), err)
	}
	last, first := all[0].ID, all[4].ID
	r.exec(`SELECT append_agent_run_event($1::uuid, $2::uuid, 'model_call', '{"model":"gpt-x","tool_calls":[{"id":"a","name":"Bash"}]}'::jsonb, 1000)`, last, account)
	r.exec(`SELECT append_agent_run_event($1::uuid, $2::uuid, 'tool_finished', '{"tool":"web_fetch","status":"ok"}'::jsonb, 1000)`, first, account)
	r.exec(`INSERT INTO agent_run_loops (run_id, account_id, tool, repeats, calls) VALUES ($1, $2, 'Bash', 5, 1)`, first, account)
	r.exec(`UPDATE agent_runs SET prompt='Fix the Login page' WHERE id=$1`, first)
	r.exec(`UPDATE agent_runs SET started_at=finished_at-interval '10 minutes', queued_at=now()-interval '2 days' WHERE id=$1`, first)
	yes := true
	for name, tc := range map[string]struct {
		f    agents.RunFilter
		want []string
	}{
		"version":          {agents.RunFilter{Version: 2}, []string{last}},
		"harness tool":     {agents.RunFilter{AgentSearch: api.AgentSearch{Tool: "Bash"}}, []string{last}},
		"gregale tool":     {agents.RunFilter{AgentSearch: api.AgentSearch{Tool: "web_fetch"}}, []string{first}},
		"model":            {agents.RunFilter{AgentSearch: api.AgentSearch{Model: "gpt-x"}}, []string{last}},
		"cost and version": {agents.RunFilter{Version: 2, AgentSearch: api.AgentSearch{MinCostMillicents: 51}}, nil},
		"duration":         {agents.RunFilter{AgentSearch: api.AgentSearch{MinDuration: 9 * time.Minute}}, []string{first}},
		"until":            {agents.RunFilter{AgentSearch: api.AgentSearch{Until: time.Now().Add(-time.Hour)}}, []string{first}},
		"since, looped":    {agents.RunFilter{AgentSearch: api.AgentSearch{Looped: &yes, Since: time.Now().Add(-time.Hour)}}, nil},
		"looped":           {agents.RunFilter{AgentSearch: api.AgentSearch{Looped: &yes}}, []string{first}},
		"text":             {agents.RunFilter{AgentSearch: api.AgentSearch{Text: "the login"}}, []string{first}},
	} {
		tc.f.Limit = 10
		list, err := r.s.Runs(ctx, account, tc.f)
		var got []string
		for _, one := range list {
			got = append(got, one.ID)
		}
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %v, %v, want %v", name, got, err, tc.want)
		}
	}
	if list, err := r.s.Runs(ctx, account, agents.RunFilter{Limit: 10, AgentSearch: api.AgentSearch{MinCostMillicents: 51}}); err != nil || len(list) != 4 {
		t.Errorf("runs over 51: %d, %v", len(list), err)
	}
}

func TestRunDailyStats(t *testing.T) {
	r := newRollout(t)
	ctx := context.Background()
	all, err := r.s.Runs(ctx, account, agents.RunFilter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	r.exec(`UPDATE agent_runs SET finished_at=finished_at-interval '2 days', started_at=started_at-interval '2 days 3 seconds', state='failed', exit_code=1, outcome_code=NULL WHERE id=$1`, all[3].ID)
	r.exec(`INSERT INTO agent_run_loops (run_id, account_id, tool, repeats, calls) VALUES ($1, $2, 'Bash', 5, 1)`, all[3].ID, account)
	for _, rater := range []string{"a", "b"} {
		if _, err := r.s.PutScore(ctx, account, all[3].ID, agents.Score{Name: "solved", Source: "api", Rater: rater, Value: 0.5}); err != nil {
			t.Fatal(err)
		}
	}
	days, err := r.s.DailyStats(ctx, account, "triage", time.Now().AddDate(0, 0, -7))
	if err != nil || len(days) != 2 {
		t.Fatalf("days %+v, %v", days, err)
	}
	old, now := days[0], days[1]
	if old.Day >= now.Day || old.Runs != 1 || old.Failed != 1 || old.Looped != 1 || old.CostMillicents != 1000 || old.P50MS != 3000 ||
		!reflect.DeepEqual(old.Scores, []api.AgentDayScore{{Name: "solved", Runs: 1, Average: 0.5}}) {
		t.Errorf("the older day %+v", old)
	}
	if now.Runs != 3 || now.Succeeded != 3 || now.CostMillicents != 3000 || now.Scores != nil {
		t.Errorf("the newer day %+v", now)
	}
	if days, err := r.s.DailyStats(ctx, account, "triage", time.Now()); err != nil || len(days) != 1 {
		t.Errorf("today %+v, %v", days, err)
	}
	if _, err := r.s.DailyStats(ctx, other, "triage", time.Now()); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("another account: %v", err)
	}
}

// Amendment 10: the model's grades beside people's, for the rubric in use.
func TestGradeCheck(t *testing.T) {
	r := newRollout(t)
	ctx := context.Background()
	if status, err := r.s.Scoring(ctx, account, "triage"); err != nil || status.Check.Agreement != nil {
		t.Fatalf("without scoring %+v, %v", status, err)
	}
	scoring := func(version int, rubric string, budget int64) {
		t.Helper()
		raw, err := json.Marshal(api.AgentScoring{Model: "m", Sample: 10, MonthlyBudgetMillicents: budget, Criteria: []api.AgentScoringCriterion{{Name: "solved", Rubric: rubric}}})
		if err != nil {
			t.Fatal(err)
		}
		r.exec(`UPDATE agent_versions SET scoring=$2 WHERE version=$1`, version, raw)
	}
	scoring(1, "was it?", 5)
	all, err := r.s.Runs(ctx, account, agents.RunFilter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	for i, pair := range [][2]float64{{0.9, 0.2}, {0.5, 0.7}, {0.4, 0.4}, {0.3, -1}} {
		id := all[i].ID
		r.exec(`INSERT INTO agent_run_gradings (run_id, account_id, agent_id, rubric_version, state, finished_at) SELECT id, account_id, agent_id, 1, 'done', now() FROM agent_runs WHERE id=$1`, id)
		for source, value := range map[string]float64{"auto": pair[0], "user": pair[1]} {
			if value < 0 {
				continue
			}
			if _, err := r.s.PutScore(ctx, account, id, agents.Score{Name: "solved", Source: source, Value: value}); err != nil {
				t.Fatal(err)
			}
		}
	}
	// A score of another name says nothing about the model.
	if _, err := r.s.PutScore(ctx, account, all[3].ID, agents.Score{Name: "feedback", Source: "user", Value: 1}); err != nil {
		t.Fatal(err)
	}
	status, err := r.s.Scoring(ctx, account, "triage")
	if err != nil || len(status.Check.Agreement) != 1 {
		t.Fatalf("status %+v, %v", status, err)
	}
	got := status.Check.Agreement[0]
	if got.Name != "solved" || got.Runs != 3 || got.Near != 2 || got.Difference < 0.299 || got.Difference > 0.301 || got.ModelAverage < 0.599 || got.ModelAverage > 0.601 ||
		len(got.Furthest) != 3 || got.Furthest[0] != (api.AgentGradePair{ID: all[0].ID, Model: 0.9, People: 0.2}) || got.Furthest[2].ID != all[2].ID {
		t.Errorf("agreement %+v", got)
	}
	if !reflect.DeepEqual(status.Check.Unchecked, []string{all[3].ID}) {
		t.Errorf("unchecked %v", status.Check.Unchecked)
	}
	// A later version that only changes the budget keeps the comparison.
	r.release("two", nil)
	scoring(2, "was it?", 9)
	if status, err := r.s.Scoring(ctx, account, "triage"); err != nil || status.Version != 2 || len(status.Check.Agreement) != 1 {
		t.Errorf("same rubric %+v, %v", status, err)
	}
	scoring(2, "was it really?", 9)
	if status, err := r.s.Scoring(ctx, account, "triage"); err != nil || len(status.Check.Agreement) != 0 {
		t.Errorf("new rubric %+v, %v", status, err)
	}
}

// adr: 20261223120000 — runs that went badly are suggested once for each set
// of inputs, until a test ran with them.
func TestTestSuggestions(t *testing.T) {
	r := newRollout(t)
	ctx := context.Background()
	suggest := func() api.AgentTestSuggestions {
		t.Helper()
		out, err := r.s.TestSuggestions(ctx, account, "triage", time.Now().Add(-time.Hour), api.AgentTestSuggestionScoreBelow)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	r.runs(4, 1)
	r.exec(`UPDATE agent_runs SET prompt=NULL`)
	if got := suggest(); len(got.Items) != 0 || got.Items == nil || got.NotTestable != 0 {
		t.Fatalf("good runs gave %+v", got)
	}
	all, err := r.s.Runs(ctx, account, agents.RunFilter{Limit: 10})
	if err != nil || len(all) != 8 {
		t.Fatalf("%d runs, %v", len(all), err)
	}
	id := func(i int) string { return all[i].ID }
	inputs := func(i int, raw string) {
		t.Helper()
		r.exec(`UPDATE agent_runs SET inputs=$2::jsonb WHERE id=$1`, id(i), raw)
	}
	failed := `UPDATE agent_runs SET state='failed', exit_code=1, outcome_code=NULL, started_at=now(), finished_at=now()-$2*interval '1 minute' WHERE id=$1`
	for i := range 2 { // two failures with the same inputs
		r.exec(failed, id(i), i)
		inputs(i, `{"case":"same"}`)
	}
	r.exec(`UPDATE agent_runs SET state='succeeded', started_at=now(), finished_at=now() WHERE id=ANY($1::uuid[])`, []string{id(2), id(3)})
	inputs(2, `{"case":"loop"}`)
	r.exec(`INSERT INTO agent_run_loops (run_id, account_id, tool, repeats, calls) VALUES ($1, $2, 'Bash', 9, 1), ($1, $2, 'Edit', 5, 1)`, id(2), account)
	inputs(3, `{"case":"score"}`)
	for name, value := range map[string]float64{"tone": 0.4, "solved": 0.1, "other": 0.9} {
		if _, err := r.s.PutScore(ctx, account, id(3), agents.Score{Name: name, Source: "api", Value: value}); err != nil {
			t.Fatal(err)
		}
	}
	inputs(4, `{"case":"prompt"}`)
	r.exec(failed, id(4), 1)
	r.exec(`UPDATE agent_runs SET prompt='mine' WHERE id=$1`, id(4))
	inputs(5, `{"case":"dev"}`)
	r.exec(failed, id(5), 1)
	r.exec(`UPDATE agent_runs SET trigger='dev' WHERE id=$1`, id(5))
	inputs(6, `{"case":"platform"}`)
	r.exec(failed, id(6), 1)
	r.exec(`UPDATE agent_runs SET outcome_code='lease_lost', exit_code=NULL WHERE id=$1`, id(6))

	got := suggest()
	if len(got.Items) != 3 || got.NotTestable != 1 {
		t.Fatalf("suggestions %+v", got)
	}
	byRun := map[string]api.AgentTestSuggestion{}
	for _, s := range got.Items {
		byRun[s.RunID] = s
	}
	if s := got.Items[0]; s.RunID != id(0) || s.Runs != 2 || !reflect.DeepEqual(s.Reasons, []string{api.AgentTestSuggestionFailed}) || !strings.Contains(s.Inputs, "same") {
		t.Errorf("two failures %+v", s)
	}
	if s := byRun[id(2)]; s.LoopTool != "Bash" || !reflect.DeepEqual(s.Reasons, []string{api.AgentTestSuggestionLooped}) {
		t.Errorf("a loop %+v", s)
	}
	if s := byRun[id(3)]; s.Score == nil || *s.Score != (api.AgentTestSuggestionScore{Name: "solved", Value: 0.1}) {
		t.Errorf("a low score %+v", s)
	}
	// A run about a pull request without a checkout cannot be a test case.
	r.exec(`UPDATE agent_runs SET github_repository='acme/shop', github_number=7, github_installation_id=1, checkout_repository=NULL, finished_at=now() WHERE id=$1`, id(4))
	r.exec(`UPDATE agent_runs SET prompt=NULL WHERE id=$1`, id(4))
	if got := suggest(); len(got.Items) != 3 || got.NotTestable != 1 {
		t.Errorf("with a run that had no checkout %+v", got)
	}
	// A test that ran with the inputs removes the suggestion.
	inputs(5, `{"case":"same"}`)
	r.exec(`UPDATE agent_runs SET trigger='test' WHERE id=$1`, id(5))
	if got := suggest(); len(got.Items) != 2 {
		t.Errorf("after a test %+v", got)
	}
	if _, err := r.s.TestSuggestions(ctx, other, "triage", time.Now(), 0.5); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("another account: %v", err)
	}
}
