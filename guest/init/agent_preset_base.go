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
	// agentPresetLibDir holds agentPresetLibraries, when an image needs them
	// before its own.
	agentPresetLibDir = "/run/gregale/lib"

	muslLoader = "/lib/ld-musl-x86_64.so.1"
	muslPath   = "/etc/ld-musl-x86_64.path"
	// muslDefaultPath is where musl looks when it has no path file.
	muslDefaultPath = "/lib\n/usr/local/lib\n/usr/lib\n"

	codexConfig = "/etc/codex/config.toml"

	agentPresetModules = "opt/gregale/agents/node_modules"
)

// agentPresetProgram is a program of the base the image gets a command for.
type agentPresetProgram struct {
	path string // in the base; a pattern that matches one file
	// unset names variables of the image that would load its own libraries,
	// often glibc ones, into this musl program.
	unset string
}

// agentPresetPrograms are the harnesses in the base, by command name. Codex's
// npm command is a Node script, and the image need not have Node: its own
// binary is run. It is static, so no variable changes what it loads.
var agentPresetPrograms = map[string]agentPresetProgram{
	"claude":   {path: agentPresetModules + "/@anthropic-ai/claude-code/bin/claude.exe", unset: "LD_PRELOAD"},
	"opencode": {path: agentPresetModules + "/opencode-ai/bin/opencode.exe", unset: "LD_PRELOAD LD_LIBRARY_PATH"},
	"codex":    {path: agentPresetModules + "/@openai/codex-linux-x64/vendor/*/bin/codex"},
}

// agentPresetCommands are the commands of the presets, by preset name.
var agentPresetCommands = map[string]string{"claude-code": "claude", "opencode": "opencode", "codex": "codex"}

// agentPresetTools: Claude Code is told to use the system's ripgrep.
var agentPresetTools = map[string]agentPresetProgram{"rg": {path: "usr/bin/rg", unset: "LD_PRELOAD LD_LIBRARY_PATH"}}

// agentPresetLibraries are what those programs load beside musl itself.
var agentPresetLibraries = []string{"libstdc++.so.6", "libgcc_s.so.1", "libpcre2-8.so.0"}

// errAgentImageUnsupported is an image a preset cannot run in; its text is
// shown to the customer.
var errAgentImageUnsupported = errors.New("the agent's image cannot run this preset")

// errMuslLoad is a musl loader that ran and failed. Any other error of a load
// says nothing about the image: the host may be slow, or out of memory.
var errMuslLoad = errors.New("the musl loader failed")

// linkAgentPreset puts the preset programs of the base mounted at
// root+agentPresetBaseDir into the image at root, for a run of preset. root
// is "/" in a guest. load runs the image's musl loader.
func linkAgentPreset(root, preset string, load func(args ...string) error) error {
	at := func(p string) string { return filepath.Join(root, p) }
	if _, err := os.Stat(at("/bin/sh")); err != nil {
		return fmt.Errorf("%w: it has no /bin/sh", errAgentImageUnsupported)
	}
	command, ok := agentPresetCommands[preset]
	if !ok {
		return fmt.Errorf("unknown preset %q", preset)
	}
	found := map[string]string{} // by command name
	for dir, programs := range map[string]map[string]agentPresetProgram{agentPresetBinDir: agentPresetPrograms, agentPresetToolsDir: agentPresetTools} {
		if err := os.MkdirAll(at(dir), 0o755); err != nil {
			return fmt.Errorf("create %s: %w", dir, err)
		}
		for name, program := range programs {
			files, err := filepath.Glob(filepath.Join(at(agentPresetBaseDir), program.path))
			if err != nil || len(files) != 1 {
				return fmt.Errorf("the base holds %d files for %s", len(files), name)
			}
			found[name] = agentPresetBaseDir + strings.TrimPrefix(files[0], at(agentPresetBaseDir))
			if err := writeAgentPresetCommand(at(filepath.Join(dir, name)), found[name], program); err != nil {
				return fmt.Errorf("write %s: %w", name, err)
			}
		}
	}
	if err := configureCodex(root); err != nil {
		return err
	}
	return linkMusl(root, found[command], found["rg"], load)
}

// configureCodex keeps Codex from running commands in a login shell, whose
// /etc/profile drops the image's PATH. It is Codex's system-wide file, not an
// option: options before `exec` are lost when others follow it. An image's own
// file is left alone.
func configureCodex(root string) error {
	name := filepath.Join(root, codexConfig)
	if _, err := os.Lstat(name); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return fmt.Errorf("create /etc/codex: %w", err)
	}
	if err := os.WriteFile(name, []byte("allow_login_shell = false\n"), 0o644); err != nil { //nolint:gosec // the agent's user reads it.
		return fmt.Errorf("write %s: %w", codexConfig, err)
	}
	return nil
}

// writeAgentPresetCommand writes the script at name that starts target.
func writeAgentPresetCommand(name, target string, program agentPresetProgram) error {
	script := "#!/bin/sh\n"
	if program.unset != "" {
		script += "unset " + program.unset + "\n"
	}
	script += "exec " + target + ` "$@"` + "\n"
	if err := os.WriteFile(name, []byte(script), 0o755); err != nil { //nolint:gosec // the agent's user runs it.
		return err
	}
	return os.Chmod(name, 0o755) //nolint:gosec // whatever the umask.
}

// linkMusl gives the image the base's musl loader when it has none, and lets
// musl programs find the base's libraries. An image without the loader is a
// glibc one, whose folders may hold glibc libraries of the same names, so
// musl programs then look only in the base.
//
// An image with a loader keeps it, and its own programs find their libraries
// first. Those can be too old for the presets, or glibc ones, so the presets'
// few libraries go before them when harness does not load otherwise. rg is the
// base's, a small program that uses them.
func linkMusl(root, harness, rg string, load func(args ...string) error) error {
	at := func(p string) string { return filepath.Join(root, p) }
	libraries := agentPresetBaseDir + "/lib\n" + agentPresetBaseDir + "/usr/lib\n"
	linked, _ := os.Readlink(at(muslLoader))
	lent := linked == agentPresetBaseDir+muslLoader // by an earlier call
	if _, err := os.Stat(at(muslLoader)); err != nil && !lent {
		if err := os.MkdirAll(at("/lib"), 0o755); err != nil {
			return fmt.Errorf("create /lib: %w", err)
		}
		if err := os.Symlink(agentPresetBaseDir+muslLoader, at(muslLoader)); err != nil {
			return fmt.Errorf("link the musl loader: %w", err)
		}
		lent = true
	}
	if lent {
		return writeMuslPath(root, libraries)
	}
	//nolint:forbidigo // guest-init reads the image it runs in.
	own, err := os.ReadFile(at(muslPath))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		own = []byte(muslDefaultPath)
	case err != nil:
		return fmt.Errorf("read %s: %w", muslPath, err)
	}
	libraries = strings.TrimRight(string(own), "\n") + "\n" + libraries
	if err := writeMuslPath(root, libraries); err != nil {
		return err
	}
	if err := load("--list", harness); !errors.Is(err, errMuslLoad) {
		return err
	}
	if err := os.MkdirAll(at(agentPresetLibDir), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", agentPresetLibDir, err)
	}
	for _, name := range agentPresetLibraries {
		if err := os.Symlink(agentPresetBaseDir+"/usr/lib/"+name, at(filepath.Join(agentPresetLibDir, name))); err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("link %s: %w", name, err)
		}
	}
	if err := writeMuslPath(root, agentPresetLibDir+"\n"+libraries); err != nil {
		return err
	}
	err = load("--list", harness)
	if err == nil {
		// A loader too old for the base's libraries lists them without a
		// fault, and every program that uses them then crashes.
		err = load(rg, "--version")
	}
	if errors.Is(err, errMuslLoad) {
		return fmt.Errorf("%w: its musl C library is too old or incomplete; use a newer Alpine image (%w)", errAgentImageUnsupported, err)
	}
	return err
}

func writeMuslPath(root, libraries string) error {
	name := filepath.Join(root, muslPath)
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return fmt.Errorf("create /etc: %w", err)
	}
	if err := os.WriteFile(name, []byte(libraries), 0o644); err != nil { //nolint:gosec // every user's programs read it.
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
func checkAgentPresetShell(root, preset string, env []string) error {
	if preset != "claude-code" {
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
