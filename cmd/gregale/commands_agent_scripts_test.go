// adr: 20270101112736
package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// The commands go through main.Run under their public names: a command missing
// from the command tree answers "unknown subcommand" there and nowhere else.
func TestAgentScript(t *testing.T) {
	main.ResetJSONOut(t)
	t.Chdir(t.TempDir())
	t.Setenv("HOME", t.TempDir())
	var put api.PutAgentScriptRequest
	var started api.CreateAgentRunRequest
	deleted := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "PUT /v1/agents/report/scripts/daily":
			_ = json.NewDecoder(r.Body).Decode(&put)
			_ = json.NewEncoder(w).Encode(api.AgentScript{Name: "daily", Revision: 2})
		case "GET /v1/agents/report/scripts":
			_ = json.NewEncoder(w).Encode(api.AgentScriptList{Items: []api.AgentScript{{Name: "daily", Revision: 2}}})
		case "GET /v1/agents/report/scripts/daily":
			_ = json.NewEncoder(w).Encode(api.AgentScript{Name: "daily", Source: "finish({})\n"})
		case "DELETE /v1/agents/report/scripts/daily":
			deleted = true
			w.WriteHeader(http.StatusNoContent)
		case "POST /v1/agents/report/runs":
			_ = json.NewDecoder(r.Body).Decode(&started)
			_ = json.NewEncoder(w).Encode(api.AgentRun{ID: "run-1", State: "queued"})
		default:
			http.Error(w, "unexpected "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	old := *main.OsStdout
	t.Cleanup(func() { *main.OsStdout = old })
	file, large := filepath.Join(t.TempDir(), "daily.py"), filepath.Join(t.TempDir(), "large.py")
	for path, source := range map[string]string{file: "finish({})\n", large: strings.Repeat("#", api.AgentScriptMaxBytes+1)} {
		if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for _, c := range []struct {
		args string
		code int
		says string
	}{
		{"script put report daily --file " + file, 0, "revision 2"},
		{"script put report daily", 1, ""},
		{"script put report daily --file " + large, 1, ""},
		{"script list report", 0, "daily"},
		{"script show report daily", 0, "finish({})\n"},
		{"script show report", 1, ""},
		{"script delete report daily", 0, "deleted"},
		{"script", 1, ""},
		{"run start report --script daily --input {\"order\":12} --no-wait", 0, "run-1"},
	} {
		var out bytes.Buffer
		*main.OsStdout = &out
		if code := main.Run(append([]string{"agent"}, strings.Fields(c.args)...)); code != c.code || !strings.Contains(out.String(), c.says) {
			t.Errorf("%s: exit %d, %q", c.args, code, out.String())
		}
	}
	if put.Source != "finish({})\n" || !deleted || started.Script != "daily" || started.Prompt != nil || string(started.Inputs) != `{"order":12}` {
		t.Errorf("put %+v, deleted %v, started %+v", put, deleted, started)
	}
}

func TestAgentRunScriptText(t *testing.T) {
	if got := main.AgentRunScriptText(&api.AgentRunScript{Name: "daily", Revision: 2, State: api.AgentRunScriptStopped, StoppedAtStep: "pay"}); got != "daily (revision 2), stopped at step pay" {
		t.Error(got)
	}
}
