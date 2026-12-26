// adr: 20261223213000 — a session with an OIDC identity is started and
// entered only with the sandboxes:identity scope, is ephemeral, and is never
// copied.
package sandboxes_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (f *fakeStore) SandboxIdentityEnabled(context.Context) (bool, error) { return f.identities, nil }

func identityKey(scopes ...string) *state.APIKey {
	return &state.APIKey{ID: sandboxCLIAccountKeyID, Scopes: scopes}
}

func TestIdentityNeedsItsOwnScope(t *testing.T) {
	writer := identityKey(api.ScopeSandboxesWrite)
	both := identityKey(api.ScopeSandboxesWrite, api.ScopeSandboxesIdentity)
	free := state.Account{ID: account, Plan: api.PlanFree}
	for name, tc := range map[string]struct {
		acct state.Account
		key  *state.APIKey
		body string
		off  bool
		want int
	}{
		"signed in":           {pro(), nil, `"identity":"ci-runner"`, false, http.StatusCreated},
		"both scopes":         {pro(), both, `"identity":"ci-runner"`, false, http.StatusCreated},
		"admin key":           {pro(), identityKey(api.ScopeAdmin), `"identity":"ci-runner"`, false, http.StatusCreated},
		"sandbox key":         {pro(), writer, `"identity":"ci-runner"`, false, http.StatusForbidden},
		"deploy key":          {pro(), identityKey(api.ScopeDeployWrite), `"identity":"ci-runner"`, false, http.StatusForbidden},
		"project key":         {pro(), &state.APIKey{ID: sandboxCLIAccountKeyID, ProjectLimited: true, Scopes: both.Scopes}, `"identity":"ci-runner"`, false, http.StatusForbidden},
		"bad name":            {pro(), both, `"identity":"ci:admin"`, false, http.StatusBadRequest},
		"switched off":        {pro(), both, `"identity":"ci-runner"`, true, http.StatusUnprocessableEntity},
		"no identity, no ask": {pro(), writer, `"labels":{}`, true, http.StatusCreated},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.store.identities = !tc.off
			r := httptest.NewRequest(http.MethodPost, "/v1/sandboxes", strings.NewReader(`{"preset":"codex",`+tc.body+`}`))
			r = r.WithContext(middleware.WithPrincipal(r.Context(), tc.acct, tc.key, nil))
			w := httptest.NewRecorder()
			f.h.Create(w, r, tc.acct)
			if w.Code != tc.want {
				t.Fatalf("got %d, want %d: %s", w.Code, tc.want, w.Body)
			}
			if want := strings.Contains(tc.body, "ci-runner"); tc.want == http.StatusCreated && (f.store.admitted.Identity == "ci-runner") != want {
				t.Fatalf("admitted identity %q", f.store.admitted.Identity)
			}
		})
	}
	t.Run("free plan", func(t *testing.T) {
		f := newFixture(t)
		f.store.identities = true
		r := httptest.NewRequest(http.MethodPost, "/v1/sandboxes", strings.NewReader(`{"preset":"codex","identity":"ci-runner"}`))
		r = r.WithContext(middleware.WithPrincipal(r.Context(), free, nil, nil))
		w := httptest.NewRecorder()
		if f.h.Create(w, r, free); w.Code < 400 || f.store.admitted.Identity != "" {
			t.Fatalf("free = %d %s", w.Code, w.Body)
		}
	})
}

func TestIdentitySessionIsClosedToOtherKeys(t *testing.T) {
	f := newFixture(t)
	f.h.PreviewDomain, f.h.Persistent = previewDomain, true
	sb, code := f.create(t, pro(), `{"preset":"codex"}`)
	if code != http.StatusCreated {
		t.Fatalf("create = %d", code)
	}
	f.store.sessions[0].State, f.store.sessions[0].Identity = agentstore.SandboxReady, "ci-runner"
	call := func(h func(http.ResponseWriter, *http.Request, state.Account), key *state.APIKey, method, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/v1/sandboxes/"+sb.ID, strings.NewReader(body))
		r.SetPathValue("id", sb.ID)
		w := httptest.NewRecorder()
		h(w, r.WithContext(middleware.WithPrincipal(r.Context(), pro(), key, nil)), pro())
		return w
	}
	writer := identityKey(api.ScopeSandboxesWrite, api.ScopeDeployWrite, api.ScopeAppsRead)
	both := identityKey(api.ScopeSandboxesWrite, api.ScopeSandboxesIdentity)
	for name, tc := range map[string]struct {
		h            func(http.ResponseWriter, *http.Request, state.Account)
		method, body string
	}{
		"get":      {f.h.Get, http.MethodGet, ""},
		"port":     {f.h.ExposePort, http.MethodPost, `{"port":3000}`},
		"checkout": {f.h.Checkout, http.MethodPost, `{"repository":"acme/api"}`},
		"fork":     {f.h.Fork, http.MethodPost, `{"count":1}`},
	} {
		if w := call(tc.h, writer, tc.method, tc.body); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), `"token"`) {
			t.Errorf("%s with a sandbox key = %d %s", name, w.Code, w.Body)
		}
	}
	// Reports about the session give no way into it.
	f.h.BrowserRequestRules = true
	f.store.sessions[0].Browser = true
	reader := identityKey(api.ScopeSandboxesRead)
	for name, h := range map[string]func(http.ResponseWriter, *http.Request, state.Account){
		"usage": f.h.Usage, "runs": f.h.ListRuns, "request rules": f.h.GetRequestRules,
	} {
		if w := call(h, reader, http.MethodGet, ""); w.Code == http.StatusForbidden {
			t.Errorf("%s with a read key = %d %s", name, w.Code, w.Body)
		}
	}
	if w := call(f.h.PutRequestRules, writer, http.MethodPut, `{"rules":[]}`); w.Code != http.StatusForbidden {
		t.Errorf("changing request rules with a sandbox key = %d %s", w.Code, w.Body)
	}
	f.store.sessions[0].Browser = false
	if w := call(f.h.Get, both, http.MethodGet, ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"token"`) || !strings.Contains(w.Body.String(), `"identity":"ci-runner"`) {
		t.Errorf("get with the identity scope = %d %s", w.Code, w.Body)
	}
	if w := call(f.h.Fork, both, http.MethodPost, `{"count":1}`); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "cannot be forked") {
		t.Errorf("fork with the identity scope = %d %s", w.Code, w.Body)
	}
}

// adr: 20261223213000, 20261224200000 §1 — only a create that names an
// identity or may answer with an open session gets a stored response of its own; every other keeps the key an older apid stored it under.
func TestIdentityIdempotencyKey(t *testing.T) {
	keyFor := func(caller *state.APIKey, body string) string {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/v1/sandboxes", strings.NewReader(body))
		r = r.WithContext(middleware.WithPrincipal(r.Context(), pro(), caller, nil))
		got := sandboxes.IdentityIdempotencyKey(r, pro(), "k")
		if left, err := io.ReadAll(r.Body); err != nil || string(left) != body {
			t.Errorf("%.40s: the handler reads %d bytes, %v", body, len(left), err)
		}
		return got
	}
	writer, both := identityKey(api.ScopeSandboxesWrite), identityKey(api.ScopeSandboxesWrite, api.ScopeSandboxesIdentity)
	for body, own := range map[string]bool{
		`{}`: false, `{"preset":"codex"}`: false, `{"identity":""}`: false, `{"name":"triage"}`: false, `{"name":"triage","get_or_create":true}`: true, `{"count":2,"identity":"ci-runner"}`: true,
		`{"IDENTITY":"ci-runner"}`: true, `{"identity":"ci-runner"`: true, `{"a":"` + strings.Repeat("x", 17<<10) + `"}`: true,
	} {
		plain, allowed := keyFor(writer, body), keyFor(both, body)
		if (plain != "k") != own || (allowed != "k") != own || (plain != allowed) != own {
			t.Errorf("%.40s: keys %q and %q", body, plain, allowed)
		}
	}
}

// adr: 20261224200000 §1 — get_or_create is a way into the open session, so
// it needs the scope too, and never answers with another identity's session.
func TestGetOrCreateRespectsTheIdentity(t *testing.T) {
	writer := identityKey(api.ScopeSandboxesWrite)
	both := identityKey(api.ScopeSandboxesWrite, api.ScopeSandboxesIdentity)
	for name, tc := range map[string]struct {
		key       *state.APIKey
		open, ask string
		want      int
	}{
		"sandbox key, identity session":   {writer, "ci-runner", "", http.StatusForbidden},
		"both scopes, identity session":   {both, "ci-runner", "", http.StatusOK},
		"both scopes, same identity":      {both, "ci-runner", "ci-runner", http.StatusOK},
		"both scopes, another identity":   {both, "ci-runner", "deployer", http.StatusConflict},
		"both scopes, no identity on it":  {both, "", "ci-runner", http.StatusConflict},
		"sandbox key, session without it": {writer, "", "", http.StatusOK},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.store.identities = true
			if _, code := f.create(t, pro(), `{"preset":"codex","name":"triage"}`); code != http.StatusCreated {
				t.Fatalf("create = %d", code)
			}
			f.store.sessions[0].State, f.store.sessions[0].Identity = agentstore.SandboxReady, tc.open
			r := httptest.NewRequest(http.MethodPost, "/v1/sandboxes",
				strings.NewReader(`{"preset":"codex","name":"triage","get_or_create":true,"identity":"`+tc.ask+`"}`))
			w := httptest.NewRecorder()
			f.h.Create(w, r.WithContext(middleware.WithPrincipal(r.Context(), pro(), tc.key, nil)), pro())
			if w.Code != tc.want || strings.Contains(w.Body.String(), `"token"`) != (tc.want == http.StatusOK) {
				t.Fatalf("got %d, want %d: %s", w.Code, tc.want, w.Body)
			}
			if len(f.store.sessions) != 1 {
				t.Fatalf("%d sessions, want the open one only", len(f.store.sessions))
			}
		})
	}
}
