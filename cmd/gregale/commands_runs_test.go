package main_test

import (
	"encoding/base64"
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

func TestCmdRunSubmitJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/executions" {
			t.Fatalf("request = %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Fatalf("authorization = %q", got)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if body["runtime"] != "node24" || body["source"] != "console.log(1)" {
			t.Fatalf("body = %#v", body)
		}
		if body["workflow_id"] != "agent-flow-1" || body["step_label"] != "analyze" {
			t.Fatalf("workflow metadata = %#v", body)
		}
		if network, ok := body["network"].(map[string]any); !ok || network["mode"] != "none" {
			t.Fatalf("network = %#v", body["network"])
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"01234567-89ab-4cde-8012-3456789abcde","status":"queued","runtime":"node24","limits":{"timeout_ms":5000,"memory_mb":128,"cpu_millicores":250,"ephemeral_disk_mb":64,"max_output_bytes":262144,"pids_max":64},"output_truncated":false,"created_at":"2026-01-01T00:00:00Z"}`))
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	oldJSON := (*main.JsonOutput)
	(*main.JsonOutput) = true
	t.Cleanup(func() { (*main.JsonOutput) = oldJSON })
	out, _, restore := main.SwapIO(t)
	defer restore()

	if got := main.CmdRun([]string{"--runtime", "node24", "--source", "console.log(1)", "--input", `{"x":1}`, "--workflow-id", "agent-flow-1", "--step-label", "analyze"}); got != 0 {
		t.Fatalf("cmdRun exit = %d", got)
	}
	var receipt map[string]any
	if err := json.Unmarshal(out.Bytes(), &receipt); err != nil {
		t.Fatalf("receipt JSON: %v; output=%q", err, out.String())
	}
	if receipt["id"] != "01234567-89ab-4cde-8012-3456789abcde" || receipt["status"] != "queued" {
		t.Fatalf("receipt = %#v", receipt)
	}
}

func TestCmdRunsListJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/executions" {
			t.Fatalf("request = %s %s", r.Method, r.URL.Path)
		}
		if got := r.URL.Query().Get("limit"); got != "2" {
			t.Fatalf("limit = %q, want 2", got)
		}
		if got := r.URL.Query().Get("offset"); got != "4" {
			t.Fatalf("offset = %q, want 4", got)
		}
		if got := r.URL.Query().Get("status"); got != "running" {
			t.Fatalf("status = %q, want running", got)
		}
		if got := r.URL.Query().Get("workflow_id"); got != "agent-flow-42" {
			t.Fatalf("workflow_id = %q, want agent-flow-42", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"executions":[{"id":"01234567-89ab-4cde-8012-3456789abcde","status":"running","runtime":"node24","limits":{"timeout_ms":5000,"memory_mb":128,"cpu_millicores":250,"ephemeral_disk_mb":64,"max_output_bytes":262144,"pids_max":64},"output_truncated":false,"created_at":"2026-01-01T00:00:00Z"}],"limit":2,"offset":4,"next_offset":6}`))
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	oldJSON := (*main.JsonOutput)
	(*main.JsonOutput) = true
	t.Cleanup(func() { (*main.JsonOutput) = oldJSON })
	out, _, restore := main.SwapIO(t)
	defer restore()

	if got := main.CmdRuns([]string{"list", "--limit", "2", "--offset", "4", "--status", "running", "--workflow-id", "agent-flow-42"}); got != 0 {
		t.Fatalf("cmdRuns list exit = %d", got)
	}
	var response api.ExecutionListResponse
	if err := json.Unmarshal(out.Bytes(), &response); err != nil {
		t.Fatalf("response JSON: %v; output=%q", err, out.String())
	}
	if len(response.Executions) != 1 || response.NextOffset != 6 {
		t.Fatalf("response = %+v", response)
	}
}

func TestCmdRunsWorkflowJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/execution-workflows/agent-flow-42" {
			t.Fatalf("request = %s %s", r.Method, r.URL.RequestURI())
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"workflow_id":"agent-flow-42","run_count":2,"status_counts":{"queued":1,"restoring":0,"running":0,"succeeded":1,"failed":0,"timed_out":0,"out_of_memory":0,"cancelled":0},"usage":{"wall_time_ms":20,"cpu_time_ms":10,"peak_memory_mb":128,"output_bytes":42}}`))
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	oldJSON := (*main.JsonOutput)
	(*main.JsonOutput) = true
	t.Cleanup(func() { (*main.JsonOutput) = oldJSON })
	out, _, restore := main.SwapIO(t)
	defer restore()
	if got := main.CmdRuns([]string{"workflow", "agent-flow-42"}); got != 0 {
		t.Fatalf("cmdRuns workflow exit = %d", got)
	}
	var response api.ExecutionWorkflowResponse
	if err := json.Unmarshal(out.Bytes(), &response); err != nil {
		t.Fatalf("response JSON: %v; output=%q", err, out.String())
	}
	if response.RunCount != 2 || response.StatusCounts.Queued != 1 || response.Usage.OutputBytes != 42 {
		t.Fatalf("workflow response = %+v", response)
	}
}

func TestCmdRunsListRejectsInvalidStatus(t *testing.T) {
	t.Setenv("FAAS_API", "http://127.0.0.1:1")
	t.Setenv("FAAS_TOKEN", "test-token")
	_, errOut, restore := main.SwapIO(t)
	defer restore()
	if got := main.CmdRuns([]string{"list", "--status", "not-a-status"}); got == 0 {
		t.Fatal("invalid status unexpectedly succeeded")
	}
	if !strings.Contains(errOut(), "usage: gregale sandbox list") {
		t.Fatalf("stderr = %q", errOut())
	}
}

func TestExecutionSourceRefusesSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "source.js")
	if err := os.WriteFile(target, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.js")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := main.ExecutionSource("", link); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("executionSource symlink error = %v", err)
	}
	if _, err := main.ResolveExecutionInput("@" + link); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("resolveExecutionInput symlink error = %v", err)
	}
}

func TestCmdRunSubmitsDirectoryBundle(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "src", "main.mjs"), []byte("export default () => 42"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "src", "lib.mjs"), []byte("export const answer = 41"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Runtime    string `json:"runtime"`
			Source     string `json:"source"`
			Entrypoint string `json:"entrypoint"`
			Files      []struct {
				Path    string `json:"path"`
				Content string `json:"content"`
			} `json:"files"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if body.Runtime != "node24" || body.Source != "" || body.Entrypoint != "src/main.mjs" || len(body.Files) != 2 {
			t.Fatalf("bundle request = %#v", body)
		}
		for _, file := range body.Files {
			if _, err := base64.StdEncoding.DecodeString(file.Content); err != nil {
				t.Fatalf("file %q content was not base64: %v", file.Path, err)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"01234567-89ab-4cde-8012-3456789abcde","status":"queued","runtime":"node24","limits":{"timeout_ms":5000,"memory_mb":128,"cpu_millicores":250,"ephemeral_disk_mb":64,"max_output_bytes":262144,"pids_max":64},"output_truncated":false,"created_at":"2026-01-01T00:00:00Z"}`))
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	oldJSON := (*main.JsonOutput)
	(*main.JsonOutput) = true
	t.Cleanup(func() { (*main.JsonOutput) = oldJSON })
	out, _, restore := main.SwapIO(t)
	defer restore()
	if got := main.CmdRun([]string{"--runtime", "node24", "--dir", dir, "--entrypoint", "src/main.mjs"}); got != 0 {
		t.Fatalf("cmdRun exit = %d", got)
	}
	if !strings.Contains(out.String(), `"status": "queued"`) {
		t.Fatalf("output = %q", out.String())
	}
}

func TestExecutionBundleRefusesSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(target, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "link.txt")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := main.ExecutionBundle(dir, "secret.txt"); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("executionBundle error = %v", err)
	}
}

// adr: 20261224160000 — each --allow-host is one name of an allowlist; a bad
// name never leaves the machine.
func TestCmdRunAllowHost(t *testing.T) {
	var network map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Network map[string]any `json:"network"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		network = body.Network
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"01234567-89ab-4cde-8012-3456789abcde","status":"queued","runtime":"node24","limits":{"timeout_ms":5000,"memory_mb":128,"cpu_millicores":250,"ephemeral_disk_mb":64,"max_output_bytes":262144,"pids_max":64},"output_truncated":false,"created_at":"2026-01-01T00:00:00Z"}`))
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	_, _, restore := main.SwapIO(t)
	defer restore()
	base := []string{"--runtime", "node24", "--source", "console.log(1)"}
	if got := main.CmdRun(append(base, "--allow-host", "pypi.org", "--allow-host", "api.example.com")); got != 0 {
		t.Fatalf("exit = %d", got)
	}
	if allow, _ := json.Marshal(network["allow"]); network["mode"] != "allowlist" || string(allow) != `["api.example.com","pypi.org"]` {
		t.Fatalf("network = %#v", network)
	}
	network = nil
	if got := main.CmdRun(append(base, "--allow-host", "https://example.com/")); got == 0 || network != nil {
		t.Fatalf("a URL was sent as a host: exit %d, network %#v", got, network)
	}
}

// A TypeScript --file goes as a one-file bundle, because Node strips types only
// from a file named as TypeScript. Anything else stays a plain source.
func TestCmdRunFileSendsTypeScriptAsABundle(t *testing.T) {
	const code = "export default (input: {n: number}): number => input.n"
	for _, tc := range []struct{ runtime, file, entrypoint string }{
		{"node22", "job.ts", "source.ts"},
		{"node24", "My Job.MTS", "source.mts"},
		{"node24", "job.cts", "source.cts"},
		{"node24", "job.mjs", ""},
		{"python313", "job.ts", ""},
	} {
		t.Run(tc.runtime+" "+tc.file, func(t *testing.T) {
			var got api.CreateExecutionRequest
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
					t.Errorf("decode body: %v", err)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"01234567-89ab-4cde-8012-3456789abcde","status":"queued"}`))
			}))
			defer srv.Close()
			t.Setenv("FAAS_API", srv.URL)
			t.Setenv("FAAS_TOKEN", "test-token")
			path := filepath.Join(t.TempDir(), tc.file)
			if err := os.WriteFile(path, []byte(code), 0o600); err != nil {
				t.Fatal(err)
			}
			_, _, restore := main.SwapIO(t)
			defer restore()
			if exit := main.CmdRun([]string{"--runtime", tc.runtime, "--file", path}); exit != 0 {
				t.Fatalf("cmdRun exit = %d", exit)
			}
			if tc.entrypoint == "" {
				if got.Source != code || got.Entrypoint != "" || len(got.Files) != 0 {
					t.Fatalf("request = %+v, want a plain source", got)
				}
				return
			}
			if got.Source != "" || got.Entrypoint != tc.entrypoint || len(got.Files) != 1 || got.Files[0].Path != tc.entrypoint || string(got.Files[0].Content) != code {
				t.Fatalf("request = %+v, want a bundle of %s", got, tc.entrypoint)
			}
		})
	}
}
