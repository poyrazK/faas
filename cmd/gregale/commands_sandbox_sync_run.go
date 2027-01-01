package main

// `gregale sandbox session sync <id> [dir] -- <program>` (ADR-20261218140941
// amendment 14): send the local edits, run one program in the synced
// directory, and bring back the files it changed. A first sync that stops on
// a conflict runs nothing. The exit code is the program's.

import (
	"context"
	"errors"
	"fmt"
	"path"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/wsync"
)

// sandboxSyncRunOutputMax is how much of the end of each output stream the
// --json answer holds.
const sandboxSyncRunOutputMax = 48 << 10

func checkSandboxSyncRun(command []string, timeout time.Duration, direction string, planOnly bool) error {
	switch {
	case len(command) == 0 && timeout != 0:
		return errors.New("--timeout is for the program after --")
	case len(command) == 0:
		return nil
	case planOnly:
		return errors.New("a program cannot be combined with --watch, --dry-run, --diff, --only or --show-conflicts; use gregale sandbox dev to keep syncing while it runs")
	case direction != wsync.DirectionBoth:
		return errors.New("a program needs --direction both: its input is sent first and its files are brought back")
	case timeout < 0 || timeout > time.Duration(sandboxproto.MaxTimeoutMillis)*time.Millisecond:
		return errors.New("--timeout must be between 0 and 1h")
	}
	return nil
}

// sandboxCommandCapture keeps the end of a command's output.
type sandboxCommandCapture struct {
	last           sandboxproto.ExecOutput
	stdout, stderr []byte
	truncated      bool
}

func (c *sandboxCommandCapture) add(out sandboxproto.ExecOutput) {
	tail := func(kept, more []byte) []byte {
		kept = append(kept, more...)
		if over := len(kept) - sandboxSyncRunOutputMax; over > 0 {
			kept, c.truncated = append([]byte(nil), kept[over:]...), true
		}
		return kept
	}
	c.stdout, c.stderr = tail(c.stdout, out.Stdout), tail(c.stderr, out.Stderr)
	c.truncated = c.truncated || out.SkippedOutput
	c.last = out
}

// sandboxSyncRunCommand is the program's outcome in the --json answer.
type sandboxSyncRunCommand struct {
	Argv    []string `json:"argv"`
	Workdir string   `json:"workdir"`
	Handle  string   `json:"handle,omitempty"`
	// ExitCode is absent when the program did not start or was lost.
	ExitCode *int `json:"exit_code,omitempty"`
	Signal   int  `json:"signal,omitempty"`
	TimedOut bool `json:"timed_out,omitempty"`
	api.SandboxCommandTermination
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
	// OutputTruncated: only the end of the output is here.
	OutputTruncated bool                     `json:"output_truncated,omitempty"`
	Usage           *api.SandboxCommandUsage `json:"usage,omitempty"`
}

// sandboxSyncRunReport is the --json answer. After.Applied is false when the
// program's files could not be brought back: After.Conflicts then says which
// paths both sides changed.
type sandboxSyncRunReport struct {
	SandboxID string                `json:"sandbox_id"`
	Command   sandboxSyncRunCommand `json:"command"`
	// Changed are the local files the second sync wrote or deleted.
	Changed []sandboxSyncPlannedOp `json:"changed"`
	Before  sandboxSyncReport      `json:"before"`
	After   sandboxSyncReport      `json:"after"`
}

func runInSyncedSandbox(ctx context.Context, client *Client, o sandboxSyncOptions, command []string, timeout time.Duration) int {
	out := sandboxSyncRunReport{Command: sandboxSyncRunCommand{Argv: command, Workdir: path.Join("/workspace", o.Rel)}}
	before := o
	before.Brief, before.Quiet, before.Report = true, jsonOutput, &out.Before
	before.Commits = false // they come once, after the program
	if code := runSandboxSync(ctx, client, before); code != 0 {
		return code // nothing ran
	}
	out.SandboxID = out.Before.SandboxID
	code, started := out.Command.run(ctx, client, o.ID, timeout)
	if !started {
		return code
	}

	// What the program wrote is brought back however it ended.
	afterCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*api.SandboxDataTimeout)
	defer cancel()
	after := o
	after.Resolved, after.HoldDeletes = nil, !o.AllowDeletes
	after.Brief, after.Quiet, after.QuietConflicts, after.Report = true, jsonOutput, jsonOutput, &out.After
	synced := runSandboxSync(afterCtx, client, after) == 0 && out.After.Applied
	if !synced && code == 0 {
		code = 1
	}
	if jsonOutput {
		return out.print(code)
	}
	for _, h := range out.After.HeldDeletes {
		_, _ = fmt.Fprintf(osStderr, "[sync] left as they are: %s. Sync with --allow-deletes to delete them.\n", sandboxSyncHeldText(h))
	}
	if !out.After.Applied {
		_, _ = fmt.Fprintln(osStderr, "The program ran, but its files are not all on this computer: sync again once the problem above is solved. Do not run it again for them.")
	}
	return code
}

func (r *sandboxSyncRunReport) print(code int) int {
	r.Changed = []sandboxSyncPlannedOp{}
	for _, op := range r.After.Planned {
		if op.Side == wsync.DirectionPull && r.After.Pulled.Written+r.After.Pulled.Deleted > 0 {
			r.Changed = append(r.Changed, op)
		}
	}
	capSandboxSyncLists(&r.Before)
	capSandboxSyncLists(&r.After)
	if n := len(r.Changed); n > sandboxSyncMaxListed {
		r.Changed = r.Changed[:sandboxSyncMaxListed]
		if r.After.Totals == nil {
			r.After.Totals = map[string]int{}
		}
		r.After.Totals["changed"] = n
	}
	if failed := jsonOut(writeJSON(r)); failed != 0 {
		return failed
	}
	return code
}

// run runs the program in the synced directory until it ends, and answers
// its exit code, and whether it started. Its output is printed as it comes,
// or kept for the --json answer. An interrupt stops it.
func (c *sandboxSyncRunCommand) run(ctx context.Context, client *Client, id string, timeout time.Duration) (int, bool) {
	var capture *sandboxCommandCapture
	if jsonOutput {
		capture = &sandboxCommandCapture{}
	}
	code, started, err := c.execute(ctx, client, id, timeout, capture)
	if err != nil {
		return printErr("Could not run the program", err), started
	}
	if code == 124 && c.TimedOut {
		_, _ = fmt.Fprintln(osStderr, "The program was stopped at its time limit.")
	}
	return code, started
}

// execute is run without a word of its own: its output is printed as it
// comes, or kept in capture.
func (c *sandboxSyncRunCommand) execute(ctx context.Context, client *Client, id string, timeout time.Duration, capture *sandboxCommandCapture) (code int, started bool, err error) {
	session, err := openSandboxSessionNoResume(ctx, client, id)
	if err != nil {
		return 1, false, fmt.Errorf("reach the sandbox session: %w", err)
	}
	begun, err := startBackgroundSandboxCommand(ctx, session, sandboxExecRequest{Command: c.Argv, Workdir: c.Workdir, Background: true,
		TimeoutMillis: int64((timeout + time.Millisecond - 1) / time.Millisecond)})
	if err != nil {
		return 1, false, fmt.Errorf("start it: %w", err)
	}
	c.Handle = begun.Handle
	opts := sandboxLogOptions{follow: true, capture: capture}
	code, err = followSandboxDevCommand(ctx, session, begun.Handle, &opts)
	switch {
	case ctx.Err() != nil:
		stopSandboxDevCommand(ctx, session, begun.Handle, &opts)
		code, err = 130, nil
	case err != nil:
		code, err = 1, fmt.Errorf("read its output: %w", err)
	case opts.timedOut:
		c.TimedOut, code = true, 124
	}
	if out := opts.capture; out != nil {
		c.Stdout, c.Stderr, c.OutputTruncated = string(out.stdout), string(out.stderr), out.truncated
		c.ExitCode, c.Signal, c.TimedOut, c.Usage = out.last.ExitCode, out.last.Signal, out.last.TimedOut, out.last.Usage
		c.SandboxCommandTermination = out.last.SandboxCommandTermination
		c.TimedOut = c.TimedOut || opts.timedOut
	}
	return code, true, err
}
