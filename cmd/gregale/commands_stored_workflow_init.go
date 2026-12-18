package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/onebox-faas/faas/pkg/storedworkflowtemplates"
)

func cmdStoredWorkflowsInit(args []string) int {
	fs := newFlagSet("workflow stored init", flag.ContinueOnError)
	template := fs.String("template", "", "starter name")
	destination := fs.String("path", "", "new directory (defaults to the template name)")
	list := fs.Bool("list", false, "list stored workflow starters without creating files")
	if err := fs.Parse(args); err != nil || rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	if *list {
		if *template != "" || *destination != "" {
			return printErr("Invalid stored workflow init options", fmt.Errorf("--list cannot be combined with --template or --path"))
		}
		return listStoredWorkflowStarters()
	}
	if strings.TrimSpace(*template) == "" {
		PrintUsage(os.Stderr, "usage: gregale workflow stored init --template <name> [--path <new-directory>] | --list", "stored-workflows")
		return 1
	}
	if *destination == "" {
		*destination = *template
	}
	absolute, err := filepath.Abs(*destination)
	if err != nil {
		return printErr("Invalid destination", err)
	}
	files, err := storedworkflowtemplates.Materialize(*template, absolute)
	if err != nil {
		return printErr("Could not create stored workflow starter (available: "+strings.Join(storedworkflowtemplates.Names, ", ")+")", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(struct {
			Template string   `json:"template"`
			Path     string   `json:"path"`
			Files    []string `json:"files"`
		}{*template, absolute, files}))
	}
	PrintProgress(osStdout, "Created %s in %s", *template, absolute)
	PrintProgress(osStdout, "Read README.md for handler and integration setup, then simulate with the supplied sample files before publishing.")
	return 0
}

// listStoredWorkflowStarters prints each starter with how its run begins, so
// the ones that react to platform events (event gregale.*) stand out.
func listStoredWorkflowStarters() int {
	type starter struct {
		Name    string `json:"name"`
		Trigger string `json:"trigger"`
	}
	starters := make([]starter, 0, len(storedworkflowtemplates.Names))
	width := 0
	for _, name := range storedworkflowtemplates.Names {
		trigger, err := storedworkflowtemplates.Trigger(name)
		if err != nil {
			return printErr("Could not list stored workflow templates", err)
		}
		starters = append(starters, starter{name, trigger})
		width = max(width, len(name))
	}
	if jsonOutput {
		return jsonOut(writeJSON(struct {
			Templates []string  `json:"templates"`
			Starters  []starter `json:"starters"`
		}{storedworkflowtemplates.Names, starters}))
	}
	for _, s := range starters {
		if _, err := fmt.Fprintf(osStdout, "%-*s  %s\n", width, s.Name, s.Trigger); err != nil {
			return printErr("Could not list stored workflow templates", err)
		}
	}
	return 0
}
