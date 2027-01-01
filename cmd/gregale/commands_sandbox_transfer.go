package main

// `gregale sandbox session transfer` (ADR-20261218140941 amendment 16):
// bring one session's file changes into another. The gateway copies them; what
// it does not take passes through this computer and is not kept on it.
// pkg/sandboxtransfer does the work.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/sandboxtransfer"
	"github.com/onebox-faas/faas/pkg/wsync"
)

const sandboxTransferUsage = "usage: gregale sandbox session transfer <from-id> <to-id> [--from-dir WORKSPACE_DIRECTORY] [--to-dir WORKSPACE_DIRECTORY] [--on-conflict fail|from|to] [--only [VERSION=]PATH]... [--allow-deletes] [--merge=false] [--dry-run]"

func cmdSandboxSessionTransfer(args []string) int {
	fs := newFlagSet("sandbox session transfer", flag.ContinueOnError)
	fromDir := fs.String("from-dir", "/workspace", "directory to read in the first session")
	toDir := fs.String("to-dir", "", "directory to change in the second session (default: --from-dir)")
	onConflict := fs.String("on-conflict", sandboxtransfer.OnConflictFail, "fail (default), from or to")
	allowDeletes := fs.Bool("allow-deletes", false, "delete any number of files; without it a transfer that would lose many stops")
	dryRun := fs.Bool("dry-run", false, "print what would change without changing anything")
	merge := fs.Bool("merge", true, "merge a text file edited in both sessions when the edits are on different lines")
	var only multiFlag
	fs.Var(&only, "only", "take only this file or directory (repeatable)")
	flags, positional := splitArgsForFlags(args, "allow-deletes", "merge", "dry-run")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 2 {
		PrintUsage(os.Stderr, sandboxTransferUsage, "sandbox-sessions")
		return 1
	}
	o := sandboxtransfer.Options{OnConflict: *onConflict, AllowDeletes: *allowDeletes, NoMerge: !*merge, DryRun: *dryRun,
		MaxEntries: api.SandboxArchiveEntriesMax, MaxBytes: sandboxTransferMaxBytes()}
	for _, v := range only {
		s, err := sandboxtransfer.ParseOnly(v)
		if err != nil {
			return printErr("Invalid transfer options", err)
		}
		o.Only = append(o.Only, s)
	}
	if *toDir == "" {
		*toDir = *fromDir
	}
	client, err := authedClientWithDeployTimeout(api.SandboxDataTimeout)
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	for i, end := range []*sandboxtransfer.End{&o.From, &o.To} {
		rel, inside := sandboxproto.WorkspacePath("/workspace", []string{*fromDir, *toDir}[i])
		if !inside {
			return printErr("Invalid transfer options", errors.New("choose directories inside /workspace"))
		}
		session, err := client.GetSandbox(ctx, positional[i])
		if err == nil {
			session, err = resumePausedSandbox(ctx, client, session, "")
		}
		if err == nil {
			session, err = sandboxReadyForCommands(ctx, client, session)
		}
		if err != nil {
			return printErr("Could not reach sandbox session "+positional[i], err)
		}
		*end = sandboxtransfer.End{SandboxID: session.ID, Token: session.Token, Dir: rel}
	}
	res, err := sandboxtransfer.RunDirect(ctx, client, o)
	if err != nil {
		return printErr("Could not transfer the files", err)
	}
	return printSandboxTransfer(res)
}

// printSandboxTransfer prints the outcome; one that stopped exits 1.
func printSandboxTransfer(res sandboxtransfer.Result) int {
	code := 0
	if !res.Applied && !res.DryRun {
		code = 1
	}
	if jsonOutput {
		if out := jsonOut(writeJSON(res.Capped(sandboxSyncMaxListed))); out != 0 {
			return out
		}
		return code
	}
	for _, p := range res.Merged {
		_, _ = fmt.Fprintf(osStdout, "merged %s (edited in both, on different lines)\n", p)
	}
	for _, c := range res.Conflicts {
		_, _ = fmt.Fprintf(osStderr, "conflict %s (%s)\n", c.Path, sandboxTransferConflictKind(c))
	}
	if len(res.Conflicts) > 0 {
		_, _ = fmt.Fprintf(osStderr, "%d path(s) differ in both sessions. Nothing was changed. Pick a side for them with --on-conflict=from or to, or some paths with --only.\n", res.Total("conflicts", len(res.Conflicts)))
		if len(res.Merged) > 0 {
			_, _ = fmt.Fprintln(osStderr, "The files listed as merged are merged then too, unless --merge=false is given.")
		}
		if res.First {
			_, _ = fmt.Fprintln(osStderr, "These sessions have no common starting point on record, so every file that differs is a conflict.")
		}
	}
	if h := res.HeldDeletes; h != nil {
		_, _ = fmt.Fprintf(osStderr, "%d of %d files would be deleted in %s. If they were meant to go, run again with --allow-deletes.\n", h.Lost, h.Of, res.To)
	}
	switch {
	case res.DryRun:
		_, _ = fmt.Fprintf(osStdout, "Would make %d change(s) in %s.\n", len(res.Changes), res.To)
		for _, c := range res.Changes {
			_, _ = fmt.Fprintf(osStdout, "  %-6s %s\n", c.Op, c.Path)
		}
	case res.Applied && len(res.Changes) == 0:
		_, _ = fmt.Fprintf(osStdout, "Nothing to bring from %s to %s.\n", res.From, res.To)
	case res.Applied:
		_, _ = fmt.Fprintf(osStdout, "Brought the changes of %s to %s: %d written, %d deleted, %s sent.\n", res.From, res.To, res.Written, res.Deleted, sandboxSessionBytes(res.Bytes))
	}
	if c := res.Chunks; c != nil && c.Reused > 0 {
		_, _ = fmt.Fprintf(osStdout, "  Large files: %d of %d chunks sent; the rest were already there.\n", c.Transferred, c.Total)
	}
	if n := res.Total("left_out", len(res.LeftOut)); n > 0 {
		_, _ = fmt.Fprintf(osStdout, "  %d other changed path(s) left out.\n", n)
	}
	if res.Note != "" {
		_, _ = fmt.Fprintf(osStderr, "%s.\n", strings.ToUpper(res.Note[:1])+res.Note[1:])
	}
	return code
}

func sandboxTransferConflictKind(c sandboxtransfer.Conflict) string {
	switch {
	case c.Base == wsync.Absent && c.To == wsync.Absent:
		return "only in the first; it is not known whether the second deleted it"
	case c.Base == wsync.Absent && c.From == wsync.Absent:
		return "only in the second; it is not known whether the first deleted it"
	case c.To == wsync.Absent:
		return "changed in the first, deleted in the second"
	case c.From == wsync.Absent:
		return "deleted in the first, changed in the second"
	case c.Base == wsync.Absent:
		return "different, with no version in common"
	}
	return "changed in both"
}

// markSandboxFork records a running session's files before it is forked, so
// a transfer can tell a fork's edits from its source's. A fork does without
// when that fails, or when the session is paused.
func markSandboxFork(ctx context.Context, client *Client, id string) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	session, err := client.GetSandbox(ctx, id)
	if err != nil || session.Token == "" || session.State != "ready" && session.State != "frozen" {
		return
	}
	_ = sandboxtransfer.MarkFork(ctx, client, session.ID, session.Token, api.SandboxTransferEntriesMax)
}
