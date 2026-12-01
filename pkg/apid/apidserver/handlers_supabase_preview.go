package apidserver

import (
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apisupabase"
	"github.com/onebox-faas/faas/pkg/state"
)

func isSupabaseBindingPreview(app state.App) bool {
	return state.IsPRPreviewApp(app) && app.OrgID == "" && app.PreviewPrState == "open" &&
		app.PreviewExpiresAt != nil && app.PreviewExpiresAt.After(time.Now())
}

func (s *server) supabasePreviewProductionRef(r *http.Request, app state.App) (state.App, string, *api.Problem) {
	ctx := r.Context()
	parent, err := s.store.AppBySlug(ctx, app.PreviewOfSlug)
	if err != nil || parent.Status == state.AppDeleted || parent.OrgID != "" ||
		parent.AccountID != app.AccountID || parent.PreviewOfSlug != "" || parent.ProjectID != app.ProjectID {
		return parent, "", supabasePreviewProblem("supabase_parent_unavailable", "Production configuration unavailable",
			"Could not confirm the preview's production app")
	}
	prodScope := api.DefaultEnvScope
	if parent.ProjectID != "" {
		var problem *api.Problem
		prodScope, problem = s.appValueScope(ctx, parent, "production")
		if problem != nil {
			return parent, "", problem
		}
	}
	current, err := s.envExecPlainValues(ctx, parent, prodScope)
	if err != nil {
		return parent, "", api.ErrCapacity("could not read production configuration")
	}

	// Fail closed if production was never configured, uses a custom URL,
	// or a sealed variable takes precedence over the readable binding.
	prodRef := apisupabase.CloudProjectRef(current["SUPABASE_URL"])
	for _, layer := range []string{api.DefaultEnvScope, prodScope} {
		secrets, err := s.store.ListAppSecretsInScope(ctx, parent.AccountID, parent.ID, layer)
		if err != nil {
			return parent, "", api.ErrCapacity("could not check production configuration")
		}
		for _, secret := range secrets {
			if secret.Key == "SUPABASE_URL" {
				prodRef = ""
			}
		}
	}
	if prodRef == "" {
		return parent, "", supabasePreviewProblem("supabase_production_unknown", "Production project not identified",
			"The production app needs a readable canonical SUPABASE_URL. No preview configuration was changed.")
	}

	return parent, prodRef, nil
}

// checkSupabasePreviewBinding is a precondition of the existing atomic
// environment batch. App identity, revision CAS, quota and audit are still
// enforced by the standard configuration path.
func (s *server) checkSupabasePreviewBinding(r *http.Request, app state.App, scope string, request api.EnvBatchRequest) *api.Problem {
	value, supplied := request.Values[apisupabase.BindingKey]
	if !supplied {
		return nil
	}
	if !isSupabaseBindingPreview(app) || scope != api.DefaultEnvScope || request.ExpectedAppID != app.ID ||
		len(request.Values) != 1 || len(request.Delete) != 0 {
		return supabasePreviewProblem("supabase_preview_unavailable", "Preview binding unavailable",
			"Save this binding on one open pull-request preview in a personal workspace")
	}
	ctx := r.Context()
	parent, prodRef, problem := s.supabasePreviewProductionRef(r, app)
	if problem != nil {
		return problem
	}

	// Check the observed production reference even though the caller already
	// confirmed a different staging reference in the form.
	target, ok := apisupabase.ReadTarget(value)
	if !ok {
		return api.ErrValidation("provide distinct canonical staging and production refs and an sb_publishable_ key")
	}
	if target.ProjectRef == prodRef {
		return supabasePreviewProblem("supabase_target_is_production", "Production project blocked",
			"Use a different disposable Supabase project or branch")
	}
	if target.ProductionRef != prodRef || target.PRNumber != app.PreviewPrNumber {
		return supabasePreviewProblem("supabase_preview_changed", "Preview selection changed",
			"Check the pull request and configured production project before saving again")
	}
	// Refuse existing shared or sealed bindings that could shadow the
	// preview-local, non-secret value when the preview starts or reopens.
	shared, err := s.store.ListAppEnvInScope(ctx, parent.AccountID, parent.ID, api.PreviewEnvScope)
	if err != nil {
		return api.ErrCapacity("could not check inherited preview configuration")
	}
	for _, row := range shared {
		if row.Key == apisupabase.BindingKey {
			return supabasePreviewShadowed()
		}
	}
	for _, layer := range []struct{ appID, scope string }{{parent.ID, api.PreviewEnvScope}, {app.ID, api.DefaultEnvScope}} {
		rows, err := s.store.ListAppSecretsInScope(ctx, app.AccountID, layer.appID, layer.scope)
		if err != nil {
			return api.ErrCapacity("could not check preview configuration")
		}
		for _, row := range rows {
			if row.Key == apisupabase.BindingKey {
				return supabasePreviewShadowed()
			}
		}
	}
	return nil
}

func supabasePreviewProblem(code, title, detail string) *api.Problem {
	return api.NewProblem(http.StatusConflict, code, title, detail)
}

func supabasePreviewShadowed() *api.Problem {
	return supabasePreviewProblem("supabase_preview_shadowed", "Preview configuration conflicts",
		"Remove the shared or sealed SUPABASE_PREVIEW_TARGET before using this per-preview binding")
}

func singleSupabaseBindingWriteProblem(key string) *api.Problem {
	if key != apisupabase.BindingKey {
		return nil
	}
	return supabasePreviewProblem("supabase_preview_binding_path", "Use the preview binding flow",
		"SUPABASE_PREVIEW_TARGET must be saved as checked non-secret preview configuration")
}

// Only the reviewed preview history can advertise that protected saves are
// supported. An older server does not send this marker, so the console
// cannot accidentally save via an otherwise unguarded generic batch.
func (s *server) setSupabasePreviewCapabilityHeaders(w http.ResponseWriter, r *http.Request, app state.App) {
	if !isSupabaseBindingPreview(app) {
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Gregale-Supabase-Preview-Binding", "v1")
	if _, ref, problem := s.supabasePreviewProductionRef(r, app); problem == nil {
		w.Header().Set("X-Gregale-Supabase-Production-Ref", ref)
	}
}
