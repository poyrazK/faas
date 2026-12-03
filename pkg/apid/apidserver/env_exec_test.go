package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/pquerna/otp/totp"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

type fakeEnvExec struct{ calls []string }

func (f *fakeEnvExec) OpenAppSecretsForDeveloper(_ context.Context, appID, scope, userID string) (map[string]string, error) {
	f.calls = append(f.calls, scope)
	return map[string]string{"API_TOKEN": "tok-" + scope, "LOG_LEVEL": "sealed-wins"}, nil
}

// ADR-20261128195037 §3: env exec opens a non-production scope's values for
// a person with a fresh authenticator check, never for an API key, and never
// production; plain values merge under sealed ones; the answer is not cached.
func TestEnvExecOpensNonProductionScopes(t *testing.T) {
	env := apidserver.Setup(t, api.PlanPro)
	appID := apidserver.MustSeedApp(t, env, "exec-app")
	opener := &fakeEnvExec{}
	(*env.S()).SetEnvExecForTest(opener)
	store := *env.Store()
	seedExecVars(t, store, env.Acct().ID, appID)
	cookieAt := func(stepUp time.Time) *http.Cookie {
		sid := uuid.NewString()
		if _, err := store.CreateSession(t.Context(), sid, env.Acct().ID, "192.0.2.41", "env-exec-test"); err != nil {
			t.Fatal(err)
		}
		token, err := (*(*env.S()).Sessions()).IssueWithSessionAndBindingHashAndStepUp(sid, env.Acct().ID, "", stepUp, false)
		if err != nil {
			t.Fatal(err)
		}
		return &http.Cookie{Name: apidserver.SessionCookie, Value: token}
	}
	send := func(scope string, cookie *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/apps/exec-app/env/exec?scope="+scope, nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		(*env.H()).ServeHTTP(rec, req)
		return rec
	}

	// A key with no authenticator code is asked for one.
	apidserver.AssertProblem(t, env.Do(t, http.MethodPost, "/v1/apps/exec-app/env/exec?scope=staging", nil, nil), http.StatusForbidden, api.CodeEnvExecMFACodeRequired)
	apidserver.AssertProblem(t, send("staging", cookieAt(time.Now().Add(-20*time.Minute))), http.StatusForbidden, api.CodeStepUpRequired)
	for _, scope := range []string{"production", "default"} {
		apidserver.AssertProblem(t, send(scope, cookieAt(time.Now())), http.StatusForbidden, api.CodeEnvExecProductionRefused)
	}
	// A mistyped environment is refused, not run with production's plain values.
	apidserver.AssertProblem(t, send("stagign", cookieAt(time.Now())), http.StatusNotFound, api.CodeNotFound)
	if len(opener.calls) != 0 {
		t.Fatalf("refused requests reached secretd: %v", opener.calls)
	}

	rec := send("staging", cookieAt(time.Now()))
	if rec.Code != http.StatusOK {
		t.Fatalf("staging = %d %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	assertExecVars(t, rec)
}

// ADR-20261128195037 §3.3: from the CLI, the person's own full-access key
// opens values only with a current authenticator code, each code once; keys
// limited to an app or project never do.
func TestEnvExecKeyNeedsCurrentAuthenticatorCode(t *testing.T) {
	e := apidserver.SetupWithMFA(t, api.PlanPro, false, false)
	_, secret, _ := e.GenerateEnrolledAccount(t)
	store := *e.Store()
	acct := *e.Acct()
	appID := apidserver.MustSeedAppFor(t, store, acct.ID, "exec-app")
	seedExecVars(t, store, acct.ID, appID)
	opener := &fakeEnvExec{}
	(*e.Srv()).SetEnvExecForTest(opener)
	mint := func(scopes []string) string {
		key, hash, err := api.GenerateAPIKey()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateAPIKey(t.Context(), acct.ID, hash, "cli-login", scopes); err != nil {
			t.Fatal(err)
		}
		return key
	}
	send := func(key, code string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/apps/exec-app/env/exec?scope=staging", nil)
		req.Header.Set("Authorization", "Bearer "+key)
		if code != "" {
			req.Header.Set(api.EnvExecMFACodeHeader, code)
		}
		rec := httptest.NewRecorder()
		(*e.H()).ServeHTTP(rec, req)
		return rec
	}
	full := mint(api.ScopesAdminOnly)
	narrow := mint([]string{api.ScopeDeployWrite})
	code, err := totp.GenerateCode(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}

	apidserver.AssertProblem(t, send(full, ""), http.StatusForbidden, api.CodeEnvExecMFACodeRequired)
	apidserver.AssertProblem(t, send(full, "000000"), http.StatusUnauthorized, api.CodeMFAInvalidCode)
	apidserver.AssertProblem(t, send(narrow, code), http.StatusForbidden, api.CodeEnvExecSessionRequired)
	if len(opener.calls) != 0 {
		t.Fatalf("refused requests reached secretd: %v", opener.calls)
	}
	rec := send(full, code)
	if rec.Code != http.StatusOK {
		t.Fatalf("key with code = %d %s", rec.Code, rec.Body)
	}
	assertExecVars(t, rec)
	// The same code never opens twice.
	apidserver.AssertProblem(t, send(full, code), http.StatusUnauthorized, api.CodeMFAInvalidCode)
}

func seedExecVars(t *testing.T, store interface {
	UpsertAppEnvInScope(ctx context.Context, accountID, appID, scope, key, value string) error
}, accountID, appID string) {
	t.Helper()
	for k, v := range map[string]string{"LOG_LEVEL": "debug", "REGION": "us"} {
		if err := store.UpsertAppEnvInScope(t.Context(), accountID, appID, "staging", k, v); err != nil {
			t.Fatal(err)
		}
	}
}

// assertExecVars checks a staging open: sealed values win over plain ones.
func assertExecVars(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	var out api.EnvExecResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"API_TOKEN": "tok-staging", "LOG_LEVEL": "sealed-wins", "REGION": "us"}
	if len(out.Variables) != len(want) {
		t.Fatalf("variables = %v, want %v", out.Variables, want)
	}
	for k, v := range want {
		if out.Variables[k] != v {
			t.Fatalf("variables = %v, want %v", out.Variables, want)
		}
	}
	if len(out.SealedKeys) != 2 || out.SealedKeys[0] != "API_TOKEN" || out.SealedKeys[1] != "LOG_LEVEL" {
		t.Fatalf("sealed keys = %v", out.SealedKeys)
	}
}
