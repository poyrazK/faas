package main

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func efficiencyRegressionTestPairs(pattern string, changes ...float64) []testEfficiencyComparison {
	var out []testEfficiencyComparison
	for i, change := range changes {
		out = append(out, testEfficiencyComparison{
			Pattern: pattern, Attempt: i + 1, Status: "available", ComputeChangePercent: new(change),
			Baseline:  &api.ReleaseEfficiencyMeasurements{P95MS: 100, WakesPer1000Requests: new(2.0)},
			Candidate: &api.ReleaseEfficiencyMeasurements{P95MS: int32(100 + i), WakesPer1000Requests: new(3.0)},
		})
	}
	return out
}

func TestEfficiencyRegressionUsesCompletePairedEvidence(t *testing.T) {
	for _, tc := range []struct {
		name      string
		control   []float64
		candidate []float64
		status    string
		reason    string
	}{
		{"same build", []float64{-4, 2, 1}, []float64{-4, 2, 1}, "within_budget", ""},
		{"every pair exceeds both limits", []float64{-4, 2, 1}, []float64{17, 19, 18}, "regression", ""},
		{"noise hides budget increase", []float64{-16, 12, 5}, []float64{15, 20, 18}, "inconclusive", "same-build variation"},
		{"pairs disagree", []float64{-2, 4, 0}, []float64{18, 4, 19}, "inconclusive", "disagree"},
		{"negative changes are within budget", []float64{0, 0, 0}, []float64{-14, -15, -18}, "within_budget", ""},
		{"at the budget", []float64{-5, 4, 0}, []float64{10, 10.000000000000009, 10}, "within_budget", ""},
		{"incomplete control", []float64{-5, 4}, []float64{15, 18, 16}, "inconclusive", "2 calibration pairs"},
		{"incomplete candidate", []float64{-5, 4, 0}, []float64{15, 18}, "inconclusive", "2 candidate pairs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			control := efficiencyRegressionTestPairs("burst", tc.control...)
			candidate := efficiencyRegressionTestPairs("burst", tc.candidate...)
			checks := compareTestEfficiencyRegression(control, candidate, 10, 3)
			if checks[0].Status != "inconclusive" || checks[0].CandidatePairs != 0 {
				t.Fatalf("burst evidence was used for steady load: %+v", checks[0])
			}
			burst := checks[1]
			if burst.Status != tc.status || !strings.Contains(burst.Reason, tc.reason) {
				t.Fatalf("check = %+v, want %s (%s)", burst, tc.status, tc.reason)
			}
			if tc.status == "regression" {
				if burst.NoisePercent == nil || *burst.NoisePercent != 4 ||
					*burst.Candidate.ComputePercent != (testEfficiencyDeltaRange{Min: 17, Median: 18, Max: 19}) ||
					burst.Candidate.P95MS.Median != 1 || burst.Candidate.WakesPer1000Requests.Median != 1 {
					t.Fatalf("regression summary lost paired deltas: %+v", burst)
				}
				report := renderTestComparisonMarkdown(testReportComparison{EfficiencyRegression: []testEfficiencyRegressionCheck{burst}})
				if !strings.Contains(report, "compute median +18%") || !strings.Contains(report, "p95 median +1 ms") {
					t.Fatalf("Markdown omitted compute or latency trade-off: %s", report)
				}
			}
		})
	}
}

func TestEfficiencyRegressionCalibratesBeforeAlternatingCandidatePairs(t *testing.T) {
	var order []int
	run := func(side int, _ string, attempt int) testRunReceipt {
		order = append(order, side)
		return testRunReceipt{RunID: fmt.Sprintf("%d-%d-%d", side, attempt, len(order))}
	}
	opts := testRehearsalOptions{Efficiency: true, Profile: "warm", Repeat: 3, EfficiencyComputeBudget: new(10.0)}
	var report testRehearsalReport
	runTestRehearsalTrials(&report, opts, []string{"warm"}, run)
	if !slices.Equal(order, []int{0, 0, 0, 0, 0, 0, 0, 1, 1, 0, 0, 1}) {
		t.Fatalf("unexpected trial order: %v", order)
	}
	if report.BaselineRuns[1].RunID != "0-2-10" || report.CandidateRuns[1].RunID != "1-2-9" ||
		len(report.EfficiencyControl.FirstRuns) != 3 || len(report.EfficiencyControl.SecondRuns) != 3 {
		t.Fatalf("trial receipts were attributed to the wrong side: %+v", report)
	}
}

func TestEfficiencyRegressionValidatesBudgetAndCountsCalibration(t *testing.T) {
	options := testRehearsalOptions{
		Base: "main", Candidate: "HEAD", Scenario: "catalog", Engine: "real-vm", Profile: "warm",
		Efficiency: true, EfficiencyIdleGap: time.Minute, EfficiencyComputeBudget: new(0.0),
		Repeat: 3, MaxWorkloadMinutes: 180, Report: "new.json",
	}
	if err := validateTestRehearsalOptions(options, false); err != nil {
		t.Fatalf("an explicit zero budget is valid: %v", err)
	}
	invalid := options
	invalid.Repeat = 2
	if err := validateTestRehearsalOptions(invalid, false); err == nil {
		t.Fatal("accepted a budget without three paired repeats")
	}
	invalid = options
	invalid.Efficiency = false
	if err := validateTestRehearsalOptions(invalid, false); err == nil {
		t.Fatal("accepted a budget without efficiency measurements")
	}
	for _, value := range []float64{-1, math.NaN(), math.Inf(1)} {
		invalid = options
		invalid.EfficiencyComputeBudget = &value
		if err := validateTestRehearsalOptions(invalid, false); err == nil {
			t.Fatalf("accepted invalid budget %v", value)
		}
	}
	var session testRehearsalSession
	if err := session.validateEngine(options); err != nil {
		t.Fatal(err)
	}
	options.MaxWorkloadMinutes--
	if err := session.validateEngine(options); err == nil {
		t.Fatal("preflight omitted calibration from the workload-minute limit")
	}
}
