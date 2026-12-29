// adr: 20261225110748 — agent_run_failures counts failed runs and
// agent_missed_runs an app's worst schedule; a rule whose agent is gone
// degrades.
package alerts_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

// agentAlertStore answers from fixed values and records the last question.
type agentAlertStore struct {
	MemStore    *state.MemStore
	failures    []state.FailedAgentRun
	loops       []state.LoopingAgentRun
	spend       state.AgentRunSpend
	scores      state.AgentRunScores
	score       string
	schedules   []state.AgentSchedule
	declared    bool
	targetErr   error
	agent       string
	since, upTo time.Time
}

func (s *agentAlertStore) CountAgentRunFailures(_ context.Context, _, _, agent string, since, until time.Time) (int64, error) {
	s.agent, s.since, s.upTo = agent, since, until
	return int64(len(s.failures)), nil
}

func (s *agentAlertStore) ListAgentRunFailures(context.Context, string, string, string, time.Time, time.Time, int) ([]state.FailedAgentRun, error) {
	return s.failures, nil
}

func (s *agentAlertStore) CountAgentRunLoops(_ context.Context, _, _, agent string, _, _ time.Time) (int64, error) {
	s.agent = agent
	return int64(len(s.loops)), nil
}

func (s *agentAlertStore) ListAgentRunLoops(context.Context, string, string, string, time.Time, time.Time, int) ([]state.LoopingAgentRun, error) {
	return s.loops, nil
}

func (s *agentAlertStore) AgentRunSpend(context.Context, string, string, string, time.Time, time.Time, int) (state.AgentRunSpend, error) {
	return s.spend, nil
}

func (s *agentAlertStore) AgentRunScoreAverage(_ context.Context, _, _, agent, score string, _, _ time.Time, _ int) (state.AgentRunScores, error) {
	s.agent, s.score = agent, score
	return s.scores, nil
}

func (s *agentAlertStore) AlertAgentTarget(context.Context, string, string, string) (bool, error) {
	return s.declared, s.targetErr
}

func (s *agentAlertStore) ListAgentSchedules(_ context.Context, filter state.AgentScheduleFilter) ([]state.AgentSchedule, error) {
	s.agent = filter.AgentName
	return s.schedules, nil
}

func hourlyAgent(name string, succeeded time.Time) state.AgentSchedule {
	return state.AgentSchedule{AgentName: name, WorkflowName: "gregale.agent." + name + ".schedule", Schedule: "0 * * * *", Since: at("06:30"),
		Timeout: 5 * time.Minute, Released: true, Plan: api.PlanPro, Status: state.WorkflowScheduleStarted, SucceededRunAt: succeeded, SucceededAt: succeeded}
}

func TestEvaluatorAgentMissedRuns(t *testing.T) {
	broken := func(change func(*state.AgentSchedule)) []state.AgentSchedule {
		s := hourlyAgent("report", at("08:00"))
		change(&s)
		return []state.AgentSchedule{hourlyAgent("fine", at("11:00")), s}
	}
	for _, tc := range []struct {
		name      string
		schedules []state.AgentSchedule
		wantNote  string // empty: no alert
	}{
		{"an app without agents", nil, ""},
		{"working", []state.AgentSchedule{hourlyAgent("fine", at("11:00"))}, ""},
		{"the worst schedule, with its failed run", broken(func(s *state.AgentSchedule) {
			s.EndedUnsuccessful, s.EndedAt, s.FailedRunID, s.FailedRunState, s.FailedCode = true, at("11:02"), "run-1", "failed", "harness_failed"
		}), "Agent report (0 * * * * UTC) missed 3 scheduled times; last success 2026-11-28 08:00 UTC; its last run failed (agent run run-1, harness_failed)"},
		{"no live release", broken(func(s *state.AgentSchedule) { s.Released = false }), "; the app has no live release"},
		{"always skipped", broken(func(s *state.AgentSchedule) { s.Status = state.WorkflowScheduleSkippedOverlap }), "; the run before it was still going"},
		{"never succeeded", broken(func(s *state.AgentSchedule) { s.SucceededAt, s.SucceededRunAt = time.Time{}, time.Time{} }),
			"missed 5 scheduled times; no successful run on record"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mem := state.NewMemStore()
			_, ident := seedFailureRule(t, mem, state.AlertMetricAgentMissedRuns, func(r *state.AlertRule) { r.Comparison, r.Threshold = state.AlertGte, 2 })
			stats, channels := runFailureCountEvaluator(t, statetest.NewMem(&agentAlertStore{MemStore: mem, schedules: tc.schedules}), ident, at("12:00"))
			if fired := stats.Fired == 1 && len(channels.sent) == 1; fired != (tc.wantNote != "") {
				t.Fatalf("stats %+v sent %d, want note %q", stats, len(channels.sent), tc.wantNote)
			}
			if tc.wantNote == "" {
				return
			}
			if notes := channels.sent[0].msg.Notes; len(notes) != 1 || !strings.Contains(notes[0], tc.wantNote) {
				t.Fatalf("notes %q, want one containing %q", notes, tc.wantNote)
			}
		})
	}
}

func TestEvaluatorAgentRunFailures(t *testing.T) {
	mem := state.NewMemStore()
	_, ident := seedFailureRule(t, mem, state.AlertMetricAgentRunFailures, func(r *state.AlertRule) { r.AgentName = "triage" })
	store := &agentAlertStore{MemStore: mem, failures: []state.FailedAgentRun{
		{ID: "run-2", AgentName: "triage", Trigger: "workflow", State: "out_of_memory", OutcomeCode: "out_of_memory", FinishedAt: at("11:58")},
		{ID: "run-1", AgentName: "triage", Trigger: "api", State: "failed", OutcomeCode: "harness_failed", OutcomeMessage: "exit\nstatus 1", FinishedAt: at("11:50")},
	}}
	stats, channels := runFailureCountEvaluator(t, statetest.NewMem(store), ident, at("12:00"))
	if stats.Fired != 1 || len(channels.sent) != 1 || store.agent != "triage" || !store.since.Equal(at("11:45")) || !store.upTo.Equal(at("12:00")) {
		t.Fatalf("stats %+v sent %d, asked for %q from %s to %s", stats, len(channels.sent), store.agent, store.since, store.upTo)
	}
	want := []string{"Agent triage run run-2 ran out of memory 2026-11-28 11:58 UTC (trigger workflow) — out_of_memory",
		"Agent triage run run-1 failed 2026-11-28 11:50 UTC (trigger api) — harness_failed: exit status 1"}
	if notes := channels.sent[0].msg.Notes; len(notes) != 2 || notes[0] != want[0] || notes[1] != want[1] {
		t.Fatalf("notes %q", notes)
	}
}

// adr: 20261222121500 amendment 5 — loops and spend alert, and name the runs.
func TestEvaluatorAgentLoopsAndSpend(t *testing.T) {
	loops := []state.LoopingAgentRun{{RunID: "run-2", AgentName: "triage", Tool: "Edit", Repeats: 6, Calls: 3, At: at("11:58")},
		{RunID: "run-1", AgentName: "triage", Tool: "Bash", Repeats: 20, Calls: 1, Stopped: true, At: at("11:50")}}
	spend := func(millicents int64) state.AgentRunSpend {
		return state.AgentRunSpend{Millicents: millicents, Runs: []state.SpendingAgentRun{{RunID: "run-3", AgentName: "triage", Trigger: "api", Millicents: 150_000}}}
	}
	for _, tc := range []struct {
		name   string
		metric state.AlertMetric
		store  agentAlertStore
		want   []string // empty: no alert
	}{
		{"loops", state.AlertMetricAgentRunLoops, agentAlertStore{loops: loops}, []string{
			"Agent triage run run-2 made the same 3 tool calls, the last one to Edit, 6 times in a row 2026-11-28 11:58 UTC",
			"Agent triage run run-1 made the same call to Bash 20 times in a row 2026-11-28 11:50 UTC and was stopped by its loop_limit"}},
		{"no loops", state.AlertMetricAgentRunLoops, agentAlertStore{}, nil},
		{"spend", state.AlertMetricAgentRunSpend, agentAlertStore{spend: spend(200_001)}, []string{"Agent triage run run-3 spent $1.50 on models (trigger api)"}},
		{"spend at the threshold", state.AlertMetricAgentRunSpend, agentAlertStore{spend: spend(200_000)}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := tc.store
			store.MemStore = state.NewMemStore()
			_, ident := seedFailureRule(t, store.MemStore, tc.metric, func(r *state.AlertRule) {
				r.AgentName = "triage"
				if tc.metric == state.AlertMetricAgentRunSpend {
					r.Threshold = 2
				}
			})
			stats, channels := runFailureCountEvaluator(t, statetest.NewMem(&store), ident, at("12:00"))
			if stats.Fired != min(len(tc.want), 1) || len(channels.sent) != stats.Fired {
				t.Fatalf("stats %+v sent %d", stats, len(channels.sent))
			}
			if len(tc.want) > 0 && !slices.Equal(channels.sent[0].msg.Notes, tc.want) {
				t.Fatalf("notes %q", channels.sent[0].msg.Notes)
			}
		})
	}
}

// adr: 20261222121500 amendment 8 — a low average alerts, once enough runs have
// a score.
func TestEvaluatorAgentScoreAverage(t *testing.T) {
	for _, tc := range []struct {
		name    string
		runs    int
		average float64
		want    int
	}{
		{"low", 5, 0.69, 1},
		{"at the threshold", 5, 0.7, 0},
		{"too few runs", 4, 0.1, 0},
		{"no runs", 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := agentAlertStore{MemStore: state.NewMemStore(), scores: state.AgentRunScores{Runs: tc.runs, Average: tc.average,
				Lowest: []state.ScoredAgentRun{{RunID: "run-1", AgentName: "triage", Value: 0.25}}}}
			_, ident := seedFailureRule(t, store.MemStore, state.AlertMetricAgentRunScore, func(r *state.AlertRule) {
				r.AgentName, r.AgentScoreName, r.Comparison, r.Threshold = "triage", "accuracy", state.AlertLt, 0.7
			})
			stats, channels := runFailureCountEvaluator(t, statetest.NewMem(&store), ident, at("12:00"))
			if stats.Fired != tc.want || len(channels.sent) != tc.want || store.agent != "triage" || store.score != "accuracy" {
				t.Fatalf("stats %+v sent %d, asked for %q %q", stats, len(channels.sent), store.agent, store.score)
			}
			if tc.want > 0 && !slices.Equal(channels.sent[0].msg.Notes, []string{"Agent triage run run-1 scored 0.25"}) {
				t.Fatalf("notes %q", channels.sent[0].msg.Notes)
			}
		})
	}
}

func TestEvaluatorAgentRuleDegrades(t *testing.T) {
	for _, tc := range []struct {
		name   string
		metric state.AlertMetric
		agent  string
		store  func(*state.MemStore) state.Store
		want   bool
	}{
		{"a store without hosted agents", state.AlertMetricAgentRunFailures, "", func(m *state.MemStore) state.Store { return m }, true},
		{"the agent is gone", state.AlertMetricAgentRunFailures, "triage", func(m *state.MemStore) state.Store {
			return statetest.NewMem(&agentAlertStore{MemStore: m, targetErr: state.ErrNotFound})
		}, true},
		{"the app no longer declares the agent", state.AlertMetricAgentMissedRuns, "triage", func(m *state.MemStore) state.Store {
			return statetest.NewMem(&agentAlertStore{MemStore: m})
		}, true},
		{"an agent no app declares can fail", state.AlertMetricAgentRunFailures, "triage", func(m *state.MemStore) state.Store {
			return statetest.NewMem(&agentAlertStore{MemStore: m})
		}, false},
		{"a read error keeps the rule", state.AlertMetricAgentMissedRuns, "triage", func(m *state.MemStore) state.Store {
			return statetest.NewMem(&agentAlertStore{MemStore: m, targetErr: context.DeadlineExceeded})
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mem := state.NewMemStore()
			rule, ident := seedFailureRule(t, mem, tc.metric, func(r *state.AlertRule) { r.AgentName = tc.agent })
			runFailureCountEvaluator(t, tc.store(mem), ident, at("12:00"))
			if got, err := mem.AlertRuleByID(context.Background(), rule.ID); err != nil || (got.State == state.AlertStateDegraded) != tc.want {
				t.Fatalf("state %q %v, want degraded %v", got.State, err, tc.want)
			}
		})
	}
}
