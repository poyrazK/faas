package databaseswitch

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestCodeRollbackHealthRequiresStableProduction(t *testing.T) {
	start := time.Now().UTC()
	policy := api.DatabaseSwitchHealthPolicy{TimeoutSeconds: 60, StabilizeSeconds: 10, ConsecutiveSuccesses: 2}
	deadline := start.Add(time.Duration(policy.TimeoutSeconds) * time.Second)
	run := api.DatabaseSwitchVerificationRun{StartedAt: start, Status: "checking"}
	advance := func(at int, result HealthResult, path string) {
		run = AdvanceRollbackHealth(run, policy, HealthReport{Result: result, Probes: []api.DatabaseSwitchProbe{{Path: path, Status: api.PromotionServingVerified}}}, start.Add(time.Duration(at)*time.Second), deadline)
	}
	advance(0, HealthPassed, "/ready")
	advance(5, HealthPassed, "/ready")
	if run.Status != "checking" || run.Successes != 2 {
		t.Fatalf("stabilization skipped %+v", run)
	}
	advance(10, HealthWrongRevision, "/ready")
	if run.Successes != 0 || run.StableSince != nil || run.Code != "health_wrong_revision" {
		t.Fatalf("wrong revision %+v", run)
	}
	advance(15, HealthPassed, "/ready")
	advance(25, HealthPassed, "/new")
	if run.Successes != 1 {
		t.Fatalf("changed path reused evidence %+v", run)
	}
	advance(35, HealthPassed, "/new")
	if run.Status != "passed" || run.FinishedAt == nil {
		t.Fatalf("healthy %+v", run)
	}
	for _, tc := range []struct {
		at     int
		result HealthResult
		code   string
	}{{1, HealthSkipped, "health_unsupported"}, {1, HealthSuperseded, "health_release_changed"}, {60, HealthPassed, "health_timeout"}} {
		run = api.DatabaseSwitchVerificationRun{StartedAt: start, Status: "checking"}
		advance(tc.at, tc.result, "/ready")
		if run.Status != "failed" || run.Code != tc.code {
			t.Errorf("wanted %s: %+v", tc.code, run)
		}
	}
}

func TestCodeRollbackHealthKeepsOnlyLatestFailureEligibleForUndo(t *testing.T) {
	start := time.Now().UTC()
	policy := api.DefaultDatabaseSwitchHealthPolicy()
	// A gateway restart can leave less time than the GET policy allows.
	deadline := start.Add(45 * time.Second)
	failure := HealthReport{Result: HealthHTTPError, Probes: []api.DatabaseSwitchProbe{{
		Path: "/ready", HTTPStatus: 503, ObservedDeploymentID: "target", CheckedAt: start, Status: api.PromotionServingFailed,
	}}}
	success := HealthReport{Result: HealthPassed, Probes: []api.DatabaseSwitchProbe{{
		Path: "/ready", HTTPStatus: 204, ObservedDeploymentID: "target", CheckedAt: deadline.Add(-time.Second), Status: api.PromotionServingVerified,
	}}}
	for _, tc := range []struct {
		name string
		last HealthReport
		want string
	}{
		{"still failing", failure, "health_http_error"},
		{"recovering", success, "health_unstable"},
		{"inconclusive", HealthReport{Result: HealthUnavailable}, "health_timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := api.DatabaseSwitchVerificationRun{ID: "rollback", StartedAt: start, Status: "checking"}
			run = AdvanceRollbackHealth(run, policy, failure, start, deadline)
			run = AdvanceRollbackHealth(run, policy, tc.last, deadline.Add(-time.Second), deadline)
			if run.Status != "checking" {
				t.Fatalf("premature failure %+v", run)
			}
			run = AdvanceRollbackHealth(run, policy, HealthReport{Result: HealthUnavailable}, deadline, deadline)
			if run.Status != "failed" || run.Code != tc.want || run.LastFailure == nil || run.LastFailure.HTTPStatus != 503 {
				t.Fatalf("terminal evidence %+v", run)
			}
			if tc.want == "health_http_error" && (len(run.Probes) != 1 || run.Probes[0] != failure.Probes[0]) {
				t.Fatalf("lost attributed 5xx %+v", run.Probes)
			}
		})
	}
}
