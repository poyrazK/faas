package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

const validAgentRunToken = "fp_run_0123456789abcdef0123456789abcdef0123456789abcdef"

// ADR-20261211105719: a keyless CI run token authenticates as its agent key
// and is refused once the key is revoked; a run token's row never serves an
// fp_oidc_ bearer.
func TestRequireSession_AgentRunToken(t *testing.T) {
	agentKey := mkKey("key-1", api.ScopeAgent, api.ScopeDeployWrite)
	agentKey.AgentRunTokenID = "tok-1"
	cases := []struct {
		name   string
		bearer string
		result authResult
		status int
		code   string
	}{
		{name: "acts as its key", bearer: validAgentRunToken, result: authResult{acct: mkActiveAccount("acct-1"), key: agentKey}, status: http.StatusOK},
		{name: "revoked key", bearer: validAgentRunToken, result: authResult{key: state.APIKey{ID: "key-1", AccountID: "acct-1"}, err: state.ErrAPIKeyRevoked},
			status: http.StatusUnauthorized, code: api.ErrAPIKeyRevoked().Code},
		{name: "expired key", bearer: validAgentRunToken, result: authResult{key: state.APIKey{ID: "key-1", AccountID: "acct-1"}, err: state.ErrAPIKeyExpired},
			status: http.StatusUnauthorized, code: api.ErrAPIKeyExpired().Code},
		{name: "unknown token", bearer: validAgentRunToken, status: http.StatusUnauthorized},
		{name: "a run token row behind an OIDC bearer", bearer: validOIDCBearerKey, result: authResult{acct: mkActiveAccount("acct-1"), key: agentKey},
			status: http.StatusUnauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			authn := newFakeAuthn()
			if tc.result.key.ID != "" {
				authn.authOIDC[string(api.HashAPIKey(tc.bearer))] = tc.result
			}
			mw := newMW(t, authn, nil, nil, nil)
			h := mw.RequireSession(func(w http.ResponseWriter, r *http.Request, acct state.Account) {
				_, key, ok := authmw.AccountFromContext(r)
				if !ok || key == nil || key.ID != "key-1" || key.AgentRunTokenID != "tok-1" || acct.ID != "acct-1" {
					t.Errorf("principal = %+v, account %s", key, acct.ID)
				}
				w.WriteHeader(http.StatusOK)
			})
			rec := httptest.NewRecorder()
			h(rec, mkRequest("GET", "/v1/apps", map[string]string{"Authorization": "Bearer " + tc.bearer}, nil))
			if rec.Code != tc.status || tc.code != "" && !strings.Contains(rec.Body.String(), tc.code) {
				t.Fatalf("status %d (want %d): %s", rec.Code, tc.status, rec.Body)
			}
		})
	}
}
