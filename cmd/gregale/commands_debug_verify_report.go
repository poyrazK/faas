package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

const debugVerifyReportMaxBytes = 512 << 10
const debugVerifyWaitExpired = "verification_wait_timed_out"

type debugVerificationReport struct {
	*mcpmanagement.RecoveryVerification
	WaitTimedOut        bool                                 `json:"wait_timed_out,omitempty"`
	IncidentSHA256      string                               `json:"incident_sha256,omitempty"`
	Resume              *debugVerificationResume             `json:"resume,omitempty"`
	VerificationTarget  *debugVerificationTarget             `json:"verification_target,omitempty"`
	EvidenceCollection  *debugVerificationEvidenceCollection `json:"evidence_collection,omitempty"`
	FollowUpProgress    *debugVerificationFollowUpProgress   `json:"follow_up_progress,omitempty"`
	SavedReport         string                               `json:"saved_report,omitempty"`
	NextCommand         string                               `json:"next_command,omitempty"`
	artifactFingerprint string
	artifactName        string
	deferred            bool
	followUpStop        error
}

type debugVerificationFollowUpProgress struct {
	FollowUpNoteID     string `json:"follow_up_note_id"`
	ResultNoteID       string `json:"result_note_id,omitempty"`
	VerificationSHA256 string `json:"verification_sha256,omitempty"`
	Error              string `json:"error,omitempty"`
	closed             bool
}

func (p *debugVerificationFollowUpProgress) retryTarget(target *debugVerificationFollowUpTarget) *debugVerificationFollowUpTarget {
	if p != nil && p.closed {
		return nil
	}
	return target
}

func (p *debugVerificationFollowUpProgress) writeNotice() {
	if p == nil {
		return
	}
	if p.Error != "" {
		_, _ = fmt.Fprintln(osStderr, mcpSafeTerminalText("Could not record follow-up progress: "+p.Error))
		return
	}
	_, _ = fmt.Fprintf(osStdout, "Recorded progress on follow-up %s (result %s).\n", p.FollowUpNoteID, p.ResultNoteID)
}

type debugVerificationEvidenceCollection struct {
	Status            string `json:"status"`
	RequestStatus     string `json:"request_status,omitempty"`
	ReleaseDiffStatus string `json:"release_diff_status,omitempty"`
	SavedArtifact     string `json:"saved_artifact,omitempty"`
}

func (evidence *debugVerificationEvidenceCollection) savedNotice() string {
	if evidence == nil || evidence.SavedArtifact == "" {
		return ""
	}
	return fmt.Sprintf("Evidence saved to %q (request %s, release diff %s)\n", evidence.SavedArtifact,
		strings.ReplaceAll(evidence.RequestStatus, "_", " "), strings.ReplaceAll(evidence.ReleaseDiffStatus, "_", " "))
}

type debugVerificationTarget struct {
	DeploymentID  string `json:"deployment_id"`
	ReplacementOf string `json:"replacement_of,omitempty"`
}

type debugVerificationReleaseDiff struct {
	DeploymentID        string `json:"deployment_id"`
	AgainstDeploymentID string `json:"against_deployment_id"`
	Command             string `json:"command"`
}

type debugVerificationRequestAction struct {
	RequestID string `json:"request_id"`
	Command   string `json:"command"`
}

func newDebugVerificationReport(out *mcpmanagement.RecoveryVerification, timedOut bool, startupGroup string) debugVerificationReport {
	if out == nil {
		return debugVerificationReport{
			RecoveryVerification: &mcpmanagement.RecoveryVerification{
				SchemaVersion: mcpmanagement.RecoveryVerificationSchema,
				Verdict:       "inconclusive",
				Reason:        debugVerifyWaitExpired,
				Summary:       "The wait expired before a verification check completed.",
				CheckedAt:     time.Now().UTC(),
				StartupGroup:  startupGroup,
			},
			WaitTimedOut: true,
		}
	}
	result := *out
	result.Next = nil
	return debugVerificationReport{RecoveryVerification: &result, WaitTimedOut: timedOut}
}

func (r debugVerificationReport) document() any {
	if r.Reason != debugVerifyWaitExpired {
		return r
	}
	// A wait can end before there is any app identity or observation to report.
	result := map[string]any{
		"schema_version": r.SchemaVersion, "verdict": r.Verdict, "reason": r.Reason,
		"summary": r.Summary, "checked_at": r.CheckedAt, "wait_timed_out": r.WaitTimedOut,
	}
	if r.RetryAt != nil {
		result["retry_at"] = r.RetryAt
	}
	if r.StartupGroup != "" {
		result["startup_group"] = r.StartupGroup
	}
	if r.Resume != nil {
		result["resume"] = r.Resume
	}
	if r.VerificationTarget != nil {
		result["verification_target"] = r.VerificationTarget
	}
	if r.IncidentSHA256 != "" {
		result["incident_sha256"] = r.IncidentSHA256
	}
	if r.FollowUpProgress != nil {
		result["follow_up_progress"] = r.FollowUpProgress
	}
	if r.SavedReport != "" {
		result["saved_report"] = r.SavedReport
	}
	if r.NextCommand != "" {
		result["next_command"] = r.NextCommand
	}
	return result
}

func (r debugVerificationReport) verificationTarget() *debugVerificationTarget {
	if target := r.VerificationTarget; target != nil && target.DeploymentID != "" {
		return target
	}
	if r.RecoveryVerification == nil {
		return nil
	}
	// Read earlier reports using their saved change and rollout evidence.
	switch {
	case r.Resume != nil && r.Resume.Rollout != nil && r.Resume.Rollout.DeploymentID != "":
		return &debugVerificationTarget{DeploymentID: r.Resume.Rollout.DeploymentID}
	case r.Change != nil && r.Change.DeploymentID != "":
		return &debugVerificationTarget{DeploymentID: r.Change.DeploymentID}
	case r.ChangeDetection != nil && r.ChangeDetection.DeploymentID != "":
		return &debugVerificationTarget{DeploymentID: r.ChangeDetection.DeploymentID}
	default:
		return nil
	}
}

func (r debugVerificationReport) failedReplacementDiff(cli string) *debugVerificationReleaseDiff {
	if r.RecoveryVerification == nil || r.Verdict != "still_failing" ||
		r.Change == nil || r.Change.Basis != "serving_rollout_completed" {
		return nil
	}
	target := r.verificationTarget()
	if target == nil || r.Change.DeploymentID != target.DeploymentID ||
		!deploymentIDPattern.MatchString(target.DeploymentID) || !deploymentIDPattern.MatchString(target.ReplacementOf) {
		return nil
	}
	deployment, _ := uuid.Parse(target.DeploymentID)
	previous, _ := uuid.Parse(target.ReplacementOf)
	if deployment == uuid.Nil || previous == uuid.Nil || deployment == previous {
		return nil
	}
	return &debugVerificationReleaseDiff{
		DeploymentID: target.DeploymentID, AgainstDeploymentID: target.ReplacementOf,
		Command: releaseDiffCommand(cli, r.App, target.DeploymentID, target.ReplacementOf),
	}
}

func (r debugVerificationReport) failedRequestAction(cli string) *debugVerificationRequestAction {
	if r.RecoveryVerification == nil || r.Verdict != "still_failing" {
		return nil
	}
	recovery := debugVerificationRequestHandoff(*r.RecoveryVerification)
	if recovery == nil {
		return nil
	}
	id, _ := recovery.Arguments["request_id"].(string)
	command := requestHandoffCommand(cli, r.App, mcpmanagement.RequestEvidenceRecovery(r.App, id))
	if command == "" {
		return nil
	}
	return &debugVerificationRequestAction{RequestID: id, Command: command}
}

func (r debugVerificationReport) bundleDigest() (string, error) {
	if r.Resume == nil || r.Resume.IncidentSHA256 == "" {
		return r.IncidentSHA256, nil
	}
	if r.IncidentSHA256 != "" && r.IncidentSHA256 != r.Resume.IncidentSHA256 {
		return "", errors.New("the report contains conflicting incident bundle fingerprints")
	}
	return r.Resume.IncidentSHA256, nil
}

func (r debugVerificationReport) replacement() *mcpmanagement.RecoveryRolloutReplacement {
	if r.RecoveryVerification == nil {
		return nil
	}
	if r.RolloutReplacement != nil {
		return r.RolloutReplacement
	}
	if r.Resume != nil {
		return r.ReplacementFor(r.Resume.Rollout)
	}
	return nil
}

func readDebugVerificationReport(path string) (debugVerificationReport, error) {
	file, err := openCustomerFile(path)
	if err != nil {
		return debugVerificationReport{}, err
	}
	defer func() { _ = file.Close() }()
	return decodeDebugVerificationReport(file)
}

func decodeDebugVerificationReport(file io.Reader) (debugVerificationReport, error) {
	var report debugVerificationReport
	raw, err := io.ReadAll(io.LimitReader(file, debugVerifyReportMaxBytes+1))
	if err != nil {
		return report, err
	}
	if len(raw) > debugVerifyReportMaxBytes {
		return report, errors.New("use a verification report of at most 512 KiB")
	}
	return decodeDebugVerificationReportData(raw, debugVerificationIncidentDigest(raw))
}

func decodeDebugVerificationReportData(raw []byte, fingerprint string) (debugVerificationReport, error) {
	var report debugVerificationReport
	if err := json.Unmarshal(raw, &report); err != nil {
		return report, fmt.Errorf("decode verification report JSON: %w", err)
	}
	if report.RecoveryVerification == nil || report.SchemaVersion != mcpmanagement.RecoveryVerificationSchema {
		return report, fmt.Errorf("expected a %s verification report from gregale debug verify", mcpmanagement.RecoveryVerificationSchema)
	}
	switch report.Verdict {
	case "recovered", "still_failing", "inconclusive":
	default:
		return report, errors.New("invalid verdict in verification report")
	}
	if report.Reason == "" || report.Summary == "" || report.CheckedAt.IsZero() {
		return report, errors.New("verification report is missing the reason, summary, or check time")
	}
	if report.Reason == debugVerifyWaitExpired {
		if !report.WaitTimedOut || report.Verdict != "inconclusive" {
			return report, errors.New("invalid wait timeout in verification report")
		}
	} else if report.App == "" || report.AppID == "" || report.Scope == "" ||
		(report.Latency == nil && report.Baseline.ErrorRatePct == nil) {
		return report, errors.New("verification report is missing the app scope or baseline")
	}
	// A saved command could refer to the creator's local profile or incident
	// path. Request inspection is rendered from the typed evidence instead.
	report.Next, report.NextCommand, report.SavedReport = nil, "", ""
	report.EvidenceCollection = nil
	report.artifactFingerprint = fingerprint
	return report, nil
}

type debugPinnedVerification struct {
	report  debugVerificationReport
	capture debugBundleReview
	err     error
}

func readDebugPinnedVerifications(captures []debugIncidentCapture, names []string, read debugIncidentArtifactReader, fingerprints ...string) map[string]debugPinnedVerification {
	matches := make(map[string]debugPinnedVerification, len(fingerprints))
	for _, fingerprint := range fingerprints {
		matches[fingerprint] = debugPinnedVerification{}
	}
	remaining := len(matches)
	for _, name := range names {
		artifact, err := loadDebugIncidentArtifact(name, read)
		match, wanted := matches[artifact.SHA256]
		if !wanted || match.report.RecoveryVerification != nil {
			continue
		}
		if err == nil {
			match, err = matchDebugPinnedVerification(artifact, captures)
		}
		if err != nil {
			matches[artifact.SHA256] = debugPinnedVerification{err: fmt.Errorf("report %q: %w", name, err)}
			continue
		}
		matches[artifact.SHA256] = match
		remaining--
		if remaining == 0 {
			break
		}
	}
	return matches
}

func matchDebugPinnedVerification(artifact debugIncidentArtifact, captures []debugIncidentCapture) (debugPinnedVerification, error) {
	report, err := decodeDebugVerificationReportData(artifact.data, artifact.SHA256)
	if err != nil {
		return debugPinnedVerification{}, err
	}
	for _, capture := range captures {
		if capture.review.BundleSchema != mcpmanagement.ScopedIncidentBundleSchema {
			continue
		}
		if _, err := debugHandoffAssociation(capture.review, report); err == nil {
			report.artifactName = artifact.Artifact
			return debugPinnedVerification{report: report, capture: capture.review}, nil
		}
	}
	return debugPinnedVerification{}, errors.New("the report does not match a saved capture in this incident")
}

func (match debugPinnedVerification) selectionError(label, fingerprint string) error {
	if match.report.RecoveryVerification != nil {
		return nil
	}
	if match.err != nil {
		return fmt.Errorf("%s with SHA-256 %s is unavailable: %w", label, fingerprint, match.err)
	}
	return fmt.Errorf("no readable %s with SHA-256 %s in this incident", label, fingerprint)
}

func finishDebugVerificationReport(report debugVerificationReport, directory *debugIncidentDirectory, output string, next func(string, *debugVerificationFollowUpProgress) string, offline bool, followUp *debugVerificationFollowUpTarget, afterSave func(string) *debugVerificationEvidenceCollection, guard func() error, render func(debugVerificationReport, bool) int) int {
	report.VerificationTarget = report.verificationTarget()
	report.FollowUpProgress = nil
	if directory != nil || output != "" {
		var err error
		if directory != nil {
			output, err = directory.appendReportIf(report, guard)
		} else {
			err = writeDebugVerificationReport(output, report)
		}
		if code, stop := debugIncidentPlanStopCode(err); stop {
			return code
		}
		if err != nil {
			return printErr("Could not save verification report", err)
		}
		report.SavedReport = output
		if directory != nil {
			report.artifactName = filepath.Base(output)
		}
		if !jsonOutput {
			_, _ = fmt.Fprintf(osStderr, "Saved verification report to %q.\n", output)
		}
		if followUp != nil && directory != nil {
			report.FollowUpProgress = directory.recordVerificationProgress(*followUp, filepath.Base(output), report.followUpStop)
		}
		if afterSave != nil {
			report.EvidenceCollection = afterSave(output)
		}
	}
	report.NextCommand = ""
	if next != nil {
		report.NextCommand = next(output, report.FollowUpProgress)
	}
	return render(report, offline)
}

func (d *debugIncidentDirectory) recordVerificationProgress(target debugVerificationFollowUpTarget, name string, stop error) *debugVerificationFollowUpProgress {
	progress := &debugVerificationFollowUpProgress{FollowUpNoteID: target.noteID, closed: stop != nil}
	saved, err := d.readReport(name)
	if err != nil {
		progress.Error = fmt.Sprintf("read saved verification: %v", err)
		return progress
	}
	progress.VerificationSHA256 = saved.artifactFingerprint
	if stop != nil {
		progress.Error = stop.Error()
		return progress
	}
	receipt, err := d.appendNoteWithFollowUpCheck(debugIncidentNote{
		SchemaVersion:      debugIncidentNoteSchema,
		IncidentSHA256:     target.incidentSHA256,
		Kind:               "test_result",
		Text:               fmt.Sprintf("Verification %s. %s", strings.ReplaceAll(saved.Verdict, "_", " "), saved.Summary),
		VerificationSHA256: saved.artifactFingerprint,
		ForFollowUp:        target.noteID,
	}, true)
	if err != nil {
		progress.Error = err.Error()
		progress.closed = errors.Is(err, errDebugFollowUpCompleted)
		return progress
	}
	progress.ResultNoteID = receipt.NoteID
	return progress
}

func writeDebugVerificationReport(path string, report debugVerificationReport) error {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return writeDebugVerificationReportAt(root, filepath.Base(path), report)
}

func writeDebugVerificationReportAt(root *os.Root, name string, report debugVerificationReport) error {
	var raw bytes.Buffer
	if err := writeJSONTo(&raw, report.document()); err != nil {
		return err
	}
	if raw.Len() > debugVerifyReportMaxBytes {
		return errors.New("verification report exceeds 512 KiB")
	}
	return writeNewDebugArtifact(root, name, raw.Bytes())
}
