package main_test

// adr: 20261210083758 §1, §4 — `gregale sandbox browser data extract` sends
// the integration, model, schema and page part as an extract action and
// prints the data the model answered, or why there is none.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

const cliExtractIntegration = "4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11"

type fakeBrowserExtractAPI struct {
	mu     sync.Mutex
	reqs   []api.SandboxActionRequest
	failed bool
}

func (f *fakeBrowserExtractAPI) serve(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		const base = "/v1/sandboxes/sbx-1/actions"
		switch {
		case r.Method == http.MethodPost && r.URL.Path == base:
			var req api.SandboxActionRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.reqs = append(f.reqs, req)
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(api.SandboxActionAccepted{SandboxID: "sbx-1", Seq: len(f.reqs), Kind: req.Kind, State: "pending"})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, base+"/"):
			seq, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, base+"/"))
			code := 0
			res := api.SandboxActionResult{SandboxID: "sbx-1", Seq: seq, Kind: "extract", State: "done", ExitCode: &code}
			if f.failed {
				code = 1
				res.Output = `{"code":"sandbox_extract_invalid_output","detail":"the model's answer does not match the schema"}`
			} else {
				res.Result = json.RawMessage(`{"data":{"price":5},"url":"https://shop.example/","page_truncated":true,"integration_id":"` +
					cliExtractIntegration + `","model":"gpt-4o-mini","usage":{"input_tokens":100,"output_tokens":7,"calls":1}}`)
			}
			_ = json.NewEncoder(w).Encode(res)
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
}

func TestSandboxBrowserExtract(t *testing.T) {
	f := &fakeBrowserExtractAPI{}
	f.serve(t)
	schemaFile := filepath.Join(t.TempDir(), "product.json")
	schema := `{"type":"object","properties":{"price":{"type":"number"}}}`
	if err := os.WriteFile(schemaFile, []byte(schema+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, restore := main.CaptureStdout(t)
	code := main.Run([]string{"sandbox-browser", "extract", "sbx-1", "--integration", cliExtractIntegration, "--model", "gpt-4o-mini",
		"--schema", "@" + schemaFile, "--selector", "main", "--instruction", "the price"})
	restore()
	if code != 0 || len(f.reqs) != 1 {
		t.Fatalf("extract = %d, %d actions:\n%s", code, len(f.reqs), stdout)
	}
	got := f.reqs[0]
	if got.Kind != "extract" || got.Extract == nil || got.Extract.IntegrationID != cliExtractIntegration || got.Extract.Model != "gpt-4o-mini" ||
		got.Extract.Selector != "main" || got.Extract.Instruction != "the price" || string(got.Extract.Schema) != schema {
		t.Fatalf("sent %+v %+v", got, got.Extract)
	}
	var data map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &data); err != nil || data["price"] != float64(5) {
		t.Fatalf("printed %q", stdout.String())
	}

	f.failed = true
	if code := main.Run([]string{"sandbox-browser", "extract", "sbx-1", "--integration", cliExtractIntegration, "--model", "m",
		"--schema", schema}); code == 0 {
		t.Fatal("a failed extraction exited 0")
	}
	// Bad options are refused before any request.
	for _, args := range [][]string{
		{"--integration", "not-a-uuid", "--model", "m", "--schema", schema},
		{"--integration", cliExtractIntegration, "--model", "m", "--schema", `{"type":"array"}`},
		{"--integration", cliExtractIntegration, "--model", "m", "--schema", "{not json"},
		{"--integration", cliExtractIntegration, "--schema", schema},
	} {
		if code := main.Run(append([]string{"sandbox-browser", "extract", "sbx-1"}, args...)); code == 0 {
			t.Errorf("%v exited 0", args)
		}
	}
	if len(f.reqs) != 2 {
		t.Fatalf("refused runs sent %d actions", len(f.reqs)-2)
	}
}
