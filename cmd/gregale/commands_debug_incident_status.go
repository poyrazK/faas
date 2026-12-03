package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

const debugIncidentStatusSchema = "gregale.debug.incident-status/v1"

type debugIncidentStatus struct {
	SchemaVersion         string                                    `json:"schema_version"`
	App                   string                                    `json:"app"`
	Scope                 string                                    `json:"scope,omitempty"`
	State                 string                                    `json:"state"`
	RecordedAt            time.Time                                 `json:"recorded_at"`
	Finding               string                                    `json:"finding,omitempty"`
	Verdict               string                                    `json:"verdict,omitempty"`
	Summary               string                                    `json:"summary,omitempty"`
	Route                 *api.DebugRouteSelector                   `json:"route,omitempty"`
	StartupGroup          string                                    `json:"startup_group,omitempty"`
	WaitTimedOut          bool                                      `json:"wait_timed_out,omitempty"`
	Investigation         *debugIncidentInvestigation               `json:"investigation,omitempty"`
	ChangeDetection       *mcpmanagement.RecoveryChangeDetection    `json:"change_detection,omitempty"`
	RolloutReplacement    *mcpmanagement.RecoveryRolloutReplacement `json:"rollout_replacement,omitempty"`
	ReleaseDiff           *debugVerificationReleaseDiff             `json:"release_diff,omitempty"`
	InspectRequest        *debugVerificationRequestAction           `json:"inspect_request,omitempty"`
	InvestigationEvidence *debugIncidentInvestigationStatus         `json:"investigation_evidence,omitempty"`
	EvidenceSummary       *debugVerificationEvidenceSummary         `json:"evidence_summary,omitempty"`
	Next                  debugIncidentNextAction                   `json:"next_action"`

	captureFingerprint      string
	verificationFingerprint string
}

type debugIncidentStatusReceipt struct {
	debugIncidentStatus
	IncidentDir string `json:"incident_dir"`
}

type debugIncidentReceiptStatus struct {
	IncidentStatus      *debugIncidentStatus `json:"incident_status,omitempty"`
	IncidentStatusError string               `json:"incident_status_error,omitempty"`
}

func makeDebugIncidentReceiptStatus(status debugIncidentStatus, err error) debugIncidentReceiptStatus {
	if err != nil {
		return debugIncidentReceiptStatus{IncidentStatusError: err.Error()}
	}
	return debugIncidentReceiptStatus{IncidentStatus: &status}
}

func (s debugIncidentReceiptStatus) render() string {
	if s.IncidentStatus != nil {
		return "\n" + renderDebugIncidentStatus(*s.IncidentStatus)
	}
	if s.IncidentStatusError != "" {
		return "\nSaved incident status is unavailable. " + mcpSafeTerminalText(s.IncidentStatusError) + "\n"
	}
	return ""
}

type debugIncidentNextAction struct {
	Kind         string                     `json:"kind"`
	Reason       string                     `json:"reason"`
	Command      string                     `json:"command"`
	DeploymentID string                     `json:"deployment_id,omitempty"`
	RetryAt      *time.Time                 `json:"retry_at,omitempty"`
	Inputs       []debugIncidentActionInput `json:"inputs,omitempty"`
}

type debugIncidentActionInput struct {
	Flag   string `json:"flag"`
	Format string `json:"format"`
}

type debugIncidentInvestigationStatus struct {
	State         string                      `json:"state"`
	CollectedAt   time.Time                   `json:"collected_at,omitzero"`
	Request       debugIncidentEvidenceStatus `json:"request"`
	ReleaseDiff   debugIncidentEvidenceStatus `json:"release_diff"`
	ReviewCommand string                      `json:"review_command,omitempty"`
}

type debugIncidentEvidenceStatus struct {
	Status    string    `json:"status"`
	SavedAt   time.Time `json:"saved_at,omitzero"`
	Retryable bool      `json:"retryable,omitempty"`
}

func cmdDebugIncidentStatus(selector debugIncidentSelector) int {
	selected, err := selector.selectDirectory()
	if err != nil {
		return printErr("Could not select an incident directory", err)
	}
	dir, err := openDebugIncidentDirectory(selected.IncidentDir, false)
	if err != nil {
		return printErr("Could not open incident directory", err)
	}
	defer func() { _ = dir.root.Close() }()
	status, err := dir.status()
	if err != nil {
		return printErr("Could not read incident status", err)
	}
	if selector.latest && (status.App != selected.App || status.Scope != selected.Scope) {
		return printErr("Could not select the latest incident", errors.New("the saved app or environment changed during selection"))
	}
	if jsonOutput {
		return jsonOut(writeJSON(debugIncidentStatusReceipt{debugIncidentStatus: status, IncidentDir: dir.path}))
	}
	if _, err := fmt.Fprintf(osStdout, "Incident directory %q\n%s", dir.path, renderDebugIncidentStatus(status)); err != nil {
		return printErr("Could not write incident status", err)
	}
	return 0
}

func readDebugIncidentStatus(path string) (debugIncidentStatus, error) {
	dir, err := openDebugIncidentDirectory(path, false)
	if err != nil {
		return debugIncidentStatus{}, err
	}
	defer func() { _ = dir.root.Close() }()
	return dir.status()
}

func (dir *debugIncidentDirectory) status() (debugIncidentStatus, error) {
	_, incident, err := dir.captureHistory()
	if err != nil {
		return debugIncidentStatus{}, fmt.Errorf("read capture history: %w", err)
	}
	var latest debugVerificationReport
	if incident.Verification.Ready {
		latest, err = dir.latestReport(incident.incidentDigest)
		if err != nil && !errors.Is(err, errNoIncidentVerificationReports) {
			return debugIncidentStatus{}, fmt.Errorf("read verification history: %w", err)
		}
	}
	return dir.statusWithReport(incident, latest)
}

func (dir *debugIncidentDirectory) savedVerificationStatus(name string) (debugIncidentStatus, error) {
	report, err := dir.readReport(name)
	if err != nil {
		return debugIncidentStatus{}, fmt.Errorf("read saved verification: %w", err)
	}
	digest, err := report.bundleDigest()
	if err != nil {
		return debugIncidentStatus{}, err
	}
	captures, _, err := dir.captureHistory()
	if err != nil {
		return debugIncidentStatus{}, fmt.Errorf("read capture history: %w", err)
	}
	for _, capture := range captures {
		if capture.review.incidentDigest == digest {
			status, err := dir.statusWithReport(capture.review, report)
			if err == nil && status.Next.Kind == "resume_verification" {
				status.Next.Command = deployRecoveryCLI() + " debug verify --incident-dir " + recoveryArgument(dir.path) +
					" --resume " + recoveryArgument(filepath.Join(dir.path, name))
			}
			return status, err
		}
	}
	return debugIncidentStatus{}, errors.New("the saved verification does not match any capture in this incident")
}

func (dir *debugIncidentDirectory) statusWithReport(incident debugBundleReview, report debugVerificationReport) (debugIncidentStatus, error) {
	if report.RecoveryVerification != nil {
		if _, err := debugHandoffAssociation(incident, report); err != nil {
			return debugIncidentStatus{}, fmt.Errorf("match the verification to the incident: %w", err)
		}
	}
	status := summarizeDebugIncidentStatus(dir.path, incident, report)
	if status.ReleaseDiff != nil {
		evidence, err := dir.verificationInvestigations(report)
		if err != nil {
			return status, fmt.Errorf("read saved verification evidence: %w", err)
		}
		history := summarizeDebugVerificationInvestigations(evidence)
		status.setInvestigationEvidence(dir.path, history)
		status.EvidenceSummary = summarizeFailedReplacementEvidence(report, history, status.InspectRequest != nil)
		status.EvidenceSummary.setCommands("--incident-dir", dir.path)
	}
	return status, nil
}

func summarizeDebugIncidentStatus(path string, incident debugBundleReview, latest debugVerificationReport) debugIncidentStatus {
	base := deployRecoveryCLI()
	directory := " --incident-dir " + recoveryArgument(path)
	verify := base + " debug verify" + directory
	handoff := base + " debug handoff" + directory
	status := debugIncidentStatus{
		SchemaVersion: debugIncidentStatusSchema,
		App:           incident.App, Scope: incident.Scope, State: "capture_saved", RecordedAt: incident.CapturedAt,
		Finding: incident.Finding, Route: incident.Route, WaitTimedOut: incident.WaitTimedOut,
		Next:               debugIncidentNextAction{Kind: "handoff", Reason: incident.Verification.Reason, Command: handoff},
		captureFingerprint: incident.incidentDigest, verificationFingerprint: latest.artifactFingerprint,
	}
	if incident.selection != nil && incident.selection.Reason != "" {
		status.Next.Reason = incident.selection.Reason
	}
	if latest.RecoveryVerification == nil {
		status.Investigation = incident.investigation
	}
	if !incident.Verification.Ready {
		if pending := debugAutoCaptureWaitReason(incident.selection); pending != "" && incident.canResumeCapture() {
			status.State = "capture_pending"
			status.Next = debugIncidentNextAction{
				Kind: "resume_capture", Reason: pending, Command: base + " debug continue" + directory,
				RetryAt: debugAutoCaptureSavedRetryAt(incident),
			}
		}
		return status
	}
	status.State = "baseline_ready"
	status.Next = debugIncidentNextAction{Kind: "verify", Reason: "baseline_ready", Command: verify}
	if latest.RecoveryVerification == nil {
		return status
	}

	status.State, status.Verdict, status.RecordedAt = latest.Verdict, latest.Verdict, latest.CheckedAt
	status.Summary, status.StartupGroup, status.WaitTimedOut = latest.Summary, latest.StartupGroup, latest.WaitTimedOut
	status.ChangeDetection = latest.ChangeDetection
	status.RolloutReplacement = latest.replacement()
	if latest.Route != nil {
		status.Route = latest.Route
	}
	status.Next = debugIncidentNextAction{Kind: "handoff", Reason: latest.Reason, Command: handoff}
	switch latest.Verdict {
	case "still_failing":
		status.ReleaseDiff = latest.failedReplacementDiff(base)
		inspect := latest.failedRequestAction(base)
		if status.ReleaseDiff != nil {
			status.InspectRequest = inspect
		} else if inspect != nil {
			status.Next.Kind, status.Next.Command = "inspect_request", inspect.Command
		}
	case "inconclusive":
		rollout := debugVerificationRolloutCommand(latest.Reason, status.ChangeDetection)
		replacement := debugIncidentReplacementAction(path, latest.Reason, status.RolloutReplacement, 0)
		switch {
		case replacement.Kind != "":
			status.Next = replacement
		case latest.shouldResumeRollout():
			if _, err := latest.resumeOptions(incident.incidentDigest); err == nil {
				status.Next.Kind, status.Next.Command = "resume_verification", verify+" --resume-latest"
				status.Next.RetryAt = latest.RetryAt
			}
		case rollout != "":
			status.Next = debugIncidentNextAction{Kind: "inspect_rollout", Reason: status.ChangeDetection.Reason, Command: rollout}
		case latest.Reason == "change_time_unavailable" || latest.Reason == "change_precedes_baseline":
			status.Next.Kind = "provide_change"
			status.Next.Command = base + " debug continue" + directory + " --after \"$CHANGE_TIME\""
			status.Next.Inputs = []debugIncidentActionInput{
				{Flag: "--after", Format: "RFC3339"},
				{Flag: "--rollback-operation", Format: "UUID"},
			}
		case latest.Reason == "rollback_failed" && latest.RollbackOperation != nil && uuid.Validate(latest.RollbackOperation.ID) == nil:
			status.Next.Kind = "inspect_rollback"
			status.Next.Command = base + " rollback status --operation " + recoveryArgument(latest.RollbackOperation.ID) +
				" -- " + recoveryArgument(incident.App)
		case latest.Reason == debugVerifyWaitExpired || debugVerificationCanWait(*latest.RecoveryVerification):
			if _, err := latest.resumeOptions(incident.incidentDigest); err == nil {
				status.Next.Kind, status.Next.Command = "resume_verification", verify+" --resume-latest"
				status.Next.RetryAt = latest.RetryAt
			}
		}
	}
	return status
}

func (status *debugIncidentStatus) setInvestigationEvidence(path string, history debugVerificationInvestigationHistory) {
	evidence := &debugIncidentInvestigationStatus{
		State: "not_collected", Request: debugIncidentEvidenceStatus{Status: "not_recorded"},
		ReleaseDiff: debugIncidentEvidenceStatus{Status: "not_collected"},
	}
	if status.InspectRequest != nil {
		evidence.Request.Status = "not_collected"
	}
	if !history.CollectedAt.IsZero() {
		evidence.CollectedAt = history.CollectedAt
		evidence.Request = debugIncidentEvidenceStatus{
			Status: history.LatestRequest.Status, SavedAt: history.RequestSavedAt, Retryable: history.retryRequest(),
		}
		evidence.ReleaseDiff = debugIncidentEvidenceStatus{
			Status: history.LatestDiff.Status, SavedAt: history.DiffSavedAt, Retryable: history.retryDiff(),
		}
	}
	requestSaved := !evidence.Request.SavedAt.IsZero()
	diffSaved := !evidence.ReleaseDiff.SavedAt.IsZero()
	switch {
	case history.CollectedAt.IsZero():
	case diffSaved && (requestSaved || evidence.Request.Status == "not_recorded"):
		evidence.State = "saved"
	case diffSaved || requestSaved:
		evidence.State = "partial"
	default:
		evidence.State = "unavailable"
	}
	status.InvestigationEvidence = evidence
	base := deployRecoveryCLI()
	if projectOrganization != "" {
		base += " --org " + recoveryArgument(projectOrganization)
	}
	command := base + " debug investigate --incident-dir " + recoveryArgument(path)
	switch {
	case history.CollectedAt.IsZero():
		status.Next = debugIncidentNextAction{Kind: "collect_investigation", Reason: "investigation_not_collected", Command: command + " --save"}
	case evidence.Request.Retryable || evidence.ReleaseDiff.Retryable:
		status.Next = debugIncidentNextAction{Kind: "retry_investigation", Reason: "investigation_read_retryable", Command: command + " --retry-missing"}
		if requestSaved || diffSaved {
			evidence.ReviewCommand = command + " --offline"
		}
	default:
		status.Next = debugIncidentNextAction{Kind: "review_investigation", Reason: "investigation_recorded", Command: command + " --offline"}
	}
}

func debugIncidentReplacementAction(path, reason string, replacement *mcpmanagement.RecoveryRolloutReplacement, wait time.Duration) debugIncidentNextAction {
	if replacement == nil {
		return debugIncidentNextAction{}
	}
	switch ids := replacement.CandidateDeploymentIDs; len(ids) {
	case 0:
		return debugIncidentNextAction{}
	case 1:
		if !deploymentIDPattern.MatchString(ids[0]) {
			return debugIncidentNextAction{}
		}
		options := mcpmanagement.RecoveryVerificationOptions{
			ExpectedRollout: &mcpmanagement.RecoveryRolloutReference{DeploymentID: ids[0]},
		}
		return debugIncidentNextAction{
			Kind: "follow_replacement", Reason: reason, DeploymentID: ids[0],
			Command: debugIncidentContinuationCommand(path, options, wait),
		}
	default:
		return debugIncidentNextAction{
			Kind: "choose_replacement", Reason: reason,
			Command: debugIncidentContinuationCommand(path, mcpmanagement.RecoveryVerificationOptions{}, wait) + " --follow-replacement \"$DEPLOYMENT_ID\"",
			Inputs:  []debugIncidentActionInput{{Flag: "--follow-replacement", Format: "UUID"}},
		}
	}
}

func renderDebugIncidentStatus(status debugIncidentStatus) string {
	var out strings.Builder
	target := status.App
	if status.Scope != "" {
		target += " (" + status.Scope + ")"
	}
	state := strings.ReplaceAll(status.State, "_", " ")
	if status.StartupGroup != "" {
		state += " (" + status.StartupGroup + ")"
	}
	_, _ = fmt.Fprintf(&out, "%s — %s\n  Saved at %s\n", target, state, status.RecordedAt.Format(time.RFC3339Nano))
	if status.Route != nil {
		_, _ = fmt.Fprintf(&out, "  Route    %s %s\n", status.Route.Method, status.Route.Path)
	}
	if status.EvidenceSummary == nil {
		if status.Summary != "" {
			_, _ = fmt.Fprintln(&out, "  "+status.Summary)
		} else if status.Finding != "" {
			_, _ = fmt.Fprintln(&out, "  "+status.Finding)
		}
	}
	renderDebugChangeDetection(&out, status.ChangeDetection, status.Summary)
	renderDebugRolloutReplacement(&out, status.RolloutReplacement)
	if summary := status.EvidenceSummary; summary != nil {
		_, _ = fmt.Fprintln(&out, "  What the evidence shows")
		for _, finding := range summary.Findings {
			_, _ = fmt.Fprintf(&out, "    - %s [%s]\n", finding.Summary, finding.Source.location())
			if finding.Command != "" {
				_, _ = fmt.Fprintf(&out, "      %s\n", finding.Command)
			}
		}
		for _, gap := range summary.Gaps {
			_, _ = fmt.Fprintf(&out, "    - Evidence gap · %s [%s]\n", gap.Summary, gap.Source.location())
			if gap.Command != "" {
				_, _ = fmt.Fprintf(&out, "      %s\n", gap.Command)
			}
		}
	}
	if diff := status.ReleaseDiff; diff != nil {
		_, _ = fmt.Fprintln(&out, "  Compare releases  "+diff.Command)
	}
	if request := status.InspectRequest; request != nil {
		_, _ = fmt.Fprintln(&out, "  Inspect request   "+request.Command)
	}
	if evidence := status.InvestigationEvidence; evidence != nil {
		_, _ = fmt.Fprintln(&out, "  Investigation evidence  "+strings.ReplaceAll(evidence.State, "_", " "))
		if !evidence.CollectedAt.IsZero() {
			_, _ = fmt.Fprintln(&out, "    Last collected  "+evidence.CollectedAt.Format(time.RFC3339Nano))
		}
		_, _ = fmt.Fprintln(&out, "    Request         "+evidence.Request.label())
		_, _ = fmt.Fprintln(&out, "    Release diff    "+evidence.ReleaseDiff.label())
		if evidence.ReviewCommand != "" {
			_, _ = fmt.Fprintln(&out, "    Review saved    "+evidence.ReviewCommand)
		}
	}
	if investigation := status.Investigation; investigation != nil {
		_, _ = fmt.Fprintf(&out, "  Where to look first  %s\n    %s\n", investigation.Label, investigation.Summary)
		if investigation.Command != "" {
			_, _ = fmt.Fprintf(&out, "    %s\n", investigation.Command)
		}
	}
	if status.WaitTimedOut {
		_, _ = fmt.Fprintln(&out, "  Wait expired.")
	}
	if status.Next.RetryAt != nil {
		_, _ = fmt.Fprintf(&out, "  Eligible at %s\n", status.Next.RetryAt.Format(time.RFC3339Nano))
	}
	if status.Next.Kind == "provide_change" {
		_, _ = fmt.Fprintln(&out, "  Set CHANGE_TIME to the RFC3339 completion time or use --rollback-operation with the exact UUID.")
	}
	_, _ = fmt.Fprintln(&out, "  Next     "+status.Next.Command)
	return mcpSafeTerminalText(out.String())
}

func (evidence debugIncidentEvidenceStatus) label() string {
	label := strings.ReplaceAll(evidence.Status, "_", " ")
	if !evidence.SavedAt.IsZero() {
		label += " · saved at " + evidence.SavedAt.Format(time.RFC3339Nano)
	}
	if evidence.Retryable {
		label += " · can retry"
	}
	return label
}
