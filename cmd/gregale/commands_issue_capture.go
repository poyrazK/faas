// adr: 20261223211542
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/onebox-faas/faas/pkg/api"
)

var issueCaptureFlags = []cliFlag{{Name: "app", Value: "SLUG", Short: "application slug", Req: true}}

func cmdIssueCapture(args []string) int {
	const usage = "usage: gregale debug issue capture <get|enable|disable> --app SLUG"
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		PrintUsage(os.Stderr, usage, "issues")
		if len(args) > 0 {
			return 0
		}
		return 1
	}
	fs := newFlagSet("issues capture "+args[0], flag.ContinueOnError)
	app := fs.String("app", "", "application slug")
	flags, positionals := normalizeDebugFlagArgs(args[1:], map[string]bool{"app": true})
	if err := fs.Parse(flags); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	setting, known := map[string]string{"get": "", "enable": api.IssueCaptureAuto, "disable": api.IssueCaptureOff}[args[0]]
	if !known || *app == "" || len(positionals) != 0 {
		PrintUsage(os.Stderr, usage, "issues")
		return 1
	}
	c, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	// The app itself does not say whether the account may use capture, and
	// PATCH stores auto where it does nothing; the issue list knows.
	list, err := c.ListIssuesWithOptions(ctx, *app, api.IssueListOptions{})
	if err != nil {
		return printErr("Could not read automatic capture", err)
	}
	current := list.AutomaticCapture
	if current == nil {
		if setting == api.IssueCaptureAuto {
			return printErr("Could not turn on automatic capture", errors.New("it is not available to this account"))
		}
		current = &api.IssueAutomaticCapture{}
	}
	if setting != "" {
		updated, err := c.UpdateApp(ctx, *app, api.UpdateAppRequest{IssueCapture: &setting})
		if err != nil {
			return printErr("Could not change automatic capture", err)
		}
		current = &api.IssueAutomaticCapture{Setting: updated.EffectiveLimits.IssueCapture}
	}
	if jsonOutput {
		return jsonOut(writeJSON(current))
	}
	switch {
	case setting == api.IssueCaptureAuto:
		PrintOK(osStdout, "Automatic capture is on for %s. Deploy the app to start it.", *app)
		_, _ = fmt.Fprintln(osStdout, "It works in Node and Python apps. If gregale.yaml sets issue_capture to off, change it there too: the next deployment applies it.")
	case setting == api.IssueCaptureOff:
		PrintOK(osStdout, "Automatic capture is off for %s, including running instances.", *app)
	case current.Setting == api.IssueCaptureAuto:
		PrintOK(osStdout, "Automatic capture is on for %s. It runs in deployments made since it was turned on.", *app)
	default:
		PrintOK(osStdout, "Automatic capture is off for %s. Turn it on: gregale debug issue capture enable --app %s", *app, *app)
	}
	return 0
}
