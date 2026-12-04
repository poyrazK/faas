package main

import (
	"fmt"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const debugVerificationComparisonSchema = "gregale.debug.recovery-comparison/v1"

type debugVerificationComparison struct {
	SchemaVersion  string                            `json:"schema_version"`
	Previous       debugVerificationComparisonSide   `json:"previous"`
	Current        debugVerificationComparisonSide   `json:"current"`
	PreviousSHA256 string                            `json:"previous_sha256,omitempty"`
	CurrentSHA256  string                            `json:"current_sha256,omitempty"`
	Comparable     bool                              `json:"comparable"`
	Reason         string                            `json:"reason,omitempty"`
	Summary        string                            `json:"summary,omitempty"`
	Delta          *debugVerificationComparisonDelta `json:"delta,omitempty"`
}

type debugVerificationComparisonSide struct {
	App                        string                             `json:"app,omitempty"`
	AppID                      string                             `json:"app_id,omitempty"`
	Scope                      string                             `json:"scope,omitempty"`
	ProjectID                  string                             `json:"project_id,omitempty"`
	EnvironmentID              string                             `json:"environment_id,omitempty"`
	Route                      *api.DebugRouteSelector            `json:"route,omitempty"`
	Signal                     string                             `json:"signal,omitempty"`
	StartupGroup               string                             `json:"startup_group,omitempty"`
	Verdict                    string                             `json:"verdict"`
	Reason                     string                             `json:"reason"`
	Summary                    string                             `json:"summary"`
	CheckedAt                  time.Time                          `json:"checked_at"`
	WaitTimedOut               bool                               `json:"wait_timed_out,omitempty"`
	Window                     *debugVerificationComparisonWindow `json:"window,omitempty"`
	ServingDeployments         []string                           `json:"serving_deployment_ids,omitempty"`
	RequestCount               *int64                             `json:"request_count,omitempty"`
	ServerErrors               *int64                             `json:"server_errors,omitempty"`
	ErrorRatePct               *float64                           `json:"error_rate_pct,omitempty"`
	P95MS                      *int                               `json:"p95_ms,omitempty"`
	measuredServingDeployments []string
}

type debugVerificationComparisonWindow struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

type debugVerificationComparisonDelta struct {
	ErrorRatePercentagePoints *float64 `json:"error_rate_percentage_points,omitempty"`
	P95MS                     *int     `json:"p95_ms,omitempty"`
}

func cmdDebugVerifySaved(directory, archivePath, current, previous string, compare bool) int {
	current, err := normalizeDebugIncidentSHA256(current, "--verification-sha256")
	if err != nil {
		return printErr("Invalid saved verification options", err)
	}
	fingerprints := []string{current}
	currentLabel := "verification"
	if compare {
		previous, err = normalizeDebugIncidentSHA256(previous, "--against-sha256")
		if err != nil {
			return printErr("Invalid saved verification options", err)
		}
		fingerprints = append(fingerprints, previous)
		currentLabel = "current verification"
	}
	matches, err := readSavedDebugVerifications(directory, archivePath, fingerprints...)
	if err != nil {
		return printErr("Could not read saved verifications", err)
	}
	currentCheck := matches[current]
	if err := currentCheck.selectionError(currentLabel, current); err != nil {
		return printErr("Could not open saved verification", err)
	}
	if !compare {
		return renderDebugVerifyResult(currentCheck.report, true)
	}
	previousCheck := matches[previous]
	if err := previousCheck.selectionError("previous verification", previous); err != nil {
		return printErr("Could not compare saved verifications", err)
	}
	comparison := compareDebugVerificationReports(previousCheck.report, currentCheck.report)
	comparison.PreviousSHA256, comparison.CurrentSHA256 = previous, current
	return renderDebugVerificationComparison(comparison)
}

func readSavedDebugVerifications(directory, archivePath string, fingerprints ...string) (map[string]debugPinnedVerification, error) {
	if directory != "" {
		dir, err := openDebugIncidentDirectory(directory, false)
		if err != nil {
			return nil, err
		}
		defer func() { _ = dir.root.Close() }()
		captures, _, err := dir.captureHistory()
		if err != nil {
			return nil, err
		}
		names, err := dir.reportNames()
		if err != nil {
			return nil, err
		}
		return readDebugPinnedVerifications(captures, names, dir.readArtifact, fingerprints...), nil
	}
	archive, err := readDebugIncidentArchive(archivePath)
	if err != nil {
		return nil, err
	}
	index, err := archive.indexFiles()
	if err != nil {
		return nil, err
	}
	captures, _, err := index.captureHistory()
	if err != nil {
		return nil, err
	}
	var names []string
	for _, name := range index.reportNames {
		if slices.Contains(fingerprints, index.files[name].SHA256) {
			names = append(names, name)
		}
	}
	return readDebugPinnedVerifications(captures, names, index.readArtifact, fingerprints...), nil
}

func compareDebugVerificationReports(previous, current debugVerificationReport) debugVerificationComparison {
	return compareDebugVerificationMeasurements(summarizeDebugVerificationReport(previous), summarizeDebugVerificationReport(current))
}

func compareDebugVerificationMeasurements(before, after debugVerificationComparisonSide) debugVerificationComparison {
	comparison := debugVerificationComparison{SchemaVersion: debugVerificationComparisonSchema, Previous: before, Current: after}
	comparison.Reason, comparison.Summary = debugVerificationComparisonLimit(before, after)
	if comparison.Reason != "" {
		return comparison
	}
	comparison.Comparable = true
	comparison.Delta = &debugVerificationComparisonDelta{}
	if after.Signal == "latency" {
		comparison.Delta.P95MS = new(*after.P95MS - *before.P95MS)
	} else {
		comparison.Delta.ErrorRatePercentagePoints = new(*after.ErrorRatePct - *before.ErrorRatePct)
	}
	return comparison
}

func debugVerificationComparisonLimit(before, after debugVerificationComparisonSide) (reason, summary string) {
	if before.Reason == debugVerifyWaitExpired || after.Reason == debugVerifyWaitExpired {
		return "check_unavailable", "A wait expired before a verification check completed."
	}
	if reason, summary := debugVerificationComparisonScopeLimit(before, after); reason != "" {
		return reason, summary
	}
	switch {
	case before.Verdict == "inconclusive" || after.Verdict == "inconclusive":
		return "inconclusive_check", "A metric delta requires two conclusive verification checks."
	case before.Window == nil || after.Window == nil ||
		(after.Signal == "latency" && (before.P95MS == nil || after.P95MS == nil)) ||
		(after.Signal == "errors" && (before.ErrorRatePct == nil || after.ErrorRatePct == nil)):
		return "measurement_unavailable", "A metric delta requires a measured value and window in each report."
	default:
		return "", ""
	}
}

func debugVerificationComparisonScopeLimit(before, after debugVerificationComparisonSide) (reason, summary string) {
	switch {
	case before.AppID != after.AppID:
		return "app_mismatch", "The reports cover different apps."
	case before.Scope != after.Scope || before.EnvironmentID != after.EnvironmentID ||
		(before.ProjectID != "" && after.ProjectID != "" && before.ProjectID != after.ProjectID):
		return "scope_mismatch", "The reports cover different environment scopes."
	case (before.Route == nil) != (after.Route == nil) || before.Route != nil && *before.Route != *after.Route:
		return "route_mismatch", "The reports cover different routes or request scopes."
	case before.StartupGroup != after.StartupGroup:
		return "startup_group_mismatch", "The reports cover different startup groups."
	case before.Signal != after.Signal:
		return "signal_mismatch", "The reports measure different signals."
	default:
		return "", ""
	}
}

func summarizeDebugVerificationReport(report debugVerificationReport) debugVerificationComparisonSide {
	out := report.RecoveryVerification
	side := debugVerificationComparisonSide{
		App: out.App, AppID: out.AppID, Scope: out.Scope, ProjectID: out.ProjectID, EnvironmentID: out.EnvironmentID,
		Route: out.Route, StartupGroup: out.StartupGroup, Verdict: out.Verdict, Reason: out.Reason, Summary: out.Summary,
		CheckedAt: out.CheckedAt, WaitTimedOut: report.WaitTimedOut, ServingDeployments: out.ServingDeploymentIDs,
	}
	if out.Reason == debugVerifyWaitExpired {
		return side
	}
	if w := out.CurrentWindow; w != nil {
		side.Window = newDebugVerificationComparisonWindow(w.Start, w.End)
	}
	if latency := out.Latency; latency != nil {
		side.Signal = "latency"
		if measurement := latency.Current; measurement != nil {
			if side.Window == nil {
				side.Window = newDebugVerificationComparisonWindow(measurement.WindowStart, measurement.WindowEnd)
			}
			if measurement.DeploymentID != "" {
				side.ServingDeployments = []string{measurement.DeploymentID}
				side.measuredServingDeployments = side.ServingDeployments
			}
			if out.StartupGroup == "" {
				side.RequestCount = &measurement.RequestCount
				if measurement.RequestCount >= api.RouteHealthMinLatencyRequests && measurement.P95MS >= 0 {
					side.P95MS = &measurement.P95MS
				}
			}
		}
		if startup := latency.StartupBreakdown; api.ValidDebugRouteStartupGroup(out.StartupGroup) && startup != nil && startup.Current != nil {
			group := startup.Current.Warm
			if out.StartupGroup == "cold-start" {
				group = startup.Current.ColdStart
			}
			side.RequestCount = &group.RequestCount
			if group.RequestCount >= api.RouteHealthMinLatencyRequests && group.P95MS != nil && *group.P95MS >= 0 {
				side.P95MS = group.P95MS
			}
		}
	} else {
		side.Signal = "errors"
		if measurement := out.Current; measurement != nil {
			side.RequestCount, side.ServerErrors = &measurement.RequestCount, &measurement.ServerErrors
			if rate := measurement.ErrorRatePct; rate != nil && *rate >= 0 && *rate <= 100 {
				side.ErrorRatePct = rate
			}
			if len(measurement.ServingDeploymentIDs) != 0 {
				side.ServingDeployments = measurement.ServingDeploymentIDs
				side.measuredServingDeployments = measurement.ServingDeploymentIDs
			}
			if seconds := measurement.WindowSeconds; side.Window == nil && !measurement.MetricsAsOf.IsZero() &&
				seconds > 0 && seconds <= int(api.AppHealthMetricsWindow/time.Second) {
				end := measurement.MetricsAsOf
				side.Window = newDebugVerificationComparisonWindow(end.Add(-time.Duration(seconds)*time.Second), end)
			}
		}
	}
	if side.RequestCount == nil && out.Traffic != nil {
		side.RequestCount = out.Traffic.ObservedRequests
	}
	return side
}

func newDebugVerificationComparisonWindow(start, end time.Time) *debugVerificationComparisonWindow {
	if start.IsZero() || !end.After(start) {
		return nil
	}
	return &debugVerificationComparisonWindow{Start: start, End: end}
}

func renderDebugVerificationComparison(comparison debugVerificationComparison) int {
	if jsonOutput {
		if code := jsonOut(writeJSON(comparison)); code != 0 {
			return code
		}
		return debugVerificationExitCode(comparison.Current.Verdict)
	}
	var text strings.Builder
	table := tabwriter.NewWriter(&text, 0, 0, 3, ' ', 0)
	before, after := comparison.Previous, comparison.Current
	cell := strings.NewReplacer("\n", " ", "\r", " ", "\t", " ", "\v", " ", "\f", " ")
	row := func(label, left, right string) {
		if left == "" {
			left = "—"
		}
		if right == "" {
			right = "—"
		}
		_, _ = fmt.Fprintf(table, "%s\t%s\t%s\n", label, cell.Replace(left), cell.Replace(right))
	}
	row("Recovery reports", "AGAINST", "REPORT")
	row("Verdict", strings.ReplaceAll(before.Verdict, "_", " "), strings.ReplaceAll(after.Verdict, "_", " "))
	row("Reason", strings.ReplaceAll(before.Reason, "_", " "), strings.ReplaceAll(after.Reason, "_", " "))
	row("App and scope", before.target(), after.target())
	if before.Route != nil || after.Route != nil {
		row("Route", before.routeLabel(), after.routeLabel())
	}
	if before.StartupGroup != "" || after.StartupGroup != "" {
		row("Startup group", before.StartupGroup, after.StartupGroup)
	}
	row("Checked", before.CheckedAt.Format(time.RFC3339Nano), after.CheckedAt.Format(time.RFC3339Nano))
	if before.WaitTimedOut || after.WaitTimedOut {
		row("Wait expired", fmt.Sprint(before.WaitTimedOut), fmt.Sprint(after.WaitTimedOut))
	}
	startBefore, endBefore := before.windowLabels()
	startAfter, endAfter := after.windowLabels()
	row("Window start", startBefore, startAfter)
	row("Window end", endBefore, endAfter)
	row("Serving releases", strings.Join(before.ServingDeployments, ", "), strings.Join(after.ServingDeployments, ", "))
	row("Requests", formatDebugVerificationMetric(before.RequestCount, "%d"), formatDebugVerificationMetric(after.RequestCount, "%d"))
	if before.Signal == "errors" || after.Signal == "errors" {
		row("5xx responses", formatDebugVerificationMetric(before.ServerErrors, "%d"), formatDebugVerificationMetric(after.ServerErrors, "%d"))
		row("5xx rate", formatDebugVerificationMetric(before.ErrorRatePct, "%.2f%%"), formatDebugVerificationMetric(after.ErrorRatePct, "%.2f%%"))
	}
	if before.Signal == "latency" || after.Signal == "latency" {
		row("p95 latency", formatDebugVerificationMetric(before.P95MS, "%d ms"), formatDebugVerificationMetric(after.P95MS, "%d ms"))
	}
	_ = table.Flush()
	switch {
	case !comparison.Comparable:
		_, _ = fmt.Fprintln(&text, "\n"+comparison.Summary)
	case comparison.Delta.P95MS != nil:
		_, _ = fmt.Fprintf(&text, "\np95 change  %+d ms\n", *comparison.Delta.P95MS)
	default:
		_, _ = fmt.Fprintf(&text, "\n5xx rate change  %+.2f percentage points\n", *comparison.Delta.ErrorRatePercentagePoints)
	}
	if _, err := fmt.Fprint(osStdout, mcpSafeTerminalText(text.String())); err != nil {
		return printErr("Could not write verification comparison", err)
	}
	return debugVerificationExitCode(after.Verdict)
}

func (side debugVerificationComparisonSide) target() string {
	if side.App == "" {
		return ""
	}
	return side.App + " (" + side.Scope + ")"
}

func (side debugVerificationComparisonSide) routeLabel() string {
	if side.Route == nil {
		return ""
	}
	return side.Route.Method + " " + side.Route.Path
}

func (side debugVerificationComparisonSide) windowLabels() (start, end string) {
	if side.Window == nil {
		return "", ""
	}
	return side.Window.Start.Format(time.RFC3339Nano), side.Window.End.Format(time.RFC3339Nano)
}

func formatDebugVerificationMetric[T int | int64 | float64](value *T, format string) string {
	if value == nil {
		return ""
	}
	return fmt.Sprintf(format, *value)
}
