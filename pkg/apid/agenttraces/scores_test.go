package agenttraces_test

// adr: 20261228150000 — amendment 1: outside traces have scores, and a model
// grades them only when the account records their text.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agenttraces"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type scoreFakes struct {
	score    agentstore.Score
	rater    *string
	scoring  agentstore.ExternalScoring
	scoreErr error
}

func (f *scoreFakes) PutExternalScore(_ context.Context, _, _ string, in agentstore.Score) (agentstore.Score, error) {
	f.score = in
	return in, f.scoreErr
}
func (f *scoreFakes) ExternalScores(context.Context, string, string) ([]agentstore.Score, error) {
	return []agentstore.Score{{Name: "solved", Value: 0.5}}, f.scoreErr
}
func (f *scoreFakes) DeleteExternalScore(_ context.Context, _, _, _ string, rater *string) error {
	f.rater = rater
	return f.scoreErr
}
func (f *scoreFakes) ExternalScorings(context.Context, string) ([]agentstore.ExternalScoring, int, error) {
	return []agentstore.ExternalScoring{f.scoring}, 7, nil
}
func (f *scoreFakes) PutExternalScoring(_ context.Context, _ string, in agentstore.ExternalScoring) error {
	f.scoring = in
	return f.scoreErr
}
func (f *scoreFakes) DeleteExternalScoring(context.Context, string, string) error { return f.scoreErr }
func (f *scoreFakes) GradingIntegration(_ context.Context, _, nameOrID string) (string, error) {
	if nameOrID != "openai" {
		return "", agentstore.ErrNotFound
	}
	return "int-1", nil
}

func TestScores(t *testing.T) {
	limit := &agentstore.LimitError{Limit: "AgentRunScoresMax", Max: api.AgentRunScoresMax, Observed: api.AgentRunScoresMax}
	for name, tc := range map[string]struct {
		serve  route
		trace  string
		body   string
		off    bool
		err    error
		status int
	}{
		"set":             {(*agenttraces.Handler).PutScore, traceID, `{"value":0.4,"comment":"mail a@b.example"}`, false, nil, 200},
		"no value":        {(*agenttraces.Handler).PutScore, traceID, `{}`, false, nil, 400},
		"over one":        {(*agenttraces.Handler).PutScore, traceID, `{"value":2}`, false, nil, 400},
		"bad trace":       {(*agenttraces.Handler).PutScore, "x", `{"value":1}`, false, nil, 400},
		"no such trace":   {(*agenttraces.Handler).PutScore, traceID, `{"value":1}`, false, agentstore.ErrNotFound, 404},
		"too many":        {(*agenttraces.Handler).PutScore, traceID, `{"value":1}`, false, limit, 403},
		"scores off":      {(*agenttraces.Handler).PutScore, traceID, `{"value":1}`, true, nil, 404},
		"list":            {(*agenttraces.Handler).ListScores, traceID, "", false, nil, 200},
		"list, off":       {(*agenttraces.Handler).ListScores, traceID, "", true, nil, 404},
		"delete":          {(*agenttraces.Handler).DeleteScore, traceID, "", false, nil, 204},
		"delete, missing": {(*agenttraces.Handler).DeleteScore, traceID, "", false, agentstore.ErrNotFound, 404},
		"delete, off":     {(*agenttraces.Handler).DeleteScore, traceID, "", true, nil, 404},
	} {
		s := &fakeStore{scoreFakes: scoreFakes{scoreErr: tc.err}}
		h := newHandler(s, true)
		h.ScoresEnabled = func(state.Account) bool { return !tc.off }
		r := httptest.NewRequest(http.MethodPut, "/?rater=", strings.NewReader(tc.body))
		r.SetPathValue("trace", tc.trace)
		r.SetPathValue("name", "solved")
		rec := call(h, tc.serve, api.PlanPro, r)
		if rec.Code != tc.status {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
		switch name {
		case "set":
			if s.score.Source != api.AgentRunScoreSourceAPI || s.score.Name != "solved" || strings.Contains(s.score.Comment, "a@b.example") {
				t.Errorf("stored %+v", s.score)
			}
		case "delete":
			if s.rater == nil || *s.rater != "" {
				t.Error("?rater= must delete only the score without a rater")
			}
		}
	}
	if rec := call(newHandler(&fakeStore{}, true), (*agenttraces.Handler).ListScores, api.PlanPro, httptest.NewRequest(http.MethodGet, "/", nil)); rec.Code != 404 {
		t.Errorf("a handler without the switch answered %d", rec.Code)
	}
}

func TestPutScoring(t *testing.T) {
	const good = `{"agent":"Support Bot","integration":"openai","scoring":{"provider":"x","model":"m","monthly_budget_millicents":5,"criteria":[{"name":"solved","rubric":"Was it?"}]}}`
	for name, tc := range map[string]struct {
		body           string
		plan           api.Plan
		recording, off bool
		status         int
		say            string
	}{
		"set":             {good, api.PlanPro, true, false, 200, `"graded_today":7`},
		"nothing stored":  {good, api.PlanPro, false, false, 409, "--record-content on"},
		"grading off":     {good, api.PlanPro, true, true, 422, api.CodeAgentScoringUnavailable},
		"Free":            {good, api.PlanFree, true, false, 403, "AgentScoringRunsPerDay"},
		"no agent":        {strings.Replace(good, "Support Bot", "", 1), api.PlanPro, true, false, 400, "agent"},
		"two lines":       {strings.Replace(good, "Support Bot", `a\nb`, 1), api.PlanPro, true, false, 400, "agent"},
		"no criteria":     {strings.Replace(good, `{"name":"solved","rubric":"Was it?"}`, "", 1), api.PlanPro, true, false, 400, "criteria"},
		"no budget":       {strings.Replace(good, `"monthly_budget_millicents":5,`, "", 1), api.PlanPro, true, false, 400, "budget"},
		"no such gateway": {strings.Replace(good, "openai", "other", 1), api.PlanPro, true, false, 422, api.CodeAgentIntegrationInvalid},
	} {
		s := &fakeStore{account: agentstore.ExternalTraceAccount{RecordContent: tc.recording}}
		h := newHandler(s, true)
		h.ScoringEnabled = func(state.Account) bool { return !tc.off }
		var audited string
		h.Audit = func(_ context.Context, action, _ string, _ map[string]any) { audited = action }
		rec := call(h, (*agenttraces.Handler).PutScoring, tc.plan, httptest.NewRequest(http.MethodPut, "/", strings.NewReader(tc.body)))
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.say) {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
		if saved := s.scoring.Agent != ""; saved != (tc.status == 200) || saved != (audited == "agent_trace.scoring_updated") {
			t.Errorf("%s: stored %+v, audited %q", name, s.scoring, audited)
		}
		if name == "set" && (s.scoring.IntegrationID != "int-1" || s.scoring.Settings.Sample != api.AgentScoringSampleDefault || s.scoring.Settings.Provider != "") {
			t.Errorf("stored %+v", s.scoring)
		}
	}
}

// What was graded can be read, and grading ended, while it is switched off.
func TestScoringReadAndDelete(t *testing.T) {
	s := &fakeStore{scoreFakes: scoreFakes{scoring: agentstore.ExternalScoring{Agent: "bot", Check: api.AgentGradeCheck{Unchecked: []string{traceID}}}}}
	rec := call(newHandler(s, true), (*agenttraces.Handler).GetScoring, api.PlanHobby, httptest.NewRequest(http.MethodGet, "/", nil))
	for _, want := range []string{`"agent":"bot"`, `"traces":[]`, `"unchecked":["` + traceID, `"daily_limit":50`} {
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("no %s in %d %s", want, rec.Code, rec.Body)
		}
	}
	remove := httptest.NewRequest(http.MethodDelete, "/?agent=bot", nil)
	if rec := call(newHandler(s, true), (*agenttraces.Handler).DeleteScoring, api.PlanHobby, remove); rec.Code != 204 {
		t.Errorf("delete answered %d", rec.Code)
	}
	s.scoreErr = agentstore.ErrNotFound
	if rec := call(newHandler(s, true), (*agenttraces.Handler).DeleteScoring, api.PlanHobby, remove); rec.Code != 404 {
		t.Errorf("deleting twice answered %d", rec.Code)
	}
	for _, serve := range []route{(*agenttraces.Handler).GetScoring, (*agenttraces.Handler).PutScoring, (*agenttraces.Handler).DeleteScoring} {
		if rec := call(newHandler(s, false), serve, api.PlanPro, httptest.NewRequest(http.MethodGet, "/", nil)); rec.Code != 404 {
			t.Errorf("with traces off: %d", rec.Code)
		}
	}
}
