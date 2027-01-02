package main

// `gregale sandbox dev` (ADR-20261218140941 amendment 4): work on a local
// directory while it runs in a sandbox. It starts a session (or takes one),
// syncs the directory both ways while either side changes, forwards ports
// and runs one command with its output live. When the command exits, or on
// Ctrl-C, it syncs once more and closes the session it started. A last sync
// that fails or conflicts keeps the session, so nothing in it is lost.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/wsync"
)

const (
	sandboxDevUsage = "usage: gregale sandbox dev [local-directory] [--session ID | [--preset P | --template T] [--ram-mb N] [--network MODE] [--docker] [--lifetime DURATION]] [--to WORKSPACE_DIRECTORY] [--port N]... [--on-conflict fail|local|remote|keep-both] [--git=false] [--commits] [--keep] [--sync-only | -- <program> [args...]]"
	// sandboxDevStopWait is how long an interrupted command has to exit
	// after SIGTERM before it is killed.
	sandboxDevStopWait = 5 * time.Second
	// sandboxDevFollowRetries is how many reads of the command's output may
	// fail in a row before dev gives up on it.
	sandboxDevFollowRetries = 20
)

// sandboxDevRetryDelay separates those reads; tests shorten it.
var sandboxDevRetryDelay = 3 * time.Second

// sandboxDevOptions are the command's inputs.
type sandboxDevOptions struct {
	sync    sandboxSyncOptions
	create  api.CreateSandboxRequest
	ports   []int
	keep    bool
	command []string
	// defaultPreset is set when nobody named what to start from.
	defaultPreset bool
}

func cmdSandboxDev(args []string) int {
	o, err := parseSandboxDev(args)
	if errors.Is(err, errSandboxDevUsage) {
		PrintUsage(os.Stderr, sandboxDevUsage, "sandbox-dev")
		return 1
	}
	if err != nil {
		return printErr("Invalid sandbox dev options", err)
	}
	client, err := authedClientWithDeployTimeout(api.SandboxDataTimeout)
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(sandboxSyncContext(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// The first Ctrl-C ends the work and syncs once more; a second one ends
	// the CLI at once.
	defer context.AfterFunc(ctx, stop)()
	return (&sandboxDev{client: client, o: o}).run(ctx)
}

var errSandboxDevUsage = errors.New("usage")

func parseSandboxDev(args []string) (sandboxDevOptions, error) {
	var o sandboxDevOptions
	var ports multiFlag
	if end := slices.Index(args, "--"); end >= 0 {
		if o.command = args[end+1:]; len(o.command) == 0 {
			return o, errSandboxDevUsage
		}
		args = args[:end]
	}
	fs := newFlagSet("sandbox dev", flag.ContinueOnError)
	session := fs.String("session", "", "use this session instead of starting one; it is left running")
	fs.StringVar(&o.create.Preset, "preset", "", "the new session's preset (default ubuntu)")
	fs.StringVar(&o.create.Template, "template", "", "start the new session from this sandbox template, or from a version as NAME:TAG")
	fs.IntVar(&o.create.RAMMB, "ram-mb", 0, "the new session's memory in MB, within the plan")
	network := fs.String("network", "", "the new session's egress: none, registries (default) or web")
	fs.BoolVar(&o.create.Docker, "docker", false, "start a Docker Engine in the new session")
	lifetime := fs.Duration("lifetime", 0, "end the new session after this long (default: the plan's longest)")
	to := fs.String("to", "/workspace", "directory inside the sandbox workspace to sync with")
	fs.Var(&ports, "port", "forward this local port to the same port in the sandbox (repeatable)")
	onConflict := fs.String("on-conflict", wsync.OnConflictFail, "fail (default), local, remote or keep-both")
	gitFast := fs.Bool("git", true, "let the sandbox fetch a repository's history from origin instead of sending the whole tree")
	commits := fs.Bool("commits", false, "bring commits made in the sandbox to a branch here, and send the last commit when the sandbox cannot fetch origin")
	fs.BoolVar(&o.keep, "keep", false, "leave the session this command starts running")
	syncOnly := fs.Bool("sync-only", false, "run no program, not even the one gregale.yaml names")
	flags, positional := splitArgsForFlags(args, "docker", "git", "commits", "keep", "sync-only")
	if err := fs.Parse(flags); err != nil {
		return o, errSandboxDevUsage
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) > 1 || (o.create.Preset != "" && o.create.Template != "") || *lifetime < 0 || (*syncOnly && len(o.command) > 0) {
		return o, errSandboxDevUsage
	}
	if jsonOutput {
		return o, errors.New("sandbox dev has no --json output; use gregale sandbox session create, sync and exec in scripts")
	}
	if *commits && !*gitFast {
		return o, errors.New("--commits needs Git: leave out --git=false")
	}
	if err := checkSandboxDevSession(fs, *session); err != nil {
		return o, err
	}
	for _, p := range ports {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return o, fmt.Errorf("--port is a port number from 1 to 65535; got %q", p)
		}
		o.ports = append(o.ports, n)
	}
	if err := wsync.ValidPolicy(wsync.DirectionBoth, *onConflict); err != nil {
		return o, err
	}
	local, err := filepath.Abs(append(positional, ".")[0])
	if err != nil {
		return o, err
	}
	if info, err := os.Stat(local); err != nil {
		return o, err
	} else if !info.IsDir() {
		return o, fmt.Errorf("%s is not a directory", local)
	}
	if err := o.manifestDefaults(local, fs, network, to); err != nil {
		return o, err
	}
	if *syncOnly {
		o.command = nil
	}
	rel, inside := sandboxproto.WorkspacePath("/workspace", *to)
	if !inside {
		return o, errors.New("--to must be a directory inside /workspace")
	}
	if o.create.Preset == "" && o.create.Template == "" {
		o.create.Preset, o.defaultPreset = api.SandboxPresetUbuntu, true
	}
	if *network != "" {
		o.create.Network = &api.SandboxNetwork{Mode: *network}
	}
	if *commits {
		if err := checkSandboxSyncCommits(local); err != nil {
			return o, err
		}
	}
	o.create.LifetimeS = int((*lifetime + time.Second - 1) / time.Second)
	o.sync = sandboxSyncOptions{ID: *session, Local: local, Rel: rel, Direction: wsync.DirectionBoth, OnConflict: *onConflict, Git: *gitFast, GitSnapshot: *commits, Commits: *commits, Resume: true, Brief: true, Merge: true}
	return o, nil
}

// manifestDefaults fills what no flag set from the directory's gregale.yaml
// dev.sandbox block (ADR-20261218140941 amendment 7). The keys that shape a
// session do not apply to one named with --session.
func (o *sandboxDevOptions) manifestDefaults(local string, fs *flag.FlagSet, network, to *string) error {
	manifest, found, err := gregalemanifest.Load(local)
	if err != nil {
		return err
	}
	if !found || manifest == nil || manifest.Dev == nil || manifest.Dev.Sandbox == nil {
		return nil
	}
	c, set := manifest.Dev.Sandbox, map[string]bool{}
	if err := c.Validate(); err != nil {
		return fmt.Errorf("gregale.yaml: %w", err)
	}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if len(o.command) == 0 && strings.TrimSpace(c.Command) != "" {
		o.command = []string{"sh", "-c", c.Command}
	}
	if !set["port"] {
		o.ports = slices.Clone(c.Ports)
	}
	if !set["to"] && c.To != "" {
		*to = c.To
	}
	if set["session"] {
		return nil
	}
	if !set["preset"] && !set["template"] {
		o.create.Preset, o.create.Template = c.Preset, c.Template
	}
	if !set["ram-mb"] {
		o.create.RAMMB = c.RAMMB
	}
	if !set["network"] {
		*network = c.Network
	}
	if !set["docker"] {
		o.create.Docker = c.Docker
	}
	return nil
}

// checkSandboxDevSession refuses flags that shape a new session when an
// existing one is named.
func checkSandboxDevSession(fs *flag.FlagSet, id string) error {
	if id == "" {
		return nil
	}
	if _, err := uuid.Parse(id); err != nil {
		return errors.New("--session must be a sandbox session ID")
	}
	var clash []string
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "preset", "template", "ram-mb", "network", "docker", "lifetime", "keep":
			clash = append(clash, "--"+f.Name)
		}
	})
	if len(clash) > 0 {
		return fmt.Errorf("%s shape a new session and do not go with --session, which is always left running", strings.Join(clash, ", "))
	}
	return nil
}

// sandboxDev is one run of the command.
type sandboxDev struct {
	client *Client
	o      sandboxDevOptions
	// started is set when this run started the session.
	started bool
}

func (d *sandboxDev) run(ctx context.Context) int {
	if d.o.sync.ID == "" {
		_, _ = fmt.Fprintln(osStderr, "Starting a sandbox...")
		if err := d.create(ctx); err != nil {
			return printErr("Could not start a sandbox", err)
		}
	}
	if code := runSandboxSync(ctx, d.client, d.o.sync); code != 0 || ctx.Err() != nil {
		// Nothing ran in the sandbox yet: a new one holds nothing to keep.
		d.closeStarted(ctx)
		return code
	}
	workCtx, endWork := context.WithCancel(ctx)
	defer endWork()
	if err := d.forward(workCtx); err != nil {
		d.closeStarted(ctx)
		return printErr("Could not forward the port", err)
	}
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		watchSandboxSync(workCtx, d.client, d.o.sync)
	}()
	code := d.work(ctx, watched)
	endWork()
	<-watched
	if saved := d.finish(ctx); !saved && code == 0 {
		return 1
	}
	return code
}

// create starts the session.
func (d *sandboxDev) create(ctx context.Context) error {
	// Not under ctx: a Ctrl-C now would leave a session whose ID nobody
	// was told.
	s, err := d.client.CreateSandbox(context.WithoutCancel(ctx), d.o.create)
	if d.o.defaultPreset && apiErrorCode(err) == api.CodeSandboxUnsupported {
		// A platform may not offer the Ubuntu image: nobody asked for it
		// by name, so sandbox create's default does. apid has none of
		// its own and refuses an empty preset.
		_, _ = fmt.Fprintln(osStderr, "The Ubuntu sandbox is not available here; starting the standard one.")
		d.o.create.Preset = api.AgentPresetCodex
		s, err = d.client.CreateSandbox(context.WithoutCancel(ctx), d.o.create)
	}
	if err != nil {
		return err
	}
	d.o.sync.ID, d.started = s.ID, true
	_, _ = fmt.Fprintf(osStderr, "Sandbox %s.\n", s.ID)
	return nil
}

// work runs the command, or without one waits, until Ctrl-C or until the
// watch ends by itself, which means the session is gone.
func (d *sandboxDev) work(ctx context.Context, watched <-chan struct{}) int {
	if len(d.o.command) == 0 {
		_, _ = fmt.Fprintf(osStderr, "Syncing while you work. Run commands with: gregale sandbox session exec %s --workdir %q -- <program>. Press Ctrl-C to stop.\n", d.o.sync.ID, d.remote())
		select {
		case <-ctx.Done():
			return 0
		case <-watched:
			return 1
		}
	}
	cmdCtx, stopCommand := context.WithCancel(ctx)
	defer stopCommand()
	exited := make(chan int, 1)
	go func() { exited <- d.runCommand(cmdCtx) }()
	select {
	case code := <-exited:
		return code
	case <-watched:
		stopCommand()
	case <-ctx.Done():
	}
	// The command stops before the last sync, which then carries what it
	// wrote on its way out.
	<-exited
	if ctx.Err() != nil {
		return 0
	}
	return 1
}

func (d *sandboxDev) remote() string { return path.Join("/workspace", d.o.sync.Rel) }

// forward listens on the asked ports until ctx ends.
func (d *sandboxDev) forward(ctx context.Context) error {
	for _, port := range d.o.ports {
		ln, err := listenForward("127.0.0.1", 0, port)
		if err != nil {
			return err
		}
		f := &sandboxForward{client: d.client, id: d.o.sync.ID, port: port}
		_, _ = fmt.Fprintf(osStderr, "Forwarding http://%s to port %d in the sandbox.\n", ln.Addr(), port)
		go func() {
			if err := f.serve(ctx, ln); err != nil && ctx.Err() == nil {
				_, _ = fmt.Fprintf(osStderr, "Port %d is no longer forwarded: %v\n", port, err)
			}
		}()
	}
	return nil
}

// runCommand runs the command and copies its output until it exits; when
// ctx ends it stops the command first.
func (d *sandboxDev) runCommand(ctx context.Context) int {
	session, err := openSandboxCommandSession(ctx, d.client, d.o.sync.ID)
	if err != nil {
		return printErr("Could not reach the sandbox session", err)
	}
	started, err := startBackgroundSandboxCommand(ctx, session, sandboxExecRequest{Command: d.o.command, Workdir: d.remote(), Background: true})
	if err != nil {
		if ctx.Err() != nil {
			return 0
		}
		return printErr("Could not start the command", err)
	}
	opts := sandboxLogOptions{follow: true}
	code, err := followSandboxDevCommand(ctx, session, started.Handle, &opts)
	if ctx.Err() != nil {
		stopSandboxDevCommand(ctx, session, started.Handle, &opts)
		return 0
	}
	if err != nil {
		return printErr("Could not read the command's output", err)
	}
	if opts.timedOut {
		_, _ = fmt.Fprintln(osStderr, "The command reached the longest time a command may run on your plan and was stopped.")
		return 124
	}
	return code
}

// followSandboxDevCommand is readSandboxLogs that outlasts a dropped
// connection: opts keeps the offsets, so no output is repeated.
func followSandboxDevCommand(ctx context.Context, session *sandboxSessionConnection, handle string, opts *sandboxLogOptions) (int, error) {
	failed := 0
	for {
		stdout, stderr := opts.stdoutOffset, opts.stderrOffset
		code, err := readSandboxLogs(ctx, session, handle, opts)
		if err == nil || ctx.Err() != nil {
			return code, err
		}
		if stdout != opts.stdoutOffset || stderr != opts.stderrOffset {
			failed = 0
		}
		var apiErr *api.APIError
		if errors.As(err, &apiErr) && apiErr.Problem.Status < http.StatusInternalServerError && apiErr.Problem.Status != http.StatusTooManyRequests {
			return 1, err
		}
		if failed++; failed > sandboxDevFollowRetries {
			return 1, err
		}
		select {
		case <-ctx.Done():
		case <-time.After(sandboxDevRetryDelay):
		}
	}
}

// stopSandboxDevCommand asks the command to stop, copies what it still
// prints, and kills it when it does not stop in time.
func stopSandboxDevCommand(ctx context.Context, session *sandboxSessionConnection, handle string, opts *sandboxLogOptions) {
	ctx = context.WithoutCancel(ctx)
	kill := func(signal string) error {
		ctx, cancel := context.WithTimeout(ctx, sandboxDevStopWait)
		defer cancel()
		var out json.RawMessage
		return session.call(ctx, http.MethodDelete, "/exec/"+handle, url.Values{"signal": {signal}}, nil, &out)
	}
	if kill("TERM") != nil {
		return // gone, or unreachable: the last sync says which
	}
	waitCtx, cancel := context.WithTimeout(ctx, sandboxDevStopWait)
	defer cancel()
	if _, err := readSandboxLogs(waitCtx, session, handle, opts); err != nil {
		_ = kill("KILL")
	}
}

// finish syncs once more, for what changed since the watch's last sync,
// and closes the session this run started. It answers false, and leaves the
// session running, when the sandbox's changes could not all be brought
// here. Deletes a sync holds lose nothing: the files are on this computer,
// or were deleted here.
func (d *sandboxDev) finish(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), api.SandboxDataTimeout)
	defer cancel()
	id := d.o.sync.ID
	s, err := d.client.GetSandbox(ctx, id)
	if apiErrorCode(err) == api.CodeSandboxNotFound || (err == nil && (s.State == "closed" || s.State == "expired" || s.State == "failed" || s.CloseRequestedAt != nil)) {
		_, _ = fmt.Fprintf(osStderr, "Sandbox %s has ended. What it changed after the last sync is not on this computer.\n", id)
		return false
	}
	var report sandboxSyncReport
	o := d.o.sync
	o.HoldDeletes, o.Report = true, &report
	if err != nil || runSandboxSync(ctx, d.client, o) != 0 || !report.Applied {
		_, _ = fmt.Fprintf(osStderr, "The last sync did not finish, so sandbox %s is still running.\n  Sync it:   gregale sandbox session sync %s %q --to %q\n  Close it:  gregale sandbox session delete %s\n",
			id, id, d.o.sync.Local, d.remote(), id)
		return false
	}
	switch {
	case !d.started:
	case report.Commits != nil && report.Commits.staysThere() && !d.o.keep:
		saySandboxHandoffCommits(osStderr, report.Local, *report.Commits, true)
		_, _ = fmt.Fprintf(osStderr, "Closing sandbox %s would delete those commits, so it is still running.\n  Close it:  gregale sandbox session delete %s\n", id, id)
		return false
	case d.o.keep:
		_, _ = fmt.Fprintf(osStderr, "Sandbox %s is still running. Go on with: gregale sandbox dev %q --to %q --session %s\n", id, d.o.sync.Local, d.remote(), id)
	default:
		d.closeStarted(ctx)
	}
	return true
}

// closeStarted closes the session when this run started it.
func (d *sandboxDev) closeStarted(ctx context.Context) {
	if !d.started {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if _, err := d.client.CloseSandbox(ctx, d.o.sync.ID); err != nil {
		_, _ = fmt.Fprintf(osStderr, "Could not close sandbox %s (%v). Close it with: gregale sandbox session delete %s\n", d.o.sync.ID, err, d.o.sync.ID)
		return
	}
	_, _ = fmt.Fprintf(osStderr, "Closed sandbox %s.\n", d.o.sync.ID)
}
