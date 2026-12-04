package main

import (
	"errors"
	"flag"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

const debugHandoffSchema = "gregale.debug.handoff/v1"
const debugHandoffUsage = "usage: gregale debug handoff --from PATH [--verification PATH]...\n" +
	"       gregale debug handoff --archive PATH [--follow-up NOTE_ID [--until RFC3339]]\n" +
	"       gregale debug handoff --package DIR\n" +
	"       gregale debug handoff --incident-dir DIR [--follow-up NOTE_ID [--until RFC3339]]\n" +
	"       gregale debug handoff --latest [--app SLUG] [--environment ENV] [--root DIR] [--follow-up NOTE_ID [--until RFC3339]]"
const debugHandoffPackageHelp = "open a portable shift handoff and check its archives offline"
const debugHandoffFollowUpHelp = "review a saved follow-up by its exact note ID"
const debugHandoffUntilHelp = "review a follow-up before this RFC3339 timestamp (requires --follow-up)"

type debugHandoffReport struct {
	SchemaVersion      string                           `json:"schema_version"`
	Incident           debugBundleReview                `json:"incident"`
	Investigation      *debugIncidentInvestigation      `json:"investigation,omitempty"`
	SavedEvidence      *debugSavedInvestigationEvidence `json:"saved_evidence,omitempty"`
	Notes              []debugHandoffNote               `json:"notes,omitempty"`
	OpenFollowUps      []debugHandoffNote               `json:"open_follow_ups,omitempty"`
	Captures           []debugHandoffCapture            `json:"captures,omitempty"`
	Timeline           []debugHandoffCheck              `json:"timeline"`
	Latest             *debugHandoffCheck               `json:"latest,omitempty"`
	SavedRecoveryDiffs []debugHandoffSavedRecoveryDiff  `json:"saved_recovery_diffs,omitempty"`

	savedRecoveryDiffs map[debugRecoveryDiffPins]debugSavedRecoveryDiff
}

type debugHandoffCheck struct {
	debugVerificationComparisonSide
	Association           string                                 `json:"association"`
	Capture               string                                 `json:"capture,omitempty"`
	ChangeAt              time.Time                              `json:"change_at,omitzero"`
	RollbackOperationID   string                                 `json:"rollback_operation_id,omitempty"`
	RetryAt               *time.Time                             `json:"retry_at,omitempty"`
	ChangeDetection       *mcpmanagement.RecoveryChangeDetection `json:"change_detection,omitempty"`
	VerificationTarget    *debugVerificationTarget               `json:"verification_target,omitempty"`
	ReleaseDiff           *debugVerificationReleaseDiff          `json:"release_diff,omitempty"`
	InspectRequest        *debugVerificationRequestAction        `json:"inspect_request,omitempty"`
	InvestigationEvidence []debugVerificationInvestigation       `json:"investigation_evidence,omitempty"`
	EvidenceSummary       *debugVerificationEvidenceSummary      `json:"evidence_summary,omitempty"`
	OpenCheckCommand      string                                 `json:"open_check_command,omitempty"`
	NextEvidenceAction    *debugIncidentNextAction               `json:"next_evidence_action,omitempty"`
	Comparison            *debugHandoffComparison                `json:"comparison,omitempty"`
	RecoveryComparison    *debugHandoffRecoveryComparison        `json:"recovery_comparison,omitempty"`
	artifactFingerprint   string
}

type debugHandoffComparison struct {
	debugVerificationComparison
	Command string `json:"command,omitempty"`
}

type debugHandoffRecoveryComparison struct {
	debugHandoffComparison
	SkippedChecks             int                             `json:"skipped_checks"`
	SkippedInconclusiveChecks int                             `json:"skipped_inconclusive_checks"`
	ReleaseDiff               debugHandoffRecoveryReleaseDiff `json:"release_diff"`
}

type debugHandoffRecoveryReleaseDiff struct {
	PreviousDeploymentID string                           `json:"previous_deployment_id,omitempty"`
	CurrentDeploymentID  string                           `json:"current_deployment_id,omitempty"`
	Reason               string                           `json:"reason,omitempty"`
	Summary              string                           `json:"summary,omitempty"`
	Command              string                           `json:"command,omitempty"`
	SaveCommand          string                           `json:"save_command,omitempty"`
	SavedSource          *debugVerificationEvidenceSource `json:"saved_source,omitempty"`
	ViewCommand          string                           `json:"view_command,omitempty"`
}

type debugHandoffSavedRecoveryDiff struct {
	debugRecoveryDiffPins
	CollectedAt time.Time                       `json:"collected_at"`
	Source      debugVerificationEvidenceSource `json:"source"`
	ViewCommand string                          `json:"view_command,omitempty"`
	releaseDiff api.ReleaseDiff
}

type debugHandoffCapture struct {
	File          string    `json:"file"`
	CapturedAt    time.Time `json:"captured_at"`
	Status        string    `json:"status"`
	Finding       string    `json:"finding,omitempty"`
	WaitTimedOut  bool      `json:"wait_timed_out,omitempty"`
	BaselineReady bool      `json:"baseline_ready"`
}

func cmdDebugHandoff(args []string) int {
	fs := newFlagSet("debug handoff", flag.ContinueOnError)
	from := fs.String("from", "", "saved incident bundle JSON file")
	archivePath := fs.String("archive", "", "review an exported incident archive directly")
	packageDir := fs.String("package", "", debugHandoffPackageHelp)
	followUp := fs.String("follow-up", "", debugHandoffFollowUpHelp)
	until := fs.String("until", "", debugHandoffUntilHelp)
	selector := addDebugIncidentSelector(fs)
	var paths stringListFlag
	fs.Var(&paths, "verification", "saved verification report JSON file (repeatable)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	var fromSet, archiveSet, packageSet, directorySelectionSet, followUpSet, untilSet bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "from":
			fromSet = true
		case "archive":
			archiveSet = true
		case "package":
			packageSet = true
		case "follow-up":
			followUpSet = true
		case "until":
			untilSet = true
		case "incident-dir", "latest", "root", "app", "environment":
			directorySelectionSet = true
		}
	})
	if (!fromSet && !archiveSet && !packageSet && !directorySelectionSet) || fs.NArg() != 0 {
		PrintUsage(osStderr, debugHandoffUsage, debugCmdDocsTopic)
		return 1
	}
	if packageSet {
		if *packageDir == "" || fromSet || archiveSet || directorySelectionSet || followUpSet || untilSet || len(paths) > 0 {
			return printErr("Invalid handoff options", errors.New("use --package DIR on its own to open a portable shift handoff"))
		}
		return runDebugFollowUpPackage(*packageDir)
	}
	if followUpSet {
		if fromSet {
			return printErr("Invalid handoff options", errors.New("--follow-up requires a saved incident directory or archive"))
		}
		noteID, err := normalizeDebugIncidentSHA256(*followUp, "--follow-up")
		if err != nil {
			return printErr("Invalid follow-up ID", err)
		}
		*followUp = noteID
	}
	var cutoff *time.Time
	if untilSet {
		if !followUpSet {
			return printErr("Invalid handoff options", errors.New("--until requires --follow-up"))
		}
		parsed, err := parseDebugFollowUpUntil(*until)
		if err != nil {
			return printErr("Invalid follow-up review cutoff", err)
		}
		cutoff = &parsed
	}
	if archiveSet {
		if *archivePath == "" || fromSet || directorySelectionSet || len(paths) > 0 {
			return printErr("Invalid handoff options", errors.New("use --archive PATH on its own to select the incident and verification history"))
		}
		archive, err := readDebugIncidentArchive(*archivePath)
		if err != nil {
			return printErr("Could not read the incident archive", err)
		}
		report, err := archive.handoff()
		if err != nil {
			return printErr("Could not verify the incident archive", err)
		}
		return writeDebugHandoff(report, "--archive", *archivePath, *followUp, cutoff)
	}
	if fromSet {
		if *from == "" || directorySelectionSet {
			return printErr("Invalid handoff options", errors.New("choose --from PATH, --incident-dir DIR, or --latest"))
		}
		incident, err := readDebugBundleReview(*from)
		if err != nil {
			return printErr("Could not read incident bundle", err)
		}
		report, err := assembleDebugHandoff(incident, nil, paths, readDebugVerificationReport, nil, nil)
		if err != nil {
			return printErr("Could not assemble incident handoff", err)
		}
		return writeDebugHandoff(report, "", "", "", nil)
	}
	if len(paths) > 0 {
		return printErr("Invalid handoff options", errors.New("--verification requires --from"))
	}
	if err := selector.validate(fs); err != nil {
		return printErr("Invalid handoff options", err)
	}
	selected, err := selector.selectDirectory()
	if err != nil {
		return printErr("Could not select an incident directory", err)
	}
	dir, err := openDebugIncidentDirectory(selected.IncidentDir, false)
	if err != nil {
		return printErr("Could not open incident directory", err)
	}
	defer func() { _ = dir.root.Close() }()
	report, err := dir.handoff()
	if err != nil {
		return printErr("Could not assemble incident handoff", err)
	}
	if selector.latest && (report.Incident.App != selected.App || report.Incident.Scope != selected.Scope) {
		return printErr("Could not select the latest incident", errors.New("the saved app or environment changed during selection"))
	}
	return writeDebugHandoff(report, "--incident-dir", dir.path, *followUp, cutoff)
}

func (d *debugIncidentDirectory) handoff() (debugHandoffReport, error) {
	names, err := d.artifactNames(debugVerificationInvestigationPrefix)
	if err != nil {
		return debugHandoffReport{}, fmt.Errorf("read investigation history: %w", err)
	}
	paths, err := d.reportNames()
	if err != nil {
		return debugHandoffReport{}, fmt.Errorf("read verification history: %w", err)
	}
	captures, incident, err := d.captureHistory()
	if err != nil {
		return debugHandoffReport{}, fmt.Errorf("read capture history: %w", err)
	}
	return assembleDebugHandoff(incident, captures, paths, d.readReport, names, d.readEvidence)
}

func writeDebugHandoff(report debugHandoffReport, selector, path, followUpID string, until *time.Time) int {
	if followUpID != "" {
		return writeDebugFollowUpReview(report, selector, path, followUpID, until)
	}
	for i := range report.Notes {
		report.Notes[i].setCommands(selector, path)
	}
	report.OpenFollowUps = openDebugFollowUps(report.Notes)
	for _, saved := range report.savedRecoveryDiffs {
		source := saved.source()
		report.SavedRecoveryDiffs = append(report.SavedRecoveryDiffs, debugHandoffSavedRecoveryDiff{
			debugRecoveryDiffPins: saved.debugRecoveryDiffPins, CollectedAt: saved.CollectedAt, Source: source,
			ViewCommand: source.reopenCommand(selector, path), releaseDiff: saved.ReleaseDiff,
		})
	}
	slices.SortFunc(report.SavedRecoveryDiffs, func(a, b debugHandoffSavedRecoveryDiff) int {
		if order := a.CollectedAt.Compare(b.CollectedAt); order != 0 {
			return order
		}
		return strings.Compare(a.Source.Artifact, b.Source.Artifact)
	})
	for i := range report.Timeline {
		check := &report.Timeline[i]
		check.EvidenceSummary.setCommands(selector, path)
		if selector != "" && check.EvidenceSummary != nil && check.artifactFingerprint != "" {
			check.OpenCheckCommand = "gregale debug evidence " + selector + " " + recoveryArgument(path) +
				" --summary --verification-sha256 " + recoveryArgument(check.artifactFingerprint)
			if selector == "--incident-dir" {
				check.NextEvidenceAction = check.nextEvidenceAction(path)
			}
		}
		if i == 0 {
			continue
		}
		previous := &report.Timeline[i-1]
		comparison := debugHandoffComparison{
			debugVerificationComparison: compareDebugVerificationMeasurements(previous.debugVerificationComparisonSide, check.debugVerificationComparisonSide),
		}
		comparison.setPins(previous.artifactFingerprint, check.artifactFingerprint, selector, path)
		check.Comparison = &comparison
		if check.Verdict == "recovered" {
			check.RecoveryComparison = compareDebugHandoffRecovery(report.Timeline[:i], check, selector, path)
			if recovery := check.RecoveryComparison; recovery != nil && recovery.ReleaseDiff.Command != "" {
				pins := debugRecoveryDiffPins{CurrentSHA256: recovery.CurrentSHA256, PreviousSHA256: recovery.PreviousSHA256}
				saved := report.savedRecoveryDiffs[pins]
				recovery.ReleaseDiff.setSavedEvidence(pins, saved, selector, path)
			}
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(report))
	}
	if _, err := fmt.Fprint(osStdout, renderDebugHandoffMarkdown(report)); err != nil {
		return printErr("Could not write incident handoff", err)
	}
	return 0
}

func (diff *debugHandoffRecoveryReleaseDiff) setSavedEvidence(pins debugRecoveryDiffPins, saved debugSavedRecoveryDiff, selector, path string) {
	if !saved.CollectedAt.IsZero() {
		source := saved.source()
		diff.SavedSource = &source
		diff.ViewCommand = source.reopenCommand(selector, path)
		return
	}
	if selector == "--incident-dir" && pins.CurrentSHA256 != "" && pins.PreviousSHA256 != "" {
		base := deployRecoveryCLI()
		if projectOrganization != "" {
			base += " --org " + recoveryArgument(projectOrganization)
		}
		diff.SaveCommand = base + " debug investigate --incident-dir " + recoveryArgument(path) +
			" --verification-sha256 " + pins.CurrentSHA256 + " --against-sha256 " + pins.PreviousSHA256 + " --save"
	}
}

func (comparison *debugHandoffComparison) setPins(previous, current, selector, path string) {
	comparison.PreviousSHA256, comparison.CurrentSHA256 = previous, current
	if selector != "" && previous != "" && current != "" {
		comparison.Command = "gregale debug verify " + selector + " " + recoveryArgument(path) +
			" --verification-sha256 " + current + " --against-sha256 " + previous
	}
}

func compareDebugHandoffRecovery(history []debugHandoffCheck, recovered *debugHandoffCheck, selector, path string) *debugHandoffRecoveryComparison {
	var inconclusive int
	current := recovered.debugVerificationComparisonSide
	for i := len(history) - 1; i >= 0; i-- {
		previous := &history[i]
		before := previous.debugVerificationComparisonSide
		switch previous.Verdict {
		case "inconclusive":
			inconclusive++
		case "recovered":
			if reason, _ := debugVerificationComparisonScopeLimit(before, current); reason == "" {
				return nil
			}
		case "still_failing":
			comparison := compareDebugVerificationMeasurements(before, current)
			if !comparison.Comparable {
				continue
			}
			result := &debugHandoffRecoveryComparison{
				debugHandoffComparison:    debugHandoffComparison{debugVerificationComparison: comparison},
				SkippedChecks:             len(history) - i - 1,
				SkippedInconclusiveChecks: inconclusive,
				ReleaseDiff:               recoveryServingReleaseDiff(before, current),
			}
			result.setPins(previous.artifactFingerprint, recovered.artifactFingerprint, selector, path)
			return result
		}
	}
	return nil
}

func recoveryServingReleaseDiff(before, after debugVerificationComparisonSide) debugHandoffRecoveryReleaseDiff {
	previous := exactMeasuredDeploymentID(before.measuredServingDeployments)
	current := exactMeasuredDeploymentID(after.measuredServingDeployments)
	diff := debugHandoffRecoveryReleaseDiff{PreviousDeploymentID: previous, CurrentDeploymentID: current}
	switch {
	case len(before.measuredServingDeployments) > 1 || len(after.measuredServingDeployments) > 1:
		diff.Reason = "mixed_serving_releases"
		diff.Summary = "At least one check measured traffic across multiple serving releases."
	case previous == "" || current == "":
		diff.Reason = "serving_release_unavailable"
		diff.Summary = "At least one measurement lacks an exact serving deployment ID."
	case previous == current:
		diff.Reason = "same_release"
		diff.Summary = "Both checks measured the same serving release."
	default:
		diff.Command = debugReleaseDiffCommand(after.App, current, previous)
	}
	return diff
}

func exactMeasuredDeploymentID(ids []string) string {
	if len(ids) != 1 || !deploymentIDPattern.MatchString(ids[0]) {
		return ""
	}
	id, err := uuid.Parse(ids[0])
	if err != nil || id == uuid.Nil {
		return ""
	}
	return id.String()
}

func (check debugHandoffCheck) nextEvidenceAction(path string) *debugIncidentNextAction {
	history := summarizeDebugVerificationInvestigations(check.InvestigationEvidence)
	var action debugIncidentNextAction
	var flag string
	switch {
	case history.CollectedAt.IsZero():
		action.Kind, action.Reason, flag = "collect_investigation", "investigation_not_collected", "--save"
	case history.retryRequest() || history.retryDiff():
		action.Kind, action.Reason, flag = "retry_investigation", "investigation_read_retryable", "--retry-missing"
	default:
		return nil
	}
	base := deployRecoveryCLI()
	if projectOrganization != "" {
		base += " --org " + recoveryArgument(projectOrganization)
	}
	action.Command = base + " debug investigate --incident-dir " + recoveryArgument(path) +
		" --verification-sha256 " + check.artifactFingerprint + " " + flag
	return &action
}

func assembleDebugHandoff(incident debugBundleReview, captures []debugIncidentCapture, paths []string, readReport func(string) (debugVerificationReport, error), evidenceNames []string, readEvidence func(string) ([]byte, error)) (debugHandoffReport, error) {
	incident.Verification.NextCommand = ""
	report := debugHandoffReport{
		SchemaVersion: debugHandoffSchema, Incident: incident, Timeline: make([]debugHandoffCheck, 0, len(paths)),
		SavedEvidence: incident.savedEvidence,
	}
	if lead := incident.investigation; lead != nil {
		summary := *lead
		summary.Command = ""
		report.Investigation = &summary
	}
	if len(paths) != 0 && incident.BundleSchema != mcpmanagement.ScopedIncidentBundleSchema {
		return report, errors.New("use the scoped incident bundle that supplied the verification baseline")
	}
	investigations, err := readDebugVerificationInvestigations(evidenceNames, readEvidence)
	if err != nil {
		return report, err
	}
	if len(captures) > 1 {
		for _, capture := range captures {
			review := capture.review
			report.Captures = append(report.Captures, debugHandoffCapture{
				File: capture.name, CapturedAt: review.CapturedAt, Status: review.Status, Finding: review.Finding,
				WaitTimedOut: review.WaitTimedOut, BaselineReady: review.Verification.Ready,
			})
		}
	}
	matchedInvestigations := make(map[string]bool, len(investigations))
	verifications := make(map[string]debugVerificationReport, len(paths))
	for _, path := range paths {
		verification, err := readReport(path)
		if err != nil {
			return report, fmt.Errorf("verification report %q: %w", path, err)
		}
		association, err := debugHandoffAssociation(incident, verification)
		var captureFile string
		if len(captures) > 1 {
			for _, source := range captures {
				match, matchErr := debugHandoffAssociation(source.review, verification)
				if matchErr == nil {
					captureFile, association, err = source.name, match, nil
					break
				}
			}
		}
		if err != nil {
			return report, fmt.Errorf("verification report %q: %w", path, err)
		}
		check := debugHandoffCheck{
			debugVerificationComparisonSide: summarizeDebugVerificationReport(verification),
			Association:                     association,
			Capture:                         captureFile,
			RetryAt:                         verification.RetryAt,
			ChangeDetection:                 verification.ChangeDetection,
			VerificationTarget:              verification.verificationTarget(),
			ReleaseDiff:                     verification.failedReplacementDiff("gregale"),
			artifactFingerprint:             verification.artifactFingerprint,
		}
		if check.ReleaseDiff != nil {
			check.InspectRequest = verification.failedRequestAction("gregale")
		}
		if items := investigations[verification.artifactFingerprint]; len(items) != 0 {
			for _, item := range items {
				if !item.matches(verification) {
					return report, fmt.Errorf("investigation evidence does not match verification report %q", path)
				}
			}
			check.InvestigationEvidence = items
			matchedInvestigations[verification.artifactFingerprint] = true
		}
		if check.ReleaseDiff != nil {
			verification.artifactName = filepath.Base(path)
			history := summarizeDebugVerificationInvestigations(check.InvestigationEvidence)
			check.EvidenceSummary = summarizeFailedReplacementEvidence(verification, history, check.InspectRequest != nil)
		}
		if change := verification.Change; change != nil {
			check.ChangeAt = change.At
		}
		if rollback := verification.RollbackOperation; rollback != nil {
			check.RollbackOperationID = rollback.ID
		}
		verifications[check.artifactFingerprint] = verification
		report.Timeline = append(report.Timeline, check)
	}
	if len(matchedInvestigations) != len(investigations) {
		return report, errors.New("investigation evidence is missing its original verification report")
	}
	if len(evidenceNames) != 0 {
		checks := make(map[string]debugVerificationComparisonSide, len(report.Timeline))
		for _, check := range report.Timeline {
			checks[check.artifactFingerprint] = check.debugVerificationComparisonSide
		}
		report.savedRecoveryDiffs, err = readSavedDebugRecoveryDiffs(evidenceNames, readEvidence, checks)
		if err != nil {
			return report, err
		}
		report.Notes, err = readDebugHandoffNotes(debugOriginalIncident(captures), paths, evidenceNames, report.Timeline, readEvidence)
		if err != nil {
			return report, err
		}
	}
	slices.SortStableFunc(report.Timeline, func(left, right debugHandoffCheck) int {
		return left.CheckedAt.Compare(right.CheckedAt)
	})
	if len(report.Timeline) > 0 {
		report.Latest = &report.Timeline[len(report.Timeline)-1]
		// Keep history ordered while using the strongest retry for this check.
		for i := len(report.Timeline) - 2; i >= 0; i-- {
			candidate := &report.Timeline[i]
			if !candidate.CheckedAt.Equal(report.Latest.CheckedAt) {
				break
			}
			if candidate.Capture == report.Latest.Capture &&
				verifications[report.Latest.artifactFingerprint].canUseRetryFrom(verifications[candidate.artifactFingerprint], false) {
				report.Latest = candidate
			}
		}
	}
	return report, nil
}

func debugHandoffAssociation(incident debugBundleReview, report debugVerificationReport) (string, error) {
	digest, err := report.bundleDigest()
	if err != nil {
		return "", err
	}
	if digest != "" {
		if digest != incident.incidentDigest {
			return "", errors.New("incident fingerprint mismatch. Use the bundle that produced this report")
		}
		if report.Reason != debugVerifyWaitExpired && (report.App != incident.App || report.Scope != incident.Scope) {
			return "", errors.New("the verification scope differs from the incident bundle")
		}
		return "bundle_digest", nil
	}
	if incident.baseline != nil && debugHandoffBaselineMatches(incident.baseline, report.RecoveryVerification) {
		return "saved_baseline", nil
	}
	return "", errors.New("report has no incident fingerprint or matching saved baseline")
}

func debugHandoffBaselineMatches(expected, actual *mcpmanagement.RecoveryVerification) bool {
	if expected.App != actual.App || expected.AppID != actual.AppID || expected.Scope != actual.Scope ||
		expected.ProjectID != actual.ProjectID || expected.EnvironmentID != actual.EnvironmentID ||
		!reflect.DeepEqual(expected.Route, actual.Route) {
		return false
	}
	if expected.Latency != nil && actual.Latency != nil {
		before, report := expected.Latency, actual.Latency
		if !debugHandoffLatencyWindowMatches(before.Before, report.Before) || !debugHandoffLatencyWindowMatches(before.Regressed, report.Regressed) {
			return false
		}
		var baseStartup, baseRegressed, reportStartup, reportRegressed *mcpmanagement.RecoveryLatencyStartupWindow
		if startup := before.StartupBreakdown; startup != nil {
			baseStartup, baseRegressed = startup.Before, startup.Regressed
		}
		if startup := report.StartupBreakdown; startup != nil {
			reportStartup, reportRegressed = startup.Before, startup.Regressed
		}
		return reflect.DeepEqual(baseStartup, reportStartup) && reflect.DeepEqual(baseRegressed, reportRegressed)
	}
	if expected.Latency != nil || actual.Latency != nil {
		return false
	}
	base, report := expected.Baseline, actual.Baseline
	baseServing, reportServing := slices.Clone(base.ServingDeploymentIDs), slices.Clone(report.ServingDeploymentIDs)
	slices.Sort(baseServing)
	slices.Sort(reportServing)
	return base.WindowSeconds == report.WindowSeconds && base.RequestCount == report.RequestCount && base.ServerErrors == report.ServerErrors &&
		base.MetricsAsOf.Equal(report.MetricsAsOf) && base.EvaluatedAt.Equal(report.EvaluatedAt) && slices.Equal(baseServing, reportServing)
}

func debugHandoffLatencyWindowMatches(left, right api.DebugRouteLatencyWindow) bool {
	return left.WindowStart.Equal(right.WindowStart) && left.WindowEnd.Equal(right.WindowEnd) &&
		left.DeploymentID == right.DeploymentID && left.RequestCount == right.RequestCount && left.P95MS == right.P95MS
}

func renderDebugHandoffMarkdown(report debugHandoffReport) string {
	var out strings.Builder
	incident := report.Incident
	heading := debugHandoffText(incident.App)
	if incident.Scope != "" {
		heading += " (" + debugHandoffText(incident.Scope) + ")"
	}
	_, _ = fmt.Fprintf(&out, "# Incident handoff for %s\n\n", heading)
	_, _ = fmt.Fprintf(&out, "- **Captured** %s (%s)\n", incident.CapturedAt.Format(time.RFC3339Nano), debugHandoffText(incident.Status))
	if incident.WaitTimedOut {
		_, _ = fmt.Fprintln(&out, "- **Capture wait** Expired")
	}
	if incident.Finding != "" {
		_, _ = fmt.Fprintf(&out, "- **Finding** %s\n", debugHandoffText(incident.Finding))
	}
	if r := incident.Route; r != nil {
		_, _ = fmt.Fprintf(&out, "- **Route** %s\n", debugHandoffText(r.Method+" "+r.Path))
	}
	if w := incident.Window; w != nil {
		_, _ = fmt.Fprintf(&out, "- **Evidence window** %s to %s\n", w.Start.Format(time.RFC3339Nano), w.End.Format(time.RFC3339Nano))
	}
	if len(incident.ServingReleases) > 0 {
		_, _ = fmt.Fprintf(&out, "- **Serving releases** %s\n", debugHandoffText(strings.Join(incident.ServingReleases, ", ")))
	}
	if r := incident.FailedRelease; r != nil {
		_, _ = fmt.Fprintf(&out, "- **Failed release** %s", debugHandoffText(r.DeploymentID))
		if r.FailureStage != "" {
			_, _ = fmt.Fprintf(&out, " (%s)", debugHandoffText(strings.ReplaceAll(r.FailureStage, "_", " ")))
		}
		_, _ = fmt.Fprintln(&out)
	}
	if request := incident.Request; request != nil {
		id := request.RequestID
		if id == "" {
			id = request.RowID
		}
		_, _ = fmt.Fprintf(&out, "- **Retained request** %s\n", debugHandoffText(id))
	}
	renderDebugHandoffFollowUps(&out, report.OpenFollowUps)
	renderDebugHandoffNotes(&out, report.Notes)
	if lead := report.Investigation; lead != nil {
		_, _ = fmt.Fprintf(&out, "\n## Where to look first\n\n**%s**\n\n%s\n",
			debugHandoffText(lead.Label), debugHandoffText(lead.Summary))
		saved := report.SavedEvidence
		if lead.RequestID != "" && (saved == nil || saved.Request == nil) {
			_, _ = fmt.Fprintf(&out, "\n- **Request to inspect** %s\n", debugHandoffText(lead.RequestID))
		}
		if lead.DeploymentID != "" && (saved == nil || saved.ReleaseDiff == nil) {
			_, _ = fmt.Fprintf(&out, "\n- **Releases to compare** %s → %s\n", debugHandoffText(lead.Against), debugHandoffText(lead.DeploymentID))
		}
		if saved != nil {
			_, _ = fmt.Fprintf(&out, "\n**Saved evidence** captured %s\n\n", saved.CapturedAt.Format(time.RFC3339Nano))
			for _, line := range saved.lines() {
				_, _ = fmt.Fprintf(&out, "- %s\n", debugHandoffText(line))
			}
		}
	}
	var gaps []string
	for _, section := range incident.Evidence {
		if section.hasGap() {
			gap := strings.ReplaceAll(section.Section+" — "+section.Status, "_", " ")
			if section.Reason != "" {
				gap += " (" + strings.ReplaceAll(section.Reason, "_", " ") + ")"
			}
			gaps = append(gaps, debugHandoffText(gap))
		}
	}
	if len(gaps) > 0 {
		_, _ = fmt.Fprint(&out, "\n## Gaps at capture\n\n")
		for _, gap := range gaps {
			_, _ = fmt.Fprintln(&out, "- "+gap)
		}
	}
	if len(report.Captures) > 0 {
		_, _ = fmt.Fprint(&out, "\n## Capture history\n\n| Captured at | Status | Finding | Verification baseline |\n|---|---|---|---|\n")
		for _, capture := range report.Captures {
			status := capture.Status
			if capture.WaitTimedOut {
				status += " · wait expired"
			}
			baseline := "Pending"
			if capture.BaselineReady {
				baseline = "Ready"
			} else if capture.Status == "ok" {
				baseline = "Unavailable"
			}
			_, _ = fmt.Fprintf(&out, "| %s | %s | %s | %s |\n", capture.CapturedAt.Format(time.RFC3339Nano),
				debugHandoffText(status), debugHandoffText(capture.Finding), baseline)
		}
	}
	if report.Latest == nil {
		_, _ = fmt.Fprintf(&out, "\n## Verification\n\n%s\n", debugHandoffText(incident.Verification.Summary))
		return out.String()
	}
	latest := report.Latest
	_, _ = fmt.Fprintf(&out, "\n## Latest verification\n\n**%s** at %s.",
		debugHandoffText(latest.verdictLabel()), latest.CheckedAt.Format(time.RFC3339Nano))
	if latest.EvidenceSummary == nil {
		_, _ = fmt.Fprint(&out, " "+debugHandoffText(latest.Summary))
	}
	_, _ = fmt.Fprintln(&out)
	if detection := latest.ChangeDetection; detection != nil {
		if detection.Summary != "" && detection.Summary != latest.Summary {
			_, _ = fmt.Fprintf(&out, "\n%s\n", debugHandoffText(detection.Summary))
		}
		if len(detection.ServingDeploymentIDs) != 0 {
			_, _ = fmt.Fprintf(&out, "\n- **Serving deployments** %s\n", debugHandoffText(strings.Join(detection.ServingDeploymentIDs, ", ")))
		}
	}
	if latest.RetryAt != nil && latest.Verdict == "inconclusive" {
		_, _ = fmt.Fprintf(&out, "\nThe report recorded the next check for %s.\n", latest.RetryAt.Format(time.RFC3339Nano))
	}
	if diff := latest.ReleaseDiff; diff != nil {
		_, _ = fmt.Fprintf(&out, "\n- **Compare releases** %s\n", debugHandoffText(diff.Command))
	}
	if inspect := latest.InspectRequest; inspect != nil {
		_, _ = fmt.Fprintf(&out, "- **Inspect failing request** %s\n", debugHandoffText(inspect.Command))
	}
	if summary := latest.EvidenceSummary; summary != nil {
		_, _ = fmt.Fprint(&out, "\n## What the evidence shows\n\n")
		for _, finding := range summary.Findings {
			_, _ = fmt.Fprintf(&out, "- %s %s\n", debugHandoffText(finding.Summary), debugHandoffEvidenceLink(finding.Source))
			if finding.Command != "" {
				_, _ = fmt.Fprintln(&out, "  "+debugHandoffEvidenceCommand(finding.Command))
			}
		}
		for _, gap := range summary.Gaps {
			_, _ = fmt.Fprintf(&out, "- **Evidence gap** %s %s\n", debugHandoffText(gap.Summary), debugHandoffEvidenceLink(gap.Source))
			if gap.Command != "" {
				_, _ = fmt.Fprintln(&out, "  "+debugHandoffEvidenceCommand(gap.Command))
			}
		}
	}
	_, _ = fmt.Fprint(&out, "\n## Verification timeline\n\n")
	showCheckCommands := slices.ContainsFunc(report.Timeline, func(check debugHandoffCheck) bool { return check.OpenCheckCommand != "" })
	header := "| Reported at | Verdict | Reason | Evidence window | Observation | Verification target | Serving releases |"
	divider := "|---|---|---|---|---|---|---|"
	if showCheckCommands {
		header += " Evidence |"
		divider += "---|"
	}
	if len(report.Timeline) > 1 {
		header += " Since previous check |"
		divider += "---|"
	}
	_, _ = fmt.Fprintln(&out, header)
	_, _ = fmt.Fprintln(&out, divider)
	for _, check := range report.Timeline {
		start, end := check.windowLabels()
		window := "—"
		if start != "" {
			window = start + " to " + end
		}
		releases := strings.Join(check.ServingDeployments, ", ")
		if releases == "" {
			releases = "—"
		}
		target := "—"
		if check.VerificationTarget != nil {
			target = check.VerificationTarget.DeploymentID
			if previous := check.VerificationTarget.ReplacementOf; previous != "" {
				target += " (replaces " + previous + ")"
			}
		}
		_, _ = fmt.Fprintf(&out, "| %s | %s | %s | %s | %s | %s | %s |", check.CheckedAt.Format(time.RFC3339Nano), debugHandoffText(check.verdictLabel()),
			debugHandoffText(strings.ReplaceAll(check.Reason, "_", " ")), window, check.observationLabel(), debugHandoffText(target), debugHandoffText(releases))
		if showCheckCommands {
			cell := "—"
			if check.OpenCheckCommand != "" {
				cell = "**Open this check** " + debugHandoffEvidenceCommand(strings.ReplaceAll(check.OpenCheckCommand, "|", "\\|"))
				if action := check.NextEvidenceAction; action != nil {
					label := "Collect evidence"
					if action.Kind == "retry_investigation" {
						label = "Retry missing reads"
					}
					cell += "<br>**" + label + "** " + debugHandoffEvidenceCommand(strings.ReplaceAll(action.Command, "|", "\\|"))
				}
			}
			_, _ = fmt.Fprintf(&out, " %s |", cell)
		}
		if len(report.Timeline) > 1 {
			cell := "—"
			if comparison := check.Comparison; comparison != nil {
				cell = debugHandoffText(comparison.label())
				if comparison.Command != "" {
					cell += "<br>**Compare with previous check** " +
						debugHandoffEvidenceCommand(strings.ReplaceAll(comparison.Command, "|", "\\|"))
				}
			}
			if recovery := check.RecoveryComparison; recovery != nil {
				if recovery.SkippedChecks == 0 {
					cell = "**Recovered since last failure**<br>" + cell
				} else {
					cell += "<br>**Recovered since last failure** · " + debugHandoffText(recovery.changeLabel())
					cell += fmt.Sprintf(" · %d intervening check%s (%d inconclusive)", recovery.SkippedChecks,
						pluralOne(recovery.SkippedChecks), recovery.SkippedInconclusiveChecks)
					if recovery.Command != "" {
						cell += "<br>**Compare with last failure** " +
							debugHandoffEvidenceCommand(strings.ReplaceAll(recovery.Command, "|", "\\|"))
					}
				}
				diff := recovery.ReleaseDiff
				cell += "<br>**What changed before recovery?** · "
				if diff.Command != "" {
					cell += "**Compare serving releases** (live) " +
						debugHandoffEvidenceCommand(strings.ReplaceAll(diff.Command, "|", "\\|"))
					if diff.ViewCommand != "" {
						cell += "<br>**View saved recovery diff** " +
							debugHandoffEvidenceCommand(strings.ReplaceAll(diff.ViewCommand, "|", "\\|"))
					} else if diff.SaveCommand != "" {
						cell += "<br>**Save recovery diff** " +
							debugHandoffEvidenceCommand(strings.ReplaceAll(diff.SaveCommand, "|", "\\|"))
					}
				} else {
					cell += debugHandoffText(diff.Summary)
				}
			}
			_, _ = fmt.Fprintf(&out, " %s |", cell)
		}
		_, _ = fmt.Fprintln(&out)
	}
	if slices.ContainsFunc(report.Timeline, func(check debugHandoffCheck) bool { return len(check.InvestigationEvidence) != 0 }) {
		_, _ = fmt.Fprint(&out, "\n## Saved verification evidence\n")
		for _, check := range report.Timeline {
			for _, item := range check.InvestigationEvidence {
				_, _ = fmt.Fprintf(&out, "\n**Check at %s** · Evidence collected %s · %s\n\n",
					check.CheckedAt.Format(time.RFC3339), item.CollectedAt.Format(time.RFC3339), debugHandoffText(item.artifact.Artifact))
				for _, line := range item.lines() {
					_, _ = fmt.Fprintln(&out, "- "+debugHandoffText(line))
				}
			}
		}
	}
	if len(report.SavedRecoveryDiffs) != 0 {
		_, _ = fmt.Fprint(&out, "\n## Saved recovery release diffs\n")
		for _, saved := range report.SavedRecoveryDiffs {
			_, _ = fmt.Fprintf(&out, "\n**Diff saved %s**\n\n", saved.CollectedAt.Format(time.RFC3339))
			_, _ = fmt.Fprintln(&out, "- Failed verification `"+saved.PreviousSHA256+"`")
			_, _ = fmt.Fprintln(&out, "- Recovered verification `"+saved.CurrentSHA256+"`")
			for _, line := range releaseDiffLines(saved.releaseDiff) {
				_, _ = fmt.Fprintln(&out, "- "+debugHandoffText(line))
			}
		}
	}
	return out.String()
}

func (comparison debugHandoffComparison) label() string {
	verdicts := strings.ReplaceAll(comparison.Previous.Verdict+" → "+comparison.Current.Verdict, "_", " ")
	return verdicts + " · " + comparison.changeLabel()
}

func (comparison debugHandoffComparison) changeLabel() string {
	before, after := comparison.Previous, comparison.Current
	var change string
	switch {
	case !comparison.Comparable:
		change = comparison.Summary
	case comparison.Delta.P95MS != nil:
		change = fmt.Sprintf("p95 %d → %d ms (%+d ms)", *before.P95MS, *after.P95MS, *comparison.Delta.P95MS)
	default:
		change = fmt.Sprintf("5xx %.2f%% → %.2f%% (%+.2f pp)", *before.ErrorRatePct, *after.ErrorRatePct, *comparison.Delta.ErrorRatePercentagePoints)
	}
	if before.RequestCount != nil && after.RequestCount != nil {
		change += fmt.Sprintf(" · %d → %d requests", *before.RequestCount, *after.RequestCount)
	}
	return change
}

func debugHandoffEvidenceLink(source debugVerificationEvidenceSource) string {
	section := "latest-verification"
	if source.Kind == "investigation" {
		section = "saved-verification-evidence"
	}
	return fmt.Sprintf("[%s](#%s)", debugHandoffText(source.location()), section)
}

func debugHandoffEvidenceCommand(command string) string {
	fence := "`"
	for strings.Contains(command, fence) {
		fence += "`"
	}
	return fence + " " + mcpSafeTerminalText(command) + " " + fence
}

func (check debugHandoffCheck) verdictLabel() string {
	verdict := strings.ReplaceAll(check.Verdict, "_", " ")
	if check.StartupGroup != "" {
		verdict += " (" + check.StartupGroup + ")"
	}
	if check.WaitTimedOut {
		verdict += " · wait expired"
	}
	return verdict
}

func (check debugHandoffCheck) observationLabel() string {
	if check.RequestCount == nil {
		return "—"
	}
	switch {
	case check.ErrorRatePct != nil && check.ServerErrors != nil:
		return fmt.Sprintf("%d/%d 5xx (%.2f%%)", *check.ServerErrors, *check.RequestCount, *check.ErrorRatePct)
	case check.P95MS != nil:
		return fmt.Sprintf("p95 %d ms · %d requests", *check.P95MS, *check.RequestCount)
	default:
		return fmt.Sprintf("%d requests", *check.RequestCount)
	}
}

func debugHandoffText(value string) string {
	return previewSourceDisplay(strings.NewReplacer("\n", " ", "\r", " ", "\t", " ").Replace(value), true)
}
