package agentcontexts_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentcontexts"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestHandlerContextBindings(t *testing.T) {
	st, pool := openStoreWithPool(t)
	const (
		appID = "aaaaaaaa-0000-0000-0000-000000000001"
		aiInt = "bbbbbbbb-0000-0000-0000-000000000001"
	)
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO apps (id, account_id, slug) VALUES ($1, $2, 'web')`, []any{appID, acctID}},
		{`INSERT INTO outbound_integrations (id, account_id, name, ai_provider) VALUES ($1, $2, 'openai', 'openai')`, []any{aiInt, acctID}},
		{`INSERT INTO outbound_app_bindings (account_id, app_id, integration_id) VALUES ($1, $2, $3)`, []any{acctID, appID, aiInt}},
	} {
		if _, err := pool.Exec(context.Background(), q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	h := &agentcontexts.Handler{Store: st, LoadApp: func(w http.ResponseWriter, _ *http.Request, _ state.Account, slug string) (state.App, bool) {
		if slug != "web" {
			http.Error(w, "no app", http.StatusNotFound)
			return state.App{}, false
		}
		return state.App{ID: appID, Slug: "web"}, true
	}}
	srv := server(t, h)
	if resp, body := do(t, "POST", srv.URL+"/v1/agent-context-packages/frontend/versions", tgz(t, map[string]string{"instructions/ui.md": "Use Dialog.\n"}), nil); resp.StatusCode != http.StatusCreated {
		t.Fatalf("push: %d %s", resp.StatusCode, body)
	}
	base := srv.URL + "/v1/agent-context-bindings"

	var b api.AgentContextBinding
	if resp, body := do(t, "PUT", base+"/web/"+aiInt, strings.NewReader(`{"context":"frontend@live"}`), &b); resp.StatusCode != http.StatusOK ||
		b.App != "web" || b.Context != "frontend@live" || b.Inject != "pinned" {
		t.Fatalf("put: %d %s", resp.StatusCode, body)
	}
	var list api.AgentContextBindingList
	if resp, body := do(t, "GET", base, nil, &list); resp.StatusCode != http.StatusOK || len(list.Bindings) != 1 || list.Bindings[0].IntegrationName != "openai" {
		t.Fatalf("list: %d %s", resp.StatusCode, body)
	}
	for _, tc := range []struct {
		method, url, body string
		code              int
		want              string
	}{
		{"PUT", base + "/web/" + aiInt, `{"context":"Bad Name"}`, http.StatusBadRequest, api.CodeValidation},
		{"PUT", base + "/web/" + aiInt, `{"context":"frontend@1","inject":"all"}`, http.StatusBadRequest, api.CodeValidation},
		{"PUT", base + "/web/" + aiInt, `{"context":"ghost@live"}`, http.StatusNotFound, "agent_context_not_found"},
		{"PUT", base + "/web/not-a-uuid", `{"context":"frontend@1"}`, http.StatusNotFound, "agent_context_binding_not_found"},
		{"PUT", base + "/nope/" + aiInt, `{"context":"frontend@1"}`, http.StatusNotFound, "no app"},
	} {
		resp, got := do(t, tc.method, tc.url, strings.NewReader(tc.body), nil)
		if resp.StatusCode != tc.code || !strings.Contains(got, tc.want) {
			t.Errorf("%s %s %s = %d %s; want %d %s", tc.method, tc.url, tc.body, resp.StatusCode, got, tc.code, tc.want)
		}
	}
	if resp, body := do(t, "DELETE", base+"/web/"+aiInt, nil, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: %d %s", resp.StatusCode, body)
	}
	if resp, _ := do(t, "DELETE", base+"/web/"+aiInt, nil, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("second delete = %d", resp.StatusCode)
	}
}
