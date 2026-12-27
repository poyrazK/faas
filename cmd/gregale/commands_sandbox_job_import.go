package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/actionsimport"
	"github.com/onebox-faas/faas/pkg/api"
)

const sandboxJobImportMaxBytes = 1 << 20

type sandboxJobImport struct {
	File     string   `json:"file"`
	Commands []string `json:"commands"`
	actionsimport.Result
}

// cmdSandboxJobImport converts a GitHub Actions job into a job file
// (ADR-20261223224611). It sends nothing: the person reviews the file and the
// notes, and then saves the job with the printed commands.
func cmdSandboxJobImport(args []string) int {
	const usage = "usage: gregale sandbox job definition import <name> --file WORKFLOW [--job ID] [--repo OWNER/REPO] [--out PATH]"
	flags := newFlagSet("sandbox job definition import", flag.ContinueOnError)
	file := flags.String("file", "", "GitHub Actions workflow file")
	job := flags.String("job", "", "job to convert (default the only one)")
	repo := flags.String("repo", "", "GitHub repository for the printed trigger command")
	out := flags.String("out", "sandbox-job.json", "new job file to write")
	name, code, ok := parseSavedJobArgs(flags, args, usage)
	if !ok {
		return code
	}
	if *file == "" {
		return printErr("Could not import the workflow", errors.New("give a GitHub Actions workflow with --file"))
	}
	if *repo != "" {
		if prob := (api.SandboxCheckoutRequest{Repository: *repo}).Validate(); prob != nil {
			return printErr("Invalid repository", prob)
		}
	}
	info, err := os.Stat(*file)
	if err == nil && info.Size() > sandboxJobImportMaxBytes {
		err = fmt.Errorf("the file is larger than %d bytes", sandboxJobImportMaxBytes)
	}
	var raw []byte
	if err == nil {
		raw, err = os.ReadFile(*file)
	}
	if err != nil {
		return printErr("Could not read the workflow", err)
	}
	result, err := actionsimport.Convert(raw, *job)
	if err != nil {
		return printErr("Could not import the workflow", err)
	}
	definition := sandboxJobDefinition{Version: 1, CreateSandboxJobRequest: result.Spec}
	if prob := definition.ValidateDefinition(); prob != nil {
		return printErr("The converted job is not a valid sandbox job", prob)
	}
	if err := writeSandboxJobFile(*out, definition); err != nil {
		return printErr("Could not write the job file", err)
	}
	imported := sandboxJobImport{File: *out, Commands: sandboxJobImportCommands(name, *repo, *out, result), Result: result}
	if jsonOutput {
		return jsonOut(writeJSON(imported))
	}
	printSandboxJobImport(imported)
	return 0
}

// writeSandboxJobFile never replaces a file: it may hold a person's edits.
func writeSandboxJobFile(path string, definition sandboxJobDefinition) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s exists already: choose another path with --out", path)
	}
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(file)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	return errors.Join(encoder.Encode(definition), file.Close())
}

func sandboxJobImportCommands(name, repo, out string, result actionsimport.Result) []string {
	if repo == "" {
		repo = "OWNER/REPO"
	}
	job := []string{"gregale", "sandbox", "job"}
	commands := []string{shellArgs(slices.Concat(job, []string{"definition", "set", name, "--file", out}))}
	// Only a trigger sets the matrix variables that the steps may need.
	if result.Trigger == nil || len(result.Trigger.Matrix) == 0 {
		commands = append(commands, shellArgs(slices.Concat(job, []string{"definition", "run", name, "--repo", repo})))
	}
	if result.Trigger != nil {
		commands = append(commands, shellArgs(slices.Concat(job, []string{"trigger", "set", name, "--repo", repo}, sandboxJobTriggerFlags(*result.Trigger))))
	}
	return commands
}

// sandboxJobTriggerFlags writes a trigger as the flags of "trigger set".
func sandboxJobTriggerFlags(t api.SandboxJobTrigger) []string {
	var flags []string
	repeat := func(name string, values []string) {
		for _, value := range values {
			flags = append(flags, name, value)
		}
	}
	repeat("--base", t.BaseBranches)
	repeat("--push", t.PushBranches)
	if t.SkipPullRequests {
		flags = append(flags, "--no-pull-requests")
	}
	if t.MergeResult {
		flags = append(flags, "--merge-result")
	}
	if t.Changes != nil {
		repeat("--paths", t.Changes.Include)
		repeat("--paths-ignore", t.Changes.Exclude)
	}
	for _, name := range sortedMatrixNames(t.Matrix) {
		flags = append(flags, "--matrix", name+"="+strings.Join(t.Matrix[name], ","))
	}
	if s := t.Schedule; s != nil {
		flags = append(flags, "--schedule", s.Cron, "--schedule-branch", s.Branch)
		if s.Timezone != "" {
			flags = append(flags, "--timezone", s.Timezone)
		}
	}
	return flags
}

func sortedMatrixNames(matrix api.SandboxJobMatrix) []string {
	names := make([]string, 0, len(matrix))
	for name := range matrix {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func printSandboxJobImport(r sandboxJobImport) {
	_, _ = fmt.Fprintf(osStdout, "Wrote %s from the job %s. Steps: %d\n", r.File, r.Job, len(r.Spec.Steps))
	if len(r.Notes) > 0 {
		_, _ = fmt.Fprintln(osStdout, "\nCheck these, because they do not carry over as they are:")
		for _, note := range r.Notes {
			_, _ = fmt.Fprintf(osStdout, "- %s\n", note)
		}
	}
	_, _ = fmt.Fprintln(osStdout, "\nThen save the job and set what starts it:")
	for _, command := range r.Commands {
		_, _ = fmt.Fprintf(osStdout, "  %s\n", command)
	}
}
