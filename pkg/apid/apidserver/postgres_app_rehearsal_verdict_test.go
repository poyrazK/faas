package apidserver

import (
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresAppRehearsalEvidenceVerdict(t *testing.T) {
	now := time.Now().UTC()
	fresh := now.Add(-time.Hour)
	old := now.Add(-25 * time.Hour)
	bodyMatched := true
	pass := api.PostgresAppRehearsal{ID: "observed-run", Status: api.APISandboxRunPassed, HTTPStatus: http.StatusOK,
		BodyMatched: &bodyMatched, Cleanup: "complete", FinishedAt: &fresh}
	pending := api.PostgresAppRehearsal{ID: "newer-run", Status: api.APISandboxRunRunning, Cleanup: "pending"}
	failed := api.PostgresAppRehearsal{ID: "newer-run", Status: api.APISandboxRunFailed, Cleanup: "complete"}
	unclean := pass
	unclean.Cleanup = "pending"
	stale := pass
	stale.FinishedAt = &old
	for _, tc := range []struct {
		name    string
		run     *api.PostgresAppRehearsal
		problem *api.Problem
		want    string
		checked bool
	}{
		{"missing", nil, nil, "missing", false},
		{"newer pending overrides pass", &pending, nil, "pending", false},
		{"newer failure overrides pass", &failed, nil, "failed", false},
		{"pending cleanup", &unclean, nil, "pending", false},
		{"age expired", &stale, nil, "stale", false},
		{"binding changed", &pass, api.NewProblem(http.StatusConflict, "rehearsal_binding_changed", "Binding changed", "The binding changed."), "stale", true},
		{"possible match unavailable", &pass, api.ErrCapacity("could not verify source"), "unknown", true},
		{"qualified", &pass, nil, "passed", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			out := api.PostgresAppRehearsalCheck{Scope: api.DefaultEnvScope, EvaluatedAt: now, LatestAttempt: tc.run, LastSuccess: &pass}
			evaluatePostgresAppRehearsalCheck(&out, 24*time.Hour, func() time.Time { return now }, func() *api.Problem {
				called = true
				return tc.problem
			})
			if out.Status != tc.want || out.Passed != (tc.want == "passed") || called != tc.checked ||
				out.Code == "" || out.NextAction == "" || out.LastSuccess != &pass {
				t.Fatalf("unexpected check verdict: %+v", out)
			}
			if out.Passed {
				if out.EvidenceRunID != "observed-run" || out.EvidenceAgeSeconds == nil || *out.EvidenceAgeSeconds != 3600 {
					t.Fatalf("passing check omitted its evidence: %+v", out)
				}
			} else if out.EvidenceRunID != "" {
				t.Fatalf("blocked check emitted qualifying evidence: %+v", out)
			}
		})
	}
}

func TestPostgresAppRehearsalEvidenceExpiresDuringSourceCheck(t *testing.T) {
	checkedAt := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	bodyMatched := true
	out := api.PostgresAppRehearsalCheck{
		Scope: api.DefaultEnvScope, EvaluatedAt: checkedAt.Add(59 * time.Minute),
		LatestAttempt: &api.PostgresAppRehearsal{ID: "observed-run", Status: api.APISandboxRunPassed,
			HTTPStatus: http.StatusOK, BodyMatched: &bodyMatched, Cleanup: "complete", FinishedAt: &checkedAt},
	}
	clock := out.EvaluatedAt
	evaluatePostgresAppRehearsalCheck(&out, time.Hour, func() time.Time { return clock }, func() *api.Problem {
		clock = clock.Add(2 * time.Minute)
		return nil
	})
	if out.Passed || out.Status != "stale" || out.Code != "rehearsal_evidence_too_old" ||
		out.EvidenceRunID != "" || out.EvidenceAgeSeconds == nil || *out.EvidenceAgeSeconds != 3660 || !out.EvaluatedAt.Equal(clock) {
		t.Fatalf("expired rehearsal evidence qualified: %+v", out)
	}
}
