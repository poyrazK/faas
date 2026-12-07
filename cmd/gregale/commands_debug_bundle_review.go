package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

const debugBundleReviewMaxBytes = 16 << 20
const debugBundleReviewSchema = "gregale.debug.incident-review/v1"

type debugBundleReview struct {
	SchemaVersion   string                          `json:"schema_version"`
	BundleSchema    string                          `json:"bundle_schema_version"`
	CapturedAt      time.Time                       `json:"captured_at"`
	App             string                          `json:"app"`
	Scope           string                          `json:"scope,omitempty"`
	Status          string                          `json:"status"`
	WaitTimedOut    bool                            `json:"wait_timed_out,omitempty"`
	Finding         string                          `json:"finding,omitempty"`
	Route           *api.DebugRouteSelector         `json:"route,omitempty"`
	Window          *debugBundleReviewWindow        `json:"request_window,omitempty"`
	ServingReleases []string                        `json:"serving_deployment_ids,omitempty"`
	Request         *debugBundleReviewRequest       `json:"request,omitempty"`
	FailedRelease   *debugBundleReviewFailedRelease `json:"failed_release,omitempty"`
	Evidence        []debugBundleReviewEvidence     `json:"evidence,omitempty"`
	Verification    debugBundleReviewVerification   `json:"verification"`
	incidentDigest  string
	baseline        *mcpmanagement.RecoveryVerification
	captureScope    debugCaptureScope
	selection       *mcpmanagement.TopRouteSelection
	investigation   *debugIncidentInvestigation
	savedEvidence   *debugSavedInvestigationEvidence
}

type debugCaptureScope struct {
	App           string `json:"app"`
	AppID         string `json:"app_id"`
	ProjectID     string `json:"project_id"`
	EnvironmentID string `json:"environment_id"`
	Scope         string `json:"scope"`
}

type debugBundleReviewWindow struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

type debugBundleReviewRequest struct {
	RowID     string `json:"id,omitempty"`
	RequestID string `json:"request_id,omitempty"`
	Status    int    `json:"status,omitempty"`
	LatencyMS *int   `json:"latency_ms,omitempty"`
}

type debugBundleReviewFailedRelease struct {
	DeploymentID string `json:"deployment_id"`
	FailureStage string `json:"failure_stage,omitempty"`
}

type debugBundleReviewEvidence struct {
	Section string `json:"section"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
}

func (e debugBundleReviewEvidence) hasGap() bool {
	switch e.Status {
	case "", "ok", "not_applicable", "observed_only", "selected", "failing_routes", "no_failing_routes", "no_latency_regression", "no_confirmed_regression":
		return false
	default:
		return true
	}
}

type debugBundleReviewVerification struct {
	Ready       bool   `json:"ready"`
	Reason      string `json:"reason"`
	Summary     string `json:"summary"`
	Detail      string `json:"detail,omitempty"`
	NextCommand string `json:"next_command,omitempty"`
}

type debugBundleReviewSection struct {
	Status string `json:"status"`
	Error  *struct {
		Code string `json:"code"`
	} `json:"error"`
}

func (section debugBundleReviewSection) evidence(name string) debugBundleReviewEvidence {
	evidence := debugBundleReviewEvidence{Section: name, Status: section.Status}
	if section.Error != nil {
		evidence.Reason = section.Error.Code
	}
	return evidence
}

func reviewDebugIncidentBundle(path string) int {
	report, err := readDebugBundleReview(path)
	if err != nil {
		return printErr("Could not review incident bundle", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(report))
	}
	var rendered strings.Builder
	report.render(&rendered)
	_, err = fmt.Fprint(osStdout, mcpSafeTerminalText(rendered.String()))
	if err != nil {
		return printErr("Could not write incident review", err)
	}
	return 0
}

func readDebugBundleReview(path string) (debugBundleReview, error) {
	file, err := openCustomerFile(path)
	if err != nil {
		return debugBundleReview{}, err
	}
	defer func() { _ = file.Close() }()
	return decodeDebugBundleReview(file, path)
}

func decodeDebugBundleReview(file io.Reader, path string) (debugBundleReview, error) {
	var report debugBundleReview
	raw, err := io.ReadAll(io.LimitReader(file, debugBundleReviewMaxBytes+1))
	if err != nil {
		return report, err
	}
	if len(raw) > debugBundleReviewMaxBytes {
		return report, errors.New("use an incident bundle of at most 16 MiB")
	}
	var header struct {
		SchemaVersion string    `json:"schema_version"`
		GeneratedAt   time.Time `json:"generated_at"`
		WaitTimedOut  bool      `json:"wait_timed_out"`
	}
	if err := json.Unmarshal(raw, &header); err != nil {
		return report, fmt.Errorf("decode incident bundle JSON: %w", err)
	}
	report.SchemaVersion, report.BundleSchema, report.CapturedAt = debugBundleReviewSchema, header.SchemaVersion, header.GeneratedAt
	report.WaitTimedOut = header.WaitTimedOut
	report.incidentDigest = debugVerificationIncidentDigest(raw)
	switch header.SchemaVersion {
	case mcpmanagement.ScopedIncidentBundleSchema:
		if err := report.loadScopedBundle(path, raw); err != nil {
			return report, err
		}
	case debugIncidentBundleSchema:
		if err := report.loadRequestBundle(raw); err != nil {
			return report, err
		}
	default:
		return report, errors.New("expected a saved scoped or exact-request bundle from gregale debug bundle")
	}
	if report.App == "" || report.CapturedAt.IsZero() {
		return report, errors.New("incident bundle is missing the app or capture time")
	}
	return report, nil
}

func (report *debugBundleReview) loadScopedBundle(path string, raw []byte) error {
	var bundle struct {
		debugCaptureScope
		Status    string                           `json:"status"`
		Triage    api.AppHealthTriage              `json:"triage"`
		Window    *debugBundleReviewWindow         `json:"request_window"`
		Route     *mcpmanagement.RouteIncident     `json:"route"`
		Selection *mcpmanagement.TopRouteSelection `json:"route_selection"`
		Health    struct {
			debugBundleReviewSection
			Result *api.AppHealthResponse `json:"result"`
		} `json:"health"`
		Evidence struct {
			debugBundleReviewSection
			Result struct {
				debugBundleReviewFailedRelease
				Request *debugBundleReviewRequest `json:"request"`
			} `json:"result"`
		} `json:"evidence"`
	}
	if err := json.Unmarshal(raw, &bundle); err != nil {
		return fmt.Errorf("decode scoped incident evidence: %w", err)
	}
	if bundle.Scope == "" || bundle.Status == "" {
		return errors.New("scoped incident bundle is missing its scope or capture status")
	}
	report.App, report.Scope, report.Status = bundle.App, bundle.Scope, bundle.Status
	report.captureScope = bundle.debugCaptureScope
	report.Finding, report.Window = bundle.Triage.Summary, bundle.Window
	report.Request = bundle.Evidence.Result.Request
	if release := bundle.Evidence.Result.debugBundleReviewFailedRelease; release.DeploymentID != "" {
		report.FailedRelease = &release
	}
	report.Evidence = []debugBundleReviewEvidence{bundle.Health.evidence("app_health"), bundle.Evidence.evidence("diagnostics")}
	if selection := bundle.Selection; selection != nil {
		report.selection = selection
		report.Finding = cmp.Or(selection.Summary, report.Finding)
		if len(selection.Checks) == 0 {
			report.Evidence = append(report.Evidence, debugBundleReviewEvidence{"route_selection", selection.Status, selection.Reason})
		}
		for _, check := range selection.Checks {
			report.Evidence = append(report.Evidence, debugBundleReviewEvidence{"route_" + check.Signal, check.Status, check.Reason})
		}
	}
	if route := bundle.Route; route != nil {
		report.Route = &route.Selector
		report.Finding = cmp.Or(route.Summary, report.Finding)
		report.investigation = savedDebugIncidentInvestigation(report.App, route)
		report.savedEvidence = savedDebugInvestigationEvidence(*report, route)
		report.Evidence = append(report.Evidence, debugBundleReviewEvidence{"route", route.Coverage, route.Reason})
		switch {
		case route.Latency != nil:
			if release := route.Latency.Current.DeploymentID; release != "" {
				report.ServingReleases = []string{release}
			}
		case route.Observation != nil:
			report.ServingReleases = route.Observation.ServingDeploymentIDs
		}
	} else if health := bundle.Health.Result; health != nil {
		report.ServingReleases = health.ServingDeploymentIDs
	}
	var baselineErr error
	if len(raw) > debugVerifyBundleMaxBytes {
		baselineErr = errors.New("the bundle exceeds the 512 KiB verification limit")
	} else {
		report.baseline, baselineErr = mcpmanagement.ScopedIncidentRecoveryBaseline(raw)
	}
	if baselineErr != nil {
		report.Verification = debugBundleReviewVerification{
			Reason:  "baseline_unavailable",
			Summary: "Capture a new scoped bundle during a confirmed recurring 5xx or latency regression.",
			Detail:  baselineErr.Error(),
		}
	} else {
		report.Verification = debugBundleReviewVerification{
			Ready: true, Reason: "baseline_ready", Summary: "The saved evidence contains a usable verification baseline.",
			NextCommand: deployRecoveryCLI() + " debug verify --from " + recoveryArgument(path),
		}
	}
	return nil
}

func (report *debugBundleReview) loadRequestBundle(raw []byte) error {
	var bundle debugIncidentBundle
	if err := json.Unmarshal(raw, &bundle); err != nil {
		return fmt.Errorf("decode exact-request evidence: %w", err)
	}
	req := bundle.Request
	if req.ID == "" && req.RequestID == "" {
		return errors.New("exact-request bundle is missing its request ID")
	}
	report.App, report.Status, report.Finding = bundle.AppSlug, "captured", bundle.Evidence.Explanation.Headline
	report.Request = &debugBundleReviewRequest{RowID: req.ID, RequestID: req.RequestID, Status: req.Status}
	if req.ID != "" && req.EvidenceStatus != "request_id_only" {
		report.Request.LatencyMS = &req.LatencyMS
	}
	path, _ := strings.CutPrefix(req.Route, req.Method+" ")
	if route := (api.DebugRouteSelector{Method: req.Method, Path: path}); route.Valid() {
		report.Route = &route
	}
	if release := req.DeploymentID; release != "" {
		report.ServingReleases = []string{release}
	}
	if status := req.EvidenceStatus; status != "" {
		report.Evidence = append(report.Evidence, debugBundleReviewEvidence{"request", status, ""})
	}
	if bundle.Evidence.SpansTruncated {
		report.Evidence = append(report.Evidence, debugBundleReviewEvidence{"spans", "partial", "sample_limit"})
	}
	report.Verification = debugBundleReviewVerification{
		Reason:  "exact_request_only",
		Summary: "Capture a scoped bundle for this app and environment during a confirmed recurring 5xx or latency regression.",
	}
	return nil
}

func (report debugBundleReview) render(w io.Writer) {
	scope := cmp.Or(report.Scope, "exact request")
	_, _ = fmt.Fprintf(w, "%s (%s) — %s\n  Captured %s\n", report.App, scope, report.Status, report.CapturedAt.Format(time.RFC3339Nano))
	if report.WaitTimedOut {
		_, _ = fmt.Fprintln(w, "  Capture wait expired.")
	}
	if report.Finding != "" {
		_, _ = fmt.Fprintf(w, "  Finding  %s\n", report.Finding)
	}
	if route := report.Route; route != nil {
		_, _ = fmt.Fprintf(w, "  Route    %s %s\n", route.Method, route.Path)
	}
	if window := report.Window; window != nil {
		_, _ = fmt.Fprintf(w, "  Window   %s to %s\n", window.Start.Format(time.RFC3339Nano), window.End.Format(time.RFC3339Nano))
	}
	if len(report.ServingReleases) != 0 {
		_, _ = fmt.Fprintf(w, "  Serving  %s\n", strings.Join(report.ServingReleases, ", "))
	}
	if release := report.FailedRelease; release != nil {
		_, _ = fmt.Fprintf(w, "  Failed release  %s\n", release.DeploymentID)
		if release.FailureStage != "" {
			_, _ = fmt.Fprintf(w, "    Stage  %s\n", strings.ReplaceAll(release.FailureStage, "_", " "))
		}
	}
	if request := report.Request; request != nil {
		_, _ = fmt.Fprintf(w, "  Request  %s", cmp.Or(request.RequestID, request.RowID))
		if request.Status != 0 {
			_, _ = fmt.Fprintf(w, " · HTTP %d", request.Status)
		}
		if request.LatencyMS != nil {
			_, _ = fmt.Fprintf(w, " · %d ms", *request.LatencyMS)
		}
		_, _ = fmt.Fprintln(w)
	}
	for _, section := range report.Evidence {
		if !section.hasGap() {
			continue
		}
		_, _ = fmt.Fprintf(w, "  Evidence  %s — %s", strings.ReplaceAll(section.Section, "_", " "), strings.ReplaceAll(section.Status, "_", " "))
		if section.Reason != "" {
			_, _ = fmt.Fprintf(w, " (%s)", strings.ReplaceAll(section.Reason, "_", " "))
		}
		_, _ = fmt.Fprintln(w)
	}
	_, _ = fmt.Fprintf(w, "  Verification  %s\n", report.Verification.Summary)
	if detail := report.Verification.Detail; detail != "" {
		_, _ = fmt.Fprintf(w, "    %s\n", detail)
	}
	if command := report.Verification.NextCommand; command != "" {
		_, _ = fmt.Fprintf(w, "  Next     %s\n", command)
	}
}
