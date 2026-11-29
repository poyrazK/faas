package main

import (
	"fmt"
	"math"
	"slices"
	"strings"
)

const testEfficiencyMinimumPairs = 3

type testEfficiencyControl struct {
	FirstRuns  []testRunReceipt `json:"first_runs"`
	SecondRuns []testRunReceipt `json:"second_runs"`
}

type testEfficiencyDeltaRange struct {
	Median float64 `json:"median"`
	Min    float64 `json:"min"`
	Max    float64 `json:"max"`
}

type testEfficiencyDeltaSummary struct {
	ComputePercent        *testEfficiencyDeltaRange `json:"compute_percent,omitempty"`
	P95MS                 *testEfficiencyDeltaRange `json:"p95_ms,omitempty"`
	WakesPer1000Requests  *testEfficiencyDeltaRange `json:"wakes_per_1000_requests,omitempty"`
	ServerErrorRatePoints *testEfficiencyDeltaRange `json:"server_error_rate_percentage_points,omitempty"`
}

type testEfficiencyRegressionCheck struct {
	Pattern        string                     `json:"pattern"`
	Status         string                     `json:"status"`
	Reason         string                     `json:"reason,omitempty"`
	BudgetPercent  float64                    `json:"budget_percent"`
	NoisePercent   *float64                   `json:"noise_percent,omitempty"`
	ControlPairs   int                        `json:"control_pairs"`
	CandidatePairs int                        `json:"candidate_pairs"`
	Control        testEfficiencyDeltaSummary `json:"control"`
	Candidate      testEfficiencyDeltaSummary `json:"candidate"`
}

func compareTestEfficiencyRegression(control, candidate []testEfficiencyComparison, budget float64, repeats int) []testEfficiencyRegressionCheck {
	checks := make([]testEfficiencyRegressionCheck, 0, len(testEfficiencyPatterns))
	for _, pattern := range testEfficiencyPatterns {
		calibration, calibrated := summarizeTestEfficiencyPairs(control, pattern)
		observed, measured := summarizeTestEfficiencyPairs(candidate, pattern)
		check := testEfficiencyRegressionCheck{
			Pattern: pattern, BudgetPercent: budget,
			Status: "inconclusive", ControlPairs: calibrated, CandidatePairs: measured,
			Control: calibration, Candidate: observed,
		}
		if calibrated == repeats && repeats >= testEfficiencyMinimumPairs {
			// Use the largest absolute change observed in the same-build pairs.
			noise := max(math.Abs(calibration.ComputePercent.Min), math.Abs(calibration.ComputePercent.Max))
			check.NoisePercent = &noise
		}
		if check.NoisePercent == nil || measured != repeats {
			check.Reason = fmt.Sprintf("Need %d complete pairs in each group, with %d calibration pairs and %d candidate pairs available.", max(repeats, testEfficiencyMinimumPairs), calibrated, measured)
			checks = append(checks, check)
			continue
		}
		// Budgets apply to increases. Retain signed values in the report.
		minIncrease := max(0, observed.ComputePercent.Min) / 100
		maxIncrease := max(0, observed.ComputePercent.Max) / 100
		switch {
		case !testRateAtMost(minIncrease, max(budget, *check.NoisePercent)/100):
			check.Status = "regression"
		case testRateAtMost(maxIncrease, budget/100):
			check.Status = "within_budget"
		case !testRateAtMost(minIncrease, budget/100):
			check.Reason = "Compute exceeded the budget, with some changes inside the same-build variation."
		default:
			check.Reason = "Candidate pairs disagree about whether compute exceeded the budget."
		}
		checks = append(checks, check)
	}
	return checks
}

func summarizeTestEfficiencyPairs(pairs []testEfficiencyComparison, pattern string) (testEfficiencyDeltaSummary, int) {
	var compute, latency, wakes, errors []float64
	for _, pair := range pairs {
		if pair.Pattern != pattern || pair.Status != "available" || pair.ComputeChangePercent == nil ||
			pair.Baseline == nil || pair.Candidate == nil {
			continue
		}
		delta := *pair.ComputeChangePercent
		if math.IsNaN(delta) || math.IsInf(delta, 0) {
			continue
		}
		compute = append(compute, delta)
		latency = append(latency, float64(pair.Candidate.P95MS)-float64(pair.Baseline.P95MS))
		errors = append(errors, pair.Candidate.ServerErrorRatePercent-pair.Baseline.ServerErrorRatePercent)
		if before, after := pair.Baseline.WakesPer1000Requests, pair.Candidate.WakesPer1000Requests; before != nil && after != nil {
			wakes = append(wakes, *after-*before)
		}
	}
	summary := testEfficiencyDeltaSummary{
		ComputePercent:        testEfficiencyRange(compute),
		P95MS:                 testEfficiencyRange(latency),
		ServerErrorRatePoints: testEfficiencyRange(errors),
	}
	if len(wakes) == len(compute) {
		summary.WakesPer1000Requests = testEfficiencyRange(wakes)
	}
	return summary, len(compute)
}

func testEfficiencyRange(values []float64) *testEfficiencyDeltaRange {
	if len(values) == 0 {
		return nil
	}
	slices.Sort(values)
	lower, upper := (len(values)-1)/2, len(values)/2
	return &testEfficiencyDeltaRange{
		Median: values[lower]/2 + values[upper]/2,
		Min:    values[0], Max: values[len(values)-1],
	}
}

func (check testEfficiencyRegressionCheck) Summary() string {
	parts := []string{check.Pattern, strings.ReplaceAll(check.Status, "_", " "), fmt.Sprintf("budget %.3g%%", check.BudgetPercent)}
	if stats := check.Candidate.ComputePercent; stats != nil {
		parts = append(parts, fmt.Sprintf("compute median %+.3g%% (range %+.3g%% to %+.3g%%)", stats.Median, stats.Min, stats.Max))
	}
	if check.NoisePercent != nil {
		parts = append(parts, fmt.Sprintf("same-build variation %.3g%%", *check.NoisePercent))
	}
	if stats := check.Candidate.P95MS; stats != nil {
		parts = append(parts, fmt.Sprintf("p95 median %+.3g ms", stats.Median))
	}
	if check.Reason != "" {
		parts = append(parts, check.Reason)
	}
	return strings.Join(parts, " · ")
}
