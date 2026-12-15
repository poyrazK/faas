package postgresrehearsal

import (
	"reflect"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresMigrationTrafficCoveragePlan(t *testing.T) {
	workload := &TrafficWorkload{Coverage: api.PostgresMigrationTrafficAllFlagged}
	names := []string{"001.sql", "002.sql", "003.sql", "004.sql", "005.sql", "006.sql", "007.sql"}
	risk := func(name, code string) api.PostgresMigrationLockRisk {
		return api.PostgresMigrationLockRisk{Path: "apps/shop/migrations/" + name, Code: code}
	}
	index := api.PostgresMigrationIndexBuildBlocksWrites
	risks := []api.PostgresMigrationLockRisk{
		risk("007.sql", index), risk("004.sql", index), risk("006.sql", index),
		risk("003.sql", api.PostgresMigrationLockAnalysisUnavailable),
		risk("005.sql", index), risk("002.sql", index), risk("002.sql", api.PostgresMigrationColumnTypeMayRewrite),
	}
	plan := PlanTraffic(workload, names, "apps/shop", risks, true)
	if plan.Migration != -1 {
		t.Fatalf("an older worker could certify per-file coverage from a single probe: %+v", plan)
	}
	report := plan.CoveragePlan()
	var codes []string
	for _, file := range report.Files {
		codes = append(codes, file.Code)
	}
	if want := []string{"traffic_probe_scheduled", api.PostgresMigrationTrafficAnalysisUnavailable,
		"traffic_probe_scheduled", "traffic_probe_scheduled", "traffic_probe_scheduled", api.PostgresMigrationTrafficProbeLimitReached}; !reflect.DeepEqual(codes, want) || report.AnalysisCode != api.PostgresMigrationTrafficAnalysisTruncated {
		t.Fatalf("expected sorted, deduplicated and bounded probe plan: %+v", report)
	}
	if fallback := PlanTraffic(workload, names, "apps/shop", nil, false).CoveragePlan(); len(fallback.Files) != 1 ||
		fallback.Files[0].Path != "apps/shop/migrations/001.sql" {
		t.Fatalf("expected the first eligible file when there are no advisories: %+v", fallback)
	}
}

func TestPostgresMigrationTrafficCoverageDecision(t *testing.T) {
	const first, second = "migrations/001.sql", "migrations/002.sql"
	phase := func() *api.PostgresMigrationTrafficPhase {
		return &api.PostgresMigrationTrafficPhase{Read: &api.PostgresMigrationTrafficSample{Status: "completed"},
			Write: &api.PostgresMigrationTrafficSample{Status: "completed"}}
	}
	sample := func(path string) *api.PostgresMigrationTraffic {
		return &api.PostgresMigrationTraffic{Path: path, Outcome: api.PostgresMigrationTrafficMeasured,
			LockBudgetMS: api.PostgresMigrationTrafficLockBudgetMS, Baseline: phase(), During: phase()}
	}
	for _, tc := range []struct {
		name, analysis, missing, want string
		violation                     bool
	}{
		{"all pass", "", "", api.PostgresMigrationTrafficBudgetPassed, false},
		{"probe cap", "", api.PostgresMigrationTrafficProbeLimitReached, api.PostgresMigrationTrafficProbeLimitReached, false},
		{"truncated", api.PostgresMigrationTrafficAnalysisTruncated, "", api.PostgresMigrationTrafficAnalysisTruncated, false},
		{"parser unavailable", api.PostgresMigrationTrafficAnalysisUnavailable, "", api.PostgresMigrationTrafficAnalysisUnavailable, false},
		{"violation wins over missing evidence", api.PostgresMigrationTrafficAnalysisTruncated, api.PostgresMigrationTrafficProbeLimitReached, api.PostgresMigrationTrafficLockTimeout, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			coverage := &api.PostgresMigrationTrafficCoverage{AnalysisCode: tc.analysis,
				Files: []api.PostgresMigrationTrafficFile{{Path: first, Traffic: sample(first)}, {Path: second, Traffic: sample(second)}}}
			if tc.missing != "" {
				coverage.Files[0].Traffic, coverage.Files[0].Code = nil, tc.missing
			}
			if tc.violation {
				coverage.Files[1].Traffic.During.Write = &api.PostgresMigrationTrafficSample{Status: "lock_timeout",
					LockWaitObserved: true, BlockedByMigration: true}
			}
			budget := EvaluateTrafficCoverage(coverage, &TrafficBudgetLimits{})
			if budget.Code != tc.want || tc.violation && (budget.Path != second || budget.Operation != "write") {
				t.Fatalf("unexpected aggregate: %+v, files %+v", budget, coverage.Files)
			}
			if tc.missing != "" && (coverage.Files[0].Status != "unmeasured" || coverage.Files[0].Code != tc.missing) {
				t.Fatalf("missing evidence lost its file reason: %+v", coverage.Files[0])
			}
		})
	}
}
