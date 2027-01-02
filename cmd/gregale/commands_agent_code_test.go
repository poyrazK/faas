package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeAgentCodeFiles(t *testing.T, files ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, file := range files {
		name := filepath.Join(dir, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestAgentCodePackage(t *testing.T) {
	dir := writeAgentCodeFiles(t, "package.json", "agents/a.ts", "bots/package.json", "bots/src/b.ts")
	for file, want := range map[string][2]string{
		"agents/a.ts":   {".", "agents/a.ts"},
		"bots/src/b.ts": {"bots", "src/b.ts"},
	} {
		folder, rest, err := agentCodePackage(dir, file)
		if err != nil || [2]string{folder, rest} != want {
			t.Errorf("%s: %q, %q, %v; want %v", file, folder, rest, err, want)
		}
	}
	if _, _, err := agentCodePackage(dir, "agents/none.ts"); err == nil || !strings.Contains(err.Error(), "is not a file") {
		t.Errorf("missing file: %v", err)
	}
	if _, _, err := agentCodePackage(writeAgentCodeFiles(t, "a.ts"), "a.ts"); err == nil || !strings.Contains(err.Error(), "no package.json") {
		t.Errorf("no package.json: %v", err)
	}
}

func TestAgentCodeEnvLeavesKeysOut(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "sk-secret")
	if env := strings.Join(agentCodeEnv(), "\n"); strings.Contains(env, "sk-secret") || !strings.Contains(env, "PATH=") {
		t.Fatalf("env = %s", env)
	}
}

func TestAgentExportRefusesAnAgentInCode(t *testing.T) {
	dir := writeAgentCodeFiles(t, "package.json", "agents/a.ts")
	if err := os.WriteFile(filepath.Join(dir, "gregale.yaml"), []byte("agents_only: true\nagents:\n  - name: support\n    code: agents/a.ts\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(t.TempDir(), "tasks")
	if _, err := exportAgentTests(t.Context(), agentExportOptions{agent: "support", dir: dir, output: output}); err == nil || !strings.Contains(err.Error(), "written in code") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatalf("the output directory was made: %v", err)
	}
}
