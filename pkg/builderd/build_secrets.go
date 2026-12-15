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
// have and where to set them. A pull request's build never receives its
// production app's secrets: an app preview and a project's PR branch both get
// the test values set in that app's pr-preview scope (ADR-20261028090000,
// ADR-20261113121342 amendment 2026-12-03b), so their copy names that scope of
// the production app, not the scope the build ran in (prod 2026-12-14: a
// preview build said "not set in scope default" for a secret its production
// app had in default, and pointed at a build step that never ran).
type buildSecretsMissing struct {
	// set names the secrets to set: an alias's source, else the key. labels
	// is how the copy names each: the key, plus its source for an alias.
	set, labels []string
	// notGranted are keys the deployment's env_secrets grant leaves out:
	// setting a secret by that name alone would not reach the build.
	notGranted []string
	app        string // the app the secrets are set on
	scope      string // the scope they are set in
	// preview names the pull request's build when it is one, such as
	// "PR preview pr-12-shop" or "PR branch pr-12 of shop"; app and scope
	// are then the production app and api.PreviewEnvScope.
	preview string
}

func newBuildSecretsMissing(app state.App, dep state.Deployment, scope string, missing []state.MissingRuntimeSecret) *buildSecretsMissing {
	e := &buildSecretsMissing{app: app.Slug, scope: scope}
	switch {
	case app.PreviewOfSlug != "" && app.PreviewPrNumber > 0:
		e.app, e.scope, e.preview = app.PreviewOfSlug, api.PreviewEnvScope, "PR preview "+app.Slug
	case app.PreviewOfSlug == "" && dep.Kind == state.DeploymentKindPreview && strings.HasPrefix(scope, "pr-") && scope != api.PreviewEnvScope:
		// A project on branch previews builds the pull request into
		// environment branch pr-{N} of the production app itself.
		e.scope, e.preview = api.PreviewEnvScope, "PR branch "+scope+" of "+app.Slug
	}
	for _, m := range missing {
		switch {
		case m.NotGranted:
			e.notGranted = append(e.notGranted, m.Key)
		case m.Source != "":
			e.set, e.labels = append(e.set, m.Source), append(e.labels, m.Key+" (reads "+m.Source+")")
		default:
			e.set, e.labels = append(e.set, m.Key), append(e.labels, m.Key)
		}
	}
	return e
}

func (e *buildSecretsMissing) Unwrap() error { return errBuildSecretMissing }

func (e *buildSecretsMissing) Error() string {
	var parts []string
	if len(e.set) > 0 {
		labels := strings.Join(e.labels, ", ")
		if e.preview != "" {
			parts = append(parts, fmt.Sprintf("%s not set for %s, which receives none of the secrets of %s, only the values in its %s scope; set %s with `%s`",
				labels, e.preview, e.app, e.scope, pronoun(e.set), e.setCommand(false)))
		} else {
			parts = append(parts, fmt.Sprintf("%s not set in scope %s of %s; set %s with `%s`", labels, e.scope, e.app, pronoun(e.set), e.setCommand(false)))
		}
	}
	if len(e.notGranted) > 0 {
		parts = append(parts, fmt.Sprintf("%s left out of the deployment's env_secrets grant; add %s to env_secrets",
			strings.Join(e.notGranted, ", "), e.grantEntries()))
	}
	return fmt.Sprintf("%s: %s", errBuildSecretMissing, strings.Join(parts, "; "))
}

// pronoun is "it" for one name and "them" for more.
func pronoun(names []string) string {
	if len(names) > 1 {
		return "them"
	}
	return "it"
}

// setCommand is the CLI command that sets every missing secret where the
// build reads it, or the keys a grant leaves out as build-only secrets, which
// builds read outside the grant (ADR-20261209114649). Slugs, scopes and
// secret names are validated identifiers, so the command never carries
// customer free text.
func (e *buildSecretsMissing) setCommand(buildOnly bool) string {
	names, flag := e.set, ""
	if buildOnly {
		names, flag = e.notGranted, " --build-only"
	}
	pairs := make([]string, len(names))
	for i, name := range names {
		pairs[i] = name + "=<value>"
	}
	return fmt.Sprintf("gregale env set --app %s --env %s %s%s", e.app, e.scope, strings.Join(pairs, " "), flag)
}

// grantEntries is the env_secrets entries that grant the left-out keys.
func (e *buildSecretsMissing) grantEntries() string {
	entries := make([]string, len(e.notGranted))
	for i, key := range e.notGranted {
		entries[i] = "`" + key + ": " + api.SecretRefPrefix + key + "`"
	}
	return strings.Join(entries, ", ")
}

// copy is the deployment's hint, why and fix. No build step ran, so
// build_failed's "one of your build steps exited non-zero" would send the
// customer to an empty build log.
func (e *buildSecretsMissing) copy() (hint, why, fix string) {
	hint = "a secret the build mounts is not set, so no build step ran"
	var whys, fixes []string
	if len(e.set) > 0 {
		labels, them := strings.Join(e.labels, ", "), pronoun(e.set)
		switch {
		case e.preview != "":
			whys = append(whys, fmt.Sprintf("the build mounts %s, and %s does not have %s: a pull request's build never receives the secrets of %s, only the test values set in its %s scope",
				labels, e.preview, them, e.app, e.scope))
			fixes = append(fixes, fmt.Sprintf("• set a test value for pull requests: `%s`", e.setCommand(false)),
				"• use a test credential, never a production one: anyone who can open a pull request runs code that can read it")
		case len(e.set) > 1:
			whys = append(whys, fmt.Sprintf("the build mounts %s, and %s has no secrets by those names in scope %s", labels, e.app, e.scope))
			fixes = append(fixes, fmt.Sprintf("• set them: `%s`", e.setCommand(false)))
		default:
			whys = append(whys, fmt.Sprintf("the build mounts %s, and %s has no secret by that name in scope %s", labels, e.app, e.scope))
			fixes = append(fixes, fmt.Sprintf("• set it: `%s`", e.setCommand(false)))
		}
	}
	if len(e.notGranted) > 0 {
		keys := strings.Join(e.notGranted, ", ")
		whys = append(whys, fmt.Sprintf("the deployment lists the secrets it receives in env_secrets, and %s %s not among them, so the build cannot read %s even where %s has %s",
			keys, isAre(e.notGranted), pronoun(e.notGranted), e.app, pronoun(e.notGranted)))
		fixes = append(fixes, fmt.Sprintf("• add %s to the deployment's env_secrets", e.grantEntries()))
		if e.preview == "" {
			fixes = append(fixes, fmt.Sprintf("• or, if only the build reads %s, set %s build-only, which builds read outside env_secrets: `%s`",
				pronoun(e.notGranted), pronoun(e.notGranted), e.setCommand(true)))
		}
	}
	if e.preview != "" {
		fixes = append(fixes, "• push to the pull request again; its next build receives the change")
	} else {
		fixes = append(fixes, "• deploy again")
	}
	return hint, strings.Join(whys, "; and "), strings.Join(fixes, "\n")
}

// isAre is "is" for one name and "are" for more.
func isAre(names []string) string {
	if len(names) > 1 {
		return "are"
	}
	return "is"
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
	sources, missing, err := state.ResolveRuntimeSecretSourcesExplained(snapshot, intent, names)
	if errors.Is(err, state.ErrRuntimeSecretReleaseOnly) {
		return nil, fmt.Errorf("%w: %w", errBuildSecretMissing, err)
	}
	if err != nil {
		return nil, fmt.Errorf("load build secrets: %w", err)
	}
	if len(missing) > 0 {
		return nil, newBuildSecretsMissing(app, dep, scope, missing)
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
