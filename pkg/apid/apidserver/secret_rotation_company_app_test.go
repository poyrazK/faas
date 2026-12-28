// adr: 20261205144951
package apidserver_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// A company app's members set and read its key policies through the app
// routes, which resolve the app with the usual organization check: an admin
// who did not create the app may set and clear a policy, a viewer may read the
// report but not change it. The personal policy route found no such app for
// them, so `env set --rotate-every` failed for every member but the creator.
func TestCompanyAppMembersManageRotationPolicies(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	store, ctx, creator := *e.Store(), t.Context(), *e.Acct()
	org, err := store.CreateOrg(ctx, state.Org{Slug: "rotation-co", Name: "Rotation Co", Plan: api.PlanPro, ResourceOwnershipEnabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddOrgMember(ctx, org.ID, creator.ID, state.OrgRoleOwner, nil); err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: creator.ID, OrgID: org.ID, Slug: "rotation-web", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertAppSecretWithClassInScope(ctx, creator.ID, app.ID, "default", "STRIPE_KEY", identity.Recipient().String(), "fingerprint-1", "", []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	_, asAdmin := sharedAppMember(t, store, org, state.OrgRoleAdmin, api.ScopesAdminOnly)
	_, asViewer := sharedAppMember(t, store, org, state.OrgRoleViewer, api.ScopesAdminOnly)

	policy := "/v1/apps/rotation-web/secrets/STRIPE_KEY/rotation"
	body := api.SetSecretRotationPolicyRequest{EveryDays: 30}
	if r := e.Do(t, http.MethodPut, policy, body, asViewer); r.Code != http.StatusForbidden {
		t.Fatalf("viewer sets a policy = %d %s, want 403", r.Code, r.Body)
	}
	r := e.Do(t, http.MethodPut, policy, body, asAdmin)
	var set api.SecretRotationPolicy
	if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &set) != nil || set.App != app.Slug || set.Key != "STRIPE_KEY" || set.EveryDays != 30 {
		t.Fatalf("admin sets a policy = %d %s", r.Code, r.Body)
	}
	r = e.Do(t, http.MethodGet, "/v1/apps/rotation-web/secrets/rotation", nil, asViewer)
	var report api.SecretRotationReportResponse
	if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &report) != nil || len(report.Items) != 1 || report.Items[0].PolicySource != "key" {
		t.Fatalf("viewer reads the app report = %d %s", r.Code, r.Body)
	}
	if r := e.Do(t, http.MethodDelete, policy, nil, asViewer); r.Code != http.StatusForbidden {
		t.Fatalf("viewer clears the policy = %d %s, want 403", r.Code, r.Body)
	}
	if r := e.Do(t, http.MethodDelete, policy, nil, asAdmin); r.Code != http.StatusNoContent {
		t.Fatalf("admin clears the policy = %d %s", r.Code, r.Body)
	}
	if r := e.Do(t, http.MethodDelete, policy, nil, asAdmin); r.Code != http.StatusNotFound {
		t.Fatalf("clearing it again = %d %s, want 404", r.Code, r.Body)
	}
}
