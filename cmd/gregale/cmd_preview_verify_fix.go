package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/safetext"
)

type previewFixCLIResult struct {
	apihostingreceipt.PreviewFixComparison
	ComparisonURL string `json:"comparison_url,omitempty"`
}

type previewFixWaitReceipt struct {
	previewFixCLIResult
	WaitStatus    string `json:"wait_status"`
	ResumeCommand string `json:"resume_command"`
}

func cmdPreviewVerifyFix(args []string) int {
	fs := newFlagSet("preview verify-fix", flag.ContinueOnError)
	failed := fs.String("failed-deployment", "", "exact deployment from the original failed preview")
	failedBrowser := fs.String("failed-browser-check", "", "exact required browser check that failed")
	commit := fs.String("fix-commit", "", "full commit SHA of the proposed fix")
	fix := fs.String("fix-deployment", "", "exact fix deployment from a previous comparison")
	fixBrowser := fs.String("fix-browser-check", "", "exact fix browser check from a previous comparison")
	wait := fs.Bool("wait", false, "wait for GitHub to acknowledge an already queued publication")
	waitForFix := fs.Bool("wait-for-fix", false, "wait for the requested preview deployment and compare its recorded check")
	timeout := secondsOrDurationFlag(fs, "timeout", 30, "maximum wait in seconds or as a duration")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		return printErr("Invalid preview", errors.New("supply a PR preview root slug or a Gregale review link"))
	}
	if *timeout <= 0 || *timeout > 600 {
		return printErr("Invalid wait timeout", errors.New("use a timeout between 1s and 10m"))
	}
	if *wait && *waitForFix {
		return printErr("Invalid wait flags", errors.New("choose either --wait or --wait-for-fix"))
	}
	req := apihostingreceipt.PreviewFixRequest{FailedDeploymentID: *failed, FixCommitSHA: *commit, FixDeploymentID: *fix}
	browserReq := api.PreviewBrowserFixRequest{FailedCheckID: *failedBrowser, FixCommitSHA: *commit, FixCheckID: *fixBrowser}
	browser := *failedBrowser != "" || *fixBrowser != ""
	if browser && (*failed != "" || *fix != "") {
		return printErr("Invalid fix verification", errors.New("choose either browser check IDs or deployment IDs"))
	}
	slug, inputLink := fs.Arg(0), ""
	if strings.Contains(slug, "://") {
		if *failed != "" || *fix != "" || browser {
			return printErr("Invalid preview", errors.New("use the selectors in the review link"))
		}
		inputLink = slug
	} else {
		if !validCLISlug(slug) {
			return printErr("Invalid preview", errors.New("supply a PR preview root slug or a Gregale review link"))
		}
		if !browser {
			if err := req.Validate(); err != nil {
				return printErr("Invalid fix verification", err)
			}
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	apiBase := client.BaseURL()
	if target, ok := previewrepro.ParseBrowserFixReviewLink(inputLink, apiBase); ok {
		slug, browserReq, browser = target.Preview, target.Request, true
		if *commit != "" {
			if browserReq.FixCommitSHA != "" && browserReq.FixCommitSHA != *commit {
				return printErr("Invalid fix verification", errors.New("use the fix commit from the browser tracking link"))
			}
			browserReq.FixCommitSHA = *commit
		}
	}
	if browser {
		if *wait {
			return printErr("Invalid wait flag", errors.New("use --wait-for-fix to wait for a browser comparison"))
		}
		if err := browserReq.Validate(); err != nil {
			return printErr("Invalid fix verification", err)
		}
		return verifyBrowserFix(client, slug, browserReq, *waitForFix, *timeout)
	}
	if inputLink != "" {
		target, err := previewrepro.ParseFixReviewLink(inputLink, apiBase, *commit)
		if err != nil {
			return printErr("Invalid preview review link", err)
		}
		slug, req = target.Preview, target.Request
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(*timeout)*time.Second)
	defer cancel()
	initial := apihostingreceipt.PreviewFixComparison{Preview: slug, Recheck: req}
	stopWaiting := func(result apihostingreceipt.PreviewFixComparison) int {
		return renderPreviewFixWaitReceipt(result, apiBase, inputLink, ctx.Err(), *timeout)
	}
	preview, err := client.GetPreview(ctx, slug)
	if err == nil && preview.App.Slug != slug {
		err = errors.New("the response did not match the requested preview")
	}
	if err == nil && req.FixCommitSHA == "" {
		req, err = previewrepro.ResolveFixReviewCommit(ctx, client, preview.App, req)
	}
	if err != nil {
		if *waitForFix && ctx.Err() != nil {
			return stopWaiting(initial)
		}
		return printPreviewFixError(ctx, err)
	}
	result, err := apihostingreceipt.ComparePreviewFix(ctx, client, preview.App, req)
	if err != nil {
		if *waitForFix && ctx.Err() != nil {
			return stopWaiting(initial)
		}
		return printPreviewFixError(ctx, err)
	}
	poll := time.NewTicker(time.Second)
	defer poll.Stop()
	if *waitForFix {
		var pinReported bool
		for result.AwaitingFix {
			if !pinReported && result.Recheck.FixDeploymentID != "" {
				PrintProgress(osStderr, "Following fix deployment %s", result.Recheck.FixDeploymentID)
				if link := previewrepro.FixComparisonURL(apiBase, result); link != "" {
					PrintProgress(osStderr, "%s", link)
				}
				pinReported = true
			}
			select {
			case <-ctx.Done():
				return stopWaiting(result)
			case <-poll.C:
			}
			fresh, err := apihostingreceipt.ComparePreviewFix(ctx, client, preview.App, result.Recheck)
			if err != nil {
				if ctx.Err() != nil {
					return stopWaiting(result)
				}
				if api.TransientReadError(err) {
					continue
				}
				return printPreviewFixError(ctx, err)
			}
			result = fresh
		}
	}
	var timedOut bool
	for *wait && result.Publication != nil && result.Publication.Status == apihostingreceipt.PreviewFixPublicationQueued && !timedOut {
		select {
		case <-ctx.Done():
			timedOut = true
		case <-poll.C:
			fresh, err := apihostingreceipt.ComparePreviewFix(ctx, client, preview.App, result.Recheck)
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				timedOut = true
			} else if err != nil {
				return printPreviewFixError(ctx, err)
			} else {
				result = fresh
			}
		}
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		if *waitForFix {
			return stopWaiting(result)
		}
		return 130
	}
	link := previewrepro.FixComparisonURL(apiBase, result)
	if jsonOutput {
		if code := jsonOut(writeJSON(previewFixCLIResult{PreviewFixComparison: result, ComparisonURL: link})); code != 0 {
			return code
		}
	} else {
		printPreviewFixRelease("Before", result.Before)
		printPreviewFixRelease("After", result.After)
		PrintProgress(osStdout, "%s", result.Detail)
		if link != "" {
			PrintProgress(osStdout, "%s", link)
		}
		if p := result.Publication; p != nil {
			PrintProgress(osStdout, "GitHub publication · %s", p.Label())
			if p.GitHubCheckURL != "" {
				PrintProgress(osStdout, "%s", p.GitHubCheckURL)
			}
		}
		if *wait && result.Publication == nil && result.Verified() {
			PrintProgress(osStdout, "Publish the comparison from the signed-in review page first.")
		}
		if timedOut {
			PrintProgress(osStdout, "Timed out waiting for GitHub publication.")
		}
	}
	if *wait && (result.Publication == nil || result.Publication.Status != apihostingreceipt.PreviewFixPublicationPublished) {
		return 1
	}
	if result.Verified() {
		return 0
	}
	return 1
}

func renderPreviewFixWaitReceipt(result apihostingreceipt.PreviewFixComparison, apiBase, inputLink string, err error, timeout int) int {
	status, detail, exit := "timed_out", "Timed out waiting for the fix deployment and its check.", 3
	if errors.Is(err, context.Canceled) {
		status, detail, exit = "interrupted", "Stopped waiting for the fix deployment and its check.", 130
	}
	req := result.Recheck
	link := previewrepro.FixComparisonURL(apiBase, result)
	command := "gregale --json preview verify-fix "
	switch {
	case link != "":
		command += safetext.ShellSingleQuote(link)
	case inputLink != "":
		command += safetext.ShellSingleQuote(inputLink)
		if req.FixCommitSHA != "" {
			command += " --fix-commit " + req.FixCommitSHA
		}
	default:
		command += result.Preview + " --failed-deployment " + req.FailedDeploymentID + " --fix-commit " + req.FixCommitSHA
		if req.FixDeploymentID != "" {
			command += " --fix-deployment " + req.FixDeploymentID
		}
	}
	command += fmt.Sprintf(" --wait-for-fix --timeout %ds", timeout)
	if jsonOutput {
		receipt := previewFixWaitReceipt{
			previewFixCLIResult: previewFixCLIResult{PreviewFixComparison: result, ComparisonURL: link},
			WaitStatus:          status, ResumeCommand: command,
		}
		if code := jsonOut(writeJSON(receipt)); code != 0 {
			return code
		}
	} else {
		PrintWarn(osStderr, "%s Resume with %s", detail, command)
	}
	return exit
}

func printPreviewFixError(ctx context.Context, err error) int {
	if errors.Is(ctx.Err(), context.Canceled) {
		return 130
	}
	return printErr("Could not compare preview checks", err)
}

func printPreviewFixRelease(label string, release apihostingreceipt.PreviewFixRelease) {
	if release.Build != nil {
		PrintProgress(osStdout, "%s  %s · deployment %s · build %s · %s", label, release.CommitSHA, release.DeploymentID, release.Build.BuildID, release.Build.Status)
		return
	}
	if release.Check == nil {
		PrintProgress(osStdout, "%s  %s · deployment %s · check unavailable", label, release.CommitSHA, release.DeploymentID)
		return
	}
	PrintProgress(osStdout, "%s  %s · deployment %s · %s %s · HTTP %d", label, release.CommitSHA, release.DeploymentID,
		release.Check.Name, release.Check.Path, release.Check.HTTPStatus)
}
