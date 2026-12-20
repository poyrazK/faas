package mcpmanagement

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

const listFirstGitPreviewsTool = "gregale_list_first_git_previews"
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
	FreshProbe               bool   `json:"fresh_probe,omitempty"`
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
	register(s, m, listFirstGitPreviewsTool, "Find saved reviews by source; ask if ambiguous.", m.listFirstGitPreviews)
	register(s, m, planFirstGitPreviewTool, "Pin a private preview's commit, config and quota from one connected GitHub PR or repository URL (default branch).", m.planFirstGitPreview)
	registerTool(s, m, continueFirstGitPreviewTool, "Resume by operation_id; no flags verifies privately (may wake app); retry apply with it. Report quota; secret_entry is owner-only. Apply, previews, 0% stage and activation each need owner approval. Before activation show deployment, commit, host, 100% traffic; activation_review = activation.review_token.", false, m.continueFirstGitPreview)
	registerTool(s, m, firstGitProductionTrackingTool, "Review the verified activation, repo, branch and tip. Push deploys need GitHub management and owner approval. Apply with review_token or track by full SHA.", false, m.firstGitProductionTracking)
}

type listFirstGitPreviewsArgs struct {
	Source string `json:"source,omitempty"`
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
	if err != nil {
		return out, err
	}
	return firstGitPreviewResult{FirstGitPreview: out, Evidence: out.ResponseEvidence()}, nil
}

// firstGitPreviewResult adds the saved proof and the latest probe as separate
// lines, so an agent cannot report a failed check as verified or the reverse.
type firstGitPreviewResult struct {
	api.FirstGitPreview
	Evidence []string `json:"evidence,omitempty"`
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

// firstGitWorkloadCandidates copies the app directories a first Git plan
// refused to choose between, cleaned like every other diagnostic: they come
// from repository content.
func (m *management) firstGitWorkloadCandidates(err error) []api.FirstGitWorkloadCandidate {
	var apiErr *api.APIError
	if !errors.As(err, &apiErr) || len(apiErr.Problem.WorkloadCandidates) == 0 {
		return nil
	}
	out := make([]api.FirstGitWorkloadCandidate, 0, len(apiErr.Problem.WorkloadCandidates))
	for _, c := range apiErr.Problem.WorkloadCandidates {
		out = append(out, api.FirstGitWorkloadCandidate{
			SourceRoot:   safetext.Truncate(m.clean(c.SourceRoot), maxDiagnosticBytes),
			Framework:    safetext.Truncate(m.clean(c.Framework), maxDiagnosticBytes),
			StartCommand: safetext.Truncate(m.clean(c.StartCommand), maxDiagnosticBytes),
		})
	}
	return out
}
