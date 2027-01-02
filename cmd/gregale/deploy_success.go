package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/simpleapp"
)

// deploymentReceiptFetchTimeout keeps a successful deploy from hanging on a
// best-effort read of the durable hosting evidence. The deployment itself is
// already live at this point; receipt rendering must never turn that success
// into a slow or failed command.
const (
	deploymentReceiptFetchTimeout = 3 * time.Second
	rolloutPollInterval           = 2 * time.Second
	rolloutStateComplete          = "complete"
	rolloutStateAborted           = "aborted"
	// defaultDeployWaitTimeout covers the server's complete build budget
	// (currently 15 minutes) plus five minutes for security scanning,
	// snapshot preparation, readiness, and the post-readiness smoke. The
	// explicit --timeout flag remains available for unusually slow builds.
	defaultDeployWaitTimeout        = time.Duration(api.BuildE2ETimeoutSeconds+5*60) * time.Second
	defaultDeployWaitTimeoutSeconds = int(defaultDeployWaitTimeout / time.Second)
)

// deploymentWithReceipt fetches the durable deployment row after readiness.
// The create response and the SSE status frame intentionally carry only the
// lifecycle state, while hosting_receipt is persisted by the readiness path.
func deploymentWithReceipt(ctx context.Context, c *Client, dep api.DeploymentResponse) api.DeploymentResponse {
	if c == nil || dep.ID == "" {
		return dep
	}
	readCtx, cancel := context.WithTimeout(ctx, deploymentReceiptFetchTimeout)
	defer cancel()
	got, err := c.GetDeployment(readCtx, dep.ID)
	if err != nil || got.ID == "" {
		return dep
	}
	return got
}

// deploymentWithReleaseSummary fetches the durable predecessor/diff data
// after a deployment is live. Like the hosting receipt read above, this is a
// best-effort enrichment: a summary endpoint failure must never change a
// successful deploy into a failed command.
func deploymentWithReleaseSummary(ctx context.Context, c *Client, appSlug, deploymentID string) (api.DeploymentSummaryResponse, bool) {
	if c == nil || appSlug == "" || deploymentID == "" {
		return api.DeploymentSummaryResponse{}, false
	}
	readCtx, cancel := context.WithTimeout(ctx, deploymentReceiptFetchTimeout)
	defer cancel()
	summary, err := c.GetAppDeploymentSummary(readCtx, appSlug, deploymentID)
	if err != nil {
		return api.DeploymentSummaryResponse{}, false
	}
	return summary, true
}

// deploymentAppURL resolves the customer-facing URL for terminal deploy
// output. The lookup is deliberately best-effort so a metadata read cannot
// turn an already successful deployment into a failed command.
func deploymentAppURL(ctx context.Context, c *Client, appSlug string) string {
	if app, ok := deploymentApp(ctx, c, appSlug); ok {
		return canonicalAppURL(app)
	}
	return deployedAppURL(appSlug)
}

// deploymentApp is the best-effort app read behind the success output.
func deploymentApp(ctx context.Context, c *Client, appSlug string) (api.AppResponse, bool) {
	if c == nil || appSlug == "" {
		return api.AppResponse{}, false
	}
	readCtx, cancel := context.WithTimeout(ctx, deploymentReceiptFetchTimeout)
	defer cancel()
	app, err := c.GetApp(readCtx, appSlug)
	return app, err == nil
}

// renderDeploymentAccess says when the new URL rejects anonymous requests.
// Hobby and above default to require_authn (ADR-080), and the post-deploy
// verifier authenticates, so "verified, 200" followed by a 401 from curl
// looked like a broken deploy (issue #3362).
func renderDeploymentAccess(w io.Writer, app api.AppResponse, appSlug string) {
	if api.NormalizeAppVisibility(api.AppVisibility(app.Visibility)) == api.AppVisibilityInternal {
		PrintProgress(w, "Access: internal app; there is no public endpoint. Use an owner-authorized response check.")
		return
	}
	if !app.RequireAuthn {
		return
	}
	if app.PublicAuth.Mode == api.AppPublicAuthModeBasic {
		PrintProgress(w, "Access: requests need HTTP Basic credentials (%s).", formatAppAuth(app))
	} else {
		PrintProgress(w, "Access: requests need Authorization: Bearer <api-key> (%s).", formatAppAuth(app))
	}
	PrintProgress(w, "A browser without the required credentials may return 401. This does not mean the deployment failed.")
	PrintProgress(w, "  make the URL public: gregale app %s --no-require-authn", appSlug)
}

// deploymentPreviewURL resolves the immutable per-deployment URL after a
// dark deployment is live. This is receipt enrichment, not a deployment
// prerequisite: platforms without the preview zone still get a useful
// promotion command and can inspect the revision later.
func deploymentPreviewURL(ctx context.Context, c *Client, deploymentID string) string {
	if c == nil || deploymentID == "" {
		return ""
	}
	readCtx, cancel := context.WithTimeout(ctx, deploymentReceiptFetchTimeout)
	defer cancel()
	preview, err := c.GetDeploymentURL(readCtx, deploymentID)
	if err != nil || !preview.Alive {
		return ""
	}
	return preview.URL
}

func deploymentCommandRef(dep api.DeploymentResponse) string {
	if label := renderRevision(dep.Revision); label != "" {
		return label
	}
	return dep.ID
}

// deploymentPromotionCommand includes a production-revision precondition when
// a single live sibling owns 100% of traffic. A split or failed read cannot
// safely provide a copy-paste promotion command.
func deploymentPromotionCommand(ctx context.Context, c *Client, appSlug string, dep api.DeploymentResponse) (command, servingRef string) {
	if c == nil || appSlug == "" {
		return "", ""
	}
	readCtx, cancel := context.WithTimeout(ctx, deploymentReceiptFetchTimeout)
	defer cancel()
	deployments, err := c.ListAppDeploymentsAll(readCtx, appSlug)
	if err != nil {
		return "", ""
	}
	command = fmt.Sprintf("gregale release traffic promote --app %s --release %s", appSlug, deploymentCommandRef(dep))
	for _, sibling := range deployments {
		if sibling.ID == dep.ID || sibling.Status != statusLive || sibling.TrafficPercent == 0 {
			continue
		}
		if sibling.TrafficPercent != 100 || servingRef != "" {
			return "", ""
		}
		servingRef = deploymentCommandRef(sibling)
	}
	if servingRef != "" {
		command += " --if-serving " + servingRef
	}
	return command, servingRef
}

func renderQueuedDeployment(dep api.DeploymentResponse, appURL string, darkDeploy bool) {
	if renderHeldChange(dep) {
		return
	}
	if !darkDeploy {
		PrintOK(osStdout, "Deployment %s queued. %s", dep.ID, appURL)
		return
	}
	if dep.ScheduledRelease != nil && dep.ScheduledRelease.State == api.ScheduledReleaseStatePending {
		PrintOK(osStdout, "Deployment %s queued; its rollout starts %s.", dep.ID, describeReleaseTime(dep.ScheduledRelease.ReleaseAt, time.Now()))
		PrintProgress(osStdout, "Production traffic remains unchanged until then. %s", appURL)
		return
	}
	PrintOK(osStdout, "Deployment %s queued with 0%% production traffic.", dep.ID)
	PrintProgress(osStdout, "Production traffic remains unchanged. %s", appURL)
}

// renderSuccessfulDeployment prints the existing success/cold-wake copy and
// appends the verified zero-config profile and smoke evidence when the API has
// persisted a hosting receipt.
func renderSuccessfulDeployment(ctx context.Context, c *Client, dep api.DeploymentResponse, appSlug string) int {
	return renderSuccessfulDeploymentWithOptions(ctx, c, dep, appSlug, false)
}

func renderSuccessfulDeploymentWithOptions(ctx context.Context, c *Client, dep api.DeploymentResponse, appSlug string, darkDeploy bool) int {
	// A failed re-read returns dep itself, held change included; a re-read
	// without one means the change was decided or the release started.
	final := deploymentWithReceipt(ctx, c, dep)
	if final.RolloutState != rolloutStateAborted && renderHeldChange(final) {
		return 0
	}
	app, appOK := deploymentApp(ctx, c, appSlug)
	appURL := deployedAppURL(appSlug)
	if appOK {
		appURL = canonicalAppURL(app)
	}
	noHTTP := appOK && servesNoHTTP(app.Manifest.ExecutionMode)
	if final.RolloutState == rolloutStateAborted {
		reason := final.RolloutAbortedReason
		if reason == "" {
			reason = "the rollout was aborted"
		}
		PrintFail(osStderr, "Safe rollout stopped before reaching 100%% traffic for %s: %s", appSlug, reason)
		PrintProgress(osStderr, "inspect: gregale deployment %s", final.ID)
		return 1
	}
	if final.CanaryTotalSteps > 0 && !deploymentRolloutComplete(final) {
		step := final.CanaryStep + 1
		if step > final.CanaryTotalSteps {
			step = final.CanaryTotalSteps
		}
		// ADR-198: name the revision that just went live. During a canary the
		// customer is watching two revisions at once, so "candidate" without
		// saying WHICH one is the least useful moment to omit it.
		// Prod hunt r88: "live" at 1% read as fully released; say how much
		// traffic it takes.
		if label := renderRevision(final.Revision); label != "" {
			PrintOK(osStdout, "Candidate %s serving %d%% of traffic. %s", label, final.TrafficPercent, appURL)
		} else {
			PrintOK(osStdout, "Candidate serving %d%% of traffic. %s", final.TrafficPercent, appURL)
		}
		if final.TrafficPercent < 50 {
			PrintProgress(osStdout, "Most requests still get the previous release until the rollout finishes, usually within a few minutes.")
		}
		PrintProgress(osStdout, "Rollout: %s · step %d/%d · in progress", rolloutPosition(final), step, final.CanaryTotalSteps)
		PrintProgress(osStdout, "follow: gregale release wait %s --rollout", final.ID)
		// ADR-1446: a production release rolls out behind the health-gated
		// canary by default, so name both ways out of it. Only when this
		// rollout is that default: after an explicit `--rollout fast` the line
		// called the user's own choice "this app's default" (Hunt 14 H14-29).
		if appOK && app.ReleasePolicy != api.ReleasePolicyImmediate && final.CanaryPreset == api.ReleasePolicyCanaryPreset(app.ReleasePolicy) {
			PrintProgress(osStdout, "A health-gated rollout is this app's default: skip it once with --rollout immediate, or always with gregale app %s --release-policy immediate", appSlug)
		}
	} else if final.RolloutState == "rolling_out" {
		PrintOK(osStdout, "Candidate %s ready. %s", deploymentCommandRef(final), appURL)
		PrintProgress(osStdout, "Service rollout: %d%% traffic · cutover in progress", final.TrafficPercent)
		PrintProgress(osStdout, "follow: gregale release wait %s --rollout", final.ID)
	} else if darkDeploy {
		if final.TrafficPercent != 0 {
			// A scheduled release whose time passed during its build starts
			// as soon as it is ready (ADR-20261021152201).
			if sr, err := c.GetDeploymentSchedule(ctx, final.ID); err == nil && sr.State == api.ScheduledReleaseStateStarted {
				PrintOK(osStdout, "Scheduled %s started its rollout at %s. %s", deploymentCommandRef(final), localReleaseTime(sr.StartedAt), appURL)
				PrintProgress(osStdout, "follow: gregale release wait %s --rollout", final.ID)
				return 0
			}
			PrintFail(osStderr, "Deployment %s became live with %d%% production traffic; expected 0%%. Inspect with: gregale release traffic status %s", final.ID, final.TrafficPercent, appSlug)
			return 1
		}
		if renderPendingSchedule(final, appURL) {
			return 0
		}
		ref := deploymentCommandRef(final)
		PrintOK(osStdout, "Staged %s with 0%% production traffic.", ref)
		if previewURL := deploymentPreviewURL(ctx, c, final.ID); previewURL != "" {
			PrintProgress(osStdout, "Preview: %s", previewURL)
		} else {
			PrintProgress(osStdout, "Preview: gregale release stages %s --app %s --url", ref, appSlug)
		}
		promotionCommand, servingRef := deploymentPromotionCommand(ctx, c, appSlug, final)
		if servingRef != "" {
			PrintProgress(osStdout, "Production remains on %s. %s", servingRef, appURL)
		} else {
			PrintProgress(osStdout, "Production traffic remains unchanged. %s", appURL)
		}
		if promotionCommand != "" {
			PrintProgress(osStdout, "Promote: %s", promotionCommand)
		} else {
			PrintProgress(osStdout, "Promotion: inspect current traffic with gregale release traffic status %s", appSlug)
		}
	} else if noHTTP {
		// A worker or job has no URL to visit; the cold-wake and access
		// lines describe request apps only (H10-137).
		if label := renderRevision(final.Revision); label != "" {
			PrintOK(osStdout, "Deployed %s.", label)
		} else {
			PrintOK(osStdout, "Deployed.")
		}
	} else if label := renderRevision(final.Revision); label != "" {
		PrintOK(osStdout, "Deployed %s. %s", label, appURL)
	} else {
		PrintOK(osStdout, "Deployed. %s", appURL)
	}
	renderCronActivation(ctx, final)
	switch {
	case darkDeploy:
	case noHTTP:
		printDeployNoHTTPSentence(app.Type, app.Manifest.ExecutionMode, appSlug)
	default:
		printDeployColdWakeSentence()
	}
	if appOK && !darkDeploy {
		printFunctionLimits(osStdout, app)
	}
	if appOK && !noHTTP {
		renderDeploymentAccess(osStdout, app, appSlug)
	}
	if cache := formatArtifactCacheSummary(final.BuildCacheStatus, final.CacheKeySHA256); cache != "" {
		PrintProgress(osStdout, "Artifact cache: %s", cache)
	}
	renderDeploymentHostingReceiptFor(osStdout, final.APIHostingReceipt, appOK && app.Type == "function")
	if !noHTTP {
		PrintProgress(osStdout, "Deployment readiness and platform health checks do not establish public access.")
		PrintProgress(osStdout, "Verify application response: %s", deploymentResponseCheckCommand(appSlug, final.ID, "/", "", ""))
	}
	if !darkDeploy {
		if summary, ok := deploymentWithReleaseSummary(ctx, c, appSlug, final.ID); ok {
			renderDeploymentReleaseSummary(osStdout, summary, appSlug)
		}
	}
	renderOverdueSecrets(ctx, c, appSlug, final.Scope)
	return 0
}

// Readiness can finish before a canary's traffic progression or a service's
// acknowledged routing and drain handoff. Both must close before a rollout
// wait reports success; plain releases without a rollout remain complete.
func deploymentRolloutComplete(dep api.DeploymentResponse) bool {
	if dep.Status != statusLive {
		return false
	}
	if dep.RolloutState == rolloutStateComplete {
		return true
	}
	return dep.CanaryTotalSteps <= 0 && dep.RolloutState != "rolling_out" && dep.RolloutState != rolloutStateAborted
}

func deploymentRolloutTerminal(dep api.DeploymentResponse) bool {
	if dep.Status != statusLive {
		return isTerminalDeploymentStatus(dep.Status)
	}
	return deploymentRolloutComplete(dep) || dep.RolloutState == rolloutStateAborted
}

// waitForDeploymentRollout polls the durable deployment row after readiness
// has completed. It returns on full rollout, an aborted/terminal deployment,
// or context cancellation. A step held for lack of request samples is
// reported on stderr: on production-us `gregale deploy --safe` printed
// nothing for 30 minutes until meterd aborted a scale-to-zero app's canary
// that never received traffic (hunt #6, H5-60).
func waitForDeploymentRollout(ctx context.Context, c *Client, dep api.DeploymentResponse) (api.DeploymentResponse, bool) {
	if deploymentRolloutTerminal(dep) {
		return deploymentWithReceipt(ctx, c, dep), true
	}
	if c == nil {
		return dep, false
	}
	last := dep
	var held rolloutHeldNotice
	for {
		got, err := c.GetDeployment(ctx, dep.ID)
		if err == nil {
			last = got
			if deploymentRolloutTerminal(got) {
				return deploymentWithReceipt(ctx, c, got), true
			}
			held.maybeWarn(osStderr, got, time.Now())
		}
		timer := time.NewTimer(rolloutPollInterval)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return last, false
		case <-timer.C:
		}
	}
}

func renderDeploymentReleaseSummary(w io.Writer, summary api.DeploymentSummaryResponse, appSlug string) {
	_, _ = fmt.Fprintln(w, "Release summary:")
	changes := releaseChangeLines(summary.Changes)
	switch {
	case summary.Previous == nil:
		_, _ = fmt.Fprintln(w, "  Changes: initial release")
	case len(changes) == 0:
		_, _ = fmt.Fprintf(w, "  Changes since %s: none\n", deploymentLabel(*summary.Previous))
	default:
		_, _ = fmt.Fprintf(w, "  Changes since %s:\n", deploymentLabel(*summary.Previous))
		for _, line := range changes {
			_, _ = fmt.Fprintf(w, "    %s\n", line)
		}
	}
	// production-us hunt #8: during a canary the previous release still
	// serves most traffic, and the rollback target skips live deployments,
	// so the hint named the release before it ("--to v5" while v6 served
	// 90%) - following it would have discarded both. Promoting the
	// still-serving release is refused while the canary owns the weights
	// (409 traffic_change_during_canary), so the way back is to abort the
	// rollout, which returns its traffic to that release.
	if prev := summary.Previous; prev != nil && prev.Status == statusLive && summary.Deployment.TrafficPercent < 100 &&
		summary.Deployment.CanaryPreset != "" && summary.Deployment.CanaryPreset != "none" {
		_, _ = fmt.Fprintf(w, "  Abort canary: gregale rollouts recover %s --action abort\n", appSlug)
		return
	}
	if summary.Deployment.TrafficPercent > 0 && summary.Deployment.TrafficPercent < 100 {
		// H10-10: a plain split has no single previous release either; the
		// server refuses a plain rollback, and promoting the earlier live
		// release is the way back, as for a canary.
		if prev := summary.Previous; prev != nil && prev.Status == statusLive {
			_, _ = fmt.Fprintf(w, "  Undo split: gregale release traffic promote --app %s --release %s\n", appSlug, deploymentLabel(*prev))
			return
		}
		_, _ = fmt.Fprintf(w, "  Undo split: gregale release traffic status %s, then gregale release traffic promote --app %s --deployment <earlier release>\n", appSlug, appSlug)
		return
	}
	if summary.RollbackTargetID == "" {
		_, _ = fmt.Fprintln(w, "  Rollback: unavailable (no previous release)")
		return
	}
	// ADR-198: print the revision handle when the target has one. This line is
	// meant to be copy-pasted, and a uuid is the one thing in this output a
	// human cannot retype or recognise later. Rows predating the revision
	// column still fall back to the id so the command always works.
	target := summary.RollbackTargetID
	if label := renderRevision(summary.RollbackTargetRevision); label != "" {
		target = label
	}
	_, _ = fmt.Fprintf(w, "  Rollback: gregale rollback %s --to %s\n", appSlug, target)
}

// waitForDeploymentReceiptUntil is the timeout-aware implementation used by
// JSON deploys whenever lifecycle waiting is enabled (the default).
func waitForDeploymentReceiptUntil(ctx context.Context, c *Client, dep api.DeploymentResponse, deadline time.Duration) (api.DeploymentResponse, bool) {
	if isCompletedDeployment(dep) {
		return deploymentWithReceipt(ctx, c, dep), true
	}
	if c == nil {
		return api.DeploymentResponse{}, false
	}
	return pollDeploymentFinalUntilContext(ctx, c, dep, deadline)
}

// deploymentWaitResumeCommand is deliberately emitted as a complete command
// so a timed-out deploy can be resumed without reconstructing flags from logs.
func deploymentWaitResumeCommand(deploymentID string, deadline time.Duration) string {
	return deploymentWaitResumeCommandWithRollout(deploymentID, deadline, false)
}

func deploymentWaitResumeCommandWithRollout(deploymentID string, deadline time.Duration, rollout bool) string {
	seconds := int(deadline / time.Second)
	if seconds <= 0 {
		seconds = defaultDeployWaitTimeoutSeconds
	}
	rolloutFlag := ""
	if rollout {
		rolloutFlag = " --rollout"
	}
	return fmt.Sprintf("%s release wait %s%s --timeout %d", deployRecoveryCLI(), recoveryArgument(deploymentID), rolloutFlag, seconds)
}

func warnDeploymentWaitTimeout(appSlug, deploymentID string, deadline time.Duration) {
	PrintWarn(osStderr,
		"deployment wait timed out after %s; server continues processing; resume with: %s; follow logs with: gregale logs %s --deployment %s --follow",
		deadline, deploymentWaitResumeCommand(deploymentID, deadline), appSlug, deploymentID)
}

func warnDeploymentRolloutTimeout(appSlug, deploymentID string, deadline time.Duration) {
	PrintWarn(osStderr,
		"safe rollout timed out after %s; server continues processing; resume with: %s; follow logs with: gregale logs %s --deployment %s --follow",
		deadline, deploymentWaitResumeCommandWithRollout(deploymentID, deadline, true), appSlug, deploymentID)
}

func warnDeploymentTimeoutForMode(appSlug, deploymentID string, deadline time.Duration, waitForRollout bool) {
	if waitForRollout {
		warnDeploymentRolloutTimeout(appSlug, deploymentID, deadline)
		return
	}
	warnDeploymentWaitTimeout(appSlug, deploymentID, deadline)
}

// writeWaitedDeploymentReceiptUntil emits a single terminal-or-timeout JSON
// object using the caller's wait deadline. A timeout still returns the
// accepted deployment id so automation can resume with `deployment wait`.
func writeWaitedDeploymentReceiptUntil(ctx context.Context, c *Client, dep api.DeploymentResponse, prov *zeroConfigProvenance, appURL, sourceSHA256, appSlug string, deadline time.Duration) int {
	return writeWaitedDeploymentReceiptUntilWithOptions(ctx, c, dep, prov, appURL, sourceSHA256, appSlug, deadline, false, false)
}

func writeWaitedDeploymentReceiptUntilWithOptions(ctx context.Context, c *Client, dep api.DeploymentResponse, prov *zeroConfigProvenance, appURL, sourceSHA256, appSlug string, deadline time.Duration, waitForRollout, darkDeploy bool, simplePlans ...*simpleapp.Plan) int {
	return writeWaitedDeploymentReceiptUntilWithSourceMaps(ctx, c, dep, prov, appURL, sourceSHA256, appSlug, deadline, waitForRollout, darkDeploy, nil, simplePlans...)
}

func writeWaitedDeploymentReceiptUntilWithSourceMaps(ctx context.Context, c *Client, dep api.DeploymentResponse, prov *zeroConfigProvenance, appURL, sourceSHA256, appSlug string, deadline time.Duration, waitForRollout, darkDeploy bool, sourceMaps *api.IssueSourceMapsMetadata, simplePlans ...*simpleapp.Plan) int {
	if deadline <= 0 {
		deadline = defaultDeployWaitTimeout
	}
	waitCtx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	stage := "deployment"
	final, ok := waitForDeploymentReceiptUntil(waitCtx, c, dep, deadline)
	if ok && waitForRollout && final.Status == statusLive && !deploymentRolloutComplete(final) {
		stage = "rollout"
		final, ok = waitForDeploymentRollout(waitCtx, c, final)
	}
	if !ok {
		receiptDep := dep
		if final.ID != "" {
			receiptDep = final
		}
		receipt := newDeployReceipt(receiptDep, prov, appURL, sourceSHA256, simplePlans...)
		receipt.IssueSourceMaps = sourceMaps
		receipt.Interrupted = errors.Is(ctx.Err(), context.Canceled)
		receipt.TimedOut = !receipt.Interrupted
		receipt.WaitStage = stage
		receipt.Recovery = newDeployRecovery(stage, appSlug, receiptDep.ID, "", deadline, waitForRollout)
		if session := sessionFromContext(ctx); session != nil {
			receipt.Recovery.setResumeCommand(session.resumeCommandWithTimeout(deadline))
		}
		receipt.ResumeCommand = receipt.Recovery.ResumeCommand
		if code := jsonOut(writeJSON(sessionDeployReceipt(ctx, receipt))); code != 0 {
			return code
		}
		if receipt.Interrupted {
			return printSessionWaitRecovery(ctx, context.Canceled, receiptDep, appSlug, stage, deadline, waitForRollout, 130)
		}
		return printSessionWaitRecovery(ctx, deploymentWaitDeadlineError(deadline), receiptDep, appSlug, stage, deadline, waitForRollout, 3)
	}
	var configurationErr error
	if session := sessionFromContext(ctx); session != nil && final.Status == statusLive && (!waitForRollout || final.RolloutState != rolloutStateAborted) && (!darkDeploy || final.TrafficPercent == 0) {
		configurationErr = session.applySettings(ctx, c)
		if configurationErr == nil {
			configurationErr = session.applyActivatedPostgresChanges(ctx, c, final)
		}
	}
	receipt := newDeployReceipt(final, prov, appURL, sourceSHA256, simplePlans...)
	receipt.IssueSourceMaps = sourceMaps
	if final.Status == statusLive && darkDeploy && final.TrafficPercent == 0 {
		receipt.PreviewURL = deploymentPreviewURL(ctx, c, final.ID)
		receipt.PromotionCommand, _ = deploymentPromotionCommand(ctx, c, appSlug, final)
	}
	if final.Status == statusLive && !darkDeploy {
		if summary, summaryOK := deploymentWithReleaseSummary(ctx, c, appSlug, final.ID); summaryOK {
			receipt.ReleaseSummary = newDeployReleaseSummary(summary, appSlug)
		}
	}
	if final.Status != statusLive {
		receipt.WaitStage = "deployment"
	} else if waitForRollout && final.RolloutState == rolloutStateAborted {
		receipt.WaitStage = "rollout"
	}
	if receipt.WaitStage != "" {
		receipt.Recovery = failedDeploymentRecovery(appSlug, final)
		receipt.Recovery.Stage = receipt.WaitStage
		receipt.Recovery.Hint = "The deployment or rollout reached a failed terminal state. Inspect the deployment and its logs before submitting a corrected deployment."
	}
	if configurationErr != nil {
		receipt.WaitStage = "configuration"
		receipt.Recovery = sessionFromContext(ctx).recoveryForError("configuration", deadline, configurationErr)
	}
	if code := jsonOut(writeJSON(sessionDeployReceipt(ctx, receipt))); code != 0 {
		return code
	}
	if configurationErr != nil {
		return printErr("Saved deploy settings remain pending", &deployRecoveryError{err: configurationErr, recovery: receipt.Recovery})
	}
	if waitForRollout && final.RolloutState == rolloutStateAborted {
		return 1
	}
	if final.Status != statusLive {
		return 1
	}
	if darkDeploy && final.TrafficPercent != 0 {
		PrintFail(osStderr, "Deployment %s became live with %d%% production traffic; expected 0%%", final.ID, final.TrafficPercent)
		return 1
	}
	return 0
}
