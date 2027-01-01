//go:build !no_pg

// adr: 20261228150000
package state_test

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Each metric reads the account's own traces by when the failure, the loop, the
// last step or the score arrived, not by when the trace began.
func TestPgObserveAgentTraces(t *testing.T) {
	f := newAgentTriggerFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	recent, old := now.Add(-5*time.Minute), now.Add(-3*time.Hour)
	trace := func(account, agent, service string, cost int64, at time.Time) string {
		id := uuid.NewString()
		f.exec(t, `insert into agent_traces (account_id, trace_id, agent, service, failed, errors, started_at, ended_at, cost_micros, updated_at, failed_at, loop_tool, loop_repeats, loop_calls, loop_at)
			values ($1, $2, $3, $4, true, 2, $5, $5, $6, $7, $7, 'search', 9, 12, $7)`, account, id, agent, service, now.Add(-24*time.Hour), cost, at)
		f.exec(t, `insert into agent_trace_scores (account_id, trace_id, name, source, value, updated_at) values ($1, $2, 'correct', 'api', $3, $4), ($1, $2, 'polite', 'api', 1, $4)`,
			account, id, float64(cost)/1000, at)
		return strings.ReplaceAll(id, "-", "")
	}
	other, err := f.store.CreateAccount(t.Context(), uuid.NewString()+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	support := trace(f.app.AccountID, "support", "web", 400, recent)
	// Without an agent's name a trace goes by its service's.
	billing := trace(f.app.AccountID, "", "billing", 200, recent)
	trace(f.app.AccountID, "support", "web", 900, old)
	trace(other.ID, "support", "web", 900, recent)

	for _, tc := range []struct {
		name         string
		metric       state.AlertMetric
		agent, score string
		value        float64
		traces       int
		first        string
	}{
		{"failures", state.AlertMetricAgentTraceFailures, "", "", 2, 2, ""},
		{"failures of a service", state.AlertMetricAgentTraceFailures, "billing", "", 1, 1, billing},
		{"failures of nobody", state.AlertMetricAgentTraceFailures, "web", "", 0, 0, ""},
		{"loops", state.AlertMetricAgentTraceLoops, "support", "", 1, 1, support},
		{"cost, the dearest first", state.AlertMetricAgentTraceCost, "", "", 600, 0, support},
		{"scores, the lowest first", state.AlertMetricAgentTraceScore, "", "correct", 0.3, 2, billing},
		{"every score of a trace", state.AlertMetricAgentTraceScore, "support", "", 0.7, 1, support},
	} {
		got, err := f.store.ObserveAgentTraces(t.Context(), tc.metric, state.AgentTraceWindow{AccountID: f.app.AccountID, AppID: f.app.ID,
			AgentName: tc.agent, ScoreName: tc.score, Since: now.Add(-time.Hour), Until: now, Limit: 10})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if math.Abs(got.Value-tc.value) > 1e-9 || got.Traces != tc.traces || (tc.first != "" && (len(got.Named) == 0 || got.Named[0].TraceID != tc.first)) {
			t.Errorf("%s: %+v", tc.name, got)
		}
		if tc.metric == state.AlertMetricAgentTraceLoops && (got.Named[0].Tool != "search" || got.Named[0].Repeats != 9 || got.Named[0].Calls != 12) {
			t.Errorf("%s: %+v", tc.name, got.Named[0])
		}
	}
	// Limit bounds the traces named, not the value.
	got, err := f.store.ObserveAgentTraces(t.Context(), state.AlertMetricAgentTraceFailures, state.AgentTraceWindow{AccountID: f.app.AccountID, Since: now.Add(-time.Hour), Until: now, Limit: 1})
	if err != nil || got.Value != 2 || len(got.Named) != 1 {
		t.Errorf("limited: %+v %v", got, err)
	}
	if _, err := f.store.ObserveAgentTraces(t.Context(), state.AlertMetricAgentRunFailures, state.AgentTraceWindow{AccountID: f.app.AccountID}); err == nil {
		t.Error("a hosted run's metric was read from traces")
	}
}

// Only an app of the account's own organization may watch the account's traces.
func TestPgAgentTraceAlertAllowed(t *testing.T) {
	f := newAgentTriggerFixture(t)
	if ok, err := f.store.AgentTraceAlertAllowed(t.Context(), f.app.ID); err != nil || !ok {
		t.Fatalf("own app: %v %v", ok, err)
	}
	org := f.id(t, `insert into orgs (slug, name) values ($1, 'Team') returning id`, "team-"+uuid.NewString()[:8])
	f.exec(t, `update apps set org_id = $2 where id = $1`, f.app.ID, org)
	if ok, err := f.store.AgentTraceAlertAllowed(t.Context(), f.app.ID); err != nil || ok {
		t.Fatalf("shared app: %v %v", ok, err)
	}
}
