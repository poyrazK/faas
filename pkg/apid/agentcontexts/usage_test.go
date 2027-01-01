package agentcontexts_test

import (
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentcontexts"
)

// adr: 20261218233807
func TestUsageRoute(t *testing.T) {
	srv := server(t, &agentcontexts.Handler{Store: openStore(t)})
	base := srv.URL + "/v1/agent-context-packages/shop"
	if resp, body := do(t, "POST", base+"/versions?live=true", tgz(t, map[string]string{"instructions/ui.md": "Use Dialog.\n"}), nil); resp.StatusCode != http.StatusCreated {
		t.Fatalf("push: %d %s", resp.StatusCode, body)
	}
	if resp, body := doRun(t, "GET", base+"/versions/live/files/instructions/ui.md", "task-1", nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("read: %d %s", resp.StatusCode, body)
	}
	for query, want := range map[string]int{
		"": http.StatusOK, "?version=1&days=30": http.StatusOK, "?version=live": http.StatusOK,
		"?version=0": http.StatusBadRequest, "?version=x": http.StatusBadRequest, "?version=7": http.StatusNotFound,
		"?days=0": http.StatusBadRequest, "?days=31": http.StatusBadRequest, "?days=x": http.StatusBadRequest,
	} {
		var u api.AgentContextUsage
		resp, body := do(t, "GET", base+"/usage"+query, nil, &u)
		if resp.StatusCode != want {
			t.Errorf("usage%s = %d %s, want %d", query, resp.StatusCode, body, want)
			continue
		}
		if want == http.StatusOK && (u.Version != 1 || u.Runs != 1 || len(u.Files) != 1 || u.Files[0].RunsRead != 1) {
			t.Errorf("usage%s = %s", query, body)
		}
	}
}
