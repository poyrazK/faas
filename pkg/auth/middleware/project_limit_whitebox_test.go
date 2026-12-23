// adr: 20261104085712, 20261223190000
package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type oneProjectLimit struct{ Authenticator }

func (oneProjectLimit) APIKeyProjectLimit(context.Context, string) ([]string, bool, error) {
	return []string{"proj-a"}, true, nil
}

// A key limited to some projects may report a docs problem, which names no
// app or project; it still reaches no other account-wide route.
func TestProjectLimitedKeyMayReportDocs(t *testing.T) {
	for pattern, refused := range map[string]bool{"POST /v1/docs/feedback": false, "GET /v1/admin/docs-feedback": true} {
		m := &Middleware{Authn: oneProjectLimit{}}
		key := state.APIKey{ID: "agent", Scopes: []string{api.ScopeAgent, api.ScopeDeployWrite}}
		req := httptest.NewRequest(http.MethodPost, "/", nil)
		req.Pattern = pattern
		if got := m.limitKeyToProjects(httptest.NewRecorder(), req, state.Account{ID: "acct"}, &key); got != refused {
			t.Errorf("%s refused = %v, want %v", pattern, got, refused)
		}
		if !key.ProjectLimited {
			t.Errorf("%s: the key was not limited", pattern)
		}
	}
}
