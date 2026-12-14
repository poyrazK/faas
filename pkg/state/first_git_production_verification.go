package state

import (
	"context"
	"encoding/json"
	"errors"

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
