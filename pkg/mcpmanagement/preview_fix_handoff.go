package mcpmanagement

import (
	"context"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/previewregression"
	"github.com/onebox-faas/faas/pkg/previewrepro"
)

type previewFixHandoff struct {
	Repository             string                            `json:"repository"`
	PRNumber               int                               `json:"pr_number"`
	Preview                string                            `json:"preview"`
	CommitSHA              string                            `json:"commit_sha"`
	DeploymentID           string                            `json:"deployment_id"`
	SourceRoot             string                            `json:"source_root"`
	ReleaseStatus          string                            `json:"release_status"`
	CurrentCommitSHA       string                            `json:"current_commit_sha,omitempty"`
	CurrentDeploymentID    string                            `json:"current_deployment_id,omitempty"`
	Reproduction           *api.PreviewReproductionPlan      `json:"reproduction,omitempty"`
	DeploymentReproduction *previewrepro.DeploymentPlan      `json:"deployment_reproduction,omitempty"`
	Evidence               previewFailureEvidence            `json:"evidence"`
	Verification           previewFixVerification            `json:"verification"`
	ReleaseDiff            *previewregression.ReleaseChanges `json:"release_diff,omitempty"`
}

type previewFixVerification struct {
	Kind           string `json:"kind"`
	Method         string `json:"method,omitempty"`
	Path           string `json:"path,omitempty"`
	ExpectedStatus string `json:"expected_status,omitempty"`
}

func (m *management) previewFixHandoff(ctx context.Context, preview api.AppResponse, d api.DeploymentResponse, evidence previewFailureEvidence) (previewFixHandoff, error) {
	repo, pinned := apihostingreceipt.PinnedPreviewRepository(d)
	root := d.SourceRoot
	if root == "" {
		root = "."
	}
	if !pinned || !api.ValidPreviewReproductionRoot(root) {
		return previewFixHandoff{}, invalid("preview_source_unavailable", "the failed preview has no exact GitHub source receipt")
	}
	out := previewFixHandoff{Repository: repo, PRNumber: d.PRNumber, Preview: preview.Slug, CommitSHA: d.CommitSHA,
		DeploymentID: d.ID, SourceRoot: root, Evidence: evidence, Verification: previewFixCheck(d, evidence)}
	environment, err := m.client.GetPreviewRepairEnvironment(ctx, preview)
	if err != nil {
		return out, err
	}
	if environment == nil || !strings.EqualFold(environment.RepoFullName, repo) ||
		!api.ValidSourceConfigurationCommit(environment.CommitSHA) {
		return out, invalid("invalid_target", "the handoff requires a recorded preview workload of this GitHub repository")
	}
	member := environment.Member(preview.ID, preview.Slug)
	if member.DeploymentID != "" && !api.ValidDeploymentResponseCheckID(member.DeploymentID) {
		return out, invalid("invalid_response", "the current preview returned an invalid deployment ID")
	}
	out.CurrentCommitSHA, out.CurrentDeploymentID = environment.CommitSHA, member.DeploymentID
	out.DeploymentReproduction, _ = previewrepro.ForDeployment(preview, environment.RepoFullName, d)
	if environment.TotalWorkloads > 1 && (out.DeploymentReproduction == nil || out.DeploymentReproduction.RecordedBuild == nil) {
		return out, invalid("invalid_target", "multi-workload repair requires a recorded build failure")
	}
	out.DeploymentReproduction.UseReviewHost(previewrepro.DashboardHost(m.client.BaseURL()))
	switch {
	case environment.Phase == "closed":
		out.ReleaseStatus = "closed"
	case environment.CommitSHA != d.CommitSHA:
		out.ReleaseStatus = "head_changed"
	case member.DeploymentID != d.ID:
		out.ReleaseStatus = "release_changed"
	default:
		out.ReleaseStatus = "current"
		if plan := environment.LocalReproduction(); plan != nil && plan.SourceRoot == root && plan.ParentApp == preview.PreviewOfSlug {
			out.Reproduction = plan
		}
	}
	return out, nil
}

type previewRepairWorkload struct {
	App                string `json:"app"`
	Preview            string `json:"preview"`
	CommitSHA          string `json:"commit_sha"`
	DeploymentID       string `json:"deployment_id"`
	SourceRoot         string `json:"source_root"`
	ReviewURL          string `json:"review_url"`
	StartRepairCommand string `json:"start_repair_command"`
}

func (m *management) previewRepairWorkloads(ctx context.Context, env *api.PreviewEnvironmentStatusResponse) []previewRepairWorkload {
	if len(env.Members) < 2 || env.Phase != "failed" {
		return nil
	}
	var repairs []previewRepairWorkload
	for _, member := range env.Members {
		if member.DeploymentStatus != "failed" || !api.ValidDeploymentResponseCheckID(member.DeploymentID) {
			continue
		}
		parent := api.PRPreviewParentSlug(member.Slug, env.PRNumber)
		if parent == "" {
			continue
		}
		app, err := m.consentedApp(ctx, parent, false)
		if err != nil {
			continue
		}
		preview, err := m.loadPreviewOf(ctx, parent, app.ID, member.Slug)
		if err != nil || preview.App.ID != member.AppID {
			continue
		}
		deployment, err := m.client.GetDeployment(ctx, member.DeploymentID)
		if err != nil || deployment.ID != member.DeploymentID || deployment.CommitSHA != env.CommitSHA || deployment.Status != "failed" {
			continue
		}
		plan, err := previewrepro.ForDeployment(preview.App, env.RepoFullName, deployment)
		if err != nil || plan.RecordedBuild == nil || !m.previewParentStillAllowed(ctx, parent, app.ID) {
			continue
		}
		plan.UseReviewHost(previewrepro.DashboardHost(m.client.BaseURL()))
		if plan.ReviewURL != "" {
			repairs = append(repairs, previewRepairWorkload{App: parent, Preview: member.Slug, CommitSHA: deployment.CommitSHA,
				DeploymentID: deployment.ID, SourceRoot: plan.SourceRoot, ReviewURL: plan.ReviewURL, StartRepairCommand: plan.StartRepairCommand})
		}
	}
	return repairs
}

func previewFixCheck(d api.DeploymentResponse, evidence previewFailureEvidence) previewFixVerification {
	if check := evidence.RecordedCheck; check != nil {
		return previewFixVerification{Kind: "response_check", Method: "GET", Path: check.Path, ExpectedStatus: "2xx"}
	}
	if evidence.ResponseCheck == nil {
		return previewFixVerification{Kind: "build"}
	}
	out := previewFixVerification{Kind: "response_check", Method: evidence.ResponseCheck.Method, ExpectedStatus: "2xx"}
	if check, _ := apihostingreceipt.ReadNativePreviewCheck(d); check != nil && !check.Verified &&
		check.CheckedAt.Equal(evidence.ResponseCheck.ObservedAt) && check.HTTPStatus == evidence.ResponseCheck.HTTPStatus {
		out.Path = check.Path
	}
	return out
}
