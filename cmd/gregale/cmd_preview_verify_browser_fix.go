package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/safetext"
)

func verifyBrowserFix(client *api.Client, slug string, req api.PreviewBrowserFixRequest, wait bool, timeout int) int {
	signalContext, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(signalContext, time.Duration(timeout)*time.Second)
	defer cancel()
	result, err := previewrepro.ReadBrowserFix(ctx, client, slug, req, wait)
	if err != nil {
		if !wait || ctx.Err() == nil {
			return printPreviewFixError(ctx, err)
		}
		return renderBrowserFixWaitReceipt(result, ctx.Err(), timeout)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(result)); code != 0 {
			return code
		}
	} else {
		printBrowserFixRun("Before", result.Before)
		if result.After != nil {
			printBrowserFixRun("After", *result.After)
		}
		PrintProgress(osStdout, "%s", result.Detail)
		if result.ComparisonURL != "" {
			PrintProgress(osStdout, "%s", result.ComparisonURL)
		}
	}
	if result.Outcome == api.PreviewBrowserFixVerified {
		return 0
	}
	return 1
}

func printBrowserFixRun(label string, check api.PreviewBrowserCheck) {
	PrintProgress(osStdout, "%s  %s · browser check %s · %s", label, check.CommitSHA, check.ID, check.Outcome)
	for _, workload := range check.Workloads {
		PrintProgress(osStdout, "  %s · deployment %s", workload.ParentApp, workload.DeploymentID)
	}
}

func renderBrowserFixWaitReceipt(result api.PreviewBrowserFixComparison, err error, timeout int) int {
	status, exit := "timed_out", 3
	if errors.Is(err, context.Canceled) {
		status, exit = "interrupted", 130
	}
	target := result.Preview + " --failed-browser-check " + safetext.ShellSingleQuote(result.Recheck.FailedCheckID)
	if result.Recheck.FixCommitSHA != "" {
		target += " --fix-commit " + result.Recheck.FixCommitSHA
	}
	if result.Recheck.FixCheckID != "" {
		target += " --fix-browser-check " + safetext.ShellSingleQuote(result.Recheck.FixCheckID)
	}
	if result.ComparisonURL != "" {
		target = safetext.ShellSingleQuote(result.ComparisonURL)
	}
	command := fmt.Sprintf("gregale --json preview verify-fix %s --wait-for-fix --timeout %ds", target, timeout)
	if jsonOutput {
		out := struct {
			api.PreviewBrowserFixComparison
			WaitStatus    string `json:"wait_status"`
			ResumeCommand string `json:"resume_command"`
		}{result, status, command}
		if code := jsonOut(writeJSON(out)); code != 0 {
			return code
		}
	} else {
		PrintWarn(osStderr, "Stopped waiting for the browser comparison. Resume with %s", command)
	}
	return exit
}
