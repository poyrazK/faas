package builderd

import (
	"context"
	"errors"
	"fmt"
	"strings"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// SealedBuildSecret is one secret's ciphertext for a Dockerfile build
// (ADR-20261022185329). builderd never opens it: vmmd, the runtime domain's
// only reader, opens it into the builder VM's own drive. Key is the name the
// build reads; SourceKey names the sealed secret when that differs, for an
// alias or a project environment secret (ADR-20261024140000).
type SealedBuildSecret struct {
	Key        string
	SourceKey  string
	Ciphertext []byte
}

// errBuildSecretMissing marks a build whose declared secrets are not set or
// not available to it; it is the customer's to fix, not an infrastructure
// failure.
var errBuildSecretMissing = errors.New("build secrets are not set")

// buildSecretsMissing names the build secrets a deployment's app does not
// have and where to set them. A PR preview never receives its production
// app's secrets: it builds with the test values set in that app's pr-preview
// scope (ADR-20261028090000), so its copy names that scope of the production
// app, not the preview's own default scope (prod 2026-12-14: a preview build
// said "not set in scope default" for a secret its production app had in
// default, and pointed at a build step that never ran).
type buildSecretsMissing struct {
	keys  []string
	app   string // the app the secrets are set on
	scope string // the scope they are set in
	// preview is the PR preview's own slug when the build is one; app and
	// scope are then its production app and api.PreviewEnvScope.
	preview string
}

func newBuildSecretsMissing(app state.App, scope string, keys []string) *buildSecretsMissing {
	if app.PreviewOfSlug != "" && app.PreviewPrNumber > 0 {
		return &buildSecretsMissing{keys: keys, app: app.PreviewOfSlug, scope: api.PreviewEnvScope, preview: app.Slug}
	}
	return &buildSecretsMissing{keys: keys, app: app.Slug, scope: scope}
}

func (e *buildSecretsMissing) Unwrap() error { return errBuildSecretMissing }

func (e *buildSecretsMissing) Error() string {
	keys := strings.Join(e.keys, ", ")
	if e.preview != "" {
		return fmt.Sprintf("%s: %s not set for PR preview %s, which gets secrets only from the %s scope of %s; set them with `%s`",
			errBuildSecretMissing, keys, e.preview, e.scope, e.app, e.setCommand())
	}
	return fmt.Sprintf("%s: %s not set in scope %s of %s; set them with `%s`", errBuildSecretMissing, keys, e.scope, e.app, e.setCommand())
}

// setCommand is the CLI command that sets every missing secret where the
// build reads it. Slugs, scopes and secret names are validated identifiers,
// so the command never carries customer free text.
func (e *buildSecretsMissing) setCommand() string {
	pairs := make([]string, len(e.keys))
	for i, key := range e.keys {
		pairs[i] = key + "=<value>"
	}
	return fmt.Sprintf("gregale env set --app %s --env %s %s", e.app, e.scope, strings.Join(pairs, " "))
}

// copy is the deployment's hint, why and fix. No build step ran, so
// build_failed's "one of your build steps exited non-zero" would send the
// customer to an empty build log.
func (e *buildSecretsMissing) copy() (hint, why, fix string) {
	keys, them := strings.Join(e.keys, ", "), "it"
	if len(e.keys) > 1 {
		them = "them"
	}
	hint = "a secret the build mounts is not set, so no build step ran"
	if e.preview != "" {
		why = fmt.Sprintf("the build mounts %s, and PR preview %s does not have %s: a pull-request preview never receives the secrets of %s, only the test values set in its %s scope",
			keys, e.preview, them, e.app, e.scope)
		fix = fmt.Sprintf("• set a test value for previews: `%s`\n• push to the pull request again; its next preview build receives the value\n• use a test credential, never a production one: anyone who can open a pull request runs code that can read it",
			e.setCommand())
		return hint, why, fix
	}
	why = fmt.Sprintf("the build mounts %s, and %s has no secret by that name in scope %s", keys, e.app, e.scope)
	if len(e.keys) > 1 {
		why = fmt.Sprintf("the build mounts %s, and %s has no secrets by those names in scope %s", keys, e.app, e.scope)
	}
	fix = fmt.Sprintf("• set %s: `%s`\n• deploy again", them, e.setCommand())
	return hint, why, fix
}

// loadBuildSecrets reads the ciphertext of the secrets a build mounts. Each
// name resolves to the secret the deployment's app receives as that
// environment variable at runtime (ADR-20261024140000): its own secret in the
// deployment's scope, an alias the environment declares, or a project
// environment secret it inherits. Values are never read here; a missing
// secret is reported by name.
func loadBuildSecrets(ctx context.Context, store state.Store, app state.App, dep state.Deployment, secrets []api.DockerfileBuildSecret) ([]SealedBuildSecret, error) {
	if len(secrets) == 0 {
		return nil, nil
	}
	scope := dep.Scope
	if scope == "" {
		scope = api.DefaultEnvScope
	}
	snapshot, err := store.RuntimeAppValuesForDeployment(ctx, app.AccountID, app.ID, dep.ID)
	if err != nil {
		return nil, fmt.Errorf("load build secrets: %w", err)
	}
	var intent state.AppEnvironmentSecretIntent
	if reader, ok := store.(state.AppEnvironmentSecretIntentReader); ok {
		if intent, err = reader.AppEnvironmentSecretIntent(ctx, app.AccountID, app.ID, scope); err != nil {
			return nil, fmt.Errorf("load build secret references: %w", err)
		}
	}
	names := make([]string, 0, len(secrets))
	for _, secret := range secrets {
		names = append(names, secret.Secret)
	}
	sources, missing, err := state.ResolveRuntimeSecretSources(snapshot, intent, names)
	if errors.Is(err, state.ErrRuntimeSecretReleaseOnly) {
		return nil, fmt.Errorf("%w: %w", errBuildSecretMissing, err)
	}
	if err != nil {
		return nil, fmt.Errorf("load build secrets: %w", err)
	}
	if len(missing) > 0 {
		return nil, newBuildSecretsMissing(app, scope, missing)
	}
	sealed := make([]SealedBuildSecret, len(sources))
	for i, source := range sources {
		sealed[i] = SealedBuildSecret{Key: source.Key, SourceKey: source.SourceKey, Ciphertext: source.Ciphertext}
	}
	return sealed, nil
}

// buildSecretRefs lists the app secrets a Dockerfile build reads: its build
// secrets and the keys of its build.ssh ids (ADR-20261207173000), each once.
// Only Secret is meaningful; vmmd delivers every one under its own name.
func buildSecretRefs(o *api.DockerfileBuildOptions) []api.DockerfileBuildSecret {
	names := o.SecretNames()
	if len(names) == 0 {
		return nil
	}
	refs := make([]api.DockerfileBuildSecret, len(names))
	for i, name := range names {
		refs[i] = api.DockerfileBuildSecret{ID: name, Secret: name}
	}
	return refs
}

// buildSecretsNeedAliasSupport reports whether vmmd must open an envelope
// whose key differs from the name the build reads (ADR-423).
func buildSecretsNeedAliasSupport(secrets []SealedBuildSecret) bool {
	for _, secret := range secrets {
		if secret.SourceKey != "" {
			return true
		}
	}
	return false
}

// sealedBuildSecretsToProto hands the ciphertext to vmmd in the builder's
// AppSpec.sealed_env, the field an app VM's secrets use.
func sealedBuildSecretsToProto(secrets []SealedBuildSecret) []*vmmdpb.SealedSecret {
	if len(secrets) == 0 {
		return nil
	}
	out := make([]*vmmdpb.SealedSecret, len(secrets))
	for i, secret := range secrets {
		out[i] = &vmmdpb.SealedSecret{Key: secret.Key, Ciphertext: secret.Ciphertext, SourceKey: secret.SourceKey}
	}
	return out
}
