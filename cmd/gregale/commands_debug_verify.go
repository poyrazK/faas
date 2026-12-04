package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

const debugVerifyBundleMaxBytes = 512 << 10
const debugVerifyPollInterval = 30 * time.Second
const debugVerifyFollowUpHelp = "record verification as progress on an open follow-up in --incident-dir"
const debugVerifySaveNextHelp = "save the next check or retry time in a new private report beside --resume"
const debugVerifyDeploymentHelp = "pin a deployment using its recorded rollout completion time with --after"
const debugVerifyUsage = "usage: gregale debug verify --from PATH [--after RFC3339 [--release ID] | --rollback-operation UUID] [--startup-group warm|cold-start] [--wait DURATION] [--output PATH]\n" +
	"       gregale debug verify --from PATH --resume REPORT [--wait DURATION] [--output PATH | --save-next]\n" +
	"       gregale debug verify --incident-dir DIR [--resume REPORT | --resume-latest] [--wait DURATION] [--save-on-failure] [--for-follow-up NOTE_ID]\n" +
	"       gregale debug verify --report PATH [--against PATH]\n" +
	"       gregale debug verify (--incident-dir DIR | --archive PATH) --verification-sha256 SHA256 [--against-sha256 SHA256]"

func cmdDebugVerify(args []string) int {
	fs := newFlagSet("debug verify", flag.ContinueOnError)
	from := fs.String("from", "", "scoped incident bundle JSON file")
	directory := fs.String("incident-dir", "", "verify the saved bundle and append a report in this directory")
	resumeLatest := fs.Bool("resume-latest", false, "resume the latest inconclusive report in --incident-dir")
	reportPath := fs.String("report", "", "review a verification report JSON file offline")
	against := fs.String("against", "", "compare --report with another saved verification report")
	archive := fs.String("archive", "", "review or compare saved checks in an exported incident archive")
	verificationSHA := fs.String("verification-sha256", "", "SHA-256 of the saved check to review")
	againstSHA := fs.String("against-sha256", "", "SHA-256 of the previous saved check to compare")
	resume := fs.String("resume", "", "resume an inconclusive report with the original --from bundle")
	after := fs.String("after", "", "RFC3339 time when the change finished")
	deployment := fs.String("deployment", "", debugVerifyDeploymentHelp)
	rollbackOperation := fs.String("rollback-operation", "", "exact rollback operation UUID")
	startupGroup := fs.String("startup-group", "", "latency verification target (warm or cold-start)")
	wait := fs.Duration("wait", 0, "maximum time to wait for rollout or rollback completion and post-change evidence (for example 10m)")
	output := fs.String("output", "", "save the final verification result to a new private JSON file")
	saveNext := fs.Bool("save-next", false, debugVerifySaveNextHelp)
	saveOnFailure := fs.Bool("save-on-failure", false, "collect and save evidence after a failed replacement check in --incident-dir")
	forFollowUp := fs.String("for-follow-up", "", debugVerifyFollowUpHelp)
	if err := fs.Parse(args); err != nil {
		return 1
	}
	var liveFlag, resumeOverride string
	var reportSet, againstSet, resumeSet, deploymentSet bool
	var verificationSHASet, againstSHASet, archiveSet, directorySet, followUpSet bool
	var savedReviewConflict string
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "archive":
			archiveSet = true
			return
		case "verification-sha256":
			verificationSHASet = true
			return
		case "against-sha256":
			againstSHASet = true
			return
		case "report":
			reportSet = true
		case "against":
			againstSet = true
		default:
			if liveFlag == "" {
				liveFlag = f.Name
			}
			switch f.Name {
			case "incident-dir":
				directorySet = true
			case "for-follow-up":
				followUpSet = true
			case "resume":
				resumeSet = true
			case "deployment":
				deploymentSet = true
				resumeOverride = "release"
			case "after", "rollback-operation", "startup-group":
				resumeOverride = f.Name
			}
		}
		if f.Name != "incident-dir" && savedReviewConflict == "" {
			savedReviewConflict = f.Name
		}
	})
	if fs.NArg() != 0 {
		PrintUsage(os.Stderr, debugVerifyUsage, debugCmdDocsTopic)
		return 1
	}
	if verificationSHASet || againstSHASet || archiveSet {
		if savedReviewConflict != "" {
			return printErr("Invalid saved verification options", fmt.Errorf("verification by SHA-256 cannot be used with --%s", savedReviewConflict))
		}
		if archiveSet == directorySet || (archiveSet && *archive == "") || (directorySet && *directory == "") {
			return printErr("Invalid saved verification options", errors.New("choose one of --incident-dir DIR and --archive PATH"))
		}
		return cmdDebugVerifySaved(*directory, *archive, *verificationSHA, *againstSHA, againstSHASet)
	}
	if againstSet && (*reportPath == "" || *against == "") {
		return printErr("Invalid report options", errors.New("--against PATH requires --report PATH"))
	}
	if reportSet {
		if *reportPath == "" {
			return printErr("Invalid report options", errors.New("--report requires a verification report path"))
		}
		if liveFlag != "" {
			return printErr("Invalid report options", fmt.Errorf("--report cannot be used with --%s", liveFlag))
		}
		report, err := readDebugVerificationReport(*reportPath)
		if err != nil {
			return printErr("Could not read verification report", err)
		}
		if againstSet {
			earlier, err := readDebugVerificationReport(*against)
			if err != nil {
				return printErr("Could not read --against verification report", err)
			}
			return renderDebugVerificationComparison(compareDebugVerificationReports(earlier, report))
		}
		return renderDebugVerifyResult(report, true)
	}
	if err := validateSelectedProfile(); err != nil {
		return printErr("Invalid connection profile", err)
	}
	if code, stop := connectionPreflight("debug"); stop {
		return code
	}
	if *resumeLatest && (*directory == "" || resumeSet) {
		return printErr("Invalid resume options", errors.New("use --resume-latest with --incident-dir and omit --resume"))
	}
	if followUpSet && *directory == "" {
		return printErr("Invalid verification options", errors.New("--for-follow-up requires --incident-dir"))
	}
	if *from == "" && *directory == "" {
		PrintUsage(os.Stderr, debugVerifyUsage, debugCmdDocsTopic)
		return 1
	}
	if *directory != "" && (*from != "" || *output != "") {
		return printErr("Invalid verification options", errors.New("use --incident-dir or select files with --from and --output"))
	}
	if *saveOnFailure && *directory == "" {
		return printErr("Invalid verification options", errors.New("--save-on-failure requires --incident-dir"))
	}
	if *wait < 0 {
		return printErr("Invalid wait duration", errors.New("--wait must be zero or a positive duration"))
	}
	if resumeSet && *resume == "" {
		return printErr("Invalid resume options", errors.New("--resume requires a verification report path"))
	}
	if *saveNext && (!resumeSet || *directory != "" || *output != "") {
		return printErr("Invalid resume options", errors.New("--save-next requires --from and --resume without --output"))
	}
	if (resumeSet || *resumeLatest) && resumeOverride != "" {
		return printErr("Invalid resume options", fmt.Errorf("resume reads the original check options from the report. Omit --%s", resumeOverride))
	}
	if *after != "" && *rollbackOperation != "" {
		return printErr("Invalid change source", errors.New("--after and --rollback-operation are mutually exclusive"))
	}
	options := mcpmanagement.RecoveryVerificationOptions{
		After: *after, RollbackOperationID: *rollbackOperation, StartupGroup: *startupGroup,
	}
	if deploymentSet {
		if !deploymentIDPattern.MatchString(*deployment) {
			return printErr("Invalid change source", errors.New("--release requires an exact deployment ID"))
		}
		completed, err := time.Parse(time.RFC3339Nano, *after)
		if err != nil || completed.IsZero() || completed.After(time.Now()) {
			return printErr("Invalid change source", errors.New("--release requires --after with the recorded rollout completion time"))
		}
		options.After = ""
		options.ExpectedRollout = &mcpmanagement.RecoveryRolloutReference{DeploymentID: *deployment, CompletedAt: completed}
	}
	if *output != "" {
		if _, err := os.Lstat(*output); err == nil {
			return printErr("Could not save verification report", fmt.Errorf("%q already exists; choose a new output path", *output))
		} else if !errors.Is(err, os.ErrNotExist) {
			return printErr("Could not check verification report destination", err)
		}
	}
	var dir *debugIncidentDirectory
	if *directory != "" {
		opened, err := openDebugIncidentDirectory(*directory, false)
		if err != nil {
			return printErr("Could not open incident directory", err)
		}
		dir = opened
		defer func() { _ = dir.root.Close() }()
	}
	input := debugVerificationInput{
		from: *from, output: *output, resume: *resume, resumeLatest: *resumeLatest, wait: *wait,
		saveNext: *saveNext, saveOnFailure: *saveOnFailure,
		options: options,
	}
	if followUpSet {
		target, err := dir.selectVerificationFollowUp(*forFollowUp)
		if err != nil {
			return printErr("Could not select the verification follow-up", err)
		}
		input.followUp = target
	}
	return verifyDebugIncident(dir, input, renderDebugVerifyResult)
}

type debugVerificationFollowUpTarget struct {
	noteID         string
	incidentSHA256 string
}

var errNoOpenDebugVerificationFollowUp = errors.New("no open follow-up")

func (d *debugIncidentDirectory) selectVerificationFollowUp(value string) (*debugVerificationFollowUpTarget, error) {
	noteID, err := normalizeDebugIncidentSHA256(value, "--for-follow-up")
	if err != nil {
		return nil, err
	}
	original, err := d.readBundleReview(debugIncidentBundleName)
	if err != nil {
		return nil, err
	}
	notes, err := d.readNotes(original)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(openDebugFollowUps(notes), func(note debugHandoffNote) bool { return note.NoteID == noteID }) {
		return nil, fmt.Errorf("%w with ID %s in this incident", errNoOpenDebugVerificationFollowUp, noteID)
	}
	return &debugVerificationFollowUpTarget{noteID: noteID, incidentSHA256: original.incidentDigest}, nil
}

type debugVerificationInput struct {
	from          string
	output        string
	resume        string
	resumeLatest  bool
	wait          time.Duration
	saveNext      bool
	saveOnFailure bool
	followUp      *debugVerificationFollowUpTarget
	options       mcpmanagement.RecoveryVerificationOptions
	replacementOf string
	beforeCheck   debugIncidentContinuationCheck
	apiBase       string
}

func verifyDebugIncident(dir *debugIncidentDirectory, input debugVerificationInput, render func(debugVerificationReport, bool) int) int {
	from, output, wait := input.from, input.output, input.wait
	resumeSet := input.resume != "" || input.resumeLatest
	checkOutput := output
	if input.saveNext {
		checkOutput = filepath.Join(filepath.Dir(input.resume), debugIncidentArtifactName("recovery-"))
	}
	var file *os.File
	var err error
	if dir != nil {
		name, selectErr := dir.verificationBundleName()
		if selectErr != nil {
			return printErr("Could not select the incident baseline", selectErr)
		}
		from = filepath.Join(dir.path, name)
		file, err = dir.openFile(name)
	} else {
		file, err = openCustomerFile(from)
	}
	if err != nil {
		return printErr("Could not open incident bundle", err)
	}
	data, err := io.ReadAll(io.LimitReader(file, debugVerifyBundleMaxBytes+1))
	_ = file.Close()
	if err != nil {
		return printErr("Could not read incident bundle", err)
	}
	if len(data) > debugVerifyBundleMaxBytes {
		return printErr("Incident bundle is too large", errors.New("use a scoped debug bundle of at most 512 KiB"))
	}
	digest := debugVerificationIncidentDigest(data)
	options := input.options
	replacementOf := input.replacementOf
	var previous debugVerificationReport
	var retryAt *time.Time
	if resumeSet {
		if input.resumeLatest {
			previous, err = dir.latestReport(digest)
		} else {
			previous, err = readDebugVerificationReport(input.resume)
		}
		if err != nil {
			return printErr("Could not read resume report", err)
		}
		options, err = previous.resumeOptions(digest)
		if err != nil {
			return printErr("Could not resume recovery verification", err)
		}
		if dir != nil && input.resume != "" {
			previous, err = dir.verificationReport(digest, &previous)
			if err != nil {
				return printErr("Could not read saved verification retry", err)
			}
		}
		if target := previous.verificationTarget(); options.ExpectedRollout != nil && target != nil &&
			target.DeploymentID == options.ExpectedRollout.DeploymentID {
			replacementOf = target.ReplacementOf
		}
		previous.IncidentSHA256 = digest
		retryAt = previous.RetryAt
	}
	guard := input.beforeCheck.guard(digest, previous.artifactFingerprint)
	checkReady := func() error {
		if guard != nil {
			return guard()
		}
		if input.followUp != nil {
			_, err := dir.selectVerificationFollowUp(input.followUp.noteID)
			return err
		}
		return nil
	}
	retryCommand := func(savedPath string, progress *debugVerificationFollowUpProgress) string {
		if dir != nil {
			command := deployRecoveryCLI() + " debug verify --incident-dir " + recoveryArgument(dir.path)
			if input.resume != "" {
				command += " --resume " + recoveryArgument(cmp.Or(savedPath, input.resume))
			} else {
				command += " --resume-latest"
			}
			if wait > 0 {
				command += " --wait " + recoveryArgument(wait.String())
			}
			if input.saveOnFailure {
				command += " --save-on-failure"
			}
			if followUp := progress.retryTarget(input.followUp); followUp != nil {
				command += " --for-follow-up " + followUp.noteID
			}
			return command
		}
		return debugVerificationResumeCommand(from, cmp.Or(savedPath, input.resume), wait)
	}
	renderDeferred := func(timedOut bool) int {
		if err := checkReady(); err != nil {
			if code, stop := debugIncidentPlanStopCode(err); stop {
				return code
			}
			return printErr("Could not recheck the verification follow-up", err)
		}
		previous.WaitTimedOut = previous.WaitTimedOut || timedOut
		previous.deferred = true
		// Only an explicitly requested output file copies the prior report.
		return finishDebugVerificationReport(previous, nil, output, retryCommand, true, nil, nil, nil, render)
	}
	signalCtx := context.Background()
	if wait > 0 || input.saveOnFailure {
		var stop context.CancelFunc
		signalCtx, stop = signal.NotifyContext(signalCtx, os.Interrupt, syscall.SIGTERM)
		defer stop()
	}
	var client *api.Client
	finish := func(out *mcpmanagement.RecoveryVerification, timedOut bool, readRetryAt time.Time, followUpStop error) int {
		if out == nil && resumeSet {
			previous.WaitTimedOut = previous.WaitTimedOut || timedOut
			if readRetryAt.After(time.Now()) && (previous.RetryAt == nil || readRetryAt.After(*previous.RetryAt)) {
				previous.RetryAt = new(readRetryAt.UTC())
			}
			return finishDebugVerificationReport(previous, dir, checkOutput, retryCommand, true, nil, nil, guard, render)
		}
		if out != nil && out.RetryAt == nil && out.Reason == "health_unavailable" && debugVerificationCanWait(*out) {
			out.RetryAt = new(time.Now().UTC().Add(debugVerifyPollInterval))
		}
		report := newDebugVerificationReport(out, timedOut, options.StartupGroup)
		report.followUpStop = followUpStop
		if out == nil && readRetryAt.After(time.Now()) {
			report.RetryAt = new(readRetryAt.UTC())
		}
		report.IncidentSHA256 = digest
		if rollout := options.ExpectedRollout; rollout != nil {
			report.VerificationTarget = &debugVerificationTarget{DeploymentID: rollout.DeploymentID, ReplacementOf: replacementOf}
		}
		if report.Verdict == "inconclusive" {
			report.Resume = newDebugVerificationResume(digest, options, out)
		}
		next := func(savedPath string, progress *debugVerificationFollowUpProgress) string {
			if dir != nil {
				if replacement := debugIncidentReplacementAction(dir.path, report.Reason, report.replacement(), wait); replacement.Command != "" {
					preserveDebugVerificationOptions(&replacement, input.saveOnFailure, progress.retryTarget(input.followUp))
					return replacement.Command
				}
			}
			next := debugVerificationNextCommand(out, from, options, wait)
			savedCooldown := savedPath != "" && report.Resume != nil && report.RetryAt != nil && report.RetryAt.After(time.Now())
			savedReadRetry := savedCooldown && (report.Reason == "health_unavailable" || report.Reason == "rollback_operation_unavailable")
			savedRollout := savedPath != "" && report.Resume != nil && report.Resume.Rollout != nil
			if ((resumeSet || dir != nil || savedCooldown || savedRollout) &&
				out != nil && out.Next != nil && out.Next.Tool == "gregale_verify_incident_recovery") ||
				((dir != nil || checkOutput != "") && report.shouldResumeRollout()) ||
				((dir != nil || savedPath != "") && report.Resume != nil && report.Reason == debugVerifyWaitExpired) ||
				((dir != nil || (resumeSet && savedPath != "") || savedReadRetry) && next == "" && out != nil && report.Resume != nil && debugVerificationCanWait(*out)) {
				return retryCommand(savedPath, progress)
			}
			return next
		}
		var afterSave func(string) *debugVerificationEvidenceCollection
		if input.saveOnFailure && dir != nil && report.failedReplacementDiff("gregale") != nil {
			afterSave = func(path string) *debugVerificationEvidenceCollection {
				return dir.collectFailedVerificationEvidence(signalCtx, client, data, from, filepath.Base(path))
			}
		}
		return finishDebugVerificationReport(report, dir, checkOutput, next, false, input.followUp, afterSave, guard, render)
	}
	ctx := signalCtx
	progress := osStderr
	if jsonOutput {
		progress = io.Discard
	}
	var retryErr error
	if wait > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(signalCtx, wait)
		defer cancel()
		retryErr = waitForDebugRetry(ctx, retryAt, progress)
	}
	if retryErr != nil {
		if errors.Is(retryErr, context.DeadlineExceeded) && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			if resumeSet {
				return renderDeferred(true)
			}
			return finish(nil, true, time.Time{}, nil)
		}
		return printErr("Could not verify recovery", retryErr)
	}
	if wait == 0 && retryAt != nil && retryAt.After(time.Now()) {
		if !jsonOutput {
			_, _ = fmt.Fprintf(osStderr, "Next eligible check at %s. Use --wait to wait for it.\n", retryAt.Format(time.RFC3339Nano))
		}
		return renderDeferred(false)
	}
	client, err = authedClientForBase(input.apiBase)
	if err != nil {
		return printErr("Not logged in", err)
	}
	check := func(ctx context.Context) (mcpmanagement.RecoveryVerification, error) {
		if err := checkReady(); err != nil {
			return mcpmanagement.RecoveryVerification{}, err
		}
		readCtx, cancel := context.WithTimeout(ctx, api.DefaultClientTimeout)
		defer cancel()
		out, err := mcpmanagement.VerifyIncidentRecoveryWithOptions(readCtx, client, data, options)
		// The verifier can confirm the rollout before a final read times out.
		if rollout := out.RolloutForResume(); rollout != nil {
			options.ExpectedRollout = rollout
		}
		return out, err
	}
	if wait == 0 {
		out, err := check(ctx)
		if code, stop := debugIncidentPlanStopCode(err); stop {
			return code
		}
		if err != nil {
			if errors.Is(err, errNoOpenDebugVerificationFollowUp) {
				return printErr("Could not recheck the verification follow-up", err)
			}
			if (resumeSet || out.Verdict == "inconclusive") && (dir != nil || checkOutput != "") && api.TransientReadError(err) {
				now := time.Now()
				next := debugTransientReadRetryAt(err, now, now.Add(debugVerifyPollInterval), out.RetryAt)
				if resumeSet {
					return finish(nil, false, next, nil)
				}
				out.RetryAt = &next
				return finish(&out, false, time.Time{}, nil)
			}
			return printErr("Could not verify recovery", err)
		}
		return finish(&out, false, time.Time{}, nil)
	}
	out, readRetryAt, err := waitDebugVerification(ctx, check, debugVerifyPollInterval, progress)
	if code, stop := debugIncidentPlanStopCode(err); stop {
		return code
	}
	if errors.Is(err, errNoOpenDebugVerificationFollowUp) {
		if out != nil {
			return finish(out, false, readRetryAt, err)
		}
		return printErr("Could not recheck the verification follow-up", err)
	}
	if errors.Is(err, context.DeadlineExceeded) && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		if out == nil && resumeSet && !readRetryAt.After(time.Now()) {
			return renderDeferred(true)
		}
		return finish(out, true, readRetryAt, nil)
	}
	if err != nil {
		return printErr("Could not verify recovery", err)
	}
	return finish(out, false, time.Time{}, nil)
}

func waitDebugVerification(ctx context.Context, check func(context.Context) (mcpmanagement.RecoveryVerification, error), interval time.Duration, progress io.Writer) (*mcpmanagement.RecoveryVerification, time.Time, error) {
	var latest *mcpmanagement.RecoveryVerification
	var readRetryAt time.Time
	var previous string
	for ctx.Err() == nil {
		out, err := check(ctx)
		if _, stop := debugIncidentPlanStopCode(err); stop {
			return latest, time.Time{}, err
		}
		ctxErr := ctx.Err()
		if debugTerminalReadError(err, ctxErr, api.TransientReadError(err)) {
			return latest, time.Time{}, err
		}
		if ctxErr != nil {
			var replyRetryAt *time.Time
			if err != nil || debugVerificationCanWait(out) {
				replyRetryAt = out.RetryAt
			}
			readRetryAt = debugReadRetryAtDeadline(ctx, err, replyRetryAt, readRetryAt)
			break
		}
		now := time.Now()
		next := now.Add(interval)
		var message string
		if err != nil {
			next = debugTransientReadRetryAt(err, now, next, out.RetryAt)
			readRetryAt = next
			message = "Waiting — A temporary read failure interrupted verification. Next check at " + next.Format(time.RFC3339) + "."
		} else {
			latest = &out
			readRetryAt = time.Time{}
			if !debugVerificationCanWait(out) {
				return latest, time.Time{}, nil
			}
			message = "Waiting — " + out.Summary
			if traffic := debugVerificationTraffic(out); traffic != "" {
				message += " " + traffic
			}
			if extension := debugVerificationExtensionMessage(out.WindowExtension); extension != "" {
				message += " " + extension
			}
			if out.RetryAt != nil && out.RetryAt.After(now) {
				next = *out.RetryAt
				message += " Next check at " + next.Format(time.RFC3339) + "."
			} else if out.Reason == "health_unavailable" {
				latest.RetryAt = new(next.UTC())
			}
		}
		if message != previous {
			if _, err := fmt.Fprintln(progress, message); err != nil {
				return latest, time.Time{}, err
			}
			previous = message
		}
		if !waitDebugWatch(ctx, time.Until(next)) {
			break
		}
	}
	if latest != nil && readRetryAt.After(time.Now()) && (latest.RetryAt == nil || readRetryAt.After(*latest.RetryAt)) {
		latest.RetryAt = new(readRetryAt.UTC())
	}
	return latest, readRetryAt, ctx.Err()
}

func debugVerificationCanWait(out mcpmanagement.RecoveryVerification) bool {
	if out.Verdict != "inconclusive" {
		return false
	}
	switch out.Reason {
	case "rollout_pending", "rollback_pending", "rollback_operation_unavailable",
		"post_change_window_pending", "serving_period_unconfirmed", "serving_releases_changed", "insufficient_traffic", "insufficient_error_samples",
		"stale_health", "stale_request_evidence", "health_unavailable",
		"request_evidence_unavailable", "route_evidence_temporarily_unavailable", "incomplete_request_coverage",
		"route_telemetry_incomplete", "route_attribution_incomplete":
		return true
	case "split_traffic":
		return out.Latency != nil
	case "change_time_unavailable":
		return out.RolloutForResume() != nil
	default:
		return false
	}
}

func renderDebugVerifyResult(report debugVerificationReport, offline bool) int {
	report.RolloutReplacement = report.replacement()
	if report.NextCommand == "" {
		report.NextCommand = debugVerificationRolloutCommand(report.Reason, report.ChangeDetection)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(report.document())); code != 0 {
			return code
		}
	} else {
		var rendered strings.Builder
		w := osStdout
		if offline {
			w = &rendered
			_, _ = fmt.Fprintf(w, "Checked at %s\n", report.CheckedAt.Format(time.RFC3339Nano))
		}
		if report.Reason == debugVerifyWaitExpired {
			if report.StartupGroup != "" {
				_, _ = fmt.Fprintf(w, "%s recovery inconclusive — %s\n", report.StartupGroup, report.Summary)
			} else {
				_, _ = fmt.Fprintln(w, "Inconclusive — "+report.Summary)
			}
			if report.RetryAt != nil {
				_, _ = fmt.Fprintf(w, "  Retry    %s\n", report.RetryAt.Format(time.RFC3339))
			}
			if report.NextCommand != "" {
				_, _ = fmt.Fprintf(w, "  Run      %s\n", report.NextCommand)
			}
		} else {
			if report.WaitTimedOut {
				_, _ = fmt.Fprintln(osStderr, "Verification wait expired. Showing the latest result.")
			}
			renderDebugVerification(w, *report.RecoveryVerification, report.NextCommand)
			if notice := report.EvidenceCollection.savedNotice(); notice != "" {
				_, _ = fmt.Fprint(w, "  "+notice)
			}
		}
		if offline {
			_, _ = fmt.Fprint(osStdout, mcpSafeTerminalText(rendered.String()))
		}
		report.FollowUpProgress.writeNotice()
	}
	return debugVerificationExitCode(report.Verdict)
}

func debugVerificationExitCode(verdict string) int {
	switch verdict {
	case "recovered":
		return 0
	case "still_failing":
		return 1
	default:
		return 2
	}
}

func debugVerificationTraffic(out mcpmanagement.RecoveryVerification) string {
	if out.Traffic == nil {
		return ""
	}
	requests := "requests"
	if out.StartupGroup != "" {
		requests = out.StartupGroup + " requests"
	}
	if observed := out.Traffic.ObservedRequests; observed != nil {
		return fmt.Sprintf("Observed %d %s. Recovery needs at least %d in one window.", *observed, requests, out.Traffic.MinimumRequests)
	}
	return fmt.Sprintf("Recovery needs at least %d observed %s in one window.", out.Traffic.MinimumRequests, requests)
}

func debugVerificationExtensionMessage(extension *mcpmanagement.RecoveryWindowExtension) string {
	if extension == nil {
		return ""
	}
	window := "The wider window"
	if extension.AttemptedWindowSeconds > 0 {
		window = fmt.Sprintf("The %d-minute window", extension.AttemptedWindowSeconds/60)
	}
	switch extension.StopReason {
	case mcpmanagement.RecoveryWindowStopChangeBoundary:
		if extension.NextEligibleAt == nil {
			return "The next wider window would overlap the change."
		}
		return fmt.Sprintf("A %d-minute post-change window first becomes eligible at %s.",
			extension.NextWindowSeconds/60, extension.NextEligibleAt.Format(time.RFC3339))
	case mcpmanagement.RecoveryWindowStopTelemetryIncomplete:
		return window + " has incomplete telemetry coverage."
	case mcpmanagement.RecoveryWindowStopAttribution:
		return window + " includes requests with unconfirmed route attribution."
	case mcpmanagement.RecoveryWindowStopServingPeriod:
		return window + " has no confirmed serving period."
	case mcpmanagement.RecoveryWindowStopServingRelease:
		return window + " has a different serving release."
	case mcpmanagement.RecoveryWindowStopSplitTraffic:
		return window + " requires a single serving release."
	case mcpmanagement.RecoveryWindowStopRetentionLimit:
		return window + " extends beyond debugger retention."
	case mcpmanagement.RecoveryWindowStopLongerWindowMissing:
		return fmt.Sprintf("The API returned five minutes for the %d-minute request.", extension.AttemptedWindowSeconds/60)
	case mcpmanagement.RecoveryWindowStopEvidenceMismatch:
		return window + " could not be matched to this verification."
	case mcpmanagement.RecoveryWindowStopInconsistentCounts:
		return window + " returned counts inconsistent with the shorter window."
	case mcpmanagement.RecoveryWindowStopLimit:
		return fmt.Sprintf("Reached the %d-minute limit with sparse traffic.", extension.AttemptedWindowSeconds/60)
	default:
		return window + " could not be read."
	}
}

func renderDebugVerification(w io.Writer, out mcpmanagement.RecoveryVerification, nextCommand string) {
	verdict := strings.ReplaceAll(out.Verdict, "_", " ")
	if out.StartupGroup != "" {
		verdict = out.StartupGroup + " recovery " + verdict
	}
	_, _ = fmt.Fprintf(w, "%s (%s) — %s\n  %s\n", out.App, out.Scope, verdict, out.Summary)
	if out.Route != nil {
		_, _ = fmt.Fprintf(w, "  Route    %s %s\n", out.Route.Method, out.Route.Path)
	}
	if rollback := out.RollbackOperation; rollback != nil {
		_, _ = fmt.Fprintf(w, "  Rollback %s (%s)\n", rollback.ID, rollback.Status)
	}
	if out.Change != nil {
		_, _ = fmt.Fprintf(w, "  Change   %s (%s)\n", out.Change.At.Format(time.RFC3339Nano), strings.ReplaceAll(out.Change.Basis, "_", " "))
	}
	renderDebugChangeDetection(w, out.ChangeDetection, out.Summary)
	renderDebugRolloutReplacement(w, out.RolloutReplacement)
	handoff := out.Recovery
	if out.Latency != nil {
		renderDebugLatencyVerification(w, out.App, *out.Latency)
	} else {
		handoff = renderDebugErrorVerification(w, out)
	}
	if window := out.CurrentWindow; window != nil {
		_, _ = fmt.Fprintf(w, "  Window   %s to %s (%d minutes)\n", window.Start.Format(time.RFC3339),
			window.End.Format(time.RFC3339), int(window.End.Sub(window.Start)/time.Minute))
	}
	if traffic := debugVerificationTraffic(out); traffic != "" {
		_, _ = fmt.Fprintf(w, "  Traffic  %s\n", traffic)
	}
	if extension := debugVerificationExtensionMessage(out.WindowExtension); extension != "" {
		_, _ = fmt.Fprintf(w, "  Wider window  %s\n", extension)
	}
	if out.RetryAt != nil {
		_, _ = fmt.Fprintf(w, "  Retry    %s\n", out.RetryAt.Format(time.RFC3339))
	}
	if out.StartupGroup == "" {
		inspect := debugRequestHandoffCommand(out.App, handoff)
		if nextCommand == "" {
			nextCommand = inspect
		} else if inspect != "" {
			_, _ = fmt.Fprintf(w, "  Inspect request  %s\n", inspect)
		}
	}
	if nextCommand != "" {
		_, _ = fmt.Fprintf(w, "  Next     %s\n", nextCommand)
	} else if out.Reason == "change_time_unavailable" || out.Reason == "change_precedes_baseline" {
		_, _ = fmt.Fprintln(w, "  Supply --after with the recorded completion time or --rollback-operation with the exact UUID.")
	}
}

func renderDebugRolloutReplacement(w io.Writer, replacement *mcpmanagement.RecoveryRolloutReplacement) {
	if replacement == nil {
		return
	}
	_, _ = fmt.Fprintln(w, "  Previous rollout  "+mcpSafeTerminalText(replacement.PreviousDeploymentID))
	switch ids := replacement.CandidateDeploymentIDs; len(ids) {
	case 0:
	case 1:
		_, _ = fmt.Fprintln(w, "  Replacement candidate  "+mcpSafeTerminalText(ids[0]))
	default:
		_, _ = fmt.Fprintln(w, "  Replacement candidates  "+mcpSafeTerminalText(strings.Join(ids, ", ")))
		_, _ = fmt.Fprintln(w, "  Choose a candidate deployment ID.")
	}
}

func renderDebugChangeDetection(w io.Writer, detection *mcpmanagement.RecoveryChangeDetection, summary string) {
	if detection == nil {
		return
	}
	if detection.Summary != "" && detection.Summary != summary {
		_, _ = fmt.Fprintln(w, "  Change detection  "+mcpSafeTerminalText(detection.Summary))
	}
	if len(detection.ServingDeploymentIDs) != 0 {
		_, _ = fmt.Fprintln(w, "  Serving deployments  "+mcpSafeTerminalText(strings.Join(detection.ServingDeploymentIDs, ", ")))
	}
}

func debugVerificationRolloutCommand(reason string, detection *mcpmanagement.RecoveryChangeDetection) string {
	switch reason {
	case "change_time_unavailable", "saved_rollout_unconfirmed", "rollout_pending", "rollout_aborted", "rollout_failed":
		if id := detection.DeploymentToInspect(); deploymentIDPattern.MatchString(id) {
			return deployRecoveryCLI() + " release get " + recoveryArgument(id)
		}
	}
	return ""
}

func debugVerificationNextCommand(out *mcpmanagement.RecoveryVerification, from string, options mcpmanagement.RecoveryVerificationOptions, wait time.Duration) string {
	if out == nil {
		return ""
	}
	if command := debugVerificationRolloutCommand(out.Reason, out.ChangeDetection); command != "" {
		return command
	}
	if out.Next == nil {
		return ""
	}
	environment := out.Scope
	if environment == api.DefaultEnvScope {
		environment = ""
	}
	switch out.Next.Tool {
	case "gregale_verify_incident_recovery":
		command := deployRecoveryCLI() + " debug verify --from " + recoveryArgument(from)
		if rollout := options.ExpectedRollout; rollout != nil && !rollout.CompletedAt.IsZero() {
			command += " --release " + recoveryArgument(rollout.DeploymentID)
			command += " --after " + recoveryArgument(rollout.CompletedAt.UTC().Format(time.RFC3339Nano))
		} else if options.After != "" {
			command += " --after " + recoveryArgument(options.After)
		}
		if options.RollbackOperationID != "" {
			command += " --rollback-operation " + recoveryArgument(options.RollbackOperationID)
		}
		if out.StartupGroup != "" {
			command += " --startup-group " + recoveryArgument(out.StartupGroup)
		}
		if wait > 0 {
			command += " --wait " + recoveryArgument(wait.String())
		}
		return command
	case "gregale_get_rollback":
		if op := out.RollbackOperation; op != nil {
			return deployRecoveryCLI() + " rollback status --operation " + recoveryArgument(op.ID) + " -- " + recoveryArgument(out.App)
		}
	case "gregale_get_health":
		return debugScopedCommand("status", environment) + " -- " + recoveryArgument(out.App)
	case "gregale_get_scoped_incident_bundle":
		end, _ := out.Next.Arguments["window_end"].(string)
		serving, _ := out.Next.Arguments["serving_deployment_ids"].([]string)
		if out.Route != nil && end != "" && len(serving) == 1 {
			return captureDebugRouteCommand(out.App, environment, *out.Route, end, serving, out.EnvironmentID, out.StartupGroup)
		}
	}
	return ""
}

func renderDebugLatencyVerification(w io.Writer, app string, latency mcpmanagement.RecoveryLatencyVerification) {
	highlightWindow := ""
	if comparison := latency.RequestComparison; comparison != nil && comparison.Changes != nil {
		highlightWindow = renderDebugRecoveryTimingChanges(w, app, comparison)
	}
	if latency.RouteVerdict != "" {
		_, _ = fmt.Fprintf(w, "  Route-wide         %s · p95 ≤ %d ms target\n", strings.ReplaceAll(latency.RouteVerdict, "_", " "), latency.TargetP95MS)
	} else {
		_, _ = fmt.Fprintf(w, "  Recovery target    p95 ≤ %d ms\n", latency.TargetP95MS)
	}
	for _, v := range []struct {
		label  string
		window *api.DebugRouteLatencyWindow
	}{{"Before regression", &latency.Before}, {"Regressed", &latency.Regressed}, {"Current", latency.Current}} {
		if v.window != nil {
			_, _ = fmt.Fprintf(w, "  %-18s p95 %d ms · %d requests · window ended %s · release %s\n",
				v.label, v.window.P95MS, v.window.RequestCount, v.window.WindowEnd.Format(time.RFC3339), v.window.DeploymentID)
		}
	}
	if startup := latency.StartupBreakdown; startup != nil {
		renderDebugLatencyStartupRecovery(w, app, startup)
	}
	if comparison := latency.RequestComparison; comparison != nil {
		renderDebugRecoveryRequestComparison(w, app, comparison, highlightWindow)
	}
	if latency.RouteVerdict != "" {
		return
	}
	if latency.Sample != nil {
		renderDebugSlowRequest(w, latency.Sample, "  ")
	} else if latency.SampleStatus == "no_retained_sample" {
		_, _ = fmt.Fprintln(w, "  No individual slow request was available in the post-change window.")
	} else if latency.SampleStatus == "unavailable" {
		_, _ = fmt.Fprintln(w, "  The post-change slow request could not be verified.")
	}
}

func renderDebugRecoveryTimingChanges(w io.Writer, app string, comparison *mcpmanagement.RecoveryLatencyRequestComparison) string {
	changes := comparison.Changes
	type timing struct {
		label  string
		change *mcpmanagement.RecoveryLatencyTimingChange
	}
	timings := map[string]timing{
		"total_latency":   {"request latency", changes.TotalLatency},
		"startup":         {"startup", changes.Startup},
		"guest_execution": {"guest execution", changes.GuestExecution},
		"dependency":      {"matched dependency", nil},
	}
	if dep := changes.Dependency; dep != nil {
		timings["dependency"] = timing{dep.Label + " longest call", &dep.RecoveryLatencyTimingChange}
	}
	inspectedWindow := ""
	if highlight := changes.Highlight; highlight != nil {
		timing := timings[highlight.Metric]
		if delta := timing.change; delta != nil {
			format := "  Sampled %s  %.0f → %.0f ms (%+.0f ms)\n"
			if highlight.Metric == "dependency" {
				format = "  Sampled %s  %.2f → %.2f ms (%+.2f ms)\n"
			}
			_, _ = fmt.Fprintf(w, format, timing.label, delta.RegressedMS, delta.CurrentMS, delta.DeltaMS)
			if command := debugRequestHandoffCommand(app, highlight.Inspect); command != "" {
				label := "post-change request"
				if highlight.Window == "regressed" {
					label = "regressed request"
				}
				_, _ = fmt.Fprintf(w, "    Inspect %s  %s\n", label, command)
				inspectedWindow = highlight.Window
			}
		}
	}
	if len(changes.UnavailableTimings) > 0 {
		unavailable := make([]string, 0, len(changes.UnavailableTimings))
		for _, metric := range changes.UnavailableTimings {
			unavailable = append(unavailable, timings[metric].label)
		}
		_, _ = fmt.Fprintf(w, "  Unavailable timing changes  %s\n", strings.Join(unavailable, ", "))
	}
	return inspectedWindow
}

func renderDebugRecoveryRequestComparison(w io.Writer, app string, comparison *mcpmanagement.RecoveryLatencyRequestComparison, inspectedWindow string) {
	_, _ = fmt.Fprintf(w, "  Retained request timings (%s)\n", comparison.StartupGroup)
	row := func(label string, cells [3]string) {
		_, _ = fmt.Fprintf(w, "    %-26s %22s %22s %22s\n", label, cells[0], cells[1], cells[2])
	}
	row("Window", [3]string{"Before regression", "Regressed", "Post-change"})
	windows := [3]mcpmanagement.RecoveryLatencyRequestEvidence{comparison.Before, comparison.Regressed, comparison.Current}
	var statuses [3]string
	for i, window := range windows {
		switch {
		case window.Sample != nil:
			statuses[i] = fmt.Sprintf("HTTP %d", window.Sample.HTTPStatus)
		case window.Status == "not_captured":
			statuses[i] = "No request saved"
		case window.Status == "no_retained_sample":
			statuses[i] = "No retained request"
		default:
			statuses[i] = "Unverified request"
		}
	}
	row("Request evidence", statuses)
	for _, metric := range []struct {
		label  string
		format func(*mcpmanagement.RouteLatencyRequest) string
	}{
		{"Total latency", func(r *mcpmanagement.RouteLatencyRequest) string { return fmt.Sprintf("%d ms", r.RetainedLatencyMS) }},
		{"Startup", func(r *mcpmanagement.RouteLatencyRequest) string { return formatDebugRequestTiming(r.StartupMS) }},
		{"Guest execution", func(r *mcpmanagement.RouteLatencyRequest) string { return formatDebugRequestTiming(r.GuestMS) }},
		{"Slowest retained dependency", func(r *mcpmanagement.RouteLatencyRequest) string {
			if r.Dependency == "" {
				return "unavailable"
			}
			return fmt.Sprintf("%s · %.2f ms", r.Dependency, r.DependencyMS)
		}},
	} {
		cells := [3]string{"unavailable", "unavailable", "unavailable"}
		for i, window := range windows {
			if window.Sample != nil {
				cells[i] = metric.format(window.Sample)
			}
		}
		if cells != [3]string{"unavailable", "unavailable", "unavailable"} {
			row(metric.label, cells)
		}
	}
	for i, action := range [3]struct{ window, label string }{
		{"before", "baseline request"}, {"regressed", "regressed request"}, {"current", "post-change request"},
	} {
		if sample := windows[i].Sample; sample != nil && action.window != inspectedWindow {
			renderDebugLatencyInspectAction(w, app, action.label, sample)
		}
	}
}

func renderDebugLatencyStartupRecovery(w io.Writer, app string, startup *mcpmanagement.RecoveryLatencyStartupBreakdown) {
	row := func(label, before, regressed, current string) {
		_, _ = fmt.Fprintf(w, "  %-18s %-35s %-35s %s\n", label, before, regressed, current)
	}
	row("Startup status", "Before regression", "Regressed", "Post-change")
	windows := []*mcpmanagement.RecoveryLatencyStartupWindow{startup.Before, startup.Regressed, startup.Current}
	var warm, cold, shares [3]string
	for i, window := range windows {
		if window == nil {
			warm[i], cold[i], shares[i] = "unavailable", "unavailable", "unavailable"
			continue
		}
		warm[i], cold[i] = formatDebugLatencyCohort(window.Warm), formatDebugLatencyCohort(window.ColdStart)
		shares[i] = "no observed traffic"
		if window.ColdStartSharePct != nil {
			shares[i] = fmt.Sprintf("%.1f%%", *window.ColdStartSharePct)
		}
	}
	row("Warm p95", warm[0], warm[1], warm[2])
	row("Cold-start p95", cold[0], cold[1], cold[2])
	row("Cold-start share", shares[0], shares[1], shares[2])
	for _, v := range []struct {
		label   string
		verdict mcpmanagement.RecoveryLatencyCohortVerdict
	}{{"Warm requests", startup.Warm}, {"Cold-start requests", startup.ColdStart}} {
		status := strings.ReplaceAll(v.verdict.Verdict, "_", " ")
		if target := v.verdict.TargetP95MS; target != nil {
			status += fmt.Sprintf(" (p95 target ≤ %d ms)", *target)
		} else {
			status = strings.ReplaceAll(v.verdict.Reason, "_", " ")
		}
		_, _ = fmt.Fprintf(w, "  %-20s %s\n", v.label, status)
		switch {
		case v.verdict.Sample != nil:
			renderDebugSlowRequest(w, v.verdict.Sample, "    ")
			if command := debugRequestHandoffCommand(app, v.verdict.Sample.Inspect); command != "" {
				_, _ = fmt.Fprintf(w, "    Next  %s\n", command)
			}
			renderDebugWakeTimeline(w, v.verdict.Wake)
		case v.verdict.SampleStatus == "no_retained_sample":
			_, _ = fmt.Fprintln(w, "    No individual slow request was retained for this group.")
		case v.verdict.SampleStatus == "unavailable":
			_, _ = fmt.Fprintln(w, "    A slow request could not be verified for this group.")
		}
	}
}

func renderDebugErrorVerification(w io.Writer, out mcpmanagement.RecoveryVerification) *mcpmanagement.Recovery {
	_, _ = fmt.Fprintf(w, "  Before   %d/%d 5xx (%.2f%%), sampled %s, serving %s\n", out.Baseline.ServerErrors,
		out.Baseline.RequestCount, *out.Baseline.ErrorRatePct, out.Baseline.MetricsAsOf.Format(time.RFC3339Nano), strings.Join(out.Baseline.ServingDeploymentIDs, ", "))
	switch c := out.Current; {
	case c != nil && c.ErrorRatePct != nil:
		_, _ = fmt.Fprintf(w, "  Latest   %d/%d 5xx (%.2f%%), sampled %s, serving %s\n", c.ServerErrors,
			c.RequestCount, *c.ErrorRatePct, c.MetricsAsOf.Format(time.RFC3339Nano), strings.Join(c.ServingDeploymentIDs, ", "))
	case c != nil:
		_, _ = fmt.Fprintf(w, "  Latest   No requests observed, sampled %s, serving %s\n",
			c.MetricsAsOf.Format(time.RFC3339Nano), strings.Join(c.ServingDeploymentIDs, ", "))
	case len(out.ServingDeploymentIDs) > 0:
		_, _ = fmt.Fprintf(w, "  Serving  %s\n", strings.Join(out.ServingDeploymentIDs, ", "))
	}
	if signal := out.FailureSignal; signal != nil {
		_, _ = fmt.Fprintf(w, "  Original signal  %s\n    Before  %s\n", signal.Label, debugVerificationSignalSample(signal.Before))
		if after := signal.After; after != nil && after.SampleCount > 0 {
			_, _ = fmt.Fprintf(w, "    After   %s\n", debugVerificationSignalSample(*after))
		}
		_, _ = fmt.Fprintf(w, "    %s\n", signal.Summary)
		if current := signal.CurrentSignal; current != nil && signal.After != nil {
			_, _ = fmt.Fprintf(w, "  Current signal   %s in %d of %d sampled failures\n",
				current.Label, current.RequestCount, signal.After.SampleCount)
		}
	}
	return debugVerificationRequestHandoff(out)
}

func debugVerificationRequestHandoff(out mcpmanagement.RecoveryVerification) *mcpmanagement.Recovery {
	if signal := out.FailureSignal; signal != nil {
		if signal.Representative != nil {
			return signal.Representative
		}
		if current := signal.CurrentSignal; current != nil && signal.After != nil && current.Representative != nil {
			return current.Representative
		}
	}
	return out.Recovery
}

func debugVerificationSignalSample(sample mcpmanagement.RecoveryFailureSignalSample) string {
	count := fmt.Sprintf("%d of %d sampled failures", sample.MatchingCount, sample.SampleCount)
	if sample.Incomplete {
		return fmt.Sprintf("%s (%d examined, incomplete evidence)", count, sample.ExaminedCount)
	}
	return count
}

func debugRequestHandoffCommand(app string, recovery *mcpmanagement.Recovery) string {
	return requestHandoffCommand(deployRecoveryCLI(), app, recovery)
}

func requestHandoffCommand(cli, app string, recovery *mcpmanagement.Recovery) string {
	if recovery == nil {
		return ""
	}
	if id, ok := recovery.Arguments["request_id"].(string); ok {
		return fmt.Sprintf("%s debug requests inspect -- %s %s",
			cli, recoveryArgument(app), recoveryArgument(id))
	}
	return ""
}
