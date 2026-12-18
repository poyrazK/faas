package mcpmanagement

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

const listFirstGitPreviewsTool = "gregale_list_first_git_previews"
const planFirstGitPreviewTool = "gregale_plan_first_git_preview"
const continueFirstGitPreviewTool = "gregale_continue_first_git_preview"
const firstGitProductionTrackingTool = "gregale_track_first_git_production"

type firstGitProductionTrackingArgs struct {
	OperationID  string `json:"operation_id" jsonschema:"Verified activation operation ID"`
	Apply        bool   `json:"apply,omitempty" jsonschema:"Enable approved production pushes"`
	ReviewToken  string `json:"review_token,omitempty" jsonschema:"Tracking review token required with apply"`
	CommitSHA    string `json:"commit_sha,omitempty" jsonschema:"Full SHA of a tracked push"`
	DeploymentID string `json:"deployment_id,omitempty" jsonschema:"Pin a deployment from this push"`
}

type continueFirstGitPreviewArgs struct {
	FreshProbe               bool   `json:"fresh_probe,omitempty" jsonschema:"Force a new private GET"`
	ActivateProduction       bool   `json:"activate_production,omitempty" jsonschema:"Review or resume public activation"`
	ActivationReview         string `json:"activation_review,omitempty" jsonschema:"Approved activation.review_token for apply"`
	StageProduction          bool   `json:"stage_production,omitempty" jsonschema:"Review or resume zero-traffic staging"`
	OperationID              string `json:"operation_id" jsonschema:"Original review ID"`
	EnableRepositoryPreviews bool   `json:"enable_repository_previews,omitempty" jsonschema:"Enable private same-repo PR previews on the reviewed branch"`
	EnablePreviews           bool   `json:"enable_previews,omitempty" jsonschema:"Enable this PR after verification"`
	Apply                    bool   `json:"apply,omitempty" jsonschema:"Apply after explicit owner approval"`
}

func registerFirstGitPreview(s *mcp.Server, m *management) {
	if !m.opts.AllowWrites || m.opts.AllowedApps != nil || m.opts.Org != "" {
		return
	}
	register(s, m, listFirstGitPreviewsTool, "Recover by source, commit and deployment. Ask if ambiguous. Continue the original operation_id without apply.", m.listFirstGitPreviews)
	register(s, m, planFirstGitPreviewTool, "Review a private GitHub preview, pinned commit, configuration and quota.", m.planFirstGitPreview)
	registerTool(s, m, continueFirstGitPreviewTool, "Reuse operation_id with next_actions (GET may wake app). Report quota or owner-only secret_entry. Get separate approval per write. Show deployment, commit, hostname and 100% traffic before activation. Verify before tracking.", false, m.continueFirstGitPreview)
	registerTool(s, m, firstGitProductionTrackingTool, "Review repo, branch, tip and activation. Enabling push deploys requires GitHub management and owner approval. Follow pushes by SHA.", false, m.firstGitProductionTracking)
}

type listFirstGitPreviewsArgs struct {
	Source string `json:"source,omitempty" jsonschema:"GitHub repository or PR URL"`
}

func (m *management) listFirstGitPreviews(ctx context.Context, args listFirstGitPreviewsArgs) (any, error) {
	if err := m.defaultAccess(true); err != nil {
		return nil, err
	}
	var source api.FirstGitPreviewPlanRequest
	if args.Source != "" {
		var err error
		source, err = api.FirstGitPreviewSource(args.Source)
		if err != nil {
			return nil, invalid("invalid_argument", err.Error())
		}
	}
	list, err := m.client.ListFirstGitPreviews(ctx)
	if err != nil {
		return nil, err
	}
	return list.ForSource(source), nil
}

func (m *management) planFirstGitPreview(ctx context.Context, args api.FirstGitPreviewPlanRequest) (any, error) {
	if err := m.defaultAccess(true); err != nil {
		return nil, err
	}
	return m.client.PlanFirstGitPreview(ctx, args)
}

func (m *management) continueFirstGitPreview(ctx context.Context, args continueFirstGitPreviewArgs) (any, error) {
	if err := m.defaultAccess(true); err != nil {
		return nil, err
	}
	if args.FreshProbe && (args.Apply || args.StageProduction || args.ActivateProduction || args.EnablePreviews || args.EnableRepositoryPreviews) {
		return nil, invalid("invalid_argument", "fresh_probe is for private verification only")
	}
	if (args.Apply || args.StageProduction || args.ActivateProduction) && (args.EnablePreviews || args.EnableRepositoryPreviews) || args.EnablePreviews && args.EnableRepositoryPreviews {
		return nil, invalid("invalid_argument", "select one of apply, enable_previews, or enable_repository_previews")
	}
	if args.StageProduction && args.ActivateProduction || (args.ActivationReview != "") != (args.ActivateProduction && args.Apply) {
		return nil, invalid("invalid_argument", "Select staging or activation. Applying activation requires the reviewed activation_review.")
	}
	if args.ActivateProduction {
		if args.Apply {
			return m.client.ActivateFirstGitProduction(ctx, args.OperationID, args.ActivationReview)
		}
		return m.client.ContinueFirstGitProductionActivation(ctx, args.OperationID)
	}
	if args.StageProduction && args.Apply {
		return m.client.StageFirstGitProduction(ctx, args.OperationID)
	}
	if args.Apply {
		return m.client.ApplyFirstGitPreview(ctx, args.OperationID)
	}
	var out api.FirstGitPreview
	var err error
	switch {
	case args.FreshProbe:
		out, err = m.client.ProbeFirstGitPreview(ctx, args.OperationID)
	case args.StageProduction:
		out, err = m.client.ContinueFirstGitProduction(ctx, args.OperationID)
	case args.EnableRepositoryPreviews:
		out, err = m.client.EnableFirstGitRepositoryPreviews(ctx, args.OperationID)
	case args.EnablePreviews:
		out, err = m.client.EnableFirstGitPreviewAutomation(ctx, args.OperationID)
	default:
		out, err = m.client.ContinueFirstGitPreview(ctx, args.OperationID)
	}
	if out.Verification != nil {
		body := m.clean(out.Verification.Body)
		if len(body) > api.DeploymentResponseCheckMaxBodyBytes {
			body = safetext.Truncate(body, api.DeploymentResponseCheckMaxBodyBytes)
			out.Verification.BodyTruncated = true
		}
		out.Verification.Body = body
	}
	return out, err
}

func (m *management) firstGitProductionTracking(ctx context.Context, args firstGitProductionTrackingArgs) (any, error) {
	if err := m.defaultAccess(true); err != nil {
		return nil, err
	}
	if args.Apply != (args.ReviewToken != "") || args.Apply && args.CommitSHA != "" || args.DeploymentID != "" && args.CommitSHA == "" {
		return nil, invalid("invalid_argument", "Choose approval with a review_token or provide a commit SHA to follow a push.")
	}
	return m.client.FirstGitProductionTracking(ctx, api.FirstGitTrackingRequest{
		OperationID: args.OperationID, ReviewToken: args.ReviewToken, CommitSHA: args.CommitSHA, DeploymentID: args.DeploymentID,
	})
}
