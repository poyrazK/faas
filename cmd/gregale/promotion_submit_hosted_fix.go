package main

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

func cmdHostedProductionFix(app, attempt, path, commit, branch, review, recovery, patchRun string) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	slug, err := previewParentFilter(app)
	if err != nil {
		return printErr("Could not resolve the repair app", err)
	}
	if slug == "" {
		return printErr("Could not resolve the repair app", errors.New("pass --app or run from a linked checkout"))
	}
	var result api.PromotionRepairSubmission
	switch {
	case patchRun != "":
		result, err = client.SavePromotionRepairSubmission(ctx, slug, attempt, api.RepairSubmissionReport{
			Branch: branch, FixCommit: commit, ValidationRunID: patchRun,
		})
	case branch != "":
		result, err = saveHostedRepairSubmission(ctx, client, slug, attempt, path, commit, branch)
	case review != "":
		result, err = client.ApplyPromotionRepairSubmission(ctx, slug, attempt, review)
	case recovery != "":
		review = recovery
		result, err = client.GetPromotionRepairSubmission(ctx, slug, attempt)
		if err != nil || result.Status != api.RepairSubmissionDraft || result.App != slug ||
			result.PromotionAttemptID != attempt || result.ReviewID != review {
			result, err = client.RecoverPromotionRepairSubmission(ctx, slug, attempt, recovery)
		}
	default:
		result, err = client.GetPromotionRepairSubmission(ctx, slug, attempt)
	}
	if err != nil {
		return printErr("Could not continue the hosted repair submission", err)
	}
	if result.App != slug || result.PromotionAttemptID != attempt || !validGitOpsPlanCommitHash(result.ReviewID) ||
		review != "" && result.ReviewID != review {
		return printErr("Could not confirm the repair submission", errors.New("the receipt identifies a different repair"))
	}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	printHostedRepairSubmission(result)
	return 0
}

func saveHostedRepairSubmission(ctx context.Context, client *api.Client, app, attempt, path, commit, branch string) (api.PromotionRepairSubmission, error) {
	var out api.PromotionRepairSubmission
	repair, err := resolveProductionRepair(ctx, client, app, attempt, "")
	if err != nil {
		return out, err
	}
	baseline := productionRepairBaseline(repair)
	checkout, err := openProductionRepairCheckout(ctx, "", path, repair, &baseline, false, true)
	if err != nil {
		return out, err
	}
	root := checkout.CheckoutPath
	lock, err := lockDeploySession(filepath.Join(root, ".git", productionRepairFilename))
	if err != nil {
		return out, err
	}
	defer func() { _ = lock.Close() }()
	pass, head, err := verifiedProductionFixCommit(ctx, repair, root, commit)
	if err != nil {
		return out, err
	}
	if pass.HTTPStatus < 200 || pass.HTTPStatus >= 300 {
		return out, errors.New("run release repair --check-fix again to record the local GET result for hosted review")
	}
	return client.SavePromotionRepairSubmission(ctx, app, attempt, api.RepairSubmissionReport{
		Branch: branch, FixCommit: head, TestedSourceTree: pass.Tree, LocalHTTPStatus: pass.HTTPStatus,
	})
}

func printHostedRepairSubmission(sub api.PromotionRepairSubmission) {
	PrintProgress(osStdout, "Repair draft · %s", sub.Status)
	if sub.PullRequestURL != "" {
		PrintProgress(osStdout, "Draft pull request %s", sub.PullRequestURL)
		return
	}
	PrintProgress(osStdout, "Base %s at %s", safetext.Clean(sub.BaseBranch), sub.BaseCommit)
	if sub.PublishBranch && sub.FixCommit == "" {
		PrintProgress(osStdout, "Branch to create %s", safetext.Clean(sub.Branch))
	} else {
		PrintProgress(osStdout, "Fix %s at %s", safetext.Clean(sub.Branch), sub.FixCommit)
	}
	source := "CLI-reported"
	if sub.ValidationRunID != "" {
		source = "Sandbox-verified"
	}
	PrintProgress(osStdout, "%s GET %s · HTTP %d · tested tree %s", source, safetext.Clean(sub.Path), sub.LocalHTTPStatus, sub.TestedSourceTree)
	for _, file := range sub.Files {
		PrintProgress(osStdout, "%s · +%d −%d", safetext.Clean(file.Path), file.Additions, file.Deletions)
	}
	if sub.Patch != "" {
		for _, line := range terminalSafeLines(sub.Patch) {
			PrintProgress(osStdout, "%s", line)
		}
	}
	if sub.CompareURL != "" {
		PrintProgress(osStdout, "Review exact diff %s", sub.CompareURL)
	}
	action := " --apply "
	if sub.Status == api.RepairSubmissionPending {
		action = " --recover "
	}
	PrintProgress(osStdout, "%s", configuredPreviewRepairCommand("gregale release fix submit --hosted --app "+
		safetext.ShellSingleQuote(sub.App)+" --from-promotion "+sub.PromotionAttemptID+action+sub.ReviewID))
}
