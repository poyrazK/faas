package apidsource

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/state"
)

// Source submissions have no deployment-specific secret grants. Check the
// target scope before publishing the archive. The worker still resolves the
// accepted deployment's grants and sealed values when it starts.
type buildSecretReader interface {
	state.AppEnvironmentSecretIntentReader
	ListAppSecretsInScope(context.Context, string, string, string) ([]state.AppSecret, error)
	ListAppEnvInScope(context.Context, string, string, string) ([]state.AppEnv, error)
	ListProjectEnvironmentSecrets(context.Context, string, string, string) ([]state.ProjectEnvironmentSecret, error)
	LinkedSecretGroupValues(context.Context, string, state.SecretGroupLinkTarget, state.SecretGroupLinkTarget) ([]state.LinkedSecretGroupValue, error)
}

var (
	_ buildSecretReader = (*state.PgStore)(nil)
	_ buildSecretReader = (*state.MemStore)(nil)
)

// BuildSecretChecks reports only names declared by the build, never the
// target of an alias, stored values, group names or storage errors.
func BuildSecretChecks(ctx context.Context, store Store, app state.App, scope string, options *api.DockerfileBuildOptions) []api.SourceConfigurationCheck {
	reader, _ := store.(buildSecretReader)
	return buildSecretChecks(ctx, reader, app, scope, options.SecretNames())
}

func buildSecretChecks(ctx context.Context, reader buildSecretReader, app state.App, scope string, keys []string) []api.SourceConfigurationCheck {
	if len(keys) == 0 {
		return nil
	}
	checks := make([]api.SourceConfigurationCheck, len(keys))
	for i, key := range keys {
		checks[i] = api.SourceConfigurationCheck{Kind: "build_secret", Key: key, Status: api.SourceConfigurationUnknown,
			NextAction: "Retry when build secret metadata is available."}
	}
	if reader == nil {
		return checks
	}
	scope = workflowScope(scope)
	secrets, err := reader.ListAppSecretsInScope(ctx, app.AccountID, app.ID, scope)
	if err != nil {
		return checks
	}
	intent, err := reader.AppEnvironmentSecretIntent(ctx, app.AccountID, app.ID, scope)
	if err != nil {
		return checks
	}
	snapshot := state.RuntimeAppValuesSnapshot{Secrets: secrets}
	var unresolved []int
	for i, key := range keys {
		_, missing, err := state.ResolveRuntimeSecretSources(snapshot, intent, []string{key})
		switch {
		case errors.Is(err, state.ErrRuntimeSecretReleaseOnly):
			checks[i].Status, checks[i].NextAction = "not_ready", "Use a secret available to builds for this key."
		case err != nil:
			continue
		case len(missing) == 0:
			checks[i].Status, checks[i].NextAction = "present", ""
		case intent.References[key] != "":
			// An explicit alias with a missing source shadows inheritance.
			markBuildSecretMissing(&checks[i])
		default:
			unresolved = append(unresolved, i)
		}
	}
	if len(unresolved) == 0 {
		return checks
	}
	inherited, err := inheritedBuildSecretKeys(ctx, reader, app, scope, secrets)
	if err != nil {
		return checks
	}
	for _, i := range unresolved {
		if inherited[checks[i].Key] {
			checks[i].Status, checks[i].NextAction = "present", ""
		} else {
			markBuildSecretMissing(&checks[i])
		}
	}
	return checks
}

func markBuildSecretMissing(check *api.SourceConfigurationCheck) {
	check.Status, check.NextAction = "missing", "Set this secret in the target scope with gregale env set --build-only."
}

// Use key metadata for the inheritance fallback. App links apply even
// without a project. PR previews never inherit the parent environment.
func inheritedBuildSecretKeys(ctx context.Context, reader buildSecretReader, app state.App, scope string, secrets []state.AppSecret) (map[string]bool, error) {
	keys := map[string]bool{}
	var env state.SecretGroupLinkTarget
	if app.ProjectID != "" && app.PreviewOfSlug == "" {
		slug := scope
		if slug == api.DefaultEnvScope {
			slug = "production"
		}
		env = state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetEnvironment, ProjectID: app.ProjectID, EnvironmentSlug: slug}
		rows, err := reader.ListProjectEnvironmentSecrets(ctx, app.AccountID, app.ProjectID, slug)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			return nil, err
		}
		for _, row := range rows {
			keys[row.Key] = true
		}
	}
	target := state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetApp, AppID: app.ID, Scope: scope}
	groups, err := reader.LinkedSecretGroupValues(ctx, app.AccountID, env, target)
	if err != nil {
		return nil, err
	}
	for _, row := range groups {
		keys[row.Key] = true
	}
	if len(keys) == 0 {
		return keys, nil
	}
	// As in state.inheritedProjectSecrets, an app's own variables and
	// secrets shadow both group and project values, even when suppressed.
	values, err := reader.ListAppEnvInScope(ctx, app.AccountID, app.ID, scope)
	if err != nil {
		return nil, err
	}
	for _, row := range values {
		delete(keys, row.Key)
	}
	for _, row := range secrets {
		delete(keys, row.Key)
	}
	return keys, nil
}

func checkBuildSecrets(ctx context.Context, store Store, p EnqueueParams, profile frameworkprofile.Profile) *api.Problem {
	// Only explicit options replace the app's saved build settings.
	if profile.DockerfileBuild != nil && len(profile.DockerfileBuild.SecretNames()) == 0 {
		return nil
	}
	if a := p.BuildSecretAdmission; a != nil && a.appID == p.AppID && a.scope == workflowScope(p.Scope) &&
		profile.DockerfileBuild != nil && slices.Equal(a.keys, profile.DockerfileBuild.SecretNames()) {
		return nil
	}
	unknown := buildSecretCheckUnavailable()
	reader, ok := store.(interface {
		AppByID(context.Context, string) (state.App, error)
	})
	if !ok {
		return unknown
	}
	app, err := reader.AppByID(ctx, p.AppID)
	if err != nil {
		return unknown
	}
	// With no frozen build options the worker uses the workload pinned
	// to this deployment. An empty environment manifest is also an override.
	if profile.DockerfileBuild == nil {
		if p.ReviewedSettings != nil {
			app, err = p.ReviewedSettings.ApplyTo(app)
		} else {
			app, err = state.ResolveAppForEnvironment(ctx, store, app, p.Scope)
		}
		if err != nil {
			return unknown
		}
	}
	_, problem := AdmitBuildSecrets(ctx, store, app, p.Scope, profile.EffectiveDockerfileBuild(app.Manifest.DockerfileBuild))
	return problem
}

func buildSecretCheckUnavailable() *api.Problem {
	return api.NewProblem(http.StatusServiceUnavailable, "build_secret_check_unavailable",
		"Could not check build secrets", "Retry when build secret metadata is available.")
}

// BuildSecretAdmission records the exact keys checked for a project service
// before the project reserves quota. The worker still resolves their values.
type BuildSecretAdmission struct {
	appID, scope string
	keys         []string
}

// AdmitBuildSecrets validates one service before a batch reservation.
func AdmitBuildSecrets(ctx context.Context, store Store, app state.App, scope string, options *api.DockerfileBuildOptions) (*BuildSecretAdmission, *api.Problem) {
	var unavailable []string
	for _, check := range BuildSecretChecks(ctx, store, app, scope, options) {
		switch check.Status {
		case "missing", "not_ready":
			unavailable = append(unavailable, check.Key)
		case api.SourceConfigurationUnknown:
			return nil, buildSecretCheckUnavailable()
		}
	}
	if len(unavailable) == 0 {
		return &BuildSecretAdmission{app.ID, workflowScope(scope), options.SecretNames()}, nil
	}
	return nil, api.NewProblem(http.StatusConflict, "build_secret_unavailable", "Build secrets unavailable",
		"Build secrets "+strings.Join(unavailable, ", ")+" are unavailable in scope "+workflowScope(scope)+". Check their references or add build-only keys with gregale env set --build-only.")
}
