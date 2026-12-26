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
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxBrowserRunUsage = "usage: gregale sandbox browser run (<url> --goal TEXT --integration ID --model MODEL | --recipe NAME [--input K=V]... [--skip-answer]) " +
		"[--view text|screenshots] [--confirm ask|never] [--schema JSON|@FILE|-] [--max-steps N] " +
		"[--profile NAME [--profile-mode read_write|read_only]] [--type-credential NAME=GROUP/KEY@SITES[:totp]]... " +
		"[--type-credential-value NAME=ENV@SITES[:totp]]... [--device NAME] [--record] [--signed-requests] [--lifetime DURATION] [--label K=V]... [--no-wait]"
	sandboxBrowserRunsUsage = "usage: gregale sandbox browser runs <get|cancel> <sandbox-id> <run-id>"
)

// sandboxBrowserRunFlags are the run command's flags that need work before
// they are part of the request.
type sandboxBrowserRunFlags struct {
	schema, profile, profileMode string
	lifetime                     time.Duration
	labels, typed, typedInline   multiFlag
	inputs                       multiFlag
	noWait                       bool
}

func sandboxBrowserRunFlagSet(req *api.SandboxBrowserRunRequest, f *sandboxBrowserRunFlags) *flag.FlagSet {
	fs := newFlagSet("sandbox browser run", flag.ContinueOnError)
	addSandboxBrowserRunFlags(fs, req, f)
	fs.Var(&f.inputs, "input", "the recipe's input K=V (repeatable)")
	fs.Var(&f.typedInline, "type-credential-value", "a login the run may type and never sees, from the local variable ENV: NAME=ENV@SITE[,SITE][:totp] (repeatable)")
	fs.BoolVar(&f.noWait, "no-wait", false, "print the queued run and return; read it later with runs get")
	return fs
}

// addSandboxBrowserRunFlags adds the flags that run, batches create and
// schedules set share.
func addSandboxBrowserRunFlags(fs *flag.FlagSet, req *api.SandboxBrowserRunRequest, f *sandboxBrowserRunFlags) {
	fs.StringVar(&req.Recipe, "recipe", "", "repeat this saved recipe, which has its own page and goal (gregale sandbox browser recipes list)")
	fs.BoolVar(&req.SkipAnswer, "skip-answer", false, "end after the recipe's last step, with no answer and no model call")
	fs.BoolVar(&req.SignedRequests, "signed-requests", false, "sign the browser's requests as Gregale's, for sites that let known agents in (paid plans)")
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
	fs.Var(&f.labels, "label", "label K=V (repeatable)")
}

// sandboxBrowserRunRequest fills req from the flags that need work and the
// page, if any. The caller validates it.
func sandboxBrowserRunRequest(req *api.SandboxBrowserRunRequest, f sandboxBrowserRunFlags, page []string) error {
	if len(page) > 0 {
		req.StartURL = page[0]
	}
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
	if req.Inputs, err = sandboxBrowserRunInputs(f.inputs); err != nil {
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
	return nil
}

// sandboxBrowserRunInputs reads --input K=V flags.
func sandboxBrowserRunInputs(args []string) (map[string]string, error) {
	if len(args) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(args))
	for _, a := range args {
		k, v, ok := strings.Cut(a, "=")
		if _, twice := out[k]; !ok || k == "" || twice {
			return nil, fmt.Errorf("--input %q: want K=V, each K once", a)
		}
		out[k] = v
	}
	return out, nil
}

// sandboxBrowserRunNamed reports whether a run says what to do: a recipe, or
// a page with a goal, an integration and a model.
func sandboxBrowserRunNamed(req api.SandboxBrowserRunRequest, page []string) bool {
	if req.Recipe != "" {
		return len(page) == 0
	}
	return len(page) == 1 && req.Goal != "" && req.IntegrationID != "" && req.Model != ""
}

func cmdSandboxBrowserRun(args []string) int {
	flags, positional := splitArgsForFlags(args, "record", "no-wait", "skip-answer", "signed-requests")
	var req api.SandboxBrowserRunRequest
	var f sandboxBrowserRunFlags
	fs := sandboxBrowserRunFlagSet(&req, &f)
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || !sandboxBrowserRunNamed(req, positional) {
		PrintUsage(os.Stderr, sandboxBrowserRunUsage, "sandbox-browser")
		return 1
	}
	if err := sandboxBrowserRunRequest(&req, f, positional); err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	if problem := api.ValidateSandboxBrowserRunCall(&req); problem != "" {
		printCommandValidation(os.Stderr, "%s\n", problem)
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
	if r := run.Recipe; r != nil && r.State == api.SandboxBrowserRecipeTakenOver {
		_, _ = fmt.Fprintf(os.Stderr, "The model took over recipe %s at step %d of %d: %s\n", r.Name, r.StoppedAtStep, r.Steps, r.Reason)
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
	return sandboxSessionRuns(args, sandboxBrowserRunsUsage, "sandbox-browser")
}
