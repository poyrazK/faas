package state

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// RepositoryPreviewVerificationStore retains response metadata on a preview
// deployment that was created from a repository with no pull request.
type RepositoryPreviewVerificationStore interface {
	RecordRepositoryPreviewVerification(context.Context, string, string, string, api.PreviewVerificationResponse) error
}

func validRepositoryPreviewProof(proof api.PreviewVerificationResponse) bool {
	return api.ValidRepositoryPreviewSlug(proof.RootSlug) && api.ValidPreviewReviewPath(proof.CheckedPath) &&
		api.ValidSourceConfigurationCommit(proof.CommitSHA) && proof.Matches(proof.RootSlug, proof.CommitSHA, proof.DeploymentID)
}

func (s *PgStore) RecordRepositoryPreviewVerification(ctx context.Context, accountID, parentID, previewID string, proof api.PreviewVerificationResponse) error {
	return recordRepositoryPreviewVerification(ctx, s.pool, accountID, parentID, previewID, proof)
}

func recordRepositoryPreviewVerification(ctx context.Context, db sqlc.DBTX, accountID, parentID, previewID string, proof api.PreviewVerificationResponse) error {
	if !validRepositoryPreviewProof(proof) {
		return ErrConflict
	}
	data, err := json.Marshal(proof)
	if err != nil {
		return err
	}
	rows, err := sqlc.New().RecordRepositoryPreviewVerification(ctx, db, sqlc.RecordRepositoryPreviewVerificationParams{
		AccountID: mustPgUUID(accountID), ParentAppID: mustPgUUID(parentID), PreviewAppID: mustPgUUID(previewID),
		DeploymentID: mustPgUUID(proof.DeploymentID), CommitSha: proof.CommitSHA, PreviewSlug: proof.RootSlug, Proof: data,
	})
	if err == nil && rows != 1 {
		return ErrConflict
	}
	return err
}

func (m *MemStore) RecordRepositoryPreviewVerification(_ context.Context, accountID, parentID, previewID string, proof api.PreviewVerificationResponse) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.recordRepositoryPreviewVerificationLocked(accountID, parentID, previewID, proof)
}

func (m *MemStore) repositoryPreviewProofTargetLocked(accountID, parentID, previewID string, proof api.PreviewVerificationResponse) (Deployment, bool) {
	parent, preview := m.apps[parentID], m.apps[previewID]
	dep := m.deployments[proof.DeploymentID]
	return dep, validRepositoryPreviewProof(proof) && parent.AccountID == accountID && parent.ID != "" &&
		parent.OrgID == preview.OrgID && parent.RootDir == preview.RootDir && parent.DeletedAt == nil && parent.PreviewOfSlug == "" &&
		preview.AccountID == accountID && preview.Slug == proof.RootSlug && preview.PreviewOfSlug == parent.Slug &&
		preview.PreviewPrNumber == 0 && preview.Visibility == api.AppVisibilityInternal && preview.ProjectID == "" &&
		preview.PreviewPrState == PreviewPrStateOpen && preview.DeletedAt == nil &&
		preview.PreviewExpiresAt != nil && time.Now().Before(*preview.PreviewExpiresAt) &&
		dep.AppID == previewID && dep.PRNumber == 0 && dep.CommitSHA == proof.CommitSHA && dep.Kind == DeploymentKindPreview &&
		dep.Status == DeployLive && dep.DeletedAt == nil && normalizedDeploymentScope(dep.Scope) == api.DefaultEnvScope
}

func (m *MemStore) recordRepositoryPreviewVerificationLocked(accountID, parentID, previewID string, proof api.PreviewVerificationResponse) error {
	dep, ok := m.repositoryPreviewProofTargetLocked(accountID, parentID, previewID, proof)
	if !ok {
		return ErrConflict
	}
	var stage StageState
	if json.Unmarshal(dep.StageState, &stage) == nil && stage.PreviewVerification != nil && stage.PreviewVerification.Verified {
		return nil
	}
	return m.retainPreviewVerificationLocked(dep, proof, true)
}

// Use the same transaction as the enrollment write so it cannot commit
// without a durable receipt for the selected live deployment.
func enableVerifiedRepositoryPreviews(ctx context.Context, tx pgx.Tx, set PRPreviewSet, target FirstGitPreviewEnrollment,
	baseBranch string, proof api.PreviewVerificationResponse) error {
	if err := recordRepositoryPreviewVerification(ctx, tx, target.AccountID, target.ParentID, target.PreviewID, proof); err != nil {
		return err
	}
	return enableFirstGitPreviewRepository(ctx, tx, set, target, baseBranch)
}

func (m *MemStore) enableVerifiedRepositoryPreviewsLocked(set PRPreviewSet, target FirstGitPreviewEnrollment,
	baseBranch string, proof api.PreviewVerificationResponse) error {
	_, installed := m.githubInstalls[target.AccountID+"\x00"+strconv.FormatInt(set.InstallationID, 10)]
	parent := m.apps[target.ParentID]
	if baseBranch == "" || !proof.Verified || !installed || parent.Status != AppActive ||
		parent.ProjectID != "" || parent.RootDir != m.apps[target.PreviewID].RootDir ||
		!firstGitPreviewParentCanRoute(parent, m.githubBindings[parent.ID], set.InstallationID, target.RepoID, set.RepoFullName) {
		return ErrConflict
	}
	repo := FirstGitPreviewRepository{
		AccountID: target.AccountID, InstallationID: set.InstallationID, RepositoryID: target.RepoID,
		Repository: set.RepoFullName, ParentID: target.ParentID, BaseBranch: baseBranch,
		SourceRoot: parent.RootDir, CheckPath: target.CheckPath,
	}
	if current, ok := m.firstGitPreviewRepositories[repo.key()]; ok {
		current.Repository = repo.Repository
		if current != repo {
			return ErrConflict
		}
	}
	if err := m.recordRepositoryPreviewVerificationLocked(target.AccountID, target.ParentID, target.PreviewID, proof); err != nil {
		return err
	}
	if m.firstGitPreviewRepositories == nil {
		m.firstGitPreviewRepositories = make(map[firstGitPreviewRepositoryKey]FirstGitPreviewRepository)
	}
	m.firstGitPreviewRepositories[repo.key()] = repo
	return nil
}
