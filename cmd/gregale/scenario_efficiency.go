package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	testEfficiencyArrivals  = 30
	testEfficiencyRate      = 2
	testEfficiencyMeterWait = 75 * time.Second
)

var testEfficiencyPatterns = []string{"steady", "burst"}

type testEfficiencySample struct {
	Pattern      string                             `json:"pattern"`
	Status       string                             `json:"status"`
	From         time.Time                          `json:"from,omitzero"`
	Until        time.Time                          `json:"until,omitzero"`
	IdleGapMS    int64                              `json:"idle_gap_ms,omitempty"`
	Load         *testLoadEvidence                  `json:"load,omitempty"`
	Measurements *api.ReleaseEfficiencyMeasurements `json:"measurements,omitempty"`
}

type testEfficiencyComparison struct {
	Pattern              string                             `json:"pattern"`
	Attempt              int                                `json:"attempt"`
	Status               string                             `json:"status"`
	Baseline             *api.ReleaseEfficiencyMeasurements `json:"baseline,omitempty"`
	Candidate            *api.ReleaseEfficiencyMeasurements `json:"candidate,omitempty"`
	ComputeChangePercent *float64                           `json:"compute_change_percent,omitempty"`
}

func validateTestEfficiencyScenario(scenario testScenario) error {
	if len(scenario.Services) != 0 || scenario.Chaos != nil || scenario.Load != nil || len(scenario.Steps) != 0 || len(scenario.Requests) != 1 {
		return errors.New("--efficiency needs one HTTP app and one declared request without staged steps or chaos")
	}
	step := scenario.Requests[0]
	if (step.Method != http.MethodGet && step.Method != http.MethodHead) || step.GRPC != nil ||
		step.As != "" || step.hasJSONBody() || len(step.Capture) != 0 || len(testHTTPDataFields(scenario)) != 0 {
		return errors.New("--efficiency requests must be GET or HEAD without bodies, consumers, captures or external data files")
	}
	return nil
}

func testEfficiencySchedule(idle time.Duration) testLoadConfig {
	offsets := make([]time.Duration, testEfficiencyArrivals)
	for index := range offsets {
		offsets[index] = time.Duration(index) * (time.Second / testEfficiencyRate)
		if index >= testEfficiencyArrivals/2 {
			offsets[index] += idle
		}
	}
	return testLoadConfig{
		ArrivalOffsets: offsets, Rate: testEfficiencyRate, VUs: 16,
		Duration:     time.Duration(testEfficiencyArrivals)*(time.Second/testEfficiencyRate) + idle,
		RequestLimit: testEfficiencyArrivals,
		ErrorRate:    1, ErrorRateExplicit: true,
	}
}

func runTestEfficiency(ctx context.Context, client *Client, scenario testScenario, receipt testRunReceipt, baseURL string) []testEfficiencySample {
	var samples []testEfficiencySample
	for _, pattern := range testEfficiencyPatterns {
		idle := time.Duration(0)
		if pattern == "burst" {
			idle = scenario.efficiencyIdleGap
		}
		samples = append(samples, runTestEfficiencySample(ctx, client, scenario, receipt, baseURL, pattern, idle))
	}
	return samples
}

func runTestEfficiencySample(ctx context.Context, client *Client, scenario testScenario, receipt testRunReceipt, baseURL, pattern string, idle time.Duration) testEfficiencySample {
	sample := testEfficiencySample{Pattern: pattern, Status: "incomplete_load", IdleGapMS: idle.Milliseconds()}
	if ctx.Err() != nil || client.ParkIfDeployment(ctx, receipt.AppSlug, receipt.DeploymentID) != nil {
		return sample
	}
	// Use full minute meter buckets. Parking and the previous profile's work
	// finish before the next measured window starts.
	now := time.Now().UTC()
	from := now.Add(5 * time.Second).Truncate(time.Minute).Add(time.Minute)
	cfg := testEfficiencySchedule(idle)
	length := cfg.Duration + testLoadDrainTimeout + 15*time.Second
	until := from.Add((length + time.Minute - 1).Truncate(time.Minute))
	sample.From, sample.Until = from, until
	if !waitTestLoad(ctx, time.Until(from)) {
		return sample
	}
	load, loadErr := runTestLoad(ctx, baseURL, receipt.RunID, nil, scenario.Requests, nil, &cfg)
	sample.Load = load
	if loadErr != nil || !time.Now().Before(until) || load == nil ||
		load.Arrival == nil || load.Arrival.Dropped != 0 || load.IterationsStarted != testEfficiencyArrivals ||
		load.Requests != cfg.RequestLimit || load.Statuses["0"] != 0 {
		return sample
	}
	var successes int64
	for code, count := range load.Statuses {
		status, _ := strconv.Atoi(code)
		if status >= 200 && status < 300 {
			successes += int64(count)
		}
	}
	if successes == 0 {
		return sample
	}
	sample.Status = "metering_unavailable"
	if !waitTestLoad(ctx, time.Until(until)) {
		return sample
	}
	meterCtx, cancel := context.WithTimeout(ctx, testEfficiencyMeterWait)
	defer cancel()
	for meterCtx.Err() == nil {
		evidence, err := client.ScenarioEfficiency(meterCtx, receipt.RunID, scenario.Project, receipt.DeploymentID, from, until)
		if err != nil {
			return sample
		}
		switch evidence.Status {
		case "available":
			if evidence.Requests == int64(load.Requests) && evidence.Successes == successes && evidence.Metrics != nil {
				sample.Status, sample.Measurements = "available", evidence.Metrics
				return sample
			}
			if evidence.Requests >= int64(load.Requests) {
				sample.Status = "traffic_unavailable"
				return sample
			}
		case "pending":
		default:
			sample.Status = evidence.Status
			return sample
		}
		if !waitTestLoad(meterCtx, 3*time.Second) {
			break
		}
	}
	return sample
}

func compareTestEfficiency(before, after []testRunReceipt) []testEfficiencyComparison {
	baseline := make(map[int]testRunReceipt, len(before))
	for _, run := range before {
		baseline[run.Attempt] = run
	}
	var out []testEfficiencyComparison
	for _, run := range after {
		prior := baseline[run.Attempt]
		for _, pattern := range testEfficiencyPatterns {
			row := testEfficiencyComparison{Pattern: pattern, Attempt: run.Attempt, Status: "inconclusive"}
			base, current := testEfficiencyPattern(prior, pattern), testEfficiencyPattern(run, pattern)
			if base != nil && current != nil {
				row.Baseline, row.Candidate = base.Measurements, current.Measurements
				if prior.Status == "passed" && run.Status == "passed" && base.Status == "available" && current.Status == "available" &&
					row.Baseline != nil && row.Candidate != nil && base.IdleGapMS == current.IdleGapMS &&
					row.Baseline.ComputeGBSecondsPer1000Successes > 0 {
					change := 100 * (row.Candidate.ComputeGBSecondsPer1000Successes/row.Baseline.ComputeGBSecondsPer1000Successes - 1)
					row.Status, row.ComputeChangePercent = "available", &change
				}
			}
			out = append(out, row)
		}
	}
	return out
}

func testEfficiencyPattern(run testRunReceipt, pattern string) *testEfficiencySample {
	for i := range run.Efficiency {
		if run.Efficiency[i].Pattern == pattern {
			return &run.Efficiency[i]
		}
	}
	return nil
}

func (row testEfficiencyComparison) Summary() string {
	if row.ComputeChangePercent == nil || row.Baseline == nil || row.Candidate == nil {
		return row.Status
	}
	wakes := func(m *api.ReleaseEfficiencyMeasurements) string {
		if m.WakesPer1000Requests == nil {
			return "unavailable"
		}
		return strconv.FormatFloat(*m.WakesPer1000Requests, 'f', 1, 64)
	}
	return strings.Join([]string{
		fmt.Sprintf("compute %.2f → %.2f GB-seconds/1k successes (%+.1f%%)", row.Baseline.ComputeGBSecondsPer1000Successes, row.Candidate.ComputeGBSecondsPer1000Successes, *row.ComputeChangePercent),
		fmt.Sprintf("wakes %s → %s/1k requests", wakes(row.Baseline), wakes(row.Candidate)),
		fmt.Sprintf("p95 %d → %d ms", row.Baseline.P95MS, row.Candidate.P95MS),
		fmt.Sprintf("5xx %.2f%% → %.2f%%", row.Baseline.ServerErrorRatePercent, row.Candidate.ServerErrorRatePercent),
	}, " · ")
}

func printTestEfficiency(out io.Writer, comparisons []testEfficiencyComparison) {
	if len(comparisons) == 0 {
		return
	}
	_, _ = fmt.Fprintln(out, "Release efficiency under the same staging load")
	for _, row := range comparisons {
		_, _ = fmt.Fprintf(out, "  %s (attempt %d) · %s\n", row.Pattern, row.Attempt, row.Summary())
	}
}
