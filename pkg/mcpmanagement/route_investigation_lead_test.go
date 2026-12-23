package mcpmanagement

import (
	"fmt"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestRouteInvestigationLeadUsesSampledSignals(t *testing.T) {
	first := RequestEvidenceRecovery("checkout", "first-sample")
	second := RequestEvidenceRecovery("checkout", "second-sample")
	guest := RouteFailurePattern{Code: "guest_timeout", Label: routeFailureLabels["guest_timeout"], RequestCount: 3, Representative: first}
	startup := RouteFailurePattern{Code: "startup_failure", Label: routeFailureLabels["startup_failure"], RequestCount: 3, Representative: first}
	dependency := RouteFailurePattern{Code: "dependency_timeout", Label: routeFailureLabels["dependency_timeout"], RequestCount: 3, Representative: first}
	pair := &RouteRequestComparison{
		Status:     "available",
		Failed:     &RouteComparedRequest{HTTPStatus: 503, GuestOutcome: "timeout", Inspect: first},
		Successful: &RouteComparedRequest{HTTPStatus: 200, GuestOutcome: "ok"},
		Dependencies: []RouteComparedDependency{{Kind: "https", Label: "HTTPS",
			Failed: &RouteDependencyObservation{Outcome: "timeout"}, Successful: &RouteDependencyObservation{Outcome: "ok"}}},
	}
	failedOther := *pair.Failed
	failedOther.Inspect = second
	unrelatedPair := *pair
	unrelatedPair.Failed = &failedOther
	sparse := guest
	sparse.RequestCount = 1
	for _, tc := range []struct {
		name, wantCode, wantSummary string
		sample                      RouteFailurePatterns
		pair                        *RouteRequestComparison
		representative, wantAction  *Recovery
	}{
		{name: "guest contrast", wantCode: "guest_timeout", wantSummary: "paired successful request completed guest execution",
			sample: RouteFailurePatterns{SampleCount: 5, ExaminedCount: 5, Patterns: []RouteFailurePattern{guest}},
			pair:   pair, wantAction: first},
		{name: "unrelated failed side of pair", wantCode: "guest_timeout",
			sample: RouteFailurePatterns{SampleCount: 5, ExaminedCount: 5, Patterns: []RouteFailurePattern{guest}},
			pair:   &unrelatedPair, wantAction: first},
		{name: "startup", wantCode: "startup_failure",
			sample: RouteFailurePatterns{SampleCount: 5, ExaminedCount: 4, Incomplete: true, Patterns: []RouteFailurePattern{startup}},
			pair:   pair, wantAction: first, wantSummary: "Sample evidence was incomplete"},
		{name: "dependency contrast", wantCode: "dependency_timeout", wantSummary: "same HTTPS dependency group",
			sample: RouteFailurePatterns{SampleCount: 5, ExaminedCount: 5, Patterns: []RouteFailurePattern{dependency}},
			pair:   pair, wantAction: first},
		{name: "overlapping tied majority", wantCode: "mixed_signals", wantSummary: "multiple signals",
			sample:         RouteFailurePatterns{SampleCount: 5, ExaminedCount: 5, Patterns: []RouteFailurePattern{guest, startup}},
			representative: second, wantAction: second},
		{name: "one retained sample", wantCode: "limited_evidence", wantSummary: "too little retained evidence",
			sample:         RouteFailurePatterns{SampleCount: 1, ExaminedCount: 1, Incomplete: true, Patterns: []RouteFailurePattern{sparse}},
			representative: first, wantAction: first},
		{name: "no verified sample", wantCode: "limited_evidence", wantSummary: "A verified request to inspect was unavailable",
			sample: RouteFailurePatterns{SampleCount: 3, Incomplete: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lead := routeInvestigationLead(routeFailureSample{patterns: &tc.sample, representative: tc.representative}, tc.pair, nil, nil, nil)
			if lead.Code != tc.wantCode || lead.Inspect != tc.wantAction || lead.Incomplete != tc.sample.Incomplete ||
				lead.Mixed != (len(tc.sample.Patterns) > 1) || !strings.Contains(lead.Summary, tc.wantSummary) ||
				lead.Compare != nil || lead.DriverChange != nil {
				t.Fatalf("unexpected investigation lead: %+v", lead)
			}
			if tc.wantSummary == "" && strings.Contains(lead.Summary, "paired ") {
				t.Fatalf("the lead used an unrelated pair: %+v", lead)
			}
		})
	}
}

func TestPostgresDriverChangeRequiresExactRecordedIdentity(t *testing.T) {
	m := &management{}
	for _, c := range []struct {
		name, from, to string
		match          bool
	}{
		{name: "pkg:npm/pg", from: "8.10.0", to: "8.11.0", match: true},
		{name: "pkg:pypi/psycopg", from: "3.1.0", to: "3.2.0", match: true},
		{name: "pkg:golang/github.com/jackc/pgx/v5", from: "v5.6.0", to: "v5.7.0", match: true},
		{name: "pg", from: "8.10.0", to: "8.11.0"},
		{name: "pkg:npm/pg-utils", from: "1.0.0", to: "1.1.0"},
		{name: "pkg:npm/pg", to: "8.11.0"},
		{name: "pkg:npm/pg", from: "8.11.0", to: "8.11.0"},
		{name: "pkg:npm/pg", from: "8.10.0", to: "fp_live_test_marker"},
		{name: "pkg:npm/pg", from: "8.10.0", to: strings.Repeat("8", releaseDiffDetailsMaxFieldBytes+1)},
	} {
		change := api.ReleaseDiffPackage{Name: c.name, From: c.from, To: c.to}
		got := m.postgresDriverChange([]api.ReleaseDiffPackage{change})
		if (got != nil) != c.match || got != nil && *got != change {
			t.Errorf("unexpected driver match for %+v: %+v", change, got)
		}
	}
}

func TestReleaseDiffPackageSelectorFindsMatchBeyondDefaultProjection(t *testing.T) {
	m := &management{}
	diff := api.ReleaseDiff{Dependencies: api.ReleaseDiffDependencies{Known: true, Truncated: true}}
	for i := range 25 {
		diff.Dependencies.Changed = append(diff.Dependencies.Changed,
			api.ReleaseDiffPackage{Name: fmt.Sprintf("pkg:npm/other-%d", i), From: "1.0.0", To: "2.0.0"})
	}
	driver := api.ReleaseDiffPackage{Name: "pkg:npm/pg", From: "8.10.0", To: "8.11.0"}
	diff.Dependencies.Changed = append(diff.Dependencies.Changed, driver)
	if lead := m.postgresDriverChange(diff.Dependencies.Changed); lead == nil || *lead != driver {
		t.Fatalf("retained driver change missing: %+v", lead)
	}
	args := releaseDiffArgs{App: "checkout", DeploymentID: "new-release", Against: "old-release"}
	all := m.projectReleaseDiffDetails(args, "staging", diff)
	if !all.DetailsTruncated || len(all.Dependencies.Changed) != 24 {
		t.Fatalf("full diff exceeded the details bound: %+v", all.Dependencies)
	}
	args.PackageName = driver.Name
	focused := m.projectReleaseDiffDetails(args, "staging", diff)
	if focused.DetailsTruncated || !focused.Dependencies.Truncated || focused.PackageName != driver.Name ||
		len(focused.Dependencies.Changed) != 1 || focused.Dependencies.Changed[0] != driver {
		t.Fatalf("package selector lost the driver change or native coverage: %+v", focused)
	}
}
