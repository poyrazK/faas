package main

// Hosted computer-use runs (ADR-20261215080439 §8): `gregale sandbox
// desktop run` gives a desktop session a goal, which a model works through
// one of the account's AI gateway integrations, and prints its answer.
// Without a session it opens a desktop that closes with the run (amendment 7);
// `gregale sandbox desktop runs` lists, reads and cancels runs.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxDesktopRunUsage = "usage: gregale sandbox desktop run [<sandbox-id>] --goal TEXT --integration ID --model MODEL " +
		"[--schema JSON|@FILE|-] [--max-steps N] [--no-wait]; without a sandbox ID: [--resolution WxH] " +
		"[--profile NAME [--profile-mode read_write|read_only]] [--network web|none] [--type-credential NAME=GROUP/KEY@SITES[:totp]]... " +
		"[--type-credential-value NAME=ENV@SITES[:totp]]... [--record] [--lifetime DURATION] [--label K=V]... [--file PATH]... [--output-dir DIR]"
	sandboxDesktopRunsUsage = "usage: gregale sandbox desktop runs <list|get|download|cancel> <sandbox-id> [<run-id>]"
	// sandboxDesktopRunPoll is each long poll's wait, below the client's
	// timeout.
	sandboxDesktopRunPoll = 25 * time.Second
)

// sandboxDesktopRunFlags are the run command's flags that need work before
// they are part of the request.
type sandboxDesktopRunFlags struct {
	schema, profile, profileMode, network string
	lifetime                              time.Duration
	labels, typed, typedInline            multiFlag
	files                                 multiFlag
	noWait                                bool
	outputDir                             string
}

// sandboxDesktopRunSessionFlags shape the desktop a run opens; a run on a
// session the caller names takes none of them.
var sandboxDesktopRunSessionFlags = []string{"resolution", "profile", "profile-mode", "network", "record", "lifetime", "label",
	"type-credential", "type-credential-value", "file", "output-dir"}

func sandboxDesktopRunFlagSet(req *api.SandboxDesktopOneCallRunRequest, f *sandboxDesktopRunFlags) *flag.FlagSet {
	fs := newFlagSet("sandbox desktop run", flag.ContinueOnError)
	addSandboxDesktopRunFlags(fs, req, f)
	fs.BoolVar(&f.noWait, "no-wait", false, "print the queued run and return; read it later with runs get")
	fs.Var(&f.typedInline, "type-credential-value", "a login the run may type and never sees, from the local variable ENV: NAME=ENV@SITE[,SITE][:totp] (repeatable)")
	fs.StringVar(&f.outputDir, "output-dir", "", "without a sandbox ID: save the files the run leaves in this directory")
	return fs
}

// addSandboxDesktopRunFlags adds the flags that run, batches create and
// schedules set share. Those that shape the desktop go with a run that opens
// its own (sandboxDesktopRunSessionFlags).
func addSandboxDesktopRunFlags(fs *flag.FlagSet, req *api.SandboxDesktopOneCallRunRequest, f *sandboxDesktopRunFlags) {
	fs.StringVar(&req.Goal, "goal", "", "what the run is to get done on the desktop, in words")
	fs.StringVar(&req.IntegrationID, "integration", "", "the Anthropic or OpenAI AI gateway integration the model is called through (gregale ai integration list)")
	fs.StringVar(&req.Model, "model", "", "the model, one that takes the computer toolset (such as claude-sonnet-5-5)")
	fs.StringVar(&f.schema, "schema", "", "the answer's JSON Schema: inline JSON, @FILE, or - for stdin (default: a text answer)")
	fs.IntVar(&req.MaxSteps, "max-steps", 0, fmt.Sprintf("the model turns the run may take, 1-%d (default %d)",
		api.SandboxDesktopRunMaxSteps, api.SandboxDesktopRunDefaultSteps))
	fs.StringVar(&req.Resolution, "resolution", "", "the new desktop's screen, WIDTHxHEIGHT (default 1024x768)")
	fs.StringVar(&f.profile, "profile", "", "start the new desktop from this saved desktop profile")
	fs.StringVar(&f.profileMode, "profile-mode", "", "read_write (default) or read_only")
	fs.StringVar(&f.network, "network", "", "the new desktop's network, web (default) or none")
	fs.BoolVar(&req.Record, "record", false, "record the new desktop")
	fs.DurationVar(&f.lifetime, "lifetime", 0, "end the run and its new desktop after this long (default: the plan's longest)")
	fs.Var(&f.typed, "type-credential", "a login the run may type and never sees, from a secret group: NAME=GROUP/KEY@SITE[,SITE][:totp] (repeatable)")
	fs.Var(&f.files, "file", "a file or directory to put in the new desktop's /workspace (repeatable)")
	fs.Var(&f.labels, "label", "label K=V for the new desktop (repeatable)")
}

func cmdSandboxDesktopRun(args []string) int {
	flags, positional := splitArgsForFlags(args, "record", "no-wait")
	var req api.SandboxDesktopOneCallRunRequest
	var f sandboxDesktopRunFlags
	fs := sandboxDesktopRunFlagSet(&req, &f)
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) > 1 || req.Goal == "" || req.IntegrationID == "" || req.Model == "" {
		PrintUsage(os.Stderr, sandboxDesktopRunUsage, "sandbox-desktop")
		return 1
	}
	sandboxID := ""
	if len(positional) == 1 {
		// A script's empty variable must not open a desktop nobody asked for.
		if sandboxID = strings.TrimSpace(positional[0]); sandboxID == "" {
			printCommandValidation(os.Stderr, "the sandbox ID is empty: name a desktop session, or leave the argument out to have the run open one\n")
			return 1
		}
	}
	if err := sandboxDesktopRunRequest(fs, &req, f, sandboxID != ""); err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	ctx := context.Background()
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := uploadSandboxDesktopRunFiles(ctx, client, &req, f.files); err != nil {
		return printErr("Could not upload the run's files", err)
	}
	return startSandboxDesktopRun(ctx, client, sandboxID, req, f)
}

// startSandboxDesktopRun starts the run on sandboxID, or on a desktop
// opened for it when that is empty, waits for its end unless noWait, and
// saves its files in outputDir when one is named.
func startSandboxDesktopRun(ctx context.Context, client *api.Client, sandboxID string, req api.SandboxDesktopOneCallRunRequest,
	f sandboxDesktopRunFlags) int {
	var run api.SandboxDesktopRun
	var err error
	if sandboxID != "" {
		run, err = client.StartSandboxDesktopRun(ctx, sandboxID, req.SandboxDesktopRunRequest)
	} else {
		run, err = client.StartSandboxDesktopOneCallRun(ctx, req)
	}
	if err != nil {
		return printErr("Could not start the run", err)
	}
	if f.noWait {
		if sandboxID == "" {
			return printSandboxOneCallRunQueued(run, "desktop")
		}
		return printSandboxDesktopRun(run)
	}
	if sandboxID == "" {
		// Named at once, so a caller who stops waiting can still find the run.
		_, _ = fmt.Fprintf(os.Stderr, "Run %s on session %s\n", run.ID, run.SandboxID)
		sandboxID = run.SandboxID
	}
	if run, err = waitSandboxDesktopRun(ctx, client, sandboxID, run); err != nil {
		return printErr("Could not read the run", err)
	}
	// The files are saved before the answer is printed: a failed run may have
	// left some too.
	saveErr := error(nil)
	if f.outputDir != "" {
		saveErr = saveSandboxDesktopRunFiles(ctx, client, run, f.outputDir)
	}
	code := printSandboxDesktopRunEnd(run)
	if !jsonOutput {
		printSandboxDesktopRunFiles(run, f.outputDir)
	}
	if saveErr != nil {
		return printErr("Could not save the run's files", saveErr)
	}
	return code
}

// sandboxDesktopRunRequest fills req from the flags that need work.
func sandboxDesktopRunRequest(fs *flag.FlagSet, req *api.SandboxDesktopOneCallRunRequest, f sandboxDesktopRunFlags, onSession bool) error {
	var err error
	if f.noWait && f.outputDir != "" {
		return errors.New("--output-dir waits for the run: leave out --no-wait, or save the files later with runs download")
	}
	if f.schema != "" {
		if req.Schema, err = readExtractSchema(f.schema, os.Stdin); err != nil {
			return fmt.Errorf("--schema: %w", err)
		}
	}
	if onSession {
		fs.Visit(func(set *flag.Flag) {
			if err == nil && slices.Contains(sandboxDesktopRunSessionFlags, set.Name) {
				err = fmt.Errorf("--%s shapes a new desktop: leave out the sandbox ID to have the run open one", set.Name)
			}
		})
		if err != nil {
			return err
		}
		if problem := api.ValidateSandboxDesktopRunRequest(&req.SandboxDesktopRunRequest); problem != "" {
			return errors.New(problem)
		}
		return nil
	}
	if err := sandboxDesktopRunSession(req, f); err != nil {
		return err
	}
	if problem := api.ValidateSandboxDesktopOneCallRun(req); problem != "" {
		return errors.New(problem)
	}
	return nil
}

// sandboxDesktopRunSession fills in what shapes the desktop a run opens, and
// names the files it starts with; uploadSandboxDesktopRunFiles sends them.
func sandboxDesktopRunSession(req *api.SandboxDesktopOneCallRunRequest, f sandboxDesktopRunFlags) (err error) {
	if req.DesktopProfile, req.LifetimeS, err = sandboxRunSession(f.profile, f.profileMode, f.lifetime); err != nil {
		return err
	}
	if f.network != "" {
		req.Network = &api.SandboxNetwork{Mode: f.network}
	}
	if req.Labels, err = sandboxSessionLabels(f.labels); err != nil {
		return err
	}
	if req.Credentials, err = sandboxAllCredentialFlags(nil, nil, f.typed, f.typedInline, lookupEnv); err != nil {
		return err
	}
	_, _, err = sandboxDesktopRunInputs(f.files)
	return err
}

// sandboxRunSession reads the profile and lifetime flags of a run that
// opens its own session.
func sandboxRunSession(profile, mode string, lifetime time.Duration) (*api.SandboxBrowserProfileRef, int, error) {
	if profile == "" && mode != "" {
		return nil, 0, errors.New("--profile-mode needs --profile")
	}
	if lifetime < 0 {
		return nil, 0, errors.New("--lifetime must be positive")
	}
	seconds := int((lifetime + time.Second - 1) / time.Second)
	if profile == "" {
		return nil, seconds, nil
	}
	return &api.SandboxBrowserProfileRef{Name: profile, Mode: mode}, seconds, nil
}

// printSandboxOneCallRunQueued prints a run nobody waits for and how to
// read it: its session is one the caller did not name. kind is desktop or
// browser.
func printSandboxOneCallRunQueued(run api.SandboxDesktopRun, kind string) int {
	code := printSandboxDesktopRun(run)
	if !jsonOutput {
		_, _ = fmt.Fprintf(os.Stderr, "Read it with: gregale sandbox %s runs get %s %s\n", kind, run.SandboxID, run.ID)
	}
	return code
}

// waitSandboxDesktopRun long-polls a run until it ends, telling stderr
// when it waits for a person.
func waitSandboxDesktopRun(ctx context.Context, client *api.Client, sandboxID string, run api.SandboxDesktopRun) (api.SandboxDesktopRun, error) {
	for !api.SandboxDesktopRunEnded(run.State) {
		next, err := client.GetSandboxDesktopRun(ctx, sandboxID, run.ID, run.State, sandboxDesktopRunPoll, false)
		if err != nil {
			return run, err
		}
		if next.State == api.SandboxDesktopRunWaitingForPerson && run.State != next.State && next.Help != nil {
			_, _ = fmt.Fprintf(os.Stderr, "The run asks a person for help (%s). Open it with: %s\n", next.Help.Reason, next.Help.Watch)
		}
		run = next
	}
	return run, nil
}

func goalNotReached(problem string) string {
	if problem == "" {
		return "The goal was not reached."
	}
	return "The goal was not reached: " + problem
}

// printSandboxDesktopRunEnd prints an ended run's answer, or why it did
// not finish; --json prints the run. A run that did not reach its goal is a
// failure to a script, though it has an answer.
func printSandboxDesktopRunEnd(run api.SandboxDesktopRun) int {
	missed := run.GoalReached != nil && !*run.GoalReached
	if jsonOutput {
		if code := jsonOut(writeJSON(run)); code != 0 || run.State == api.SandboxDesktopRunSucceeded && !missed {
			return code
		}
		return 1
	}
	switch {
	case run.State == api.SandboxDesktopRunSucceeded && len(run.Data) > 0:
		var pretty bytes.Buffer
		if json.Indent(&pretty, run.Data, "", "  ") != nil {
			pretty.Reset()
			pretty.Write(run.Data)
		}
		_, _ = fmt.Fprintln(osStdout, pretty.String())
	case run.State == api.SandboxDesktopRunSucceeded && run.Answer != nil:
		_, _ = fmt.Fprintln(osStdout, *run.Answer)
	case run.Error != nil:
		return printErr("The run failed", fmt.Errorf("%s (%s)", run.Error.Detail, run.Error.Code))
	default:
		return printErr("The run did not finish", errors.New("it was "+run.State))
	}
	_, _ = fmt.Fprintf(os.Stderr, "%d steps, %d model calls, %d input and %d output tokens\n", run.Steps, run.Usage.Calls,
		run.Usage.InputTokens, run.Usage.OutputTokens)
	if missed {
		_, _ = fmt.Fprintln(os.Stderr, goalNotReached(run.GoalProblem))
		return 1
	}
	return 0
}

func printSandboxDesktopRun(run api.SandboxDesktopRun) int {
	if jsonOutput {
		return jsonOut(writeJSON(run))
	}
	_, _ = fmt.Fprintf(osStdout, "%s  %-18s  %d/%d steps  %s\n", run.ID, run.State, run.Steps, run.MaxSteps, run.Model)
	if run.Help != nil {
		_, _ = fmt.Fprintf(osStdout, "waiting for a person (%s): %s\n", run.Help.Reason, run.Help.Watch)
	}
	if run.Error != nil {
		_, _ = fmt.Fprintf(osStdout, "failed: %s (%s)\n", run.Error.Detail, run.Error.Code)
	}
	return 0
}

func cmdSandboxDesktopRuns(args []string) int {
	if len(args) > 0 && args[0] == "download" {
		return cmdSandboxDesktopRunDownload(args[1:])
	}
	return sandboxSessionRuns(args, sandboxDesktopRunsUsage, "sandbox-desktop")
}

// sandboxSessionRuns lists, reads and cancels a session's runs: a
// desktop's or a browser's, whose usage and command group are given. Only a
// desktop's are listed.
func sandboxSessionRuns(args []string, usage, group string) int {
	if len(args) < 2 {
		printUsage(os.Stderr, usage, group)
		return 1
	}
	sub, sandboxID, rest := args[0], args[1], args[2:]
	if (sub == subList && len(rest) != 0) || (sub != subList && len(rest) != 1) {
		printUsage(os.Stderr, usage, group)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	switch sub {
	case subList:
		out, err := client.ListSandboxDesktopRuns(ctx, sandboxID)
		if err != nil {
			return printErr("Could not list the runs", err)
		}
		if jsonOutput {
			return jsonOut(writeNDJSON(out.Runs))
		}
		if len(out.Runs) == 0 {
			printEmptyResult("runs", "this session has had none", "gregale sandbox desktop run "+sandboxID+" --goal ...")
			return 0
		}
		for _, r := range out.Runs {
			printSandboxDesktopRun(r)
		}
		return 0
	case "get":
		run, err := client.GetSandboxDesktopRun(ctx, sandboxID, rest[0], "", 0, jsonOutput)
		if err != nil {
			return printErr("Could not read the run", err)
		}
		if api.SandboxDesktopRunEnded(run.State) {
			code := printSandboxDesktopRunEnd(run)
			if !jsonOutput {
				printSandboxDesktopRunFiles(run, "")
			}
			return code
		}
		return printSandboxDesktopRun(run)
	case "cancel":
		run, err := client.CancelSandboxDesktopRun(ctx, sandboxID, rest[0])
		if err != nil {
			return printErr("Could not cancel the run", err)
		}
		return printSandboxDesktopRun(run)
	}
	printUsage(os.Stderr, usage, group)
	return 1
}
