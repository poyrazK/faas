package main

// Hosted computer-use runs (ADR-20261215080439 §8): `gregale sandbox
// desktop run` gives a desktop session a goal, which a model works through
// one of the account's AI gateway integrations, and prints its answer;
// `gregale sandbox desktop runs` lists, reads and cancels runs.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxDesktopRunUsage = "usage: gregale sandbox desktop run <sandbox-id> --goal TEXT --integration ID --model MODEL " +
		"[--schema JSON|@FILE|-] [--max-steps N] [--no-wait]"
	sandboxDesktopRunsUsage = "usage: gregale sandbox desktop runs <list|get|cancel> <sandbox-id> [<run-id>]"
	// sandboxDesktopRunPoll is each long poll's wait, below the client's
	// timeout.
	sandboxDesktopRunPoll = 25 * time.Second
)

func cmdSandboxDesktopRun(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox desktop run", flag.ContinueOnError)
	var req api.SandboxDesktopRunRequest
	fs.StringVar(&req.Goal, "goal", "", "what the run is to get done on the desktop, in words")
	fs.StringVar(&req.IntegrationID, "integration", "", "the Anthropic or OpenAI AI gateway integration the model is called through (gregale ai integration list)")
	fs.StringVar(&req.Model, "model", "", "the model, one that takes the computer toolset (such as claude-sonnet-5-5)")
	schema := fs.String("schema", "", "the answer's JSON Schema: inline JSON, @FILE, or - for stdin (default: a text answer)")
	fs.IntVar(&req.MaxSteps, "max-steps", 0, fmt.Sprintf("the model turns the run may take, 1-%d (default %d)",
		api.SandboxDesktopRunMaxSteps, api.SandboxDesktopRunDefaultSteps))
	noWait := fs.Bool("no-wait", false, "print the queued run and return; read it later with runs get")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || req.Goal == "" || req.IntegrationID == "" || req.Model == "" {
		PrintUsage(os.Stderr, sandboxDesktopRunUsage, "sandbox-desktop")
		return 1
	}
	if *schema != "" {
		raw, err := readExtractSchema(*schema, os.Stdin)
		if err != nil {
			printCommandValidation(os.Stderr, "--schema: %v\n", err)
			return 1
		}
		req.Schema = raw
	}
	if problem := api.ValidateSandboxDesktopRunRequest(&req); problem != "" {
		printCommandValidation(os.Stderr, "%s\n", problem)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	run, err := client.StartSandboxDesktopRun(ctx, positional[0], req)
	if err != nil {
		return printErr("Could not start the run", err)
	}
	if *noWait {
		return printSandboxDesktopRun(run)
	}
	if run, err = waitSandboxDesktopRun(ctx, client, positional[0], run); err != nil {
		return printErr("Could not read the run", err)
	}
	return printSandboxDesktopRunEnd(run)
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

// printSandboxDesktopRunEnd prints an ended run's answer, or why it did
// not finish; --json prints the run.
func printSandboxDesktopRunEnd(run api.SandboxDesktopRun) int {
	if jsonOutput {
		if code := jsonOut(writeJSON(run)); code != 0 || run.State == api.SandboxDesktopRunSucceeded {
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
			return printSandboxDesktopRunEnd(run)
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
