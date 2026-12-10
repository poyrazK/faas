// adr: 20261209153953 §1 — a session records the stored API key that created
// it; a sign-in (console session or the `gregale login` key) records none.
package sandboxes_test

import (
	"context"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestCreatorKeyID(t *testing.T) {
	const id = "00000000-0000-4000-8000-0000000000a1"
	acct := state.Account{ID: "00000000-0000-4000-8000-0000000000a2"}
	for _, tc := range []struct {
		name string
		key  *state.APIKey
		want string
	}{
		{"agent key", &state.APIKey{ID: id, Label: "agent", Scopes: []string{api.ScopeAgent}}, id},
		{"mcp login", &state.APIKey{ID: id, Label: api.MCPLoginKeyLabel}, id},
		{"cli login", &state.APIKey{ID: id, Label: api.CLILoginKeyLabel}, ""},
		{"console session", nil, ""},
		{"unstored key", &state.APIKey{ID: "callback"}, ""},
	} {
		ctx := middleware.WithPrincipal(context.Background(), acct, tc.key, nil)
		if got := sandboxes.CreatorKeyID(ctx); got != tc.want {
			t.Errorf("%s: creator = %q, want %q", tc.name, got, tc.want)
		}
	}
}
