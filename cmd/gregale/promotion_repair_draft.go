package main

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/previewrepro"
)

func cmdPromotionRepairDraft(app, attempt string) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	repair, err := resolveProductionRepair(ctx, client, app, attempt, "")
	if err != nil {
		return printErr("Could not resolve the failed promotion", err)
	}
	draft, err := previewrepro.ReadRegisteredPromotionFix(ctx, client, repair)
	if err != nil {
		return printErr("Could not read the registered draft", err)
	}
	if draft == nil {
		return printErr("Could not find a registered draft", errors.New("apply the reviewed fix submission to register its draft"))
	}
	if jsonOutput {
		return jsonOut(writeJSON(draft))
	}
	printRebuildRepair(*draft)
	return 0
}

func printRebuildRepair(draft previewrepro.ProductionFixPreview) {
	PrintProgress(osStdout, "Continue repair · %s · %s", draft.PullRequestURL, draft.FixCommit)
	if release := draft.Production; release != nil {
		PrintProgress(osStdout, "Repair merge %s · %s", release.MergeCommitSHA, release.Status)
		if release.DeploymentID != "" {
			PrintProgress(osStdout, "Repair deployment %s", release.DeploymentID)
		}
		if release.PromotionAttemptID != "" {
			PrintProgress(osStdout, "Repair promotion %s", release.PromotionAttemptID)
		}
		if release.Verification != nil {
			PrintProgress(osStdout, "Production GET %s · HTTP %d · %s", release.Path,
				release.Verification.HTTPStatus, release.Verification.ObservedDeploymentID)
		}
		if release.CanReview() {
			PrintProgress(osStdout, "%s", configuredPreviewRepairCommand(promotionRepairCommand(draft.App, draft.PromotionAttemptID)+" --promote"))
		}
		return
	}
	switch draft.Status {
	case "pending_preview":
		PrintProgress(osStdout, "Waiting for the private fix preview")
	case "commit_changed":
		PrintProgress(osStdout, "The PR head changed. Review the new commit and verify its own preview.")
	case "unavailable":
		PrintProgress(osStdout, "The current draft preview could not be confirmed.")
	}
	if draft.ReviewURL != "" {
		PrintProgress(osStdout, "Open exact fix preview · %s", draft.ReviewURL)
	}
	if proof := draft.Verification; proof != nil {
		PrintProgress(osStdout, "Fix preview GET %s · HTTP %d · %s", draft.Path, proof.HTTPStatus, draft.DeploymentID)
	}
	if command := draft.VerifyCommand(); command != "" {
		PrintProgress(osStdout, "%s", command)
	}
}
