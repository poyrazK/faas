package agentoffers_test

// adr: 20261222164500 — the hosted page works only while its seller's
// account does, and its cookie alone is not enough to write.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentoffers"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (s fakeStore) PageSession(context.Context, string) (agentstore.PageSession, error) {
	return agentstore.PageSession{ID: "session", AccountID: "acct", TenantID: "tenant", Scopes: []string{api.ScopePlatformTenantAgentsRead}}, nil
}

func TestPageSessionGuards(t *testing.T) {
	cookie := "__Host-gregale_agents=" + strings.Repeat("A", 43)
	tests := []struct {
		name, method, cookie string
		status               state.AccountStatus
		want                 int
	}{
		{"open", http.MethodGet, cookie, state.AccountActive, http.StatusOK},
		{"seller past due", http.MethodGet, cookie, state.AccountPastDue, http.StatusOK},
		{"seller suspended", http.MethodGet, cookie, state.AccountSuspended, http.StatusConflict},
		{"no cookie", http.MethodGet, "", state.AccountActive, http.StatusUnauthorized},
		{"not a secret", http.MethodGet, "__Host-gregale_agents=x", state.AccountActive, http.StatusUnauthorized},
		{"write without a CSRF token", http.MethodPost, cookie, state.AccountActive, http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &agentoffers.Service{Host: &fake{status: tt.status}}
			req := httptest.NewRequest(tt.method, agentoffers.PagePath+"/self/agents", nil)
			req.Header.Set("Cookie", tt.cookie)
			rec := httptest.NewRecorder()
			s.WithPageSession(func(w http.ResponseWriter, r *http.Request, acct state.Account) {
				if acct.ID != "acct" {
					t.Errorf("account = %q", acct.ID)
				}
				w.WriteHeader(http.StatusOK)
			})(rec, req)
			if rec.Code != tt.want {
				t.Fatalf("status = %d %s, want %d", rec.Code, rec.Body, tt.want)
			}
		})
	}
}
