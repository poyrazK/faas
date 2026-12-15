package main

import (
	"context"
	"errors"
	"flag"
	"os"
	"os/signal"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/safetext"
)

func cmdPreviewCompareRoute(args []string) int {
	fs := newFlagSet("preview compare-route", flag.ContinueOnError)
	target := fs.String("target", "", "exact fix deployment dashboard link")
	stagedID := fs.String("check-staged", "", "exact staged production deployment ID from the saved comparison")
	path := fs.String("path", "", "confirm the original app-relative GET path")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		return printErr("Invalid preview route comparison", errors.New("supply a captured request evidence link or a saved comparison link"))
	}
	link := fs.Arg(0)
	run := *target != "" || *path != ""
	req := api.PreviewRouteVerification{EvidenceURL: link, TargetURL: *target, Path: *path}
	production := api.StagedPreviewRouteRequest{URL: link, Path: *path, DeploymentID: *stagedID}
	if *stagedID != "" {
		if *target != "" {
			return printErr("Invalid staged route check", errors.New("use --check-staged with the saved comparison link and --path"))
		}
		if err := production.Validate(); err != nil {
			return printErr("Invalid staged route check", err)
		}
	} else if run {
		if _, _, err := req.Targets(); err != nil {
			return printErr("Invalid preview route verification", err)
		}
	} else if _, _, err := api.ParsePreviewRouteComparisonURL(link); err != nil {
		return printErr("Invalid preview route comparison", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var result api.PreviewRouteComparison
	if *stagedID != "" {
		result, err = client.CheckStagedPreviewRoute(ctx, production)
	} else if run {
		result, err = client.VerifyPreviewRoute(ctx, req)
	} else {
		result, err = client.GetPreviewRouteComparison(ctx, link, nil)
	}
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return 130
		}
		return printErr("Could not compare the preview route", err)
	}
	exit := 0
	if *stagedID != "" && result.Production.Check.Status != api.StagedPreviewRoutePassed {
		exit = 1
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(result)); code != 0 {
			return code
		}
		return exit
	}
	PrintProgress(osStdout, "GET · %s · HTTP %d → HTTP %d", result.Before.WorkloadApp, result.Before.HTTPStatus, result.After.HTTPStatus)
	PrintProgress(osStdout, "Original · commit %s · deployment %s", result.Before.CommitSHA, result.Before.DeploymentID)
	PrintProgress(osStdout, "%s", result.Before.EvidenceURL)
	PrintProgress(osStdout, "Selected · commit %s · deployment %s", result.After.CommitSHA, result.After.DeploymentID)
	PrintProgress(osStdout, "%s", result.After.EvidenceURL)
	PrintProgress(osStdout, "View comparison · %s", result.ComparisonURL)
	if result.Publication != nil {
		receipt := apihostingreceipt.PreviewFixPublication(*result.Publication)
		PrintProgress(osStdout, "GitHub publication · %s", receipt.Label())
		if apihostingreceipt.ValidPreviewFixGitHubCheckURL(receipt.GitHubCheckURL) {
			PrintProgress(osStdout, "Open GitHub check · %s", receipt.GitHubCheckURL)
		}
	}
	if production := result.Production; production != nil {
		if production.SavedRollout != nil {
			printSavedPreviewRollout(result)
		}
		PrintProgress(osStdout, "GitHub merge · %s", production.MergeCommitSHA)
		if production.DeploymentID != "" {
			PrintProgress(osStdout, "Original staged deployment · %s", production.DeploymentID)
		}
		if check := production.Check; check != nil {
			if check.HTTPStatus != 0 {
				PrintProgress(osStdout, "Staged route · %s · HTTP %d", check.Status, check.HTTPStatus)
			} else {
				PrintProgress(osStdout, "Staged route · %s", check.Status)
			}
		}
		if production.PromotionReviewURL != "" {
			PrintProgress(osStdout, "Review promotion · %s", production.PromotionReviewURL)
		}
		if production.CanCheck && production.PromotionReviewURL == "" {
			PrintProgress(osStdout, "gregale preview route compare %s --check-staged %s --path ORIGINAL_GET_PATH",
				safetext.ShellSingleQuote(result.ComparisonURL), safetext.ShellSingleQuote(production.DeploymentID))
		}
	}
	PrintProgress(osStdout, "gregale preview route compare %s", safetext.ShellSingleQuote(result.ComparisonURL))
	return exit
}
