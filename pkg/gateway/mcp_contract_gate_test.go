package gateway

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
)

// adr: 20261127191645 — the deploy gate of a listed MCP server reaches a
// gateway-only candidate without a client credential, and nobody else does.
func TestMCPContractGatePassesTheAccessPolicy(t *testing.T) {
	app := App{ID: "app-1", AccountID: "acct-1"}
	b := NewPGBackend(nil, nil, nil)
	b.AuthorizeDeploymentSmoke(app.ID, "dep-1", "token-1", time.Now().Add(time.Minute))
	h := &Handler{backend: b}
	for _, tc := range []struct {
		name, token, contract string
		admitted              bool
	}{
		{"the gate", "token-1", "1", true},
		{"a client copying the header", "", "1", false},
		{"a wrong smoke token", "token-2", "1", false},
		{"another platform check", "token-1", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := mcpConsumerRequest(http.MethodPost, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
			r.Header.Set(apihostingreceipt.PlatformSmokeHeader, "1")
			r.Header.Set(apihostingreceipt.PlatformSmokeDeploymentHeader, "dep-1")
			r.Header.Set(apihostingreceipt.PlatformSmokeTokenHeader, tc.token)
			r.Header.Set(apihostingreceipt.PlatformMCPContractHeader, tc.contract)
			w := httptest.NewRecorder()
			handled := h.applyMCPResourcePolicy(w, r, app, consumerKeyMCPRule())
			if handled == tc.admitted || (r.Header.Get(api.MCPGatewayAuthorizedHeader) != "") != tc.admitted || handled && w.Code != http.StatusUnauthorized {
				t.Fatalf("handled=%v status=%d mark=%q, want admitted %v", handled, w.Code, r.Header.Get(api.MCPGatewayAuthorizedHeader), tc.admitted)
			}
		})
	}
}
