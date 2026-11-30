package main

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestScenarioEfficiencyUsesEqualArrivalsWithBurstGap(t *testing.T) {
	gap := 75 * time.Second
	steady, burst := testEfficiencySchedule(0), testEfficiencySchedule(gap)
	if steady.plannedArrivals() != 30 || burst.plannedArrivals() != 30 {
		t.Fatal("both builds must schedule exactly 30 requests per pattern")
	}
	for i, at := range steady.ArrivalOffsets {
		want := time.Duration(i) * 500 * time.Millisecond
		if at != want {
			t.Fatalf("steady arrival %d at %s, want %s", i, at, want)
		}
		if i >= 15 {
			want += gap
		}
		if burst.ArrivalOffsets[i] != want {
			t.Fatalf("burst arrival %d at %s, want %s", i, burst.ArrivalOffsets[i], want)
		}
	}
	schedule := testLoadArrivalSchedule{offsets: burst.ArrivalOffsets, duration: burst.Duration, total: 30, next: 15}
	if arrival, drops, delay, done := schedule.due(8 * time.Second); arrival != 0 || drops != 0 || delay != 74500*time.Millisecond || done {
		t.Fatalf("scheduled a request in the idle gap: %d %d %s %v", arrival, drops, delay, done)
	}
	if arrival, drops, _, _ := schedule.due(83 * time.Second); arrival != 17 || drops != 1 {
		t.Fatalf("undelivered scheduled request was not counted as dropped: %d %d", arrival, drops)
	}
}

func TestScenarioEfficiencySameBuildAndHeavierCandidate(t *testing.T) {
	makeRun := func(compute float64, status string) testRunReceipt {
		return testRunReceipt{
			Attempt: 1, Status: "passed",
			Efficiency: []testEfficiencySample{
				{Pattern: "steady", Status: status, Measurements: &api.ReleaseEfficiencyMeasurements{
					ComputeGBSecondsPer1000Successes: compute, P95MS: 164, ServerErrorRatePercent: 1,
				}},
			},
		}
	}
	baseline := []testRunReceipt{makeRun(48, "available")}
	same := compareTestEfficiency(baseline, baseline)
	if same[0].ComputeChangePercent == nil || *same[0].ComputeChangePercent != 0 || same[1].Status != "inconclusive" {
		t.Fatalf("same-build control and missing burst: %+v", same)
	}
	heavier := compareTestEfficiency(baseline, []testRunReceipt{makeRun(61, "available")})
	if heavier[0].ComputeChangePercent == nil || math.Abs(*heavier[0].ComputeChangePercent-27.08333) > 0.001 {
		t.Fatalf("heavier candidate comparison: %+v", heavier)
	}
	uncertain := compareTestEfficiency(baseline, []testRunReceipt{makeRun(61, "metering_unavailable")})
	if uncertain[0].ComputeChangePercent != nil || uncertain[0].Status != "inconclusive" {
		t.Fatalf("incomplete evidence produced a delta: %+v", uncertain)
	}
	markdown := renderTestComparisonMarkdown(testReportComparison{Efficiency: heavier})
	if !strings.Contains(markdown, markdownComparisonText("48.00 → 61.00 GB-seconds/1k successes (+27.1%)")) ||
		!strings.Contains(markdown, "burst (attempt 1) · inconclusive") {
		t.Fatal("review report omitted the measurements or unavailable pattern")
	}
}

func TestScenarioEfficiencyRejectsWriteRequestsAndOtherWorkloads(t *testing.T) {
	scenario := testScenario{Requests: []testHTTPRequest{{Method: "GET", Path: "/probe"}}}
	if err := validateTestEfficiencyScenario(scenario); err != nil {
		t.Fatal(err)
	}
	scenario.Requests[0].Method = "POST"
	if err := validateTestEfficiencyScenario(scenario); err == nil {
		t.Fatal("accepted a write-method workload")
	}
	scenario.Requests = append(scenario.Requests, testHTTPRequest{Method: "GET", Path: "/other"})
	if err := validateTestEfficiencyScenario(scenario); err == nil {
		t.Fatal("accepted two routes on a single-arrival schedule")
	}
}
