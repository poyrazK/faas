package state

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// FirstGitProductionVerificationStore records the exact response of the
// production build while it still has zero traffic.
type FirstGitProductionVerificationStore interface {
	RecordFirstGitProductionVerification(context.Context, string, string, string, api.PreviewVerificationResponse) (api.PreviewVerificationResponse, error)
}

func (s *PgStore) RecordFirstGitProductionVerification(ctx context.Context, accountID, appID, previewID string, proof api.PreviewVerificationResponse) (api.PreviewVerificationResponse, error) {
	if !validFirstGitProductionProof(previewID, proof) {
		return api.PreviewVerificationResponse{}, ErrConflict
	}
	raw, err := json.Marshal(proof)
	if err != nil {
		return api.PreviewVerificationResponse{}, err
	}
	result, err := sqlc.New().RecordFirstGitProductionVerification(ctx, s.pool, sqlc.RecordFirstGitProductionVerificationParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), PreviewID: previewID,
		DeploymentID: mustPgUUID(proof.DeploymentID), CommitSha: proof.CommitSHA, AppSlug: proof.RootSlug, Proof: raw,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return api.PreviewVerificationResponse{}, ErrConflict
	}
	var saved api.PreviewVerificationResponse
	if err == nil {
		err = json.Unmarshal(result, &saved)
	}
	return saved, err
}

func validFirstGitProductionProof(previewID string, proof api.PreviewVerificationResponse) bool {
	return api.ValidDeploymentResponseCheckID(previewID) && api.ValidAppSlug(proof.RootSlug) &&
		api.ValidSourceConfigurationCommit(proof.CommitSHA) && api.ValidStagedProductionVerificationPath(proof.CheckedPath) &&
		proof.Matches(proof.RootSlug, proof.CommitSHA, proof.DeploymentID)
}

func (m *MemStore) RecordFirstGitProductionVerification(_ context.Context, accountID, appID, previewID string, proof api.PreviewVerificationResponse) (api.PreviewVerificationResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	app, dep := m.apps[appID], m.deployments[proof.DeploymentID]
	var stages StageState
	if !validFirstGitProductionProof(previewID, proof) || app.AccountID != accountID || app.Slug != proof.RootSlug ||
		app.Status != AppActive || app.DeletedAt != nil || app.Visibility != api.AppVisibilityInternal ||
		app.PreviewOfSlug != "" || app.ProjectID != "" || dep.AppID != appID || dep.CommitSHA != proof.CommitSHA ||
		dep.Kind != DeploymentKindGitHub || dep.Scope != api.DefaultEnvScope || dep.Status != DeployLive ||
		dep.DeletedAt != nil || dep.TrafficPercent != 0 || !dep.TrafficPercentExplicit ||
		json.Unmarshal(dep.StageState, &stages) != nil || stages.FirstGitProductionPreviewID != previewID {
		return api.PreviewVerificationResponse{}, ErrConflict
	}
	if stages.FirstGitProductionProof != nil && stages.FirstGitProductionProof.Verified {
		return *stages.FirstGitProductionProof, nil
	}
	stages.FirstGitProductionProof = &proof
	raw, err := json.Marshal(stages)
	if err != nil {
		return api.PreviewVerificationResponse{}, err
	}
	dep.StageState = raw
	m.putDeploymentLocked(dep.ID, dep)
	return proof, nil
}

// CanRestageFirstGitProduction reports whether a fresh approved preview can
// replace a failed first stage while retaining the previous operation's receipt.
func CanRestageFirstGitProduction(app App, dep Deployment) bool {
	var stage StageState
	if dep.AppID != app.ID || dep.Scope != api.DefaultEnvScope || dep.Kind != DeploymentKindGitHub ||
		dep.DeletedAt != nil || !dep.TrafficPercentExplicit || dep.TrafficPercent != 0 ||
		json.Unmarshal(dep.StageState, &stage) != nil || !api.ValidDeploymentResponseCheckID(stage.FirstGitProductionPreviewID) {
		return false
	}
	if activation := stage.FirstGitProductionActivation; activation != nil {
		return activation.Status == api.FirstGitActivationWithdrawn && activation.DeploymentID == dep.ID
	}
	if dep.PromotedAt != nil || dep.ServingEndedAt != nil {
		return false
	}
	if dep.Status == DeployFailed || dep.Status == DeployCancelled {
		return true
	}
	if dep.Status == DeployPending && dep.BuildID == "" {
		deadline := stage.FirstGitStageResumeUntil
		if deadline != nil {
			return !time.Now().Before(*deadline)
		}
		// Older receipts did not persist their deadline. The original
		// review window always expired by this age after acceptance.
		return !dep.CreatedAt.IsZero() && time.Since(dep.CreatedAt) >= api.FirstGitPreviewReviewTTL+api.FirstGitPreviewReceiptTTL
	}
	proof := stage.FirstGitProductionProof
	return dep.Status == DeployLive && proof != nil && !proof.Verified && proof.HTTPStatus >= 300 &&
		proof.HTTPStatus <= 599 && proof.Matches(app.Slug, dep.CommitSHA, dep.ID)
}

// firstGitProductionStage reports whether the source enqueuer marked a candidate
// as part of the first Git production workflow.
func (d Deployment) firstGitProductionStage() bool {
	var stage StageState
	return json.Unmarshal(d.StageState, &stage) == nil && api.ValidDeploymentResponseCheckID(stage.FirstGitProductionPreviewID)
}
