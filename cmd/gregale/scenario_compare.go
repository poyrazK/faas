package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/onebox-faas/faas/pkg/actioncompare"
	"github.com/onebox-faas/faas/pkg/behaviorcompare"
	"github.com/onebox-faas/faas/pkg/rehearsalobj"
	"github.com/onebox-faas/faas/pkg/rehearsalpg"
)

type testReportComparison struct {
	Efficiency           []testEfficiencyComparison      `json:"efficiency,omitempty"`
	EfficiencyRegression []testEfficiencyRegressionCheck `json:"efficiency_regression,omitempty"`
	Rehearsal            *testRehearsalIdentity          `json:"rehearsal,omitempty"`
	BehaviorStatus       string                          `json:"behavior_status,omitempty"`
	ActionStatus         string                          `json:"action_status,omitempty"`
	ObjectStatus         string                          `json:"object_status,omitempty"`
	PostgresStatus       string                          `json:"postgres_status,omitempty"`
	Before               string                          `json:"before"`
	After                string                          `json:"after"`
	Summary              testReportComparisonStats       `json:"summary"`
	Runs                 []testRunComparison             `json:"runs"`
	Gate                 *testComparisonGate             `json:"gate,omitempty"`
}

type testReportComparisonStats struct {
	Matched       int `json:"matched"`
	Added         int `json:"added"`
	Removed       int `json:"removed"`
	StatusChanged int `json:"status_changed"`
}

type testRunComparison struct {
	Objects              *rehearsalobj.Comparison    `json:"objects,omitempty"`
	Postgres             *rehearsalpg.Comparison     `json:"postgres,omitempty"`
	Behavior             *behaviorcompare.Comparison `json:"behavior,omitempty"`
	Actions              *actioncompare.Comparison   `json:"actions,omitempty"`
	Key                  string                      `json:"key"`
	Scenario             string                      `json:"scenario"`
	Engine               string                      `json:"engine"`
	Profile              string                      `json:"profile"`
	Case                 string                      `json:"case,omitempty"`
	Attempt              int                         `json:"attempt"`
	Change               string                      `json:"change"`
	BeforeStatus         string                      `json:"before_status,omitempty"`
	AfterStatus          string                      `json:"after_status,omitempty"`
	BeforeBaselineStatus string                      `json:"before_baseline_status,omitempty"`
	AfterBaselineStatus  string                      `json:"after_baseline_status,omitempty"`
	BeforeLoadStatus     string                      `json:"before_load_status,omitempty"`
	AfterLoadStatus      string                      `json:"after_load_status,omitempty"`
	BeforeError          string                      `json:"before_error,omitempty"`
	AfterError           string                      `json:"after_error,omitempty"`
	BeforeCleanupError   string                      `json:"before_cleanup_error,omitempty"`
	AfterCleanupError    string                      `json:"after_cleanup_error,omitempty"`
	BeforeWorkload       *testLoadWorkload           `json:"before_workload,omitempty"`
	AfterWorkload        *testLoadWorkload           `json:"after_workload,omitempty"`
	WorkloadChanged      bool                        `json:"workload_changed,omitempty"`
	Metrics              []testMetricDelta           `json:"metrics,omitempty"`
	Steps                []testStepComparison        `json:"steps,omitempty"`
}

type testMetricDelta struct {
	Name         string   `json:"name"`
	Unit         string   `json:"unit,omitempty"`
	Before       *float64 `json:"before,omitempty"`
	After        *float64 `json:"after,omitempty"`
	Delta        *float64 `json:"delta,omitempty"`
	DeltaPercent *float64 `json:"delta_percent,omitempty"`
}

type testStepComparison struct {
	Kind         string            `json:"kind"`
	Name         string            `json:"name"`
	BeforeStatus string            `json:"before_status,omitempty"`
	AfterStatus  string            `json:"after_status,omitempty"`
	Metrics      []testMetricDelta `json:"metrics,omitempty"`
}

type testComparisonKey struct {
	Scenario string
	Engine   string
	Profile  string
	Case     string
	Attempt  int
}

func cmdTestCompare(args []string) int {
	parseArgs := make([]string, 0, len(args))
	var pathFlagArgs []string
	pathFlagsSeen := make(map[string]bool)
	pendingPathFlag := ""
	for _, argument := range args {
		if pendingPathFlag != "" {
			if strings.HasPrefix(argument, "--") {
				return printErr("Invalid comparison options", fmt.Errorf("--%s needs a path", pendingPathFlag))
			}
			pathFlagArgs = append(pathFlagArgs, argument)
			pendingPathFlag = ""
			continue
		}
		matchedPathFlag := false
		for _, name := range []string{"html", "budget", "markdown"} {
			flagName := "--" + name
			if argument != flagName && !strings.HasPrefix(argument, flagName+"=") {
				continue
			}
			if pathFlagsSeen[name] {
				return printErr("Invalid comparison options", fmt.Errorf("--%s may be supplied once", name))
			}
			pathFlagsSeen[name] = true
			pathFlagArgs = append(pathFlagArgs, argument)
			if argument == flagName {
				pendingPathFlag = name
			}
			matchedPathFlag = true
			break
		}
		if argument == "--github-summary" || strings.HasPrefix(argument, "--github-summary=") {
			if pathFlagsSeen["github-summary"] {
				return printErr("Invalid comparison options", errors.New("--github-summary may be supplied once"))
			}
			pathFlagsSeen["github-summary"] = true
			pathFlagArgs = append(pathFlagArgs, argument)
			matchedPathFlag = true
		}
		if matchedPathFlag {
			continue
		}
		parseArgs = append(parseArgs, argument)
	}
	if pendingPathFlag != "" {
		return printErr("Invalid comparison options", fmt.Errorf("--%s needs a path", pendingPathFlag))
	}
	fs := newFlagSet("test compare", flag.ContinueOnError)
	htmlPath := fs.String("html", "", "write a standalone HTML comparison report")
	budgetPath := fs.String("budget", "", "apply comparison budgets from a YAML file")
	markdownPath := fs.String("markdown", "", "write a Markdown comparison summary")
	githubSummary := fs.Bool("github-summary", false, "append the comparison summary to GITHUB_STEP_SUMMARY")
	if err := fs.Parse(append(pathFlagArgs, parseArgs...)); err != nil {
		return 1
	}
	if pathFlagsSeen["html"] && *htmlPath == "" {
		return printErr("Invalid comparison report path", fmt.Errorf("--html needs a non-empty path"))
	}
	if pathFlagsSeen["budget"] && *budgetPath == "" {
		return printErr("Invalid comparison budget path", fmt.Errorf("--budget needs a non-empty path"))
	}
	if pathFlagsSeen["markdown"] && *markdownPath == "" {
		return printErr("Invalid comparison Markdown path", fmt.Errorf("--markdown needs a non-empty path"))
	}
	summaryPath := ""
	if *githubSummary {
		summaryPath = strings.TrimSpace(os.Getenv("GITHUB_STEP_SUMMARY"))
		if summaryPath == "" {
			return printErr("Invalid GitHub Actions summary", fmt.Errorf("--github-summary requires GITHUB_STEP_SUMMARY to be set"))
		}
	}
	if fs.NArg() != 2 {
		PrintUsage(osStderr, "usage: gregale test compare <before.json> <after.json> [--budget PATH] [--html PATH] [--markdown PATH] [--github-summary]", "test")
		return 1
	}
	beforePath, afterPath := fs.Arg(0), fs.Arg(1)
	outputs := []struct{ name, path string }{
		{"HTML", *htmlPath}, {"Markdown", *markdownPath}, {"GitHub Actions summary", summaryPath},
	}
	outputPaths := make([]string, 0, len(outputs))
	for _, output := range outputs {
		outputPaths = append(outputPaths, output.path)
	}
	if err := validateDistinctTestReportPaths(outputPaths...); err != nil {
		return printErr("Invalid comparison output path", err)
	}
	inputs := []string{beforePath, afterPath}
	if *budgetPath != "" {
		inputs = append(inputs, *budgetPath)
	}
	for _, output := range outputs {
		for _, input := range inputs {
			aliases, err := testReportPathAliases(output.path, input)
			if err != nil {
				return printErr("Invalid comparison output path", err)
			}
			if aliases {
				return printErr("Invalid comparison output path", fmt.Errorf("%s output %q must not overwrite input file %q", output.name, output.path, input))
			}
		}
	}
	before, _, err := readTestBaselineReport(beforePath, nil)
	if err != nil {
		return printErr("Could not read earlier test report", &exitErr{msg: err.Error(), code: 1})
	}
	after, _, err := readTestBaselineReport(afterPath, nil)
	if err != nil {
		return printErr("Could not read later test report", &exitErr{msg: err.Error(), code: 1})
	}
	comparison, err := compareTestReports(filepath.Base(beforePath), filepath.Base(afterPath), before, after)
	if err != nil {
		return printErr("Could not compare test reports", &exitErr{msg: err.Error(), code: 1})
	}
	if *budgetPath != "" {
		budget, err := readTestComparisonBudget(*budgetPath)
		if err != nil {
			return printErr("Invalid comparison budget", err)
		}
		gate, err := evaluateTestComparisonBudget(comparison, before, after, budget)
		if err != nil {
			return printErr("Could not evaluate comparison budget", err)
		}
		comparison.Gate = &gate
	}
	outputErr := writeTestComparisonReports(comparison, *htmlPath, *markdownPath, summaryPath)
	if jsonOutput {
		if err := writeJSON(comparison); err != nil {
			outputErr = errors.Join(outputErr, fmt.Errorf("JSON stdout: %w", err))
		}
	} else {
		printTestReportComparison(osStdout, comparison)
		if *htmlPath != "" && outputErr == nil {
			_, _ = fmt.Fprintf(osStdout, "HTML report: %s\n", *htmlPath)
		}
		if *markdownPath != "" && outputErr == nil {
			_, _ = fmt.Fprintf(osStdout, "Markdown summary: %s\n", *markdownPath)
		}
		if summaryPath != "" && outputErr == nil {
			_, _ = fmt.Fprintln(osStdout, "GitHub Actions job summary updated")
		}
	}
	if outputErr != nil {
		return printErr("Could not save comparison reports", &exitErr{msg: outputErr.Error(), code: 1})
	}
	if comparison.Gate != nil && comparison.Gate.Status != "passed" {
		return 1
	}
	if comparison.BehaviorStatus != "" && comparison.BehaviorStatus != "passed" {
		return 1
	}
	if comparison.ActionStatus != "" && comparison.ActionStatus != "passed" {
		return 1
	}
	if comparison.ObjectStatus != "" && comparison.ObjectStatus != "passed" {
		return 1
	}
	if comparison.PostgresStatus != "" && comparison.PostgresStatus != "passed" {
		return 1
	}
	return 0
}

func writeTestComparisonReports(comparison testReportComparison, htmlPath, markdownPath, summaryPath string) error {
	var outputErrors []error
	for _, output := range []struct {
		name, path string
		write      func(string, testReportComparison) error
	}{
		{"HTML report", htmlPath, writeTestComparisonHTML},
		{"Markdown report", markdownPath, writeTestComparisonMarkdown},
		{"GitHub Actions summary", summaryPath, appendTestComparisonGitHubSummary},
	} {
		if output.path != "" {
			if err := output.write(output.path, comparison); err != nil {
				outputErrors = append(outputErrors, fmt.Errorf("%s: %w", output.name, err))
			}
		}
	}
	return errors.Join(outputErrors...)
}

func compareTestReports(beforeName, afterName string, before, after []testRunReceipt) (testReportComparison, error) {
	beforeIndex, err := indexTestComparisonReceipts(before, "earlier")
	if err != nil {
		return testReportComparison{}, err
	}
	afterIndex, err := indexTestComparisonReceipts(after, "later")
	if err != nil {
		return testReportComparison{}, err
	}
	keys := make([]testComparisonKey, 0, len(beforeIndex)+len(afterIndex))
	seen := make(map[testComparisonKey]bool, len(beforeIndex)+len(afterIndex))
	for key := range beforeIndex {
		keys = append(keys, key)
		seen[key] = true
	}
	for key := range afterIndex {
		if !seen[key] {
			keys = append(keys, key)
		}
	}
	sort.Slice(keys, func(i, j int) bool { return testComparisonKeyString(keys[i]) < testComparisonKeyString(keys[j]) })
	comparison := testReportComparison{Before: beforeName, After: afterName}
	for _, key := range keys {
		oldReceipt, hasBefore := beforeIndex[key]
		newReceipt, hasAfter := afterIndex[key]
		run := testRunComparison{
			Key: testComparisonKeyString(key), Scenario: key.Scenario, Engine: key.Engine,
			Profile: key.Profile, Case: key.Case, Attempt: key.Attempt,
		}
		switch {
		case hasBefore && hasAfter:
			run.Change = "matched"
			run.BeforeStatus, run.AfterStatus = oldReceipt.Status, newReceipt.Status
			run.BeforeError, run.AfterError = oldReceipt.Error, newReceipt.Error
			run.BeforeCleanupError, run.AfterCleanupError = oldReceipt.CleanupError, newReceipt.CleanupError
			run.setWorkloadIdentities(oldReceipt.Load, newReceipt.Load)
			if oldReceipt.Baseline != nil {
				run.BeforeBaselineStatus = oldReceipt.Baseline.Status
			}
			if newReceipt.Baseline != nil {
				run.AfterBaselineStatus = newReceipt.Baseline.Status
			}
			if oldReceipt.Status != newReceipt.Status {
				comparison.Summary.StatusChanged++
			}
			run.Metrics = append(run.Metrics, makeTestMetricDelta("duration_ms", "ms", float64(oldReceipt.DurationMS), float64(newReceipt.DurationMS)))
			run.Steps = compareTestReceiptPhases(oldReceipt.Phases, newReceipt.Phases)
			run.Steps = append(run.Steps, compareTestHTTPRequestSteps(oldReceipt.Requests, newReceipt.Requests)...)
			run.setLoadStatuses(oldReceipt.Load, newReceipt.Load)
			loadMetrics, loadSteps := compareTestLoad(oldReceipt.Load, newReceipt.Load)
			run.Metrics = append(run.Metrics, loadMetrics...)
			run.Steps = append(run.Steps, loadSteps...)
			comparison.Summary.Matched++
		case hasAfter:
			run.Change = "added"
			run.AfterStatus = newReceipt.Status
			run.AfterError, run.AfterCleanupError = newReceipt.Error, newReceipt.CleanupError
			run.setWorkloadIdentities(nil, newReceipt.Load)
			run.Metrics = append(run.Metrics, oneSidedTestMetricDelta("duration_ms", "ms", float64(newReceipt.DurationMS), false))
			run.Steps = compareTestReceiptPhases(nil, newReceipt.Phases)
			run.Steps = append(run.Steps, compareTestHTTPRequestSteps(nil, newReceipt.Requests)...)
			run.setLoadStatuses(nil, newReceipt.Load)
			loadMetrics, loadSteps := compareTestLoad(nil, newReceipt.Load)
			run.Metrics = append(run.Metrics, loadMetrics...)
			run.Steps = append(run.Steps, loadSteps...)
			if newReceipt.Baseline != nil {
				run.AfterBaselineStatus = newReceipt.Baseline.Status
			}
			if newReceipt.Load != nil {
				run.AfterLoadStatus = newReceipt.Load.Status
			}
			comparison.Summary.Added++
		default:
			run.Change = "removed"
			run.BeforeStatus = oldReceipt.Status
			run.BeforeError, run.BeforeCleanupError = oldReceipt.Error, oldReceipt.CleanupError
			run.setWorkloadIdentities(oldReceipt.Load, nil)
			run.Metrics = append(run.Metrics, oneSidedTestMetricDelta("duration_ms", "ms", float64(oldReceipt.DurationMS), true))
			run.Steps = compareTestReceiptPhases(oldReceipt.Phases, nil)
			run.Steps = append(run.Steps, compareTestHTTPRequestSteps(oldReceipt.Requests, nil)...)
			run.setLoadStatuses(oldReceipt.Load, nil)
			loadMetrics, loadSteps := compareTestLoad(oldReceipt.Load, nil)
			run.Metrics = append(run.Metrics, loadMetrics...)
			run.Steps = append(run.Steps, loadSteps...)
			if oldReceipt.Baseline != nil {
				run.BeforeBaselineStatus = oldReceipt.Baseline.Status
			}
			if oldReceipt.Load != nil {
				run.BeforeLoadStatus = oldReceipt.Load.Status
			}
			comparison.Summary.Removed++
		}
		run.Behavior = compareTestBehavior(oldReceipt, newReceipt)
		run.Actions = compareTestActions(oldReceipt, newReceipt)
		run.Objects = compareTestObjects(oldReceipt, newReceipt)
		run.Postgres = compareTestPostgres(oldReceipt, newReceipt)
		comparison.Runs = append(comparison.Runs, run)
	}
	comparison.BehaviorStatus = testBehaviorComparisonStatus(comparison.Runs)
	comparison.ActionStatus = testActionComparisonStatus(comparison.Runs)
	comparison.ObjectStatus = testObjectComparisonStatus(comparison.Runs)
	comparison.PostgresStatus = testPostgresComparisonStatus(comparison.Runs)
	return comparison, nil
}
func (run *testRunComparison) setLoadStatuses(before, after *testLoadEvidence) {
	if before != nil {
		run.BeforeLoadStatus = before.Status
	}
	if after != nil {
		run.AfterLoadStatus = after.Status
	}
}

func (run *testRunComparison) setWorkloadIdentities(before, after *testLoadEvidence) {
	if before != nil && before.Workload != nil {
		workload := *before.Workload
		run.BeforeWorkload = &workload
	}
	if after != nil && after.Workload != nil {
		workload := *after.Workload
		run.AfterWorkload = &workload
	}
	if run.BeforeWorkload != nil && run.AfterWorkload != nil {
		run.WorkloadChanged = run.BeforeWorkload.SHA256 != run.AfterWorkload.SHA256 || run.BeforeWorkload.Label != run.AfterWorkload.Label
	}
}

func indexTestComparisonReceipts(receipts []testRunReceipt, label string) (map[testComparisonKey]testRunReceipt, error) {
	if len(receipts) == 0 {
		return nil, fmt.Errorf("%s report contains no runs", label)
	}
	index := make(map[testComparisonKey]testRunReceipt, len(receipts))
	for _, receipt := range receipts {
		if strings.TrimSpace(receipt.Scenario) == "" || strings.TrimSpace(receipt.Engine) == "" || strings.TrimSpace(receipt.Profile) == "" || receipt.Attempt < 1 {
			return nil, fmt.Errorf("%s report contains a run without scenario, engine, profile, or valid attempt identity", label)
		}
		key := testComparisonKey{receipt.Scenario, receipt.Engine, receipt.Profile, receipt.Case, receipt.Attempt}
		if _, exists := index[key]; exists {
			return nil, fmt.Errorf("%s report contains duplicate run %s", label, testComparisonKeyString(key))
		}
		index[key] = receipt
	}
	return index, nil
}

func testComparisonKeyString(key testComparisonKey) string {
	name := fmt.Sprintf("%s/%s/%s", key.Scenario, key.Engine, key.Profile)
	if key.Case != "" {
		name += "/" + key.Case
	}
	return fmt.Sprintf("%s#%d", name, key.Attempt)
}

func makeTestMetricDelta(name, unit string, before, after float64) testMetricDelta {
	delta := after - before
	metric := testMetricDelta{Name: name, Unit: unit, Before: &before, After: &after, Delta: &delta}
	if before != 0 {
		percent := ((after - before) / before) * 100
		metric.DeltaPercent = &percent
	}
	return metric
}

func oneSidedTestMetricDelta(name, unit string, value float64, before bool) testMetricDelta {
	metric := testMetricDelta{Name: name, Unit: unit}
	if before {
		metric.Before = &value
	} else {
		metric.After = &value
	}
	return metric
}

func compareTestReceiptPhases(before, after []testPhaseEvidence) []testStepComparison {
	return compareNamedTestSteps("phase", before, after,
		func(value testPhaseEvidence) string { return value.Name },
		func(value testPhaseEvidence) string { return value.Status },
		func(value testPhaseEvidence) []testMetricDelta {
			return []testMetricDelta{oneSidedTestMetricDelta("duration_ms", "ms", float64(value.DurationMS), true)}
		},
		func(value testPhaseEvidence) []testMetricDelta {
			return []testMetricDelta{oneSidedTestMetricDelta("duration_ms", "ms", float64(value.DurationMS), false)}
		},
		func(old, current testPhaseEvidence) []testMetricDelta {
			return []testMetricDelta{makeTestMetricDelta("duration_ms", "ms", float64(old.DurationMS), float64(current.DurationMS))}
		})
}

func compareTestHTTPRequestSteps(before, after []testHTTPRequestEvidence) []testStepComparison {
	return compareNamedTestSteps("http", before, after,
		func(value testHTTPRequestEvidence) string { return value.Name },
		func(value testHTTPRequestEvidence) string {
			if value.Passed {
				return "passed"
			}
			return "failed"
		},
		func(value testHTTPRequestEvidence) []testMetricDelta {
			return []testMetricDelta{oneSidedTestMetricDelta("duration_ms", "ms", float64(value.DurationMS), true)}
		},
		func(value testHTTPRequestEvidence) []testMetricDelta {
			return []testMetricDelta{oneSidedTestMetricDelta("duration_ms", "ms", float64(value.DurationMS), false)}
		},
		func(old, current testHTTPRequestEvidence) []testMetricDelta {
			return []testMetricDelta{makeTestMetricDelta("duration_ms", "ms", float64(old.DurationMS), float64(current.DurationMS))}
		})
}

func compareNamedTestSteps[T any](kind string, before, after []T, name func(T) string, status func(T) string,
	beforeOnly, afterOnly func(T) []testMetricDelta, matched func(T, T) []testMetricDelta) []testStepComparison {
	oldByName := make(map[string]T, len(before))
	newByName := make(map[string]T, len(after))
	for _, item := range before {
		oldByName[name(item)] = item
	}
	for _, item := range after {
		newByName[name(item)] = item
	}
	names := make([]string, 0, len(oldByName)+len(newByName))
	seen := make(map[string]bool, len(oldByName)+len(newByName))
	for key := range oldByName {
		names, seen[key] = append(names, key), true
	}
	for key := range newByName {
		if !seen[key] {
			names = append(names, key)
		}
	}
	sort.Strings(names)
	steps := make([]testStepComparison, 0, len(names))
	for _, stepName := range names {
		old, hasBefore := oldByName[stepName]
		current, hasAfter := newByName[stepName]
		step := testStepComparison{Kind: kind, Name: stepName}
		switch {
		case hasBefore && hasAfter:
			step.BeforeStatus, step.AfterStatus = status(old), status(current)
			step.Metrics = matched(old, current)
		case hasBefore:
			step.BeforeStatus, step.Metrics = status(old), beforeOnly(old)
		default:
			step.AfterStatus, step.Metrics = status(current), afterOnly(current)
		}
		steps = append(steps, step)
	}
	return steps
}

func compareTestLoad(before, after *testLoadEvidence) ([]testMetricDelta, []testStepComparison) {
	var metrics []testMetricDelta
	if before != nil && after != nil {
		metrics = append(metrics,
			makeTestMetricDelta("iterations_started", "journeys", float64(before.IterationsStarted), float64(after.IterationsStarted)),
			makeTestMetricDelta("iterations_completed", "journeys", float64(before.IterationsCompleted), float64(after.IterationsCompleted)),
			makeTestMetricDelta("iterations_failed", "journeys", float64(before.IterationsFailed), float64(after.IterationsFailed)),
			makeTestMetricDelta("requests", "requests", float64(before.Requests), float64(after.Requests)),
			makeTestMetricDelta("failures", "requests", float64(before.Failures), float64(after.Failures)),
			makeTestMetricDelta("error_rate", "%", before.ErrorRate*100, after.ErrorRate*100),
			makeTestMetricDelta("requests_per_second", "req/s", before.RequestsPerSecond, after.RequestsPerSecond),
			makeTestMetricDelta("p50_latency", "ms", before.Latency.P50MS, after.Latency.P50MS),
			makeTestMetricDelta("p95_latency", "ms", before.Latency.P95MS, after.Latency.P95MS),
			makeTestMetricDelta("p99_latency", "ms", before.Latency.P99MS, after.Latency.P99MS),
		)
		if before.Arrival != nil && after.Arrival != nil {
			metrics = append(metrics,
				makeTestMetricDelta("arrival_target", "journeys/s", float64(before.Arrival.TargetRate), float64(after.Arrival.TargetRate)),
				makeTestMetricDelta("arrivals_scheduled", "journeys", float64(before.Arrival.Scheduled), float64(after.Arrival.Scheduled)),
				makeTestMetricDelta("arrivals_dropped", "journeys", float64(before.Arrival.Dropped), float64(after.Arrival.Dropped)),
			)
		}
	} else if before != nil {
		metrics = oneSidedTestLoadMetrics(before, true)
	} else if after != nil {
		metrics = oneSidedTestLoadMetrics(after, false)
	}
	steps := compareNamedTestSteps("load", testLoadSteps(before), testLoadSteps(after),
		func(value testLoadStepEvidence) string { return value.Name },
		func(value testLoadStepEvidence) string { return "recorded" },
		func(value testLoadStepEvidence) []testMetricDelta { return testLoadStepMetrics(value, false) },
		func(value testLoadStepEvidence) []testMetricDelta { return testLoadStepMetrics(value, true) },
		func(old, current testLoadStepEvidence) []testMetricDelta {
			return []testMetricDelta{
				makeTestMetricDelta("requests", "requests", float64(old.Requests), float64(current.Requests)),
				makeTestMetricDelta("failures", "requests", float64(old.Failures), float64(current.Failures)),
				makeTestMetricDelta("error_rate", "%", old.ErrorRate*100, current.ErrorRate*100),
				makeTestMetricDelta("p50_latency", "ms", old.Latency.P50MS, current.Latency.P50MS),
				makeTestMetricDelta("p95_latency", "ms", old.Latency.P95MS, current.Latency.P95MS),
				makeTestMetricDelta("p99_latency", "ms", old.Latency.P99MS, current.Latency.P99MS),
			}
		})
	return metrics, steps
}

type testNamedMetricValue struct {
	name  string
	unit  string
	value float64
}

func oneSidedTestLoadMetrics(load *testLoadEvidence, before bool) []testMetricDelta {
	values := []testNamedMetricValue{
		{"iterations_started", "journeys", float64(load.IterationsStarted)},
		{"iterations_completed", "journeys", float64(load.IterationsCompleted)},
		{"iterations_failed", "journeys", float64(load.IterationsFailed)},
		{"requests", "requests", float64(load.Requests)},
		{"failures", "requests", float64(load.Failures)},
		{"error_rate", "%", load.ErrorRate * 100},
		{"requests_per_second", "req/s", load.RequestsPerSecond},
		{"p50_latency", "ms", load.Latency.P50MS},
		{"p95_latency", "ms", load.Latency.P95MS},
		{"p99_latency", "ms", load.Latency.P99MS},
	}
	if load.Arrival != nil {
		values = append(values,
			testNamedMetricValue{"arrival_target", "journeys/s", float64(load.Arrival.TargetRate)},
			testNamedMetricValue{"arrivals_scheduled", "journeys", float64(load.Arrival.Scheduled)},
			testNamedMetricValue{"arrivals_dropped", "journeys", float64(load.Arrival.Dropped)},
		)
	}
	metrics := make([]testMetricDelta, 0, len(values))
	for _, value := range values {
		metrics = append(metrics, oneSidedTestMetricDelta(value.name, value.unit, value.value, before))
	}
	return metrics
}

func testLoadSteps(load *testLoadEvidence) []testLoadStepEvidence {
	if load == nil {
		return nil
	}
	return load.Steps
}

func testLoadStepMetrics(step testLoadStepEvidence, after bool) []testMetricDelta {
	return []testMetricDelta{
		oneSidedTestMetricDelta("requests", "requests", float64(step.Requests), !after),
		oneSidedTestMetricDelta("failures", "requests", float64(step.Failures), !after),
		oneSidedTestMetricDelta("error_rate", "%", step.ErrorRate*100, !after),
		oneSidedTestMetricDelta("p50_latency", "ms", step.Latency.P50MS, !after),
		oneSidedTestMetricDelta("p95_latency", "ms", step.Latency.P95MS, !after),
		oneSidedTestMetricDelta("p99_latency", "ms", step.Latency.P99MS, !after),
	}
}

func printTestReportComparison(out io.Writer, comparison testReportComparison) {
	printTestEfficiency(out, comparison.Efficiency)
	if len(comparison.EfficiencyRegression) != 0 {
		_, _ = fmt.Fprintln(out, "Advisory compute regression check")
		for _, check := range comparison.EfficiencyRegression {
			_, _ = fmt.Fprintln(out, "  "+check.Summary())
		}
	}
	if r := comparison.Rehearsal; r != nil {
		_, _ = fmt.Fprintf(out, "Rehearsal %s: %s\n  baseline %s\n  candidate %s\n  trusted manifest %s\n", r.ID, r.Status, r.Baseline.Commit, r.Candidate.Commit, r.ManifestSHA256)
		if r.Error != "" || r.CleanupError != "" {
			_, _ = fmt.Fprintf(out, "  %s\n", strings.TrimSpace(r.Error+" "+r.CleanupError))
		}
	}
	_, _ = fmt.Fprintf(out, "Compare %s → %s\n", comparison.Before, comparison.After)
	_, _ = fmt.Fprintf(out, "%d matched · %d added · %d removed · %d status changes\n",
		comparison.Summary.Matched, comparison.Summary.Added, comparison.Summary.Removed, comparison.Summary.StatusChanged)
	if comparison.BehaviorStatus != "" {
		_, _ = fmt.Fprintf(out, "Behavior comparison: %s (application-reported observations)\n", strings.ToUpper(comparison.BehaviorStatus))
	}
	if comparison.ActionStatus != "" {
		_, _ = fmt.Fprintf(out, "%s: %s (platform-captured evidence)\n", testReportActionLabel(comparison.Runs), strings.ToUpper(comparison.ActionStatus))
	}
	if comparison.Gate == nil {
		_, _ = fmt.Fprintln(out, "This is a report diff; metric changes are informational.")
	} else {
		_, _ = fmt.Fprintf(out, "Regression budget gate: %s (%d passed, %d failed, %d inconclusive)\n",
			strings.ToUpper(comparison.Gate.Status), comparison.Gate.Passed, comparison.Gate.Failed, comparison.Gate.Inconclusive)
		for _, check := range comparison.Gate.Checks {
			line := fmt.Sprintf("  %-13s %-40s %-28s", strings.ToUpper(check.Status), check.Run, check.Metric)
			if check.Before != nil && check.After != nil {
				line += fmt.Sprintf(" %.3f → %.3f %s", *check.Before, *check.After, check.Unit)
				if check.Limit != nil {
					line += fmt.Sprintf(" (limit %.3f)", *check.Limit)
				}
			}
			if check.BeforeRuns > 0 || check.AfterRuns > 0 {
				line += fmt.Sprintf(" (%d → %d runs", check.BeforeRuns, check.AfterRuns)
				if check.BeforeSpread != nil && check.AfterSpread != nil {
					line += fmt.Sprintf("; spread %.2f → %.2f %s", *check.BeforeSpread, *check.AfterSpread, check.SpreadUnit)
				}
				line += ")"
			}
			if check.Reason != "" {
				line += " · " + check.Reason
			}
			_, _ = fmt.Fprintln(out, line)
		}
	}
	for _, run := range comparison.Runs {
		beforeStatus, afterStatus := run.BeforeStatus, run.AfterStatus
		if beforeStatus == "" {
			beforeStatus = "—"
		}
		if afterStatus == "" {
			afterStatus = "—"
		}
		_, _ = fmt.Fprintf(out, "\n%s  %s → %s\n", run.Key, beforeStatus, afterStatus)
		printTestBehaviorComparison(out, run.Behavior)
		printTestActionComparison(out, run.Actions)
		printTestPostgresComparison(out, run.Postgres)
		printTestObjectComparison(out, run.Objects)
		if run.WorkloadChanged {
			_, _ = fmt.Fprintln(out, "  load workload identity changed; compare the load metrics cautiously")
		}
		if run.BeforeError != "" {
			_, _ = fmt.Fprintf(out, "  earlier error: %s\n", run.BeforeError)
		}
		if run.AfterError != "" {
			_, _ = fmt.Fprintf(out, "  later error: %s\n", run.AfterError)
		}
		if run.BeforeCleanupError != "" {
			_, _ = fmt.Fprintf(out, "  earlier cleanup error: %s\n", run.BeforeCleanupError)
		}
		if run.AfterCleanupError != "" {
			_, _ = fmt.Fprintf(out, "  later cleanup error: %s\n", run.AfterCleanupError)
		}
		for _, metric := range run.Metrics {
			_, _ = fmt.Fprintf(out, "  %-24s %s\n", metric.Name, formatTestMetricDelta(metric))
		}
		for _, step := range run.Steps {
			for _, metric := range step.Metrics {
				_, _ = fmt.Fprintf(out, "  %-24s %s\n", step.Kind+"/"+step.Name+"/"+metric.Name, formatTestMetricDelta(metric))
			}
		}
	}
}

func formatTestMetricDelta(metric testMetricDelta) string {
	format := func(value float64) string {
		return fmt.Sprintf("%.3f", value)
	}
	if metric.Before == nil {
		return fmt.Sprintf("— → %s %s", format(*metric.After), metric.Unit)
	}
	if metric.After == nil {
		return fmt.Sprintf("%s %s → —", format(*metric.Before), metric.Unit)
	}
	change := fmt.Sprintf("%+.3f %s", *metric.Delta, metric.Unit)
	if metric.DeltaPercent != nil {
		change += fmt.Sprintf(" (%+.1f%%)", *metric.DeltaPercent)
	}
	return fmt.Sprintf("%s → %s %s (%s)", format(*metric.Before), format(*metric.After), metric.Unit, change)
}

const testHTMLComparisonTemplate = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Gregale test comparison</title><style>{{styles}}</style></head>
<body><main><h1>Gregale test comparison</h1>
<div class="muted">{{.Before}} → {{.After}} · generated {{.Generated}}</div>
{{with .Rehearsal}}<section class="panel"><h2>Revision rehearsal: {{.Status}}</h2><p>ID: <code>{{.ID}}</code></p><p>Baseline commit: <code>{{.Baseline.Commit}}</code><br>Candidate commit: <code>{{.Candidate.Commit}}</code></p><p>Trusted manifest SHA-256: <code>{{.ManifestSHA256}}</code><br>Recipe SHA-256: <code>{{.RecipeSHA256}}</code></p><p>Baseline source SHA-256: <code>{{.Baseline.SourceSHA256}}</code><br>Candidate source SHA-256: <code>{{.Candidate.SourceSHA256}}</code></p>{{if .Error}}<p class="error">{{.Error}}</p>{{end}}{{if .CleanupError}}<p class="error">Cleanup: {{.CleanupError}}</p>{{end}}</section>{{end}}
{{if .BehaviorStatus}}<p class="panel">Behavior comparison: <strong>{{.BehaviorStatus}}</strong> · Application-reported observations</p>{{end}}
{{if .ActionStatus}}<p class="panel">{{reportActionLabel .Runs}}: <strong>{{.ActionStatus}}</strong> · Platform-captured evidence, sealed before cleanup. Coverage follows each run’s declared scope.</p>{{end}}
{{if .Gate}}<p class="panel">Regression budget gate: <strong>{{.Gate.Status}}</strong> · {{.Gate.Passed}} passed · {{.Gate.Failed}} failed · {{.Gate.Inconclusive}} inconclusive</p>
<h2>Budget checks</h2><table><thead><tr><th>Run</th><th>Metric</th><th>Status</th><th>Earlier</th><th>Later</th><th>Limit</th><th>Earlier spread</th><th>Later spread</th><th>Reason</th></tr></thead><tbody>{{range .Gate.Checks}}<tr><td>{{.Run}}</td><td>{{.Metric}}</td><td>{{.Status}}</td><td>{{comparisonValue .Before .Unit}}</td><td>{{comparisonValue .After .Unit}}</td><td>{{comparisonValue .Limit .Unit}}</td><td>{{if .BeforeSpread}}{{comparisonValue .BeforeSpread .SpreadUnit}} ({{.BeforeRuns}} runs){{end}}</td><td>{{if .AfterSpread}}{{comparisonValue .AfterSpread .SpreadUnit}} ({{.AfterRuns}} runs){{end}}</td><td>{{.Reason}}</td></tr>{{end}}</tbody></table>
{{else}}<p class="panel">Offline report diff. Metric changes are informational; pass <code>--budget</code> to enforce regression limits.</p>{{end}}
<section class="summary"><div class="stat"><strong>{{.Summary.Matched}}</strong><span class="label">Matched runs</span></div><div class="stat"><strong>{{.Summary.Added}}</strong><span class="label">Added</span></div><div class="stat"><strong>{{.Summary.Removed}}</strong><span class="label">Removed</span></div><div class="stat"><strong>{{.Summary.StatusChanged}}</strong><span class="label">Status changes</span></div></section>
{{if .Efficiency}}<h2>Release efficiency under the same staging load</h2><ul>{{range .Efficiency}}<li>{{.Pattern}} (attempt {{.Attempt}}) · {{.Summary}}</li>{{end}}</ul>{{end}}
{{if .EfficiencyRegression}}<h2>Advisory compute regression check</h2><ul>{{range .EfficiencyRegression}}<li>{{.Summary}}</li>{{end}}</ul>{{end}}
<h2>Run changes</h2><table><thead><tr><th>Run</th><th>Change</th><th>Earlier</th><th>Later</th><th>Duration</th></tr></thead><tbody>
{{range .Runs}}<tr><td>{{.Key}}</td><td>{{.Change}}</td><td>{{if .BeforeStatus}}{{.BeforeStatus}}{{else}}—{{end}}{{if .BeforeBaselineStatus}} · baseline {{.BeforeBaselineStatus}}{{end}}</td><td>{{if .AfterStatus}}{{.AfterStatus}}{{else}}—{{end}}{{if .AfterBaselineStatus}} · baseline {{.AfterBaselineStatus}}{{end}}</td><td>{{range .Metrics}}{{if eq .Name "duration_ms"}}{{delta .}}{{end}}{{end}}</td></tr>{{end}}
</tbody></table>
{{range .Runs}}{{if or .Objects .Postgres .Actions .Behavior .Metrics .Steps .BeforeError .AfterError .BeforeCleanupError .AfterCleanupError .WorkloadChanged}}<details class="run"><summary><strong>{{.Key}}</strong> · {{.Change}}</summary><div class="run-body">
{{with .Objects}}<h3>Object storage: {{.Status}}</h3><p>Independent platform collector; {{.BeforeMutations}} → {{.AfterMutations}} mutation attempts.</p>{{range .MutationChanges}}<p>{{if .Workload}}<strong>{{.Workload}}</strong> · {{end}}<strong>{{.Method}}</strong> <code>{{.Key}}</code>: {{.BeforeCount}} → {{.AfterCount}} attempts</p>{{end}}{{if .Reason}}<div class="error">{{.Reason}}</div>{{end}}<h4>Baseline objects</h4>{{range .BeforeObjects}}<p><code>{{.Key}}</code>: {{.Size}} bytes, SHA-256 <code>{{.SHA256}}</code>; {{.ContentType}}; metadata {{range $key,$value:=.Metadata}}{{$key}}={{$value}} {{end}}</p>{{end}}<h4>Candidate objects</h4>{{range .AfterObjects}}<p><code>{{.Key}}</code>: {{.Size}} bytes, SHA-256 <code>{{.SHA256}}</code>; {{.ContentType}}; metadata {{range $key,$value:=.Metadata}}{{$key}}={{$value}} {{end}}</p>{{end}}{{end}}
{{with .Postgres}}<h3>PostgreSQL: {{.Status}}</h3><p>Independent platform observations of selected database rows.</p>{{if .Reason}}<div class="error">{{.Reason}}</div>{{end}}<h4>Baseline changes</h4>{{range .Before}}<p>{{.Table}}: {{len .Inserted}} inserted / {{len .Deleted}} deleted rows</p>{{end}}<h4>Candidate changes</h4>{{range .After}}<p>{{.Table}}: {{len .Inserted}} inserted / {{len .Deleted}} deleted rows</p>{{end}}{{end}}
{{with .Actions}}<h3>{{actionLabel .}}: {{.Status}}</h3><p>Scope: {{.Scope}}. {{actionCount .BeforeCount}} → {{actionCount .AfterCount}} {{actionUnits .}}.</p>{{if .Reason}}<div class="error">{{.Reason}}</div>{{end}}{{if .Changes}}<table><thead><tr><th>Workload / source</th><th>Effect</th><th>Result</th><th>Earlier evidence</th><th>Later evidence</th></tr></thead><tbody>{{range .Changes}}<tr><td>{{.Workload}} / {{.Source}}{{if .Workflow}} / {{.Workflow}} / {{.Step}}{{end}}</td><td>{{.Name}}</td><td>{{.Status}}</td><td><code>{{actionValues .Before}}</code></td><td><code>{{actionValues .After}}</code></td></tr>{{end}}</tbody></table>{{end}}{{end}}
{{with .Behavior}}<h3>Behavior: {{.Status}}</h3>{{if .Reason}}<div class="error">{{.Reason}}</div>{{end}}{{if .Changes}}<table><thead><tr><th>Observation</th><th>Kind</th><th>Result</th><th>Earlier</th><th>Later</th></tr></thead><tbody>{{range .Changes}}<tr><td>{{.Key}}</td><td>{{.Kind}}</td><td>{{.Status}}</td><td><code>{{behaviorValue .Before}}</code></td><td><code>{{behaviorValue .After}}</code></td></tr>{{end}}</tbody></table>{{end}}{{end}}
{{if .BeforeError}}<div class="error">Earlier error: {{.BeforeError}}</div>{{end}}{{if .AfterError}}<div class="error">Later error: {{.AfterError}}</div>{{end}}{{if .BeforeCleanupError}}<div class="error">Earlier cleanup error: {{.BeforeCleanupError}}</div>{{end}}{{if .AfterCleanupError}}<div class="error">Later cleanup error: {{.AfterCleanupError}}</div>{{end}}
{{if .WorkloadChanged}}<div class="error">The load workload identity changed. Review the report labels and SHA-256 values before interpreting metric deltas.</div>{{end}}
{{if .Metrics}}<h3>Run and load metrics</h3><table><thead><tr><th>Metric</th><th>Earlier</th><th>Later</th><th>Change</th></tr></thead><tbody>{{range .Metrics}}<tr><td>{{.Name}}</td><td>{{metricValue . true}}</td><td>{{metricValue . false}}</td><td>{{delta .}}</td></tr>{{end}}</tbody></table>{{end}}
{{range .Steps}}<h3>{{.Kind}} · {{.Name}}{{if .BeforeStatus}} · {{.BeforeStatus}}{{end}}{{if .AfterStatus}} → {{.AfterStatus}}{{end}}</h3>{{if .Metrics}}<table><thead><tr><th>Metric</th><th>Earlier</th><th>Later</th><th>Change</th></tr></thead><tbody>{{range .Metrics}}<tr><td>{{.Name}}</td><td>{{metricValue . true}}</td><td>{{metricValue . false}}</td><td>{{delta .}}</td></tr>{{end}}</tbody></table>{{end}}{{end}}
</div></details>{{end}}{{end}}
<details class="nested"><summary>Comparison data (JSON)</summary><pre>{{json .}}</pre></details>
</main></body></html>`

func writeTestComparisonHTML(path string, comparison testReportComparison) error {
	return renderTestHTML(path, testHTMLComparisonTemplate, struct {
		testReportComparison
		Generated string
	}{comparison, testReportTimestamp()})
}
