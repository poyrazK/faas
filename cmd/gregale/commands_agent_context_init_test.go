package main_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for p, body := range files {
		full := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestAgentPackageInitThenPush(t *testing.T) {
	srv := (&fakeAgentContextAPI{}).serve(t)
	dir := writeTestTree(t, map[string]string{"AGENTS.md": "Use the Dialog component.", ".claude/skills/pdf/SKILL.md": "---\nname: pdf\n---\nx", "docs/a.md": "A"})
	code, out := runAgentContextCLI(t, srv, "agent", "package", "init", dir, "--name", "frontend", "--docs", "docs")
	if code != 0 || !strings.Contains(out, "instructions/agents.md <- AGENTS.md") || !strings.Contains(out, "gregale agent package push") {
		t.Fatalf("init: %d %q", code, out)
	}
	pkg := filepath.Join(dir, "agent-context")
	for p, want := range map[string]string{"context.yaml": "name: frontend\n", "instructions/agents.md": "Use the Dialog component.", "knowledge/docs/a.md": "A"} {
		if raw, err := os.ReadFile(filepath.Join(pkg, p)); err != nil || string(raw) != want {
			t.Errorf("%s = %q, %v", p, raw, err)
		}
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "package", "push", pkg); code != 0 || !strings.Contains(out, "Pushed frontend@2") {
		t.Fatalf("push: %d %q", code, out)
	}
	// A second run does not overwrite edits, and --force does not import the
	// package it wrote.
	if code, _ := runAgentContextCLI(t, srv, "agent", "package", "init", dir); code != 1 {
		t.Fatalf("init over files: %d", code)
	}
	code, out = runAgentContextCLI(t, srv, "agent", "package", "init", dir, "--force", "--json")
	var got struct {
		Files []struct{ Source string } `json:"files"`
	}
	if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil || len(got.Files) != 2 {
		t.Fatalf("init --force --json: %d %v %q", code, err, out)
	}
}

// A file whose source is gone stays in the package, so init names it.
func TestAgentPackageInitForceNamesLeftovers(t *testing.T) {
	srv := (&fakeAgentContextAPI{}).serve(t)
	dir := writeTestTree(t, map[string]string{"AGENTS.md": "x", "GEMINI.md": "y"})
	if code, out := runAgentContextCLI(t, srv, "agent", "package", "init", dir, "--name", "frontend"); code != 0 {
		t.Fatalf("init: %d %q", code, out)
	}
	if err := os.Remove(filepath.Join(dir, "GEMINI.md")); err != nil {
		t.Fatal(err)
	}
	code, out := runAgentContextCLI(t, srv, "agent", "package", "init", dir, "--name", "frontend", "--force", "--json")
	var got struct{ Warnings []string }
	if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil || len(got.Warnings) != 1 || !strings.HasPrefix(got.Warnings[0], "instructions/gemini.md was there before") {
		t.Fatalf("init --force: %d %v %q", code, err, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "agent-context/instructions/gemini.md")); err != nil {
		t.Fatalf("init removed a file it cannot know is its own: %v", err)
	}
}

func TestAgentPackageInitRefusals(t *testing.T) {
	srv := (&fakeAgentContextAPI{}).serve(t)
	if code, _ := runAgentContextCLI(t, srv, "agent", "package", "init", t.TempDir()); code != 1 {
		t.Fatalf("empty repository: %d", code)
	}
	// A link must not bring in a file from outside the repository.
	outside := writeTestTree(t, map[string]string{"private.md": "private"})
	dir := writeTestTree(t, map[string]string{"AGENTS.md": "x"})
	if err := os.Symlink(filepath.Join(outside, "private.md"), filepath.Join(dir, "CLAUDE.md")); err != nil {
		t.Skip(err)
	}
	code, out := runAgentContextCLI(t, srv, "agent", "package", "init", dir)
	if code != 0 || !strings.Contains(out, "CLAUDE.md: it could not be read") {
		t.Fatalf("init with an outside link: %d %q", code, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "agent-context/instructions/claude.md")); err == nil {
		t.Fatal("a file outside the repository was imported")
	}
}
