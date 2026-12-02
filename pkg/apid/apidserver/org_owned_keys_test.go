// adr: 20261129100000
package apidserver_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// A shared organization's key belongs to the organization: it cannot make its
// minter leave, and it keeps reading and writing after the minter is removed.
func TestOrgKeyOutlivesItsMinter(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	store := *e.Store()
	org := apidserver.SeedSharedOrgWithOwner(t, e, "org-owned-keys", "Org Owned Keys", api.PlanPro)
	admin, err := store.CreateAccount(t.Context(), "org-key-admin@team.example", api.PlanFree)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddOrgMember(t.Context(), org.ID, admin.ID, state.OrgRoleAdmin, nil); err != nil {
		t.Fatal(err)
	}
	key, auth := orgKey(t, store, org.ID, admin.ID, "ci")
	base := "/v1/orgs/" + org.Slug

	if rec := e.Do(t, http.MethodPost, base+"/leave", nil, auth); rec.Code != http.StatusForbidden {
		t.Fatalf("leave through the org key = %d %s, want 403", rec.Code, rec.Body)
	}
	if err := store.RemoveOrgMember(t.Context(), org.ID, admin.ID); err != nil {
		t.Fatal(err)
	}
	if k, err := store.GetOrgAPIKey(t.Context(), org.ID, key.ID); err != nil || k.Status == string(state.APIKeyStatusRevoked) {
		t.Fatalf("key after its minter left = %+v %v, want still live", k, err)
	}
	if rec := e.Do(t, http.MethodGet, base+"/apps", nil, auth); rec.Code != http.StatusOK {
		t.Fatalf("list org apps after the minter left = %d %s, want 200", rec.Code, rec.Body)
	}
	invite := api.InviteMemberRequest{Email: "next-dev@team.example", Role: string(state.OrgRoleDeveloper)}
	if rec := e.Do(t, http.MethodPost, base+"/members", invite, auth); rec.Code/100 != 2 {
		t.Fatalf("invite through the org key after the minter left = %d %s, want 2xx", rec.Code, rec.Body)
	}
	if rec := e.Do(t, http.MethodDelete, base+"/keys/"+key.ID, nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("owner revoking the org key = %d %s, want 204", rec.Code, rec.Body)
	}
	if rec := e.Do(t, http.MethodGet, base+"/apps", nil, auth); rec.Code != http.StatusUnauthorized && rec.Code != http.StatusForbidden {
		t.Fatalf("revoked org key = %d %s, want refused", rec.Code, rec.Body)
	}
}

// An owner can mint a key with a narrower role; the key acts with it and
// lists it.
func TestOrgKeyRoleChosenAtCreate(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	org := apidserver.SeedSharedOrgWithOwner(t, e, "org-key-role", "Org Key Role", api.PlanPro)
	base := "/v1/orgs/" + org.Slug

	if rec := e.Do(t, http.MethodPost, base+"/keys", api.CreateOrgAPIKeyRequest{Label: "bad", Role: "owner"}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("create with role owner = %d %s, want 400", rec.Code, rec.Body)
	}
	rec := e.Do(t, http.MethodPost, base+"/keys", api.CreateOrgAPIKeyRequest{Label: "reader", Role: "viewer"}, nil)
	var created api.APIKeyResponse
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &created) != nil || created.Role != "viewer" {
		t.Fatalf("create viewer key = %d %s, want 201 with role viewer", rec.Code, rec.Body)
	}
	auth := map[string]string{"Authorization": "Bearer " + created.Plaintext}
	invite := api.InviteMemberRequest{Email: "x@team.example", Role: "developer"}
	if rec := e.Do(t, http.MethodPost, base+"/members", invite, auth); rec.Code != http.StatusForbidden {
		t.Fatalf("invite through a viewer key = %d %s, want 403", rec.Code, rec.Body)
	}
	if rec := e.Do(t, http.MethodGet, base+"/apps", nil, auth); rec.Code != http.StatusOK {
		t.Fatalf("list apps through a viewer key = %d %s, want 200", rec.Code, rec.Body)
	}
	rec = e.Do(t, http.MethodGet, base+"/keys", nil, nil)
	var list api.ListOrgAPIKeysResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &list) != nil {
		t.Fatalf("list keys = %d %s", rec.Code, rec.Body)
	}
	for _, k := range list.Keys {
		if k.ID == created.ID && k.Role != "viewer" {
			t.Fatalf("listed role = %q, want viewer", k.Role)
		}
	}
}
