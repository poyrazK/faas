package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// An agent's own image is the VM's whole root filesystem, and may name a
// preset (ADR-20261231150500 §2). The preset's program is not in it: it runs
// from the shared base, drive0, which is mounted beside the image. The
// presets are musl programs, and the image may be a glibc one, so guest-init
// lends the musl loader too; glibc programs never read either file.
const (
	agentPresetBaseDir = "/run/gregale/base"
	// agentPresetBinDir holds only the harnesses, so it goes first on PATH: a
	// `claude` of the image's own must not run in place of the preset's.
	agentPresetBinDir = "/run/gregale/bin"
	// agentPresetToolsDir holds what a harness expects of the base and the
	// image may lack. It goes last, so the image's own tools win.
	agentPresetToolsDir = "/run/gregale/tools"

	muslLoader = "/lib/ld-musl-x86_64.so.1"
	muslPath   = "/etc/ld-musl-x86_64.path"
	// muslDefaultPath is where musl looks when it has no path file.
	muslDefaultPath = "/lib\n/usr/local/lib\n/usr/lib\n"

	agentPresetModules = "opt/gregale/agents/node_modules"
)

// agentPresetPrograms are the harnesses in the base, by command name. Codex's
// npm command is a Node script, and the image need not have Node: its own
// binary is run.
var agentPresetPrograms = map[string]string{
	"claude":   agentPresetModules + "/@anthropic-ai/claude-code/bin/claude.exe",
	"opencode": agentPresetModules + "/opencode-ai/bin/opencode.exe",
	"codex":    agentPresetModules + "/@openai/codex-linux-x64/vendor/*/bin/codex",
}

// agentPresetTools: Claude Code is told to use the system's ripgrep.
var agentPresetTools = map[string]string{"rg": "usr/bin/rg"}

// errAgentImageUnsupported is an image a preset cannot run in; its text is
// shown to the customer.
var errAgentImageUnsupported = errors.New("the agent's image cannot run this preset")

// linkAgentPreset puts the preset programs of the base mounted at
// root+agentPresetBaseDir into the image at root. root is "/" in a guest.
func linkAgentPreset(root string) error {
	at := func(p string) string { return filepath.Join(root, p) }
	if _, err := os.Stat(at("/bin/sh")); err != nil {
		return fmt.Errorf("%w: it has no /bin/sh", errAgentImageUnsupported)
	}
	if err := linkMusl(root); err != nil {
		return err
	}
	for dir, programs := range map[string]map[string]string{agentPresetBinDir: agentPresetPrograms, agentPresetToolsDir: agentPresetTools} {
		if err := os.MkdirAll(at(dir), 0o755); err != nil {
			return fmt.Errorf("create %s: %w", dir, err)
		}
		for name, program := range programs {
			found, err := filepath.Glob(filepath.Join(at(agentPresetBaseDir), program))
			if err != nil || len(found) != 1 {
				return fmt.Errorf("the base holds %d files for %s", len(found), name)
			}
			target := agentPresetBaseDir + strings.TrimPrefix(found[0], at(agentPresetBaseDir))
			if err := os.Symlink(target, at(filepath.Join(dir, name))); err != nil && !errors.Is(err, fs.ErrExist) {
				return fmt.Errorf("link %s: %w", name, err)
			}
		}
	}
	return nil
}

// linkMusl gives the image the base's musl loader when it has none, and lets
// musl programs find the base's libraries. An image without the loader is a
// glibc one, whose folders may hold glibc libraries of the same names, so
// musl programs then look only in the base.
func linkMusl(root string) error {
	at := func(p string) string { return filepath.Join(root, p) }
	libraries := agentPresetBaseDir + "/lib\n" + agentPresetBaseDir + "/usr/lib\n"
	linked, _ := os.Readlink(at(muslLoader))
	lent := linked == agentPresetBaseDir+muslLoader // by an earlier call
	if _, err := os.Stat(at(muslLoader)); err == nil && !lent {
		//nolint:forbidigo // guest-init reads the image it runs in.
		own, err := os.ReadFile(at(muslPath))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			own = []byte(muslDefaultPath)
		case err != nil:
			return fmt.Errorf("read %s: %w", muslPath, err)
		}
		libraries = strings.TrimRight(string(own), "\n") + "\n" + libraries
	} else if !lent {
		if err := os.MkdirAll(at("/lib"), 0o755); err != nil {
			return fmt.Errorf("create /lib: %w", err)
		}
		if err := os.Symlink(agentPresetBaseDir+muslLoader, at(muslLoader)); err != nil {
			return fmt.Errorf("link the musl loader: %w", err)
		}
	}
	if err := os.MkdirAll(at("/etc"), 0o755); err != nil {
		return fmt.Errorf("create /etc: %w", err)
	}
	if err := os.WriteFile(at(muslPath), []byte(libraries), 0o644); err != nil { //nolint:gosec // every user's programs read it.
		return fmt.Errorf("write %s: %w", muslPath, err)
	}
	return nil
}

// agentPresetPath puts the preset programs first and the lent tools last on
// the PATH of env.
func agentPresetPath(env []string) []string {
	out := make([]string, len(env))
	for i, entry := range env {
		if value, ok := strings.CutPrefix(entry, "PATH="); ok {
			parts := []string{agentPresetBinDir}
			if value != "" {
				parts = append(parts, value)
			}
			entry = "PATH=" + strings.Join(append(parts, agentPresetToolsDir), ":")
		}
		out[i] = entry
	}
	return out
}

// checkAgentPresetShell refuses Claude Code in an image without the shells it
// runs commands with: it would start, and then fail every command.
func checkAgentPresetShell(root string, command, env []string) error {
	uses := false
	for _, arg := range command {
		uses = uses || arg == "claude" // the command may start it through sh
	}
	if !uses {
		return nil
	}
	for _, entry := range env {
		value, ok := strings.CutPrefix(entry, "PATH=")
		if !ok {
			continue
		}
		for _, dir := range filepath.SplitList(value) {
			for _, shell := range []string{"bash", "zsh"} {
				if info, err := os.Stat(filepath.Join(root, dir, shell)); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
					return nil
				}
			}
		}
	}
	return fmt.Errorf("%w: Claude Code needs bash or zsh; install one in the Dockerfile", errAgentImageUnsupported)
}
