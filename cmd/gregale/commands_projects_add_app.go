// adr: 20261219113705 — adopt standalone apps into projects, slice 1.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/onebox-faas/faas/pkg/api"
)

const projectAddAppUsage = "usage: gregale project add-app PROJECT APP [--stop-scopes] [--yes]"

// cmdProjectsAddApp moves a standalone app into a project in place. The app
// keeps its slug, URL, domains, secrets and deployments, and the project's
// full environment clones copy it from then on.
func cmdProjectsAddApp(args []string) int {
	flags, positional := splitArgsForFlags(args, "yes", "stop-scopes")
	fs := newFlagSet("projects-add-app", flag.ContinueOnError)
	yes := fs.Bool("yes", false, "confirm the move")
	stopScopes := fs.Bool("stop-scopes", false, "stop serving the app's non-production scopes and move it (their settings stay)")
	if err := fs.Parse(flags); err != nil || len(positional) != 2 {
		PrintUsage(os.Stderr, projectAddAppUsage, "projects")
		return 1
	}
	project, app := positional[0], positional[1]
	if !api.ValidProjectSlug(project) {
		return printErr("Invalid project slug", fmt.Errorf("%q does not match the project slug contract", project))
	}
	if !api.ValidAppSlug(app) {
		return printErr("Invalid app slug", fmt.Errorf("%q does not match the app slug contract", app))
	}
	if !*yes {
		question := fmt.Sprintf("Move app %s into project %s? It keeps its URL, domains, secrets and deployments; a move cannot be undone yet.", app, project)
		if *stopScopes {
			question = fmt.Sprintf("Stop serving app %s's non-production scopes (staging and the like; their settings stay) and move it into project %s? It keeps its production URL, domains, secrets and deployments; a move cannot be undone yet.", app, project)
		}
		if code := confirmYesNo(question, "--yes", "moving the app into the project"); code != 0 {
			return code
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	moved, err := client.AddAppToProject(context.Background(), project, api.AddProjectAppRequest{App: app, StopScopes: *stopScopes})
	if err != nil {
		return printErr("Could not move the app into the project", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(moved))
	}
	PrintOK(osStdout, "Moved %s into project %s", moved.Slug, project)
	_, _ = fmt.Fprintf(osStdout, "  Full clones of the project now copy it: gregale env create STAGE --from production --project %s --full\n", project)
	return 0
}
