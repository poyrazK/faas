package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// previewWaitPollInterval is a package variable so the hermetic command
// tests can exercise a queued-to-ready transition without sleeping seconds.
var previewWaitPollInterval = 2 * time.Second

type previewWaitReceipt struct {
	Preview       previewSummary                        `json:"preview"`
	Deployment    *DeployReceipt                        `json:"deployment,omitempty"`
	Environment   *api.PreviewEnvironmentStatusResponse `json:"environment,omitempty"`
	Ready         bool                                  `json:"ready"`
	TimedOut      bool                                  `json:"timed_out,omitempty"`
	ResumeCommand string                                `json:"resume_command,omitempty"`
	NextAction    string                                `json:"next_action,omitempty"`
}

// cmdPreviewWait follows the current PR head's full recorded workload set
// when available. Developer and legacy previews retain the app-scoped latest
// deployment behavior.
func cmdPreviewWait(args []string) int {
	flags, pos := splitArgsForFlags(args, "progress", "open")
	fs := newFlagSet("preview wait", flag.ContinueOnError)
	progress := fs.Bool("progress", false, "print workload transitions while waiting (human output only)")
	openURL := fs.Bool("open", false, "open the preview URL after it becomes ready")
	timeoutSeconds := secondsOrDurationFlag(fs, "timeout", defaultDeployWaitTimeoutSeconds, "maximum wait (seconds or a duration such as 10m) for preview readiness")
	commit := fs.String("commit", "", "wait until the preview serves this commit (a full or abbreviated SHA), such as the pull request's head")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if len(pos) != 1 || !validCLISlug(pos[0]) || *timeoutSeconds <= 0 || *timeoutSeconds > 24*60*60 || !validPreviewWaitCommit(*commit) {
		PrintUsage(osStderr, "usage: gregale preview wait <preview-slug> [--commit SHA] [--progress] [--open] [--timeout SECONDS]", "preview")
		return 1
	}

	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	waitTimeout := time.Duration(*timeoutSeconds) * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	if !jsonOutput {
		PrintProgress(osStdout, "Waiting for preview %s to become ready...", pos[0])
	}

	var (
		lastState       api.PreviewStatusResponse
		haveLastState   bool
		progressState   *deploymentProgressSnapshot
		lastEnvironment *api.PreviewEnvironmentStatusResponse
		progressSHA     string
		progressMembers map[string]string
	)
	for {
		state, getErr := client.GetPreviewStatus(ctx, pos[0])
		if getErr != nil {
			if haveLastState && errors.Is(ctx.Err(), context.DeadlineExceeded) {
				if lastEnvironment != nil {
					return renderPreviewEnvironmentWaitTimeout(lastState, *lastEnvironment, waitTimeout, *commit)
				}
				return renderPreviewWaitTimeout(lastState, waitTimeout, *commit)
			}
			return printErr("Could not load preview", getErr)
		}
		lastState = state
		haveLastState = true
		if state.App.PreviewPRState == "torn_down" {
			return renderPreviewWaitTerminal(state, client, false, false)
		}
		environment, envErr := client.GetRecordedPreviewEnvironment(ctx, state.App)
		if envErr != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				if lastEnvironment != nil {
					return renderPreviewEnvironmentWaitTimeout(lastState, *lastEnvironment, waitTimeout, *commit)
				}
				return renderPreviewWaitTimeout(lastState, waitTimeout, *commit)
			}
			return printErr("Could not load preview environment", envErr)
		}
		if environment != nil {
			lastEnvironment = environment
			if *progress && !jsonOutput {
				progressSHA, progressMembers = renderPreviewEnvironmentProgress(*environment, progressSHA, progressMembers)
			}
			// Until the environment records the asked-for commit, its phase
			// is an older head's: CI started by a push would otherwise pass
			// on the previous commit (ADR-20261105090226).
			atCommit := previewCommitMatches(environment.CommitSHA, *commit)
			if environment.Phase == "closed" ||
				(atCommit && (environment.Phase == "failed" || (environment.Phase == "live" && environment.Ready))) {
				return renderPreviewEnvironmentWaitTerminal(state, *environment, client, *openURL)
			}
		} else {
			if lastEnvironment != nil {
				return printErr("Preview environment disappeared", fmt.Errorf("recorded workload set for %s is no longer available", state.App.Slug))
			}
			if *progress && !jsonOutput && state.LatestDeployment != nil {
				progressState = renderDeploymentProgress(osStdout, *state.LatestDeployment, progressState)
			}
			if state.LatestDeployment != nil && isCompletedDeployment(*state.LatestDeployment) &&
				previewCommitMatches(state.LatestDeployment.CommitSHA, *commit) {
				return renderPreviewWaitTerminal(state, client, state.LatestDeployment.Status == statusLive, *openURL)
			}
		}

		timer := time.NewTimer(previewWaitPollInterval)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			if lastEnvironment != nil {
				return renderPreviewEnvironmentWaitTimeout(lastState, *lastEnvironment, waitTimeout, *commit)
			}
			return renderPreviewWaitTimeout(lastState, waitTimeout, *commit)
		case <-timer.C:
		}
	}
}

func renderPreviewEnvironmentWaitTimeout(state api.PreviewStatusResponse, environment api.PreviewEnvironmentStatusResponse, timeout time.Duration, commit string) int {
	if !previewCommitMatches(environment.CommitSHA, commit) {
		environment.BrowserCheckSetup = nil
	}
	receipt := newPreviewEnvironmentWaitReceipt(state, environment, false)
	receipt.TimedOut = true
	receipt.ResumeCommand = previewWaitResumeCommand(state.App.Slug, commit, timeout)
	receipt.NextAction = previewEnvironmentNextAction(environment)
	if jsonOutput {
		PrintWarn(osStderr, "preview environment did not become ready before the wait deadline; resume with: %s", receipt.ResumeCommand)
		if code := jsonOut(writeJSON(receipt)); code != 0 {
			return code
		}
		return 3
	}
	PrintWarn(osStderr, "preview environment %s did not become ready after %s; resume with: %s", state.App.Slug, timeout, receipt.ResumeCommand)
	PrintProgress(osStderr, "next: %s", receipt.NextAction)
	renderPreviewBrowserSetup(osStderr, environment.BrowserCheckSetup, environment.BrowserCheckRequired)
	return 3
}

func renderPreviewEnvironmentWaitTerminal(state api.PreviewStatusResponse, environment api.PreviewEnvironmentStatusResponse, client *Client, open bool) int {
	ready := environment.Phase == "live" && environment.Ready
	root := previewEnvironmentRootDeployment(state, environment)
	if root != nil {
		resolved := deploymentWithReceipt(context.Background(), client, *root)
		root = &resolved
	}
	receipt := newPreviewEnvironmentWaitReceipt(state, environment, ready)
	if root != nil {
		receipt.Preview = previewSummaryFromApp(state.App, root)
		receipt.Deployment = newDeployReceipt(*root, nil, previewURLFromApp(state.App), "")
	}
	if !ready {
		receipt.NextAction = previewEnvironmentNextAction(environment)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(receipt)); code != 0 {
			return code
		}
		if ready {
			return 0
		}
		return 1
	}
	if !ready {
		PrintFail(osStderr, "%s", environment.Summary)
		renderPreviewResponseVerification(osStderr, environment.Diagnosis)
		if diagnosis := environment.Diagnosis; diagnosis != nil && diagnosis.Failure != nil && diagnosis.Failure.LogsURL != "" {
			PrintProgress(osStderr, "Logs: %s", diagnosis.Failure.LogsURL)
		}
		PrintProgress(osStderr, "next: %s", receipt.NextAction)
		renderPreviewBrowserSetup(osStderr, environment.BrowserCheckSetup, environment.BrowserCheckRequired)
		return 1
	}
	PrintOK(osStdout, "Preview ready: %s", previewURLFromApp(state.App))
	PrintProgress(osStdout, "%d/%d workloads live at %s", environment.LiveWorkloads, environment.TotalWorkloads, environment.CommitSHA)
	if root != nil {
		PrintProgress(osStdout, "Root deployment: %s", root.ID)
	}
	renderPreviewResponseVerification(osStdout, environment.Diagnosis)
	renderPreviewBrowserSetup(osStdout, environment.BrowserCheckSetup, environment.BrowserCheckRequired)
	PrintProgress(osStdout, "Expires: %s", previewExpiry(state.App.PreviewExpiresAt))
	openPreviewURL(open, previewURLFromApp(state.App))
	return 0
}

func newPreviewEnvironmentWaitReceipt(state api.PreviewStatusResponse, environment api.PreviewEnvironmentStatusResponse, ready bool) previewWaitReceipt {
	root := previewEnvironmentRootDeployment(state, environment)
	receipt := previewWaitReceipt{
		Preview:     previewSummaryFromApp(state.App, root),
		Environment: &environment,
		Ready:       ready,
	}
	if root != nil {
		receipt.Deployment = newDeployReceipt(*root, nil, previewURLFromApp(state.App), "")
	}
	return receipt
}

func renderPreviewWaitTimeout(state api.PreviewStatusResponse, timeout time.Duration, commit string) int {
	receipt := newPreviewWaitReceipt(state, false)
	receipt.TimedOut = true
	receipt.ResumeCommand = previewWaitResumeCommand(state.App.Slug, commit, timeout)
	if receipt.Deployment == nil {
		receipt.NextAction = fmt.Sprintf("gregale preview get %s", state.App.Slug)
	} else {
		receipt.NextAction = fmt.Sprintf("gregale logs %s --deployment %s --follow", state.App.Slug, receipt.Deployment.ID)
	}
	if jsonOutput {
		PrintWarn(osStderr, "preview did not become ready before the wait deadline; resume with: %s", receipt.ResumeCommand)
		if code := jsonOut(writeJSON(receipt)); code != 0 {
			return code
		}
		return 3
	}
	PrintWarn(osStderr, "preview %s did not become ready after %s; resume with: %s", state.App.Slug, timeout, receipt.ResumeCommand)
	PrintProgress(osStderr, "next: %s", receipt.NextAction)
	return 3
}

func renderPreviewWaitTerminal(state api.PreviewStatusResponse, client *Client, ready, open bool) int {
	var final *api.DeploymentResponse
	if state.LatestDeployment != nil {
		dep := deploymentWithReceipt(context.Background(), client, *state.LatestDeployment)
		final = &dep
		state.LatestDeployment = &dep
	}
	receipt := newPreviewWaitReceipt(state, ready)
	if !ready {
		if final != nil {
			receipt.NextAction = fmt.Sprintf("gregale logs %s --deployment %s --follow", state.App.Slug, final.ID)
		} else {
			receipt.NextAction = "create a new preview from the pull request"
		}
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(receipt)); code != 0 {
			return code
		}
		if !ready {
			return 1
		}
		return 0
	}
	if !ready {
		if final != nil && final.Status == deploymentStatusFailed {
			code := renderDeployFailure(*final)
			PrintProgress(osStderr, "follow: gregale logs %s --deployment %s --follow", state.App.Slug, final.ID)
			return code
		}
		PrintFail(osStderr, "Preview %s is not ready (%s).", state.App.Slug, valueOrDash(state.App.PreviewPRState))
		PrintProgress(osStderr, "next: %s", receipt.NextAction)
		return 1
	}
	PrintOK(osStdout, "Preview ready: %s", previewURLFromApp(state.App))
	PrintProgress(osStdout, "Deployment: %s", final.ID)
	PrintProgress(osStdout, "Expires: %s", previewExpiry(state.App.PreviewExpiresAt))
	openPreviewURL(open, previewURLFromApp(state.App))
	return 0
}

func newPreviewWaitReceipt(state api.PreviewStatusResponse, ready bool) previewWaitReceipt {
	var dep *DeployReceipt
	if state.LatestDeployment != nil {
		dep = newDeployReceipt(*state.LatestDeployment, nil, previewURLFromApp(state.App), "")
	}
	return previewWaitReceipt{
		Preview:    previewSummaryFromApp(state.App, state.LatestDeployment),
		Deployment: dep,
		Ready:      ready,
	}
}

func previewURLFromApp(app api.AppResponse) string {
	return canonicalAppURL(app)
}
