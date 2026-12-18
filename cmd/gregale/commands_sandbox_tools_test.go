package main_test

// adr: 20261218142233 §3 — `gregale sandbox tool publish` sends the schema
// and example files with the entrypoint, waits until the version is ready
// and prints it, and refuses a bad example before any request.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

type fakeSandboxToolsAPI struct {
	mu    sync.Mutex
	reqs  []api.PublishSandboxToolRequest
	polls int
}

func (f *fakeSandboxToolsAPI) serve(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		v := api.SandboxToolVersion{N: 1, State: api.SandboxToolPublishing, Step: api.SandboxToolStepExamples,
			Command: []string{"python3", "analyze.py"}, TimeoutSec: 60, SourceID: "sbx-1"}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandbox-tools":
			var req api.PublishSandboxToolRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.reqs = append(f.reqs, req)
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(api.PublishSandboxToolResponse{Tool: api.SandboxTool{Name: req.Name}, Version: v})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandbox-tools/analyze-report/versions/1":
			if f.polls++; f.polls > 1 {
				v.State, v.Step = api.SandboxToolReady, ""
				v.Results = []api.SandboxToolExampleResult{{Name: "acme", Passed: true, Output: json.RawMessage(`{"score":1}`)}}
			}
			_ = json.NewEncoder(w).Encode(v)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	old := *main.SandboxToolPoll
	*main.SandboxToolPoll = time.Millisecond
	t.Cleanup(func() { *main.SandboxToolPoll = old })
}

func writeToolFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSandboxToolPublishWaitsAndPrintsJSON(t *testing.T) {
	f := &fakeSandboxToolsAPI{}
	f.serve(t)
	dir := t.TempDir()
	schema := writeToolFile(t, dir, "input.json", `{"type":"object","properties":{"ticker":{"type":"string"}}}`)
	example := writeToolFile(t, dir, "acme.json", `{"ticker":"ACME"}`)
	*main.JsonOutput = true
	stdout, restore := main.CaptureStdout(t)
	code := main.Run([]string{"sandbox-tools", "publish", "sbx-1", "--name", "analyze-report", "--entrypoint", "analyze.py",
		"--schema", schema, "--example", "acme=" + example, "--timeout", "90s"})
	restore()
	if code != 0 {
		t.Fatalf("publish = %d:\n%s", code, stdout)
	}
	if len(f.reqs) != 1 {
		t.Fatalf("sent %d publishes", len(f.reqs))
	}
	req := f.reqs[0]
	if req.SandboxID != "sbx-1" || req.Entrypoint != "analyze.py" || req.TimeoutSec != 90 || len(req.Examples) != 1 ||
		req.Examples[0].Name != "acme" || string(req.Examples[0].Input) != `{"ticker":"ACME"}` {
		t.Fatalf("publish request %+v", req)
	}
	var v api.SandboxToolVersion
	if err := json.Unmarshal([]byte(stdout.String()), &v); err != nil || v.State != api.SandboxToolReady || len(v.Results) != 1 {
		t.Fatalf("printed %q (%v)", stdout, err)
	}
}

func TestSandboxToolPublishRefusesBadExampleBeforeRequest(t *testing.T) {
	f := &fakeSandboxToolsAPI{}
	f.serve(t)
	dir := t.TempDir()
	schema := writeToolFile(t, dir, "input.json", `{"type":"object"}`)
	bad := writeToolFile(t, dir, "bad.json", `{not json`)
	for name, args := range map[string][]string{
		"not json":        {"--example", "acme=" + bad},
		"no name":         {"--example", "=" + bad},
		"partial timeout": {"--example", "acme=" + schema, "--timeout", "1500ms"},
	} {
		_, restore := main.CaptureStdout(t)
		code := main.Run(append([]string{"sandbox-tools", "publish", "sbx-1", "--name", "analyze-report", "--entrypoint", "a.py",
			"--schema", schema}, args...))
		restore()
		if code == 0 {
			t.Errorf("%s: publish succeeded", name)
		}
	}
	if len(f.reqs) != 0 {
		t.Fatalf("sent %d publishes for refused input", len(f.reqs))
	}
}
