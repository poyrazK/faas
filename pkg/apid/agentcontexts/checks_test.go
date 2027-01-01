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

func TestHandlerChecks(t *testing.T) {
	st, pool := openStoreWithPool(t)
	h := &agentcontexts.Handler{Store: st}
	srv := server(t, h)
	git := srv.URL + "/v1/agent-context-packages/shop/git"
	url := git + "/checks"
	const body = `{"suite":{"checkpoint":"base","run":["./agent.sh"],"tasks":[{"name":"greet","prompt":"Greet."}]}}`
	if resp, out := do(t, "PUT", url, strings.NewReader(body), nil); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("no checkpoints on the host: %d %s", resp.StatusCode, out)
	}
	h.SuiteCheckpoint = func(_ *http.Request, _ state.Account, ref string) *api.Problem {
		if ref != "base" {
			return api.ErrSandboxCheckpointNotFound(ref)
		}
		return nil
	}
	for _, m := range []string{"PUT", "GET", "DELETE"} {
		if resp, out := do(t, m, url, strings.NewReader(body), nil); resp.StatusCode != http.StatusNotFound || !strings.Contains(out, "agent_context_git_source_not_found") {
			t.Fatalf("%s without a branch: %d %s", m, resp.StatusCode, out)
		}
	}
	if _, err := pool.Exec(context.Background(), `INSERT INTO github_installations (account_id, installation_id) VALUES ($1, 42)`, acctID); err != nil {
		t.Fatal(err)
	}
	if resp, out := do(t, "PUT", git, strings.NewReader(`{"repository":"acme/shop"}`), nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("connect: %d %s", resp.StatusCode, out)
	}
	for name, tc := range map[string]struct {
		body   string
		status int
	}{
		"bad body":     {`{`, http.StatusBadRequest},
		"a version":    {strings.Replace(body, `"checkpoint"`, `"version":2,"checkpoint"`, 1), http.StatusBadRequest},
		"no suite":     {`{}`, http.StatusBadRequest},
		"cost too low": {strings.Replace(body, `{"suite"`, `{"max_cost_millicents":1,"suite"`, 1), http.StatusBadRequest},
		"checkpoint":   {strings.Replace(body, `"base"`, `"gone"`, 1), http.StatusNotFound},
	} {
		if resp, out := do(t, "PUT", url, strings.NewReader(tc.body), nil); resp.StatusCode != tc.status {
			t.Errorf("%s: %d %s", name, resp.StatusCode, out)
		}
	}
	var got api.AgentContextChecks
	if resp, out := do(t, "PUT", url, strings.NewReader(body), &got); resp.StatusCode != http.StatusOK || !got.Enabled ||
		got.MaxCostMillicents != api.AgentContextCheckMaxCostDefaultMillicents || *got.Suite.Trials != api.AgentContextSuiteTrialsDefault {
		t.Fatalf("put: %d %s", resp.StatusCode, out)
	}
	if resp, out := do(t, "GET", url+"/11111111-1111-1111-1111-111111111111", nil, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown check: %d %s", resp.StatusCode, out)
	}
	if resp, _ := do(t, "DELETE", url, nil, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: %d", resp.StatusCode)
	}
	got = api.AgentContextChecks{}
	if resp, out := do(t, "GET", url, nil, &got); resp.StatusCode != http.StatusOK || got.Enabled || got.Suite != nil {
		t.Fatalf("after delete: %d %s", resp.StatusCode, out)
	}
}
