// adr: 20261123230000
package sched

import (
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
