// adr: 20261205144951
package secretrotation

import (
	"context"
	"fmt"
	"net/http"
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

// AppReport serves GET /v1/apps/{slug}/secrets/rotation?scope=: the keys
// with a policy that app reads in scope. The caller has loaded app.
func (s Service) AppReport(w http.ResponseWriter, r *http.Request, app state.App) {
	store := s.Host.Store()
	items, err := Evaluate(r.Context(), store, app.AccountID, time.Now().UTC(), nil)
	if err == nil {
		items, err = ForApp(r.Context(), store, app, r.URL.Query().Get("scope"), items)
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not build the rotation report"))
		return
	}
	out := api.SecretRotationReportResponse{Items: items}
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
