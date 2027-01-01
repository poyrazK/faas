package agentcontexts_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentcontexts"
)

func TestHandlerGitSource(t *testing.T) {
	st, pool := openStoreWithPool(t)
	srv := server(t, &agentcontexts.Handler{Store: st})
	url := srv.URL + "/v1/agent-context-packages/shop/git"
	body := func() *strings.Reader { return strings.NewReader(`{"repository":"acme/shop","path":"ctx"}`) }
	if resp, got := do(t, "PUT", url, body(), nil); resp.StatusCode != http.StatusConflict || !strings.Contains(got, "agent_context_installation_missing") {
		t.Fatalf("put without an installation: %d %s", resp.StatusCode, got)
	}
	if _, err := pool.Exec(context.Background(), `INSERT INTO github_installations (account_id, installation_id) VALUES ($1, 42)`, acctID); err != nil {
		t.Fatal(err)
	}
	var src api.AgentContextGitSource
	if resp, got := do(t, "PUT", url, body(), &src); resp.StatusCode != http.StatusOK || src.Branch != "main" || src.InstallationID != 42 || src.State != api.AgentContextGitSyncPending {
		t.Fatalf("put: %d %s", resp.StatusCode, got)
	}
	if resp, got := do(t, "GET", url, nil, &src); resp.StatusCode != http.StatusOK || src.Path != "ctx" || src.Repository != "acme/shop" {
		t.Fatalf("get: %d %s", resp.StatusCode, got)
	}
	if resp, got := do(t, "POST", url+"/sync", nil, &src); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("sync: %d %s", resp.StatusCode, got)
	}
	for name, bad := range map[string]string{"no repository": `{}`, "not a repository": `{"repository":"shop"}`, "path escapes": `{"repository":"acme/shop","path":"../x"}`} {
		if resp, got := do(t, "PUT", url, strings.NewReader(bad), nil); resp.StatusCode < 400 || resp.StatusCode >= 500 {
			t.Errorf("%s: %d %s", name, resp.StatusCode, got)
		}
	}
	if resp, _ := do(t, "DELETE", url, nil, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: %d", resp.StatusCode)
	}
	for _, m := range []string{"GET", "DELETE"} {
		if resp, got := do(t, m, url, nil, nil); resp.StatusCode != http.StatusNotFound || !strings.Contains(got, "agent_context_git_source_not_found") {
			t.Errorf("%s after delete: %d %s", m, resp.StatusCode, got)
		}
	}
}

func TestHandlerAgentBinding(t *testing.T) {
	st, pool := openStoreWithPool(t)
	srv := server(t, &agentcontexts.Handler{Store: st})
	if _, err := pool.Exec(context.Background(), `INSERT INTO agents (id, account_id, name) VALUES ('cccccccc-0000-0000-0000-000000000001', $1, 'triage')`, acctID); err != nil {
		t.Fatal(err)
	}
	do(t, "POST", srv.URL+"/v1/agent-context-packages/reviews/versions", tgz(t, map[string]string{"instructions/a.md": "Be kind.\n"}), nil)
	base := srv.URL + "/v1/agent-context-agent-bindings/"
	var b api.AgentContextBinding
	if resp, got := do(t, "PUT", base+"triage", strings.NewReader(`{"context":"reviews@live"}`), &b); resp.StatusCode != http.StatusOK || b.Agent != "triage" || strings.Contains(got, `"app"`) {
		t.Fatalf("put: %d %s", resp.StatusCode, got)
	}
	if resp, _ := do(t, "PUT", base+"nope", strings.NewReader(`{"context":"reviews@live"}`), nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown agent: %d", resp.StatusCode)
	}
	if resp, _ := do(t, "PUT", base+"triage", strings.NewReader(`{"context":"Bad Name"}`), nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad reference: %d", resp.StatusCode)
	}
	for _, want := range []int{http.StatusNoContent, http.StatusNotFound} {
		if resp, _ := do(t, "DELETE", base+"triage", nil, nil); resp.StatusCode != want {
			t.Fatalf("delete: %d, want %d", resp.StatusCode, want)
		}
	}
}
