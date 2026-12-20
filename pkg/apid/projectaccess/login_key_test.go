package projectaccess

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

// An owner deploying into a company organization from the CLI holds the key
// `gregale login` minted, bound to the owner's personal organization
// (ADR-20261205155648 amendment 3). It reaches the company's project routes;
// other keys bound to the personal organization still answer 404.
func TestCompanyProjectsAdmitOnlyTheHoldersLoginKey(t *testing.T) {
	store := state.NewMemStore()
	owner, err := store.CreateAccount(t.Context(), "owner@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	company, err := store.CreateOrg(t.Context(), state.Org{Slug: "acme", Name: "Acme", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddOrgMember(t.Context(), company.ID, owner.ID, state.OrgRoleOwner, nil); err != nil {
		t.Fatal(err)
	}
	ownerID := owner.ID
	personal, err := store.CreateOrg(t.Context(), state.Org{Slug: "personal-owner", Name: "Personal", Plan: api.PlanPro, Personal: true, PersonalOwnerAccountID: &ownerID})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		key   state.APIKey
		reach bool
	}{
		{"cli login key", state.APIKey{OrgID: personal.ID, Label: api.CLILoginKeyLabel}, true},
		{"company key", state.APIKey{OrgID: company.ID, Label: "ci", OrgRole: state.OrgRoleAdmin}, true},
		{"password sign-in key", state.APIKey{OrgID: personal.ID, Label: api.SignInKeyLabel}, true},
		{"mcp login key", state.APIKey{OrgID: personal.ID, Label: api.MCPLoginKeyLabel}, false},
		{"personal customer key", state.APIKey{OrgID: personal.ID, Label: "ci"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key := tc.key
			r := httptest.NewRequest(http.MethodPost, "/v1/orgs/acme/projects", nil)
			r.Pattern = "POST /v1/orgs/{organization}/projects"
			r.SetPathValue("organization", "acme")
			r = r.WithContext(authmw.WithPrincipal(r.Context(), owner, &key, nil))
			reached := false
			w := httptest.NewRecorder()
			Wrap(store, nil, func(http.ResponseWriter, *http.Request, state.Account) { reached = true })(w, r, owner)
			if reached != tc.reach {
				t.Fatalf("reached=%v want %v (status=%d body=%s)", reached, tc.reach, w.Code, w.Body)
			}
		})
	}
}
