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

func readPresetFile(t *testing.T, root, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func allLoad(...string) error { return nil }

const baseLibraries = agentPresetBaseDir + "/lib\n" + agentPresetBaseDir + "/usr/lib\n"

// adr: 20261231150500 §2 — a glibc image gets the loader, and its own
// libraries are never offered to a musl program.
func TestLinkAgentPresetInAGlibcImage(t *testing.T) {
	root := presetImage(t, map[string]string{"bin/sh": "", "usr/lib/libstdc++.so.6": "glibc"})
	for range 2 { // a second call finds its own links
		if err := linkAgentPreset(root, "claude-code", allLoad); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := os.Readlink(filepath.Join(root, muslLoader)); err != nil || got != agentPresetBaseDir+muslLoader {
		t.Errorf("loader -> %q, %v", got, err)
	}
	modules := agentPresetBaseDir + "/" + agentPresetModules
	for name, want := range map[string]string{
		agentPresetBinDir + "/claude":   "#!/bin/sh\nunset LD_PRELOAD\nexec " + modules + "/@anthropic-ai/claude-code/bin/claude.exe \"$@\"\n",
		agentPresetBinDir + "/opencode": "#!/bin/sh\nunset LD_PRELOAD LD_LIBRARY_PATH\nexec " + modules + "/opencode-ai/bin/opencode.exe \"$@\"\n",
		agentPresetBinDir + "/codex":    "#!/bin/sh\nexec " + modules + "/@openai/codex-linux-x64/vendor/x86_64-unknown-linux-musl/bin/codex \"$@\"\n",
		agentPresetToolsDir + "/rg":     "#!/bin/sh\nunset LD_PRELOAD LD_LIBRARY_PATH\nexec " + agentPresetBaseDir + "/usr/bin/rg \"$@\"\n",
		muslPath:                        baseLibraries,
		codexConfig:                     "allow_login_shell = false\n",
	} {
		if got := readPresetFile(t, root, name); got != want {
			t.Errorf("%s is %q, want %q", name, got, want)
		}
	}
}

func TestLinkAgentPresetKeepsAnImagesOwnCodexConfig(t *testing.T) {
	root := presetImage(t, map[string]string{"bin/sh": "", codexConfig: "own"})
	if err := linkAgentPreset(root, "codex", allLoad); err != nil {
		t.Fatal(err)
	}
	if got := readPresetFile(t, root, codexConfig); got != "own" {
		t.Errorf("config %q", got)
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
			if err := linkAgentPreset(root, "claude-code", allLoad); err != nil {
				t.Fatal(err)
			}
			if got := readPresetFile(t, root, muslLoader); got != "own" {
				t.Errorf("loader %q", got)
			}
			if got := readPresetFile(t, root, muslPath); got != tc.want+baseLibraries {
				t.Errorf("paths %q", got)
			}
		})
	}
}

// adr: 20261231150500 §2 — the presets' own libraries go before the image's
// only when a preset does not load otherwise, and only the preset the run
// uses can refuse the image.
func TestLinkAgentPresetLendsLibrariesToAnOwnMusl(t *testing.T) {
	root := presetImage(t, map[string]string{"bin/sh": "", muslLoader: "own"})
	needsLent := func(args ...string) error {
		if args[0] == "--list" && !strings.HasPrefix(readPresetFile(t, root, muslPath), agentPresetLibDir+"\n") {
			return errMuslLoad
		}
		return nil
	}
	if err := linkAgentPreset(root, "opencode", needsLent); err != nil {
		t.Fatal(err)
	}
	if got, want := readPresetFile(t, root, muslPath), agentPresetLibDir+"\n"+muslDefaultPath+baseLibraries; got != want {
		t.Errorf("paths %q, want %q", got, want)
	}
	if got, err := os.Readlink(filepath.Join(root, agentPresetLibDir, "libstdc++.so.6")); err != nil || got != agentPresetBaseDir+"/usr/lib/libstdc++.so.6" {
		t.Errorf("libstdc++ -> %q, %v", got, err)
	}

	files := map[string]string{"bin/sh": "", muslLoader: "own"}
	for name, load := range map[string]func(...string) error{
		"a symbol is missing": func(args ...string) error {
			if strings.Contains(args[len(args)-1], "opencode") {
				return errMuslLoad
			}
			return nil
		},
		"the lent libraries crash": func(args ...string) error {
			if args[0] != "--list" {
				return errMuslLoad
			}
			return needsLent(args...)
		},
	} {
		t.Run(name, func(t *testing.T) {
			root = presetImage(t, files)
			if err := linkAgentPreset(root, "opencode", load); !errors.Is(err, errAgentImageUnsupported) {
				t.Errorf("an image that cannot load the run's preset: %v", err)
			}
		})
	}
	// A load that did not finish says nothing about the image.
	for _, failing := range []int{1, 2, 3} {
		calls, slow := 0, errors.New("signal: killed")
		err := linkAgentPreset(presetImage(t, files), "opencode", func(...string) error {
			calls++
			switch calls {
			case failing:
				return slow
			case 1:
				return errMuslLoad
			}
			return nil
		})
		if !errors.Is(err, slow) || errors.Is(err, errAgentImageUnsupported) {
			t.Errorf("load %d did not finish: %v", failing, err)
		}
	}
	other := presetImage(t, files)
	if err := linkAgentPreset(other, "codex", func(args ...string) error {
		if strings.Contains(args[len(args)-1], "codex") {
			return nil
		}
		return errMuslLoad
	}); err != nil || strings.Contains(readPresetFile(t, other, muslPath), agentPresetLibDir) {
		t.Errorf("a preset the run does not use changed the image: %v", err)
	}
}

func TestAgentPresetImageRefusals(t *testing.T) {
	if err := linkAgentPreset(presetImage(t, nil), "codex", allLoad); !errors.Is(err, errAgentImageUnsupported) {
		t.Errorf("an image without /bin/sh: %v", err)
	}
	env := []string{"PATH=/usr/bin:/bin"}
	bare, withBash := presetImage(t, map[string]string{"bin/sh": ""}), presetImage(t, map[string]string{"bin/sh": "", "usr/bin/bash": ""})
	if err := checkAgentPresetShell(bare, "claude-code", env); !errors.Is(err, errAgentImageUnsupported) {
		t.Errorf("claude without bash: %v", err)
	}
	if err := checkAgentPresetShell(withBash, "claude-code", env); err != nil {
		t.Errorf("claude with bash: %v", err)
	}
	if err := checkAgentPresetShell(bare, "codex", env); err != nil {
		t.Errorf("codex needs no bash: %v", err)
	}
}

func TestAgentPresetPath(t *testing.T) {
	got := agentPresetPath([]string{"A=1", "PATH=/usr/local/go/bin:/bin"})
	if want := []string{"A=1", "PATH=" + agentPresetBinDir + ":/usr/local/go/bin:/bin:" + agentPresetToolsDir}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
