package main

// `gregale sandbox handoff` (ADR-20261227143703 slice 1): go on with a local
// Claude Code task in a sandbox. It starts a session, syncs the directory
// and its Git history there, sends the conversation when the user agrees,
// and resumes it in this terminal. The conversation file is copied byte for
// byte: Claude Code tells the model about the new directory itself.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/wsync"
)

const (
	sandboxHandoffUsage       = "usage: gregale sandbox handoff [local-directory] [--conversation ID] [--send-conversation] [--to WORKSPACE_DIRECTORY] [--ram-mb N] [--git=false] [--spend-limit USD | --no-open]\n       gregale sandbox handoff attach <id> [--spend-limit USD]\n       gregale sandbox handoff pull <id>"
	sandboxHandoffAttachUsage = "usage: gregale sandbox handoff attach <id> [--spend-limit USD]"
	// sandboxHandoffShell signs in as `sandbox session open` does, then
	// resumes the conversation named by $1.
	sandboxHandoffShell = sandboxClaudeReach + sandboxClaudeLogin + "exec claude --resume \"$1\"\n"
)

// sandboxHandoffRecord is what this computer remembers of one handoff: how
// to reconnect, and the bytes both sides had when the conversation was last
// sent or brought back, which the next return compares with. Conversation is
// its ID in the sandbox; File is this computer's copy.
type sandboxHandoffRecord struct {
	Version   int    `json:"version"`
	SandboxID string `json:"sandbox_id"`
	Local     string `json:"local"`
	Workdir   string `json:"workdir"`
	// Inside is the way from the synced directory, a repository's top, to the
	// conversation's: Local and Workdir both end with it.
	Inside       string    `json:"inside,omitempty"`
	Conversation string    `json:"conversation"`
	File         string    `json:"file"`
	Bytes        int64     `json:"bytes"`
	SHA256       string    `json:"sha256"`
	Terminal     string    `json:"terminal,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

type sandboxHandoffOptions struct {
	local, rel string
	// top and topRel are what is synced: the same, or the repository local
	// is in, which local and rel are inside of.
	top, topRel, inside string
	conversation        string
	consent             bool
	ramMB               int
	git, noOpen         bool
	// spendCents lets Claude Code work with nobody connected, up to this cost.
	spendCents int64
}

var (
	errSandboxHandoffUsage     = errors.New("usage")
	errSandboxHandoffEphemeral = errors.New("--spend-limit needs a persistent sandbox, which this account does not have: any other sandbox is deleted, with Claude's work in it, soon after Claude stops. Leave out --spend-limit and stay connected")
)

func cmdSandboxHandoff(args []string) int {
	if len(args) > 0 && args[0] == "attach" {
		return cmdSandboxHandoffAttach(args[1:])
	}
	if len(args) > 0 && args[0] == "pull" {
		return cmdSandboxHandoffPull(args[1:])
	}
	o, err := parseSandboxHandoff(args)
	if errors.Is(err, errSandboxHandoffUsage) {
		PrintUsage(os.Stderr, sandboxHandoffUsage, "sandbox-handoff")
		return 1
	}
	if err != nil {
		return printErr("Invalid sandbox handoff options", err)
	}
	conversation, err := findClaudeConversation(o.local, o.conversation)
	if err != nil {
		return printErr("Could not find the conversation", err)
	}
	if err := checkClaudeConversation(conversation.Path, sandboxWorkspaceDir(o.rel)); err != nil {
		return printErr("Cannot hand off this conversation", err)
	}
	var input *os.File
	if !o.noOpen {
		if input, err = sandboxLocalTerminal(); err != nil {
			return printErr("Cannot open a sandbox terminal", fmt.Errorf("%w, or pass --no-open to send the task without opening it", err))
		}
	}
	if code := confirmSandboxHandoff(conversation, o); code != 0 {
		return code
	}
	client, err := authedClientWithDeployTimeout(api.SandboxDataTimeout)
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(sandboxSyncContext(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	record, code := sendSandboxHandoff(ctx, client, o, conversation)
	if code != 0 {
		return code
	}
	if o.noOpen {
		if jsonOutput {
			return writeJSONStdout(record)
		}
		_, _ = fmt.Fprintf(osStdout, "The task is in sandbox %s. Go on with it there:\n  gregale sandbox handoff attach %s\n", record.SandboxID, record.SandboxID)
		return 0
	}
	return openSandboxHandoff(ctx, client, record, input, o.spendCents)
}

func parseSandboxHandoff(args []string) (sandboxHandoffOptions, error) {
	var o sandboxHandoffOptions
	fs := newFlagSet("sandbox handoff", flag.ContinueOnError)
	fs.StringVar(&o.conversation, "conversation", "", "the Claude Code conversation to send (default: the directory's newest)")
	fs.BoolVar(&o.consent, "send-conversation", false, "send the conversation without asking")
	fs.IntVar(&o.ramMB, "ram-mb", 0, "the session's memory in MB, within the plan")
	fs.BoolVar(&o.git, "git", true, "let the sandbox fetch a repository's history from origin instead of sending the whole tree")
	fs.BoolVar(&o.noOpen, "no-open", false, "send the task and print how to open it")
	spend := fs.String("spend-limit", "", "keep Claude working with nobody connected until the sandbox has cost this many dollars")
	to := fs.String("to", "/workspace", "directory inside the sandbox workspace to work in")
	flags, positional := splitArgsForFlags(args, "send-conversation", "git", "no-open")
	if err := fs.Parse(flags); err != nil {
		return o, errSandboxHandoffUsage
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) > 1 {
		return o, errSandboxHandoffUsage
	}
	if o.conversation != "" {
		id, err := uuid.Parse(o.conversation)
		if err != nil {
			return o, errors.New("--conversation must be a Claude Code session ID")
		}
		o.conversation = id.String()
	}
	if *spend != "" {
		if o.noOpen {
			return o, errors.New("--spend-limit starts Claude Code; leave out --no-open, or pass --spend-limit to handoff attach later")
		}
		cents, err := parseSandboxSpendLimit(*spend)
		if err != nil {
			return o, err
		}
		o.spendCents = cents
	}
	rel, inside := sandboxproto.WorkspacePath("/workspace", *to)
	if !inside {
		return o, errors.New("--to must be a directory inside /workspace")
	}
	o.rel = rel
	local, err := filepath.Abs(append(positional, ".")[0])
	if err != nil {
		return o, err
	}
	// Claude Code files a conversation under the directory's real path.
	if o.local, err = filepath.EvalSymlinks(local); err != nil {
		return o, err
	}
	if info, err := os.Stat(o.local); err != nil {
		return o, err
	} else if !info.IsDir() {
		return o, fmt.Errorf("%s is not a directory", local)
	}
	o.top, o.topRel = o.local, o.rel
	if o.git {
		if top, inside, ok := sandboxHandoffRepo(o.local); ok {
			o.top, o.inside, o.rel = top, inside, path.Join(o.rel, inside)
		}
	}
	return o, nil
}

// confirmSandboxHandoff says what a conversation holds and asks. Nothing but
// the flag answers for the user: gregale.yaml in particular cannot, so a
// cloned repository cannot either.
func confirmSandboxHandoff(c claudeConversation, o sandboxHandoffOptions) int {
	_, _ = fmt.Fprintf(osStderr, "Conversation %s (%s, last used %s ago)\n", c.ID, sandboxSessionBytes(c.Size), time.Since(c.Modified).Round(time.Minute))
	if prompt := c.lastPrompt(); prompt != "" {
		_, _ = fmt.Fprintf(osStderr, "  Last prompt: %s\n", terminalSafeLine(prompt, 100))
	}
	if filepath.Base(filepath.Dir(c.Path)) != claudeProjectKey(o.local) {
		_, _ = fmt.Fprintf(osStderr, "This conversation belongs to another directory. It goes with the files of %s.\n", o.top)
	}
	if o.inside != "" {
		_, _ = fmt.Fprintf(osStderr, "%s is a part of the repository %s, so the whole repository goes. To send only this folder, without Git, pass --git=false.\n", o.local, o.top)
	}
	_, _ = fmt.Fprintf(osStderr, "This sends the files of %s, the last commit if it is a Git repository, and the whole conversation to a Gregale sandbox. A conversation also holds command output, the contents of files Claude read, and your own CLAUDE.md and memory. Your Claude login is not sent.\nThe sandbox gets a copy: what you or Claude add to the conversation here afterwards does not reach it.\n", o.top)
	if o.spendCents > 0 {
		_, _ = fmt.Fprintf(osStderr, "Claude goes on working there when you disconnect. %s\n", sandboxKeepAwakePrice(sandboxHandoffRAM(o.ramMB), o.spendCents))
	}
	if o.consent {
		return 0
	}
	return confirmYesNo("Send them?", "--send-conversation", "sending the conversation")
}

// sendSandboxHandoff starts a session and puts the task in it.
func sendSandboxHandoff(ctx context.Context, client *Client, o sandboxHandoffOptions, c claudeConversation) (sandboxHandoffRecord, int) {
	record := sandboxHandoffRecord{Version: 1, Local: o.local, Workdir: sandboxWorkspaceDir(o.rel), Inside: o.inside, Conversation: c.ID, File: c.Path, CreatedAt: time.Now().UTC()}
	// Not under ctx: a Ctrl-C now would leave a session whose ID nobody was
	// told.
	s, err := createSandboxHandoffSession(context.WithoutCancel(ctx), client, o.ramMB, o.spendCents)
	if err != nil {
		return record, printErr("Could not start a sandbox", err)
	}
	record.SandboxID = s.ID
	_, _ = fmt.Fprintf(osStderr, "Sandbox %s.\n", s.ID)
	var report sandboxSyncReport
	code := runSandboxSync(ctx, client, sandboxSyncOptions{ID: s.ID, Local: o.top, Rel: o.topRel, Direction: wsync.DirectionPush,
		OnConflict: wsync.OnConflictFail, Git: o.git, GitSnapshot: o.git, Brief: true, Quiet: jsonOutput, Report: &report})
	if code != 0 || ctx.Err() != nil {
		// Nothing ran in it yet: it holds nothing to keep.
		(&sandboxDev{client: client, started: true, o: sandboxDevOptions{sync: sandboxSyncOptions{ID: s.ID}}}).closeStarted(ctx)
		return record, max(code, 1)
	}
	s, err = client.GetSandbox(ctx, s.ID)
	if err == nil {
		s, err = sandboxReadyForCommands(ctx, client, s)
	}
	if err == nil && o.inside != "" {
		// Every file of the folder may be an ignored one.
		_, err = sandboxGitExec(ctx, client, s, `mkdir -p -- "$1"`, record.Workdir)
	}
	if err == nil {
		_, _ = fmt.Fprintln(osStderr, "Sending the conversation...")
		record.Bytes, record.SHA256, err = placeClaudeConversation(ctx, client, s, c, record.Workdir)
	}
	if err != nil {
		_, _ = fmt.Fprintf(osStderr, "The files are in sandbox %s, but the conversation is not. The sandbox is still running.\n  Open Claude Code there:  gregale sandbox session open --session %s\n  Close it:                gregale sandbox session delete %s\n", s.ID, record.SandboxID, record.SandboxID)
		return record, printErr("Could not send the conversation", err)
	}
	if err := saveSandboxHandoff(record); err != nil {
		_, _ = fmt.Fprintf(osStderr, "Could not remember this handoff (%v). Go on with: gregale sandbox session exec %s --workdir %s -- claude --resume %s\n", err, record.SandboxID, recoveryArgument(record.Workdir), record.Conversation)
	}
	return record, 0
}

// createSandboxHandoffSession starts a persistent session, whose pause keeps
// the conversation, or an ephemeral one where the plan has no persistent
// sessions. An ephemeral one is deleted soon after nobody uses it, so it
// takes no unattended task.
func createSandboxHandoffSession(ctx context.Context, client *Client, ramMB int, spendCents int64) (api.Sandbox, error) {
	req := api.CreateSandboxRequest{Preset: api.AgentPresetClaudeCode, Kind: api.SandboxKindPersistent, RAMMB: sandboxHandoffRAM(ramMB), Network: &api.SandboxNetwork{Mode: api.SandboxNetworkWeb}}
	_, _ = fmt.Fprintln(osStderr, "Starting a sandbox...")
	s, err := client.CreateSandbox(ctx, req)
	if !noPersistentSandboxes(err) {
		return s, err
	}
	if spendCents > 0 {
		return s, errSandboxHandoffEphemeral
	}
	_, _ = fmt.Fprintf(osStderr, "Your plan has no persistent sandboxes. This one ends, with the task in it, after %d minutes without a connection, and when its lifetime is over even with one (%d minutes on Free).\n", api.SandboxIdleExpirySec/60, api.SandboxMaxLifetimeSec[0]/60)
	req.Kind = api.SandboxKindEphemeral
	return client.CreateSandbox(ctx, req)
}

func sandboxHandoffRAM(ramMB int) int {
	if ramMB > 0 {
		return ramMB
	}
	preset, _ := agentpresets.Lookup(api.AgentPresetClaudeCode)
	return preset.DefaultRAMMB
}

// noPersistentSandboxes tells a plan or platform without persistent sessions
// from an account that uses all of its own.
func noPersistentSandboxes(err error) bool {
	var apiErr *api.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	p := apiErr.Problem
	return p.Code == api.CodeSandboxUnsupported || (p.Code == api.CodeAgentLimit && p.Limit != nil && *p.Limit == 0)
}

// openSandboxHandoff resumes the conversation in a new terminal of the
// session and attaches this one to it.
func openSandboxHandoff(ctx context.Context, client *Client, record sandboxHandoffRecord, input *os.File, spendCents int64) int {
	session, err := openSandboxSessionNoResume(ctx, client, record.SandboxID)
	if err != nil {
		return printErr("Could not reach the sandbox session", err)
	}
	if spendCents > 0 && session.session.Kind == api.SandboxKindEphemeral {
		return printErr("Could not start Claude Code", errSandboxHandoffEphemeral)
	}
	terminal, err := startSandboxHandoffTerminal(ctx, client, session.session, record, sandboxTerminalSize(input), spendCents)
	if err != nil {
		return printErr("Could not start Claude Code", err)
	}
	record.Terminal = terminal.handle
	if err := saveSandboxHandoff(record); err != nil {
		_, _ = fmt.Fprintf(osStderr, "Could not remember this terminal: %v\n", err)
	}
	return followSandboxHandoff(ctx, record, terminal, input, false)
}

// startSandboxHandoffTerminal resumes the conversation. With a spend limit it
// goes on with nobody connected, except while Claude Code only waits for its
// user: it never exits by itself, and an idle prompt must not be billed.
func startSandboxHandoffTerminal(ctx context.Context, client *Client, session api.Sandbox, record sandboxHandoffRecord, size sandboxTerminalInput, spendCents int64) (*sandboxTerminal, error) {
	preset, _ := agentpresets.Lookup(api.AgentPresetClaudeCode)
	req := sandboxTTYRequest{
		Argv: []string{"/bin/bash", "-c", sandboxHandoffShell, "claude", record.Conversation}, Workdir: record.Workdir,
		Env: sandboxClaudeEnv(preset), Timeout: sandboxproto.MaxTimeoutMillis, sandboxTerminalInput: size,
	}
	if spendCents <= 0 {
		return startSandboxTTY(ctx, client, session, req)
	}
	awake := req
	awake.Timeout, awake.KeepAwake = 0, &api.SandboxKeepAwake{SpendLimitCents: spendCents, QuietMillis: int64(api.SandboxHandoffQuietSec) * 1000}
	terminal, err := startSandboxTTY(ctx, client, session, awake)
	var apiErr *api.APIError
	if !errors.As(err, &apiErr) || apiErr.Problem.Code != api.CodeSandboxUnsupported {
		return terminal, err
	}
	_, _ = fmt.Fprintf(osStderr, "Claude cannot work here with nobody connected: %s\n", apiErr.Problem.Detail)
	return startSandboxTTY(ctx, client, session, req)
}

func followSandboxHandoff(ctx context.Context, record sandboxHandoffRecord, terminal *sandboxTerminal, input *os.File, reconnect bool) int {
	terminal.reconnect = "gregale sandbox handoff attach " + record.SandboxID
	if terminal.awake {
		_, _ = fmt.Fprintf(osStderr, "You can disconnect with Ctrl+]: Claude goes on working, and the sandbox pauses after %d minutes in which it prints nothing.\n", api.SandboxHandoffQuietSec/60)
	} else {
		_, _ = fmt.Fprintf(osStderr, "Keep this terminal connected while Claude works: the sandbox stops when nobody is connected.\n")
	}
	if terminal.limit > 0 {
		_, _ = fmt.Fprintf(osStderr, "Your plan stops this terminal after %d minutes, signing in included, even while Claude works. Attach again to go on.\n", int(terminal.limit.Minutes()))
	}
	code := attachSandboxTerminal(ctx, terminal, input, reconnect)
	_, _ = fmt.Fprintf(osStderr, "Go on with the task: %s\nBring it back here:  gregale sandbox handoff pull %s\n", terminal.reconnect, record.SandboxID)
	return code
}

func parseSandboxHandoffAttach(args []string) (string, int64, error) {
	fs := newFlagSet("sandbox handoff attach", flag.ContinueOnError)
	spend := fs.String("spend-limit", "", "keep Claude working with nobody connected until the sandbox has cost this many dollars")
	flags, positional := splitArgsForFlags(args)
	if err := fs.Parse(flags); err != nil || rejectUnexpectedFlagArgs(fs) || len(positional) != 1 {
		return "", 0, errSandboxHandoffUsage
	}
	id, err := uuid.Parse(positional[0])
	if err != nil {
		return "", 0, errors.New("the sandbox session ID must be a UUID")
	}
	if *spend == "" {
		return id.String(), 0, nil
	}
	cents, err := parseSandboxSpendLimit(*spend)
	return id.String(), cents, err
}

func cmdSandboxHandoffAttach(args []string) int {
	id, spendCents, err := parseSandboxHandoffAttach(args)
	if errors.Is(err, errSandboxHandoffUsage) {
		PrintUsage(os.Stderr, sandboxHandoffAttachUsage, "sandbox-handoff")
		return 1
	}
	if err != nil {
		return printErr("Invalid sandbox handoff options", err)
	}
	record, err := loadSandboxHandoff(id)
	if err != nil {
		return printErr("Could not find the handoff", err)
	}
	input, err := sandboxLocalTerminal()
	if err != nil {
		return printErr("Cannot open a sandbox terminal", err)
	}
	client, err := authedClientWithDeployTimeout(api.SandboxDataTimeout)
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	terminal, err := runningSandboxHandoffTerminal(ctx, client, record, func() { saySandboxHandoffAtLimit(spendCents) })
	if err != nil {
		return printErr("Could not reach the sandbox session", err)
	}
	if terminal != nil {
		if spendCents > 0 {
			_, _ = fmt.Fprintln(osStderr, "Claude Code is still running there. --spend-limit applies when it starts, so nothing changed.")
		}
		return followSandboxHandoff(ctx, record, terminal, input, true)
	}
	if code := ensureSandboxHandoffConversation(ctx, client, record, askSandboxHandoffAgain); code != 0 {
		return code
	}
	return openSandboxHandoff(ctx, client, record, input, spendCents)
}

// saySandboxHandoffAtLimit says why attach starts Claude Code again.
func saySandboxHandoffAtLimit(spendCents int64) {
	_, _ = fmt.Fprintln(osStderr, "Claude Code was stopped there at its spend limit, or at your plan's limit for a running sandbox. It starts again with the same conversation.")
	if spendCents == 0 {
		_, _ = fmt.Fprintln(osStderr, "This time it works only while you stay connected. For more time without you, attach with --spend-limit.")
	}
}

// ensureSandboxHandoffConversation sends the conversation again when the
// sandbox lost it. Only /workspace is backed up: a sandbox whose machine
// failed starts again without its home directory, so without the
// conversation and the Claude login.
func ensureSandboxHandoffConversation(ctx context.Context, client *Client, record sandboxHandoffRecord, ask func() int) int {
	connection, err := openSandboxSessionNoResume(ctx, client, record.SandboxID)
	if err != nil {
		return printErr("Could not reach the sandbox session", err)
	}
	there, err := sandboxHasClaudeConversation(ctx, client, connection.session, record)
	if err != nil {
		return printErr("Could not look for the conversation in the sandbox", err)
	}
	if there {
		return 0
	}
	_, _ = fmt.Fprintf(osStderr, "Sandbox %s was restarted from its files: the conversation and the Claude login in it are gone, with every turn made there.\n", record.SandboxID)
	f, err := openSentClaudeConversation(record)
	if err != nil {
		_, _ = fmt.Fprintf(osStderr, "Start a new conversation on the files: gregale sandbox session open --session %s\n", record.SandboxID)
		return printErr("Could not send the conversation again", err)
	}
	defer func() { _ = f.Close() }()
	if code := ask(); code != 0 {
		_, _ = fmt.Fprintf(osStderr, "Start a new conversation on the files: gregale sandbox session open --session %s\n", record.SandboxID)
		return code
	}
	if _, err := sendClaudeConversation(ctx, client, connection.session, f, record.Bytes, record.Conversation, record.Workdir); err != nil {
		return printErr("Could not send the conversation again", err)
	}
	return 0
}

func askSandboxHandoffAgain() int {
	return confirmYesNo("Send it again, as it was when last sent or brought back?", "--send-conversation", "sending the conversation")
}

// runningSandboxHandoffTerminal resumes a paused session and answers the
// terminal Claude Code still runs in, or nil when it ended. atLimit, if set,
// is called when a limit ended it while nobody was connected.
func runningSandboxHandoffTerminal(ctx context.Context, client *Client, record sandboxHandoffRecord, atLimit func()) (*sandboxTerminal, error) {
	session, err := client.GetSandbox(ctx, record.SandboxID)
	if err == nil {
		session, err = resumePausedSandbox(ctx, client, session, "")
	}
	if err == nil {
		session, err = sandboxReadyForCommands(ctx, client, session)
	}
	if err != nil || !sandboxHandle.MatchString(record.Terminal) {
		return nil, err
	}
	terminal := &sandboxTerminal{sandboxSessionConnection: &sandboxSessionConnection{client: client, session: session}, handle: record.Terminal}
	out, err := terminal.read(ctx, 0, 0, false)
	var apiErr *api.APIError
	if errors.As(err, &apiErr) && apiErr.Problem.Status == http.StatusNotFound {
		return nil, nil // a session resumed from its disk alone has no commands
	}
	if err != nil {
		return nil, err
	}
	if !out.Running {
		if out.TimedOut && out.KeepAwake && atLimit != nil {
			atLimit()
		}
		return nil, nil
	}
	terminal.awake = out.KeepAwake
	return terminal, nil
}

func sandboxHandoffPath(id string) (string, error) {
	dir, err := sandboxSyncStateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(dir), "handoff", id+".json"), nil
}

func saveSandboxHandoff(record sandboxHandoffRecord) error {
	path, err := sandboxHandoffPath(record.SandboxID)
	if err != nil {
		return err
	}
	return writePrivateDeployState(path, record)
}

func loadSandboxHandoff(id string) (sandboxHandoffRecord, error) {
	var record sandboxHandoffRecord
	path, err := sandboxHandoffPath(id)
	if err != nil {
		return record, err
	}
	//nolint:forbidigo // the CLI's own state file under the user cache directory
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return record, fmt.Errorf("this computer handed no task to sandbox %s; open Claude Code there with `gregale sandbox session open --session %s`", id, id)
		}
		return record, err
	}
	if json.Unmarshal(data, &record) != nil || uuid.Validate(record.Conversation) != nil || record.Version != 1 || record.SandboxID != id || !sandboxHandoffWorkdir(record.Workdir) || !record.insideBoth() {
		return record, fmt.Errorf("%s is damaged", path)
	}
	return record, nil
}

// synced answers the two directories a handoff keeps in step.
func (r sandboxHandoffRecord) synced() (local, workdir string) {
	if r.Inside == "" {
		return r.Local, r.Workdir
	}
	return strings.TrimSuffix(r.Local, string(filepath.Separator)+filepath.FromSlash(r.Inside)), strings.TrimSuffix(r.Workdir, "/"+r.Inside)
}

func (r sandboxHandoffRecord) insideBoth() bool {
	local, workdir := r.synced()
	return r.Inside == "" || local != r.Local && workdir != r.Workdir && sandboxHandoffWorkdir(workdir)
}

// sandboxHandoffRepo answers the top of the repository dir is a tracked part
// of, and the way from there to dir. A folder the repository does not track or
// ignores goes alone, and so does one whose repository is the home directory:
// it would take everything else there along.
func sandboxHandoffRepo(dir string) (top, inside string, ok bool) {
	top, err := filepath.EvalSymlinks(sandboxSyncRepoTop(dir))
	if err != nil || top == dir {
		return "", "", false
	}
	if home, err := os.UserHomeDir(); err == nil {
		if home, err = filepath.EvalSymlinks(home); err == nil && home == top {
			return "", "", false
		}
	}
	inside, err = filepath.Rel(top, dir)
	if err != nil || !filepath.IsLocal(inside) {
		return "", "", false
	}
	inside = filepath.ToSlash(inside)
	tracked, err := localGitRepo{dir: dir}.git("ls-files", "--", ".")
	if err != nil || tracked == "" {
		return "", "", false
	}
	matcher, err := wsync.LocalMatcher(context.Background(), top)
	if err != nil || matcher.Ignored(inside, true) {
		return "", "", false
	}
	return top, inside, true
}

func sandboxHandoffWorkdir(dir string) bool {
	_, inside := sandboxproto.WorkspacePath("/workspace", path.Clean(dir))
	return inside
}
