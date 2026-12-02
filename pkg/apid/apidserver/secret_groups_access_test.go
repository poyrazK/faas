// adr: 20261130214124
package apidserver_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// Organization secret groups live in the organization's namespace: owners and
// admins write them, members who read projects list them, and an
// organization still on the legacy ownership model cannot hold any.
func TestOrganizationSecretGroupAccess(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	store := *e.Store()
	ctx := t.Context()
	org, err := store.CreateOrg(ctx, state.Org{Slug: "groups-co", Name: "Groups Co", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateAccountProviderCustomerID(ctx, org.ID, "cus_groups_co"); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateAccountStripeSubscriptionItem(ctx, org.ID, "si_groups_co"); err != nil {
		t.Fatal(err)
	}
	_, admin := sharedAppMember(t, store, org, state.OrgRoleAdmin, api.ScopesAdminOnly)
	_, developer := sharedAppMember(t, store, org, state.OrgRoleDeveloper, api.ScopesAdminOnly)
	_, billing := sharedAppMember(t, store, org, state.OrgRoleBilling, api.ScopesAdminOnly)
	base := "/v1/orgs/" + org.Slug + "/secret-groups"
	create := api.CreateSecretGroupRequest{Name: "stripe-live"}

	if rec := e.Do(t, http.MethodPost, base, create, developer); rec.Code != http.StatusForbidden {
		t.Fatalf("developer create = %d %s, want 403", rec.Code, rec.Body)
	}
	if rec := e.Do(t, http.MethodPost, base, create, admin); rec.Code != http.StatusCreated {
		t.Fatalf("admin create = %d %s", rec.Code, rec.Body)
	}
	if _, err := store.GetSecretGroup(ctx, org.ID, "stripe-live"); err != nil {
		t.Fatalf("group not in the organization's namespace: %v", err)
	}

	rec := e.Do(t, http.MethodGet, base, nil, developer)
	var list api.SecretGroupsResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list.Groups) != 1 {
		t.Fatalf("developer list = %d %s, want the organization's group", rec.Code, rec.Body)
	}
	if rec := e.Do(t, http.MethodGet, base, nil, billing); rec.Code != http.StatusForbidden {
		t.Fatalf("billing list = %d %s, want 403", rec.Code, rec.Body)
	}
	if rec := e.Do(t, http.MethodPut, base+"/stripe-live/values/STRIPE_KEY", api.SetSecretGroupValueRequest{Value: "sk"}, developer); rec.Code != http.StatusForbidden {
		t.Fatalf("developer value write = %d %s, want 403", rec.Code, rec.Body)
	}
	if rec := e.Do(t, http.MethodDelete, base+"/stripe-live", nil, developer); rec.Code != http.StatusForbidden {
		t.Fatalf("developer delete = %d %s, want 403", rec.Code, rec.Body)
	}

	// An organization key does not address the member's personal groups.
	rec = e.Do(t, http.MethodGet, "/v1/secret-groups", nil, admin)
	if problem := decodeProblem(t, rec.Body.Bytes()); rec.Code != http.StatusConflict || problem.Code != api.CodeOrgAPIKeyRequiresOrg {
		t.Fatalf("org key on the personal path = %d %s, want 409 %s", rec.Code, rec.Body, api.CodeOrgAPIKeyRequiresOrg)
	}
	// Another organization's slug never resolves this one's groups.
	if rec := e.Do(t, http.MethodGet, "/v1/orgs/elsewhere/secret-groups/stripe-live", nil, admin); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown organization = %d %s, want 404", rec.Code, rec.Body)
	}

	legacy, err := store.CreateOrg(ctx, state.Org{Slug: "legacy-co", Name: "Legacy Co", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	_, legacyAdmin := sharedAppMember(t, store, legacy, state.OrgRoleOwner, api.ScopesAdminOnly)
	rec = e.Do(t, http.MethodPost, "/v1/orgs/"+legacy.Slug+"/secret-groups", create, legacyAdmin)
	if problem := decodeProblem(t, rec.Body.Bytes()); rec.Code != http.StatusConflict || problem.Code != api.CodeSecretGroupOwnershipRequired {
		t.Fatalf("legacy organization create = %d %s, want 409 %s", rec.Code, rec.Body, api.CodeSecretGroupOwnershipRequired)
	}
}

// A personal caller manages groups in its own namespace.
func TestPersonalSecretGroups(t *testing.T) {
	e := apidserver.Setup(t, api.PlanFree)
	if rec := e.Do(t, http.MethodPost, "/v1/secret-groups", api.CreateSecretGroupRequest{Name: "smtp"}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	if rec := e.Do(t, http.MethodPost, "/v1/secret-groups", api.CreateSecretGroupRequest{Name: "sentry"}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("second create = %d %s", rec.Code, rec.Body)
	}
	rec := e.Do(t, http.MethodPost, "/v1/secret-groups", api.CreateSecretGroupRequest{Name: "third"}, nil)
	if problem := decodeProblem(t, rec.Body.Bytes()); rec.Code != http.StatusForbidden || problem.Code != api.CodePlanLimitSecretGroups ||
		!strings.Contains(problem.Detail, "this owner has 2") {
		t.Fatalf("third Free group = %d %s, want 403 %s observing 2", rec.Code, rec.Body, api.CodePlanLimitSecretGroups)
	}
	if _, err := (*e.Store()).GetSecretGroup(t.Context(), (*e.Acct()).ID, "smtp"); err != nil {
		t.Fatalf("group not in the caller's namespace: %v", err)
	}
	// A mixed-case spelling of a platform name is refused before sealing.
	for _, key := range []string{"Port", "Gregale_Token"} {
		rec = e.Do(t, http.MethodPut, "/v1/secret-groups/smtp/values/"+key, api.SetSecretGroupValueRequest{Value: "v"}, nil)
		if problem := decodeProblem(t, rec.Body.Bytes()); rec.Code != http.StatusBadRequest || problem.Code != api.CodeSecretInvalidKey {
			t.Fatalf("set %s = %d %s, want 400 %s", key, rec.Code, rec.Body, api.CodeSecretInvalidKey)
		}
	}
	// Unsetting in a missing group names the group, not the key.
	rec = e.Do(t, http.MethodDelete, "/v1/secret-groups/missing/values/SMTP_PASSWORD", nil, nil)
	if problem := decodeProblem(t, rec.Body.Bytes()); rec.Code != http.StatusNotFound || problem.Title != "Secret group not found" {
		t.Fatalf("unset in a missing group = %d %s, want 404 group not found", rec.Code, rec.Body)
	}
	rec = e.Do(t, http.MethodDelete, "/v1/secret-groups/smtp/values/SMTP_PASSWORD", nil, nil)
	if problem := decodeProblem(t, rec.Body.Bytes()); rec.Code != http.StatusNotFound || problem.Title != "Secret group key not found" {
		t.Fatalf("unset of a missing key = %d %s, want 404 key not found", rec.Code, rec.Body)
	}
}
