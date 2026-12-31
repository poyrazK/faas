package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"golang.org/x/term"
)

const (
	sandboxSessionOpenUsage   = "usage: gregale sandbox session open [--preset claude-code] [--session ID] [--repo OWNER/NAME [--ref REF] [--github [--install-id ID]]] [--lifetime DURATION] [--no-browser]"
	sandboxSessionAttachUsage = "usage: gregale sandbox session attach <id> <terminal>"
	sandboxTerminalPoll       = 250 * time.Millisecond
	sandboxTerminalDetach     = 0x1d // Ctrl+]
)

// Login runs in the guest and uses Claude Code's own browser and terminal
// flow. The user opens the sign-in link shown by Claude when prompted.
const (
	sandboxClaudeReach = `
set -e
if ! node -e 'fetch("https://api.anthropic.com/v1/models", {signal: AbortSignal.timeout(8000)}).then(r => { if (!r.ok && r.status !== 401) process.exitCode = 1 }).catch(() => { process.exitCode = 1 })'; then
  echo "Could not reach the Anthropic API from this sandbox. Check web egress and Anthropic availability." >&2
  exit 1
fi
`
	sandboxClaudeRepo = `if [ -n "$1" ]; then
  repo_url="https://github.com/$1.git"
  origin=""
  if [ -e .git ]; then
    origin=$(git config --local --get remote.origin.url || :)
    if [ -n "$origin" ] && [ "$origin" != "$repo_url" ]; then
      echo "The workspace already has a different Git origin. Open without --repo to use the existing checkout." >&2
      exit 1
    fi
  fi
  if [ -n "$2" ]; then
    if [ -z "$origin" ]; then
      git init -q .
      git remote add origin "$repo_url"
    fi
    read -r saved_ref saved_commit <<< "$(git config --local --get gregale.checkout || :)"
    if [ "$saved_ref" = "$2" ] && [ -n "$saved_commit" ]; then
      if [ "$(git rev-parse --verify -q HEAD || :)" != "$saved_commit" ]; then
        echo "The workspace HEAD differs from the commit recorded for --ref $2. Open without --repo to use the current checkout." >&2
        exit 1
      fi
    else
      git fetch --depth=1 -- origin "$2"
      commit=$(git rev-parse --verify 'FETCH_HEAD^{commit}')
      git checkout -q --detach "$commit"
      git config --local gregale.checkout "$2 $commit"
    fi
  elif [ -z "$origin" ]; then
    git clone --depth=1 "$repo_url" .
  elif ! git rev-parse --verify -q HEAD >/dev/null; then
    git fetch --depth=1 -- origin HEAD
    git checkout -q --detach FETCH_HEAD
  fi
fi
`
	sandboxClaudeLogin = `if ! claude auth status >/dev/null 2>&1; then
  claude auth login
fi
`
	sandboxClaudeShell = sandboxClaudeReach + sandboxClaudeRepo + sandboxClaudeLogin + "exec claude\n"
)

var (
	sandboxGitHubRepo = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9_][A-Za-z0-9_.-]*$")
	sandboxHandle     = regexp.MustCompile("^c[0-9a-f]{16}$")
)

// Public checkouts accept Git refs and object IDs. Require a full ref when
// a short name starts with a character Git fetch interprets as refspec syntax.
func validSandboxGitRef(ref string) bool {
	if ref == "@" || strings.HasPrefix(ref, "-") || strings.HasPrefix(ref, "+") ||
		strings.HasSuffix(ref, ".") || strings.Contains(ref, "..") || strings.Contains(ref, "@{") ||
		strings.IndexFunc(ref, func(r rune) bool {
			return r <= ' ' || r == 0x7f || strings.ContainsRune("~^:?*[\\", r)
		}) >= 0 {
		return false
	}
	for component := range strings.SplitSeq(ref, "/") {
		if component == "" || strings.HasPrefix(component, ".") || strings.HasSuffix(component, ".lock") {
			return false
		}
	}
	return true
}

func cmdSandboxSessionOpen(args []string) int {
	flags, positional := splitArgsForFlags(args, "no-browser", "github")
	fs := newFlagSet("sandbox session open", flag.ContinueOnError)
	presetName := fs.String("preset", api.AgentPresetClaudeCode, "the interactive harness preset")
	repo := fs.String("repo", "", "GitHub repository as OWNER/NAME (use --github for a connected repository)")
	ref := fs.String("ref", "", "branch, tag or commit to check out")
	lifetime := fs.Duration("lifetime", 25*time.Minute, "maximum sandbox lifetime")
	fs.Bool("no-browser", false, "accepted for compatibility. Open sign-in links manually")
	github := fs.Bool("github", false, "use the connected GitHub App to check out the repository")
	installation := fs.Int64("install-id", 0, "GitHub App installation ID for --github")
	sessionID := fs.String("session", "", "open a terminal in an existing Claude Code sandbox")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 0 || *presetName != api.AgentPresetClaudeCode ||
		(*repo != "" && !*github && !sandboxGitHubRepo.MatchString(*repo)) ||
		(*ref != "" && (*repo == "" || !*github && !validSandboxGitRef(*ref))) ||
		(*installation != 0 && !*github) ||
		*lifetime < time.Second || *lifetime > time.Hour {
		PrintUsage(os.Stderr, sandboxSessionOpenUsage, "sandbox-sessions")
		return 1
	}
	checkout := api.SandboxCheckoutRequest{Repository: *repo, Ref: *ref, InstallationID: *installation}
	if *github {
		if err := checkout.Validate(); err != nil {
			return printErr("Invalid repository checkout", err)
		}
	}
	if *sessionID != "" {
		if _, err := uuid.Parse(*sessionID); err != nil {
			return printErr("Invalid sandbox session ID", err)
		}
	}
	input, err := sandboxLocalTerminal()
	if err != nil {
		return printErr("Cannot open a sandbox terminal", err)
	}
	uploadTimeout := time.Duration(0)
	if *github {
		uploadTimeout = api.SandboxDataTimeout
	}
	client, err := authedClientWithDeployTimeout(uploadTimeout)
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	preset, _ := agentpresets.Lookup(*presetName)
	size := sandboxTerminalSize(input)
	seconds := int((*lifetime + time.Second - 1) / time.Second)
	request := api.CreateSandboxRequest{
		Preset: preset.Name, Kind: api.SandboxKindEphemeral, RAMMB: preset.DefaultRAMMB,
		Network: &api.SandboxNetwork{Mode: api.SandboxNetworkWeb}, LifetimeS: seconds,
	}
	session, err := sandboxForOpen(ctx, client, *sessionID, request)
	if err != nil {
		return printErr("Could not open the sandbox session", err)
	}
	printSandboxTerminalSession(session)
	workdir, publicRepo := "/workspace", *repo
	if *github {
		id := session.ID
		session, err = sandboxReadyForCommands(ctx, client, session)
		var receipt api.SandboxCheckout
		if err == nil {
			_, _ = fmt.Fprintln(osStderr, "Checking out repository through the GitHub connection…")
			receipt, err = client.CheckoutSandbox(ctx, session.ID, checkout)
		}
		if err != nil {
			_, _ = fmt.Fprintf(osStderr, "Retry in sandbox %s using gregale sandbox session open --session or gregale sandbox session checkout.\n", id)
			return printErr("Could not check out the repository", err)
		}
		printSandboxCheckout(receipt)
		workdir, publicRepo = receipt.Workdir, ""
	}
	terminal, err := startSandboxTerminal(ctx, client, session, preset, size, seconds, publicRepo, *ref, workdir)
	if err != nil {
		return printErr("Could not start Claude Code", err)
	}
	return attachSandboxTerminal(ctx, terminal, input, false)
}

func sandboxForOpen(ctx context.Context, client *api.Client, sessionID string, request api.CreateSandboxRequest) (api.Sandbox, error) {
	if sessionID == "" {
		_, _ = fmt.Fprintln(osStderr, "Starting a web-enabled sandbox…")
		return client.CreateSandbox(ctx, request)
	}
	session, err := client.GetSandbox(ctx, sessionID)
	if err == nil && session.Preset != request.Preset {
		return session, errors.New("the existing session needs the claude-code preset")
	}
	return session, err
}

type sandboxTerminalInput struct {
	Data []byte `json:"data,omitempty"`
	Rows uint16 `json:"rows,omitempty"`
	Cols uint16 `json:"cols,omitempty"`
}

func sandboxTerminalSize(input *os.File) sandboxTerminalInput {
	cols, rows, err := term.GetSize(int(input.Fd()))
	if err != nil || rows <= 0 || cols <= 0 {
		cols, rows = 80, 24
	}
	return sandboxTerminalInput{Rows: uint16(min(rows, 65535)), Cols: uint16(min(cols, 65535))}
}

func sandboxLocalTerminal() (*os.File, error) {
	input, inOK := osStdin.(*os.File)
	output, outOK := osStdout.(*os.File)
	if nonInteractive || jsonOutput || !inOK || !outOK ||
		!term.IsTerminal(int(input.Fd())) || !term.IsTerminal(int(output.Fd())) {
		return nil, errors.New("run this command directly in a terminal")
	}
	return input, nil
}

func printSandboxTerminalSession(session api.Sandbox) {
	_, _ = fmt.Fprintf(osStderr, "Sandbox %s · expires %s\n", session.ID, session.ExpiresAt.Local().Format(time.RFC822))
	_, _ = fmt.Fprintf(osStderr, "End it with: gregale sandbox session delete %s\n", session.ID)
}

func startSandboxTerminal(ctx context.Context, client *api.Client, session api.Sandbox, preset agentpresets.Preset, size sandboxTerminalInput, seconds int, repo, ref, workdir string) (*sandboxTerminal, error) {
	session, err := sandboxReadyForCommands(ctx, client, session)
	if err != nil {
		return nil, err
	}
	remaining := int(time.Until(session.ExpiresAt).Round(time.Second) / time.Second)
	if !session.ExpiresAt.IsZero() {
		seconds = min(seconds, max(1, remaining))
	}
	return startSandboxTTY(ctx, client, session, sandboxTTYRequest{
		Argv: []string{"/bin/bash", "-c", sandboxClaudeShell, "claude", repo, ref}, Workdir: workdir,
		Env: sandboxClaudeEnv(preset), Timeout: seconds * 1000, sandboxTerminalInput: size,
	})
}

func sandboxClaudeEnv(preset agentpresets.Preset) map[string]string {
	env := maps.Clone(preset.Env)
	if env == nil {
		env = map[string]string{}
	}
	env["TERM"] = "xterm-256color"
	env["GIT_TERMINAL_PROMPT"] = "0"
	return env
}

type sandboxTTYRequest struct {
	Argv       []string          `json:"cmd"`
	Workdir    string            `json:"workdir"`
	Env        map[string]string `json:"env"`
	Timeout    int               `json:"timeout_ms"`
	Background bool              `json:"background"`
	TTY        bool              `json:"tty"`
	// KeepAwake, with Timeout 0, runs until the limits the gateway works out.
	KeepAwake *api.SandboxKeepAwake `json:"keep_awake,omitempty"`
	sandboxTerminalInput
}

func startSandboxTTY(ctx context.Context, client *api.Client, session api.Sandbox, command sandboxTTYRequest) (*sandboxTerminal, error) {
	terminal := &sandboxTerminal{sandboxSessionConnection: &sandboxSessionConnection{client: client, session: session}}
	command.Background, command.TTY = true, true
	var started sandboxproto.Command
	err := terminal.call(ctx, http.MethodPost, "/exec", nil, command, &started)
	var limit *api.APIError
	if errors.As(err, &limit) && limit.Problem.Status == http.StatusForbidden && limit.Problem.Code == api.CodeAgentLimit &&
		limit.Problem.Observed != nil && *limit.Problem.Observed == int64(command.Timeout) &&
		limit.Problem.Limit != nil && *limit.Problem.Limit > 0 && *limit.Problem.Limit < int64(command.Timeout) {
		// The gateway refused the timeout before starting a command.
		command.Timeout = int(*limit.Problem.Limit)
		err = terminal.call(ctx, http.MethodPost, "/exec", nil, command, &started)
	}
	if err != nil {
		return nil, err
	}
	if !sandboxHandle.MatchString(started.Handle) {
		return nil, errors.New("the sandbox did not return a terminal handle")
	}
	terminal.handle, terminal.limit, terminal.awake = started.Handle, time.Duration(command.Timeout)*time.Millisecond, command.KeepAwake != nil
	return terminal, nil
}

func cmdSandboxSessionAttach(args []string) int {
	if len(args) != 2 || strings.HasPrefix(args[0], "-") || !sandboxHandle.MatchString(args[1]) {
		PrintUsage(os.Stderr, sandboxSessionAttachUsage, "sandbox-sessions")
		return 1
	}
	input, err := sandboxLocalTerminal()
	if err != nil {
		return printErr("Cannot attach a sandbox terminal", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	session, err := client.GetSandbox(ctx, args[0])
	if err != nil {
		return printErr("Could not find the sandbox session", err)
	}
	printSandboxTerminalSession(session)
	terminal := &sandboxTerminal{sandboxSessionConnection: &sandboxSessionConnection{client: client, session: session}, handle: args[1]}
	return attachSandboxTerminal(ctx, terminal, input, true)
}

type sandboxTerminal struct {
	*sandboxSessionConnection
	handle string
	// reconnect, when set, is the command that comes back to this terminal
	// in place of `session attach`; its sandbox stops while nobody is
	// connected.
	reconnect string
	// limit is how long the command may run, once this client started it.
	limit time.Duration
	// awake is set when the command keeps the sandbox running with nobody
	// connected.
	awake bool
	// detached, when set, is what to say when the user leaves a terminal
	// whose command does not pause with Claude.
	detached string
	// timedOut is set when the command ended at that limit.
	timedOut bool
}

func (t *sandboxTerminal) send(ctx context.Context, input sandboxTerminalInput) error {
	return t.call(ctx, http.MethodPost, "/exec/"+t.handle+"/input", nil, input, nil)
}

func (t *sandboxTerminal) read(ctx context.Context, stdout, stderr int64, wait bool) (sandboxproto.ExecOutput, error) {
	out, err := t.readOutput(ctx, t.handle, stdout, stderr, wait)
	if err == nil && !out.TTY {
		err = errors.New("the handle does not refer to a terminal")
	}
	return out, err
}

func attachSandboxTerminal(parent context.Context, terminal *sandboxTerminal, input *os.File, reconnect bool) int {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	first, err := terminal.read(ctx, 0, 0, false)
	if err != nil {
		return printErr("Could not read the sandbox terminal", err)
	}
	if reconnect && first.Running {
		if err := terminal.send(ctx, sandboxTerminalSize(input)); err != nil {
			return printErr("Could not resize the sandbox terminal", err)
		}
	}
	_, _ = fmt.Fprintf(osStderr, "Ctrl+] detaches. Reconnect with: %s\n", cmp.Or(terminal.reconnect, "gregale sandbox session attach "+terminal.sessionID()+" "+terminal.handle))
	state, err := term.MakeRaw(int(input.Fd()))
	if err != nil {
		return printErr("Could not put the terminal in raw mode", err)
	}
	stopResize := watchTerminalResize(ctx, func() {
		_ = terminal.send(ctx, sandboxTerminalSize(input))
	})
	readDone := make(chan error, 1)
	if first.Running {
		go func() {
			readDone <- relaySandboxInput(ctx, terminal, input)
			cancel()
		}()
	}
	code, err := followSandboxTerminal(ctx, terminal, first, osStdout)
	stopResize()
	_ = term.Restore(int(input.Fd()), state)
	if errors.Is(err, context.Canceled) {
		select {
		case err = <-readDone:
		default:
			return 130
		}
		if err == nil {
			_, _ = fmt.Fprintln(osStderr, "\n"+terminal.detachedNote())
			return 0
		}
	}
	if err != nil {
		return printErr("Sandbox terminal disconnected", err)
	}
	_, _ = fmt.Fprintln(osStderr, "\n"+terminal.exitedNote())
	return code
}

func (t *sandboxTerminal) detachedNote() string {
	if t.detached != "" {
		return t.detached
	}
	if t.awake {
		return "Detached. Claude Code goes on working in the sandbox. It pauses when Claude is done or waits for you, and at its spend limit."
	}
	if t.reconnect != "" {
		return "Detached. The sandbox stops until you attach again."
	}
	return "Detached. The sandbox is still running until it expires or you end it."
}

func (t *sandboxTerminal) exitedNote() string {
	if t.timedOut && t.awake {
		return "The terminal was stopped at its spend limit, or at your plan's limit for a running sandbox. The sandbox keeps the work."
	}
	if t.timedOut {
		return "The terminal was stopped at your plan's time limit for one command. The sandbox is still available until it expires or you end it."
	}
	return "The terminal exited. The sandbox is still available until it expires or you end it."
}

func relaySandboxInput(ctx context.Context, terminal *sandboxTerminal, input io.Reader) error {
	buffer := make([]byte, appExecStdinChunkBytes)
	for {
		n, err := input.Read(buffer)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		data := buffer[:n]
		before, _, detach := bytes.Cut(data, []byte{sandboxTerminalDetach})
		if len(before) > 0 {
			if sendErr := terminal.send(ctx, sandboxTerminalInput{Data: before}); sendErr != nil {
				return sendErr
			}
		}
		if detach || errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func followSandboxTerminal(ctx context.Context, terminal *sandboxTerminal, out sandboxproto.ExecOutput, output io.Writer) (int, error) {
	wait := true
	for {
		if _, err := output.Write(out.Stdout); err != nil {
			return 1, err
		}
		if _, err := output.Write(out.Stderr); err != nil {
			return 1, err
		}
		if !out.Running && len(out.Stdout) == 0 && len(out.Stderr) == 0 {
			exitCode, _ := out.Exited()
			terminal.timedOut = out.TimedOut
			return sandboxCommandExitCode(exitCode, out.Signal, out.TimedOut), nil
		}
		if !wait && out.Running && len(out.Stdout) == 0 && len(out.Stderr) == 0 {
			select {
			case <-ctx.Done():
				return 1, ctx.Err()
			case <-time.After(sandboxTerminalPoll):
			}
		}
		next, err := terminal.read(ctx, out.StdoutOffset, out.StderrOffset, wait)
		if err != nil && wait && sandboxWaitsBusy(err) {
			// Other clients hold every command wait: poll from here on.
			wait = false
			next, err = terminal.read(ctx, out.StdoutOffset, out.StderrOffset, false)
		}
		if err != nil {
			if ctx.Err() != nil {
				return 1, ctx.Err()
			}
			return 1, err
		}
		wait = wait && next.WaitedFor == sandboxproto.ExecWaitOutput
		out = next
	}
}
