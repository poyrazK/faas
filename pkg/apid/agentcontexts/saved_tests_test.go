// adr: 20261218233807
package agentcontexts_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentcontexts"
	"github.com/onebox-faas/faas/pkg/state"
)

// Amendment 18 — saving a package's tests, and changing one task.
func TestHandlerTests(t *testing.T) {
	st, _ := openStoreWithPool(t)
	h := &agentcontexts.Handler{Store: st, SuiteCheckpoint: func(*http.Request, state.Account, string) *api.Problem { return nil }}
	pkg := server(t, h).URL + "/v1/agent-context-packages/shop"
	const suite = `{"checkpoint":"base","run":["./agent.sh"],"tasks":[{"name":"greet","prompt":"Greet."}]}`
	const body = `{"suite":` + suite + `,"automatic":true}`
	if resp, out := do(t, "PUT", pkg+"/tests", strings.NewReader(body), nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("no package: %d %s", resp.StatusCode, out)
	}
	if resp, out := do(t, "POST", pkg+"/versions?live=true", tgz(t, map[string]string{"instructions/tone.md": "Be formal.\n"}), nil); resp.StatusCode != http.StatusCreated {
		t.Fatalf("push: %d %s", resp.StatusCode, out)
	}
	const task = `{"name":"dialog","prompt":"Add a dialog.","check":["npm","test"],"from_run":"task-42"}`
	for _, tc := range []struct {
		name, method, path, body string
		status                   int
		code                     string
	}{
		{"bad body", "PUT", "/tests", `{`, http.StatusBadRequest, ""},
		{"a version", "PUT", "/tests", strings.Replace(body, `"checkpoint"`, `"version":2,"checkpoint"`, 1), http.StatusBadRequest, ""},
		{"an agent here", "PUT", "/tests", `{"suite":{"agent":"triage"}}`, http.StatusUnprocessableEntity, "agent_context_suite_agent_unavailable"},
		{"a task without tests", "POST", "/tests/tasks", task, http.StatusConflict, "agent_context_no_saved_tests"},
		{"save", "PUT", "/tests", body, http.StatusOK, `"automatic":true`},
		{"add", "POST", "/tests/tasks", task, http.StatusOK, `"from_run":"task-42"`},
		{"add again", "POST", "/tests/tasks", task, http.StatusConflict, "agent_context_test_task_conflict"},
		{"remove", "DELETE", "/tests/tasks/greet", "", http.StatusOK, `"dialog"`},
		{"remove the last", "DELETE", "/tests/tasks/dialog", "", http.StatusConflict, "agent_context_test_task_conflict"},
		{"failures", "GET", "/tests/failures", "", http.StatusOK, `"failures":[]`},
		{"delete", "DELETE", "/tests", "", http.StatusNoContent, ""},
		{"read none", "GET", "/tests", "", http.StatusOK, `"automatic":false`},
	} {
		if resp, out := do(t, tc.method, pkg+tc.path, strings.NewReader(tc.body), nil); resp.StatusCode != tc.status || !strings.Contains(out, tc.code) {
			t.Fatalf("%s: %d %s", tc.name, resp.StatusCode, out)
		}
	}
}
