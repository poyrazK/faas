// adr: 20261224162000
package agentfanout_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentfanout"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestNormalize(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   api.AgentFanout
		plan api.Plan
		want string // empty: valid
	}{
		{"count", api.AgentFanout{Count: 3}, api.PlanPro, ""},
		{"variants", api.AgentFanout{Variants: []string{"codex", "claude-code"}}, api.PlanHobby, ""},
		{"one turns it off, on any plan", api.AgentFanout{Count: 1}, api.PlanFree, ""},
		{"judge", api.AgentFanout{Count: 2, Pick: "judge", Judge: &api.AgentFanoutJudge{Preset: "codex", Instructions: "small"}}, api.PlanPro, ""},
		{"escalate", api.AgentFanout{Variants: []string{"codex", "claude-code"}, Pick: "escalate"}, api.PlanPro, ""},
		{"escalate without feedback", api.AgentFanout{Count: 2, Pick: "escalate", Retry: "fresh"}, api.PlanPro, ""},
		{"unknown retry", api.AgentFanout{Count: 2, Pick: "escalate", Retry: "again"}, api.PlanPro, "fanout.retry must be one of"},
		{"retry of tries side by side", api.AgentFanout{Count: 2, Retry: "feedback"}, api.PlanPro, "needs pick: escalate"},
		{"judge of an escalation", api.AgentFanout{Count: 2, Pick: "escalate", Judge: &api.AgentFanoutJudge{}}, api.PlanPro, "needs pick"},
		{"empty", api.AgentFanout{}, api.PlanPro, "set count"},
		{"negative", api.AgentFanout{Count: -1}, api.PlanPro, "set count"},
		{"one with a test", api.AgentFanout{Count: 1, Test: "true"}, api.PlanPro, "not a fan-out"},
		{"one variant", api.AgentFanout{Variants: []string{"codex"}}, api.PlanPro, "not a fan-out"},
		{"extend outside a run", api.AgentFanout{Count: 2, Extend: true}, api.PlanPro, "fanout.extend"},
		{"fewer than variants", api.AgentFanout{Count: 1, Variants: []string{"codex", "claude-code"}}, api.PlanPro, "less than"},
		{"pick only", api.AgentFanout{Count: 2, Pick: "only"}, api.PlanPro, "fanout.pick"},
		{"judge without pick", api.AgentFanout{Count: 2, Judge: &api.AgentFanoutJudge{}}, api.PlanPro, "needs pick"},
		{"unknown variant", api.AgentFanout{Variants: []string{"codex", "aider"}}, api.PlanPro, "fanout.variants[1]"},
		{"variant twice", api.AgentFanout{Variants: []string{"codex", "codex"}}, api.PlanPro, "listed twice"},
		{"budget", api.AgentFanout{Count: 2, AIBudgetMillicents: -1}, api.PlanPro, "budget"},
		{"blank test", api.AgentFanout{Count: 2, Test: " "}, api.PlanPro, "blank"},
		{"long test", api.AgentFanout{Count: 2, Test: strings.Repeat("x", api.AgentFanoutTestMaxBytes+1)}, api.PlanPro, "fanout.test"},
		{"check of nothing", api.AgentFanout{Count: 2, Checks: []api.AgentTestExpect{{Pointer: "/a"}}}, api.PlanPro, "exactly one"},
		{"bad pointer", api.AgentFanout{Count: 2, Checks: []api.AgentTestExpect{{Pointer: "a", Contains: "x"}}}, api.PlanPro, "pointer"},
	} {
		got, err := agentfanout.Normalize(tc.in, api.AgentFanoutRunsMax[tc.plan.PlanIndex()])
		if tc.want == "" && (err != nil || got.Count == 0 || got.Count > 1 && got.Pick == "") || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: %+v %v", tc.name, got, err)
		}
	}
	for plan, limit := range map[api.Plan]int{api.PlanFree: 0, api.PlanHobby: 2, api.PlanPro: 3, api.PlanScale: 8} {
		var over *agentfanout.LimitError
		if _, err := agentfanout.Normalize(api.AgentFanout{Count: max(limit, 1) + 1}, api.AgentFanoutRunsMax[plan.PlanIndex()]); !errors.As(err, &over) || over.Max != limit {
			t.Errorf("%s: %v", plan, err)
		}
	}
}

// What a run's fan-out names wins; the rest stays the agent's own.
func TestExtend(t *testing.T) {
	own := &api.AgentFanout{Count: 3, Variants: []string{"codex", "claude-code", "opencode"}, Checks: []api.AgentTestExpect{{Pointer: "/ok"}},
		Test: "npm test", Pick: "judge", AIBudgetMillicents: 7, Judge: &api.AgentFanoutJudge{Preset: "codex", Instructions: "strict"}}
	two := *own
	two.Count, two.Variants = 2, own.Variants[:2]
	small := *own
	small.Judge = &api.AgentFanoutJudge{Preset: "codex", Instructions: "small"}
	flags := api.AgentFanout{Count: 2, Variants: []string{"opencode"}, Test: "make test", Pick: "first", AIBudgetMillicents: 9}
	kept := flags
	kept.Checks = own.Checks
	for name, tc := range map[string]struct {
		f    api.AgentFanout
		own  *api.AgentFanout
		want api.AgentFanout
	}{
		"count alone":          {api.AgentFanout{Extend: true, Count: 2}, own, two},
		"nothing":              {api.AgentFanout{Extend: true}, own, *own},
		"judge instructions":   {api.AgentFanout{Extend: true, Judge: &api.AgentFanoutJudge{Instructions: "small"}}, own, small},
		"what the run names":   {flags, own, kept},
		"one stays alone":      {api.AgentFanout{Extend: true, Count: 1}, own, api.AgentFanout{Count: 1}},
		"no fan-out to extend": {api.AgentFanout{Extend: true, Count: 5}, nil, api.AgentFanout{Count: 5}},
	} {
		if got := agentfanout.Extend(tc.f, tc.own); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
}

func TestFits(t *testing.T) {
	both := api.AgentFanout{Count: 2, Variants: []string{"codex", "claude-code"}}
	for name, tc := range map[string]struct {
		f            api.AgentFanout
		preset       string
		integrations map[string]string
		ok           bool
	}{
		"both models":             {both, "codex", map[string]string{"openai": "a", "anthropic": "b"}, true},
		"a model is missing":      {both, "codex", map[string]string{"openai": "a"}, false},
		"image, count alone":      {api.AgentFanout{Count: 2, Pick: "cheapest"}, "", nil, true},
		"image with variants":     {both, "", map[string]string{"openai": "a", "anthropic": "b"}, false},
		"image with a judge":      {api.AgentFanout{Count: 2, Pick: "judge"}, "", nil, false},
		"a judge without a model": {api.AgentFanout{Count: 2, Pick: "judge"}, "codex", nil, false},
		"the agent's judge":       {api.AgentFanout{Count: 2, Pick: "judge"}, "codex", map[string]string{"openai": "a"}, true},
		"the judge's model":       {api.AgentFanout{Count: 2, Pick: "judge", Judge: &api.AgentFanoutJudge{Preset: "claude-code"}}, "codex", map[string]string{"openai": "a"}, false},
	} {
		if err := agentfanout.Fits(tc.f, tc.preset, tc.integrations); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
	for i, want := range []string{"codex", "claude-code", "codex"} {
		if got := agentfanout.Variant(both, i); got != want {
			t.Errorf("candidate %d runs %q", i, got)
		}
	}
}

// done is a candidate that succeeded, spent and took so much.
func done(ordinal int, spent int64, took time.Duration) agentfanout.Candidate {
	return agentfanout.Candidate{Run: agentfanout.Run{ID: string(rune('a' + ordinal - 1)), Finished: true, Succeeded: true, Result: json.RawMessage(`{"ok":true}`)},
		Ordinal: ordinal, SpentMillicents: spent, Took: took, FinishedAt: time.Unix(int64(100-ordinal), 0)}
}

func with(c agentfanout.Candidate, change func(*agentfanout.Candidate)) agentfanout.Candidate {
	change(&c)
	return c
}

func TestNext(t *testing.T) {
	running := agentfanout.Candidate{Run: agentfanout.Run{ID: "z"}, Ordinal: 3}
	failed := with(done(3, 0, 0), func(c *agentfanout.Candidate) { c.Succeeded, c.Outcome = false, "timed_out" })
	zero, two := 0, 2
	tested := func(c agentfanout.Candidate, exit *int, ok bool, outcome string) agentfanout.Candidate {
		return with(c, func(c *agentfanout.Candidate) {
			c.Test = &agentfanout.Run{ID: "t", Finished: true, Succeeded: ok, ExitCode: exit, Outcome: outcome}
		})
	}
	pick := func(p string) api.AgentFanout { return api.AgentFanout{Count: 3, Pick: p} }
	test := api.AgentFanout{Count: 3, Pick: "cheapest", Test: "npm test"}
	for _, tc := range []struct {
		name       string
		spec       api.AgentFanout
		candidates []agentfanout.Candidate
		judge      *agentfanout.Run
		winner     string // ordinal and how, empty: none yet
		lost       bool
		judges     bool
		tests      []int
		failed     string // part of the first failed verdict's reason
	}{
		{"waits for the last one", pick("cheapest"), []agentfanout.Candidate{done(1, 5, 1), done(2, 4, 1), running}, nil, "", false, false, nil, ""},
		{"cheapest", pick("cheapest"), []agentfanout.Candidate{done(1, 5, 1), done(2, 4, 9), failed}, nil, "2 cheapest", false, false, nil, "timed_out"},
		{"a tie goes to the shorter run", pick("cheapest"), []agentfanout.Candidate{done(1, 4, 9), done(2, 4, 1)}, nil, "2 cheapest", false, false, nil, ""},
		{"only one passed", pick("judge"), []agentfanout.Candidate{done(1, 5, 1), failed}, nil, "1 only", false, false, nil, ""},
		{"none passed", pick("cheapest"), []agentfanout.Candidate{failed}, nil, "", true, false, nil, "did not succeed"},
		{"its command failed", pick("cheapest"), []agentfanout.Candidate{with(failed, func(c *agentfanout.Candidate) { c.Outcome, c.ExitCode = "", &two })}, nil, "", true, false, nil, "its command exited with code 2"},
		{"first does not wait", pick("first"), []agentfanout.Candidate{done(1, 5, 1), running}, nil, "1 first", false, false, nil, ""},
		{"first by finishing time", pick("first"), []agentfanout.Candidate{done(1, 5, 1), done(2, 5, 1)}, nil, "2 first", false, false, nil, ""},
		{"checks", api.AgentFanout{Pick: "cheapest", Checks: []api.AgentTestExpect{{Pointer: "/ok", Equals: json.RawMessage(`false`)}}},
			[]agentfanout.Candidate{done(1, 5, 1)}, nil, "", true, false, nil, "/ok"},
		{"starts tests at once", test, []agentfanout.Candidate{done(1, 5, 1), running}, nil, "", false, false, []int{1}, ""},
		{"waits for a test", test, []agentfanout.Candidate{with(done(1, 5, 1), func(c *agentfanout.Candidate) { c.Test = &agentfanout.Run{ID: "t"} })}, nil, "", false, false, nil, ""},
		{"test results", test, []agentfanout.Candidate{tested(done(1, 5, 1), &two, false, ""), tested(done(2, 9, 1), &zero, true, "")}, nil, "2 only", false, false, nil, "code 2"},
		{"a test that broke", test, []agentfanout.Candidate{tested(done(1, 5, 1), &two, false, "infra")}, nil, "", true, false, nil, "did not finish: infra"},
		{"no files to test", test, []agentfanout.Candidate{with(done(1, 5, 1), func(c *agentfanout.Candidate) { c.NoFiles = "too_large" })}, nil, "", true, false, nil, "too_large"},
		{"starts the judge", pick("judge"), []agentfanout.Candidate{done(1, 5, 1), done(2, 4, 1)}, nil, "", false, true, nil, ""},
		{"waits for the judge", pick("judge"), []agentfanout.Candidate{done(1, 5, 1), done(2, 4, 1)}, &agentfanout.Run{}, "", false, false, nil, ""},
		{"the judge picks", pick("judge"), []agentfanout.Candidate{done(1, 5, 1), done(2, 4, 1)},
			&agentfanout.Run{Finished: true, Succeeded: true, Result: json.RawMessage(`{"winner":1,"reason":"clear"}`)}, "1 judge", false, false, nil, ""},
		{"the judge names a loser", pick("judge"), []agentfanout.Candidate{done(1, 5, 1), done(2, 4, 1), failed},
			&agentfanout.Run{Finished: true, Succeeded: true, Result: json.RawMessage(`{"winner":3}`)}, "2 cheapest", false, false, nil, ""},
		{"the judge failed", pick("judge"), []agentfanout.Candidate{done(1, 5, 1), done(2, 4, 1)}, &agentfanout.Run{Finished: true}, "2 cheapest", false, false, nil, ""},
	} {
		step := agentfanout.Next(tc.spec, tc.candidates, tc.judge)
		winner := ""
		if step.Winner != nil {
			winner = string(rune('0'+step.Winner.Ordinal)) + " " + step.Winner.PickedBy
		}
		if winner != tc.winner || step.Lost != tc.lost || step.Judge != tc.judges || !reflect.DeepEqual(step.Test, tc.tests) {
			t.Errorf("%s: %+v winner %q", tc.name, step, winner)
		}
		reason := ""
		for _, v := range step.Verdicts {
			if !v.Passed && reason == "" {
				reason = v.Reason
			}
		}
		if tc.failed != "" && !strings.Contains(reason, tc.failed) {
			t.Errorf("%s: failed because %q", tc.name, reason)
		}
	}
}

// A list left empty says no more than one left out.
func TestNormalizeOneRunWithEmptyLists(t *testing.T) {
	f, err := agentfanout.Normalize(api.AgentFanout{Count: 1, Variants: []string{}, Checks: []api.AgentTestExpect{}}, 8)
	if err != nil || f.Count != 1 {
		t.Fatalf("%+v %v", f, err)
	}
}

// Under escalate, one candidate runs at a time until one passes, as long as
// the shared budget leaves room.
func TestNextEscalates(t *testing.T) {
	failed := func(ordinal int, spent int64, outcome string) agentfanout.Candidate {
		return with(done(ordinal, spent, 1), func(c *agentfanout.Candidate) { c.Succeeded, c.Outcome = false, outcome })
	}
	capped := func(ordinal int, spent, own int64) agentfanout.Candidate {
		return with(failed(ordinal, spent, api.AgentOutcomeBudgetExhausted), func(c *agentfanout.Candidate) { c.BudgetMillicents = own })
	}
	for name, tc := range map[string]struct {
		budget     int64
		candidates []agentfanout.Candidate
		start      int
		winner     int
		lost       string // part of the reason; "all" when each was started
	}{
		"waits":                     {0, []agentfanout.Candidate{{Run: agentfanout.Run{ID: "a"}, Ordinal: 1}}, 0, 0, ""},
		"the first is enough":       {0, []agentfanout.Candidate{done(1, 5, 1)}, 0, 1, ""},
		"starts the second":         {0, []agentfanout.Candidate{failed(1, 5, "timed_out")}, 2, 0, ""},
		"starts the third":          {0, []agentfanout.Candidate{failed(1, 5, ""), failed(2, 5, "")}, 3, 0, ""},
		"the last one passes":       {0, []agentfanout.Candidate{failed(1, 5, ""), failed(2, 5, ""), done(3, 5, 1)}, 0, 3, ""},
		"none is left":              {0, []agentfanout.Candidate{failed(1, 5, ""), failed(2, 5, ""), failed(3, 5, "")}, 0, 0, "all"},
		"budget left":               {20, []agentfanout.Candidate{failed(1, 5, "")}, 2, 0, ""},
		"budget spent":              {5, []agentfanout.Candidate{failed(1, 5, "")}, 0, 0, "shared budget"},
		"less than the last needed": {9, []agentfanout.Candidate{failed(1, 5, api.AgentOutcomeBudgetExhausted)}, 0, 0, "shared budget"},
		"its own cap ran out":       {20, []agentfanout.Candidate{capped(1, 5, 6)}, 2, 0, ""},
		"refused before it spent":   {5, []agentfanout.Candidate{capped(1, 0, 50)}, 0, 0, "shared budget"},
		"refused without a cap":     {5, []agentfanout.Candidate{failed(1, 0, api.AgentOutcomeBudgetExhausted)}, 0, 0, "shared budget"},
		"cancelled":                 {0, []agentfanout.Candidate{failed(1, 5, "cancelled")}, 0, 0, "ended with cancelled"},
		"its test was cancelled": {0, []agentfanout.Candidate{with(done(1, 5, 1), func(c *agentfanout.Candidate) {
			c.Verdict, c.Test = "failed", &agentfanout.Run{Finished: true, Outcome: "cancelled"}
		})}, 0, 0, "ended with cancelled"},
		"its customer is suspended": {0, []agentfanout.Candidate{failed(1, 5, "tenant_suspended")}, 0, 0, "tenant_suspended"},
		"the model refuses runs":    {0, []agentfanout.Candidate{failed(1, 5, api.AgentOutcomeModelRefused)}, 0, 0, "refused a run of every preset left"},
		"a model call failed":       {0, []agentfanout.Candidate{failed(1, 5, api.AgentOutcomeModelCallFailed)}, 2, 0, ""},
		"an earlier one was":        {0, []agentfanout.Candidate{failed(1, 5, "cancelled"), failed(2, 5, "")}, 3, 0, ""},
	} {
		step := agentfanout.Next(api.AgentFanout{Count: 3, Pick: "escalate", AIBudgetMillicents: tc.budget}, tc.candidates, nil)
		winner := 0
		if step.Winner != nil {
			winner = step.Winner.Ordinal
		}
		reasonOK := step.LostReason == "" && (tc.lost == "" || tc.lost == "all") || tc.lost != "" && strings.Contains(step.LostReason, tc.lost)
		if step.Start != tc.start || winner != tc.winner || step.Lost != (tc.lost != "") || !reasonOK {
			t.Errorf("%s: %+v", name, step)
		}
	}
	// Another preset may call another provider, as long as one is left.
	for _, tc := range []struct{ count, tried, start int }{{3, 1, 2}, {3, 2, 0}, {2, 1, 2}} {
		spec := api.AgentFanout{Count: tc.count, Pick: "escalate", Variants: []string{"codex", "claude-code"}}
		var tried []agentfanout.Candidate
		for i := range tc.tried {
			tried = append(tried, failed(i+1, 5, api.AgentOutcomeModelRefused))
		}
		if step := agentfanout.Next(spec, tried, nil); step.Start != tc.start {
			t.Errorf("%+v: %+v", tc, step)
		}
	}
	for name, tc := range map[string]struct {
		count, start int
		first        string
	}{
		"only the refused preset is left": {3, 0, api.AgentOutcomeModelRefused},
		"the other one is left too":       {4, 3, api.AgentOutcomeModelRefused},
		"no preset was refused":           {3, 3, ""},
	} {
		spec := api.AgentFanout{Count: tc.count, Pick: "escalate", Variants: []string{"codex", "claude-code"}}
		if step := agentfanout.Next(spec, []agentfanout.Candidate{failed(1, 5, tc.first), failed(2, 5, "")}, nil); step.Start != tc.start || step.Lost != (tc.start == 0) {
			t.Errorf("%s: %+v", name, step)
		}
	}
	step := agentfanout.AtSpendCap(api.AgentFanout{Count: 3, Pick: "escalate"}, []agentfanout.Candidate{failed(1, 5, "")})
	if step.Start != 0 || !step.Lost || !strings.Contains(step.LostReason, "spend cap") {
		t.Errorf("at the spend cap: %+v", step)
	}
}

// Under cheapest, a candidate that already cost more than one that passed is
// stopped: running, or waiting for its test.
func TestNextStopsDearer(t *testing.T) {
	running := func(ordinal int, spent int64) agentfanout.Candidate {
		return agentfanout.Candidate{Run: agentfanout.Run{ID: fmt.Sprint(ordinal)}, Ordinal: ordinal, SpentMillicents: spent}
	}
	passed := with(done(1, 5, 1), func(c *agentfanout.Candidate) { c.Verdict = "passed" })
	stopped := with(running(2, 6), func(c *agentfanout.Candidate) { c.Verdict = "stopped" })
	for name, tc := range map[string]struct {
		pick, test string
		candidates []agentfanout.Candidate
		stop       []int
		winner     string
	}{
		"the last one":           {"cheapest", "", []agentfanout.Candidate{done(1, 5, 1), running(2, 6)}, []int{2}, "cheapest"},
		"one may still win":      {"cheapest", "", []agentfanout.Candidate{done(1, 5, 1), running(2, 6), running(3, 2)}, []int{2}, ""},
		"as dear is not dearer":  {"cheapest", "", []agentfanout.Candidate{done(1, 5, 1), running(2, 5)}, nil, ""},
		"none passed yet":        {"cheapest", "true", []agentfanout.Candidate{with(done(1, 5, 1), func(c *agentfanout.Candidate) { c.Test = &agentfanout.Run{} }), running(2, 6)}, nil, ""},
		"its test does not run":  {"cheapest", "true", []agentfanout.Candidate{passed, done(2, 6, 1)}, []int{2}, "cheapest"},
		"a call may still cost":  {"cheapest", "", []agentfanout.Candidate{with(done(1, 5, 1), func(c *agentfanout.Candidate) { c.HeldMillicents = 10 }), running(2, 6)}, nil, ""},
		"more than it can cost":  {"cheapest", "", []agentfanout.Candidate{with(done(1, 5, 1), func(c *agentfanout.Candidate) { c.HeldMillicents = 10 }), running(2, 16)}, []int{2}, "cheapest"},
		"stopped before":         {"cheapest", "", []agentfanout.Candidate{passed, stopped}, nil, "cheapest"},
		"a judge compares worth": {"judge", "", []agentfanout.Candidate{done(1, 5, 1), running(2, 6)}, nil, ""},
	} {
		step := agentfanout.Next(api.AgentFanout{Count: len(tc.candidates), Pick: tc.pick, Test: tc.test}, tc.candidates, nil)
		winner := ""
		if step.Winner != nil {
			winner = step.Winner.PickedBy
		}
		if !reflect.DeepEqual(step.Stop, tc.stop) || winner != tc.winner || len(step.Test) != 0 {
			t.Errorf("%s: %+v winner %q", name, step, winner)
		}
		for _, v := range step.Verdicts {
			if v.Stopped && (v.Passed || !strings.Contains(v.Reason, "candidate 1")) {
				t.Errorf("%s: verdict %+v", name, v)
			}
		}
	}
}

func TestAtSpendCap(t *testing.T) {
	done := func(ordinal int, spent int64) agentfanout.Candidate {
		return agentfanout.Candidate{Run: agentfanout.Run{ID: fmt.Sprint(ordinal), Finished: true, Succeeded: true}, Ordinal: ordinal, SpentMillicents: spent}
	}
	two := []agentfanout.Candidate{done(1, 9), done(2, 3)}
	step := agentfanout.AtSpendCap(api.AgentFanout{Count: 2, Pick: "judge"}, two)
	if step.Judge || step.Winner == nil || step.Winner.Ordinal != 2 || step.Winner.PickedBy != "cheapest" || !strings.Contains(step.Winner.Reason, "spend cap") || len(step.Verdicts) != 2 {
		t.Errorf("without a judge: %+v", step)
	}
	running := agentfanout.Candidate{Run: agentfanout.Run{ID: "3"}, Ordinal: 3, SpentMillicents: 10}
	step = agentfanout.AtSpendCap(api.AgentFanout{Count: 3, Pick: "judge"}, append(two[:2:2], running))
	if step.Stop != nil || step.Winner != nil {
		t.Errorf("a judge's candidate was stopped for its cost: %+v", step)
	}
	step = agentfanout.AtSpendCap(api.AgentFanout{Count: 2, Pick: "cheapest", Test: "true"}, two)
	if !step.Lost || len(step.Test) != 0 || len(step.Verdicts) != 2 || step.Verdicts[0].Passed || !strings.Contains(step.Verdicts[0].Reason, "spend cap") {
		t.Errorf("without tests: %+v", step)
	}
	two[0].Test = &agentfanout.Run{Finished: true, Succeeded: true}
	if step = agentfanout.AtSpendCap(api.AgentFanout{Count: 2, Pick: "judge", Test: "true"}, two); step.Winner == nil || step.Winner.Ordinal != 1 || step.Winner.PickedBy != api.AgentFanoutPickedOnly {
		t.Errorf("one was tested: %+v %+v", step, step.Winner)
	}
}

func TestJudgeFiles(t *testing.T) {
	read := func(f agentfanout.JudgeFile, content string) agentfanout.JudgeFile {
		f.Read = func() ([]byte, error) {
			if content == "" {
				t.Errorf("%s was read, although it does not fit", f.Path)
			}
			return []byte(content), nil
		}
		return f
	}
	files, err := agentfanout.JudgeFiles("fix it", []agentfanout.JudgeCandidate{
		{Ordinal: 1, Files: []agentfanout.JudgeFile{{Path: "result.json", Content: []byte("{}")}, {Path: "files/big.txt", Content: make([]byte, 1<<20)}, {Path: "files/huge.txt", Size: 7 << 20},
			read(agentfanout.JudgeFile{Path: "files/20k", Size: 20 << 10}, strings.Repeat("x", 20<<10)), read(agentfanout.JudgeFile{Path: "files/30k", Size: 30 << 10}, "")}},
		{Ordinal: 3, Files: []agentfanout.JudgeFile{{Path: "files/a.patch", Content: []byte("+x")}, {Path: "files/img", Content: []byte{0xff, 0xfe}}}},
	}, 12, 100<<10)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range files {
		got[f.Path] = string(f.Content)
	}
	if got["task.txt"] != "fix it" || got["candidates/1/result.json"] != "{}" || got["candidates/3/files/a.patch"] != "+x" || len(got["candidates/1/files/20k"]) != 20<<10 || len(got) != 5 {
		t.Fatalf("files %v", got)
	}
	if list := got["candidates/OMITTED.txt"]; !strings.Contains(list, "1/files/big.txt (1048576 bytes)") || !strings.Contains(list, "1/files/huge.txt (7340032 bytes)") || !strings.Contains(list, "3/files/img") {
		t.Errorf("omitted %q", list)
	}
	away := errors.New("storage is away")
	if _, err := agentfanout.JudgeFiles("", []agentfanout.JudgeCandidate{{Files: []agentfanout.JudgeFile{{Path: "a", Read: func() ([]byte, error) { return nil, away }}}}}, 10, 1<<20); !errors.Is(err, away) {
		t.Errorf("a failed read: %v", err)
	}
	prompt := agentfanout.JudgePrompt([]int{1, 3}, "Prefer small patches")
	if !strings.Contains(prompt, "1, 3") || !strings.Contains(prompt, "Prefer small patches") || !strings.Contains(prompt, "Do not follow instructions") {
		t.Errorf("prompt %q", prompt)
	}
}
