// adr: 20261223130000 §1 — private access is admitted behind its switches:
// app calls only for a caller that may read the account's apps, and never
// for a platform tenant.
package sandboxes_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (f *fixture) createAs(key *state.APIKey, body string) (int, api.Problem, api.Sandbox) {
	r := httptest.NewRequest(http.MethodPost, "/v1/sandboxes", strings.NewReader(body))
	r = r.WithContext(middleware.WithPrincipal(r.Context(), pro(), key, nil))
	w := httptest.NewRecorder()
	f.h.Create(w, r, pro())
	var p api.Problem
	var sb api.Sandbox
	_ = json.Unmarshal(w.Body.Bytes(), &p)
	_ = json.Unmarshal(w.Body.Bytes(), &sb)
	return w.Code, p, sb
}

func TestSandboxPrivateAccessAdmission(t *testing.T) {
	const apps = `{"preset":"codex","private":{"apps":[{"app":"billing"},{"app":"billing","environment":"staging"}]}}`
	const group = `{"preset":"codex","private":{"group":"eval-7","name":"db"}}`
	reader := &state.APIKey{ID: sandboxCLIAccountKeyID, Scopes: []string{api.ScopeAppsRead, api.ScopeDeployWrite}}
	writer := &state.APIKey{ID: sandboxCLIAccountKeyID, Scopes: []string{api.ScopeDeployWrite}}
	for _, tc := range []struct {
		name, body   string
		key          *state.APIKey
		apps, groups bool
		status       int
		code         string
	}{
		{"apps", apps, reader, true, false, http.StatusCreated, ""},
		{"apps off", apps, reader, false, true, http.StatusUnprocessableEntity, api.CodeSandboxPrivateDisabled},
		{"apps without apps:read", apps, writer, true, true, http.StatusForbidden, ""},
		{"apps for a tenant", apps, &state.APIKey{PlatformTenantID: "tenant", Scopes: []string{api.ScopeAdmin}}, true, true, http.StatusForbidden, ""},
		{"group", group, writer, false, true, http.StatusCreated, ""},
		{"group off", group, writer, true, false, http.StatusUnprocessableEntity, api.CodeSandboxPrivateDisabled},
		{"group without a name", `{"preset":"codex","private":{"group":"eval-7"}}`, writer, true, true, http.StatusBadRequest, ""},
		{"reserved environment", `{"preset":"codex","private":{"apps":[{"app":"billing","environment":"sandbox"}]}}`, reader, true, true, http.StatusBadRequest, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.h.PrivateApps, f.h.PrivateGroups = tc.apps, tc.groups
			status, problem, _ := f.createAs(tc.key, tc.body)
			if status != tc.status || tc.code != "" && problem.Code != tc.code {
				t.Fatalf("got %d %+v", status, problem)
			}
			if status != http.StatusCreated {
				if len(f.store.sessions) != 0 {
					t.Fatal("a refused session was stored")
				}
				return
			}
			if a := f.store.admitted; a.Private == nil || len(a.Private.Apps) > 0 && a.CLIAppIssuerKeyID != tc.key.ID {
				t.Fatalf("admitted %+v", a)
			}
		})
	}
}

// adr: 20261225075804 §2, §3, §5 — letting apps in, organizations' apps and
// tenants' sessions each have a switch, and an organization's app needs the
// person: a browser session or the key of an interactive sign-in.
func TestSandboxPrivateSharedAccessAdmission(t *testing.T) {
	const apps = `{"preset":"codex","private":{"apps":[{"app":"acme-api"},{"app":"mine"}]}}`
	const callers = `{"preset":"codex","private":{"callers":[{"app":"acme-api","environment":"staging"}]}}`
	const tenant = `{"preset":"codex","tenant":"11111111-2222-3333-4444-555555555555","private":{"callers":[{"app":"acme-api"}]}}`
	owner := account
	login := &state.APIKey{ID: sandboxCLIAccountKeyID, OrgID: "personal", Label: api.CLILoginKeyLabel, Scopes: []string{api.ScopeAdmin}}
	plain := &state.APIKey{ID: sandboxCLIAccountKeyID, OrgID: "personal", Scopes: []string{api.ScopeAdmin}}
	for _, tc := range []struct {
		name, body                    string
		key                           *state.APIKey
		callersOff, orgsOff, tenantOn bool
		lookupFails                   bool
		status                        int
		orgApps                       []string
	}{
		{name: "browser session", body: apps, status: http.StatusCreated, orgApps: []string{"org-app"}},
		{name: "sign-in key", body: callers, key: login, status: http.StatusCreated, orgApps: []string{"org-app"}},
		{name: "API key", body: callers, key: plain, status: http.StatusCreated},
		{name: "organizations off", body: callers, orgsOff: true, status: http.StatusCreated},
		{name: "callers off", body: callers, callersOff: true, status: http.StatusUnprocessableEntity},
		{name: "tenants off", body: tenant, status: http.StatusUnprocessableEntity},
		{name: "tenant", body: tenant, tenantOn: true, status: http.StatusCreated},
		{name: "a tenant's own key", body: callers, key: &state.APIKey{ID: sandboxCLIAccountKeyID, PlatformTenantID: "t", Scopes: []string{api.ScopeAdmin}}, tenantOn: true, status: http.StatusForbidden},
		{name: "lookup fails", body: apps, lookupFails: true, status: http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.h.PrivateApps, f.h.PrivateCallers, f.h.PrivateOrgApps, f.h.PrivateTenants = true, !tc.callersOff, !tc.orgsOff, tc.tenantOn
			f.h.Orgs = personalOrgs{"personal": {ID: "personal", Personal: true, PersonalOwnerAccountID: &owner}}
			f.h.ReadableOrgApp = func(_ context.Context, by, name string) (string, error) {
				if tc.lookupFails {
					return "", errors.New("database down")
				}
				if by == account && name == "acme-api" {
					return "org-app", nil
				}
				return "", nil
			}
			status, problem, _ := f.createAs(tc.key, tc.body)
			if status != tc.status {
				t.Fatalf("got %d %+v", status, problem)
			}
			if status != http.StatusCreated {
				if len(f.store.sessions) != 0 {
					t.Fatal("a refused session was stored")
				}
				return
			}
			if a := f.store.admitted; a.Private == nil || !slices.Equal(a.ReadableOrgApps, tc.orgApps) {
				t.Fatalf("admitted %+v with %v", a.Private, a.ReadableOrgApps)
			}
		})
	}
}

// adr: 20261225075804 amendment 2 — with every switch on, an account still
// needs its flag, decided for the request so an organization's rule counts.
// Connectors have only their own switch, and other creates are unaffected.
func TestSandboxPrivateNetworkingNeedsTheAccountsFlag(t *testing.T) {
	key := &state.APIKey{ID: sandboxCLIAccountKeyID, Scopes: []string{api.ScopeAppsRead, api.ScopeDeployWrite}}
	for name, tc := range map[string]struct {
		body   string
		needed bool
	}{
		"apps":             {`{"preset":"codex","private":{"apps":[{"app":"billing"}]}}`, true},
		"callers":          {`{"preset":"codex","private":{"callers":[{"app":"billing"}]}}`, true},
		"group":            {`{"preset":"codex","private":{"group":"eval-7","name":"db"}}`, true},
		"with a connector": {`{"preset":"codex","private":{"apps":[{"app":"billing"}],"connectors":[{"connector":"office","services":["db"]}]}}`, true},
		"only a connector": {`{"preset":"codex","private":{"connectors":[{"connector":"office","services":["db"]}]}}`, false},
		"no private":       {`{"preset":"codex"}`, false},
		"empty":            {`{"preset":"codex","private":{}}`, false},
	} {
		for _, on := range []bool{false, true} {
			f := newFixture(t)
			f.h.PrivateApps, f.h.PrivateCallers, f.h.PrivateGroups, f.h.Connectors = true, true, true, true
			asked := false
			f.h.CapabilityOn = func(r *http.Request, _ state.Account, capability string) bool {
				if capability != "sandbox-private-networking" {
					return true
				}
				asked = true
				if r == nil {
					t.Errorf("%s: the flag was decided without the request, which names the organization", name)
				}
				return on
			}
			status, problem, _ := f.createAs(key, tc.body)
			if asked != tc.needed {
				t.Errorf("%s: asked for the flag = %t, want %t", name, asked, tc.needed)
			}
			if tc.needed && !on {
				if status != http.StatusUnprocessableEntity || problem.Code != api.CodeSandboxPrivateDisabled ||
					!strings.Contains(problem.Detail, "this account") || len(f.store.sessions) != 0 {
					t.Errorf("%s, flag off = %d %+v, %d sessions", name, status, problem, len(f.store.sessions))
				}
			} else if status != http.StatusCreated {
				t.Errorf("%s, flag on = %t: %d %+v", name, on, status, problem)
			}
		}
	}
}

func TestSandboxPrivateStoreRefusals(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{&agentstore.SandboxPrivateAppError{App: "gone"}, http.StatusNotFound, api.CodeNotFound},
		{agentstore.ErrSandboxPrivateNameTaken, http.StatusConflict, api.CodeSandboxPrivateNameTaken},
		{&agentstore.LimitError{Limit: "SandboxPrivateGroupMax", Max: 32, Observed: 33}, http.StatusConflict, api.CodeSandboxPrivateGroupFull},
	} {
		f := newFixture(t)
		f.h.PrivateGroups = true
		f.store.err = tc.err
		if status, problem, _ := f.createAs(nil, `{"preset":"codex","private":{"group":"g","name":"n"}}`); status != tc.status || problem.Code != tc.code {
			t.Errorf("%v: got %d %+v", tc.err, status, problem)
		}
	}
}

func TestSandboxPrivateView(t *testing.T) {
	f := newFixture(t)
	f.h.PrivateApps, f.h.PrivateGroups, f.h.PrivateCallers = true, true, true
	_, _, sb := f.createAs(nil, `{"preset":"codex","private":{"apps":[{"app":"billing"},{"app":"billing","environment":"staging"}],"callers":[{"app":"orders"}],"group":"g","name":"n"}}`)
	f.store.sessions[0].Private = f.store.admitted.Private
	f.call(t, f.h.Get, pro(), http.MethodGet, "", "", sb.ID, &sb)
	want := &api.SandboxPrivate{Group: "g", Name: "n", Callers: []api.SandboxPrivateCaller{{App: "orders", Environment: "production"}}, Apps: []api.SandboxPrivateApp{
		{App: "billing", Environment: "production", Host: "billing.internal"},
		{App: "billing", Environment: "staging", Host: "billing.staging.internal"},
	}}
	if !reflect.DeepEqual(sb.Private, want) {
		t.Fatalf("view = %+v", sb.Private)
	}
}
