// adr: 20261223130000 §1 — private access is admitted behind its switches:
// app calls only for a caller that may read the account's apps, and never
// for a platform tenant.
package sandboxes_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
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
	f.h.PrivateApps, f.h.PrivateGroups = true, true
	_, _, sb := f.createAs(nil, `{"preset":"codex","private":{"apps":[{"app":"billing"},{"app":"billing","environment":"staging"}],"group":"g","name":"n"}}`)
	f.store.sessions[0].Private = f.store.admitted.Private
	f.call(t, f.h.Get, pro(), http.MethodGet, "", "", sb.ID, &sb)
	want := &api.SandboxPrivate{Group: "g", Name: "n", Apps: []api.SandboxPrivateApp{
		{App: "billing", Environment: "production", Host: "billing.internal"},
		{App: "billing", Environment: "staging", Host: "billing.staging.internal"},
	}}
	if !reflect.DeepEqual(sb.Private, want) {
		t.Fatalf("view = %+v", sb.Private)
	}
}
