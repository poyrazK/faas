package agentcontext

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestCheckResult(t *testing.T) {
	s := api.AgentContextSuite{MaxSuccessRateDrop: 5, Tasks: []api.AgentContextSuiteTask{{Name: "secret-task"}},
		Live:      &api.AgentContextSuiteArm{Trials: 4, Passed: 4, SuccessRate: 100, InputTokens: 4000, CostMillicents: 123_450},
		Candidate: &api.AgentContextSuiteArm{Trials: 4, Passed: 1, Failed: 1, Errors: 2, SuccessRate: 50, InputTokens: 8000}}
	got := CheckResult("shop", s)
	for _, want := range []string{"| Before | 4 of 4 | 100% | 1000 | $1.2345 |", "| This pull request | 1 of 2 | 50% | 2000 | $0.0000 |", "at most 5 points", "2 trials could not run"} {
		if !strings.Contains(got.Summary, want) {
			t.Errorf("summary misses %q:\n%s", want, got.Summary)
		}
	}
	if got.Title != "50% passed, 100% before" || strings.Contains(got.Summary, "secret-task") {
		t.Errorf("check = %+v", got)
	}
	s.Live.CostMillicents = 0
	if got := CheckResult("shop", s); !strings.Contains(got.Summary, "only for model calls through") {
		t.Errorf("summary without cost = %s", got.Summary)
	}
}

func TestCheckInvalidShowsTheMessageAsCode(t *testing.T) {
	if got := CheckInvalid("shop", &Problem{Message: "bad @everyone"}); !strings.Contains(got.Summary, "`bad @everyone`") {
		t.Errorf("summary = %s", got.Summary)
	}
}
