package mcpmanagement

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
)

type incidentRepairTracking struct {
	TrackingURL      string                             `json:"tracking_url"`
	PullRequestURL   string                             `json:"pull_request_url"`
	Preview          string                             `json:"preview"`
	FixCommit        string                             `json:"fix_commit"`
	Status           string                             `json:"status"`
	DeploymentID     string                             `json:"deployment_id,omitempty"`
	ReviewURL        string                             `json:"review_url,omitempty"`
	Verification     *api.PreviewVerificationResponse   `json:"verification,omitempty"`
	Verify           *savedPlanReference                `json:"verify,omitempty"`
	Production       *previewrepro.ProductionFixRelease `json:"production,omitempty"`
	PlanPromotion    *savedPlanReference                `json:"plan_promotion,omitempty"`
	VerifyProduction *savedPlanReference                `json:"verify_production,omitempty"`
	previewAppID     string
}

func (m *management) trackProductionRepair(ctx context.Context, repair previewrepro.ProductionRepair, t previewrepro.ProductionFixTarget) (*incidentRepairTracking, error) {
	slug, err := api.PRPreviewSlug(repair.App, t.PRNumber)
	if err != nil || t.App != repair.App || t.PromotionAttemptID != repair.PromotionAttemptID ||
		!strings.EqualFold(t.IncidentID, repair.IncidentID) || t.CommitSHA == repair.CommitSHA || !api.ValidPreviewReviewPath(repair.Path) {
		return nil, invalid("invalid_argument", "the repair link must identify a fix commit and a verifiable GET")
	}
	parent, err := m.consentedApp(ctx, repair.App, false)
	if err != nil {
		return nil, err
	}
	if parent.ID != repair.AppID {
		return nil, invalid("request_access_denied", "the repair belongs to a different app")
	}
	if t.PromotionAttemptID != "" {
		t, err = previewrepro.ResolvePromotionFix(ctx, m.client, repair, t)
		if err != nil {
			return nil, err
		}
	}
	out := &incidentRepairTracking{
		TrackingURL: t.TrackingURL(m.client.BaseURL()), PullRequestURL: fmt.Sprintf("https://github.com/%s/pull/%d", repair.Repository, t.PRNumber),
		Preview: slug, FixCommit: t.CommitSHA, Status: "pending_preview",
	}
	production, err := previewrepro.ReadProductionFixRelease(ctx, m.client, repair, t)
	if err != nil {
		return nil, err
	}
	out.Production = &production
	if production.MergeCommitSHA != "" {
		out.Status = "production_" + production.Status
		if m.opts.AllowWrites {
			if production.CanReview() && m.toolListed("gregale_plan_promotion") {
				out.PlanPromotion = &savedPlanReference{Tool: "gregale_plan_promotion", Arguments: planPromotionArgs{
					App: repair.App, RepairTrackingURL: out.TrackingURL, Reason: "Promote the reviewed production repair",
				}}
			}
			if production.Status == "awaiting_verification" && m.toolListed(productionPromotionVerifyTool) {
				selection := production.VerificationTarget(t)
				out.VerifyProduction = &savedPlanReference{Tool: productionPromotionVerifyTool, Arguments: productionPromotionVerifyArgs{
					App: repair.App, AttemptID: production.PromotionAttemptID, Repair: &selection,
				}}
			}
		}
		return out, nil
	}
	preview, err := m.loadPreviewOf(ctx, repair.App, repair.AppID, slug)
	var problem *api.APIError
	if errors.As(err, &problem) && problem.Problem.Status == http.StatusNotFound {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	out.previewAppID = preview.App.ID
	env, err := m.client.GetRecordedPreviewEnvironmentForPath(ctx, preview.App, repair.Path)
	if err != nil || env == nil {
		return out, err
	}
	if env.PRNumber != t.PRNumber || !strings.EqualFold(env.RepoFullName, repair.Repository) ||
		env.TotalWorkloads != 1 || len(env.Members) != 1 {
		return nil, invalid("repair_preview_mismatch", "the preview must belong to the repair repository and have one workload")
	}
	if env.CommitSHA != t.CommitSHA {
		out.Status = "commit_changed"
		return out, nil
	}
	member := env.RootMember(preview.App.ID)
	if !env.Ready || member == nil || !api.ValidDeploymentResponseCheckID(member.DeploymentID) {
		return out, nil
	}
	deployment, err := m.client.GetDeployment(ctx, member.DeploymentID)
	if err != nil {
		return nil, err
	}
	if deployment.ID != member.DeploymentID || deployment.AppID != preview.App.ID || deployment.CommitSHA != t.CommitSHA ||
		deployment.Scope != "" && deployment.Scope != api.DefaultEnvScope {
		return nil, invalid("repair_preview_mismatch", "the deployment does not match the exact repair preview")
	}
	out.DeploymentID = deployment.ID
	out.ReviewURL = api.PreviewDeploymentReviewURL(previewrepro.AuthenticatedDashboardHost(m.client.BaseURL()), slug, deployment.ID)
	out.Status = "awaiting_verification"
	if env.Diagnosis != nil {
		if proof := env.Diagnosis.Verification; proof != nil && proof.Matches(slug, t.CommitSHA, deployment.ID) && proof.CheckedPath == repair.Path {
			out.Status = "failed"
			if proof.Verified && proof.HTTPStatus >= 200 && proof.HTTPStatus < 300 {
				out.Status = "verified"
			}
			clean := *proof
			clean.Diagnostics = nil
			out.Verification = &clean
		}
	}
	if m.opts.AllowWrites && m.toolListed("gregale_verify_preview") {
		args := previewVerificationArgs{App: repair.App, Preview: slug, Head: t.CommitSHA, Path: repair.Path, DeploymentID: deployment.ID}
		if err := m.authorizeToolArgs(ctx, args, true); err == nil {
			out.Verify = &savedPlanReference{Tool: "gregale_verify_preview", Arguments: args}
		}
	}
	return out, nil
}
