// adr: 20261123230000
package sched

import (
	"context"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// startupCrashEnvironment names where to set a variable dep's app stopped on:
// the app when it is not dep's own, and the scope. A pull request gets its
// values from the production app's pr-preview scope, whether it runs as a
// preview app or as environment branch pr-{N} of the production app, the way
// builderd names a missing build secret.
func startupCrashEnvironment(app state.App, dep state.Deployment) (slug, scope string, preview bool) {
	if state.IsPRPreviewApp(app) {
		return app.PreviewOfSlug, api.PreviewEnvScope, true
	}
	if app.PreviewOfSlug == "" && dep.Kind == state.DeploymentKindPreview &&
		strings.HasPrefix(dep.Scope, "pr-") && dep.Scope != api.PreviewEnvScope {
		return "", api.PreviewEnvScope, true
	}
	return "", dep.Scope, false
}

// startupCrashGrants maps each variable dep's env_secrets lists to the secret
// it reads, with the environment's own references applied. Nil means dep
// receives every secret of its app, or that its grants could not be read.
func (e *Engine) startupCrashGrants(ctx context.Context, app state.App, dep state.Deployment) map[string]string {
	refs, err := envSecretsFromDep(dep)
	if err != nil || len(refs) == 0 {
		return nil
	}
	if reader, ok := e.store.(state.AppEnvironmentSecretIntentReader); ok {
		intent, err := reader.AppEnvironmentSecretIntent(ctx, app.AccountID, app.ID, normalizedDeploymentScope(dep.Scope))
		if err != nil {
			return nil
		}
		refs = intent.EffectiveReferences(refs)
	}
	grants := make(map[string]string, len(refs))
	for name, ref := range refs {
		grants[name] = strings.TrimPrefix(ref, api.SecretRefPrefix)
	}
	return grants
}
