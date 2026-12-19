package apidserver_test

import (
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// Rotation keeps a key's label, and a signup or cli-login key acts as its
// holder in company organizations (ADR-20261129100000 amendment 1). Another
// key, such as an agent's mcp-login key, must not rotate one into a fresh
// copy it holds; the sign-in key itself still may.
func TestSignInKeyRotatesOnlyThroughItself(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	store, acct := *e.Store(), *e.Acct()
	ownerID := acct.ID
	personal, err := store.CreateOrg(t.Context(), state.Org{Slug: state.PersonalOrgSlug(ownerID), Name: "Personal", Personal: true,
		PersonalOwnerAccountID: &ownerID, Plan: acct.Plan, Status: state.OrgStatusActive})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddOrgMember(t.Context(), personal.ID, ownerID, state.OrgRoleOwner, nil); err != nil {
		t.Fatal(err)
	}
	mint := func(label string) (string, string) {
		t.Helper()
		plaintext, hash, err := api.GenerateAPIKey()
		if err != nil {
			t.Fatal(err)
		}
		k, err := store.CreateOrgAPIKeyWithProvenance(t.Context(), personal.ID, acct.ID, hash, label, api.ScopesAdminOnly, nil, "", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		return plaintext, k.ID
	}
	mcpKey, _ := mint(api.MCPLoginKeyLabel)
	for _, label := range []string{api.SignInKeyLabel, api.CLILoginKeyLabel} {
		t.Run(label, func(t *testing.T) {
			signInKey, signInID := mint(label)
			for _, path := range []string{"/v1/keys/" + signInID + "/rotate", "/v1/orgs/" + personal.Slug + "/keys/" + signInID + "/rotate"} {
				if rec := e.DoAs(t, http.MethodPost, path, nil, nil, mcpKey); rec.Code != http.StatusForbidden {
					t.Fatalf("mcp-login key rotated a %s key via %s: %d %s", label, path, rec.Code, rec.Body)
				}
			}
			if rec := e.DoAs(t, http.MethodPost, "/v1/keys/"+signInID+"/rotate", nil, nil, signInKey); rec.Code != http.StatusOK {
				t.Fatalf("the %s key could not rotate itself: %d %s", label, rec.Code, rec.Body)
			}
		})
	}
}
