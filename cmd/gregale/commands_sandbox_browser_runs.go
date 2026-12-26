package main

// Browser runs in one call (ADR-20261223230500 §6): `gregale sandbox
// browser run` opens a browser session on a page, gives it a goal and
// prints the answer. The session closes when the run ends. `gregale sandbox
// browser runs` reads and cancels one, as `sandbox desktop runs` does.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxBrowserRunUsage = "usage: gregale sandbox browser run <url> --goal TEXT --integration ID --model MODEL " +
		"[--view text|screenshots] [--confirm ask|never] [--schema JSON|@FILE|-] [--max-steps N] " +
		"[--profile NAME [--profile-mode read_write|read_only]] [--type-credential NAME=GROUP/KEY@SITES[:totp]]... " +
		"[--type-credential-value NAME=ENV@SITES[:totp]]... [--device NAME] [--record] [--lifetime DURATION] [--label K=V]... [--no-wait]"
	sandboxBrowserRunsUsage = "usage: gregale sandbox browser runs <get|cancel> <sandbox-id> <run-id>"
)

// sandboxBrowserRunFlags are the run command's flags that need work before
// they are part of the request.
type sandboxBrowserRunFlags struct {
	schema, profile, profileMode string
	lifetime                     time.Duration
	labels, typed, typedInline   multiFlag
	noWait                       bool
}

func sandboxBrowserRunFlagSet(req *api.SandboxBrowserRunRequest, f *sandboxBrowserRunFlags) *flag.FlagSet {
	fs := newFlagSet("sandbox browser run", flag.ContinueOnError)
	fs.StringVar(&req.Goal, "goal", "", "what the run is to get done on the site, in words")
	fs.StringVar(&req.IntegrationID, "integration", "", "the Anthropic or OpenAI AI gateway integration the model is called through (gregale ai integration list)")
	fs.StringVar(&req.Model, "model", "", "the model (such as claude-sonnet-5-5)")
	fs.StringVar(&req.View, "view", "", "what the model works from: text (default) or screenshots, for a model that takes the computer toolset")
	fs.StringVar(&req.Confirm, "confirm", "", "ask (default) has a person confirm steps that are hard to undo; never lets the goal decide")
	fs.IntVar(&req.MaxSteps, "max-steps", 0, fmt.Sprintf("the model turns the run may take, 1-%d (default %d)",
		api.SandboxDesktopRunMaxSteps, api.SandboxDesktopRunDefaultSteps))
	fs.StringVar(&req.Device, "device", "", "the browser's device preset (gregale sandbox browser devices list)")
	fs.BoolVar(&req.Record, "record", false, "record the session")
	fs.StringVar(&f.schema, "schema", "", "the answer's JSON Schema: inline JSON, @FILE, or - for stdin (default: a text answer)")
	fs.StringVar(&f.profile, "profile", "", "start signed in from this saved browser profile")
	fs.StringVar(&f.profileMode, "profile-mode", "", "read_write (default) or read_only")
	fs.DurationVar(&f.lifetime, "lifetime", 0, "end the run and its session after this long (default: the plan's longest)")
	fs.Var(&f.typed, "type-credential", "a login the run may type and never sees, from a secret group: NAME=GROUP/KEY@SITE[,SITE][:totp] (repeatable)")
	fs.Var(&f.typedInline, "type-credential-value", "a login the run may type and never sees, from the local variable ENV: NAME=ENV@SITE[,SITE][:totp] (repeatable)")
	fs.Var(&f.labels, "label", "label K=V (repeatable)")
	fs.BoolVar(&f.noWait, "no-wait", false, "print the queued run and return; read it later with runs get")
	return fs
}

// sandboxBrowserRunRequest fills req from the flags that need work.
func sandboxBrowserRunRequest(req *api.SandboxBrowserRunRequest, f sandboxBrowserRunFlags) error {
	if f.profile == "" && f.profileMode != "" {
		return fmt.Errorf("--profile-mode needs --profile")
	}
	if f.profile != "" {
		req.BrowserProfile = &api.SandboxBrowserProfileRef{Name: f.profile, Mode: f.profileMode}
	}
	if f.lifetime < 0 {
		return fmt.Errorf("--lifetime must be positive")
	}
	req.LifetimeS = int((f.lifetime + time.Second - 1) / time.Second)
	var err error
	if req.Labels, err = sandboxSessionLabels(f.labels); err != nil {
		return err
	}
	if req.Credentials, err = sandboxAllCredentialFlags(nil, nil, f.typed, f.typedInline, lookupEnv); err != nil {
		return err
	}
	if f.schema != "" {
		if req.Schema, err = readExtractSchema(f.schema, os.Stdin); err != nil {
			return fmt.Errorf("--schema: %w", err)
		}
	}
	if problem := api.ValidateSandboxBrowserRunRequest(&req.SandboxDesktopRunRequest); problem != "" {
		return fmt.Errorf("%s", problem)
	}
	if problem := api.ValidateSandboxBrowserRunSession(req); problem != "" {
		return fmt.Errorf("%s", problem)
	}
	return nil
}

func cmdSandboxBrowserRun(args []string) int {
	flags, positional := splitArgsForFlags(args, "record", "no-wait")
	var req api.SandboxBrowserRunRequest
	var f sandboxBrowserRunFlags
	fs := sandboxBrowserRunFlagSet(&req, &f)
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || req.Goal == "" || req.IntegrationID == "" || req.Model == "" {
		PrintUsage(os.Stderr, sandboxBrowserRunUsage, "sandbox-browser")
		return 1
	}
	req.StartURL = positional[0]
	if err := sandboxBrowserRunRequest(&req, f); err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	run, err := client.StartSandboxBrowserRun(ctx, req)
	if err != nil {
		return printErr("Could not start the run", err)
	}
	if f.noWait {
		return printSandboxBrowserRunQueued(run)
	}
	// Named at once, so a caller who stops waiting can still find the run.
	_, _ = fmt.Fprintf(os.Stderr, "Run %s on session %s\n", run.ID, run.SandboxID)
	if run, err = waitSandboxDesktopRun(ctx, client, run.SandboxID, run); err != nil {
		return printErr("Could not read the run", err)
	}
	return printSandboxDesktopRunEnd(run)
}

// printSandboxBrowserRunQueued prints a run nobody waits for and how to
// read it: its session is one the caller did not name.
func printSandboxBrowserRunQueued(run api.SandboxDesktopRun) int {
	code := printSandboxDesktopRun(run)
	if !jsonOutput {
		_, _ = fmt.Fprintf(os.Stderr, "Read it with: gregale sandbox browser runs get %s %s\n", run.SandboxID, run.ID)
	}
	return code
}

// cmdSandboxBrowserRuns reads and cancels a run. It lists none: a session
// opened by a run has that one, and the list route belongs to desktop runs,
// which an account with browser runs may not have.
func cmdSandboxBrowserRuns(args []string) int {
	if len(args) > 0 && args[0] == subList {
		PrintUsage(os.Stderr, sandboxBrowserRunsUsage, "sandbox-browser")
		return 1
	}
	return sandboxSessionRuns(args, sandboxBrowserRunsUsage, "sandbox-browser", "gregale sandbox browser run <url> --goal ...")
}
