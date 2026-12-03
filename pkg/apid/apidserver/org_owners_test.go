package apidserver_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// TestOrgOwnerAdd pins ADR-20261201201442: with org_multiple_owners on, an
// owner adds another owner from a signed-in browser and keeps their own
// ownership; an API key cannot add one or strip an owner, and the last owner
// still cannot step down.
func TestOrgOwnerAdd(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	store := *e.Store()
	org := apidserver.SeedSharedOrgWithOwner(t, e, "equal-owners", "Equal Owners", api.PlanPro)
	member, err := store.CreateAccount(t.Context(), "second-owner@acme.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddOrgMember(t.Context(), org.ID, member.ID, state.OrgRoleDeveloper, nil); err != nil {
		t.Fatal(err)
	}
	path := "/v1/orgs/" + org.Slug + "/owners"
	body := api.AddOrgOwnerRequest{AccountID: member.ID}

	// Off, the route is not there.
	if rec := e.DoSession(t, "", http.MethodPost, path, body, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("add owner with the flag off = %d %s, want 404", rec.Code, rec.Body.String())
	}
	(*e.S()).EnablePlatformFlagForAll(platformflags.OrgMultipleOwners)

	if rec := e.Do(t, http.MethodPost, path, body, nil); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), api.CodeBrowserSessionRequired) {
		t.Fatalf("add owner with an API key = %d %s, want 403 %s", rec.Code, rec.Body.String(), api.CodeBrowserSessionRequired)
	}
	if rec := e.DoSession(t, "", http.MethodPost, path, api.AddOrgOwnerRequest{AccountID: "not-an-id"}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("add owner without an account id = %d %s, want 400", rec.Code, rec.Body.String())
	}
	rec := e.DoSession(t, "", http.MethodPost, path, body, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"role":"owner"`) {
		t.Fatalf("add owner = %d %s, want 200 owner", rec.Code, rec.Body.String())
	}
	for id, want := range map[string]state.OrgRole{e.Acct().ID: state.OrgRoleOwner, member.ID: state.OrgRoleOwner} {
		if got, err := store.OrgMemberByAccount(t.Context(), org.ID, id); err != nil || got.Role != want {
			t.Fatalf("member %s = %+v, %v; want %s", id, got, err, want)
		}
	}
	if rec := e.DoSession(t, "", http.MethodPost, path, body, nil); rec.Code != http.StatusConflict {
		t.Fatalf("add the same owner again = %d %s, want 409", rec.Code, rec.Body.String())
	}
	if rec := e.DoSession(t, "", http.MethodPost, path, api.AddOrgOwnerRequest{AccountID: uuid.NewString()}, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("add a stranger = %d %s, want 404", rec.Code, rec.Body.String())
	}

	// A key cannot demote or remove an owner; a browser session can, while
	// another owner remains.
	memberPath := "/v1/orgs/" + org.Slug + "/members/" + member.ID
	if rec := e.Do(t, http.MethodPatch, memberPath, api.ChangeRoleRequest{Role: "admin"}, nil); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), api.CodeBrowserSessionRequired) {
		t.Fatalf("demote an owner with a key = %d %s, want 403 %s", rec.Code, rec.Body.String(), api.CodeBrowserSessionRequired)
	}
	if rec := e.Do(t, http.MethodDelete, memberPath, nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("remove an owner with a key = %d %s, want 403", rec.Code, rec.Body.String())
	}
	if rec := e.DoSession(t, "", http.MethodPatch, memberPath, api.ChangeRoleRequest{Role: "admin"}, nil); rec.Code != http.StatusOK {
		t.Fatalf("demote one of two owners = %d %s, want 200", rec.Code, rec.Body.String())
	}
	self := "/v1/orgs/" + org.Slug + "/members/" + e.Acct().ID
	if rec := e.DoSession(t, "", http.MethodPatch, self, api.ChangeRoleRequest{Role: "admin"}, nil); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), api.CodeOrgLastOwner) {
		t.Fatalf("the last owner steps down = %d %s, want 409 %s", rec.Code, rec.Body.String(), api.CodeOrgLastOwner)
	}

	// The organization's activity records the new owner.
	rows, err := store.ListOrgActivity(t.Context(), state.OrgActivityFilter{OrgID: uuid.MustParse(org.ID), Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range rows {
		found = found || row.Kind == "org.owner.added"
	}
	if !found {
		t.Fatalf("activity = %+v, want org.owner.added", rows)
	}
}

// TestOrgOwnerChangePages renders the confirm pages `gregale org owner
// add|remove` open, and refuses a malformed member.
func TestOrgOwnerChangePages(t *testing.T) {
	e, cookie := apidserver.SetupWithSessionFreshStepUpForTest(t)
	org := apidserver.SeedSharedOrgWithOutsideOwner(t, e, "owner-change-pages", "Owner Change", api.PlanPro)
	base := "/dashboard/orgs/" + org.Slug + "/owners"
	for _, tc := range []struct {
		path   string
		status int
		want   string
	}{
		{path: base + "/add?member=" + uuid.NewString(), status: http.StatusOK, want: "Add an organization owner"},
		{path: base + "/remove?member=" + uuid.NewString(), status: http.StatusOK, want: "Remove an organization owner"},
		{path: base + "/add?member=nope", status: http.StatusBadRequest},
	} {
		rec := e.DoWithCookie(t, http.MethodGet, tc.path, cookie)
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("GET %s = %d, want %d containing %q: %s", tc.path, rec.Code, tc.status, tc.want, rec.Body.String())
		}
	}
}
