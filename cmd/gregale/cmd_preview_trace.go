package main

import (
	"context"
	"errors"
	"flag"
	"os"
	"os/signal"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdPreviewTrace(args []string) int {
	fs := newFlagSet("preview trace", flag.ContinueOnError)
	url := fs.String("url", "", "managed preview URL for a request ID from a live response")
	var lookup api.PreviewRequestLookup
	fs.StringVar(&lookup.App, "app", "", "production parent app")
	fs.StringVar(&lookup.WorkloadApp, "workload-app", "", "production workload app")
	fs.StringVar(&lookup.DeploymentID, "deployment", "", "exact preview deployment UUID")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		return printErr("Invalid preview trace", errors.New("supply a request evidence link or a platform request ID"))
	}
	lookup.RequestID = fs.Arg(0)
	urlLookup := api.PreviewRequestURLLookup{URL: *url, RequestID: lookup.RequestID}
	switch {
	case previewInspectionURLTarget(fs.Arg(0)):
		if *url != "" || lookup.App != "" || lookup.WorkloadApp != "" || lookup.DeploymentID != "" {
			return printErr("Invalid preview trace", errors.New("use the request evidence link on its own"))
		}
		urlLookup = api.PreviewRequestURLLookup{URL: fs.Arg(0)}
		if _, _, err := api.ParsePreviewRequestEvidenceURL(urlLookup.URL); err != nil {
			return printErr("Invalid preview trace", err)
		}
	case *url != "":
		if lookup.App != "" || lookup.WorkloadApp != "" || lookup.DeploymentID != "" {
			return printErr("Invalid preview trace", errors.New("use --url or the exact app, workload and deployment flags"))
		}
		if _, err := urlLookup.Host(); err != nil {
			return printErr("Invalid preview trace", err)
		}
	default:
		if err := lookup.Validate(); err != nil {
			return printErr("Invalid preview trace", err)
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var result api.PreviewRequestEvidence
	if urlLookup.URL != "" {
		result, err = client.GetPreviewRequestEvidenceByURL(ctx, urlLookup)
	} else {
		result, err = client.GetPreviewRequestEvidence(ctx, lookup)
	}
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return 130
		}
		return printErr("Could not read preview request evidence", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	PrintProgress(osStdout, "%s → HTTP %d · request %s · release commit %s · deployment %s",
		result.Method, result.HTTPStatus, result.RequestID, result.CommitSHA, result.DeploymentID)
	if result.TraceID != "" {
		PrintProgress(osStdout, "Trace %s · runtime logs %s", result.TraceID, result.LogsStatus)
	} else {
		PrintProgress(osStdout, "Runtime logs %s", result.LogsStatus)
	}
	for _, line := range result.Logs {
		PrintProgress(osStdout, "%s %s %s", startResponseText(line.OccurredAt), startResponseText(line.Level), startResponseText(line.Message))
	}
	if result.LogsTruncated {
		PrintProgress(osStdout, "Runtime log lines truncated.")
	}
	return 0
}
