// adr: 20261203195815 §1–3 — an organization's browser profiles: owners
// and admins create and delete them, members who may read see them,
// developers and up use them from their own sessions, and only an
// organization that owns its resources and is in good standing holds them.
package sandboxes_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const orgID = "0e6f1a92-5d1b-4f0c-8a27-6c1e5b3f9d40"

func (f *fakeStore) CreateBrowserProfile(_ context.Context, ownerID, name string, max int) (agentstore.BrowserProfile, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.orgProfiles == nil {
		f.orgProfiles = map[string][]agentstore.BrowserProfile{}
	}
	for _, p := range f.orgProfiles[ownerID] {
		if p.Name == name {
			return agentstore.BrowserProfile{}, agentstore.ErrBrowserProfileExists
		}
	}
	if n := len(f.orgProfiles[ownerID]); n >= max {
		return agentstore.BrowserProfile{}, &agentstore.LimitError{Limit: "SandboxBrowserProfilesMax", Max: max, Observed: n}
	}
	p := agentstore.BrowserProfile{ID: "p-" + name, Name: name, CreatedAt: time.Unix(0, 0).UTC()}
	f.orgProfiles[ownerID] = append(f.orgProfiles[ownerID], p)
	return p, nil
}

// fakeOrgs is one organization, "acme", and its members' roles.
type fakeOrgs struct {
	org   state.Org
	roles map[string]state.OrgRole
}

func (o *fakeOrgs) OrgBySlug(_ context.Context, slug string) (state.Org, error) {
	if slug != o.org.Slug {
		return state.Org{}, state.ErrNotFound
	}
	return o.org, nil
}

func (o *fakeOrgs) OrgMemberByAccount(_ context.Context, orgID, accountID string) (state.OrgMembership, error) {
	role, ok := o.roles[accountID]
	if !ok || orgID != o.org.ID {
		return state.OrgMembership{}, state.ErrNotFound
	}
	return state.OrgMembership{OrgID: orgID, AccountID: accountID, Role: role}, nil
}

func (o *fakeOrgs) OrgAccessSnapshot(_ context.Context, orgID, accountID string) (state.OrgAccessSnapshot, error) {
	role, ok := o.roles[accountID]
	if !ok || orgID != o.org.ID {
		return state.OrgAccessSnapshot{}, state.ErrNotFound
	}
	return state.OrgAccessSnapshot{Role: role, Revision: 1}, nil
}

func newOrgFixture(t *testing.T, role state.OrgRole) (*fixture, *fakeOrgs) {
	f := newFixture(t)
	f.h.Browser, f.h.BrowserProfiles = true, true
	orgs := &fakeOrgs{org: state.Org{ID: orgID, Slug: "acme", Plan: api.PlanPro, Status: state.OrgStatusActive, ResourceOwnershipEnabled: true},
		roles: map[string]state.OrgRole{account: role}}
	f.h.Orgs = orgs
	return f, orgs
}

// deniedAudit records authz.denied events.
type deniedAudit struct {
	mu      sync.Mutex
	actions []any
}

func (a *deniedAudit) Emit(_ context.Context, event string, _ *string, fields map[string]any) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if event == "authz.denied" {
		a.actions = append(a.actions, fields["action"])
	}
}

// A member refused an organization's profile action leaves authz.denied
// evidence, as every org route does.
func TestOrgBrowserProfileDenialIsAudited(t *testing.T) {
	f, _ := newOrgFixture(t, state.OrgRoleDeveloper)
	audit := &deniedAudit{}
	f.h.OrgAudit = audit
	f.store.orgProfiles = map[string][]agentstore.BrowserProfile{orgID: {{Name: "crm"}}}
	if code, _ := orgCall(t, f.h.DeleteOrgBrowserProfile, http.MethodDelete, "/v1/orgs/acme/browser-profiles/crm", "", "crm", nil); code != http.StatusForbidden {
		t.Fatalf("developer delete = %d", code)
	}
	if code, _ := orgCall(t, f.h.ListOrgBrowserProfiles, http.MethodGet, "/v1/orgs/acme/browser-profiles", "", "", nil); code != http.StatusOK {
		t.Fatalf("developer list = %d", code)
	}
	audit.mu.Lock()
	defer audit.mu.Unlock()
	if len(audit.actions) != 1 || audit.actions[0] != "org.manage_browser_profiles" {
		t.Fatalf("audited denials %v", audit.actions)
	}
}

// orgCall runs an organization route's handler with its path values.
func orgCall(t *testing.T, h func(http.ResponseWriter, *http.Request, state.Account), method, target, body, name string, out any) (int, api.Problem) {
	t.Helper()
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.SetPathValue("organization", "acme")
	if name != "" {
		r.SetPathValue("name", name)
	}
	w := httptest.NewRecorder()
	h(w, r, pro())
	var p api.Problem
	_ = json.Unmarshal(w.Body.Bytes(), &p)
	if out != nil {
		_ = json.Unmarshal(w.Body.Bytes(), out)
	}
	return w.Code, p
}

func TestOrgBrowserProfilesByRole(t *testing.T) {
	const base = "/v1/orgs/acme/browser-profiles"
	for _, tc := range []struct {
		role                 state.OrgRole
		list, create, delete int
	}{
		{state.OrgRoleOwner, http.StatusOK, http.StatusCreated, http.StatusNoContent},
		{state.OrgRoleAdmin, http.StatusOK, http.StatusCreated, http.StatusNoContent},
		{state.OrgRoleDeveloper, http.StatusOK, http.StatusForbidden, http.StatusForbidden},
		{state.OrgRoleViewer, http.StatusOK, http.StatusForbidden, http.StatusForbidden},
		{state.OrgRoleBilling, http.StatusForbidden, http.StatusForbidden, http.StatusForbidden},
	} {
		f, _ := newOrgFixture(t, tc.role)
		f.store.orgProfiles = map[string][]agentstore.BrowserProfile{orgID: {{Name: "crm"}}}
		if code, _ := orgCall(t, f.h.CreateOrgBrowserProfile, http.MethodPost, base, `{"name":"shop"}`, "", nil); code != tc.create {
			t.Errorf("%s create = %d, want %d", tc.role, code, tc.create)
		}
		// The organization's profiles, never the caller's own.
		if code, _ := orgCall(t, f.h.ListOrgBrowserProfiles, http.MethodGet, base, "", "", nil); code != tc.list {
			t.Errorf("%s list = %d, want %d", tc.role, code, tc.list)
		}
		if code, _ := orgCall(t, f.h.DeleteOrgBrowserProfile, http.MethodDelete, base+"/crm", "", "crm", nil); code != tc.delete {
			t.Errorf("%s delete = %d, want %d", tc.role, code, tc.delete)
		}
	}
}

func TestOrgBrowserProfileCreateAndList(t *testing.T) {
	const base = "/v1/orgs/acme/browser-profiles"
	f, orgs := newOrgFixture(t, state.OrgRoleAdmin)
	var created api.SandboxBrowserProfile
	if code, _ := orgCall(t, f.h.CreateOrgBrowserProfile, http.MethodPost, base, `{"name":"crm"}`, "", &created); code != http.StatusCreated ||
		created.Name != "crm" || len(f.store.orgProfiles[orgID]) != 1 {
		t.Fatalf("create = %d %+v %v", code, created, f.store.orgProfiles)
	}
	if code, p := orgCall(t, f.h.CreateOrgBrowserProfile, http.MethodPost, base, `{"name":"crm"}`, "", nil); code != http.StatusConflict ||
		p.Code != api.CodeBrowserProfileExists {
		t.Fatalf("a taken name = %d %q", code, p.Code)
	}
	if code, p := orgCall(t, f.h.CreateOrgBrowserProfile, http.MethodPost, base, `{"name":"Bad Name"}`, "", nil); code != http.StatusBadRequest ||
		p.Code != api.CodeValidation {
		t.Fatalf("a bad name = %d %q", code, p.Code)
	}
	orgs.org.Plan = api.PlanFree
	if code, p := orgCall(t, f.h.CreateOrgBrowserProfile, http.MethodPost, base, `{"name":"shop"}`, "", nil); p.Code != api.CodeAgentLimit {
		t.Fatalf("a Free organization = %d %q", code, p.Code)
	}
	orgs.org.Plan = api.PlanPro
	var list api.SandboxBrowserProfileList
	if code, _ := orgCall(t, f.h.ListOrgBrowserProfiles, http.MethodGet, base, "", "", &list); code != http.StatusOK ||
		len(list.Items) != 1 || list.Items[0].Name != "crm" {
		t.Fatalf("list = %d %+v", code, list)
	}
	for name, change := range map[string]func(*state.Org){
		"a legacy organization":    func(o *state.Org) { o.ResourceOwnershipEnabled = false },
		"a suspended organization": func(o *state.Org) { o.Status = state.OrgStatusSuspended },
		"an abuse hold":            func(o *state.Org) { now := time.Now(); o.AbuseHoldAt = &now },
		"a personal organization":  func(o *state.Org) { o.Personal = true },
		"a deleting organization":  func(o *state.Org) { o.DeletedPending = true },
	} {
		saved := orgs.org
		change(&orgs.org)
		if code, _ := orgCall(t, f.h.CreateOrgBrowserProfile, http.MethodPost, base, `{"name":"other"}`, "", nil); code < 400 {
			t.Errorf("%s: create = %d", name, code)
		}
		orgs.org = saved
	}
	r := httptest.NewRequest(http.MethodGet, "/v1/orgs/nope/browser-profiles", nil)
	r.SetPathValue("organization", "nope")
	w := httptest.NewRecorder()
	f.h.ListOrgBrowserProfiles(w, r, pro())
	if w.Code != http.StatusNotFound {
		t.Fatalf("an unknown organization = %d", w.Code)
	}
}

func TestCreateWithOrgBrowserProfile(t *testing.T) {
	body := `{"preset":"codex","browser":true,"browser_profile":{"name":"crm","org":"acme","mode":"read_only"}}`
	for _, tc := range []struct {
		role state.OrgRole
		ok   bool
	}{
		{state.OrgRoleOwner, true}, {state.OrgRoleDeveloper, true}, {state.OrgRoleViewer, false}, {state.OrgRoleBilling, false},
	} {
		f, _ := newOrgFixture(t, tc.role)
		_, code := f.create(t, pro(), body)
		if tc.ok != (code == http.StatusCreated) {
			t.Errorf("%s: create = %d", tc.role, code)
			continue
		}
		if !tc.ok {
			continue
		}
		if c := f.store.admitted.BrowserProfile; c == nil || c.OwnerID != orgID || c.Name != "crm" || c.Mode != api.SandboxBrowserProfileReadOnly ||
			c.Max != api.SandboxBrowserProfilesMax[api.PlanPro.PlanIndex()] {
			t.Errorf("%s: admitted %+v", tc.role, c)
		}
	}
	// A Free member uses the Pro organization's profile, which its own plan
	// could not hold.
	f, _ := newOrgFixture(t, state.OrgRoleDeveloper)
	free := state.Account{ID: account, Plan: api.PlanFree}
	var p api.Problem
	_ = f.call(t, f.h.Create, free, http.MethodPost, "/v1/sandboxes", body, "", &p)
	if p.Code == api.CodeAgentLimit && strings.Contains(p.Detail, "SandboxBrowserProfilesMax") {
		t.Fatalf("a Free member was held to its own profile limit: %+v", p)
	}
	f.store.err = agentstore.ErrBrowserProfileNotFound
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", &p); code != http.StatusNotFound ||
		p.Code != api.CodeBrowserProfileNotFound {
		t.Fatalf("a missing org profile = %d %q", code, p.Code)
	}
	f.h.Orgs = nil
	f.store.err = nil
	if _ = f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", &p); p.Code != api.CodeSandboxUnsupported {
		t.Fatalf("without organizations wired = %q", p.Code)
	}
}
