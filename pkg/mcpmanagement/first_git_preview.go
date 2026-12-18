package mcpmanagement

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

const planFirstGitPreviewTool = "gregale_plan_first_git_preview"
const continueFirstGitPreviewTool = "gregale_continue_first_git_preview"
const firstGitProductionTrackingTool = "gregale_track_first_git_production"

type firstGitProductionTrackingArgs struct {
	OperationID  string `json:"operation_id"`
	Apply        bool   `json:"apply,omitempty"`
	ReviewToken  string `json:"review_token,omitempty"`
	CommitSHA    string `json:"commit_sha,omitempty"`
	DeploymentID string `json:"deployment_id,omitempty"`
}

type continueFirstGitPreviewArgs struct {
	ActivateProduction       bool   `json:"activate_production,omitempty"`
	ActivationReview         string `json:"activation_review,omitempty"`
	StageProduction          bool   `json:"stage_production,omitempty"`
	OperationID              string `json:"operation_id"`
	EnableRepositoryPreviews bool   `json:"enable_repository_previews,omitempty"`
	EnablePreviews           bool   `json:"enable_previews,omitempty"`
	Apply                    bool   `json:"apply,omitempty"`
}

func registerFirstGitPreview(s *mcp.Server, m *management) {
	if !m.opts.AllowWrites || m.opts.AllowedApps != nil || m.opts.Org != "" {
		return
	}
	register(s, m, planFirstGitPreviewTool, "Pin a private preview's commit, config and quota. Give one connected GitHub PR URL or a repository URL for its default branch.", m.planFirstGitPreview)
	registerTool(s, m, continueFirstGitPreviewTool, "Resume by operation_id. Without flags, verify privately. Retry apply with the same ID. Report quota blockers. Share secret_entry only with the owner. Get separate owner approval for apply, PR previews, repository previews, 0% staging and activation. Show deployment, commit, host and 100% traffic before activation. Set activation_review to activation.review_token with apply. Verify the response before tracking. GET may wake the app.", false, m.continueFirstGitPreview)
	registerTool(s, m, firstGitProductionTrackingTool, "Review the verified activation, repo, branch and tip. Enabling push deploys needs GitHub management permission and owner approval. Apply with review_token or track by full SHA.", false, m.firstGitProductionTracking)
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
