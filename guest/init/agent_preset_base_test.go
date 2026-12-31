package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// presetImage lays out an image with files and the base mounted beside it.
func presetImage(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	base := map[string]string{
		"lib/ld-musl-x86_64.so.1": "", "usr/bin/rg": "",
		agentPresetModules + "/@anthropic-ai/claude-code/bin/claude.exe":                           "",
		agentPresetModules + "/opencode-ai/bin/opencode.exe":                                       "",
		agentPresetModules + "/@openai/codex-linux-x64/vendor/x86_64-unknown-linux-musl/bin/codex": "",
	}
	for name, content := range base {
		writePresetFile(t, filepath.Join(root, agentPresetBaseDir, name), content)
	}
	for name, content := range files {
		writePresetFile(t, filepath.Join(root, name), content)
	}
	return root
}

func writePresetFile(t *testing.T, name, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(content), 0o755); err != nil { //nolint:gosec // programs of a test image.
		t.Fatal(err)
	}
}

// adr: 20261231150500 §2 — a glibc image gets the loader, and its own
// libraries are never offered to a musl program.
func TestLinkAgentPresetInAGlibcImage(t *testing.T) {
	root := presetImage(t, map[string]string{"bin/sh": "", "usr/lib/libstdc++.so.6": "glibc"})
	for range 2 { // a second call finds its own links
		if err := linkAgentPreset(root); err != nil {
			t.Fatal(err)
		}
	}
	for link, want := range map[string]string{
		muslLoader:                      agentPresetBaseDir + muslLoader,
		agentPresetBinDir + "/claude":   agentPresetBaseDir + "/" + agentPresetPrograms["claude"],
		agentPresetBinDir + "/codex":    agentPresetBaseDir + "/" + strings.Replace(agentPresetPrograms["codex"], "*", "x86_64-unknown-linux-musl", 1),
		agentPresetToolsDir + "/rg":     agentPresetBaseDir + "/usr/bin/rg",
		agentPresetBinDir + "/opencode": agentPresetBaseDir + "/" + agentPresetPrograms["opencode"],
	} {
		if got, err := os.Readlink(filepath.Join(root, link)); err != nil || got != want {
			t.Errorf("%s -> %q, %v; want %q", link, got, err, want)
		}
	}
	got, err := os.ReadFile(filepath.Join(root, muslPath))
	if err != nil || !strings.HasPrefix(string(got), agentPresetBaseDir) || strings.Contains(string(got), "\n/usr/lib\n") {
		t.Errorf("path file %q, %v; want only the base's folders", got, err)
	}
}

func TestLinkAgentPresetKeepsAnImagesOwnMusl(t *testing.T) {
	for name, tc := range map[string]struct{ own, want string }{
		"no path file": {"", muslDefaultPath},
		"path file":    {"/opt/lib", "/opt/lib\n"},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"bin/sh": "", muslLoader: "own"}
			if tc.own != "" {
				files[muslPath] = tc.own
			}
			root := presetImage(t, files)
			if err := linkAgentPreset(root); err != nil {
				t.Fatal(err)
			}
			loader, _ := os.ReadFile(filepath.Join(root, muslLoader))
			paths, _ := os.ReadFile(filepath.Join(root, muslPath))
			if string(loader) != "own" || string(paths) != tc.want+agentPresetBaseDir+"/lib\n"+agentPresetBaseDir+"/usr/lib\n" {
				t.Errorf("loader %q, paths %q", loader, paths)
			}
		})
	}
}

func TestAgentPresetImageRefusals(t *testing.T) {
	if err := linkAgentPreset(presetImage(t, nil)); !errors.Is(err, errAgentImageUnsupported) {
		t.Errorf("an image without /bin/sh: %v", err)
	}
	env := []string{"PATH=/usr/bin:/bin"}
	bare, withBash := presetImage(t, map[string]string{"bin/sh": ""}), presetImage(t, map[string]string{"bin/sh": "", "usr/bin/bash": ""})
	claude := []string{"sh", "-c", "exec", "sh", "claude", "-p", "x"}
	if err := checkAgentPresetShell(bare, claude, env); !errors.Is(err, errAgentImageUnsupported) {
		t.Errorf("claude without bash: %v", err)
	}
	if err := checkAgentPresetShell(withBash, claude, env); err != nil {
		t.Errorf("claude with bash: %v", err)
	}
	if err := checkAgentPresetShell(bare, []string{"codex", "exec"}, env); err != nil {
		t.Errorf("codex needs no bash: %v", err)
	}
}

func TestAgentPresetPath(t *testing.T) {
	got := agentPresetPath([]string{"A=1", "PATH=/usr/local/go/bin:/bin"})
	if want := []string{"A=1", "PATH=" + agentPresetBinDir + ":/usr/local/go/bin:/bin:" + agentPresetToolsDir}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
