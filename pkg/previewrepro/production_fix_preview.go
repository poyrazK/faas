package previewrepro

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

// ProductionFixPreview describes the exact private preview for a reviewed fix.
type ProductionFixPreview struct {
	App                string                           `json:"app"`
	PromotionAttemptID string                           `json:"promotion_attempt_id,omitempty"`
	PullRequestURL     string                           `json:"pull_request_url"`
	Preview            string                           `json:"preview"`
	FixCommit          string                           `json:"fix_commit"`
	Path               string                           `json:"path"`
	Status             string                           `json:"status"`
	DeploymentID       string                           `json:"deployment_id,omitempty"`
	ReviewURL          string                           `json:"review_url,omitempty"`
	Verification       *api.PreviewVerificationResponse `json:"verification,omitempty"`
	Production         *ProductionFixRelease            `json:"production,omitempty"`
}

func (p ProductionFixPreview) VerifyCommand() string {
	if p.Status != "awaiting_verification" && p.Status != "failed" {
		return ""
	}
	return "gregale preview verify " + p.Preview + " --head " + p.FixCommit +
		" --deployment " + p.DeploymentID + " --path " + safetext.ShellSingleQuote(p.Path)
}

func productionFixPreview(repair ProductionRepair, t ProductionFixTarget) (ProductionFixPreview, error) {
	slug, err := api.PRPreviewSlug(repair.App, t.PRNumber)
	if err != nil || t.App != repair.App || t.PromotionAttemptID != repair.PromotionAttemptID ||
		!strings.EqualFold(t.IncidentID, repair.IncidentID) || t.CommitSHA == repair.CommitSHA ||
		!api.ValidSourceConfigurationCommit(t.CommitSHA) || !api.ValidPreviewReviewPath(repair.Path) ||
		!api.ValidAgentRepository(repair.Repository) {
		return ProductionFixPreview{}, api.ErrValidation("the draft must identify an exact fix commit and verifiable GET")
	}
	return ProductionFixPreview{App: repair.App, PromotionAttemptID: repair.PromotionAttemptID, Preview: slug,
		PullRequestURL: fmt.Sprintf("https://github.com/%s/pull/%d", repair.Repository, t.PRNumber),
		FixCommit:      t.CommitSHA, Path: repair.Path, Status: "pending_preview"}, nil
}

// readProductionFixPreview applies release-specific receipt checks to a preview
// whose access the caller has already established.
func readProductionFixPreview(ctx context.Context, client *api.Client, repair ProductionRepair, t ProductionFixTarget, preview api.AppResponse) (ProductionFixPreview, error) {
	out, err := productionFixPreview(repair, t)
	if err != nil {
		return out, err
	}
	if preview.Slug != out.Preview || preview.PreviewOfSlug != repair.App || preview.PreviewPRNumber != t.PRNumber {
		return out, api.ErrValidation("the preview belongs to a different repair")
	}
	env, err := client.GetRecordedPreviewEnvironmentForPath(ctx, preview, repair.Path)
	if err != nil || env == nil {
		return out, err
	}
	if env.PRNumber != t.PRNumber || !strings.EqualFold(env.RepoFullName, repair.Repository) ||
		env.TotalWorkloads != 1 || len(env.Members) != 1 {
		return out, api.ErrValidation("the repair preview must have one workload in the recorded repository")
	}
	if env.CommitSHA != t.CommitSHA {
		out.Status = "commit_changed"
		return out, nil
	}
	member := env.RootMember(preview.ID)
	if !env.Ready || member == nil || !api.ValidDeploymentResponseCheckID(member.DeploymentID) {
		return out, nil
	}
	deployment, err := client.GetDeployment(ctx, member.DeploymentID)
	if err != nil {
		return out, err
	}
	if deployment.ID != member.DeploymentID || deployment.AppID != preview.ID || deployment.CommitSHA != t.CommitSHA ||
		deployment.Scope != "" && deployment.Scope != api.DefaultEnvScope {
		return out, api.ErrValidation("the deployment does not match the exact repair preview")
	}
	out.DeploymentID = deployment.ID
	out.ReviewURL = api.PreviewDeploymentReviewURL(DashboardHost(client.BaseURL()), out.Preview, deployment.ID)
	out.Status = "awaiting_verification"
	if env.Diagnosis != nil {
		if proof := env.Diagnosis.Verification; proof != nil && proof.Matches(out.Preview, t.CommitSHA, deployment.ID) && proof.CheckedPath == repair.Path {
			out.Status = "failed"
			if proof.Verified && proof.HTTPStatus >= 200 && proof.HTTPStatus < 300 {
				out.Status = "verified"
			}
			clean := *proof
			clean.Diagnostics = nil
			out.Verification = &clean
		}
	}
	return out, nil
}

// ReadRegisteredPromotionFix follows the draft saved by submit-fix. An absent
// registration is a normal result for an older failure or a draft still in review.
func ReadRegisteredPromotionFix(ctx context.Context, client *api.Client, repair ProductionRepair) (*ProductionFixPreview, error) {
	t, err := ResolvePromotionFix(ctx, client, repair, ProductionFixTarget{})
	if err != nil || !t.RegisteredPromotion {
		return nil, err
	}
	out, err := productionFixPreview(repair, t)
	if err != nil {
		return nil, err
	}
	// Check the retained merge before reading the preview, which may already
	// have been torn down by GitHub's close event.
	release, err := ReadProductionFixRelease(ctx, client, repair, t)
	if err != nil {
		out.Status = "unavailable"
		return &out, nil //nolint:nilerr // Retain the registered fix identity when its evidence is unavailable.
	}
	if release.MergeCommitSHA != "" {
		out.Status = "merged"
		out.Production = &release
		return &out, nil
	}
	switch release.Status {
	case "commit_changed":
		out.Status = "commit_changed"
		return &out, nil
	case "merge_unavailable", "different_target", "target_unavailable", "merge_unconfirmed":
		out.Status = "unavailable"
		return &out, nil
	}
	resource, err := client.GetPreview(ctx, out.Preview)
	if notFound(err) {
		return &out, nil
	}
	if err != nil || (resource.Parent != nil && resource.Parent.ID != repair.AppID) ||
		resource.App.Slug != out.Preview || resource.App.PreviewOfSlug != repair.App {
		out.Status = "unavailable"
		return &out, nil //nolint:nilerr // Retain the registered fix identity when its evidence is unavailable.
	}
	observed, err := readProductionFixPreview(ctx, client, repair, t, resource.App)
	if err != nil {
		out.Status = "unavailable"
		return &out, nil //nolint:nilerr // Retain the registered fix identity when its evidence is unavailable.
	}
	return &observed, nil
}

func notFound(err error) bool {
	var problem *api.APIError
	return errors.As(err, &problem) && problem.Problem.Status == http.StatusNotFound
}
