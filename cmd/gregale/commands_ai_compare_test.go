package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	compareRoute = "11111111-1111-4111-8111-111111111111"
	compareRun   = "22222222-2222-4222-8222-222222222222"
	compareApp   = "33333333-3333-4333-8333-333333333333"
)

// compareServer is the control plane as `ai routes compare` sees it: an
// unquoted request is an estimate, a quoted one queues a run that finishes
// on its second read.
type compareServer struct {
	t        *testing.T
	requests []api.AIComparisonRequest
	canary   api.PutOutboundAIRouteCanaryRequest
	verdict  string
	reads    int
}

func (c *compareServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	plan := api.AIComparison{State: "ready", Target: 2,
		Baseline:  api.AIComparisonTarget{IntegrationID: "a", Provider: "openai", Model: "gpt-4o", Estimate: 1000},
		Candidate: api.AIComparisonTarget{IntegrationID: "b", Provider: "openai", Model: "gpt-4o-mini", Estimate: 200},
		Judge:     api.AIComparisonTarget{IntegrationID: "j", Provider: "openai", Model: "gpt-4o", Estimate: 300}}
	switch path := r.Method + " " + r.URL.Path; path {
	case "GET /v1/apps/shop":
		main.WriteJSONTest(w, api.AppResponse{ID: compareApp, Slug: "shop"})
	case "POST /v1/outbound/ai-routes/" + compareRoute + "/comparisons":
		var req api.AIComparisonRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			c.t.Error(err)
		}
		c.requests = append(c.requests, req)
		switch {
		case req.AppID != "" && len(req.CaptureIDs) == 0:
			plan.Eligible, plan.Previews, plan.Excluded = []string{"cap-1"}, map[string]string{"cap-1": "Where is my order?"}, map[string]int{"truncated": 2}
		case req.Quote == "":
			plan.Quote = "q1"
		case req.Quote != "q1":
			main.WriteJSONTestStatus(w, http.StatusConflict, api.Problem{Status: http.StatusConflict, Code: api.CodeConflict, Detail: "The comparison changed. Review a new estimate."})
			return
		default:
			plan.ID, plan.State = compareRun, "pending"
			main.WriteJSONTestStatus(w, http.StatusAccepted, plan)
			return
		}
		main.WriteJSONTest(w, plan)
	case "GET /v1/outbound/ai-routes/" + compareRoute + "/comparisons/" + compareRun:
		plan.ID, plan.State = compareRun, "running"
		if c.reads++; c.reads > 1 {
			plan.State, plan.Verdict, plan.Scored, plan.Spent = "done", c.verdict, 2, 1400
			plan.Pairs = []api.AIComparisonPair{{ID: "fixture-1", Verdict: "tie"}, {ID: "fixture-2", Verdict: "loss"}}
			if c.verdict != "pass" {
				plan.Losses = 1
			}
		}
		main.WriteJSONTest(w, plan)
	case "PUT /v1/outbound/ai-routes/" + compareRoute + "/canary":
		if err := json.NewDecoder(r.Body).Decode(&c.canary); err != nil {
			c.t.Error(err)
		}
		main.WriteJSONTest(w, api.OutboundAIRouteCanary{Target: c.canary.Target, Percent: c.canary.Percent})
	default:
		c.t.Errorf("unexpected request %s", path)
		http.NotFound(w, r)
	}
}

// ADR 20261217151500: `gregale ai routes compare` shows an estimate with a
// quote, runs only an approved quote, waits for the verdict and exits 1 when
// the candidate did not pass. `ai routes canary --comparison` starts from it.
func TestAIRoutesCompareCLI(t *testing.T) {
	main.ResetJSONOut(t)
	old := *main.AIComparePollInterval
	*main.AIComparePollInterval = time.Millisecond
	defer func() { *main.AIComparePollInterval = old }()
	fixture := filepath.Join(t.TempDir(), "case.txt")
	if err := os.WriteFile(fixture, []byte("Summarize the refund policy."), 0o600); err != nil {
		t.Fatal(err)
	}
	base := []string{"routes", "compare", compareRoute, "--position", "2", "--judge", "j:gpt-4o", "--budget", "0.5"}
	fixtures := append(append([]string{}, base...), "--fixture", "Say hi.", "--fixture-file", fixture)
	tests := []struct {
		name     string
		args     []string
		verdict  string
		code     int
		requests int
		want     []string
		check    func(*testing.T, *compareServer)
	}{
		{name: "estimate only", args: append(append([]string{}, fixtures...), "--max-loss-rate", "20", "--require-json", "--expect", `status="ok"`), requests: 1,
			want: []string{"not started", "total estimate USD 0.015", "--approve q1"},
			check: func(t *testing.T, s *compareServer) {
				r := s.requests[0]
				if r.Budget != 50_000 || r.Target != 2 || r.JudgeIntegrationID != "j" || r.JudgeModel != "gpt-4o" || r.MaxLossRate != 20 || !r.RequireJSON ||
					len(r.Fixtures) != 2 || r.Fixtures[1] != "Summarize the refund policy." || string(r.Expected["status"]) != `"ok"` || r.Quote != "" {
					t.Errorf("request = %+v", r)
				}
			}},
		{name: "approved quote passes", args: append(append([]string{}, fixtures...), "--approve", "q1"), verdict: "pass", requests: 1,
			want: []string{"Comparison " + compareRun + ": done, verdict pass", "2 scored, 0 lost", "fixture-2  loss",
				"gregale ai routes canary " + compareRoute + " --position 2 --comparison " + compareRun}},
		{name: "yes estimates then runs, failed verdict exits 1", args: append(append([]string{}, fixtures...), "--yes"), verdict: "fail", code: 1, requests: 2,
			want: []string{"verdict fail", "2 scored, 1 lost"},
			check: func(t *testing.T, s *compareServer) {
				if s.requests[0].Quote != "" || s.requests[1].Quote != "q1" {
					t.Errorf("quotes = %q then %q", s.requests[0].Quote, s.requests[1].Quote)
				}
			}},
		{name: "no-wait prints the queued run", args: append(append([]string{}, fixtures...), "--approve", "q1", "--no-wait"), requests: 1,
			want: []string{"Comparison " + compareRun + ": pending", "compare " + compareRoute + " show " + compareRun}},
		{name: "stale quote is refused", args: append(append([]string{}, fixtures...), "--approve", "old"), code: 5, requests: 1},
		{name: "app without captures lists eligible ones", args: append(append([]string{}, base...), "--app", "shop"), requests: 1,
			want: []string{"Eligible captures: 1", "cap-1  Where is my order?", "excluded: 2 truncated", "--capture <id>"},
			check: func(t *testing.T, s *compareServer) {
				if s.requests[0].AppID != compareApp {
					t.Errorf("app_id = %q", s.requests[0].AppID)
				}
			}},
		{name: "yes with nothing to run exits 1", args: append(append([]string{}, base...), "--app", "shop", "--yes"), code: 1, requests: 1},
		{name: "show reads a run", args: []string{"routes", "compare", compareRoute, "show", compareRun}, want: []string{": running"}},
		{name: "fixtures and app together are refused", args: append(append([]string{}, fixtures...), "--app", "shop"), code: 1},
		{name: "budget is required", args: []string{"routes", "compare", compareRoute, "--position", "2", "--judge", "j:gpt-4o", "--fixture", "x"}, code: 1},
		{name: "judge needs a model", args: []string{"routes", "compare", compareRoute, "--position", "2", "--judge", "j", "--budget", "1", "--fixture", "x"}, code: 1},
		{name: "expect needs JSON", args: append(append([]string{}, fixtures...), "--expect", "status=ok"), code: 1},
		{name: "approve and yes together are refused", args: append(append([]string{}, fixtures...), "--approve", "q1", "--yes"), code: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := &compareServer{t: t, verdict: tc.verdict}
			srv := httptest.NewServer(server)
			defer srv.Close()
			t.Setenv("FAAS_API", srv.URL)
			t.Setenv("FAAS_TOKEN", "fp_test_x")
			var stdout bytes.Buffer
			oldOut := *main.OsStdout
			*main.OsStdout = &stdout
			defer func() { *main.OsStdout = oldOut }()
			code := main.CmdAI(tc.args)
			if code != tc.code {
				t.Fatalf("exit = %d, want %d; output:\n%s", code, tc.code, stdout.String())
			}
			if len(server.requests) != tc.requests {
				t.Fatalf("comparison requests = %d, want %d", len(server.requests), tc.requests)
			}
			for _, want := range tc.want {
				if !strings.Contains(stdout.String(), want) {
					t.Errorf("output lacks %q:\n%s", want, stdout.String())
				}
			}
			if tc.check != nil {
				tc.check(t, server)
			}
		})
	}
}

func TestAIRoutesCanaryFromComparisonCLI(t *testing.T) {
	main.ResetJSONOut(t)
	tests := []struct {
		name string
		args []string
		want api.PutOutboundAIRouteCanaryRequest
	}{
		{name: "comparison defaults to five percent", args: []string{"--position", "2", "--comparison", compareRun},
			want: api.PutOutboundAIRouteCanaryRequest{Target: 2, Percent: 5, ComparisonID: compareRun}},
		{name: "cost and flagged guards", args: []string{"--position", "3", "--percent", "10", "--max-cost-increase", "25", "--max-flagged-increase", "0"},
			want: api.PutOutboundAIRouteCanaryRequest{Target: 3, Percent: 10, MaxCostIncreasePercent: new(25), MaxFlaggedRateIncrease: new(0)}},
		{name: "plain canary sends neither guard", args: []string{"--position", "2", "--percent", "10"},
			want: api.PutOutboundAIRouteCanaryRequest{Target: 2, Percent: 10}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := &compareServer{t: t}
			srv := httptest.NewServer(server)
			defer srv.Close()
			t.Setenv("FAAS_API", srv.URL)
			t.Setenv("FAAS_TOKEN", "fp_test_x")
			var stdout bytes.Buffer
			oldOut := *main.OsStdout
			*main.OsStdout = &stdout
			defer func() { *main.OsStdout = oldOut }()
			if code := main.CmdAI(append([]string{"routes", "canary", compareRoute}, tc.args...)); code != 0 {
				t.Fatalf("exit = %d; output:\n%s", code, stdout.String())
			}
			got := server.canary
			same := func(a, b *int) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }
			if got.Target != tc.want.Target || got.Percent != tc.want.Percent || got.ComparisonID != tc.want.ComparisonID ||
				!same(got.MaxCostIncreasePercent, tc.want.MaxCostIncreasePercent) || !same(got.MaxFlaggedRateIncrease, tc.want.MaxFlaggedRateIncrease) {
				t.Errorf("canary request = %+v, want %+v", got, tc.want)
			}
		})
	}
}
