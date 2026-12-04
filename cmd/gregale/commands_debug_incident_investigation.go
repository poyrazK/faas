package main

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

type debugIncidentInvestigation struct {
	Kind         string                             `json:"kind"`
	Reason       string                             `json:"reason"`
	Label        string                             `json:"label"`
	Summary      string                             `json:"summary"`
	Command      string                             `json:"command,omitempty"`
	Samples      *debugIncidentInvestigationSamples `json:"samples,omitempty"`
	LatencyMS    int                                `json:"latency_ms,omitempty"`
	RequestID    string                             `json:"request_id,omitempty"`
	DeploymentID string                             `json:"deployment_id,omitempty"`
	Against      string                             `json:"against,omitempty"`
}

type debugIncidentInvestigationSamples struct {
	Selected   int  `json:"selected"`
	Examined   int  `json:"examined"`
	Matching   *int `json:"matching,omitempty"`
	Incomplete bool `json:"incomplete"`
	Mixed      bool `json:"mixed"`
}

type debugSavedInvestigationEvidence struct {
	CapturedAt     time.Time                       `json:"captured_at"`
	Route          api.DebugRouteSelector          `json:"route,omitzero"`
	Request        *debugSavedInvestigationRequest `json:"request,omitempty"`
	FailureSamples *debugSavedInvestigationSamples `json:"failure_samples,omitempty"`
	ReleaseDiff    *debugSavedInvestigationDiff    `json:"release_diff,omitempty"`
}

type debugSavedInvestigationDiff struct {
	DeploymentID string `json:"deployment_id"`
	Against      string `json:"against"`
	mcpmanagement.RouteReleaseDiff
}

type debugSavedInvestigationRequest struct {
	RequestID      string    `json:"request_id"`
	HTTPStatus     int       `json:"http_status"`
	LatencyMS      *int      `json:"latency_ms,omitempty"`
	ReceivedAt     time.Time `json:"received_at,omitzero"`
	StartupMS      *int64    `json:"startup_ms,omitempty"`
	GuestMS        *int      `json:"guest_ms,omitempty"`
	Dependency     string    `json:"slowest_dependency,omitempty"`
	DependencyMS   float64   `json:"slowest_dependency_ms,omitempty"`
	SpansTruncated bool      `json:"spans_truncated,omitempty"`
}

type debugSavedInvestigationSamples struct {
	debugIncidentInvestigationSamples
	Unavailable  int `json:"unavailable,omitempty"`
	Unclassified int `json:"unclassified,omitempty"`
	Truncated    int `json:"truncated,omitempty"`
}

func savedDebugInvestigationEvidence(report debugBundleReview, route *mcpmanagement.RouteIncident) *debugSavedInvestigationEvidence {
	lead := report.investigation
	if lead == nil || !route.Selector.Valid() {
		return nil
	}
	evidence := &debugSavedInvestigationEvidence{CapturedAt: report.CapturedAt, Route: route.Selector}
	if lead.Samples != nil {
		// The 5xx lead can point to a representative other than the primary capture.
		if request := report.Request; lead.RequestID != "" && request != nil && request.RowID == lead.RequestID && request.Status/100 == 5 {
			evidence.Request = &debugSavedInvestigationRequest{
				RequestID: request.RowID, HTTPStatus: request.Status, LatencyMS: request.LatencyMS,
			}
		}
		if lead.Samples.Selected > 0 {
			samples := &debugSavedInvestigationSamples{debugIncidentInvestigationSamples: *lead.Samples}
			if patterns := route.FailurePatterns; patterns != nil &&
				patterns.SampleCount == samples.Selected && patterns.ExaminedCount == samples.Examined {
				samples.Unavailable = patterns.UnavailableCount
				samples.Unclassified = patterns.UnclassifiedCount
				samples.Truncated = patterns.TruncatedCount
			}
			evidence.FailureSamples = samples
		}
	} else if lead.DeploymentID != "" && route.Latency != nil {
		evidence.ReleaseDiff = savedDebugInvestigationDiff(report, route.Latency.ReleaseDiff)
	} else if latency := route.Latency; lead.RequestID != "" && latency != nil && latency.Sample != nil {
		sample := latency.Sample
		if id, _ := savedDebugIncidentRequest(report.App, sample.Inspect); id == lead.RequestID {
			evidence.Request = &debugSavedInvestigationRequest{
				RequestID: id, HTTPStatus: sample.HTTPStatus, LatencyMS: &sample.RetainedLatencyMS,
				ReceivedAt: sample.ReceivedAt, StartupMS: sample.StartupMS, GuestMS: sample.GuestMS,
				Dependency: sample.Dependency, DependencyMS: sample.DependencyMS, SpansTruncated: sample.SpansTruncated,
			}
		}
	}
	if evidence.Request == nil && evidence.FailureSamples == nil && evidence.ReleaseDiff == nil {
		return nil
	}
	return evidence
}

func savedDebugInvestigationDiff(report debugBundleReview, diff *mcpmanagement.RouteReleaseDiff) *debugSavedInvestigationDiff {
	if diff == nil || (diff.Status != "available" && diff.Status != "partial") {
		return nil
	}
	lead := report.investigation
	preview := *diff
	preview.Compare = nil
	if details := preview.Details; details != nil &&
		(details.App != report.App || details.Scope != report.Scope ||
			details.DeploymentID != lead.DeploymentID || details.Against != lead.Against) {
		preview.Details = nil
	}
	return &debugSavedInvestigationDiff{DeploymentID: lead.DeploymentID, Against: lead.Against, RouteReleaseDiff: preview}
}

func (e debugSavedInvestigationEvidence) render(out *strings.Builder) {
	_, _ = fmt.Fprintf(out, "\nSaved evidence (captured %s)\n", e.CapturedAt.UTC().Format(time.RFC3339))
	if e.Route.Valid() {
		_, _ = fmt.Fprintf(out, "  %s %s\n", e.Route.Method, e.Route.Path)
	}
	for _, line := range e.lines() {
		_, _ = fmt.Fprintf(out, "  %s\n", line)
	}
}

func (e debugSavedInvestigationEvidence) lines() []string {
	var lines []string
	if request := e.Request; request != nil {
		lines = append(lines, fmt.Sprintf("Request %s (HTTP %d)", request.RequestID, request.HTTPStatus))
		if request.LatencyMS != nil {
			lines = append(lines, fmt.Sprintf("Retained request latency %d ms", *request.LatencyMS))
		}
		if request.StartupMS != nil {
			lines = append(lines, fmt.Sprintf("Startup %d ms", *request.StartupMS))
		}
		if request.GuestMS != nil {
			lines = append(lines, fmt.Sprintf("Retained guest duration %d ms", *request.GuestMS))
		}
		if request.Dependency != "" && request.DependencyMS > 0 {
			lines = append(lines, fmt.Sprintf("Slowest recorded dependency %s (%.3g ms)", request.Dependency, request.DependencyMS))
		}
		if request.SpansTruncated {
			lines = append(lines, "Span evidence was truncated at capture time.")
		}
	}
	if samples := e.FailureSamples; samples != nil {
		lines = append(lines, fmt.Sprintf("Examined %d of %d selected route failures.", samples.Examined, samples.Selected))
		if samples.Matching != nil {
			lines = append(lines, fmt.Sprintf("%d sampled failures recorded the lead signal.", *samples.Matching))
		}
		if samples.Unavailable != 0 || samples.Unclassified != 0 || samples.Truncated != 0 {
			lines = append(lines, fmt.Sprintf("Sample gaps  %d unavailable, %d unclassified, %d with truncated evidence",
				samples.Unavailable, samples.Unclassified, samples.Truncated))
		}
	}
	if diff := e.ReleaseDiff; diff != nil {
		lines = append(lines, diff.lines()...)
	}
	return lines
}

func (d debugSavedInvestigationDiff) lines() []string {
	lines := []string{fmt.Sprintf("Releases %s → %s", d.Against, d.DeploymentID)}
	details := d.Details
	if details == nil {
		return lines
	}
	lines = append(lines, releaseDiffKeyLines(details.Config)...)
	lines = append(lines, releaseDiffPackageLines(details.Dependencies)...)
	for _, setting := range details.Runtime {
		if setting.From == "" && setting.To == "" {
			lines = append(lines, fmt.Sprintf("Setting %s changed", setting.Field))
		} else {
			lines = append(lines, fmt.Sprintf("Setting %s  %s → %s", setting.Field, orDash(setting.From), orDash(setting.To)))
		}
	}
	if d.PackagesTruncated || details.DetailsTruncated {
		lines = append(lines, "The capture contains a truncated list of release changes.")
	}
	return lines
}

func savedDebugIncidentInvestigation(app string, route *mcpmanagement.RouteIncident) *debugIncidentInvestigation {
	if lead := route.InvestigationLead; route.Verdict == "failing" && lead != nil && lead.Code != "" && lead.Label != "" && lead.Summary != "" {
		result := &debugIncidentInvestigation{
			Kind: "review_evidence", Reason: lead.Code, Label: lead.Label, Summary: lead.Summary,
			Samples: &debugIncidentInvestigationSamples{
				Selected: lead.SampleCount, Examined: lead.ExaminedCount, Incomplete: lead.Incomplete, Mixed: lead.Mixed,
			},
		}
		if lead.Signal != nil {
			result.Samples.Matching = new(lead.Signal.RequestCount)
		}
		if id, command := savedDebugIncidentRequest(app, lead.Inspect); command != "" {
			result.Kind, result.RequestID, result.Command = "inspect_request", id, command
		}
		return result
	}

	latency := route.Latency
	if latency == nil || route.Verdict != "regressed" {
		return nil
	}
	if sample := latency.Sample; sample != nil && sample.RetainedLatencyMS > 0 {
		if id, command := savedDebugIncidentRequest(app, sample.Inspect); command != "" {
			summary := fmt.Sprintf("A retained request took %d ms (HTTP %d).", sample.RetainedLatencyMS, sample.HTTPStatus)
			if sample.SpansTruncated {
				summary += " Retained span evidence was truncated."
			}
			return &debugIncidentInvestigation{
				Kind: "inspect_request", Reason: "retained_slow_request", Label: "Retained slow request",
				Summary: summary, Command: command, LatencyMS: sample.RetainedLatencyMS, RequestID: id,
			}
		}
	}
	diff := latency.ReleaseDiff
	if diff != nil {
		command := savedDebugIncidentReleaseCommand(app, latency.Current.DeploymentID, latency.Baseline.DeploymentID, diff.Compare)
		if command != "" {
			return &debugIncidentInvestigation{
				Kind: "compare_releases", Reason: "saved_release_comparison", Label: "Compare the affected releases",
				Summary: diff.Summary, Command: command, DeploymentID: latency.Current.DeploymentID, Against: latency.Baseline.DeploymentID,
			}
		}
	}
	return nil
}

func savedDebugIncidentRequest(app string, inspect *mcpmanagement.Recovery) (string, string) {
	if inspect == nil || inspect.Tool != "gregale_get_request_evidence" || inspect.Arguments["app"] != app {
		return "", ""
	}
	id, _ := inspect.Arguments["request_id"].(string)
	if recovery := mcpmanagement.RequestEvidenceRecovery(app, id); recovery != nil {
		return id, debugRequestHandoffCommand(app, recovery)
	}
	return "", ""
}

var savedIncidentReleaseIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$`)

func savedDebugIncidentReleaseCommand(app, current, baseline string, compare *mcpmanagement.Recovery) string {
	if compare == nil || compare.Tool != "gregale_get_release_diff" || compare.Arguments["app"] != app ||
		compare.Arguments["deployment_id"] != current || compare.Arguments["against"] != baseline ||
		!api.ValidAppSlug(app) || !savedIncidentReleaseIDPattern.MatchString(current) || !savedIncidentReleaseIDPattern.MatchString(baseline) ||
		strings.EqualFold(current, baseline) {
		return ""
	}
	_, currentRevision := parseRevisionRef(current)
	_, baselineRevision := parseRevisionRef(baseline)
	if currentRevision || baselineRevision {
		return ""
	}
	return debugReleaseDiffCommand(app, current, baseline)
}
