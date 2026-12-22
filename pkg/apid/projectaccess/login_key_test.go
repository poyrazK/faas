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

// Project lists filter with Visible, which follows the same key rule as the
// project routes: the CLI login key lists the company projects its holder
// may read, an MCP login key does not, and a member the organization's
// two-factor policy holds out lists none (org review 2026-12-19).
func TestVisibleFollowsLoginKeyAndMFAPolicy(t *testing.T) {
	store := state.NewMemStore()
	owner, err := store.CreateAccount(t.Context(), "visible-owner@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	company, err := store.CreateOrg(t.Context(), state.Org{Slug: "visible-acme", Name: "Acme", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddOrgMember(t.Context(), company.ID, owner.ID, state.OrgRoleOwner, nil); err != nil {
		t.Fatal(err)
	}
	ownerID := owner.ID
	personal, err := store.CreateOrg(t.Context(), state.Org{Slug: "personal-visible", Name: "Personal", Plan: api.PlanPro, Personal: true, PersonalOwnerAccountID: &ownerID})
	if err != nil {
		t.Fatal(err)
	}
	project := state.Project{ID: "p-1", AccountID: owner.ID, OrgID: company.ID, Slug: "shop"}
	for _, tc := range []struct {
		name string
		key  *state.APIKey
		want bool
	}{
		{"session", nil, true},
		{"cli login key", &state.APIKey{OrgID: personal.ID, Label: api.CLILoginKeyLabel}, true},
		{"mcp login key", &state.APIKey{OrgID: personal.ID, Label: api.MCPLoginKeyLabel}, false},
	} {
		got, err := Visible(t.Context(), store, owner, tc.key, project)
		if err != nil || got != tc.want {
			t.Fatalf("%s: Visible = %v, %v; want %v", tc.name, got, err, tc.want)
		}
	}
	policies, ok := any(store).(state.OrgSecurityPolicyStore)
	if !ok {
		t.Fatal("MemStore has no security policy")
	}
	if err := policies.SetOrgRequireMFA(t.Context(), company.ID, true, owner.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := Visible(t.Context(), store, owner, nil, project); err != nil || got {
		t.Fatalf("held out by the two-factor policy: Visible = %v, %v; want false", got, err)
	}
}
