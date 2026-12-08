package envvars

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// ProjectSecretLister lists a project environment's shared secrets.
type ProjectSecretLister interface {
	ListProjectEnvironmentSecrets(ctx context.Context, accountID, projectID, environmentSlug string) ([]state.ProjectEnvironmentSecret, error)
}

// PurgeHistory destroys the retained earlier values of one app key in scope
// and keeps its current value (ADR-20261128195037, amendment 2026-12-07).
// requested is the environment the caller named, before production resolves
// to the scope that serves it. When the app's project environment also holds
// the key as a shared secret, the response names that environment: its
// earlier values are retained apart and this purge does not reach them.
// accountID scopes the version rows as the app's other secret writes do.
func PurgeHistory(ctx context.Context, versions state.SecretVersionStore, projects ProjectSecretLister, accountID string, app state.App, requested, scope, key string) (api.SecretHistoryPurgeResponse, error) {
	purged, err := versions.PurgeAppSecretVersions(ctx, accountID, app.ID, scope, key)
	if err != nil {
		return api.SecretHistoryPurgeResponse{}, err
	}
	out := api.SecretHistoryPurgeResponse{Key: key, Scope: scope, Purged: purged}
	if projects == nil || app.ProjectID == "" || app.PreviewOfSlug != "" {
		return out, nil
	}
	environment := projectEnvironmentOf(requested)
	// The purge already happened: a failed lookup only leaves the warning out.
	if projectShares(ctx, projects, app, environment, key) {
		out.ProjectEnvironment = environment
	}
	return out, nil
}

// projectShares reports whether the project environment holds key as a shared
// secret; false when the lookup fails.
func projectShares(ctx context.Context, projects ProjectSecretLister, app state.App, environment, key string) bool {
	shared, err := projects.ListProjectEnvironmentSecrets(ctx, app.AccountID, app.ProjectID, environment)
	if err != nil {
		return false
	}
	for _, secret := range shared {
		if secret.Key == key {
			return true
		}
	}
	return false
}

// projectEnvironmentOf mirrors state's workload environment mapping: the
// default scope is the production environment.
func projectEnvironmentOf(scope string) string {
	if scope == "" || scope == api.DefaultEnvScope {
		return "production"
	}
	return scope
}
