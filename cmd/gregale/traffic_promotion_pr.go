package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
)

// A local plan keeps the same request and attempt ID across processes and
// approval. The server's receipt and atomic review guard fence every write.
type pullRequestPromotionPlan struct {
	StagedPreviewRoute      *api.StagedPreviewPromotion             `json:"staged_preview_route,omitempty"`
	ID                      string                                  `json:"id"`
	APIBase                 string                                  `json:"api_base"`
	AccountID               string                                  `json:"account_id"`
	App                     string                                  `json:"app"`
	PullRequest             string                                  `json:"pull_request_url"`
	Candidate               string                                  `json:"candidate_deployment_id"`
	Predecessor             string                                  `json:"predecessor_deployment_id"`
	Review                  api.AppReleaseReview                    `json:"review"`
	ExpiresAt               time.Time                               `json:"expires_at"`
	Repair                  *api.ProductionRepairVerificationTarget `json:"repair,omitempty"`
	AsyncRepairVerification bool                                    `json:"async_repair_verification,omitempty"`
	RepairPath              string                                  `json:"repair_path,omitempty"`
	ApprovalID              string                                  `json:"approval_id,omitempty"`
	RepairStage             *api.ReleaseStagingEvidence             `json:"repair_stage,omitempty"`
}

func (p pullRequestPromotionPlan) validate() error {
	if !api.ValidDeploymentAttemptID(p.ID) || !validCLISlug(p.App) ||
		!api.ValidDeploymentResponseCheckID(p.Candidate) || !api.ValidDeploymentResponseCheckID(p.Predecessor) ||
		!api.ValidDeploymentResponseCheckID(p.Review.AppID) || p.Review.Scope != api.DefaultEnvScope ||
		p.Review.EnvironmentID != "" || p.Review.Protected || p.Review.LatestDeploymentID != p.Candidate ||
		len(p.Review.ServingDeploymentIDs) != 1 || p.Review.ServingDeploymentIDs[0] != p.Predecessor ||
		p.Predecessor == p.Candidate || (p.ApprovalID != "" && !api.ValidDeploymentResponseCheckID(p.ApprovalID)) || len(p.Review.ConfigurationHash) != 64 || p.ExpiresAt.IsZero() {
		return errors.New("invalid pull request promotion plan")
	}
	_, number, err := api.ParseGitHubPullRequestURL(p.PullRequest)
	if err != nil {
		return err
	}
	if p.StagedPreviewRoute != nil && (p.Repair != nil || !p.StagedPreviewRoute.Valid()) {
		return errors.New("invalid staged preview route selection")
	}
	if p.AsyncRepairVerification && (p.Repair == nil || !p.Repair.QueuesVerification()) {
		return errors.New("durable repair verification requires a regression incident or replay comparison")
	}
	if p.Repair != nil && (!p.Repair.Valid() || p.Repair.PRNumber != number || p.Repair.FromPromotion == p.ID ||
		!api.ValidPreviewReviewPath(p.RepairPath)) {
		return errors.New("invalid repair promotion selection")
	}
	return nil
}

func cmdPullRequestPromotion(app, prURL, comparisonURL, routePath, rollout, resume string, yes bool) int {
	if rollout != "" && (rollout != api.ReleaseAutomationBalanced || comparisonURL == "") {
		return printErr("Invalid rollout", errors.New("--rollout balanced requires --from-preview-comparison"))
	}
	if resume != "" && (prURL != "" || comparisonURL != "" || routePath != "" || !api.ValidDeploymentAttemptID(resume) || app != "") ||
		resume == "" && (prURL == "") == (comparisonURL == "") || (comparisonURL == "") != (routePath == "") {
		return printErr("Invalid pull request promotion", errors.New("select --from-pr, --from-preview-comparison with --path, or --resume with the saved plan ID"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	account, err := client.Whoami(ctx)
	if err != nil {
		return printErr("Could not identify the promotion account", err)
	}
	home, _, err := gregaleStateHome()
	if err != nil {
		return printErr("Could not locate the promotion plans", err)
	}
	dir := filepath.Join(home, "gregale", "pr-promotions")
	if resume != "" {
		path := filepath.Join(dir, resume+".json")
		lock, err := lockDeploySession(path)
		if err != nil {
			return printErr("Could not lock the promotion plan", err)
		}
		defer func() { _ = lock.Close() }()
		plan, err := readPullRequestPromotionPlan(path)
		if err != nil {
			return printErr("Could not read the promotion plan", err)
		}
		if plan.ID != resume || plan.APIBase != client.BaseURL() || plan.AccountID != account.ID {
			return printErr("Could not resume the promotion", errors.New("the plan belongs to a different API or account"))
		}
		return runPullRequestPromotion(ctx, client, path, plan)
	}
	var selection *api.StagedPreviewPromotion
	var comparison api.PreviewRouteComparison
	if comparisonURL != "" {
		comparison, err = client.GetPreviewRouteComparison(ctx, comparisonURL, nil)
		if err != nil {
			return printErr("Could not open the saved comparison", err)
		}
		staged, err := comparison.StagedPromotion(routePath)
		if err != nil || app != "" && app != comparison.Before.App {
			return printErr("Could not select the staged route", errors.New("use the original app, comparison, and confirmed GET path for a passing staged check"))
		}
		staged.Rollout = rollout
		selection = &staged
		app, prURL = comparison.Before.App, comparison.Production.PullRequestURL
	}
	parent, err := previewParentFilter(app)
	if err != nil {
		return printErr("Could not resolve the production app", err)
	}
	if parent == "" {
		return printErr("No linked app", errors.New("run from a linked checkout or pass --app SLUG"))
	}
	handoff, err := client.GetPullRequestProduction(ctx, parent, prURL)
	if err != nil {
		return printErr("Could not resolve the pull request's production candidate", err)
	}
	if selection != nil && (handoff.AppID != comparison.AppID || handoff.Candidate == nil || handoff.Candidate.DeploymentID != comparison.Production.DeploymentID) {
		return printErr("Could not match the saved comparison to production", api.ErrStalePullRequestPromotion())
	}
	return preparePullRequestPromotion(ctx, client, dir, account.ID, parent, handoff, yes, nil, "", selection)
}

func readPullRequestPromotionPlan(path string) (pullRequestPromotionPlan, error) {
	var plan pullRequestPromotionPlan
	data, err := os.ReadFile(path)
	if err != nil {
		return plan, err
	}
	if err := json.Unmarshal(data, &plan); err != nil {
		return plan, err
	}
	return plan, plan.validate()
}

func preparePullRequestPromotion(ctx context.Context, client *Client, dir, accountID, parent string, handoff api.PreviewProductionHandoff, yes bool,
	repair *api.ProductionRepairVerificationTarget, repairPath string, stagedRoute *api.StagedPreviewPromotion) int {
	review, err := client.GetAppReleaseReview(ctx, parent)
	if err != nil {
		return printErr("Could not read production traffic", err)
	}
	predecessor, err := handoff.CheckPullRequestPromotion(review)
	if err != nil {
		return printErr("Could not review the production candidate", err)
	}
	candidate := handoff.Candidate
	_, _ = fmt.Fprintf(os.Stderr, "PR #%d · %s\nStaged candidate %s (v%d)\nServing predecessor %s\n%s\n",
		handoff.PRNumber, parent, candidate.DeploymentID, candidate.Revision, predecessor, candidate.Evidence.NextAction.Message)
	if repair != nil {
		_, _ = fmt.Fprintf(os.Stderr, "Verify original GET %s on the staged release and after promotion\n", repairPath)
	}
	if stagedRoute != nil {
		if stagedRoute.Rollout == api.ReleaseAutomationBalanced {
			_, _ = fmt.Fprintf(os.Stderr, "Start at 1%% traffic and hold advancement until GET %s passes on the candidate and predecessor.\n", stagedRoute.Path)
		} else {
			_, _ = fmt.Fprintf(os.Stderr, "Verify GET %s on the production URL after cutover\n", stagedRoute.Path)
		}
	}
	if !yes && repair != nil && repair.QueuesVerification() {
		app, err := client.GetApp(ctx, parent)
		if err != nil {
			return printErr("Could not resolve the repair app", err)
		}
		if app.ID != handoff.AppID {
			return printErr("Could not resolve the repair app", api.ErrStalePullRequestPromotion())
		}
		if err := previewrepro.CheckProductionFixStage(ctx, client, app, candidate.DeploymentID, repairPath, candidate.Evidence.Staging); err != nil {
			return printErr("Staged repair check did not pass", err)
		}
		_, _ = fmt.Fprintf(os.Stderr, "Staged candidate passed GET %s\n", repairPath)
		if repair.Rollout == api.ReleaseAutomationBalanced {
			_, _ = fmt.Fprintf(os.Stderr, "Start %s at 1%% with %s as its predecessor. GET %s must pass before the canary advances.\n", candidate.DeploymentID, predecessor, repairPath)
		}
	}
	if !yes {
		if code := confirmYesNo("Send production traffic to this candidate and verify its response?", "--yes", "pull request promotion"); code != 0 {
			return code
		}
	}
	id, err := api.NewDeploymentPromotionAttemptID()
	if err != nil {
		return printErr("Could not create a promotion attempt", err)
	}
	plan := pullRequestPromotionPlan{ID: id, APIBase: client.BaseURL(), AccountID: accountID, App: parent,
		PullRequest: fmt.Sprintf("https://github.com/%s/pull/%d", handoff.Repository, handoff.PRNumber),
		Candidate:   candidate.DeploymentID, Predecessor: predecessor, Review: review, ExpiresAt: time.Now().Add(api.AgentApprovalTTL),
		Repair: repair, RepairPath: repairPath, StagedPreviewRoute: stagedRoute}
	if repair != nil {
		plan.RepairStage = candidate.Evidence.Staging
		plan.AsyncRepairVerification = repair.QueuesVerification()
	}
	if err := plan.validate(); err != nil {
		return printErr("Could not prepare the promotion", err)
	}
	path := filepath.Join(dir, plan.ID+".json")
	lock, err := lockDeploySession(path)
	if err != nil {
		return printErr("Could not lock the promotion plan", err)
	}
	defer func() { _ = lock.Close() }()
	if err := writePrivateDeployState(path, plan); err != nil {
		return printErr("Could not save the promotion plan", err)
	}
	return runPullRequestPromotion(ctx, client, path, plan)
}

func runPullRequestPromotion(ctx context.Context, client *Client, path string, p pullRequestPromotionPlan) int {
	req := api.UpdateDeploymentTrafficRequest{TrafficPercent: 100, ExpectedServingDeploymentID: &p.Predecessor, ExpectedReview: &p.Review, StagedPreviewRoute: p.StagedPreviewRoute}
	if p.AsyncRepairVerification {
		req.SetQueuedRepair(p.Repair)
	}
	hash, err := api.DeploymentPromotionRequestHash(p.Candidate, req)
	if err != nil {
		return printErr("Could not identify the promotion", err)
	}
	verify := func(receipt api.DeploymentPromotionReceipt) int {
		if receipt.AttemptID != p.ID || receipt.AppID != p.Review.AppID || receipt.DeploymentID != p.Candidate ||
			receipt.ExpectedServingDeploymentID != p.Predecessor || receipt.Scope != api.DefaultEnvScope ||
			receipt.RequestHash != hash || receipt.AcceptedAt.IsZero() {
			return printErr("Could not verify the promotion receipt", errors.New("the receipt identifies a different request"))
		}
		if p.Repair != nil && p.Repair.Rollout == api.ReleaseAutomationBalanced {
			draft, err := client.GetProductionReplayDraft(ctx, p.App, p.Repair.FromComparison)
			if err != nil {
				return printErr("Could not read the accepted comparison rollout", err)
			}
			if draft.Production == nil || draft.Production.PromotionAttemptID != p.ID || draft.Production.Rollout == nil {
				return printErr("Could not verify the comparison rollout", api.ErrStalePullRequestPromotion())
			}
			if jsonOutput {
				return jsonOut(writeJSON(draft))
			}
			_, _ = fmt.Fprintf(osStdout, "Balanced rollout %s · %d%% traffic\n", draft.Production.Rollout.Status, draft.Production.Rollout.TrafficPercent)
			_, _ = fmt.Fprintln(osStdout, configuredPreviewRepairCommand(comparisonProductionCommand(p.App, p.Repair.FromComparison)))
			return 0
		}
		verificationPath := p.RepairPath
		if p.StagedPreviewRoute != nil {
			if receipt.ServingVerification == nil || receipt.ServingVerification.StagedPreviewCheckID != p.StagedPreviewRoute.CheckID {
				return printErr("Could not verify the promotion receipt", errors.New("the receipt identifies a different staged route check"))
			}
			if p.StagedPreviewRoute.Rollout == api.ReleaseAutomationBalanced {
				result, err := client.GetPreviewRouteComparison(ctx, p.StagedPreviewRoute.ComparisonURL, []string{p.Review.AppID})
				if err != nil {
					return printErr("Read saved preview rollout", err)
				}
				if result.Production == nil || result.Production.Promotion == nil || result.Production.Promotion.AttemptID != receipt.AttemptID || result.Production.SavedRollout == nil {
					return printErr("Verify saved preview rollout", api.ErrStalePullRequestPromotion())
				}
				if jsonOutput {
					return jsonOut(writeJSON(result))
				}
				printSavedPreviewRollout(result)
				return 0
			}
			verificationPath = p.StagedPreviewRoute.Path
		}
		return verifyProductionServingRequest(ctx, client, p.App, receipt, api.PromotionServingVerificationRequest{Repair: p.Repair}, verificationPath)
	}
	receipt, err := client.GetDeploymentPromotionReceipt(ctx, p.App, p.ID)
	if err == nil {
		return verify(receipt)
	}
	var missing *api.APIError
	if !errors.As(err, &missing) || missing.Problem.Status != http.StatusNotFound {
		return printErr("Could not check the promotion receipt", err)
	}
	if !time.Now().Before(p.ExpiresAt) {
		return printErr("Promotion plan expired", errors.New("reopen the pull request and review production again"))
	}
	current, err := client.GetAppReleaseReview(ctx, p.App)
	if err != nil {
		return printErr("Could not recheck the production review", err)
	}
	if !reflect.DeepEqual(current, p.Review) {
		return printErr("Traffic promotion blocked", api.ErrStalePullRequestPromotion())
	}
	if p.Repair != nil {
		app, err := client.GetApp(ctx, p.App)
		if err != nil || app.ID != p.Review.AppID {
			return printErr("Could not resolve the repair app", errors.New("the app no longer matches the reviewed production repair"))
		}
		if p.Repair.FromComparison != "" {
			if err := previewrepro.RecheckComparisonFix(ctx, client, app, *p.Repair, p.Candidate, p.RepairPath); err != nil {
				return printErr("The comparison repair changed", err)
			}
		} else if p.Repair.FromIncident != "" {
			if err := previewrepro.RecheckIncidentFix(ctx, client, app, *p.Repair, p.Candidate, p.RepairPath); err != nil {
				return printErr("The registered incident repair changed", err)
			}
		} else if p.Repair.QueuesVerification() {
			if err := previewrepro.RecheckPromotionFix(ctx, client, app, *p.Repair, p.Candidate, p.RepairPath); err != nil {
				return printErr("Could not confirm the registered repair", err)
			}
		}
		if err := previewrepro.CheckProductionFixStage(ctx, client, app, p.Candidate, p.RepairPath, p.RepairStage); err != nil {
			return printErr("Staged repair check did not pass", err)
		}
	}

	_, _ = fmt.Fprintf(os.Stderr, "PR promotion plan %s\nResume with: gregale release traffic promote --resume %s\n", p.ID, p.ID)
	writeCtx := api.ContextWithDeploymentPromotionAttempt(ctx, p.ID)
	writeCtx = api.ContextWithIdempotencyKey(writeCtx, "pr-promote-"+p.ID)
	writeCtx = api.WithAgentReason(writeCtx, "Promote the reviewed production candidate for "+p.PullRequest)
	var writeErr error
	if repair := req.QueuedRepair(); repair != nil {
		_, writeErr = client.PatchDeploymentTrafficReviewedWithRepair(writeCtx, p.Candidate, p.Predecessor, p.Review, *repair)
	} else if p.StagedPreviewRoute != nil {
		_, writeErr = client.PatchDeploymentTrafficReviewedWithPreviewRoute(writeCtx, p.Candidate, p.Predecessor, p.Review, *p.StagedPreviewRoute)
	} else {
		_, writeErr = client.PatchDeploymentTrafficReviewed(writeCtx, p.Candidate, p.Predecessor, p.Review)
	}
	var refused *api.APIError
	if errors.As(writeErr, &refused) && refused.Problem.Status == http.StatusPreconditionRequired &&
		refused.Problem.Code == api.CodeApprovalRequired && refused.Problem.AgentApproval != nil {
		approval := refused.Problem.AgentApproval
		save := false
		if p.Repair != nil && p.Repair.QueuesVerification() && api.ValidDeploymentResponseCheckID(approval.ID) {
			p.ApprovalID, save = approval.ID, true
		}
		if expiry, err := time.Parse(time.RFC3339, approval.ExpiresAt); err == nil &&
			expiry.After(p.ExpiresAt) && !expiry.After(time.Now().Add(api.AgentApprovalTTL)) {
			p.ExpiresAt, save = expiry, true
		}
		if save {
			if err := writePrivateDeployState(path, p); err != nil {
				return printErr("Could not retain the approval", err)
			}
		}
		return printErr("Production approval pending", writeErr)
	}
	receipt, err = client.GetDeploymentPromotionReceipt(ctx, p.App, p.ID)
	if err != nil {
		if writeErr != nil {
			return printErr("Traffic promotion could not be confirmed", writeErr)
		}
		return printErr("Could not read the promotion receipt", err)
	}
	return verify(receipt)
}
