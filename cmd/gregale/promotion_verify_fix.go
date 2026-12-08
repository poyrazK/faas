package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/comparisonadvance"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/safetext"
)

func cmdPromotionVerifyFix(args []string) int {
	fs := newFlagSet("release verify-fix", flag.ContinueOnError)
	app := fs.String("app", "", "app slug that owns the repair")
	attempt := fs.String("from-promotion", "", "the original failed promotion attempt")
	incident := fs.String("from-incident", "", "the original regression incident ID")
	comparison := fs.String("from-comparison", "", "the production replay comparison ID")
	link := fs.String("tracking-url", "", "tracking URL for a repair without a saved draft")
	rollout := fs.String("rollout", "", "start a comparison repair with the balanced canary")
	promote := fs.Bool("promote", false, "review and promote the staged repair")
	check := fs.Bool("check", false, "verify the original GET after an accepted promotion")
	yes := fs.Bool("yes", false, "confirm the reviewed promotion")
	if err := fs.Parse(args); err != nil || rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	set := flagSetWasSet(fs)
	_, validIncident := api.RegressionIncidentKey(*incident)
	selectors := 0
	for _, key := range []string{"from-incident", "from-promotion", "from-comparison"} {
		if set[key] {
			selectors++
		}
	}
	if selectors != 1 || (set["from-comparison"] && (!api.ValidProductionReplayComparisonID(*comparison) || *link != "")) ||
		set["from-incident"] && !validIncident ||
		set["from-promotion"] && !api.ValidDeploymentAttemptID(*attempt) ||
		*promote && *check || *yes && !*promote {
		return printErr("Invalid repair verification", errors.New("pass --from-comparison, --from-incident, or --from-promotion. Choose at most one of --promote or --check"))
	}
	if set["rollout"] && (*rollout != api.ReleaseAutomationBalanced || *comparison == "" || !*promote) {
		return printErr("Invalid repair rollout", errors.New("--rollout balanced requires --from-comparison and --promote"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), testTerminationSignals()...)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	var result previewrepro.ProductionFixRelease
	var selection api.ProductionRepairVerificationTarget
	var parent string
	if *comparison != "" {
		parent, err = previewParentFilter(*app)
		if err != nil || parent == "" {
			return printErr("Could not select the comparison app", errors.New("run from a linked checkout or pass --app SLUG"))
		}
		resolved, err := client.GetApp(ctx, parent)
		if err != nil {
			return printErr("Could not read the comparison app", err)
		}
		result, selection, err = previewrepro.ReadComparisonFix(ctx, client, resolved, *comparison)
		if err != nil {
			return printErr("Could not read the comparison repair", err)
		}
	} else {
		repair, target, err := resolveVerifyFixTarget(ctx, client, *app, *attempt, *incident, *link)
		if err != nil {
			return printErr("Could not open the repair", err)
		}
		parent = repair.App
		result, err = previewrepro.ReadProductionFixRelease(ctx, client, repair, target)
		if err != nil {
			return printErr("Could not read the repair's production release", err)
		}
		selection = result.VerificationTarget(target)
	}
	switch {
	case *promote && result.CanReview():
		selection.Rollout = *rollout
		account, err := client.Whoami(ctx)
		if err != nil {
			return printErr("Could not identify the promotion account", err)
		}
		home, _, err := gregaleStateHome()
		if err != nil {
			return printErr("Could not locate the promotion plans", err)
		}
		return preparePullRequestPromotion(ctx, client, filepath.Join(home, "gregale", "pr-promotions"), account.ID, parent,
			result.Handoff, *yes, &selection, result.Path, nil)
	case *check && (result.Status == "awaiting_verification" || result.Status == "verification_pending"):
		receipt, err := client.GetDeploymentPromotionReceipt(ctx, parent, result.PromotionAttemptID)
		if err != nil {
			return printErr("Could not read the repair promotion", err)
		}
		if receipt.AppID != result.Handoff.AppID || receipt.AttemptID != result.PromotionAttemptID || receipt.DeploymentID != result.DeploymentID ||
			receipt.Scope != api.DefaultEnvScope || receipt.AcceptedAt.IsZero() {
			return printErr("Invalid repair promotion receipt", errors.New("the receipt identifies a different production release"))
		}
		return verifyProductionServingRequest(ctx, client, parent, receipt, api.PromotionServingVerificationRequest{Repair: &selection}, result.Path)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(result)); code != 0 {
			return code
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "Repair %s · %s\n", result.Status, result.PullRequestURL)
		if result.MergeCommitSHA != "" {
			_, _ = fmt.Fprintf(osStdout, "Merge %s\n", result.MergeCommitSHA)
		}
		if proof := result.Verification; proof != nil {
			_, _ = fmt.Fprintf(osStdout, "GET %s returned HTTP %d from %s\n", result.Path, proof.HTTPStatus, proof.ObservedDeploymentID)
		}
		if canary := result.Rollout; canary != nil {
			_, _ = fmt.Fprintf(osStdout, "Balanced rollout %s · %d%% traffic\n", canary.Status, canary.TrafficPercent)
			printComparisonCanaryHealth(osStdout, canary.Health)
			if canary.Check != nil {
				_, _ = fmt.Fprintf(osStdout, "Comparison GET %s · %s\n", result.Path, canary.Check.Status)
				if proof := canary.Check.Candidate; proof != nil && proof.MatchesExpectedDeployment(proof.ObservedDeploymentID) {
					_, _ = fmt.Fprintf(osStdout, "  Canary GET %s returned HTTP %d from %s\n", result.Path, proof.HTTPStatus, proof.ObservedDeploymentID)
				}
				if proof := canary.Check.Predecessor; proof != nil && proof.MatchesExpectedDeployment(proof.ObservedDeploymentID) {
					_, _ = fmt.Fprintf(osStdout, "  Predecessor GET %s returned HTTP %d from %s\n", result.Path, proof.HTTPStatus, proof.ObservedDeploymentID)
				}
				if proof := canary.Check.Restoration; proof != nil && proof.VerifiesExpectedDeployment() {
					_, _ = fmt.Fprintf(osStdout, "Restored GET %s returned HTTP %d from %s\n", result.Path, proof.HTTPStatus, proof.ObservedDeploymentID)
				}
			}
		}
		if result.CurrentTraffic != nil {
			for _, serving := range result.CurrentTraffic.Deployments {
				_, _ = fmt.Fprintf(osStdout, "Current production traffic %d%% to %s\n", serving.TrafficPercent, serving.DeploymentID)
			}
		}
		follow := promotionRepairCommand(parent, *attempt)
		if *link != "" {
			follow += " --tracking-url " + safetext.ShellSingleQuote(*link)
		}
		if *incident != "" {
			follow = "gregale release fix verify --from-incident " + strings.ToLower(*incident)
		}
		if *comparison != "" {
			follow = comparisonProductionCommand(parent, *comparison)
		}
		follow = configuredPreviewRepairCommand(follow)
		switch result.Status {
		case "preview_verification_required":
			_, _ = fmt.Fprintf(osStdout, "The merged repair needs a retained preview check for GET %s.\n", result.Path)
		case "awaiting_promotion", "awaiting_staged_check":
			_, _ = fmt.Fprintln(osStdout, follow+" --promote")
		case "awaiting_verification", "verification_pending":
			_, _ = fmt.Fprintln(osStdout, follow+" --check")
		case "rolling_out":
			if rollout := result.Rollout; *comparison != "" && rollout != nil && rollout.Step < rollout.TotalSteps-1 &&
				comparisonadvance.ChecksPassed(rollout.Check, result.Path, result.DeploymentID, rollout.PredecessorDeploymentID) {
				_, _ = fmt.Fprintln(osStdout, configuredPreviewRepairCommand(fmt.Sprintf("gregale rollouts recover %s --action advance --from-comparison %s --expected-step %d",
					safetext.ShellSingleQuote(parent), *comparison, rollout.Step)))
			}
		case "failed":
			if result.Rollback != nil {
				_, _ = fmt.Fprintf(osStdout, "Rollback %s · %s\n", result.Rollback.ID, result.Rollback.Status)
			}
			if result.RollbackAvailable || result.Rollback != nil {
				_, _ = fmt.Fprintln(osStdout, configuredPreviewRepairCommand("gregale release rollback --app "+parent+" --from-comparison "+*comparison))
			}
		}
	}
	if result.Status == "failed" || result.Status == "rollout_aborted" || (*promote || *check) && result.Status != "verified" && result.Status != "rolling_out" {
		return 1
	}
	return 0
}

func resolveVerifyFixTarget(ctx context.Context, client *Client, app, attempt, incident, link string) (previewrepro.ProductionRepair, previewrepro.ProductionFixTarget, error) {
	if incident != "" {
		repair, target, err := previewrepro.ResolveIncidentFix(ctx, client, api.AppResponse{Slug: app}, incident)
		if err == nil && link != "" && link != target.TrackingURL(client.BaseURL()) {
			err = errors.New("the tracking link must match the registered incident repair")
		}
		return repair, target, err
	}
	var target previewrepro.ProductionFixTarget
	if link != "" {
		var err error
		target, err = previewrepro.ParseProductionFixLink(link, client.BaseURL())
		if err != nil || target.PromotionAttemptID != attempt || app != "" && target.App != app {
			return previewrepro.ProductionRepair{}, target, errors.New("use the same app and promotion attempt as the repair tracking link")
		}
		app = target.App
	}
	repair, err := resolveProductionRepair(ctx, client, app, attempt, "")
	if err != nil {
		return repair, target, err
	}
	target, err = previewrepro.ResolvePromotionFix(ctx, client, repair, target)
	if err == nil && target.PRNumber == 0 {
		err = errors.New("register the reviewed repair draft or pass its legacy --tracking-url")
	}
	return repair, target, err
}

func promotionRepairCommand(app, attempt string) string {
	return "gregale release fix verify --app " + safetext.ShellSingleQuote(app) + " --from-promotion " + attempt
}
