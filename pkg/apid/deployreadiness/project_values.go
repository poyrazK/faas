package deployreadiness

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Project values remain available when a paired release replaces app-owned
// values. Read the project layer independently so removing an override exposes
// the inherited key, just as it does when the guest boots.
func loadProjectRuntimeKeys(ctx context.Context, r *report, store Reader, account string, app state.App, baseline state.ProjectReleaseSet, environment string, keys map[string]bool) bool {
	scope := environment
	if scope == "" {
		scope = state.DefaultEnvScope
	}
	if app.ProjectID == "" || app.PreviewOfSlug != "" {
		return loadAppSecretGroupKeys(ctx, r, store, account, app, baseline, scope, keys)
	}
	if state.IsProductionScope(environment) {
		environment = "production"
	}
	if err := loadProjectConfigurationKeys(ctx, r, store, account, app, environment, keys); err != nil {
		return projectRuntimeKeysUnavailable(r, app)
	}
	grants, err := projectRuntimeSecretGrants(ctx, r, store, app, baseline, environment)
	if err != nil {
		return projectRuntimeKeysUnavailable(r, app)
	}
	var selection map[string]string
	if len(grants) > 0 && json.Unmarshal(grants, &selection) != nil {
		return projectRuntimeKeysUnavailable(r, app)
	}
	r.identities["secret_grants:"+app.WorkloadName] = grants
	if selection != nil {
		return true // An explicit secret selection never inherits project secrets.
	}
	if err := loadProjectSecretKeys(ctx, r, store, account, app, environment, keys); err != nil {
		return projectRuntimeKeysUnavailable(r, app)
	}
	envTarget := state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetEnvironment, ProjectID: app.ProjectID, EnvironmentSlug: environment}
	if err := loadSecretGroupKeys(ctx, r, store, account, app, envTarget, scope, keys); err != nil {
		return projectRuntimeKeysUnavailable(r, app)
	}
	return true
}

// loadAppSecretGroupKeys covers an app outside a project environment: only
// groups linked to the app and scope reach it, and an explicit secret
// selection still inherits nothing (ADR-20261130214124).
func loadAppSecretGroupKeys(ctx context.Context, r *report, store Reader, account string, app state.App, baseline state.ProjectReleaseSet, scope string, keys map[string]bool) bool {
	if app.ID == "" {
		return true
	}
	if _, ok := store.(state.SecretGroupLinkStore); !ok {
		return true
	}
	grants, err := projectRuntimeSecretGrants(ctx, r, store, app, baseline, scope)
	var selection map[string]string
	if err != nil || (len(grants) > 0 && json.Unmarshal(grants, &selection) != nil) {
		return projectRuntimeKeysUnavailable(r, app)
	}
	if selection != nil {
		return true
	}
	if err := loadSecretGroupKeys(ctx, r, store, account, app, state.SecretGroupLinkTarget{}, scope, keys); err != nil {
		return projectRuntimeKeysUnavailable(r, app)
	}
	return true
}

// loadSecretGroupKeys adds the keys of groups linked to the project
// environment or to the app and scope (ADR-20261130214124). A store without
// secret groups has none.
func loadSecretGroupKeys(ctx context.Context, r *report, store Reader, account string, app state.App, environment state.SecretGroupLinkTarget, scope string, keys map[string]bool) error {
	reader, ok := store.(state.SecretGroupLinkStore)
	if !ok {
		return nil
	}
	var own state.SecretGroupLinkTarget
	if app.ID != "" {
		own = state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetApp, AppID: app.ID, Scope: scope}
	}
	values, err := reader.LinkedSecretGroupValues(ctx, account, environment, own)
	if err != nil || len(values) == 0 {
		return err
	}
	type logicalSecret struct {
		Group     string
		Version   int64
		ValueHash string
	}
	logical := make(map[string]logicalSecret, len(values))
	for _, value := range values {
		keys[value.Key] = true
		logical[value.Layer+":"+value.Key] = logicalSecret{value.Group, value.SecretVersion, value.ValueHash}
	}
	r.identities["secret_groups:"+app.WorkloadName] = logical
	return nil
}

func loadProjectConfigurationKeys(ctx context.Context, r *report, store Reader, account string, app state.App, environment string, keys map[string]bool) error {
	reader, ok := store.(interface {
		ProjectEnvironmentConfigLatest(context.Context, string, string, string) (state.ProjectEnvironmentConfig, error)
	})
	if !ok {
		return state.ErrConflict
	}
	config, err := reader.ProjectEnvironmentConfigLatest(ctx, account, app.ProjectID, environment)
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	variables, err := api.ProjectEnvironmentConfigEnv(config.Values)
	if err != nil {
		return err
	}
	r.identities["project_config:"+app.WorkloadName] = config.ConfigHash
	for key := range variables {
		keys[key] = true
	}
	return nil
}

func loadProjectSecretKeys(ctx context.Context, r *report, store Reader, account string, app state.App, environment string, keys map[string]bool) error {
	reader, ok := store.(state.ProjectEnvironmentSecretStore)
	if !ok {
		return state.ErrConflict
	}
	secrets, err := reader.ListProjectEnvironmentSecrets(ctx, account, app.ProjectID, environment)
	if err != nil {
		return err
	}
	type logicalSecret struct {
		Version   int64
		ValueHash string
	}
	logical := make(map[string]logicalSecret, len(secrets))
	for _, secret := range secrets {
		keys[secret.Key] = true
		logical[secret.Key] = logicalSecret{secret.SecretVersion, secret.ValueHash}
	}
	r.identities["project_secrets:"+app.WorkloadName] = logical
	return nil
}

func projectRuntimeSecretGrants(ctx context.Context, r *report, store Reader, app state.App, baseline state.ProjectReleaseSet, environment string) (json.RawMessage, error) {
	for _, member := range baseline.Members {
		if member.AppID == app.ID {
			grants, _ := r.identities["secret_grants:"+app.WorkloadName].(json.RawMessage)
			return grants, nil
		}
	}
	reader, ok := store.(interface {
		LiveDeploymentForScope(context.Context, string, string) (state.Deployment, error)
	})
	if !ok || app.ID == "" {
		return nil, nil
	}
	deployment, err := reader.LiveDeploymentForScope(ctx, app.ID, environment)
	if errors.Is(err, state.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return deployment.OverrideEnvSecrets, nil
}

func projectRuntimeKeysUnavailable(r *report, app state.App) bool {
	r.add("runtime_inputs_unavailable", "unknown", app.WorkloadName, "Inherited project configuration or secret metadata could not be read.", "Retry when project environment metadata is available.")
	return false
}
