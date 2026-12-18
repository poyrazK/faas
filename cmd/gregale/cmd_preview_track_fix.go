package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os/signal"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
)

func cmdPreviewTrackFix(args []string) int {
	fs := newFlagSet("preview track-fix", flag.ContinueOnError)
	commit := fs.String("fix-commit", "", "full SHA of the pushed fix or HEAD from the repair checkout")
	path := fs.String("path", ".", "repair checkout for --fix-commit HEAD")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || flagSetWasSet(fs)["path"] && *commit != "HEAD" {
		return printErr("Invalid preview fix tracking request", errors.New("supply an exact preview link. Use --path with --fix-commit HEAD"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), testTerminationSignals()...)
	defer stop()
	link := fs.Arg(0)
	if *commit == "" {
		target, err := previewrepro.ParseFixTrackingLink(link, client.BaseURL())
		if err != nil {
			return printErr("Invalid preview fix tracking link", err)
		}
		receipt, err := previewrepro.ReadTrackedPreviewFix(ctx, client, target)
		if err != nil {
			return printErr("Could not read the tracked fix", err)
		}
		return printTrackedPreviewFix(receipt)
	}
	if *commit == "HEAD" {
		plan, err := resolveDevLocalPreviewDeployment(ctx, link, "", "")
		if err != nil {
			return printErr("Could not resolve the failed release", err)
		}
		_, _, head, err := devLocalPreviewCheckout(*path, plan.PreviewReproductionPlan)
		if err != nil {
			return printDevLocalPreviewError("Could not resolve the fix commit", err, &plan.PreviewReproductionPlan)
		}
		*commit = head
	}
	target, err := previewrepro.ParseFixReviewLink(link, client.BaseURL(), *commit)
	if err != nil || target.Request.FixDeploymentID != "" {
		return printErr("Invalid preview fix tracking request", errors.New("use the failed release link and the full SHA of the pushed fix"))
	}
	track, err := client.PutAppsSlugPreviewFixTracksPreviewIDCommit(ctx, target.ParentApp, target.Preview, target.Request.FailedDeploymentID, *commit)
	if err != nil {
		return printErr("Could not track the fix", err)
	}
	return printTrackedPreviewFix(previewrepro.TrackedPreviewFix{PreviewFixTrackingResponse: track, TrackingURL: previewrepro.FixTrackingURL(client.BaseURL(), track)})
}

func printTrackedPreviewFix(receipt previewrepro.TrackedPreviewFix) int {
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	switch {
	case receipt.Comparison != nil:
		_, _ = fmt.Fprintln(osStdout, receipt.Comparison.Detail)
		_, _ = fmt.Fprintln(osStdout, receipt.ComparisonURL)
	case receipt.FixDeploymentID != "":
		_, _ = fmt.Fprintf(osStdout, "Tracking deployment %s for fix %s\n", receipt.FixDeploymentID, receipt.FixCommitSHA)
	case receipt.Status == api.PreviewFixTrackClosed:
		_, _ = fmt.Fprintln(osStdout, "The preview closed before a deployment was recorded for the fix.")
	default:
		_, _ = fmt.Fprintf(osStdout, "Waiting for a deployment of fix %s\n", receipt.FixCommitSHA)
	}
	if receipt.PublicationStatus != "" {
		_, _ = fmt.Fprintf(osStdout, "GitHub publication  %s\n", receipt.PublicationStatus)
		if receipt.GitHubCheckURL != "" {
			_, _ = fmt.Fprintln(osStdout, receipt.GitHubCheckURL)
		}
	}
	_, _ = fmt.Fprintln(osStdout, receipt.TrackingURL)
	return 0
}
