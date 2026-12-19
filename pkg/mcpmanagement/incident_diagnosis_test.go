package mcpmanagement

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestIncidentDiagnosisReleaseEvidence(t *testing.T) {
	inspect := &Recovery{Action: "inspect", Tool: "gregale_get_request_evidence"}
	compare := &Recovery{Action: "compare", Tool: releaseDiffTool}
	for _, tc := range []struct {
		status, relation, hypothesis string
		samples                      int
	}{
		{"worsened", "crossed_threshold_after_rollout", "postgresql_driver_change", 3},
		{"already_failing", "already_failing", "postgresql_timeout", 3},
		{"post_rollout_below_threshold", "initially_below_threshold", "postgresql_timeout", 3},
		{"inconclusive", "unknown", "postgresql_timeout", 3},
		{"worsened", "crossed_threshold_after_rollout", "", 1},
	} {
		lead := &RouteInvestigationLead{Code: "postgresql_driver_change", SampleCount: 5, ExaminedCount: 4, Incomplete: true,
			Signal:       &RouteFailurePattern{Code: "postgresql_timeout", Label: "PostgreSQL timeout", RequestCount: tc.samples},
			DriverChange: &api.ReleaseDiffPackage{Name: "pkg:npm/pg"}, Compare: compare, Inspect: inspect}
		c := rolloutComparisonFixture(time.Now().UTC().Truncate(time.Minute), "current")
		b := &scopedIncidentBundle{Route: &RouteIncident{InvestigationLead: lead, RolloutComparison: &RouteRolloutComparison{Status: tc.status, DebugRouteRolloutComparison: *c}},
			VerificationBaseline: &recoveryBaseline{Observation: &recoveryObservation{RequestCount: 100, ServerErrors: 12, ServingDeploymentIDs: []string{"current"}}}}
		got := diagnoseIncident(b)
		if got.ReleaseRelation != tc.relation || got.Hypothesis != tc.hypothesis || len(got.Limitations) == 0 ||
			(got.Next == compare) != (tc.hypothesis == "postgresql_driver_change") || (got.Status == "hypothesis") != (tc.hypothesis != "") {
			t.Fatalf("comparison %+v: %+v", tc, got)
		}
		b.VerificationBaseline.Observation.ServingDeploymentIDs = []string{"other"}
		if d := diagnoseIncident(b); d.ReleaseRelation != "unknown" || d.Hypothesis == "postgresql_driver_change" ||
			d.RollbackAssessment.Status != "insufficient_evidence" || d.Next == compare {
			t.Fatalf("used a different deployment's comparison: %+v", d)
		}
		b.VerificationBaseline = nil
		if diagnoseIncident(b) != nil {
			t.Fatal("produced a hypothesis from an unconfirmed route")
		}
	}
}

func TestIncidentDiagnosisMatchedControl(t *testing.T) {
	inspect := RequestEvidenceRecovery("alpha", "sample-1")
	compare := &Recovery{Action: "compare", Tool: releaseDiffTool}
	signal := &RouteFailurePattern{Code: "postgresql_timeout", Label: "PostgreSQL timeout", RequestCount: 3, Representative: inspect}
	lead := &RouteInvestigationLead{Code: "postgresql_driver_change", Signal: signal, Inspect: inspect, Compare: compare,
		DriverChange: &api.ReleaseDiffPackage{Name: "pkg:npm/pg", From: "8.10.0", To: "8.11.0"}, SampleCount: 5, ExaminedCount: 5}
	group := RouteComparedDependency{Kind: "postgresql", Label: "PostgreSQL",
		Failed: &RouteDependencyObservation{Outcome: "timeout"}, Successful: &RouteDependencyObservation{Outcome: "ok"}}
	pair := &RouteRequestComparison{Status: "available", DeploymentID: "current",
		Failed: &RouteComparedRequest{HTTPStatus: 503, Inspect: inspect}, Successful: &RouteComparedRequest{HTTPStatus: 200},
		Dependencies: []RouteComparedDependency{group}}
	c := rolloutComparisonFixture(time.Now().UTC().Truncate(time.Minute), "current")
	b := &scopedIncidentBundle{
		Route:                &RouteIncident{InvestigationLead: lead, RequestComparison: pair, RolloutComparison: &RouteRolloutComparison{Status: "worsened", DebugRouteRolloutComparison: *c}},
		VerificationBaseline: &recoveryBaseline{Observation: &recoveryObservation{RequestCount: 100, ServerErrors: 12, ServingDeploymentIDs: []string{"current"}}},
	}
	got := diagnoseIncident(b)
	if got.Hypothesis != "postgresql_driver_change" || got.Next != compare ||
		!strings.Contains(got.Summary, "3 of 5") || !strings.Contains(got.Summary, "paired successful") {
		t.Fatalf("missing supporting contrast: %+v", got)
	}
	pair.Truncated = true
	if d := diagnoseIncident(b); slices.Contains(d.Evidence, "/route/request_comparison") {
		t.Fatalf("used truncated comparison as support: %+v", d)
	}
	pair.Truncated = false
	// A different matched dependency of the same kind timed out on both
	// requests. Its counterevidence wins regardless of dependency ordering.
	both := group
	both.Successful = &RouteDependencyObservation{Outcome: "timeout"}
	pair.Dependencies = append(pair.Dependencies, both)
	for range 2 {
		got = diagnoseIncident(b)
		if got.Status != "symptom_only" || got.Hypothesis != "" || got.Next != inspect ||
			!slices.Contains(got.Evidence, "/route/request_comparison") || !strings.Contains(got.Summary, "same PostgreSQL") {
			t.Fatalf("attributed a shared signal to the driver: %+v", got)
		}
		slices.Reverse(pair.Dependencies)
	}
	pair.Status, pair.Truncated = "partial", true
	if d := diagnoseIncident(b); d.Hypothesis != "" || !slices.Contains(d.Evidence, "/route/request_comparison") {
		t.Fatalf("ignored observed counterevidence in a partial comparison: %+v", d)
	}
	pair.Status, pair.Truncated = "available", false
	pair.Failed.Inspect = RequestEvidenceRecovery("alpha", "different-sample")
	if d := diagnoseIncident(b); slices.Contains(d.Evidence, "/route/request_comparison") || d.Hypothesis != "postgresql_driver_change" {
		t.Fatalf("wrong comparison attached to representative: %+v", d)
	}
	lead.ExaminedCount = 2
	if d := diagnoseIncident(b); d.Hypothesis != "" || d.Status != "symptom_only" {
		t.Fatalf("used impossible sample counts: %+v", d)
	}
}

func TestIncidentDiagnosisRollbackWindows(t *testing.T) {
	until := time.Now().UTC().Truncate(time.Minute)
	for name, tc := range checkoutCases {
		t.Run(name, func(t *testing.T) {
			c := rolloutComparisonFixture(until, "current")
			if tc.adjust != nil {
				tc.adjust(c)
			}
			o := &recoveryObservation{ServingDeploymentIDs: []string{"current"}, RequestCount: 100, ServerErrors: 18}
			comparison := projectRouteRolloutComparison(api.DebugRouteRecoveryEvidence{
				ServingDeploymentIDs: o.ServingDeploymentIDs, WindowEnd: until, RolloutComparison: c})
			b := &scopedIncidentBundle{Route: &RouteIncident{RolloutComparison: comparison},
				VerificationBaseline: &recoveryBaseline{Observation: o}}
			d := diagnoseIncident(b)
			if d.RollbackAssessment.Status != tc.outcome || d.Hypothesis != "" || !slices.Contains(d.Evidence, "/route/rollout_comparison") {
				t.Fatalf("unexpected assessment: %+v", d)
			}
			if name == "checkout_a" && (!strings.Contains(d.RollbackAssessment.Summary, "0 of 112") ||
				!strings.Contains(d.RollbackAssessment.Summary, "12 of 100") || strings.Contains(d.RollbackAssessment.Summary, "18 of 100")) {
				t.Fatalf("confused detection with the first post-rollout window: %+v", d)
			}
			for _, ids := range [][]string{nil, {"other"}, {"current", "other"}} {
				o.ServingDeploymentIDs = ids
				if d := diagnoseIncident(b); d.RollbackAssessment.Status != "insufficient_evidence" {
					t.Fatalf("review suggested with an ambiguous or different release: %+v", d)
				}
			}
		})
	}
}

func TestIncidentDiagnosisLatencyAndStage(t *testing.T) {
	wake := &Recovery{Action: "inspect", Tool: "gregale_get_wake"}
	group := &RouteLatencyStartupBreakdown{Wake: &RouteLatencyColdStartWake{Timeline: wake}}
	group.ColdStart.Baseline.P95MS, group.ColdStart.Current.P95MS = new(100), new(850)
	group.Warm.Baseline.P95MS, group.Warm.Current.P95MS = new(80), new(85)
	l := &RouteLatencyIncident{StartupBreakdown: group, BaselineBasis: "before_rollout"}
	b := &scopedIncidentBundle{VerificationBaseline: &recoveryBaseline{Latency: &recoveryLatencyBaseline{}}, Route: &RouteIncident{Latency: l}}
	got := diagnoseIncident(b)
	if got.Hypothesis != "cold_start_latency" || got.ReleaseRelation != "across_releases" || got.Next != wake || !strings.Contains(got.Summary, "850 ms") {
		t.Fatalf("lost cold-start evidence: %+v", got)
	}
	l.Baseline.DeploymentID, l.Current.DeploymentID = "old", "new"
	b.VerificationBaseline.Latency.Before, b.VerificationBaseline.Latency.Regressed = l.Baseline, l.Current
	l.BaselineComparison = &RouteLatencyBaselineComparison{Status: "available", BaselineDeploymentID: "old",
		RegressedDeploymentID: "new", Baseline: &RouteLatencyRequest{},
		Dependency: &RouteLatencyBaselineDependencyTiming{BaselineMS: 20, RegressedMS: 420}}
	b.Diagnosis = diagnoseIncident(b)
	b.compactDiagnosis()
	if b.Diagnosis.RollbackAssessment.Status != "review_previous_release" || !strings.Contains(b.Diagnosis.Summary, "420.0 ms") ||
		!slices.Contains(b.Diagnosis.Evidence, "/route/latency/baseline_comparison/dependency") ||
		l.BaselineComparison == nil || l.BaselineComparison.Dependency == nil || l.BaselineComparison.Baseline != nil {
		t.Fatalf("lost cited baseline contrast in compact mode: %+v", b.Diagnosis)
	}
	l.BaselineComparison.RegressedDeploymentID = "other"
	b.VerificationBaseline.Latency.Regressed.DeploymentID = "other"
	if got = diagnoseIncident(b); strings.Contains(got.Summary, "420.0 ms") || got.RollbackAssessment.Status != "insufficient_evidence" {
		t.Fatalf("used timings for another release: %+v", got)
	}
	b.VerificationBaseline.Latency.Regressed.DeploymentID = "new"
	group.ColdStart.Current.P95MS = nil
	l.Comparison = &RouteLatencyRequestComparison{Status: "partial", Dependency: &RouteLatencyDependencyTiming{SlowMS: 480, FasterMS: 20}}
	if got = diagnoseIncident(b); got.Hypothesis != "" || got.Next != nil {
		t.Fatalf("incomplete timing was overinterpreted: %+v", got)
	}
	l.Comparison.Status = "available"
	if got = diagnoseIncident(b); got.Hypothesis != "dependency_latency" || len(got.Limitations) < 2 {
		t.Fatalf("missing paired evidence limitations: %+v", got)
	}
	stage := &scopedIncidentBundle{Triage: api.AppHealthTriage{Code: api.AppHealthTriageFailedRelease},
		Evidence: incidentBundleSection{Status: "ok", Result: json.RawMessage(`{"status":"failed","stage_known":true,"failure_stage":"build"}`)}}
	if got = diagnoseIncident(stage); got.Status != "stage_identified" || got.Hypothesis != "" || got.RollbackAssessment.Status != "inspect_failed_candidate" {
		t.Fatalf("stage is evidence, not a cause: %+v", got)
	}
}

func TestIncidentSignalsDigest(t *testing.T) {
	s := incidentSignals{Status: "detected", Findings: []incidentSignal{{Kind: "route_5xx", ServerErrors: 18}, {Kind: "route_latency", P95MS: 480}}}
	before, err := s.digest()
	if err != nil {
		t.Fatal(err)
	}
	s.Findings[0].ServerErrors++
	s.Findings[0], s.Findings[1] = s.Findings[1], s.Findings[0]
	s.WindowEnd = time.Now()
	if after, _ := s.digest(); after != before {
		t.Fatal("count, order or clock churn triggered an update")
	}
	s.Partial = true
	if after, _ := s.digest(); after == before {
		t.Fatal("coverage change was lost")
	}
	s.Partial = false
	s.ServingDeploymentIDs = []string{"new"}
	if after, _ := s.digest(); after == before {
		t.Fatal("serving change was lost")
	}
}
