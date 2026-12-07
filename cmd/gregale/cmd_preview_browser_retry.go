package main

import (
	"context"
	"errors"
	"flag"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdPreviewBrowserRetry(args []string) int {
	fs := newFlagSet("preview retry-browser-check", flag.ContinueOnError)
	id := fs.String("retry", "", "review or receipt ID")
	apply := fs.Bool("apply", false, "apply this reviewed retry")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	slug := fs.Arg(0)
	if fs.NArg() != 1 || !api.ValidPreviewAppSlug(slug) ||
		(*id != "" && !api.ValidDeploymentResponseCheckID(*id)) || (*apply && *id == "") {
		return printErr("Invalid browser retry", errors.New("supply a PR preview slug and use --retry <ID> with --apply"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var receipt api.PreviewBrowserRetry
	switch {
	case *apply:
		receipt, err = client.ApplyPreviewBrowserRetry(ctx, slug, *id, "")
	case *id != "":
		receipt, err = client.GetPreviewBrowserRetry(ctx, slug, *id)
	default:
		receipt, err = client.PlanPreviewBrowserRetry(ctx, slug, "")
	}
	if err != nil {
		return printErr("Could not read or apply the browser retry", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	PrintProgress(osStdout, "Browser retry %s · %s", receipt.ID, receipt.Status)
	PrintProgress(osStdout, "Preview %s at %s", receipt.Preview, receipt.CommitSHA)
	for _, workload := range receipt.Workloads {
		PrintProgress(osStdout, "  %s · release %s", workload.ParentApp, workload.DeploymentID)
	}
	PrintProgress(osStdout, "GitHub job attempt %d · %s", receipt.Job.Attempt, receipt.Job.URL)
	if receipt.AttemptURL != "" {
		PrintProgress(osStdout, "GitHub rerun attempt %d · %s", receipt.NextAttempt, receipt.AttemptURL)
	}
	switch receipt.Status {
	case api.PreviewBrowserRetryPlanned:
		PrintProgress(osStdout, "gregale preview retry-browser-check %s --retry %s --apply", slug, receipt.ID)
	case api.PreviewBrowserRetryAccepted, api.PreviewBrowserRetryUnknown:
		PrintProgress(osStdout, "gregale preview retry-browser-check %s --retry %s", slug, receipt.ID)
	}
	return 0
}
