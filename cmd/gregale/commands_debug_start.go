package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

const debugIncidentStartSchema = "gregale.debug.incident-start/v1"

type debugIncidentStartReceipt struct {
	debugIncidentStatus
	IncidentDir string `json:"incident_dir"`
}

func cmdDebugStart(args []string) int {
	fs := newFlagSet("debug start", flag.ContinueOnError)
	app := fs.String("app", "", appSlugFlagUsage)
	environment := fs.String("environment", "", "registered environment for automatic capture")
	wait := fs.Duration("wait", 0, "maximum time to wait for automatic capture evidence")
	flagArgs, positional := normalizeDebugFlagArgs(args, map[string]bool{"app": true, "environment": true, "wait": true})
	if err := fs.Parse(flagArgs); err != nil {
		return 1
	}
	if *wait < 0 {
		return printErr("Invalid wait duration", errors.New("--wait must be zero or a positive duration"))
	}
	positional, err := mergeAppFlag(positional, *app, 1)
	if err != nil {
		return printErr("Invalid app", err)
	}
	if len(positional) > 1 {
		return printErr("Invalid incident start options", errors.New("choose one app with --app SLUG or a single app slug"))
	}
	slug, scope, err := resolveDebugAppScope(positional, *environment)
	if err != nil {
		return printErr("Could not resolve debug target", err)
	}
	root, err := os.Getwd()
	if err != nil {
		return printErr("Could not resolve the current directory", err)
	}
	path, err := os.MkdirTemp(root, "gregale-incident-")
	if err != nil {
		return printErr("Could not create incident directory", err)
	}
	saved := false
	defer func() {
		if !saved {
			_ = os.Remove(path) // Remove only the empty directory from a failed capture.
		}
	}()
	destination, err := newDebugBundleOutput("", path)
	if err != nil {
		return printErr("Could not prepare incident directory", err)
	}
	defer destination.close()
	return exportScopedIncident(slug, scope, "", destination, mcpmanagement.RouteFindingWindow{}, true, "auto", "", *wait, func() int {
		saved = true
		status, err := destination.dir.status()
		if err != nil {
			return printErr("Incident saved but status is unavailable", fmt.Errorf("%q: %w", path, err))
		}
		if jsonOutput {
			status.SchemaVersion = debugIncidentStartSchema
			return jsonOut(writeJSON(debugIncidentStartReceipt{debugIncidentStatus: status, IncidentDir: path}))
		}
		if _, err := fmt.Fprintf(osStdout, "Saved incident to %q.\n%s", path, renderDebugIncidentStatus(status)); err != nil {
			return printErr("Could not write incident result", err)
		}
		return 0
	})
}
