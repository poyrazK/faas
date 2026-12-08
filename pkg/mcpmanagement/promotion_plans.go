package mcpmanagement

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/previewrepro"
)

func requirePromotableCanary(d api.DeploymentResponse) error {
	if d.CanaryTotalSteps > 0 && d.RolloutState == "aborted" && d.RolloutCompletedAt == nil {
		return invalid("canary_aborted", "This canary aborted before completing. Inspect its rollout and stage a corrected release.")
	}
	return nil
}

func (m *management) requireStagedPromotionChecks(ctx context.Context, d api.DeploymentResponse, required bool) error {
	timeline, ok := m.exactReleaseTimeline(ctx, d)
	unavailable := invalid("staged_github_check_required", "Refresh the release after Gregale can verify the required GitHub Actions jobs.")
	if !ok || timeline.Evidence.Staging == nil {
		if required {
			return unavailable
		}
		return nil
	}
	if policy := timeline.Evidence.Staging.CheckPolicy; policy != nil {
		if policy.Status == api.DeploymentCheckPolicyChanged {
			return invalid(api.CodeDeploymentCheckPolicyChanged, "Stage the release again under the current deployment check policy.")
		}
		if check := policy.Blocker(); check != nil && check.CommitSHA == d.CommitSHA && check.DeploymentID == d.ID {
			return invalid("staged_github_check_required", check.Job+" "+check.Status+". "+check.Detail()+" "+check.RunURL)
		}
		if policy.Status != api.GitHubReleaseCheckPassed || policy.Revision <= 0 || policy.CurrentRevision != policy.Revision ||
			len(policy.Checks) == 0 || len(policy.Checks) > api.MaxDeploymentPolicyChecks {
			return unavailable
		}
		for _, check := range policy.Checks {
			if check.Status != api.GitHubReleaseCheckPassed || check.CommitSHA != d.CommitSHA || check.DeploymentID != d.ID {
				return unavailable
			}
		}
		return nil
	}
	if !required {
		return nil
	}
	check := timeline.Evidence.Staging.GitHubCheck
	if check == nil || check.CommitSHA != d.CommitSHA || check.DeploymentID != "" && check.DeploymentID != d.ID {
		return unavailable
	}
	if check.Status != api.GitHubReleaseCheckPassed {
		return invalid("staged_github_check_required", check.Detail()+" "+check.RunURL)
	}
	return nil
}

// A deploy staged at 0% could be promoted only with the plan that staged it.
// That plan is gone after the agent's client restarts its stdio server, and
// never existed for a deploy staged by the CLI or another session, so the
// staged revision could not be promoted through MCP at all
// (ADR-20261121140000). gregale_plan_promotion reviews promoting an existing
// staged deployment; gregale_promote_deployment applies that plan with the
// same guards as a deploy plan: unchanged configuration, the original serving
// release still owning traffic, protected environments refused, and the
// production approval gate.

type planPromotionArgs struct {
	PreviewComparisonURL     string `json:"preview_comparison_url,omitempty" jsonschema:"Passing route comparison for the staged merge"`
	PreviewRoutePath         string `json:"preview_route_path,omitempty" jsonschema:"Original GET path of the comparison"`
	Rollout                  string `json:"rollout,omitempty" jsonschema:"balanced starts at 1% with comparison_id"`
	ComparisonID             string `json:"comparison_id,omitempty" jsonschema:"Selects the exact merged production repair"`
	RepairPromotionAttemptID string `json:"repair_promotion_attempt_id,omitempty" jsonschema:"Failed attempt with a registered repair draft"`
	RepairTrackingURL        string `json:"repair_tracking_url,omitempty" jsonschema:"Repair link from release submit-fix"`
	PullRequestURL           string `json:"pull_request_url,omitempty" jsonschema:"Staged merge PR URL in place of deployment_id"`
	VerifyProduction         bool   `json:"verify_production,omitempty" jsonschema:"Check the production URL after promotion"`
	App                      string `json:"app" jsonschema:"App slug"`
	DeploymentID             string `json:"deployment_id,omitempty" jsonschema:"Latest live release staged at 0%"`
	Project                  string `json:"project,omitempty" jsonschema:"Required for named environments"`
	Environment              string `json:"environment,omitempty" jsonschema:"Omit for default"`
	Reason                   string `json:"reason" jsonschema:"Reason, up to 280 characters"`
}

func registerPromotionPlans(s *mcp.Server, m *management) {
	register(s, m, "gregale_plan_promotion", "Review promoting an exact staged, merged or repaired release. Pins its predecessor and config. Apply with gregale_promote_deployment.", m.planPromotion)
}

func (m *management) planPromotion(ctx context.Context, a planPromotionArgs) (any, error) {
	if err := validateReason(a.App, a.Reason); err != nil {
		return nil, err
	}
	if a.Rollout != "" && (a.Rollout != api.ReleaseAutomationBalanced || a.ComparisonID == "" && a.PreviewComparisonURL == "") {
		return nil, invalid("invalid_argument", "rollout balanced requires comparison_id or preview_comparison_url")
	}
	var stagedRoute *api.StagedPreviewPromotion
	var stagedCandidateID string
	if a.PreviewComparisonURL != "" {
		if a.PullRequestURL != "" || a.DeploymentID != "" || a.Project != "" || a.Environment != "" ||
			a.ComparisonID != "" || a.RepairTrackingURL != "" || a.RepairPromotionAttemptID != "" {
			return nil, invalid("invalid_argument", "a saved preview comparison selects one default production candidate")
		}
		_, lookup, err := api.ParsePreviewRouteComparisonURL(a.PreviewComparisonURL)
		if err != nil || lookup.Before.App != a.App {
			return nil, invalid("invalid_argument", "use a preview route comparison for the selected production app")
		}
		app, workload, err := m.previewDiagnosticApps(ctx, lookup.Before.App, lookup.Before.WorkloadApp)
		if err != nil {
			return nil, err
		}
		allowed := []string{app}
		if workload != app {
			allowed = append(allowed, workload)
		}
		comparison, err := m.client.GetPreviewRouteComparison(ctx, a.PreviewComparisonURL, allowed)
		if err != nil {
			return nil, err
		}
		selection, err := comparison.StagedPromotion(a.PreviewRoutePath)
		if err != nil {
			return nil, err
		}
		selection.Rollout = a.Rollout
		stagedRoute, stagedCandidateID = &selection, comparison.Production.DeploymentID
		a.PullRequestURL = comparison.Production.PullRequestURL
	} else if a.PreviewRoutePath != "" {
		return nil, invalid("invalid_argument", "preview_route_path requires a saved preview comparison")
	}
	var handoff *api.PreviewProductionHandoff
	var repairSelection *api.ProductionRepairVerificationTarget
	var repairPath string
	if a.ComparisonID != "" {
		if !api.ValidProductionReplayComparisonID(a.ComparisonID) || a.RepairTrackingURL != "" || a.RepairPromotionAttemptID != "" || a.PullRequestURL != "" ||
			a.DeploymentID != "" || a.Project != "" || a.Environment != "" {
			return nil, invalid("invalid_argument", "comparison_id selects one repair in default production")
		}
		app, err := m.requestApp(ctx, a.App)
		if err != nil {
			return nil, err
		}
		fix, selection, err := previewrepro.ReadComparisonFix(ctx, m.client, app, a.ComparisonID)
		if err != nil {
			return nil, err
		}
		if fix.Status != "awaiting_promotion" {
			return nil, invalid("repair_candidate_unavailable", "the merged comparison repair needs an exact staged candidate awaiting promotion")
		}
		selection.Rollout = a.Rollout
		handoff, repairSelection, repairPath = &fix.Handoff, &selection, fix.Path
		a.PullRequestURL, a.DeploymentID, a.VerifyProduction = fix.PullRequestURL, fix.DeploymentID, true
	} else if a.RepairTrackingURL != "" || a.RepairPromotionAttemptID != "" {
		if a.PullRequestURL != "" || a.DeploymentID != "" || a.Project != "" || a.Environment != "" ||
			a.RepairTrackingURL != "" && a.RepairPromotionAttemptID != "" {
			return nil, invalid("invalid_argument", "select one exact repair in default production")
		}
		target := previewrepro.ProductionFixTarget{App: a.App, PromotionAttemptID: a.RepairPromotionAttemptID}
		if a.RepairTrackingURL != "" {
			var err error
			target, err = previewrepro.ParseProductionFixLink(a.RepairTrackingURL, m.client.BaseURL())
			if err != nil || target.App != a.App {
				return nil, invalid("invalid_argument", "the tracking link must identify this app's production repair")
			}
		} else if !api.ValidDeploymentAttemptID(a.RepairPromotionAttemptID) {
			return nil, invalid("invalid_argument", "the original failed promotion attempt ID is invalid")
		}
		var app api.AppResponse
		var err error
		if a.RepairPromotionAttemptID != "" {
			app, err = m.consentedApp(ctx, a.App, true)
		} else {
			app, err = m.requestApp(ctx, a.App)
		}
		if err != nil {
			return nil, err
		}
		var repair previewrepro.ProductionRepair
		if target.IncidentID != "" {
			var registered previewrepro.ProductionFixTarget
			repair, registered, err = previewrepro.ResolveIncidentFix(ctx, m.client, app, target.IncidentID)
			if err == nil && registered != target {
				return nil, invalid("repair_preview_mismatch", "the link must match the registered incident repair")
			}
		} else {
			failure, err := m.client.GetPromotionRepairFailure(ctx, a.App, app.ID, target.PromotionAttemptID)
			if err != nil {
				return nil, err
			}
			repair, err = previewrepro.ForProductionFailure(ctx, m.client, app, target.PromotionAttemptID, failure)
			if err == nil {
				target, err = previewrepro.ResolvePromotionFix(ctx, m.client, repair, target)
			}
			if err == nil && target.PRNumber == 0 {
				return nil, invalid("repair_preview_mismatch", "register the reviewed repair draft before planning its promotion")
			}
		}
		if err != nil {
			return nil, err
		}
		fix, err := previewrepro.ReadProductionFixRelease(ctx, m.client, repair, target)
		if err != nil {
			return nil, err
		}
		if !fix.CanReview() {
			return nil, invalid("repair_candidate_unavailable", "the merged repair must have an exact staged candidate awaiting promotion")
		}
		check := fix.VerificationTarget(target)
		if target.RegisteredPromotion {
			if err := previewrepro.CheckProductionFixStage(ctx, m.client, app, fix.DeploymentID, repair.Path, fix.Staging); err != nil {
				return nil, err
			}
		}
		handoff, repairSelection, repairPath = &fix.Handoff, &check, repair.Path
		a.PullRequestURL, a.DeploymentID, a.VerifyProduction = fix.PullRequestURL, fix.DeploymentID, true
	} else if a.PullRequestURL != "" {
		if a.DeploymentID != "" || a.Project != "" || a.Environment != "" {
			return nil, invalid("invalid_argument", "pull_request_url selects default production and is used in place of deployment_id")
		}
		repo, number, err := parsePullRequestURL(a.PullRequestURL)
		if err != nil {
			return nil, err
		}
		app, err := m.consentedApp(ctx, a.App, false)
		if err != nil {
			return nil, err
		}
		result, err := m.client.GetPullRequestProduction(ctx, a.App, a.PullRequestURL)
		if err != nil {
			return nil, err
		}
		if result.AppID != app.ID {
			return nil, invalid("app_access_denied", "production review belongs to a different app")
		}
		if stagedRoute != nil && (result.Candidate == nil || result.Candidate.DeploymentID != stagedCandidateID) {
			return nil, api.ErrStalePullRequestPromotion()
		}
		handoff = &result
		a.PullRequestURL = fmt.Sprintf("https://github.com/%s/pull/%d", repo, number)
		a.DeploymentID, a.VerifyProduction = result.Candidate.DeploymentID, true
	}
	if err := validateSegment(a.DeploymentID, "deployment_id"); err != nil {
		return nil, err
	}
	p, err := m.captureScopedPlan(ctx, a.App, a.Project, a.Environment, a.Reason, "deploy")
	if err != nil {
		return nil, err
	}
	if handoff != nil {
		if _, err := handoff.CheckPullRequestPromotion(*p.review); err != nil {
			return nil, err
		}
	}
	d, err := m.client.GetDeployment(ctx, a.DeploymentID)
	if err != nil {
		return nil, err
	}
	if d.AppID != p.AppID || normalizedScope(d.Scope) != p.Scope || d.Status != "live" || d.TrafficPercent != 0 || d.ID == p.ExpectedCurrentID {
		return nil, invalid("not_staged", "the deployment must be live at 0% traffic in this app and scope; wait for it with gregale_wait_deployment")
	}
	if err := requirePromotableCanary(d); err != nil {
		return nil, err
	}
	if p.review == nil || p.review.LatestDeploymentID != d.ID {
		return nil, invalid("not_latest", "only the app's latest revision can be promoted; a newer deployment exists, so plan its promotion instead")
	}
	if p.ExpectedCurrentID == "" {
		return nil, invalid("not_staged", "nothing serves this app yet; a first deployment serves on its own")
	}
	if staged := apihostingreceipt.StagedDeploymentResponse(d); staged != nil {
		if staged.Status != "verified" {
			return nil, invalid("staged_response_not_verified", "the candidate has no passing application response")
		}
		if staged.BrowserCheckRequired && !staged.BrowserCheck.PassedFor(d.CommitSHA, d.ID) {
			return nil, invalid("staged_browser_check_required", staged.BrowserCheckDetail())
		}
		if err := m.requireStagedPromotionChecks(ctx, d, staged.GitHubCheckRequired); err != nil {
			return nil, err
		}
		if staged.PredecessorDeploymentID != p.ExpectedCurrentID {
			return nil, invalid("staged_predecessor_changed", "production changed after staging; create a new candidate for the current serving release")
		}
		p.StagedResponse = staged
	}
	review := *p.review
	d.StagedReview = &review
	p.result = &d
	if a.VerifyProduction && p.Scope != api.DefaultEnvScope {
		return nil, invalid("invalid_argument", "production URL verification requires the default production scope")
	}
	if a.VerifyProduction {
		app, _, err := m.appEnvironment(ctx, a.App, "", "", false)
		if err != nil {
			return nil, err
		}
		if app.ID != p.AppID || !app.SupportsProductionServingVerification() {
			return nil, invalid("invalid_argument", "verification requires this app's public HTTP production release")
		}
	}
	p.PullRequestURL = a.PullRequestURL
	p.VerifyProduction = a.VerifyProduction
	p.StagedPreviewRoute = stagedRoute
	p.RepairVerification, p.RepairPath = repairSelection, repairPath
	p.AsyncRepairVerification = repairSelection != nil && repairSelection.QueuesVerification()

	p.TargetDeploymentID = d.ID
	p.TrafficEffect = fmt.Sprintf("Send 100%% traffic to staged deployment %s, replacing %s, only if %s still owns traffic and the configuration is unchanged.", d.ID, p.ExpectedCurrentID, p.ExpectedCurrentID)
	if (repairSelection != nil && repairSelection.Rollout == api.ReleaseAutomationBalanced) ||
		(stagedRoute != nil && stagedRoute.Rollout == api.ReleaseAutomationBalanced) {
		p.TrafficEffect = "Start at 1% with the reviewed predecessor. The comparison GET gates advancement and a confirmed regression restores the predecessor."
	}
	return m.savePlan(p)
}
