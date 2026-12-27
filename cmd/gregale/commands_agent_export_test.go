// adr: 20261223120000
package main_test

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/agenttests"
	"github.com/onebox-faas/faas/pkg/api"
)

const exportManifest = `agents:
  - name: triage
    description: Triages "a" change
    harness: { preset: codex }
    prompt: agents/triage.md
    timeout: 5m
    models: { openai: openai }
    tools: { web_fetch: allow }
    result_schema: { type: object, required: [verdict] }
    tests:
      - name: plain
        inputs: { title: "Fix <it>", n: 12345678901234567 }
        expect: [{ pointer: /verdict, equals: ok }]
`

func exportProject(t *testing.T, manifest string) string {
	t.Helper()
	dir := t.TempDir()
	exportWrite(t, dir, "gregale.yaml", manifest)
	exportWrite(t, dir, "agents/triage.md", "Triage {{inputs.title}}.\n")
	return dir
}

func exportWrite(t *testing.T, dir, name, content string) {
	t.Helper()
	file := filepath.Join(dir, filepath.FromSlash(name))
	if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), os.WriteFile(file, []byte(content), 0o600)); err != nil {
		t.Fatal(err)
	}
}

func exportRead(t *testing.T, elem ...string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(elem...))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// §12 — a case becomes a task with its prompt, files, limits and checks.
func TestAgentExport(t *testing.T) {
	dir, out := exportProject(t, exportManifest), filepath.Join(t.TempDir(), "tasks")
	args := []string{"agent", "export", "triage", "--path", dir, "--output", out}
	if code := main.Run(args); code != 0 {
		t.Fatalf("exit %d", code)
	}
	task := filepath.Join(out, "triage-plain")
	instruction := exportRead(t, task, "instruction.md")
	if !strings.HasPrefix(instruction, "Triage Fix <it>.\n") || !strings.Contains(instruction, "/input/result_schema.json") {
		t.Fatalf("instruction %q", instruction)
	}
	if got := exportRead(t, task, "environment/input/event.json"); !strings.Contains(got, "12345678901234567") {
		t.Fatalf("event %s", got)
	}
	if got := exportRead(t, task, "environment/Dockerfile"); !strings.HasSuffix(got, "WORKDIR /work\n") || strings.Contains(got, "ADD ") {
		t.Fatalf("Dockerfile %s", got)
	}
	var config struct {
		Task  struct{ Name, Description string }
		Agent struct {
			Timeout float64 `toml:"timeout_sec"`
		}
	}
	if _, err := toml.Decode(exportRead(t, task, "task.toml"), &config); err != nil {
		t.Fatal(err)
	}
	if config.Task.Name != "triage/plain" || config.Task.Description != `Triages "a" change` || config.Agent.Timeout != 300 {
		t.Fatalf("task.toml %+v", config)
	}
	if info, err := os.Stat(filepath.Join(task, "tests/test.sh")); err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("test.sh %v, %v", info, err)
	}
	if code := main.Run(args); code == 0 {
		t.Fatal("wrote over an existing task")
	}
	if entries, _ := os.ReadDir(out); len(entries) != 1 {
		t.Fatalf("left %v", entries)
	}
}

// exportRepo is a repository with one commit that has the old main.go, and the
// project in svc, whose case starts from that commit.
func exportRepo(t *testing.T, more string) (project, commit string) {
	t.Helper()
	repo := t.TempDir()
	git := func(args ...string) string {
		b, err := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.com",
			"-c", "commit.gpgsign=false"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, b)
		}
		return strings.TrimSpace(string(b))
	}
	git("init", "--quiet")
	exportWrite(t, repo, "main.go", "old\n")
	git("add", ".")
	git("commit", "--quiet", "-m", "one")
	commit = git("rev-parse", "HEAD")
	exportWrite(t, repo, "main.go", "new\n")
	exportWrite(t, repo, "svc/agents/triage.md", "Triage.\n")
	exportWrite(t, repo, "svc/gregale.yaml", strings.Replace(exportManifest, "        expect:",
		"        checkout: acme/shop@"+commit+"\n"+more+"        expect:", 1))
	return filepath.Join(repo, "svc"), commit
}

// §12 — the task has the whole repository at the case's commit, also when the
// project is a folder of it.
func TestAgentExportCheckout(t *testing.T) {
	project, _ := exportRepo(t, "")
	out := t.TempDir()
	if code := main.Run([]string{"agent", "export", "triage", "--path", project, "--output", out}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	task := filepath.Join(out, "triage-plain")
	if got := exportRead(t, task, "environment/Dockerfile"); !strings.Contains(got, "ADD repo.tar.gz /input/repo/\n") || !strings.HasSuffix(got, "WORKDIR /input/repo\n") {
		t.Fatalf("Dockerfile %s", got)
	}
	unzipped, err := gzip.NewReader(strings.NewReader(exportRead(t, task, "environment/repo.tar.gz")))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for r := tar.NewReader(unzipped); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			b, _ := io.ReadAll(r)
			files[h.Name] = string(b)
		}
	}
	if len(files) != 1 || files["main.go"] != "old\n" {
		t.Fatalf("repository %v", files)
	}
}

// §12 — a case about a pull request has the two files its run gets, and the
// caller's own token reads them.
func TestAgentExportPullRequest(t *testing.T) {
	project, commit := exportRepo(t, "        pull_request: 12\n")
	// A force push replaced the case's commit: the head is another one, and
	// GitHub does not list the commit any more. The case keeps its diff.
	base, head, status := strings.Repeat("a", 40), strings.Repeat("b", 40), http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mine" {
			t.Errorf("Authorization %q", r.Header.Get("Authorization"))
		}
		w.WriteHeader(status)
		switch r.URL.Path {
		case "/repos/acme/shop/pulls/12":
			_, _ = io.WriteString(w, `{"title":"Fix","body":"Why","base":{"ref":"main","sha":"`+base+`"},"head":{"sha":"`+head+`"}}`)
		case "/repos/acme/shop/compare/" + base + "..." + commit:
			_, _ = io.WriteString(w, "+one\n")
		default:
			t.Errorf("path %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	old := *main.GithubAPIBase
	*main.GithubAPIBase = srv.URL
	t.Cleanup(func() { *main.GithubAPIBase = old })
	t.Setenv("GH_TOKEN", "mine")
	out := t.TempDir()
	args := []string{"agent", "export", "triage", "--path", project, "--output", out}
	if code := main.Run(args); code != 0 {
		t.Fatalf("exit %d", code)
	}
	task := filepath.Join(out, "triage-plain")
	var pr map[string]any
	if err := json.Unmarshal([]byte(exportRead(t, task, "environment/input/pull_request.json")), &pr); err != nil {
		t.Fatal(err)
	}
	if pr["title"] != "Fix" || pr["description"] != "Why" || pr["head_sha"] != commit || pr["checkout_matches"] != true || pr["diff"] != "complete" {
		t.Fatalf("pull request %v", pr)
	}
	if got := exportRead(t, task, "environment/input/pull_request.diff"); got != "+one\n" {
		t.Fatalf("diff %q", got)
	}
	if got := exportRead(t, task, "instruction.md"); !strings.Contains(got, "/input/pull_request.diff") {
		t.Fatalf("instruction %q", got)
	}
	status = http.StatusBadGateway
	args[len(args)-1] = t.TempDir()
	if code := main.Run(args); code == 0 {
		t.Fatal("exported a pull request task without the pull request")
	}
}

func TestAgentExportRefusals(t *testing.T) {
	second := exportManifest + "      - { name: empty }\n"
	for name, tc := range map[string]struct {
		manifest string
		args     []string
	}{
		"checks nothing": {manifest: strings.Replace(second, "    result_schema: { type: object, required: [verdict] }\n", "", 1)},
		"own image":      {manifest: strings.Replace(exportManifest, "{ preset: codex }", "{ build: ./agent, run: [run], models: { openai: OPENAI_BASE_URL } }", 1)},
		"no such case":   {manifest: exportManifest, args: []string{"--case", "other"}},
		"no such agent":  {manifest: strings.Replace(exportManifest, "name: triage", "name: other", 1)},
	} {
		t.Run(name, func(t *testing.T) {
			dir, out := exportProject(t, tc.manifest), t.TempDir()
			exportWrite(t, dir, "agent/Dockerfile", "FROM scratch\n")
			if code := main.Run(append([]string{"agent", "export", "triage", "--path", dir, "--output", out}, tc.args...)); code == 0 {
				t.Fatal("exported")
			}
			if entries, _ := os.ReadDir(out); len(entries) != 0 {
				t.Fatalf("left %v", entries)
			}
		})
	}
}

// §12 — a task's check.py decides as agenttests.Evaluate does.
func TestAgentExportCheckMatchesAgentTest(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("needs python3")
	}
	yes, no := true, false
	equals := func(pointer, value string) api.AgentTestExpect {
		return api.AgentTestExpect{Pointer: pointer, Equals: json.RawMessage(value)}
	}
	cases := []struct {
		expect api.AgentTestExpect
		result string
		passes bool
	}{
		{equals("/v", `"ok"`), `{"v":"ok"}`, true},
		{equals("/v", `"ok"`), `{"v":"no"}`, false},
		{equals("/v", `"ok"`), `{}`, false},
		{equals("/n", `1`), `{"n":1.0}`, true},
		{equals("/n", `1`), `{"n":true}`, false},
		{equals("/n", `0`), `{"n":false}`, false},
		{equals("/n", `"1"`), `{"n":1}`, false},
		{equals("/n", `1`), `{"n":1e999}`, false},
		{equals("/o", `{"a":[1,null]}`), `{"o":{"a":[1.0,null]}}`, true},
		{equals("/o", `{"a":1}`), `{"o":{"a":1,"b":2}}`, false},
		{equals("/l/1", `2`), `{"l":[1,2]}`, true},
		{equals("/l/01", `2`), `{"l":[1,2]}`, false},
		{equals("/l/-1", `2`), `{"l":[1,2]}`, false},
		{equals("/l/2", `2`), `{"l":[1,2]}`, false},
		{equals("/a~1b/~01", `2`), `{"a/b":{"~1":2}}`, true},
		{equals("/", `2`), `{"":2}`, true},
		{equals("", `{"a":1}`), `{"a":1}`, true},
		{api.AgentTestExpect{Pointer: "/s", Contains: "bc"}, `{"s":"abcd"}`, true},
		{api.AgentTestExpect{Pointer: "/s", Contains: "bc"}, `{"s":["abcd"]}`, false},
		{api.AgentTestExpect{Pointer: "/s", Contains: "bc"}, `{"s":[1,"bc"]}`, true},
		{api.AgentTestExpect{Pointer: "/s", Contains: "bc"}, `{"s":{"bc":1}}`, false},
		{api.AgentTestExpect{Pointer: "/s", Exists: &yes}, `{"s":null}`, true},
		{api.AgentTestExpect{Pointer: "/s", Exists: &yes}, `{}`, false},
		{api.AgentTestExpect{Pointer: "/s", Exists: &no}, `{}`, true},
		{api.AgentTestExpect{Pointer: "/s", Exists: &no}, `{"s":1}`, false},
		{equals("/v", `1`), `{"v":1`, false},
		{equals("/v", `1`), ``, false},
		// A run whose result is no object fails before its checks.
		{equals("", `[1]`), `[1]`, false},
		{equals("/v", `1`), `{"v":1,"x":NaN}`, false},
	}
	var got []bool
	dir := t.TempDir()
	type input struct {
		Case   map[string]any `json:"case"`
		Result string         `json:"result"`
	}
	inputs := make([]input, len(cases))
	for i, c := range cases {
		inputs[i] = input{Case: map[string]any{"expect": []any{c.expect}, "max_bytes": 1 << 20}, Result: c.result}
	}
	raw, err := json.Marshal(inputs)
	if err != nil {
		t.Fatal(err)
	}
	exportWrite(t, dir, "inputs.json", string(raw))
	const script = `import json, runpy, sys
check = runpy.run_path(sys.argv[1])["evaluate"]
print(json.dumps([not check(i["case"], i["result"].encode()) for i in json.load(open(sys.argv[2]))]))`
	b, err := exec.Command(python, "-B", "-c", script, filepath.Join("agent_harbor", "check.py"), filepath.Join(dir, "inputs.json")).Output()
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &got); err != nil || len(got) != len(cases) {
		t.Fatalf("%s: %v", b, err)
	}
	for i, c := range cases {
		if got[i] != c.passes {
			t.Errorf("%+v on %s: check.py passes %v", c.expect, c.result, got[i])
		}
		if object := strings.HasPrefix(c.result, "{") && json.Valid([]byte(c.result)); object || c.result == "" {
			if want := len(agenttests.Evaluate([]api.AgentTestExpect{c.expect}, json.RawMessage(c.result))) == 0; want != c.passes {
				t.Errorf("%+v on %s: Evaluate passes %v", c.expect, c.result, want)
			}
		}
	}
	if !slices.Contains(got, true) {
		t.Fatal("nothing passed")
	}
}
