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
	OperationID  string `json:"operation_id" jsonschema:"Verified activation operation ID"`
	Apply        bool   `json:"apply,omitempty" jsonschema:"Enable future production pushes after owner approval"`
	ReviewToken  string `json:"review_token,omitempty" jsonschema:"Tracking review token required with apply"`
	CommitSHA    string `json:"commit_sha,omitempty" jsonschema:"Full SHA of a tracked push"`
	DeploymentID string `json:"deployment_id,omitempty" jsonschema:"Pin a deployment from this push"`
}

type continueFirstGitPreviewArgs struct {
	ActivateProduction       bool   `json:"activate_production,omitempty" jsonschema:"Review or resume the verified public activation"`
	ActivationReview         string `json:"activation_review,omitempty" jsonschema:"Use activation.review_token with activate_production and apply after owner approval"`
	StageProduction          bool   `json:"stage_production,omitempty" jsonschema:"Review or resume a zero-traffic production build"`
	OperationID              string `json:"operation_id" jsonschema:"Operation ID returned by the first preview plan"`
	EnableRepositoryPreviews bool   `json:"enable_repository_previews,omitempty" jsonschema:"After separate owner approval, enable private previews for eligible same-repository PRs into the reviewed branch"`
	EnablePreviews           bool   `json:"enable_previews,omitempty" jsonschema:"Enable this PR's private previews after owner approval and verification"`
	Apply                    bool   `json:"apply,omitempty" jsonschema:"Apply the reviewed plan after explicit owner approval"`
}

func registerFirstGitPreview(s *mcp.Server, m *management) {
	if !m.opts.AllowWrites || m.opts.AllowedApps != nil || m.opts.Org != "" {
		return
	}
	register(s, m, planFirstGitPreviewTool, "Review a private GitHub preview by repository or PR URL. The review pins the commit, configuration and workspace quota.", m.planFirstGitPreview)
	registerTool(s, m, continueFirstGitPreviewTool, "Resume by operation_id. Retry interrupted submissions with the same ID and apply enabled. Report quota blockers and share owner-only secret_entry links. With no action flags, verify the private release. Review and obtain separate owner approval for automatic PR previews, repository-wide previews, zero-traffic staging, and public activation. Before activating, show the exact deployment, commit, hostname and 100% traffic. Apply with activation.review_token. Resume activation to verify the response before offering production tracking. Verification GETs may wake the app.", false, m.continueFirstGitPreview)
	registerTool(s, m, firstGitProductionTrackingTool, "Review the repository, branch, tip and activation with the owner. GitHub management permission and explicit approval are required before enabling future production push deploys. Apply with review_token or follow a push by commit SHA.", false, m.firstGitProductionTracking)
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
