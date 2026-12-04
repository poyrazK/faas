package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

const debugIncidentContinuationSchema = "gregale.debug.incident-continuation/v1"
const debugIncidentOutsideWaitBudget = "outside_wait_budget"
const debugIncidentPlanChanged = "plan_changed"
const debugIncidentFollowUpUnavailable = "follow_up_unavailable"

type debugIncidentContinuation struct {
	debugIncidentStatus
	IncidentDir        string                               `json:"incident_dir"`
	ActionTaken        string                               `json:"action_taken"`
	EvidenceCollection *debugVerificationEvidenceCollection `json:"evidence_collection,omitempty"`
	FollowUpProgress   *debugVerificationFollowUpProgress   `json:"follow_up_progress,omitempty"`
}

type debugIncidentContinuationPlan struct {
	Action        string `json:"planned_action"`
	Command       string `json:"planned_command,omitempty"`
	Reason        string `json:"plan_reason,omitempty"`
	Fingerprint   string `json:"plan_fingerprint,omitempty"`
	Outcome       string `json:"outcome,omitempty"`
	SaveOnFailure bool   `json:"save_on_failure,omitempty"`
	apiBase       string
}

// A guarded stage validates its actual inputs before starting a live check.
type debugIncidentContinuationCheck func(capture, verification string) (code int, stop bool)

type debugIncidentPlanStopped int

func (debugIncidentPlanStopped) Error() string {
	return "incident continuation stopped by its plan guard"
}

func debugIncidentPlanStopCode(err error) (int, bool) {
	var stopped debugIncidentPlanStopped
	ok := errors.As(err, &stopped)
	return int(stopped), ok
}

func (check debugIncidentContinuationCheck) guard(capture, verification string) func() error {
	if check == nil {
		return nil
	}
	return func() error {
		if code, stop := check(capture, verification); stop {
			return debugIncidentPlanStopped(code)
		}
		return nil
	}
}

type debugIncidentContinuationPreview struct {
	debugIncidentContinuation
	debugIncidentContinuationPlan
}

type debugIncidentContinuationNoAction struct {
	SchemaVersion   string                  `json:"schema_version"`
	App             string                  `json:"app"`
	Scope           string                  `json:"scope"`
	Root            string                  `json:"root"`
	State           string                  `json:"state"`
	ActionTaken     string                  `json:"action_taken"`
	PlannedAction   string                  `json:"planned_action,omitempty"`
	WaitingCount    int                     `json:"waiting_count,omitempty"`
	EarliestRetryAt *time.Time              `json:"earliest_retry_at,omitempty"`
	Skipped         []debugIncidentListSkip `json:"skipped,omitempty"`
}

func cmdDebugContinue(args []string) int {
	fs := newFlagSet("debug continue", flag.ContinueOnError)
	selector := addDebugIncidentSelector(fs)
	actionable := fs.Bool("actionable", false, "select the newest unresolved incident whose next step is available now")
	after := fs.String("after", "", "recorded change completion time")
	rollbackOperation := fs.String("rollback-operation", "", "exact rollback operation UUID")
	followReplacement := fs.String("follow-replacement", "", "exact deployment ID from the saved replacement candidates")
	wait := fs.Duration("wait", 0, "maximum time to wait for the next capture or verification")
	saveOnFailure := fs.Bool("save-on-failure", false, "collect and save evidence after a failed replacement check")
	forFollowUp := fs.String("for-follow-up", "", debugVerifyFollowUpHelp)
	dryRun := fs.Bool("dry-run", false, "preview the selected incident and next step offline")
	expectedPlan := fs.String("expect-plan", "", "continue only if the fingerprint from a dry-run preview still matches")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if *wait < 0 {
		return printErr("Invalid wait duration", errors.New("--wait must be zero or a positive duration"))
	}
	if *actionable && !selector.latest {
		return printErr("Invalid continue options", errors.New("--actionable requires --latest"))
	}
	if err := selector.validate(fs); err != nil {
		return printErr("Invalid continue options", err)
	}
	var afterSet, rollbackSet, replacementSet, expectedPlanSet, followUpSet bool
	fs.Visit(func(f *flag.Flag) {
		afterSet = afterSet || f.Name == "after"
		rollbackSet = rollbackSet || f.Name == "rollback-operation"
		replacementSet = replacementSet || f.Name == "follow-replacement"
		expectedPlanSet = expectedPlanSet || f.Name == "expect-plan"
		followUpSet = followUpSet || f.Name == "for-follow-up"
	})
	if followUpSet && selector.directory == "" {
		return printErr("Invalid continue options", errors.New("--for-follow-up requires --incident-dir"))
	}
	if expectedPlanSet {
		if selector.latest {
			return printErr("Invalid continue options", errors.New("--expect-plan requires --incident-dir"))
		}
		if digest, err := hex.DecodeString(*expectedPlan); err != nil || len(digest) != 32 {
			return printErr("Invalid continue options", errors.New("--expect-plan requires a SHA-256 plan fingerprint"))
		}
		*expectedPlan = strings.ToLower(*expectedPlan)
	}
	var options mcpmanagement.RecoveryVerificationOptions
	switch {
	case replacementSet && (afterSet || rollbackSet):
		return printErr("Invalid change source", errors.New("--follow-replacement cannot be combined with --after or --rollback-operation"))
	case replacementSet && *actionable:
		return printErr("Invalid continue options", errors.New("--follow-replacement requires an incident selection without --actionable"))
	case replacementSet:
		if !deploymentIDPattern.MatchString(*followReplacement) {
			return printErr("Invalid replacement deployment", errors.New("--follow-replacement requires an exact deployment ID"))
		}
		options.ExpectedRollout = &mcpmanagement.RecoveryRolloutReference{DeploymentID: *followReplacement}
	case afterSet && rollbackSet:
		return printErr("Invalid change source", errors.New("--after and --rollback-operation are mutually exclusive"))
	case afterSet:
		at, err := time.Parse(time.RFC3339Nano, *after)
		if err != nil || at.IsZero() || at.After(time.Now()) {
			return printErr("Invalid change time", errors.New("--after requires an RFC3339 timestamp at or before now"))
		}
		options.After = *after
	case rollbackSet:
		id, err := uuid.Parse(*rollbackOperation)
		if err != nil || id == uuid.Nil {
			return printErr("Invalid rollback operation", errors.New("--rollback-operation requires an exact rollback operation UUID"))
		}
		options.RollbackOperationID = id.String()
	}

	var selected debugIncidentListEntry
	if *actionable {
		report, app, scope, err := selector.listLatestIncidents()
		if err != nil {
			return printErr("Could not select an incident directory", err)
		}
		report.filterActionable(time.Now())
		if len(report.Incidents) == 0 {
			return renderDebugIncidentContinuationNoAction(app, scope, report, *dryRun)
		}
		selected = report.Incidents[0]
	} else {
		entry, err := selector.selectDirectory()
		if err != nil {
			return printErr("Could not select an incident directory", err)
		}
		selected = entry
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
	var followUp *debugVerificationFollowUpTarget
	unavailableFollowUp := debugIncidentContinuationPlan{
		Action: "none", Reason: debugIncidentFollowUpUnavailable, Outcome: debugIncidentPlanChanged,
	}
	if followUpSet {
		if status.State == "capture_pending" {
			return printErr("Invalid continue options", errors.New("--for-follow-up requires a verification baseline"))
		}
		followUp, err = dir.selectVerificationFollowUp(*forFollowUp)
		if expectedPlanSet && errors.Is(err, errNoOpenDebugVerificationFollowUp) {
			return renderDebugIncidentContinuationPreview(dir.path, status, unavailableFollowUp)
		}
		if err != nil {
			return printErr("Could not select the verification follow-up", err)
		}
	}
	preserveDebugVerificationOptions(&status.Next, *saveOnFailure, followUp)
	plan, verificationOptions := planDebugIncidentContinuation(dir.path, status, options, *wait, *actionable, *saveOnFailure, followUp)
	if expectedPlanSet && plan.Fingerprint != *expectedPlan {
		plan.Outcome = debugIncidentPlanChanged
		return renderDebugIncidentContinuationPreview(dir.path, status, plan)
	}
	if plan.Reason == "baseline_unavailable" {
		return printErr("Incident needs a verification baseline", errors.New("capture a usable verification baseline before supplying a change"))
	}
	if *dryRun {
		return renderDebugIncidentContinuationPreview(dir.path, status, plan)
	}
	if plan.Reason == "replacement_unavailable" {
		return printErr("Replacement unavailable", errors.New("choose a deployment from the replacement candidates in the latest saved incident status"))
	}
	if plan.Action == "none" {
		return renderDebugIncidentContinuation(dir.path, status, "none", plan.Reason == debugIncidentOutsideWaitBudget, nil)
	}
	liveCommand := "debug verify"
	if plan.Action == "resume_capture" {
		liveCommand = "debug bundle"
	}
	if capabilityHiddenForRun(cliPathCapability(liveCommand), false) {
		return unknownCommand(liveCommand)
	}
	if err := validateSelectedProfile(); err != nil {
		return printErr("Invalid connection profile", err)
	}
	if code, stop := connectionPreflight("debug"); stop {
		return code
	}
	var beforeCheck debugIncidentContinuationCheck
	if expectedPlanSet || replacementSet {
		beforeCheck = func(capture, verification string) (int, bool) {
			current, err := dir.status()
			if err != nil {
				return printErr("Could not recheck the incident plan", err), true
			}
			if followUp != nil {
				_, err := dir.selectVerificationFollowUp(followUp.noteID)
				if errors.Is(err, errNoOpenDebugVerificationFollowUp) {
					return renderDebugIncidentContinuationPreview(dir.path, current, unavailableFollowUp), true
				}
				if err != nil {
					return printErr("Could not recheck the verification follow-up", err), true
				}
			}
			preserveDebugVerificationOptions(&current.Next, *saveOnFailure, followUp)
			refreshed, _ := planDebugIncidentContinuation(dir.path, current, options, *wait, false, *saveOnFailure, followUp)
			if refreshed.Fingerprint == plan.Fingerprint && capture == status.captureFingerprint &&
				(plan.Action != "resume_verification" || verification == status.verificationFingerprint) {
				return 0, false
			}
			refreshed.Outcome = debugIncidentPlanChanged
			return renderDebugIncidentContinuationPreview(dir.path, current, refreshed), true
		}
	}
	if plan.Action == "resume_capture" {
		return resumeDebugIncidentCaptureIn(dir, *wait, plan.apiBase, func() int {
			result, err := dir.status()
			if err != nil {
				return printErr("Could not read updated incident status", err)
			}
			return renderDebugIncidentContinuation(dir.path, result, plan.Action, false, nil)
		}, beforeCheck)
	}
	input := debugVerificationInput{
		resumeLatest: plan.Action == "resume_verification", wait: *wait, options: verificationOptions, beforeCheck: beforeCheck,
		saveOnFailure: plan.SaveOnFailure, apiBase: plan.apiBase, followUp: followUp,
	}
	if plan.Action == "follow_replacement" {
		input.replacementOf = status.RolloutReplacement.PreviousDeploymentID
	}
	return verifyDebugIncident(dir, input, func(report debugVerificationReport, _ bool) int {
		result, err := dir.savedVerificationStatus(report.artifactName)
		if err != nil {
			return printErr("Could not read the saved verification status", err)
		}
		preserveDebugVerificationOptions(&result.Next, plan.SaveOnFailure, report.FollowUpProgress.retryTarget(followUp))
		if report.deferred {
			result.WaitTimedOut = report.WaitTimedOut
			return renderDebugIncidentContinuation(dir.path, result, "none", true, &report)
		}
		return renderDebugIncidentContinuation(dir.path, result, plan.Action, false, &report)
	})
}

func preserveDebugVerificationOptions(next *debugIncidentNextAction, saveOnFailure bool, followUp *debugVerificationFollowUpTarget) {
	if next.Command == "" {
		return
	}
	switch next.Kind {
	case "resume_verification", "follow_replacement", "choose_replacement", "provide_change":
		if saveOnFailure {
			next.Command += " --save-on-failure"
		}
		if followUp != nil {
			next.Command += " --for-follow-up " + followUp.noteID
		}
	}
}

func planDebugIncidentContinuation(path string, status debugIncidentStatus, options mcpmanagement.RecoveryVerificationOptions, wait time.Duration, actionable, saveOnFailure bool, followUp *debugVerificationFollowUpTarget) (debugIncidentContinuationPlan, mcpmanagement.RecoveryVerificationOptions) {
	retryAt := status.Next.RetryAt
	if actionable && (status.State == "recovered" || retryAt != nil && retryAt.After(time.Now())) {
		return debugIncidentContinuationPlan{Action: "none", Reason: "no_longer_actionable"}, options
	}
	action := status.Next.Kind
	if rollout := options.ExpectedRollout; rollout != nil {
		if status.RolloutReplacement == nil || !slices.Contains(status.RolloutReplacement.CandidateDeploymentIDs, rollout.DeploymentID) {
			return debugIncidentContinuationPlan{Action: "none", Reason: "replacement_unavailable"}, options
		}
		action = "follow_replacement"
		options.StartupGroup = status.StartupGroup
	} else if options.After != "" || options.RollbackOperationID != "" {
		if status.State != "baseline_ready" && status.Verdict == "" {
			return debugIncidentContinuationPlan{Action: "none", Reason: "baseline_unavailable"}, options
		}
		action = "verify"
		options.StartupGroup = status.StartupGroup
	}
	switch action {
	case "verify":
	case "follow_replacement":
		if options.ExpectedRollout == nil {
			return debugIncidentContinuationPlan{Action: "none", Reason: "manual_action"}, options
		}
	case "resume_capture", "resume_verification":
		if retryAt != nil && time.Until(*retryAt) > wait {
			return debugIncidentContinuationPlan{Action: "none", Reason: debugIncidentOutsideWaitBudget}, options
		}
	default:
		return debugIncidentContinuationPlan{Action: "none", Reason: "manual_action"}, options
	}
	// A slice of strings marshals deterministically and cannot fail.
	endpoint := apiBase()
	inputs := []string{
		"gregale.debug.incident-continuation-plan/v2", path, status.captureFingerprint, status.verificationFingerprint,
		action, options.After, options.RollbackOperationID, options.StartupGroup, wait.String(), currentProfile(), projectOrganization, endpoint,
	}
	if options.ExpectedRollout != nil {
		inputs = append(inputs, options.ExpectedRollout.DeploymentID)
	}
	plan := debugIncidentContinuationPlan{
		Action: action, Command: debugIncidentContinuationCommand(path, options, wait),
		SaveOnFailure: saveOnFailure && action != "resume_capture", apiBase: endpoint,
	}
	if plan.SaveOnFailure {
		inputs = append(inputs, "--save-on-failure")
		plan.Command += " --save-on-failure"
	}
	if followUp != nil {
		inputs = append(inputs, "--for-follow-up", followUp.noteID)
		plan.Command += " --for-follow-up " + followUp.noteID
	}
	data, _ := json.Marshal(inputs)
	plan.Fingerprint = debugVerificationIncidentDigest(data)
	plan.Command += " --expect-plan " + plan.Fingerprint
	return plan, options
}

func debugIncidentContinuationCommand(path string, options mcpmanagement.RecoveryVerificationOptions, wait time.Duration) string {
	command := deployRecoveryCLI()
	if projectOrganization != "" {
		command += " --org " + recoveryArgument(projectOrganization)
	}
	command += " debug continue --incident-dir " + recoveryArgument(path)
	if options.After != "" {
		command += " --after " + recoveryArgument(options.After)
	}
	if options.RollbackOperationID != "" {
		command += " --rollback-operation " + recoveryArgument(options.RollbackOperationID)
	}
	if options.ExpectedRollout != nil {
		command += " --follow-replacement " + recoveryArgument(options.ExpectedRollout.DeploymentID)
	}
	if wait > 0 {
		command += " --wait " + recoveryArgument(wait.String())
	}
	return command
}

func renderDebugIncidentContinuationPreview(path string, status debugIncidentStatus, plan debugIncidentContinuationPlan) int {
	exitCode := 0
	if plan.Outcome == debugIncidentPlanChanged {
		exitCode = 1
	}
	if jsonOutput {
		status.SchemaVersion = debugIncidentContinuationSchema
		if code := jsonOut(writeJSON(debugIncidentContinuationPreview{
			debugIncidentContinuation:     debugIncidentContinuation{debugIncidentStatus: status, IncidentDir: path, ActionTaken: "none"},
			debugIncidentContinuationPlan: plan,
		})); code != 0 {
			return code
		}
		return exitCode
	}
	var out strings.Builder
	_, _ = fmt.Fprintf(&out, "Incident directory %q\n", path)
	if plan.Outcome == debugIncidentPlanChanged {
		_, _ = fmt.Fprintln(&out, "The saved continuation plan changed. Review the current plan.")
	}
	if plan.Action == "none" {
		switch plan.Reason {
		case debugIncidentOutsideWaitBudget:
			_, _ = fmt.Fprintln(&out, "The next eligible check is outside the wait budget.")
		case "no_longer_actionable":
			_, _ = fmt.Fprintln(&out, "The selected incident is no longer actionable.")
		case "baseline_unavailable":
			_, _ = fmt.Fprintln(&out, "Capture a usable verification baseline before supplying a change.")
		case "replacement_unavailable":
			_, _ = fmt.Fprintln(&out, "Choose a deployment from the replacement candidates in the latest saved incident status.")
		case debugIncidentFollowUpUnavailable:
			_, _ = fmt.Fprintln(&out, "The selected follow-up is no longer open.")
		}
		_, _ = out.WriteString(renderDebugIncidentStatus(status))
	} else {
		_, _ = fmt.Fprintf(&out, "Would %s.\n", strings.ReplaceAll(plan.Action, "_", " "))
		if plan.SaveOnFailure {
			_, _ = fmt.Fprintln(&out, "  Would save evidence if an exact replacement fails verification.")
		}
		if retryAt := status.Next.RetryAt; retryAt != nil && plan.Action != "verify" {
			_, _ = fmt.Fprintf(&out, "  Eligible at %s\n", retryAt.Format(time.RFC3339Nano))
		}
		_, _ = fmt.Fprintf(&out, "  Run      %s\n", plan.Command)
	}
	if _, err := fmt.Fprint(osStdout, mcpSafeTerminalText(out.String())); err != nil {
		return printErr("Could not write the incident continuation preview", err)
	}
	return exitCode
}

func renderDebugIncidentContinuationNoAction(app, scope string, report debugIncidentList, dryRun bool) int {
	if jsonOutput {
		result := debugIncidentContinuationNoAction{
			SchemaVersion: debugIncidentContinuationSchema,
			App:           app, Scope: scope, Root: report.Root, State: "no_actionable_incident", ActionTaken: "none",
			WaitingCount: report.WaitingCount, EarliestRetryAt: report.EarliestRetryAt, Skipped: report.Skipped,
		}
		if dryRun {
			result.PlannedAction = "none"
		}
		return jsonOut(writeJSON(result))
	}
	if _, err := fmt.Fprintf(osStdout, "%s — %s", mcpSafeTerminalText(fmt.Sprintf("%s (%s)", app, scope)), renderDebugIncidentList(report)); err != nil {
		return printErr("Could not write incident progress", err)
	}
	return 0
}

func renderDebugIncidentContinuation(path string, status debugIncidentStatus, action string, deferred bool, report *debugVerificationReport) int {
	result := debugIncidentContinuation{debugIncidentStatus: status, IncidentDir: path, ActionTaken: action}
	if report != nil {
		result.EvidenceCollection = report.EvidenceCollection
		result.FollowUpProgress = report.FollowUpProgress
	}
	if jsonOutput {
		result.SchemaVersion = debugIncidentContinuationSchema
		return jsonOut(writeJSON(result))
	}
	var notice string
	switch action {
	case "resume_capture":
		notice = "Saved a new capture.\n"
		if status.WaitTimedOut {
			notice = "Capture wait expired. Saved the latest completed capture.\n"
		}
	case "verify", "resume_verification", "follow_replacement":
		notice = "Saved a verification report.\n"
	}
	if deferred {
		notice = "The next eligible check is outside the wait budget.\n"
		if report != nil && report.deferred {
			notice = "Showing the latest saved verification result.\n"
		}
	}
	notice += result.EvidenceCollection.savedNotice()
	if _, err := fmt.Fprintf(osStdout, "Incident directory %q\n%s%s", path, notice, renderDebugIncidentStatus(status)); err != nil {
		return printErr("Could not write incident progress", err)
	}
	result.FollowUpProgress.writeNotice()
	return 0
}
