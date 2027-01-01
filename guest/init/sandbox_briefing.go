package main

// The briefing a session's coding agent reads at its start
// (ADR-20270101160500 §3). guest-init writes it before the session's first
// command and not at boot: a session restores from a snapshot taken before
// anyone owned it.

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const (
	// sandboxPresetCatalog is in the agent presets' image alone.
	sandboxPresetCatalog = "usr/share/faas/agent-presets.json"
	// sandboxBriefingTimeout bounds what one try adds to a command's start,
	// and sandboxBriefingTries how many commands may pay for it.
	sandboxBriefingTimeout = 500 * time.Millisecond
	sandboxBriefingTries   = 3

	sandboxBriefingFile = "etc/gregale/sandbox.md"
	claudeBriefingFile  = "etc/claude-code/CLAUDE.md"
	codexBriefingFile   = "etc/codex/config.toml"
	openCodeConfigFile  = "etc/opencode/opencode.json"

	// The marks tell a file the platform wrote from one of the image's or the
	// customer's, which is never changed.
	markdownBriefingMark = "<!-- Written by Gregale for this sandbox. -->\n"
	codexBriefingMark    = "# Written by Gregale for this sandbox.\n"
	openCodeBriefing     = `{"$schema":"https://opencode.ai/config.json","instructions":["/` + sandboxBriefingFile + `"]}` + "\n"
)

// sandboxBriefer writes the briefing once per session, and again in a fork.
type sandboxBriefer struct {
	root string
	ask  func() (sandboxproto.CLIReply, error)
	// memMB is the VM's memory.
	memMB func() int
	log   *slog.Logger

	mu    sync.Mutex
	tries int
	done  bool
}

// before is called ahead of each command the host starts. It does nothing
// after the first answer.
func (b *sandboxBriefer) before() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.done || b.tries >= sandboxBriefingTries {
		return
	}
	//nolint:forbidigo // a fixed file of the platform's own image
	if _, err := os.Stat(filepath.Join(b.root, sandboxPresetCatalog)); err != nil {
		b.done = true
		return
	}
	b.tries++
	reply, err := b.ask()
	if err != nil || reply.Error != "" || reply.Session == nil {
		b.log.Debug("sandbox: briefing not ready", "err", err, "refused", reply.Error)
		return
	}
	b.done = true
	if !reply.Session.Briefing && !b.written() {
		return
	}
	if err := b.write(sandboxBriefing(reply.Session, b.memMB())); err != nil {
		b.log.Warn("sandbox: briefing not written", "err", err)
	}
}

// again lets the next command write the briefing anew: a fork holds its
// source's.
func (b *sandboxBriefer) again() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.done, b.tries = false, 0
}

// written reports whether this disk already holds a briefing, as a fork's
// does.
func (b *sandboxBriefer) written() bool {
	_, err := os.Lstat(filepath.Join(b.root, sandboxBriefingFile))
	return err == nil
}

func (b *sandboxBriefer) write(text string) error {
	return errors.Join(
		b.place(sandboxBriefingFile, markdownBriefingMark, text),
		b.place(claudeBriefingFile, markdownBriefingMark, text),
		// A literal string: TOML reads no escapes in it, and the text holds
		// no ''' of its own.
		b.place(codexBriefingFile, codexBriefingMark, "developer_instructions = '''\n"+text+"'''\n"),
		b.place(openCodeConfigFile, openCodeBriefing, ""),
	)
}

// place writes mark and text to name, unless a file is there that does not
// start with mark.
func (b *sandboxBriefer) place(name, mark, text string) error {
	target := filepath.Join(b.root, name)
	info, err := os.Lstat(target)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	case !info.Mode().IsRegular():
		return nil
	default:
		//nolint:forbidigo // a fixed path in the platform's own image
		own, err := os.ReadFile(target)
		if err != nil {
			return err
		}
		if !bytes.HasPrefix(own, []byte(mark)) {
			return nil
		}
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // the agent's user reads it.
		return err
	}
	tmp, err := os.CreateTemp(dir, ".gregale-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, writeErr := tmp.WriteString(mark + text)
	if err := errors.Join(writeErr, tmp.Chmod(0o644), tmp.Close()); err != nil { //nolint:gosec // the agent's user reads it.
		return err
	}
	return os.Rename(tmp.Name(), target)
}

// sandboxNetworkMeaning says what a network mode lets through.
func sandboxNetworkMeaning(mode string) string {
	switch mode {
	case api.SandboxNetworkNone:
		return "nothing outside the sandbox can be reached"
	case api.SandboxNetworkRegistries:
		return "package registries and Git hosts only; other hosts are blocked"
	case api.SandboxNetworkWeb:
		return "the web over ports 80 and 443"
	}
	return "set by the person who made the sandbox"
}

// sandboxBriefing is the text. An agent takes it as instructions, so it
// holds the platform's words alone: no host, label or name anyone chose.
func sandboxBriefing(s *sandboxproto.CLISession, memMB int) string {
	if memMB <= 0 {
		memMB = s.RAMMB
	}
	lines := []string{
		"# This machine is a Gregale sandbox",
		"",
		"You work inside a small virtual machine made for this task. The `gregale` command here describes and manages this sandbox only; it has no access to the account.",
		"",
		"- Run `gregale sandbox info` to see the limits, free memory and disk, network, blocked hosts and services as they are now. Run it when something fails for no clear reason.",
		fmt.Sprintf("- Memory: %d MB. A process that needs more is killed (exit code 137, \"Killed\"). Use fewer parallel jobs; the same command will fail again.", memMB),
		"- Network: " + sandboxNetworkMeaning(s.Network) + ". Do not try to get around a blocked host. Say which host you need.",
		"- Servers and watchers: run `gregale sandbox service start NAME --port 8000 -- COMMAND`. It waits until the port answers and keeps the output (`gregale sandbox service logs NAME`). Do not use `&` or `nohup`.",
	}
	if s.Kind == api.SandboxKindPersistent {
		lines = append(lines, "- Files: /workspace is kept while the sandbox is paused and resumed. Keep your work there.")
	} else {
		lines = append(lines, "- Files: work in /workspace. Nothing here is kept after the sandbox ends, so commit and push, or tell the person what to download.")
	}
	if len(s.MCPServers) > 0 {
		lines = append(lines, "- More tools: an MCP server at "+api.SandboxMCPURL+" offers the tools this sandbox may use.")
	}
	for _, action := range s.SelfService {
		switch action {
		case api.SandboxSelfCheckpoint:
			lines = append(lines, "- Before a risky change, save a checkpoint: `gregale sandbox checkpoint NAME`. The person can start a new sandbox from it.")
		case api.SandboxSelfExtend:
			lines = append(lines, "- If the work will outlast the sandbox, add time: `gregale sandbox extend 30m`. It is billed, so add only what you need.")
		case api.SandboxSelfPorts:
			lines = append(lines, "- To show the person a page you serve: `gregale sandbox expose 8000`. The address is private to them.")
		}
	}
	return strings.Join(lines, "\n") + "\n"
}
