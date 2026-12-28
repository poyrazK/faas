package mcpmanagement

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
)

// codeRunsAPI queues each run and finishes it on the second read.
type codeRunsAPI struct {
	created  api.CreateExecutionRequest
	key      string
	reads    int
	failRead bool
	creates  int
}

func (f *codeRunsAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	run := api.ExecutionResponse{ID: "run-1", Status: api.ExecutionStatusQueued, Runtime: api.ExecutionRuntimePython313}
	switch r.Method + " " + r.URL.Path {
	case "POST /v1/executions":
		f.creates++
		f.key = r.Header.Get("Idempotency-Key")
		_ = json.NewDecoder(r.Body).Decode(&f.created)
	case "GET /v1/executions/run-1":
		f.reads++
		if f.failRead {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "no", "no"))
			return
		}
		run.Status = api.ExecutionStatusRunning
		if f.reads > 1 {
			run.Status, run.Result, run.Stdout = api.ExecutionStatusSucceeded, json.RawMessage(`{"sum":6}`), "hello\n"
			run.Artifacts = []api.ExecutionArtifact{{Name: "secret-bytes"}}
		}
	default:
		http.NotFound(w, r)
		return
	}
	_ = json.NewEncoder(w).Encode(run)
}

func connectCodeRuns(t *testing.T, f http.Handler, opts Options) (*mcp.ClientSession, context.Context) {
	t.Helper()
	old := codeRunPollInterval
	codeRunPollInterval = time.Millisecond
	t.Cleanup(func() { codeRunPollInterval = old })
	backend := httptest.NewServer(f)
	t.Cleanup(backend.Close)
	opts.Toolsets, opts.APIBase, opts.Token = []string{ToolsetSandbox}, backend.URL, testToken
	s, err := NewServer(api.NewClient(backend.URL, testToken), opts)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	ct, st := mcp.NewInMemoryTransports()
	ss, err := s.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "code-runs-test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs, ctx
}

// adr: 171
func TestRunCodeWaitsForTheResult(t *testing.T) {
	f := &codeRunsAPI{}
	cs, ctx := connectCodeRuns(t, f, Options{AllowWrites: true})
	const id = "0b0f2a53-6c0c-4f0e-9c4e-0d8f2f3f7a11"
	out := callTool(t, ctx, cs, runCodeTool, map[string]any{"runtime": "python313", "source": "def main(input, context): return {'sum': sum(input)}",
		"input": []int{1, 2, 3}, "timeout_ms": 2000, "request_id": id}, false)
	if string(out["status"]) != `"succeeded"` || string(out["result"]) != `{"sum":6}` || string(out["pending"]) != "false" {
		t.Fatalf("answer = %s", out)
	}
	if _, listed := out["artifacts"]; listed {
		t.Fatal("artifact bytes crossed MCP")
	}
	if string(f.created.Input) != "[1,2,3]" || f.created.Limits.TimeoutMS != 2000 || f.created.Limits.MaxOutputBytes != sandboxOutputMax {
		t.Fatalf("request = %+v limits %+v", f.created, f.created.Limits)
	}
	if !strings.HasSuffix(f.key, id) {
		t.Fatalf("Idempotency-Key %q does not carry request_id", f.key)
	}
}

// A run that was admitted must never look like a failed submission.
func TestRunCodeKeepsTheRunWhenAReadFails(t *testing.T) {
	f := &codeRunsAPI{failRead: true}
	cs, ctx := connectCodeRuns(t, f, Options{AllowWrites: true})
	out := callTool(t, ctx, cs, runCodeTool, map[string]any{"runtime": "node24", "source": "export default () => 1"}, false)
	if string(out["run_id"]) != `"run-1"` || string(out["pending"]) != "true" || !strings.Contains(string(out["next"]), getCodeRunTool) {
		t.Fatalf("answer = %s", out)
	}
	if f.creates != 1 {
		t.Fatalf("submissions = %d, want 1", f.creates)
	}
}

func TestRunCodeRefusesBadInputBeforeSubmitting(t *testing.T) {
	f := &codeRunsAPI{}
	cs, ctx := connectCodeRuns(t, f, Options{AllowWrites: true})
	for name, args := range map[string]map[string]any{
		"empty source": {"runtime": "node24", "source": "  "},
		"large source": {"runtime": "node24", "source": strings.Repeat("a", sandboxCodeMaxBytes+1)},
		"bad id":       {"runtime": "node24", "source": "x", "request_id": "one"},
		"negative":     {"runtime": "node24", "source": "x", "timeout_ms": -1},
	} {
		callTool(t, ctx, cs, runCodeTool, args, true)
		if f.creates != 0 {
			t.Fatalf("%s: submitted", name)
		}
	}
}

func TestCodeRunToolsNeedAccountWideWrites(t *testing.T) {
	for name, tc := range map[string]struct {
		opts Options
		want bool
	}{
		"writes":           {Options{AllowWrites: true}, true},
		"read only":        {Options{}, false},
		"sandbox key only": {Options{SandboxWrites: true}, false},
	} {
		cs, ctx := connectCodeRuns(t, &codeRunsAPI{}, tc.opts)
		list, err := cs.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := false
		for _, tool := range list.Tools {
			got = got || tool.Name == runCodeTool
		}
		if got != tc.want {
			t.Errorf("%s: listed = %v, want %v", name, got, tc.want)
		}
	}
}
