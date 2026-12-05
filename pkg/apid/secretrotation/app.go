// adr: 20261205144951
package secretrotation

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// ForApp narrows an owner's report to the keys app reads in scope: its own
// secrets in that scope, the values of groups linked to it or to its project
// environment, and that environment's secrets (ADR-20261205144951 §4). It
// does not apply a release's explicit secret selection, so it may name a
// project key the release does not inherit; the result only warns.
func ForApp(ctx context.Context, store state.Store, app state.App, scope string, items []api.SecretRotationItem) ([]api.SecretRotationItem, error) {
	scope = state.SecretGroupAppScope(scope)
	environment, project := "", ""
	if app.ProjectID != "" && app.PreviewOfSlug == "" {
		environment = scope
		if state.IsProductionScope(scope) {
			environment = "production"
		}
		p, err := store.ProjectByID(ctx, app.ProjectID)
		if err != nil {
			return nil, fmt.Errorf("secret rotation: project of %s: %w", app.Slug, err)
		}
		project = p.Slug
	}
	linked, err := linkedGroupKeys(ctx, store, app, scope, project, environment)
	if err != nil {
		return nil, err
	}
	out := make([]api.SecretRotationItem, 0)
	for _, item := range items {
		switch item.Kind {
		case state.SecretRotationTargetApp:
			if item.App != app.Slug || state.SecretGroupAppScope(item.Scope) != scope {
				continue
			}
		case state.SecretRotationTargetGroup:
			if !linked[item.Group+"\x00"+item.Key] {
				continue
			}
		case state.SecretRotationTargetProjectEnvironment:
			if project == "" || item.Project != project || item.Environment != environment {
				continue
			}
		default:
			continue
		}
		out = append(out, item)
	}
	return out, nil
}

func linkedGroupKeys(ctx context.Context, store state.Store, app state.App, scope, project, environment string) (map[string]bool, error) {
	links, ok := store.(state.SecretGroupLinkStore)
	if !ok {
		return nil, nil
	}
	var envTarget state.SecretGroupLinkTarget
	if project != "" {
		envTarget = state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetEnvironment, ProjectID: app.ProjectID, EnvironmentSlug: environment}
	}
	appTarget := state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetApp, AppID: app.ID, Scope: scope}
	values, err := links.LinkedSecretGroupValues(ctx, app.AccountID, envTarget, appTarget)
	if err != nil {
		return nil, fmt.Errorf("secret rotation: linked groups of %s: %w", app.Slug, err)
	}
	out := make(map[string]bool, len(values))
	for _, v := range values {
		out[v.Group+"\x00"+v.Key] = true
	}
	return out, nil
}

// EvaluateApp is ForApp(Evaluate(...)) without reading the rest of the
// owner's secrets: only app's secrets, the groups linked to it in scope and
// its project environment's secrets. The CLI reads it after every deploy and
// env list, so its cost must not grow with the owner's other apps.
func EvaluateApp(ctx context.Context, store state.Store, app state.App, scope string, now time.Time) ([]api.SecretRotationItem, error) {
	policyStore, ok := store.(state.SecretRotationPolicyStore)
	if !ok {
		return nil, nil
	}
	policies, err := policyStore.ListSecretRotationPolicies(ctx, app.AccountID)
	if err != nil || len(policies) == 0 {
		return nil, err
	}
	e := newEvaluation(policies, now)
	scope = state.SecretGroupAppScope(scope)
	if e.covers(state.SecretRotationTargetApp, app.ID) {
		rows, err := store.ListAllAppSecrets(ctx, app.AccountID, app.ID)
		if err != nil {
			return nil, fmt.Errorf("secret rotation: secrets of %s: %w", app.Slug, err)
		}
		for _, row := range rows {
			if state.SecretGroupAppScope(row.Scope) != scope || row.ManagedPostgresBindingID != "" || row.ManagedCredentialRef != "" ||
				row.ManagedObjectStorageCredentialID != "" {
				continue
			}
			e.add(state.SecretRotationTargetApp, app.ID, scope, api.SecretRotationTarget{App: app.Slug, Scope: row.Scope, Key: row.Key},
				row.ValueChangedAt, row.UpdatedAt)
		}
	}
	environment, project := "", ""
	if app.ProjectID != "" && app.PreviewOfSlug == "" {
		environment = scope
		if state.IsProductionScope(scope) {
			environment = "production"
		}
		p, err := store.ProjectByID(ctx, app.ProjectID)
		if err != nil {
			return nil, fmt.Errorf("secret rotation: project of %s: %w", app.Slug, err)
		}
		project = p.Slug
	}
	if err := e.linkedGroupValues(ctx, store, app, scope, project, environment); err != nil {
		return nil, err
	}
	if secrets, ok := store.(state.ProjectEnvironmentSecretStore); ok && project != "" &&
		e.covers(state.SecretRotationTargetProjectEnvironment, app.ProjectID) {
		rows, err := secrets.ListProjectEnvironmentSecrets(ctx, app.AccountID, app.ProjectID, environment)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			return nil, fmt.Errorf("secret rotation: secrets of %s/%s: %w", project, environment, err)
		}
		for _, row := range rows {
			e.add(state.SecretRotationTargetProjectEnvironment, app.ProjectID, environment,
				api.SecretRotationTarget{Project: project, Environment: environment, Key: row.Key}, row.ValueChangedAt, row.UpdatedAt)
		}
	}
	sort.SliceStable(e.items, func(i, j int) bool { return e.items[i].DueAt < e.items[j].DueAt })
	return e.items, nil
}

// linkedGroupValues adds the values of the groups linked to app in scope or
// to its project environment.
func (e *evaluation) linkedGroupValues(ctx context.Context, store state.Store, app state.App, scope, project, environment string) error {
	groups, ok := store.(state.SecretGroupStore)
	if !ok || e.defaultDays == 0 && !e.anyTarget(state.SecretRotationTargetGroup) {
		return nil
	}
	linked, err := linkedGroupKeys(ctx, store, app, scope, project, environment)
	if err != nil || len(linked) == 0 {
		return err
	}
	list, err := groups.ListSecretGroups(ctx, app.AccountID)
	if err != nil {
		return fmt.Errorf("secret rotation: list secret groups: %w", err)
	}
	for _, group := range list {
		if !e.covers(state.SecretRotationTargetGroup, group.ID) || !linkedGroup(linked, group.Name) {
			continue
		}
		values, err := groups.ListSecretGroupValues(ctx, app.AccountID, group.Name)
		if err != nil {
			return fmt.Errorf("secret rotation: list group %s: %w", group.Name, err)
		}
		for _, v := range values {
			if linked[group.Name+"\x00"+v.Key] {
				e.add(state.SecretRotationTargetGroup, group.ID, "", api.SecretRotationTarget{Group: group.Name, Key: v.Key}, v.ValueChangedAt, v.UpdatedAt)
			}
		}
	}
	return nil
}

func linkedGroup(linked map[string]bool, name string) bool {
	for k := range linked {
		if strings.HasPrefix(k, name+"\x00") {
			return true
		}
	}
	return false
}

// AppReport serves GET /v1/apps/{slug}/secrets/rotation?scope=: the keys
// with a policy that app reads in scope. The caller has loaded app.
func (s Service) AppReport(w http.ResponseWriter, r *http.Request, app state.App) {
	items, err := EvaluateApp(r.Context(), s.Host.Store(), app, r.URL.Query().Get("scope"), time.Now().UTC())
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not build the rotation report"))
		return
	}
	out := api.SecretRotationReportResponse{Items: append(make([]api.SecretRotationItem, 0, len(items)), items...)}
	for _, item := range items {
		switch item.Status {
		case api.SecretRotationStatusOverdue:
			out.Overdue++
		case api.SecretRotationStatusDueSoon:
			out.DueSoon++
		}
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}
