package state

import (
	"context"
	"fmt"
	"strings"
)

// ResolveOIDCPreviewVerificationTarget binds the credential to the root app of
// the signed workflow's PR. The parent has already been authorized for the
// repository by OIDCDeployTargetForSubject.
func ResolveOIDCPreviewVerificationTarget(ctx context.Context, apps interface {
	AppBySlug(context.Context, string) (App, error)
}, reader PRPreviewEnvironmentReader, accountID, issuerURL, subject, parentSlug, parentID string, pr int) (string, error) {
	repo, ok := githubActionsRepositoryFromSubject(issuerURL, subject)
	if !ok {
		return "", ErrNotFound
	}
	parent, err := apps.AppBySlug(ctx, parentSlug)
	if err != nil {
		return "", err
	}
	if parent.ID != parentID || parent.AccountID != accountID || parent.Status == AppDeleted || parent.PreviewOfSlug != "" {
		return "", ErrNotFound
	}
	preview, err := apps.AppBySlug(ctx, fmt.Sprintf("pr-%d-%s", pr, parent.Slug))
	if err != nil {
		return "", err
	}
	if preview.AccountID != accountID || preview.ProjectID != parent.ProjectID || preview.PreviewOfSlug != parent.Slug ||
		preview.PreviewPrNumber != pr || preview.PreviewPrState != PreviewPrStateOpen || preview.Status == AppDeleted {
		return "", ErrNotFound
	}
	environment, err := reader.PRPreviewEnvironmentByRoot(ctx, preview.ID)
	if err != nil {
		return "", err
	}
	if environment.Set.Closed || environment.Set.RootAppID != preview.ID || environment.Set.PRNumber != pr ||
		!strings.EqualFold(environment.Set.RepoFullName, repo) {
		return "", ErrNotFound
	}
	return preview.ID, nil
}
