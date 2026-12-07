package mcpmanagement

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/deploymentrebuild"
)

const (
	planDeploymentRebuildTool  = "gregale_plan_deployment_rebuild"
	applyDeploymentRebuildTool = "gregale_apply_deployment_rebuild"
	getDeploymentRebuildTool   = "gregale_get_deployment_rebuild"
)

type deploymentRebuildReviewArgs struct {
	App          string `json:"app" jsonschema:"Production app slug"`
	DeploymentID string `json:"deployment_id" jsonschema:"Original GitHub deployment ID"`
	CacheMode    string `json:"cache_mode" jsonschema:"reuse or bypass build caches"`
	BuildID      string `json:"build_id,omitempty" jsonschema:"Exact failed build ID from the release status. Pair with commit_sha"`
	CommitSHA    string `json:"commit_sha,omitempty" jsonschema:"Exact commit from the failed release status. Pair with build_id"`
}

type deploymentRebuildReceiptArgs struct {
	App          string `json:"app" jsonschema:"Production app slug"`
	DeploymentID string `json:"deployment_id" jsonschema:"Original GitHub deployment ID"`
	RebuildID    string `json:"rebuild_id" jsonschema:"Saved rebuild review or receipt ID"`
}

type deploymentRebuildView struct {
	deploymentrebuild.Watch
	ReleaseAction      *savedPlanReference `json:"release_action,omitempty"`
	DiagnoseFailure    *savedPlanReference `json:"diagnose_failure,omitempty"`
	VerifyRepair       *savedPlanReference `json:"verify_repair,omitempty"`
	ReviewRepair       *savedPlanReference `json:"review_repair,omitempty"`
	PublishRepairDraft *savedPlanReference `json:"publish_repair_draft,omitempty"`
}

func registerDeploymentRebuilds(s *mcp.Server, m *management) {
	register(s, m, getDeploymentRebuildTool, "Watch a saved rebuild, its checks and rollback. Includes any linked private repair preview and exact production proof.", m.getDeploymentRebuild)
	register(s, m, openReleaseTool, "Open a release URL or watch a preview by GitHub repo and commit_sha. Returns HTTP or repair evidence. Follow build_logs_next for new build output.", m.openRelease)
	if m.toolListed(getDeploymentRebuildTool) || m.toolListed(openReleaseTool) {
		registerRebuildWatchResource(s)
	}
	if m.opts.AllowWrites {
		registerTool(s, m, publishRepairDraftTool, "After approval, open or recover the draft PR using the exact checked repair review_id.", false, m.publishRepairDraft)
		register(s, m, planDeploymentRebuildTool, "Review a zero-traffic rebuild of an exact GitHub deployment. The plan pins the commit and root, records the cache mode, and names the checks the new deployment must pass.", m.planDeploymentRebuild)
		registerTool(s, m, applyDeploymentRebuildTool, "After consent, stage one build of a reviewed GitHub commit at zero traffic. Reuse the same rebuild_id to resume an interrupted apply. Read the receipt to see the builder's cache outcome.", false, m.applyDeploymentRebuild)
	}
}

func (m *management) planDeploymentRebuild(ctx context.Context, args deploymentRebuildReviewArgs) (any, error) {
	if !api.ValidDeploymentRebuildCache(args.CacheMode) {
		return nil, invalid("invalid_argument", "cache_mode must be reuse or bypass")
	}
	pinned := args.BuildID != "" || args.CommitSHA != ""
	if pinned && (!api.ValidDeploymentResponseCheckID(args.BuildID) || !api.ValidSourceConfigurationCommit(args.CommitSHA)) {
		return nil, invalid("invalid_argument", "pair an exact failed build ID with its full commit SHA")
	}
	d, err := m.exactDefaultDeployment(ctx, args.App, args.DeploymentID, true)
	if err != nil {
		return nil, err
	}
	if pinned && (d.BuildID != args.BuildID || d.CommitSHA != args.CommitSHA || d.Status != "failed") {
		return nil, invalid("invalid_target", "the selected failed build no longer matches the deployment")
	}
	plan, err := m.client.PlanDeploymentRebuild(ctx, args.DeploymentID, args.CacheMode)
	if err == nil && pinned && (plan.OriginalDeploymentID != d.ID || plan.App != args.App ||
		plan.CommitSHA != args.CommitSHA || plan.CacheMode != args.CacheMode || plan.TrafficPercent != 0) {
		return nil, invalid("invalid_response", "the rebuild review does not match the selected failed release")
	}
	return plan, err
}

func (m *management) getDeploymentRebuild(ctx context.Context, args deploymentRebuildReceiptArgs) (any, error) {
	return m.readDeploymentRebuild(ctx, args, nil)
}

func (m *management) readDeploymentRebuild(ctx context.Context, args deploymentRebuildReceiptArgs, choice *api.ReleaseRebuildChoice) (*guardedRead, error) {
	if !api.ValidDeploymentResponseCheckID(args.RebuildID) {
		return nil, invalid("invalid_argument", "a rebuild receipt ID is required")
	}
	appID, err := m.authorizeExactDefaultDeployment(ctx, args.App, args.DeploymentID, false)
	if err != nil {
		return nil, err
	}
	watch, err := deploymentrebuild.Read(ctx, m.client, appID, args.DeploymentID, args.RebuildID, m.publicAPIBase(), nil)
	if errors.Is(err, deploymentrebuild.ErrIdentity) || err == nil && watch.App != args.App {
		return nil, invalid("invalid_response", "the observed build does not match this rebuild and app")
	}
	if err != nil {
		return nil, err
	}
	if choice != nil && (choice.AppID != appID || !deploymentrebuild.MatchesChoice(watch, *choice)) {
		return nil, invalid("invalid_response", "the saved rebuild no longer matches the release lookup")
	}
	view := deploymentRebuildView{Watch: watch}
	if sub := watch.RepairSubmission; sub != nil && (sub.Status == api.RepairSubmissionReview || sub.Status == api.RepairSubmissionPending) &&
		m.opts.AllowWrites && m.toolListedForContext(ctx, publishRepairDraftTool) {
		args := publishRepairDraftArgs{App: watch.App, PromotionAttemptID: sub.PromotionAttemptID, ReviewID: sub.ReviewID}
		if m.authorizeToolArgs(ctx, args, true) == nil {
			view.PublishRepairDraft = &savedPlanReference{Tool: publishRepairDraftTool, Arguments: args}
		}
	}
	if draft := watch.Repair; draft != nil && draft.VerifyCommand() != "" && m.opts.AllowWrites &&
		m.toolListedForContext(ctx, "gregale_verify_preview") {
		args := previewVerificationArgs{App: watch.App, Preview: draft.Preview, Head: draft.FixCommit,
			Path: draft.Path, DeploymentID: draft.DeploymentID}
		if m.authorizeToolArgs(ctx, args, true) == nil {
			view.VerifyRepair = &savedPlanReference{Tool: "gregale_verify_preview", Arguments: args}
		}
	}
	if repair := watch.Repair; repair != nil && repair.Production != nil && repair.Production.CanReview() &&
		m.opts.AllowWrites && m.defaultAccess(true) == nil && m.toolListedForContext(ctx, "gregale_plan_promotion") &&
		m.toolListedForContext(ctx, "gregale_promote_deployment") {
		args := planPromotionArgs{App: watch.App, RepairPromotionAttemptID: repair.PromotionAttemptID,
			Reason: "Promote the verified repair for the failed rebuild"}
		if m.authorizeToolArgs(ctx, args, true) == nil {
			view.ReviewRepair = &savedPlanReference{Tool: "gregale_plan_promotion", Arguments: args}
		}
	}
	if p := watch.Promotion; p != nil && p.Failure != nil && p.Failure.HasRequest &&
		m.requestReadAllowed(watch.App, appID) && m.toolListedForContext(ctx, incidentBundleTool) {
		view.DiagnoseFailure = &savedPlanReference{Tool: incidentBundleTool,
			Arguments: incidentBundleArgs{App: watch.App, PromotionAttemptID: p.AttemptID, IncludeRuntimeLogs: true}}
	}
	if p := watch.Promotion; p != nil && p.Rollback != nil && p.Rollback.OperationID != "" {
		if m.toolListedForContext(ctx, "gregale_get_rollback") {
			view.ReleaseAction = &savedPlanReference{Tool: "gregale_get_rollback",
				Arguments: rollbackArgs{App: watch.App, OperationID: p.Rollback.OperationID}}
		}
	} else if p != nil && p.NextAction != nil && m.opts.AllowWrites && m.defaultAccess(true) == nil {
		evidence := &api.ReleaseEvidence{App: watch.App, AppID: appID}
		if p.AttemptID != "" {
			evidence.Promotion = &api.ReleasePromotionEvidence{AttemptID: p.AttemptID, AcceptedAt: p.AcceptedAt,
				PredecessorDeploymentID: p.PredecessorDeploymentID, Verification: &api.PromotionServingVerifications{Production: p.Verification}}
		}
		view.ReleaseAction = m.releaseEvidenceTool(ctx, api.ReleaseTimeline{App: watch.App, DeploymentID: watch.DeploymentID, Evidence: evidence}, p.NextAction)
	}
	return &guardedRead{value: view, check: func(ctx context.Context) error {
		current, err := m.authorizeExactDefaultDeployment(ctx, args.App, args.DeploymentID, false)
		if err == nil && current != appID {
			return invalid("app_access_denied", "the app changed during the rebuild read")
		}
		return err
	}}, nil
}

func (m *management) applyDeploymentRebuild(ctx context.Context, args deploymentRebuildReceiptArgs) (any, error) {
	if !api.ValidDeploymentResponseCheckID(args.RebuildID) {
		return nil, invalid("invalid_argument", "a rebuild receipt ID is required")
	}
	if _, err := m.authorizeExactDefaultDeployment(ctx, args.App, args.DeploymentID, true); err != nil {
		return nil, err
	}
	receipt, err := deploymentrebuild.Apply(ctx, m.client, args.DeploymentID, args.RebuildID)
	if err == nil && (!promotionServingMatches(receipt.ID, args.RebuildID) || !promotionServingMatches(receipt.OriginalDeploymentID, args.DeploymentID) ||
		receipt.App != args.App || receipt.TrafficPercent != 0) {
		return nil, invalid("invalid_response", "the submission did not match the saved rebuild review")
	}
	return receipt, err
}
