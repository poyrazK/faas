package agentcontext

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestCanaryArmSticky(t *testing.T) {
	c := Canary{ID: "c1", Version: 3, Percent: 30}
	in := 0
	for i := range 2000 {
		key := fmt.Sprintf("run-%d", i)
		arm := CanaryArm(c, key)
		if arm != CanaryArm(c, key) {
			t.Fatalf("assignment of %s is not sticky", key)
		}
		if arm {
			in++
		}
	}
	if in < 500 || in > 700 {
		t.Fatalf("30%% canary took %d of 2000 runs", in)
	}
	for _, tc := range []struct {
		c   Canary
		key string
	}{{c, ""}, {Canary{ID: "c1", Version: 3}, "run-1"}, {Canary{Version: 3, Percent: 50}, "run-1"}} {
		if CanaryArm(tc.c, tc.key) {
			t.Fatalf("CanaryArm(%+v, %q) = true", tc.c, tc.key)
		}
	}
}

func TestJudgeCanary(t *testing.T) {
	th := CanaryThresholds{MaxSuccessRateDrop: 10, MaxTokensIncreasePercent: 25, MaxCostIncreasePercent: 25, MinRuns: 10, MinRunsWithOutcome: 5}
	for _, tc := range []struct {
		name            string
		live, cand      CanaryArmStats
		reason          string
		outcomesMissing bool
	}{
		{"too few runs", CanaryArmStats{Runs: 9, Tokens: 100}, CanaryArmStats{Runs: 9, Tokens: 9000}, "", true},
		{"tokens over", CanaryArmStats{Runs: 10, Tokens: 1000}, CanaryArmStats{Runs: 10, Tokens: 1300}, api.AgentContextCanaryReasonTokens, true},
		{"tokens at limit", CanaryArmStats{Runs: 10, Tokens: 1000}, CanaryArmStats{Runs: 20, Tokens: 2500}, "", true},
		{"cost over", CanaryArmStats{Runs: 10, Tokens: 10, CostMillicents: 100}, CanaryArmStats{Runs: 10, Tokens: 10, CostMillicents: 200}, api.AgentContextCanaryReasonCost, true},
		{"success drop", CanaryArmStats{Runs: 3, RunsWithOutcome: 10, Successes: 9}, CanaryArmStats{Runs: 3, RunsWithOutcome: 10, Successes: 7}, api.AgentContextCanaryReasonSuccessRate, false},
		{"success within", CanaryArmStats{Runs: 10, RunsWithOutcome: 10, Successes: 9}, CanaryArmStats{Runs: 10, RunsWithOutcome: 10, Successes: 8}, "", false},
		{"outcomes missing", CanaryArmStats{Runs: 10, RunsWithOutcome: 10, Successes: 10}, CanaryArmStats{Runs: 10, RunsWithOutcome: 4}, "", true},
	} {
		reason, missing := JudgeCanary(tc.live, tc.cand, th)
		if reason != tc.reason || missing != tc.outcomesMissing {
			t.Errorf("%s: got (%q, %v), want (%q, %v)", tc.name, reason, missing, tc.reason, tc.outcomesMissing)
		}
	}
}

func TestReplaceInjected(t *testing.T) {
	live := RenderPinned([]PinnedFile{{Package: "docs", Version: 1, Path: "a.md", Text: []byte("Use \"tabs\" & <b>.\n")}})
	cand := RenderPinned([]PinnedFile{{Package: "docs", Version: 2, Path: "a.md", Text: []byte("Use spaces.\n")}})
	body := []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
	injected, err := Inject(FormatOpenAI, body, live)
	if err != nil {
		t.Fatal(err)
	}
	out, err := ReplaceInjected(injected, live, cand)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Messages []struct{ Role, Content string } `json:"messages"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Messages) != 2 || got.Messages[0].Content != cand || got.Messages[1].Content != "hi" {
		t.Fatalf("replaced body = %s", out)
	}
	// A body re-encoded with HTML escaping still matches.
	var v any
	_ = json.Unmarshal(injected, &v)
	escaped, _ := json.Marshal(v)
	if _, err := ReplaceInjected(escaped, live, cand); err != nil {
		t.Fatalf("HTML-escaped body: %v", err)
	}
	if _, err := ReplaceInjected(body, live, cand); !errors.Is(err, ErrInjectedBlockNotFound) {
		t.Fatalf("uninjected body: %v", err)
	}
}
