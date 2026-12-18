package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) firstGitRepositoryPreviewQuota(ctx context.Context, acct state.Account, p *firstGitPreviewPlan) *api.Problem {
	if p.PR != 0 {
		return nil
	}
	limits := api.MustLimitsFor(acct.Plan)
	quota := api.FirstGitPreviewQuota{}
	apps, err := s.store.CountDeployedApps(ctx, acct.ID)
	if err != nil {
		return api.ErrCapacity("could not check the workspace app allowance")
	}
	developers, err := s.store.CountDeveloperApps(ctx, acct.ID)
	if err != nil {
		return api.ErrCapacity("could not check the workspace developer preview allowance")
	}
	developerLimit := limits.DeveloperApps
	if developerLimit <= 0 {
		developerLimit = limits.DeployedApps
	}
	quota.AppSlotsAvailable = max(0, limits.DeployedApps-apps)
	quota.DeveloperSlotsAvailable = max(0, developerLimit-developers)
	_, err = s.store.AppByID(ctx, p.parentID().String())
	quota.NeedsAppSlot = errors.Is(err, state.ErrNotFound)
	if err != nil && !quota.NeedsAppSlot {
		return api.ErrCapacity("could not read the repository preview parent")
	}
	_, err = s.store.AppByID(ctx, p.previewID().String())
	quota.NeedsDeveloperSlot = errors.Is(err, state.ErrNotFound)
	if err != nil && !quota.NeedsDeveloperSlot {
		return api.ErrCapacity("could not read the repository preview app")
	}
	p.Receipt.Quota = &quota
	if quota.NeedsAppSlot && quota.AppSlotsAvailable == 0 ||
		quota.NeedsDeveloperSlot && quota.DeveloperSlotsAvailable == 0 {
		p.Receipt.Status = "quota_blocked"
	}
	return nil
}

func (s *server) repositoryPreviewResponseProof(ctx context.Context, acct state.Account, parentID string, app state.App, dep state.Deployment, out *api.FirstGitPreview) *api.Problem {
	result := out.Verification
	store, ok := s.store.(state.RepositoryPreviewVerificationStore)
	if !ok {
		return api.ErrCapacity("repository preview receipts are unavailable")
	}
	proof := api.PreviewVerificationResponse{
		RootSlug: app.Slug, CommitSHA: dep.CommitSHA, DeploymentID: dep.ID, HTTPStatus: result.HTTPStatus,
		Verified: out.Verified, CheckedAt: time.Now().UTC(), CheckedPath: out.CheckPath,
	}
	if proof.Verified {
		proof.ReviewURL = out.ReviewURL
	}
	if err := store.RecordRepositoryPreviewVerification(ctx, acct.ID, parentID, app.ID, proof); err != nil {
		if errors.Is(err, state.ErrConflict) {
			return api.ErrSourceRefStale("the selected repository preview changed before its check could be saved")
		}
		return api.ErrCapacity("could not save the exact repository preview response check")
	}
	// A verified proof is kept once saved, so a later fresh probe is not
	// stored. Return what was saved: the fresh result stays in Verification.
	saved, err := s.store.DeploymentByID(ctx, dep.ID)
	if err != nil {
		return api.ErrCapacity("could not read the saved repository preview response check")
	}
	var stages state.StageState
	if json.Unmarshal(saved.StageState, &stages) != nil || stages.PreviewVerification == nil ||
		!stages.PreviewVerification.Matches(app.Slug, dep.CommitSHA, dep.ID) ||
		stages.PreviewVerification.CheckedPath != out.CheckPath || out.Verified && !stages.PreviewVerification.Verified {
		return api.ErrSourceRefStale("the selected repository preview changed before its check could be saved")
	}
	out.Proof = stages.PreviewVerification
	return nil
}

func repositoryPreviewQuotaProblem(out api.FirstGitPreview) *api.Problem {
	detail := "The workspace has no available developer slot for this private preview."
	if out.Quota != nil && out.Quota.NeedsAppSlot && out.Quota.AppSlotsAvailable == 0 {
		detail = "The workspace has no available app slot for this repository."
	}
	return api.NewProblem(http.StatusConflict, "first_preview_quota_blocked", "Repository preview quota reached", detail)
}
