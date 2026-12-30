package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

// fakeDevRunsAPI wants working files uploaded before a run starts, and ends
// the first event stream early.
type fakeDevRunsAPI struct {
	uploaded []byte
	requests []api.CreateAgentDevRunRequest
	streams  []string
	state    string
	noResult bool
	// images are the answers about the agent's image, in order.
	images []string
}

func (f *fakeDevRunsAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch route := r.Method + " " + r.URL.Path; {
	case route == "POST /v1/agents/triage/dev-runs":
		var req api.CreateAgentDevRunRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.requests = append(f.requests, req)
		if len(f.images) > 0 {
			code := f.images[0]
			f.images = f.images[1:]
			if code != "" {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(api.Problem{Status: http.StatusConflict, Code: code, Title: "Agent image"})
				return
			}
		}
		if req.SourceSHA256 != "" && f.uploaded == nil {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(api.Problem{Status: http.StatusUnprocessableEntity, Code: api.CodeAgentDevSourceMissing, Title: "Working files missing"})
			return
		}
		_ = json.NewEncoder(w).Encode(api.AgentRun{ID: "run-1", State: "queued"})
	case strings.HasPrefix(route, "PUT /v1/agents/triage/dev-sources/"):
		f.uploaded, _ = io.ReadAll(r.Body)
		_ = json.NewEncoder(w).Encode(api.AgentDevSource{})
	case route == "GET /v1/agent-runs/run-1/events":
		f.streams = append(f.streams, r.URL.Query().Get("after"))
		w.Header().Set("Content-Type", "text/event-stream")
		if len(f.streams) == 1 {
			_, _ = fmt.Fprint(w, "id: 1\nevent: state\ndata: {\"seq\":1,\"type\":\"state\",\"at\":\"2026-12-23T10:00:00Z\",\"data\":{\"state\":\"running\"}}\n\n")
			return
		}
		_, _ = fmt.Fprint(w, "id: 2\nevent: tool_started\ndata: {\"seq\":2,\"type\":\"tool_started\",\"at\":\"2026-12-23T10:00:01Z\",\"data\":{\"tool\":\"web_fetch\"}}\n\nid: 2\nevent: end\ndata: {}\n\n")
	case route == "GET /v1/agent-runs/run-1":
		_ = json.NewEncoder(w).Encode(api.AgentRun{ID: "run-1", State: f.state, NoResult: f.noResult, Outcome: &api.AgentRunOutcome{Code: "exit_code"}, Usage: &api.AgentRunUsage{ModelCalls: 2}})
	case route == "GET /v1/agent-runs/run-1/outputs":
		_ = json.NewEncoder(w).Encode(api.AgentRunOutputs{Result: json.RawMessage(`{"verdict":"ok"}`)})
	default:
		http.Error(w, "unexpected "+route, http.StatusNotFound)
	}
}

func agentDevDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, dir, "gregale.yaml", "agents:\n  - name: triage\n    harness: { preset: codex }\n    prompt: agents/triage.md\n    budget_usd: \"0.50\"\n  - name: other\n    harness: { preset: codex }\n    prompt: agents/triage.md\n")
	writeFile(t, dir, "agents/triage.md", "Triage it.\n")
	writeFile(t, dir, "src/main.go", "package main\n")
	writeFile(t, dir, ".gitignore", "secret.txt\nbuild/\n")
	writeFile(t, dir, "secret.txt", "not for the agent\n")
	writeFile(t, dir, "build/out.bin", "binary\n")
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Skipf("git: %v %s", err, out)
	}
	return dir
}

// adr: 20261223120000 §7 — the run gets the agent's section and prompt and
// the files Git does not ignore, and its timeline is followed to its end.
func TestAgentDev(t *testing.T) {
	f := &fakeDevRunsAPI{state: agentRunSucceeded}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_TOKEN", "test-token")
	t.Setenv("FAAS_API", srv.URL)
	var out bytes.Buffer
	old := osStdout
	osStdout = &out
	t.Cleanup(func() { osStdout = old })

	if code := cmdAgents([]string{"dev", "triage", "--path", agentDevDir(t), "--input", `{"n":1}`}); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	if len(f.requests) != 2 || f.requests[1].SourceSHA256 == "" || f.requests[1].Prompt != "Triage it.\n" || string(f.requests[1].Inputs) != `{"n":1}` ||
		strings.Contains(f.requests[1].Manifest, "other") || !strings.Contains(f.requests[1].Manifest, "triage") {
		t.Fatalf("requests %+v", f.requests)
	}
	if got := archiveNames(t, f.uploaded); !slices.Contains(got, "workspace/src/main.go") || slices.ContainsFunc(got, func(n string) bool { return strings.Contains(n, "secret") || strings.Contains(n, "out.bin") }) {
		t.Fatalf("archive %v", got)
	}
	if !slices.Equal(f.streams, []string{"", "1"}) {
		t.Fatalf("event streams started after %v", f.streams)
	}
	for _, want := range []string{"running", "tool web_fetch", `{"verdict":"ok"}`, "Run succeeded"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}

	if strings.Contains(out.String(), "wrote no result.json") {
		t.Errorf("a run with a result is reported without one:\n%s", out.String())
	}
	f.noResult, f.streams = true, []string{"seen"}
	if code := cmdAgents([]string{"dev", "triage", "--path", agentDevDir(t), "--no-files"}); code != 0 || !strings.Contains(out.String(), "wrote no result.json") {
		t.Fatalf("a run without a result exits %d: %s", code, out.String())
	}

	f.state, f.noResult = "failed", false
	f.streams = []string{"seen"}
	if code := cmdAgents([]string{"dev", "triage", "--path", agentDevDir(t), "--no-files"}); code != 1 || f.requests[len(f.requests)-1].SourceSHA256 != "" {
		t.Fatalf("a failed run exits %d, request %+v", code, f.requests[len(f.requests)-1])
	}
}

func TestAgentDevRequestRefusals(t *testing.T) {
	dir := agentDevDir(t)
	for name, o := range map[string]agentDevOptions{
		"unknown agent": {name: "nope", dir: dir},
		"input":         {name: "triage", dir: dir, input: "[1]"},
		"checkout":      {name: "triage", dir: dir, checkout: "acme/shop"},
		"github":        {name: "triage", dir: dir, github: "acme/shop"},
		"no manifest":   {name: "triage", dir: t.TempDir()},
	} {
		if _, err := agentDevRequest(t.Context(), o); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, ok := parseAgentDev([]string{"triage", "--no-files", "--checkout", "a/b@c"}); ok {
		t.Error("--no-files and --checkout were accepted together")
	}
}

// An inline script that starts with a blank line reaches Gregale as written.
func TestAgentDevRequestKeepsAnInlineScript(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "prompt.md", "Check it.\n")
	writeFile(t, dir, "gregale.yaml", `agents:
  - name: check
    harness:
      preset: codex
      run: ["python3", "-c", "\nimport json\ntry: x = 1\nexcept Exception: pass\n"]
    prompt: prompt.md
    timeout: 5m
    tests:
      - name: one
        expect:
          - { pointer: /n, equals: 3 }
          - { pointer: /ok, equals: "true" }
`)
	want, ok, err := gregalemanifest.Load(dir)
	if err != nil || !ok {
		t.Fatalf("load: %t %v", ok, err)
	}
	req, err := agentDevRequest(t.Context(), agentDevOptions{name: "check", dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	got, err := gregalemanifest.ParseBytes([]byte(req.Manifest))
	if err != nil {
		t.Fatalf("the manifest sent is invalid: %v\n%s", err, req.Manifest)
	}
	if !reflect.DeepEqual(got.Agents, want.Agents) {
		t.Fatalf("sent %+v, want %+v", got.Agents, want.Agents)
	}
}

func archiveNames(t *testing.T, raw []byte) []string {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return names
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
	}
}

// adr: 20261223120000 §6 — an image Gregale does not have is built from the
// local folder before the run; a build that fails is not started again.
func TestAgentDevBuildsItsImage(t *testing.T) {
	for name, tc := range map[string]struct {
		answers []string
		sources int
		code    int
	}{
		"built before":      {answers: []string{""}},
		"new":               {answers: []string{api.CodeAgentImageMissing, api.CodeAgentImageBuilding, api.CodeAgentImageBuilding, ""}, sources: 1},
		"failed before":     {answers: []string{api.CodeAgentImageFailed, api.CodeAgentImageBuilding, ""}, sources: 1},
		"fails now":         {answers: []string{api.CodeAgentImageMissing, api.CodeAgentImageBuilding, api.CodeAgentImageFailed}, sources: 1, code: 1},
		"another builds it": {answers: []string{api.CodeAgentImageBuilding, ""}},
		"another's failure": {answers: []string{api.CodeAgentImageBuilding, api.CodeAgentImageFailed}, code: 1},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeDevRunsAPI{state: agentRunSucceeded, images: tc.answers}
			srv := httptest.NewServer(f)
			t.Cleanup(srv.Close)
			t.Setenv("FAAS_TOKEN", "test-token")
			t.Setenv("FAAS_API", srv.URL)
			old, poll := osStdout, agentImagePoll
			osStdout, agentImagePoll = io.Discard, 0
			t.Cleanup(func() { osStdout, agentImagePoll = old, poll })
			dir := t.TempDir()
			writeFile(t, dir, "gregale.yaml", "agents:\n  - name: triage\n    harness: { build: ./agents/triage, run: [triage] }\n    prompt: agents/triage.md\n")
			writeFile(t, dir, "agents/triage.md", "Triage it.\n")
			writeFile(t, dir, "agents/triage/Dockerfile", "FROM scratch\n")
			if code := cmdAgents([]string{"dev", "triage", "--path", dir, "--no-files"}); (code != 0) != (tc.code != 0) {
				t.Fatalf("exit %d", code)
			}
			sources := 0
			for _, r := range f.requests {
				if len(r.BuildDigest) != 64 {
					t.Errorf("build digest %q", r.BuildDigest)
				}
				if r.BuildSourceSHA256 != "" {
					sources++
				}
			}
			if sources != tc.sources || (f.uploaded != nil) != (tc.sources > 0) {
				t.Fatalf("%d requests carried the build folder, uploaded %d bytes", sources, len(f.uploaded))
			}
			if tc.sources > 0 && !slices.Contains(archiveNames(t, f.uploaded), "Dockerfile") {
				t.Fatalf("archive %v", archiveNames(t, f.uploaded))
			}
		})
	}
}
