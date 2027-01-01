package main_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/cmd/gregale/templates"
	"github.com/onebox-faas/faas/pkg/api"
)

// agentProject writes the starter to a new directory, then the given files;
// a nil content deletes one.
func agentProject(t *testing.T, files map[string]*string) string {
	t.Helper()
	dir := t.TempDir()
	if err := templates.Materialize(templates.WebAgentTemplate, dir); err != nil {
		t.Fatal(err)
	}
	for path, content := range files {
		name := filepath.Join(dir, path)
		if content == nil {
			if err := os.Remove(name); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.WriteFile(name, []byte(*content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func readAgentFile(t *testing.T, dir, path string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(dir, path))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func starterFile(t *testing.T, path string) string {
	t.Helper()
	content, err := templates.FS.ReadFile(templates.WebAgentTemplate + "/" + path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func TestCmdWebAgentUpdate(t *testing.T) {
	mine, sdk := "// mine\n", `{"dependencies":{"pg":"8"}}`
	type result struct {
		Updated, Added, Kept, Blocked, Dependencies []string
		Saved                                       map[string]string
	}
	tests := []struct {
		name  string
		files map[string]*string
		args  []string
		code  int
		want  result
		// unchanged names a file that must hold what files gave it.
		unchanged string
	}{
		{name: "up to date"},
		{name: "a missing code file is added", files: map[string]*string{"user.js": nil}, want: result{Added: []string{"user.js"}}},
		{name: "a deleted shared file stays deleted", files: map[string]*string{"README.md": nil}},
		{name: "the developer's own files", files: map[string]*string{"agent.md": &mine, "agent.json": &sdk}, unchanged: "agent.md"},
		{name: "a changed shared file is kept", files: map[string]*string{"tools.js": &mine}, want: result{Kept: []string{"tools.js"}}, unchanged: "tools.js"},
		{name: "changed code stops everything", files: map[string]*string{"loop.js": &mine, "user.js": nil}, code: 1,
			want: result{Added: []string{"user.js"}, Blocked: []string{"loop.js"}}, unchanged: "loop.js"},
		{name: "changed code is replaced on request", files: map[string]*string{"loop.js": &mine}, args: []string{"--replace-changed"},
			want: result{Updated: []string{"loop.js"}, Saved: map[string]string{"loop.js": "loop.js.old"}}},
		{name: "a dry run changes nothing", files: map[string]*string{"loop.js": &mine}, args: []string{"--replace-changed", "--dry-run"},
			want: result{Updated: []string{"loop.js"}, Saved: map[string]string{"loop.js": "loop.js.old"}}, unchanged: "loop.js"},
		{name: "a changed package.json keeps its lock file", files: map[string]*string{"package.json": &sdk},
			want: result{Kept: []string{"package.json"}, Dependencies: []string{"@anthropic-ai/sdk@^1.25.0"}}, unchanged: "package.json"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := agentProject(t, tt.files)
			*main.JsonOutput = true
			defer func() { *main.JsonOutput = false }()
			out := captureAddDatadogStdout(t)
			if code := main.CmdWebAgents(append([]string{"update", "--path", dir}, tt.args...)); code != tt.code {
				t.Fatalf("agent update = %d, want %d\n%s", code, tt.code, out)
			}
			var got result
			if err := json.Unmarshal([]byte(out.String()), &got); err != nil {
				t.Fatalf("output: %v\n%s", err, out)
			}
			for name, pair := range map[string][2][]string{"updated": {got.Updated, tt.want.Updated}, "added": {got.Added, tt.want.Added}, "kept": {got.Kept, tt.want.Kept},
				"blocked": {got.Blocked, tt.want.Blocked}, "dependencies": {got.Dependencies, tt.want.Dependencies}} {
				if strings.Join(pair[0], ",") != strings.Join(pair[1], ",") {
					t.Errorf("%s = %v, want %v", name, pair[0], pair[1])
				}
			}
			if len(got.Saved) != len(tt.want.Saved) || got.Saved["loop.js"] != tt.want.Saved["loop.js"] {
				t.Errorf("saved = %v, want %v", got.Saved, tt.want.Saved)
			}
			if tt.unchanged != "" && readAgentFile(t, dir, tt.unchanged) != *tt.files[tt.unchanged] {
				t.Errorf("%s was changed", tt.unchanged)
			}
			if _, err := os.Stat(filepath.Join(dir, "user.js")); tt.code != 0 && err == nil {
				t.Error("a stopped update wrote a file")
			}
			if tt.unchanged != "loop.js" && readAgentFile(t, dir, "loop.js") != starterFile(t, "loop.js") {
				t.Error("loop.js is not the starter's")
			}
			if tt.unchanged != "loop.js" && tt.want.Saved != nil && readAgentFile(t, dir, "loop.js.old") != mine {
				t.Error("loop.js.old does not hold the developer's version")
			}
		})
	}
}

func TestCmdWebAgentUpdateNeedsAnAgent(t *testing.T) {
	dir := t.TempDir()
	if code := main.CmdWebAgents([]string{"update", "--path", dir}); code == 0 {
		t.Fatal("agent update accepted a directory without an agent")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("agent update wrote %v", entries)
	}
}

func TestCmdWebAgentUpdateOfAHostedAgent(t *testing.T) {
	var asked []string
	out, _ := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(api.WebAgent{App: "support", DeploymentID: "dep-2"})
	})
	if code := main.CmdWebAgents([]string{"update", "--app", "support", "--dry-run"}); code == 0 || len(asked) != 0 {
		t.Fatalf("a dry run of a deploy = %d, asked %v", code, asked)
	}
	if code := main.CmdWebAgents([]string{"update", "--app", "support"}); code != 0 || !strings.Contains(out.String(), "dep-2") || !slices.Equal(asked, []string{"POST /v1/apps/support/web-agent/update"}) {
		t.Fatalf("update = %d %s, asked %v", code, out, asked)
	}
}
