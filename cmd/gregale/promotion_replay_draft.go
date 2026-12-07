package main

import (
	"context"
	"errors"
	"fmt"
	"os/signal"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

func prepareProductionComparisonDraft(ctx context.Context, client *api.Client, r productionFixSubmission) error {
	if r.ComparisonID == "" {
		return nil
	}
	return client.PrepareProductionReplayDraft(ctx, r.App, r.ComparisonID, api.ProductionReplayDraftPlan{
		BaseBranch: r.BaseBranch, BaseCommit: r.BaseCommit, FixCommit: r.FixCommit,
		TestedSourceTree: r.TestedSourceTree, FixtureSHA256: r.FixtureSHA256,
	})
}

func productionReplayDraftCommand(app, comparison string) string {
	return "gregale release submit-fix --app " + safetext.ShellSingleQuote(app) + " --from-comparison " + comparison
}

func comparisonProductionCommand(app, comparison string) string {
	return "gregale release verify-fix --app " + safetext.ShellSingleQuote(app) + " --from-comparison " + comparison
}

func cmdProductionReplayDraft(app, comparison, deployment string) int {
	slug, err := previewParentFilter(app)
	if err != nil {
		return printErr("Invalid app", err)
	}
	if slug == "" {
		return printErr("Missing app", errors.New("run from a linked checkout or pass --app SLUG"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), testTerminationSignals()...)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()

	var draft api.ProductionReplayDraft
	if deployment == "" {
		draft, err = client.GetProductionReplayDraft(ctx, slug, comparison)
	} else {
		draft, err = client.VerifyProductionReplayDraft(ctx, slug, comparison, api.ProductionReplayDraftCheck{DeploymentID: deployment})
	}
	if err != nil {
		return printErr("Could not resolve the comparison draft", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(draft))
	}

	_, _ = fmt.Fprintf(osStdout, "Replay comparison %s · %s\n", draft.ComparisonID, draft.Status)
	if draft.PullRequestURL != "" {
		_, _ = fmt.Fprintf(osStdout, "Draft pull request %s\n", draft.PullRequestURL)
	}
	if draft.DeploymentID != "" {
		_, _ = fmt.Fprintf(osStdout, "Private preview %s · deployment %s\n", draft.Preview, draft.DeploymentID)
	}
	if proof := draft.Verification; proof != nil && proof.HTTPStatus != 0 {
		_, _ = fmt.Fprintf(osStdout, "GET %s · HTTP %d · isolated deployment %s\n", proof.Path, proof.HTTPStatus, proof.IsolatedDeploymentID)
	}
	if production := draft.Production; production != nil {
		_, _ = fmt.Fprintf(osStdout, "Production repair · %s\n", production.Status)
		_, _ = fmt.Fprintln(osStdout, configuredPreviewRepairCommand(comparisonProductionCommand(slug, comparison)))
	}
	if draft.Status == "awaiting_verification" {
		_, _ = fmt.Fprintln(osStdout, configuredPreviewRepairCommand(productionReplayDraftCommand(slug, comparison)+" --verify-preview "+draft.DeploymentID))
	}
	return 0
}
