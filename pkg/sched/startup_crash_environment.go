// adr: 20261123230000
package sched

import (
	"context"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/whycopy"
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

// startupCrashSecrets records which secrets reach dep: those its env_secrets
// lists, or all of the app's, then its environment's own references and
// suppressions on top, the way they are delivered. What cannot be read is
// left out, and the copy falls back to setting the variable.
func (e *Engine) startupCrashSecrets(ctx context.Context, app state.App, dep state.Deployment, crash *whycopy.StartupCrash) {
	refs, err := envSecretsFromDep(dep)
	if err != nil {
		return
	}
	crash.ListedOnly = len(refs) > 0
	if reader, ok := e.store.(state.AppEnvironmentSecretIntentReader); ok {
		scope := normalizedDeploymentScope(dep.Scope)
		if intent, err := reader.AppEnvironmentSecretIntent(ctx, app.AccountID, app.ID, scope); err == nil {
			refs = intent.EffectiveReferences(refs)
			crash.Suppressed, crash.Environment = intent.SuppressedKeys, scope
		}
	}
	crash.Refs = make(map[string]string, len(refs))
	for name, ref := range refs {
		crash.Refs[name] = strings.TrimPrefix(ref, api.SecretRefPrefix)
	}
}
