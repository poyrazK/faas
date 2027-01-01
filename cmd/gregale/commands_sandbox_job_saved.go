package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

// cmdSandboxJobSaved manages the account's saved job definitions. A
// definition is the file `sandbox job run --file` reads, without a source.
func cmdSandboxJobSaved(args []string) int {
	const usage = "usage: gregale sandbox job definition <list|get|set|import|run|delete>"
	if len(args) == 0 || sandboxJobHelp(args) {
		PrintUsage(os.Stdout, usage, "sandbox-jobs")
		return 0
	}
	switch args[0] {
	case "list":
		return cmdSandboxJobSavedList(args[1:])
	case "get":
		return cmdSandboxJobSavedGet(args[1:])
	case "set":
		return cmdSandboxJobSavedSet(args[1:])
	case "import":
		return cmdSandboxJobImport(args[1:])
	case "run":
		return cmdSandboxJobSavedRun(args[1:])
	case "delete":
		return cmdSandboxJobSavedDelete(args[1:])
	}
	PrintUsage(os.Stderr, usage, "sandbox-jobs")
	return 1
}

// parseSavedJobArgs parses flags around one definition name.
func parseSavedJobArgs(fs *flag.FlagSet, args []string, usage string, boolFlags ...string) (string, int, bool) {
	if sandboxJobHelp(args) {
		PrintUsage(os.Stdout, usage, "sandbox-jobs")
		return "", 0, false
	}
	flags, names := splitArgsForFlags(args, boolFlags...)
	if fs.Parse(flags) != nil || rejectUnexpectedFlagArgs(fs) || len(names) != 1 {
		PrintUsage(os.Stderr, usage, "sandbox-jobs")
		return "", 1, false
	}
	if prob := api.ValidateSandboxJobDefinitionRef(names[0], 0); prob != nil {
		return "", printErr("Invalid sandbox job definition", prob), false
	}
	return names[0], 0, true
}

func cmdSandboxJobSavedList(args []string) int {
	if len(args) != 0 {
		PrintUsage(os.Stderr, "usage: gregale sandbox job definition list", "sandbox-jobs")
		if sandboxJobHelp(args) {
			return 0
		}
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	list, err := client.ListSandboxJobDefinitions(context.Background())
	if err != nil {
		return printErr("Could not list sandbox job definitions", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(list))
	}
	if len(list.Items) == 0 && len(list.Drafts) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No saved sandbox job definitions.")
		return 0
	}
	table := tabwriter.NewWriter(osStdout, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "NAME\tREVISION\tSTATUS")
	for _, item := range list.Items {
		_, _ = fmt.Fprintf(table, "%s\t%d\tactive\n", item.Name, item.Revision)
	}
	for _, item := range list.Drafts {
		_, _ = fmt.Fprintf(table, "%s\t%d\tdraft\n", item.Name, item.Revision)
	}
	if err := table.Flush(); err != nil {
		return printErr("Could not write sandbox job definitions", err)
	}
	return 0
}

func cmdSandboxJobSavedGet(args []string) int {
	fs := newFlagSet("sandbox job definition get", flag.ContinueOnError)
	revision := fs.Int("revision", 0, "saved revision (default the active one)")
	name, code, ok := parseSavedJobArgs(fs, args, "usage: gregale sandbox job definition get <name> [--revision N]")
	if !ok {
		return code
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	def, err := client.GetSandboxJobDefinition(context.Background(), name, *revision)
	if err != nil {
		return printErr("Could not read the sandbox job definition", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(def))
	}
	draft := ""
	if def.Draft {
		draft = " (draft)"
	}
	_, _ = fmt.Fprintf(osStdout, "%s revision %d%s, saved %s\n", def.Name, def.Revision, draft, def.CreatedAt.UTC().Format(time.RFC3339))
	if len(def.Spec.Command) > 0 {
		_, _ = fmt.Fprintf(osStdout, "Command: %q\n", def.Spec.Command)
	}
	for _, step := range def.Spec.Steps {
		_, _ = fmt.Fprintf(osStdout, "Step %s: %q\n", step.Name, step.Command)
	}
	_, _ = fmt.Fprintln(osStdout, "Add --json for every setting.")
	return 0
}

func cmdSandboxJobSavedSet(args []string) int {
	fs := newFlagSet("sandbox job definition set", flag.ContinueOnError)
	file := fs.String("file", "", "versioned sandbox job JSON definition")
	name, code, ok := parseSavedJobArgs(fs, args, "usage: gregale sandbox job definition set <name> --file PATH")
	if !ok {
		return code
	}
	if *file == "" {
		return printErr("Invalid sandbox job definition", errors.New("give a path with --file"))
	}
	definition, err := readSandboxJobDefinition(*file)
	if err != nil {
		return printErr("Invalid sandbox job definition", err)
	}
	if definition.Source != "" {
		return printErr("Invalid sandbox job definition", errors.New("remove source: a saved definition gets its source when it runs"))
	}
	if prob := definition.ValidateDefinition(); prob != nil {
		return printErr("Invalid sandbox job definition", prob)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	def, err := client.PutSandboxJobDefinition(context.Background(), name, definition.CreateSandboxJobRequest)
	if err != nil {
		return printErr("Could not save the sandbox job definition", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(def))
	}
	_, _ = fmt.Fprintf(osStdout, "Saved %s revision %d\n", def.Name, def.Revision)
	return 0
}

func cmdSandboxJobSavedRun(args []string) int {
	const usage = "usage: gregale sandbox job definition run <name> [--repo OWNER/REPO [--ref REF] | --snapshot ID] [--revision N] [--check] [--detach] [--key KEY]"
	fs := newFlagSet("sandbox job definition run", flag.ContinueOnError)
	var req api.SandboxJobDefinitionRun
	fs.StringVar(&req.Repository, "repo", "", "connected GitHub repository")
	fs.StringVar(&req.Ref, "ref", "", "branch, tag or commit")
	fs.Int64Var(&req.InstallationID, "install-id", 0, "GitHub App installation ID")
	fs.StringVar(&req.SnapshotID, "snapshot", "", "use an existing workspace snapshot")
	fs.IntVar(&req.Revision, "revision", 0, "saved revision (default the active one)")
	check := fs.Bool("check", false, "validate the job without starting it")
	detach := fs.Bool("detach", false, "return the job ID immediately")
	key := fs.String("key", "", "idempotency key to reuse on submission retry")
	name, code, ok := parseSavedJobArgs(fs, args, usage, "check", "detach")
	if !ok {
		return code
	}
	if (req.Repository == "") == (req.SnapshotID == "") {
		return printErr("Invalid sandbox job source", errors.New("give exactly one of --repo and --snapshot"))
	}
	if *key == "" {
		*key = uuid.NewString()
	}
	if !api.ValidSandboxJobKey(*key) {
		return printErr("Invalid job key", errors.New("give up to 128 printable ASCII characters without spaces"))
	}
	client, err := authedClientWithDeployTimeout(api.SandboxSourceUploadTimeout)
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *check {
		result, err := client.CheckSandboxJobDefinition(ctx, name, req)
		if err != nil {
			return printErr("Sandbox job check failed", err)
		}
		return printSandboxJobCheck(result, "")
	}
	job, err := client.RunSandboxJobDefinition(ctx, name, *key, req)
	return completeSandboxJobSubmission(ctx, client, job, *key, *detach, nil, err)
}

func cmdSandboxJobSavedDelete(args []string) int {
	fs := newFlagSet("sandbox job definition delete", flag.ContinueOnError)
	name, code, ok := parseSavedJobArgs(fs, args, "usage: gregale sandbox job definition delete <name>")
	if !ok {
		return code
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.DeleteSandboxJobDefinition(context.Background(), name); err != nil {
		return printErr("Could not delete the sandbox job definition", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]string{"name": name, "status": "deleted"}))
	}
	_, _ = fmt.Fprintf(osStdout, "Deleted %s and its revisions\n", name)
	return 0
}

// cmdSandboxJobTrigger manages what starts a saved definition on GitHub
// events (ADR-20261223224611).
func cmdSandboxJobTrigger(args []string) int {
	const usage = "usage: gregale sandbox job trigger get <definition> | set <definition> --repo OWNER/REPO [--base BRANCH]... [--push BRANCH]... [--schedule CRON --schedule-branch BRANCH [--timezone ZONE]] [--no-pull-requests] [--merge-result] [--no-failure-email] [--allow-secrets] [--paths PATTERN]... [--paths-ignore PATTERN]... [--matrix NAME=VALUE,VALUE]... [--workflow NAME] [--install-id ID] | delete <definition>"
	if len(args) == 0 || sandboxJobHelp(args) {
		PrintUsage(os.Stdout, usage, "sandbox-jobs")
		return 0
	}
	action := args[0]
	if action != "get" && action != "set" && action != "delete" {
		PrintUsage(os.Stderr, usage, "sandbox-jobs")
		return 1
	}
	fs := newFlagSet("sandbox job trigger "+action, flag.ContinueOnError)
	var trigger api.SandboxJobTrigger
	var schedule api.SandboxJobSchedule
	var bases, pushes, matrix, paths, ignored stringList
	if action == "set" {
		fs.StringVar(&trigger.Repository, "repo", "", "connected GitHub repository")
		fs.Int64Var(&trigger.InstallationID, "install-id", 0, "GitHub App installation ID")
		fs.Var(&bases, "base", "run only for pull requests into this branch (repeatable; default every branch)")
		fs.Var(&pushes, "push", "also run on pushes to this branch (repeatable)")
		fs.BoolVar(&trigger.SkipPullRequests, "no-pull-requests", false, "do not run on pull requests")
		fs.BoolVar(&trigger.MergeResult, "merge-result", false, "test pull requests as merged into their base branch")
		fs.BoolVar(&trigger.SkipFailureEmail, "no-failure-email", false, "send no email when a push branch or the schedule starts to fail")
		fs.BoolVar(&trigger.AllowSecrets, "allow-secrets", false, "give the job's secrets to its runs; needs --no-pull-requests, and whoever can push to the branches can read them")
		fs.Var(&paths, "paths", "run only when a pull request or push changes a file that matches, such as 'web/**' (repeatable)")
		fs.Var(&ignored, "paths-ignore", "do not count changes to files that match, such as '**/*.md' (repeatable)")
		fs.StringVar(&trigger.Workflow, "workflow", "", "run this stored workflow of sandbox stages instead of the definition alone")
		fs.Var(&matrix, "matrix", "run one job per value of this environment variable, as NAME=VALUE,VALUE (repeatable for every combination)")
		fs.StringVar(&schedule.Cron, "schedule", "", "also run at these times, as a cron expression")
		fs.StringVar(&schedule.Branch, "schedule-branch", "", "branch that the schedule tests")
		fs.StringVar(&schedule.Timezone, "timezone", "", "IANA timezone of the schedule (default UTC)")
	}
	name, code, ok := parseSavedJobArgs(fs, args[1:], usage)
	if !ok {
		return code
	}
	trigger.BaseBranches, trigger.PushBranches = bases, pushes
	if len(paths)+len(ignored) > 0 {
		trigger.Changes = &api.SandboxChanges{Include: paths, Exclude: ignored}
	}
	if schedule != (api.SandboxJobSchedule{}) {
		trigger.Schedule = &schedule
	}
	if action == "set" {
		var prob *api.Problem
		if trigger.Matrix, prob = parseJobMatrix(matrix); prob != nil {
			return printErr("Invalid trigger", prob)
		}
		if prob := trigger.Validate(); prob != nil {
			return printErr("Invalid trigger", prob)
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	var result api.SandboxJobTriggerResult
	switch action {
	case "delete":
		if err := client.DeleteSandboxJobTrigger(ctx, name); err != nil {
			return printErr("Could not delete the trigger", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(map[string]string{"name": name, "status": "deleted"}))
		}
		_, _ = fmt.Fprintf(osStdout, "%s no longer runs on its own\n", name)
		return 0
	case "set":
		result, err = client.PutSandboxJobTrigger(ctx, name, trigger)
	default:
		result.SandboxJobTrigger, err = client.GetSandboxJobTrigger(ctx, name)
	}
	if err != nil {
		return printErr("Could not "+action+" the trigger", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	trigger = result.SandboxJobTrigger
	if !trigger.SkipPullRequests {
		into := "any branch"
		if len(trigger.BaseBranches) > 0 {
			into = strings.Join(trigger.BaseBranches, ", ")
		}
		_, _ = fmt.Fprintf(osStdout, "%s runs on pull requests in %s into %s\nGitHub Check: Gregale / %s\n", name, trigger.Repository, into, name)
		if trigger.MergeResult {
			_, _ = fmt.Fprintln(osStdout, "It tests each pull request as merged into its base branch")
		}
	}
	if len(trigger.PushBranches) > 0 {
		_, _ = fmt.Fprintf(osStdout, "%s runs on pushes in %s to %s\nGitHub Check: Gregale / %s (push)\n", name, trigger.Repository, strings.Join(trigger.PushBranches, ", "), name)
	}
	if c := trigger.Changes; c != nil {
		files := "any file"
		if len(c.Include) > 0 {
			files = strings.Join(c.Include, ", ")
		}
		if len(c.Exclude) > 0 {
			files += " except " + strings.Join(c.Exclude, ", ")
		}
		_, _ = fmt.Fprintf(osStdout, "Pull requests and pushes run it only when they change %s; otherwise the Check passes\n", files)
	}
	printJobSchedule(name, trigger)
	if trigger.SkipFailureEmail {
		_, _ = fmt.Fprintln(osStdout, "It sends no email when it starts to fail")
	}
	if trigger.AllowSecrets {
		_, _ = fmt.Fprintln(osStdout, "Its runs get the definition's secrets. Whoever can push to these branches can read them, so protect the branches in GitHub")
		if len(result.UnprotectedBranches) > 0 {
			PrintWarn(osStderr, "GitHub does not protect %s. Everyone who can write to %s can read the secrets.", strings.Join(result.UnprotectedBranches, ", "), trigger.Repository)
		}
		if len(result.UncheckedBranches) > 0 {
			PrintWarn(osStderr, "Could not check whether GitHub protects %s.", strings.Join(result.UncheckedBranches, ", "))
		}
	}
	if trigger.Workflow != "" {
		_, _ = fmt.Fprintf(osStdout, "Each run starts the pipeline %s, and its Check name adds \"pipeline %s\"\n", trigger.Workflow, trigger.Workflow)
	}
	if combinations := trigger.Matrix.Combinations(); len(trigger.Matrix) > 0 {
		_, _ = fmt.Fprintf(osStdout, "Each run starts %d jobs, with a Check for each: %s\n", len(combinations), strings.Join(combinations, " | "))
	}
	return 0
}

func parseJobMatrix(flags []string) (api.SandboxJobMatrix, *api.Problem) {
	if len(flags) == 0 {
		return nil, nil
	}
	out := api.SandboxJobMatrix{}
	for _, raw := range flags {
		name, values, ok := strings.Cut(raw, "=")
		if _, repeated := out[name]; !ok || repeated {
			return nil, api.ErrValidation("--matrix takes NAME=VALUE,VALUE, once per name")
		}
		out[name] = strings.Split(values, ",")
	}
	return out, nil
}

func printJobSchedule(name string, trigger api.SandboxJobTrigger) {
	s := trigger.Schedule
	if s == nil {
		return
	}
	_, _ = fmt.Fprintf(osStdout, "%s runs on %s in %s at %q (%s)\nGitHub Check: Gregale / %s (schedule)\n", name, s.Branch, trigger.Repository, s.Cron, s.Timezone, name)
	if s.NextRunAt != nil {
		_, _ = fmt.Fprintf(osStdout, "Next run: %s\n", s.NextRunAt.UTC().Format(time.RFC3339))
	}
	if s.LastError != "" {
		_, _ = fmt.Fprintf(osStdout, "The last due run has not started: %s\n", s.LastError)
	}
}
