package alerts_test

// adr: 20261228150000 — amendment 1: rules about agents that run elsewhere.

import (
	"context"
	"testing"

	"github.com/onebox-faas/faas/pkg/agenttrace/estimate"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

type outsideStore struct {
	MemStore *state.MemStore
	seen     state.AgentTraceObservation
	shared   bool
	err      error
	asked    state.AgentTraceWindow
}

func (s *outsideStore) AgentTraceAlertAllowed(context.Context, string) (bool, error) {
	return !s.shared, nil
}

func (s *outsideStore) ObserveAgentTraces(_ context.Context, _ state.AlertMetric, w state.AgentTraceWindow) (state.AgentTraceObservation, error) {
	s.asked = w
	return s.seen, s.err
}

func TestEvaluatorOutsideAgents(t *testing.T) {
	dollar := 100_000 * float64(estimate.MicrosPerMillicent)
	trace := state.ObservedAgentTrace{TraceID: "t1", AgentName: "Support Bot", At: at("11:30"), Errors: 2, Tool: "search", Repeats: 6, Calls: 1, CostMicros: int64(dollar), Value: 0.25}
	for name, tc := range map[string]struct {
		metric    state.AlertMetric
		threshold float64
		value     float64
		traces    int
		shared    bool
		err       error
		want      int
		note      string
	}{
		"failures":              {state.AlertMetricAgentTraceFailures, 0, 1, 1, false, nil, 1, "Agent Support Bot trace t1 failed " + at("11:30").Format("2006-01-02 15:04 UTC") + " with 2 failed step(s)"},
		"no failures":           {state.AlertMetricAgentTraceFailures, 0, 0, 0, false, nil, 0, ""},
		"loops":                 {state.AlertMetricAgentTraceLoops, 0, 1, 1, false, nil, 1, "Agent Support Bot trace t1 made the same call to search 6 times in a row"},
		"cost":                  {state.AlertMetricAgentTraceCost, 2, 2.5 * dollar, 0, false, nil, 1, "Agent Support Bot trace t1 cost about $1.00 at list price"},
		"less cost":             {state.AlertMetricAgentTraceCost, 2, 1.5 * dollar, 0, false, nil, 0, ""},
		"low score":             {state.AlertMetricAgentTraceScore, 0.7, 0.4, api.AgentRunScoreAlertRunsMin, false, nil, 1, "Agent Support Bot trace t1 scored 0.25"},
		"too few scores":        {state.AlertMetricAgentTraceScore, 0.7, 0.4, api.AgentRunScoreAlertRunsMin - 1, false, nil, 0, ""},
		"app moved into an org": {state.AlertMetricAgentTraceFailures, 0, 1, 1, true, nil, 0, ""},
		"read error":            {state.AlertMetricAgentTraceFailures, 0, 1, 1, false, context.DeadlineExceeded, 0, ""},
	} {
		t.Run(name, func(t *testing.T) {
			store := outsideStore{MemStore: state.NewMemStore(), shared: tc.shared, err: tc.err,
				seen: state.AgentTraceObservation{Value: tc.value, Traces: tc.traces, Named: []state.ObservedAgentTrace{trace}}}
			_, ident := seedFailureRule(t, store.MemStore, tc.metric, func(r *state.AlertRule) {
				r.AgentName, r.Comparison, r.Threshold = "Support Bot", state.AlertGt, tc.threshold
				if tc.metric == state.AlertMetricAgentTraceScore {
					r.Comparison, r.AgentScoreName = state.AlertLt, "solved"
				}
			})
			stats, channels := runFailureCountEvaluator(t, statetest.NewMem(&store), ident, at("12:00"))
			if stats.Fired != tc.want || len(channels.sent) != tc.want {
				t.Fatalf("stats %+v, sent %d", stats, len(channels.sent))
			}
			if tc.want > 0 && (len(channels.sent[0].msg.Notes) != 1 || channels.sent[0].msg.Notes[0] != tc.note) {
				t.Errorf("notes %q, want %q", channels.sent[0].msg.Notes, tc.note)
			}
			if !tc.shared && (store.asked.AgentName != "Support Bot" || store.asked.Since.IsZero() || (store.asked.ScoreName == "solved") != (tc.metric == state.AlertMetricAgentTraceScore)) {
				t.Errorf("asked for %+v", store.asked)
			}
		})
	}
}
