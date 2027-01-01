package main

// `gregale sandbox session compare` (ADR-20261218140941 amendment 19): what
// each fork of a session changed, side by side, and how a program such as
// the tests ends in each. pkg/sandboxtransfer compares.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/sandboxtransfer"
)

const (
	sandboxCompareUsage = "usage: gregale sandbox session compare <source-id> [<fork-id>...] [--dir WORKSPACE_DIRECTORY] [--timeout D] [-- PROGRAM [ARGS]...]"
	// sandboxCompareOutputLines is how much of a failed program's output the
	// text answer shows; --json holds more.
	sandboxCompareOutputLines = 10
)

// sandboxCompareFork is one fork in the answer.
type sandboxCompareFork struct {
	sandboxtransfer.ForkChanges
	// Command is absent when no program was asked for.
	Command *sandboxSyncRunCommand `json:"command,omitempty"`
	// Error is why the fork could not be compared, or the program not run.
	Error string `json:"error,omitempty"`
}

type sandboxCompareReport struct {
	Source   string                    `json:"source"`
	Forks    []sandboxCompareFork      `json:"forks"`
	Overlaps []sandboxtransfer.Overlap `json:"overlaps"`
	Totals   map[string]int            `json:"totals,omitempty"`
}

func cmdSandboxSessionCompare(args []string) int {
	var command []string
	usage := func() int {
		PrintUsage(os.Stderr, sandboxCompareUsage, "sandbox-sessions")
		return 1
	}
	if end := slices.Index(args, "--"); end >= 0 {
		if command = args[end+1:]; len(command) == 0 {
			return usage()
		}
		args = args[:end]
	}
	fs := newFlagSet("sandbox session compare", flag.ContinueOnError)
	dir := fs.String("dir", "/workspace", "directory to compare, and to run the program in")
	timeout := fs.Duration("timeout", 0, "with a program: stop it after this long (default: the plan's longest)")
	flags, positional := splitArgsForFlags(args)
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) == 0 {
		return usage()
	}
	rel, inside := sandboxproto.WorkspacePath("/workspace", *dir)
	switch {
	case !inside:
		return printErr("Invalid compare options", errors.New("choose a directory inside /workspace"))
	case len(command) == 0 && *timeout != 0:
		return printErr("Invalid compare options", errors.New("--timeout is for the program after --"))
	case *timeout < 0 || *timeout > time.Duration(sandboxproto.MaxTimeoutMillis)*time.Millisecond:
		return printErr("Invalid compare options", errors.New("--timeout must be between 0 and 1h"))
	}
	client, err := authedClientWithDeployTimeout(api.SandboxDataTimeout)
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	source, ids := positional[0], positional[1:]
	if len(ids) == 0 {
		if ids, err = sandboxtransfer.LiveForks(ctx, client, source); err != nil {
			return printErr("Could not list the session's forks", err)
		}
		if len(ids) == 0 {
			return printErr("Nothing to compare", errors.New("session "+source+" has no running fork; name the forks, and resume paused ones first"))
		}
	}
	ends := make([]sandboxtransfer.End, 0, len(ids)+1)
	for _, id := range append([]string{source}, ids...) {
		session, err := openSandboxSessionNoResume(ctx, client, id)
		if err != nil {
			return printErr("Could not reach sandbox session "+id, err)
		}
		ends = append(ends, sandboxtransfer.End{SandboxID: session.session.ID, Token: session.session.Token, Dir: rel})
	}
	compared, err := sandboxtransfer.Compare(ctx, client, ends[0], ends[1:], api.SandboxArchiveEntriesMax)
	if err != nil {
		return printErr("Could not compare the forks", err)
	}
	compared = compared.Capped(sandboxSyncMaxListed)
	out := sandboxCompareReport{Source: compared.Source, Overlaps: compared.Overlaps, Totals: compared.Totals}
	for _, f := range compared.Forks {
		fork := sandboxCompareFork{ForkChanges: f}
		if f.Err != nil {
			fork.Error = f.Err.Error()
		}
		out.Forks = append(out.Forks, fork)
	}
	if len(command) > 0 {
		out.run(ctx, client, command, path.Join("/workspace", rel), *timeout)
	}
	code := out.print()
	if ctx.Err() != nil { // what is printed is not the whole answer
		return 130
	}
	return code
}

// run runs the program in every fork that could be compared, at once: each is
// its own machine.
func (r *sandboxCompareReport) run(ctx context.Context, client *Client, command []string, workdir string, timeout time.Duration) {
	var wg sync.WaitGroup
	for i := range r.Forks {
		f := &r.Forks[i]
		if f.Error != "" {
			continue
		}
		f.Command = &sandboxSyncRunCommand{Argv: command, Workdir: workdir}
		wg.Go(func() {
			if _, _, err := f.Command.execute(ctx, client, f.SandboxID, timeout, &sandboxCommandCapture{}); err != nil {
				f.Error = "the program did not finish: " + err.Error()
			}
		})
	}
	wg.Wait()
}

// print answers 1 when a fork could not be compared or its program not run.
// A program that fails is an answer, not a failure of the comparison.
func (r *sandboxCompareReport) print() int {
	code := 0
	for _, f := range r.Forks {
		if f.Error != "" {
			code = 1
		}
	}
	if jsonOutput {
		if failed := jsonOut(writeJSON(r)); failed != 0 {
			return failed
		}
		return code
	}
	for i := range r.Forks {
		r.Forks[i].print()
	}
	if len(r.Overlaps) > 0 {
		_, _ = fmt.Fprintln(osStdout, "Changed in more than one fork:")
		for _, o := range r.Overlaps {
			how := "different versions"
			if o.Same {
				how = "the same version"
			}
			_, _ = fmt.Fprintf(osStdout, "  %s (%s): %s\n", o.Path, how, strings.Join(o.Forks, ", "))
		}
	}
	_, _ = fmt.Fprintf(osStdout, "Bring one back with: gregale sandbox session transfer <fork-id> %s\n", r.Source)
	return code
}

func (f *sandboxCompareFork) print() {
	if f.Command == nil && f.Error != "" {
		_, _ = fmt.Fprintf(osStderr, "%s: %s\n", f.SandboxID, f.Error)
		return
	}
	changes, conflicts := max(len(f.Changes), f.Totals["changes"]), max(len(f.Conflicts), f.Totals["conflicts"])
	_, _ = fmt.Fprintf(osStdout, "%s: %d change(s), %d conflict(s)%s\n", f.SandboxID, changes, conflicts, f.outcome())
	for _, c := range f.Changes {
		_, _ = fmt.Fprintf(osStdout, "  %-8s %s\n", c.Op, c.Path)
	}
	for _, c := range f.Conflicts {
		_, _ = fmt.Fprintf(osStdout, "  %-8s %s\n", "conflict", c.Path)
	}
	if f.Error != "" {
		_, _ = fmt.Fprintf(osStderr, "  %s\n", f.Error)
	}
	if c := f.Command; c != nil && (c.ExitCode == nil || *c.ExitCode != 0) {
		for _, text := range []string{c.Stdout, c.Stderr} {
			lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
			for _, l := range lines[max(0, len(lines)-sandboxCompareOutputLines):] {
				if l != "" {
					_, _ = fmt.Fprintf(osStdout, "  | %s\n", terminalSafe(l))
				}
			}
		}
	}
}

// outcome is how the program ended, after the fork's counts.
func (f *sandboxCompareFork) outcome() string {
	switch c := f.Command; {
	case c == nil:
		return ""
	case c.TimedOut:
		return ", the program ran out of time"
	case c.ExitCode == nil:
		return ", the program did not finish"
	case *c.ExitCode == 0:
		return ", the program succeeded"
	default:
		return fmt.Sprintf(", the program exited %d", *c.ExitCode)
	}
}
