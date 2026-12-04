package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

func TestCmdDebugVerifyCompareReports(t *testing.T) {
	dir := t.TempDir()
	initial := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	save := func(name, verdict, release string, requests, failures int, end time.Time) string {
		t.Helper()
		rate := 100 * float64(failures) / float64(requests)
		raw, err := json.Marshal(map[string]any{
			"schema_version": mcpmanagement.RecoveryVerificationSchema, "app": "checkout", "app_id": "app-1",
			"scope": "staging", "project_id": "project-1", "environment_id": "stage-1", "verdict": verdict,
			"reason": "test_measurement", "summary": "Captured 5xx observation.", "checked_at": end.Add(time.Minute),
			"baseline": map[string]any{"request_count": 100, "server_errors": 20, "error_rate_pct": 20},
			"current": map[string]any{"request_count": requests, "server_errors": failures, "error_rate_pct": rate,
				"metrics_as_of": end, "window_seconds": 300, "serving_deployment_ids": []string{release}},
			"next_command": "the creator's local retry command",
		})
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	previous := save("first check.json", "still_failing", "release-1", 100, 10, initial)
	current := save("retry.json", "recovered", "release-2", 200, 1, initial.Add(15*time.Minute))
	t.Setenv("FAAS_API", "http://127.0.0.1:1")
	t.Setenv("FAAS_TOKEN", "")
	var stdout, stderr bytes.Buffer
	oldOut, oldErr := osStdout, osStderr
	osStdout, osStderr = &stdout, &stderr
	t.Cleanup(func() { osStdout, osStderr = oldOut, oldErr })
	args := []string{"debug", "verify", "--report", current, "--against", previous}
	if exit := Run(args); exit != 0 {
		t.Fatalf("comparison exit=%d, stderr=%s", exit, &stderr)
	}
	for _, want := range []string{"still failing", "recovered", "2026-12-01T08:55:00Z", "2026-12-01T09:15:00Z",
		"release-1", "release-2", "5xx rate change  -9.50 percentage points"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("missing %q in comparison: %s", want, &stdout)
		}
	}
	stdout.Reset()
	exit := Run(append([]string{"--json"}, args...))
	var comparison debugVerificationComparison
	if err := json.Unmarshal(stdout.Bytes(), &comparison); err != nil || exit != 0 ||
		comparison.SchemaVersion != debugVerificationComparisonSchema || !comparison.Comparable ||
		comparison.Delta == nil || comparison.Delta.ErrorRatePercentagePoints == nil || *comparison.Delta.ErrorRatePercentagePoints != -9.5 ||
		comparison.Current.RequestCount == nil || *comparison.Current.RequestCount != 200 ||
		comparison.Previous.Window == nil || !comparison.Previous.Window.Start.Equal(initial.Add(-5*time.Minute)) ||
		strings.Contains(stdout.String(), "creator's local retry") {
		t.Fatalf("invalid JSON comparison exit=%d, error=%v, output=%s", exit, err, &stdout)
	}
	stdout.Reset()
	if exit := Run([]string{"debug", "verify", "--report", previous, "--against", current}); exit != 1 {
		t.Fatalf("comparison should return the verdict from --report, exit=%d, stdout=%s", exit, &stdout)
	}
	stderr.Reset()
	if exit := Run([]string{"debug", "verify", "--against", previous, "--from", current}); exit != 1 ||
		!strings.Contains(stderr.String(), "--against PATH requires --report PATH") {
		t.Fatalf("unexpected option validation exit=%d, stderr=%s", exit, &stderr)
	}
}

func TestDebugVerificationComparisonLatencyAndScope(t *testing.T) {
	observed := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	report := func(p95 int, requests int64, end time.Time) debugVerificationReport {
		return debugVerificationReport{RecoveryVerification: &mcpmanagement.RecoveryVerification{
			App: "checkout", AppID: "app-1", Scope: "staging", ProjectID: "project-1", EnvironmentID: "stage-1",
			Route: &api.DebugRouteSelector{Method: "POST", Path: "/checkout"}, StartupGroup: "cold-start",
			Verdict: "recovered", Reason: "p95_within_recovery_target", Summary: "The captured p95 met its target.",
			CheckedAt: end.Add(time.Minute),
			Latency: &mcpmanagement.RecoveryLatencyVerification{
				Current: &api.DebugRouteLatencyWindow{WindowStart: end.Add(-15 * time.Minute), WindowEnd: end,
					DeploymentID: "release-1", RequestCount: 500, P95MS: 200},
				StartupBreakdown: &mcpmanagement.RecoveryLatencyStartupBreakdown{
					Current: &mcpmanagement.RecoveryLatencyStartupWindow{
						DebugRouteLatencyStartupWindow: api.DebugRouteLatencyStartupWindow{
							ColdStart: api.DebugRouteLatencyCohortWindow{RequestCount: requests, P95MS: &p95},
						},
					},
				},
			},
		}}
	}
	previous := report(900, 110, observed)
	current := report(600, 130, observed.Add(20*time.Minute))
	result := compareDebugVerificationReports(previous, current)
	if !result.Comparable || result.Delta == nil || result.Delta.P95MS == nil || *result.Delta.P95MS != -300 ||
		result.Previous.RequestCount == nil || *result.Previous.RequestCount != 110 ||
		result.Current.Window == nil || result.Current.Window.End.Sub(result.Current.Window.Start) != 15*time.Minute {
		t.Fatalf("comparison used the wrong cohort or window: %+v", result)
	}
	for _, tc := range []struct {
		reason string
		change func(*debugVerificationReport)
	}{
		{"app_mismatch", func(r *debugVerificationReport) { r.AppID = "different-app" }},
		{"scope_mismatch", func(r *debugVerificationReport) { r.EnvironmentID = "different-stage" }},
		{"route_mismatch", func(r *debugVerificationReport) { r.Route = nil }},
		{"startup_group_mismatch", func(r *debugVerificationReport) { r.StartupGroup = "warm" }},
		{"signal_mismatch", func(r *debugVerificationReport) { r.Latency = nil }},
		{"measurement_unavailable", func(r *debugVerificationReport) { r.Latency.Current = nil }},
		{"inconclusive_check", func(r *debugVerificationReport) {
			r.Verdict, r.Reason, r.WaitTimedOut = "inconclusive", "insufficient_traffic", true
			r.Latency.StartupBreakdown.Current.ColdStart = api.DebugRouteLatencyCohortWindow{RequestCount: 22}
		}},
		{"check_unavailable", func(r *debugVerificationReport) { *r = newDebugVerificationReport(nil, true, "cold-start") }},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			other := report(600, 130, observed.Add(20*time.Minute))
			tc.change(&other)
			got := compareDebugVerificationReports(previous, other)
			if got.Comparable || got.Delta != nil || got.Reason != tc.reason || got.Current.Verdict != other.Verdict || got.Previous.App != previous.App {
				t.Fatalf("unexpected comparison: %+v", got)
			}
			if tc.reason == "inconclusive_check" && (!got.Current.WaitTimedOut || got.Current.P95MS != nil ||
				got.Current.RequestCount == nil || *got.Current.RequestCount != 22) {
				t.Fatalf("sparse comparison lost the observed traffic or timeout: %+v", got.Current)
			}
		})
	}
}
