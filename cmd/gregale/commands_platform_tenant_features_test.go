package main_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261221215854 — the feature verbs, and --features on a plan: a
// list, none and any mean different things, and plan-update keeps the list.
func TestCmdPlatformTenantFeatures(t *testing.T) {
	t.Setenv("FAAS_API_MONETIZATION_ENABLED", "1")
	existing := api.PlatformTenantPlanResponse{ID: "p1", Name: "pro", Currency: "USD", Features: []string{"exports"}}
	var plan api.PlatformTenantPlanRequest
	var route api.CreatePlatformTenantFeatureRouteRequest
	var grant api.GrantPlatformTenantFeatureRequest
	var calls []string
	stdout := withConsumersTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		call := r.Method + " " + r.URL.Path
		calls = append(calls, call)
		switch call {
		case "GET /v1/account/platform-tenant-plans":
			_ = json.NewEncoder(w).Encode(api.PlatformTenantPlanListResponse{Plans: []api.PlatformTenantPlanResponse{existing}})
		case "PUT /v1/account/platform-tenant-plans/p1":
			plan = api.PlatformTenantPlanRequest{}
			_ = json.NewDecoder(r.Body).Decode(&plan)
			_ = json.NewEncoder(w).Encode(existing)
		case "POST /v1/apps/shop/tenant-feature-routes":
			_ = json.NewDecoder(r.Body).Decode(&route)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(api.CreatePlatformTenantFeatureRouteResponse{Warnings: []string{"plan free has every feature"},
				Route: api.PlatformTenantFeatureRouteResponse{ID: "r1", Path: route.Path, Feature: route.Feature}})
		case "GET /v1/account/platform-tenants/t1/features":
			_ = json.NewEncoder(w).Encode(api.PlatformTenantFeaturesResponse{TenantID: "t1", Restricted: true,
				Features: []api.PlatformTenantFeatureAccess{{Key: "exports", Name: "Exports", Allowed: true, Source: "grant"}, {Key: "sso", Name: "SSO"}},
				Grants:   []api.PlatformTenantFeatureGrantResponse{{Feature: "exports", GrantedBy: "api:k1", Active: true}}})
		case "PUT /v1/account/platform-tenants/t1/feature-grants/exports":
			_ = json.NewDecoder(r.Body).Decode(&grant)
			_ = json.NewEncoder(w).Encode(api.PlatformTenantFeatureGrantResponse{Feature: "exports", ExpiresAt: grant.ExpiresAt})
		case "DELETE /v1/account/platform-tenants/t1/feature-grants/exports", "DELETE /v1/account/platform-tenant-features/exports":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected route %s", call)
			http.NotFound(w, r)
		}
	})
	run := func(want int, args ...string) {
		t.Helper()
		if code := main.CmdPlatformTenants(args); code != want {
			t.Fatalf("%v exit %d, want %d", args, code, want)
		}
	}
	for _, c := range []struct {
		flags []string
		want  []string
	}{
		{[]string{"--price-millicents", "5"}, []string{"exports"}},
		{[]string{"--features", "sso, exports"}, []string{"sso", "exports"}},
		{[]string{"--features", "none"}, []string{}},
		{[]string{"--features", "any"}, nil},
	} {
		run(0, append([]string{"plan-update", "--plan", "pro"}, c.flags...)...)
		if !slices.Equal(plan.Features, c.want) || (plan.Features == nil) != (c.want == nil) {
			t.Errorf("plan-update %v sent %#v, want %#v", c.flags, plan.Features, c.want)
		}
	}
	run(1, "plan-update", "--plan", "pro", "--features", "")
	run(0, "feature-route-create", "--app", "shop", "--path", "/exports/**", "--feature", "exports")
	if route.Path != "/exports/**" || route.Feature != "exports" || route.Method != "" || !strings.Contains(stdout.String(), "plan free has every feature") {
		t.Errorf("route = %+v, out = %s", route, stdout)
	}
	run(0, "feature-show", "--id", "t1")
	if out := stdout.String(); !strings.Contains(out, "grant") || !strings.Contains(out, "api:k1") {
		t.Errorf("feature-show = %s", out)
	}
	run(0, "feature-grant", "--id", "t1", "--feature", "exports", "--expires", "2027-01-31T00:00:00Z")
	if grant.ExpiresAt == nil || grant.ExpiresAt.Year() != 2027 {
		t.Errorf("grant = %+v", grant)
	}
	run(0, "feature-revoke", "--id", "t1", "--feature", "exports")
	run(0, "feature-delete", "--feature", "exports")
	before := len(calls)
	run(1, "feature-grant", "--id", "t1", "--feature", "exports", "--expires", "soon")
	run(1, "feature-grant", "--id", "t1")
	run(1, "feature-delete", "--feature", "exports", "--app", "shop")
	if len(calls) != before {
		t.Errorf("a refused command called %v", calls[before:])
	}
}
