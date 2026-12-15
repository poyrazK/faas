package main

import (
	"context"
	"errors"
	"flag"
	"time"

	"github.com/onebox-faas/faas/pkg/previewregression"
)

func cmdPreviewRegression(args []string) int {
	fs := newFlagSet("preview regression", flag.ContinueOnError)
	failed := fs.String("failed-deployment", "", "exact deployment that recorded the failed check")
	changes := fs.Bool("changes", false, "compare the exact releases at a confirmed boundary")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || !validCLISlug(fs.Arg(0)) {
		return printErr("Invalid preview", errors.New("supply a PR preview root slug"))
	}
	req := previewregression.Request{FailedDeploymentID: *failed}
	if err := req.Validate(); err != nil {
		return printErr("Invalid failure", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	preview, err := client.GetPreview(ctx, fs.Arg(0))
	if err == nil && preview.App.Slug != fs.Arg(0) {
		err = previewregression.ErrInvalidTarget
	}
	if err != nil {
		return printErr("Could not load preview", err)
	}
	result, err := previewregression.Find(ctx, client, preview.App, req, dashboardBaseURL(client.BaseURL()))
	if err != nil {
		return printErr("Could not find regression", err)
	}
	if *changes {
		result.ReadChanges(ctx, client)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(result)); code != 0 {
			return code
		}
	} else {
		PrintProgress(osStdout, "%s", result.Detail)
		if result.CheckPath != "" {
			PrintProgress(osStdout, "%s · GET %s", result.CheckName, result.CheckPath)
		}
		printRegressionRelease("Last passing", result.LastPassing)
		if result.FirstFailing != nil {
			printRegressionRelease("First failing", result.FirstFailing)
		} else {
			printRegressionRelease("Earliest observed failure", result.EarliestObservedFailure)
		}
		if result.Gap != nil {
			PrintProgress(osStdout, "Evidence gap at v%d · %s", result.Gap.Revision, result.Gap.Label())
		}
		if result.SameCommit {
			PrintProgress(osStdout, "Both deployments used the same commit.")
		}
		if diff := result.ReleaseDiff; diff != nil {
			for _, line := range diff.Lines {
				PrintProgress(osStdout, "%s", line)
			}
			if diff.Code != nil && diff.Code.CompareURL != "" {
				PrintProgress(osStdout, "%s", diff.Code.CompareURL)
			}
		}
		PrintProgress(osStdout, "%s", result.ReviewURL)
	}
	if result.Outcome == previewregression.Confirmed {
		return 0
	}
	return 1
}

func printRegressionRelease(label string, release *previewregression.Release) {
	if release != nil {
		PrintProgress(osStdout, "%s · v%d · HTTP %d · %s · %s", label, release.Revision, release.HTTPStatus, release.CommitSHA, release.DeploymentID)
		PrintProgress(osStdout, "%s", release.EvidenceURL)
	}
}
