package main

// `gregale sandbox browser respond` (ADR-20261206152828 §3, §6): answer the
// JavaScript dialog open on a browser session's active tab, with a snapshot
// action that carries the answer.

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const sandboxBrowserRespondUsage = "usage: gregale sandbox browser respond <sandbox-id> <accept|dismiss> [--text TEXT]"

func cmdSandboxBrowserRespond(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox browser respond", flag.ContinueOnError)
	text := fs.String("text", "", "with accept: the answer to a prompt")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 2 || (positional[1] != "accept" && positional[1] != "dismiss") {
		PrintUsage(os.Stderr, sandboxBrowserRespondUsage, "sandbox-browser")
		return 1
	}
	answer := &api.SandboxBrowserDialogAnswer{Accept: positional[1] == "accept", Text: *text}
	if problem := api.ValidateSandboxBrowserDialogAnswer("snapshot", answer); problem != "" {
		printCommandValidation(os.Stderr, "%s\n", strings.ReplaceAll(problem, "dialog.text", "--text"))
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	raw, err := sandboxActionResult(context.Background(), client, positional[0], api.SandboxActionRequest{Kind: "snapshot", Dialog: answer})
	if err != nil {
		return printErr("Could not answer the dialog", err)
	}
	var report api.SandboxBrowserDialogReport
	if err := json.Unmarshal(raw, &report); err != nil {
		return printErr("Could not answer the dialog", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(report))
	}
	printDialogReport(report)
	return 0
}

// printDialogReport prints each dialog an action saw and one still open.
func printDialogReport(r api.SandboxBrowserDialogReport) {
	if len(r.Dialogs) == 0 && r.DialogOpen == nil {
		// A node from before dialog answers runs the snapshot without one
		// (release N-1 drops the field), so say both.
		_, _ = fmt.Fprintln(osStdout, "No dialog was answered: none was open on the active tab, or the session's node does not take dialog answers yet.")
		return
	}
	for _, d := range r.Dialogs {
		_, _ = fmt.Fprintln(osStdout, dialogLine(d))
	}
	if d := r.DialogOpen; d != nil {
		_, _ = fmt.Fprintf(osStdout, "Still open: %s\n", dialogLine(*d))
	}
}

// dialogLine is one dialog: its type, message and how it was answered.
func dialogLine(d api.SandboxBrowserDialog) string {
	line := fmt.Sprintf("%s %q: %s", d.Type, d.Message, d.Answer)
	if d.By != "" {
		line += " by " + d.By
	}
	if d.Tab > 0 {
		line += fmt.Sprintf(" (tab %d)", d.Tab)
	}
	return line
}
