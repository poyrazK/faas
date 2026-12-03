package state

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// A pull request's environment branch runs the pull request's code, so it
// gets production's plain values but none of its secrets: no app secrets, no
// shared project secrets, no secret references. Each app's pr-preview values
// and secrets, the test credentials preview apps get, are laid over it
// (ADR-20261113121342 amendment 2026-12-03b). Managed database and bucket
// credentials are the branch's own either way (the branch data reconciler).
// A project with an environment named pr-preview gets no overlay: that
// environment's values may be production configuration, as for preview apps
// (previewconfig). A branch someone makes by hand copies secrets as before.

// pullRequestBranch reports whether clone makes a pull request's branch.
func (c ProjectEnvironmentClone) pullRequestBranch() bool {
	return c.branch != nil && c.branch.PullRequestNumber > 0 && c.capturedValues == nil
}

// previewValueScopes maps each app of a clone to its pr-preview scope.
func previewValueScopes(apps map[string]string) map[string]string {
	scopes := make(map[string]string, len(apps))
	for appID := range apps {
		scopes[appID] = api.PreviewEnvScope
	}
	return scopes
}

// projectHasEnvironmentLocked reports whether the project has a live
// environment named slug.
func (m *MemStore) projectHasEnvironmentLocked(projectID, slug string) bool {
	for _, environment := range m.projectEnvironments {
		if environment.ProjectID == projectID && environment.Slug == slug {
			return true
		}
	}
	return false
}

// pullRequestBranchOverlayLocked reports whether a pull request's branch of
// the project gets its apps' pr-preview values and secrets.
func (m *MemStore) pullRequestBranchOverlayLocked(projectID string) bool {
	return !m.projectHasEnvironmentLocked(projectID, api.PreviewEnvScope)
}

// pullRequestBranchQuotaLocked counts what a pull request's branch copies for
// app: the pr-preview secrets (not the source's), and the source's plain
// values plus the pr-preview ones (an upper bound: an overlaid key replaces a
// copied one).
func (m *MemStore) pullRequestBranchQuotaLocked(appID, source string, overlay bool) (secrets, values int) {
	for _, env := range m.envs {
		if env.AppID == appID && (env.Scope == source || overlay && env.Scope == api.PreviewEnvScope) {
			values++
		}
	}
	if !overlay {
		return 0, values
	}
	for _, secret := range m.secrets {
		if secret.AppID == appID && secret.Scope == api.PreviewEnvScope &&
			secret.ManagedPostgresBindingID == "" && secret.ManagedObjectStorageCredentialID == "" {
			secrets++
		}
	}
	return secrets, values
}

// pullRequestBranchOverlayTx reports whether a pull request's branch of the
// clone's project gets its apps' pr-preview values and secrets.
func pullRequestBranchOverlayTx(ctx context.Context, tx pgx.Tx, clone ProjectEnvironmentClone) (bool, error) {
	present, err := sqlc.New().ProjectHasEnvironmentSlug(ctx, tx, sqlc.ProjectHasEnvironmentSlugParams{
		AccountID: mustPgUUID(clone.AccountID), ProjectID: mustPgUUID(clone.ProjectID), Slug: api.PreviewEnvScope,
	})
	if err != nil {
		return false, mapErr(err)
	}
	return !present, nil
}

// pullRequestBranchCloneQuotaTx counts, by app slug, what a pull request's
// branch copies; nil for any other clone.
func pullRequestBranchCloneQuotaTx(ctx context.Context, tx pgx.Tx, clone ProjectEnvironmentClone) (map[string]sqlc.PullRequestBranchCloneQuotaRow, error) {
	if !clone.pullRequestBranch() {
		return nil, nil
	}
	rows, err := sqlc.New().PullRequestBranchCloneQuota(ctx, tx, sqlc.PullRequestBranchCloneQuotaParams{
		ValueScopes: clone.sourceValueScopesJSON, Overlay: clone.pullRequestOverlay,
		AccountID: mustPgUUID(clone.AccountID), ProjectID: mustPgUUID(clone.ProjectID),
	})
	if err != nil {
		return nil, mapErr(err)
	}
	copied := make(map[string]sqlc.PullRequestBranchCloneQuotaRow, len(rows))
	for _, row := range rows {
		copied[row.Slug] = row
	}
	return copied, nil
}

// copyPullRequestBranchPreviewValuesTx lays the apps' pr-preview values over
// the production values a pull request's branch copied, and copies their
// pr-preview secrets. It returns the values and secrets it wrote.
func copyPullRequestBranchPreviewValuesTx(ctx context.Context, tx pgx.Tx, clone ProjectEnvironmentClone) (int, int, error) {
	if !clone.pullRequestOverlay {
		return 0, 0, nil
	}
	values, err := sqlc.New().CopyPullRequestBranchPreviewValues(ctx, tx, sqlc.CopyPullRequestBranchPreviewValuesParams{
		TargetSlug: clone.TargetSlug, AccountID: mustPgUUID(clone.AccountID), ProjectID: mustPgUUID(clone.ProjectID),
		ValueScopes: clone.sourceValueScopesJSON,
	})
	if err != nil {
		return 0, 0, mapErr(err)
	}
	secrets, err := sqlc.New().CopyPullRequestBranchPreviewSecrets(ctx, tx, sqlc.CopyPullRequestBranchPreviewSecretsParams{
		TargetSlug: clone.TargetSlug, AccountID: mustPgUUID(clone.AccountID), ProjectID: mustPgUUID(clone.ProjectID),
		ValueScopes: clone.sourceValueScopesJSON,
	})
	if err != nil {
		return int(values), 0, mapErr(err)
	}
	return int(values), int(secrets), nil
}
