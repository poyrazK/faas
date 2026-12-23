package tenantplans

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// featureStore is what the feature handlers read and write: the catalog,
// and the plans that name its keys.
type featureStore interface {
	state.PlatformTenantFeatureStore
	state.PlatformTenantPlanStore
}

// features returns the store, or writes the problem.
func (s *Service) features(w http.ResponseWriter, acct state.Account) (featureStore, bool) {
	if !s.Host.TenantsAllowed(w, acct) {
		return nil, false
	}
	base := s.Host.Store()
	features, ok := base.(state.PlatformTenantFeatureStore)
	plans, okPlans := base.(state.PlatformTenantPlanStore)
	if !ok || !okPlans {
		api.WriteProblem(w, api.ErrInternal("tenant plan features are unavailable"))
		return nil, false
	}
	return struct {
		state.PlatformTenantFeatureStore
		state.PlatformTenantPlanStore
	}{features, plans}, true
}

// featureProblem maps a feature store error; missing names what was not
// found.
func featureProblem(err error, missing string) *api.Problem {
	switch {
	case errors.Is(err, state.ErrNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", missing)
	case errors.Is(err, state.ErrPlatformTenantFeatureUnknown):
		return unknownFeatureProblem(err)
	case errors.Is(err, state.ErrPlatformTenantFeatureLimit):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Too many features",
			fmt.Sprintf("an account keeps at most %d features", api.PlatformTenantFeaturesMax)).
			WithLimit(int64(api.PlatformTenantFeaturesMax), int64(api.PlatformTenantFeaturesMax))
	case errors.Is(err, state.ErrPlatformTenantFeatureRouteLimit):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Too many feature routes",
			fmt.Sprintf("an app keeps at most %d feature routes", api.PlatformTenantFeatureRoutesPerAppMax)).
			WithLimit(int64(api.PlatformTenantFeatureRoutesPerAppMax), int64(api.PlatformTenantFeatureRoutesPerAppMax))
	case errors.Is(err, state.ErrInvalidArgument):
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Invalid feature", featureDetail(err))
	}
	return api.ErrInternal("could not store the feature change")
}

func unknownFeatureProblem(err error) *api.Problem {
	return api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Unknown feature",
		"not in the account's feature catalog: "+strings.TrimPrefix(err.Error(), state.ErrPlatformTenantFeatureUnknown.Error()+": "))
}

func featureDetail(err error) string {
	return strings.ReplaceAll(err.Error(), state.ErrInvalidArgument.Error()+": ", "")
}

func badBody(w http.ResponseWriter, err error) {
	api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
}

func featureResponse(f state.PlatformTenantFeature, plans []state.PlatformTenantPlan) api.PlatformTenantFeatureResponse {
	return api.PlatformTenantFeatureResponse{Key: f.Key, Name: f.Name, Plans: plansNaming(plans, f.Key), CreatedAt: f.CreatedAt, UpdatedAt: f.UpdatedAt}
}

func plansNaming(plans []state.PlatformTenantPlan, key string) []string {
	out := []string{}
	for _, p := range plans {
		if slices.Contains(p.Features, key) {
			out = append(out, p.Name)
		}
	}
	return out
}

// ListFeatures lists the account's feature catalog.
func (s *Service) ListFeatures(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.features(w, acct)
	if !ok {
		return
	}
	list, err := store.ListPlatformTenantFeatures(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not list features"))
		return
	}
	plans, err := store.ListPlatformTenantPlans(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not list tenant plans"))
		return
	}
	out := api.PlatformTenantFeatureListResponse{Features: make([]api.PlatformTenantFeatureResponse, 0, len(list))}
	for _, f := range list {
		out.Features = append(out.Features, featureResponse(f, plans))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// CreateFeature adds a feature to the catalog.
func (s *Service) CreateFeature(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.features(w, acct)
	if !ok {
		return
	}
	var req api.CreatePlatformTenantFeatureRequest
	if err := httpkit.DecodeJSON(r, &req); err != nil {
		badBody(w, err)
		return
	}
	created, err := store.CreatePlatformTenantFeature(r.Context(), state.PlatformTenantFeature{AccountID: acct.ID,
		Key: strings.TrimSpace(req.Key), Name: strings.TrimSpace(req.Name)})
	if errors.Is(err, state.ErrConflict) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Feature key taken", "the catalog already has a feature with this key"))
		return
	}
	if err != nil {
		api.WriteProblem(w, featureProblem(err, "no such account"))
		return
	}
	s.Host.Audit(r.Context(), "platform_tenant_feature.created", acct.ID, map[string]any{"feature": created.Key, "name": created.Name})
	httpkit.WriteJSON(w, http.StatusCreated, featureResponse(created, nil))
}

// RenameFeature changes a feature's display name.
func (s *Service) RenameFeature(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.features(w, acct)
	if !ok {
		return
	}
	var req api.RenamePlatformTenantFeatureRequest
	if err := httpkit.DecodeJSON(r, &req); err != nil {
		badBody(w, err)
		return
	}
	plans, err := store.ListPlatformTenantPlans(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not list tenant plans"))
		return
	}
	renamed, err := store.RenamePlatformTenantFeature(r.Context(), acct.ID, r.PathValue("key"), strings.TrimSpace(req.Name))
	if err != nil {
		api.WriteProblem(w, featureProblem(err, "no such feature"))
		return
	}
	s.Host.Audit(r.Context(), "platform_tenant_feature.renamed", acct.ID, map[string]any{"feature": renamed.Key, "name": renamed.Name})
	httpkit.WriteJSON(w, http.StatusOK, featureResponse(renamed, plans))
}

// DeleteFeature deletes a feature nothing names, and its grants.
func (s *Service) DeleteFeature(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.features(w, acct)
	if !ok {
		return
	}
	key := r.PathValue("key")
	err := store.DeletePlatformTenantFeature(r.Context(), acct.ID, key)
	if errors.Is(err, state.ErrPlatformTenantFeatureInUse) {
		api.WriteProblem(w, inUseProblem(r.Context(), store, acct.ID, key))
		return
	}
	if err != nil {
		api.WriteProblem(w, featureProblem(err, "no such feature"))
		return
	}
	s.Host.Audit(r.Context(), "platform_tenant_feature.deleted", acct.ID, map[string]any{"feature": key})
	w.WriteHeader(http.StatusNoContent)
}

// inUseProblem says what still names the feature. A deleted app keeps its
// routes while it can be restored, so it can hold one too.
func inUseProblem(ctx context.Context, store featureStore, accountID, key string) *api.Problem {
	detail := "feature routes still need this feature; delete them first. A deleted app keeps its routes until it is purged"
	if plans, err := store.ListPlatformTenantPlans(ctx, accountID); err == nil {
		if named := plansNaming(plans, key); len(named) > 0 {
			detail = "tenant plans still include this feature (" + strings.Join(named, ", ") + "); remove it from them and from any feature routes first"
		}
	}
	return api.NewProblem(http.StatusConflict, api.CodePlatformTenantFeatureInUse, "Feature in use", detail)
}

func featureRouteResponse(r state.PlatformTenantFeatureRoute) api.PlatformTenantFeatureRouteResponse {
	return api.PlatformTenantFeatureRouteResponse{ID: r.ID, Method: r.Method, Path: r.Path, Feature: r.FeatureKey, CreatedAt: r.CreatedAt}
}

// ListFeatureRoutes lists an app's feature routes.
func (s *Service) ListFeatureRoutes(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.features(w, acct)
	if !ok {
		return
	}
	app, ok := s.Host.LoadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	routes, err := store.ListPlatformTenantFeatureRoutes(r.Context(), app.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not list feature routes"))
		return
	}
	out := api.PlatformTenantFeatureRouteListResponse{Routes: make([]api.PlatformTenantFeatureRouteResponse, 0, len(routes))}
	for _, route := range routes {
		out.Routes = append(out.Routes, featureRouteResponse(route))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// CreateFeatureRoute makes an app's requests on a path need a feature, and
// says what still lets customers past it (ADR-20261221215854 §2, §5).
func (s *Service) CreateFeatureRoute(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.features(w, acct)
	if !ok {
		return
	}
	app, ok := s.Host.LoadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	var req api.CreatePlatformTenantFeatureRouteRequest
	if err := httpkit.DecodeJSON(r, &req); err != nil {
		badBody(w, err)
		return
	}
	plans, err := store.ListPlatformTenantPlans(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not list tenant plans"))
		return
	}
	route, err := store.CreatePlatformTenantFeatureRoute(r.Context(), state.PlatformTenantFeatureRoute{AccountID: acct.ID, AppID: app.ID,
		Method: strings.ToUpper(strings.TrimSpace(req.Method)), Path: strings.TrimSpace(req.Path), FeatureKey: strings.TrimSpace(req.Feature)})
	if errors.Is(err, state.ErrConflict) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Feature route exists", "this app already needs the feature on this method and path"))
		return
	}
	if err != nil {
		api.WriteProblem(w, featureProblem(err, "no such app"))
		return
	}
	s.Host.Audit(r.Context(), "platform_tenant_feature.route_created", acct.ID, map[string]any{"app_id": app.ID, "route_id": route.ID,
		"method": route.Method, "path": route.Path, "feature": route.FeatureKey})
	httpkit.WriteJSON(w, http.StatusCreated, newRouteResponse(route, plans, app.PlatformTenantRequired))
}

func newRouteResponse(route state.PlatformTenantFeatureRoute, plans []state.PlatformTenantPlan, tenantRequired bool) api.CreatePlatformTenantFeatureRouteResponse {
	out := api.CreatePlatformTenantFeatureRouteResponse{Route: featureRouteResponse(route), UnrestrictedPlans: []string{}, Warnings: []string{}}
	for _, p := range plans {
		if p.Features == nil {
			out.UnrestrictedPlans = append(out.UnrestrictedPlans, p.Name)
		}
	}
	if len(out.UnrestrictedPlans) > 0 {
		out.Warnings = append(out.Warnings, "customers on plans without a feature list have every feature: "+strings.Join(out.UnrestrictedPlans, ", "))
	}
	if !tenantRequired {
		out.Warnings = append(out.Warnings, "this app also takes requests without a verified customer, and a feature route does not refuse those; set platform_tenant_required to require one")
	}
	return out
}

// DeleteFeatureRoute deletes a feature route.
func (s *Service) DeleteFeatureRoute(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.features(w, acct)
	if !ok {
		return
	}
	app, ok := s.Host.LoadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	routeID := r.PathValue("route_id")
	if err := store.DeletePlatformTenantFeatureRoute(r.Context(), acct.ID, app.ID, routeID); err != nil {
		api.WriteProblem(w, featureProblem(err, "no such feature route"))
		return
	}
	s.Host.Audit(r.Context(), "platform_tenant_feature.route_deleted", acct.ID, map[string]any{"app_id": app.ID, "route_id": routeID})
	w.WriteHeader(http.StatusNoContent)
}

// GetTenantFeatures says which features a customer has now and why
// (ADR-20261221215854 §6).
func (s *Service) GetTenantFeatures(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.features(w, acct)
	if !ok {
		return
	}
	tenant, ok := s.Host.TenantByPath(w, r, acct)
	if !ok {
		return
	}
	now := time.Now()
	have, err := store.PlatformTenantFeaturesAt(r.Context(), tenant.ID, now)
	if err != nil {
		api.WriteProblem(w, featureProblem(err, "no such platform tenant"))
		return
	}
	catalog, err := store.ListPlatformTenantFeatures(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not list features"))
		return
	}
	grants, err := store.ListPlatformTenantFeatureGrants(r.Context(), acct.ID, tenant.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not list feature grants"))
		return
	}
	out := api.PlatformTenantFeaturesResponse{TenantID: tenant.ID, Restricted: have.Restricted, Features: featureAccess(catalog, have),
		Grants: make([]api.PlatformTenantFeatureGrantResponse, 0, len(grants)), NextChangeAt: have.NextChange}
	for _, g := range grants {
		out.Grants = append(out.Grants, grantResponse(g, now))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func featureAccess(catalog []state.PlatformTenantFeature, have state.PlatformTenantEffectiveFeatures) []api.PlatformTenantFeatureAccess {
	out := make([]api.PlatformTenantFeatureAccess, 0, len(catalog))
	for _, f := range catalog {
		a := api.PlatformTenantFeatureAccess{Key: f.Key, Name: f.Name, Allowed: have.Has(f.Key)}
		switch {
		case !have.Restricted:
			a.Source = api.PlatformTenantFeatureUnrestricted
		case slices.Contains(have.Plan, f.Key):
			a.Source = api.PlatformTenantFeatureFromPlan
		case a.Allowed:
			a.Source = api.PlatformTenantFeatureFromGrant
		}
		out = append(out, a)
	}
	return out
}

// SelfFeatures answers GET /v1/platform-tenant-self/features.
func (s *Service) SelfFeatures(w http.ResponseWriter, r *http.Request, acct state.Account) {
	tenant, ok := s.selfTenant(w, r, acct)
	if !ok {
		return
	}
	store, ok := s.features(w, acct)
	if !ok {
		return
	}
	have, err := store.PlatformTenantFeaturesAt(r.Context(), tenant.ID, time.Now())
	if err != nil {
		api.WriteProblem(w, featureProblem(err, "no such platform tenant"))
		return
	}
	catalog, err := store.ListPlatformTenantFeatures(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not list features"))
		return
	}
	view, err := s.loadSelfServe(r.Context(), acct.ID, tenant)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not load the tenant's plan"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpkit.WriteJSON(w, http.StatusOK, api.PlatformTenantSelfFeaturesResponse{TenantID: tenant.ID, Restricted: have.Restricted,
		Features: view.visibleFeatures(featureAccess(catalog, have)), NextChangeAt: have.NextChange})
}

// visibleFeatures leaves out the features the tenant neither has nor can get
// by changing its plan: their names are the owner's business.
func (v selfServe) visibleFeatures(all []api.PlatformTenantFeatureAccess) []api.PlatformTenantFeatureAccess {
	return slices.DeleteFunc(all, func(f api.PlatformTenantFeatureAccess) bool {
		return !f.Allowed && (!v.canChange || !slices.ContainsFunc(v.offered, func(p state.PlatformTenantPlan) bool {
			return planIncludes(p, []string{f.Key})
		}))
	})
}

func grantResponse(g state.PlatformTenantFeatureGrant, now time.Time) api.PlatformTenantFeatureGrantResponse {
	return api.PlatformTenantFeatureGrantResponse{Feature: g.FeatureKey, GrantedBy: g.GrantedBy,
		Active: g.ExpiresAt == nil || g.ExpiresAt.After(now), ExpiresAt: g.ExpiresAt, CreatedAt: g.CreatedAt}
}

// GrantFeature gives a customer a feature outside its plan
// (ADR-20261221215854 §4).
func (s *Service) GrantFeature(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.features(w, acct)
	if !ok {
		return
	}
	tenant, ok := s.Host.TenantByPath(w, r, acct)
	if !ok {
		return
	}
	var req api.GrantPlatformTenantFeatureRequest
	if err := httpkit.DecodeJSON(r, &req); err != nil {
		badBody(w, err)
		return
	}
	now := time.Now()
	if req.ExpiresAt != nil && !req.ExpiresAt.After(now) {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Invalid feature grant", "expires_at must be in the future"))
		return
	}
	fields := map[string]any{"tenant_id": tenant.ID, "feature": r.PathValue("key"), "expires_at": req.ExpiresAt}
	grant, err := store.GrantPlatformTenantFeature(r.Context(), state.PlatformTenantFeatureGrant{AccountID: acct.ID, TenantID: tenant.ID,
		FeatureKey: r.PathValue("key"), GrantedBy: s.Host.Actor(r, acct.ID, fields), ExpiresAt: req.ExpiresAt})
	if err != nil {
		api.WriteProblem(w, featureProblem(err, "no such platform tenant"))
		return
	}
	s.Host.Audit(r.Context(), "platform_tenant_feature.granted", acct.ID, fields)
	httpkit.WriteJSON(w, http.StatusOK, grantResponse(grant, now))
}

// RevokeFeature removes a customer's grant.
func (s *Service) RevokeFeature(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.features(w, acct)
	if !ok {
		return
	}
	tenant, ok := s.Host.TenantByPath(w, r, acct)
	if !ok {
		return
	}
	key := r.PathValue("key")
	if err := store.RevokePlatformTenantFeature(r.Context(), acct.ID, tenant.ID, key); err != nil {
		api.WriteProblem(w, featureProblem(err, "this customer has no grant of the feature"))
		return
	}
	fields := map[string]any{"tenant_id": tenant.ID, "feature": key}
	s.Host.Actor(r, acct.ID, fields)
	s.Host.Audit(r.Context(), "platform_tenant_feature.revoked", acct.ID, fields)
	w.WriteHeader(http.StatusNoContent)
}
