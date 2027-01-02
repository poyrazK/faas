// adr: 20261231200000 — a project without a deploy.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/onebox-faas/faas/pkg/api"
)

const projectCreateUsage = "usage: gregale project create SLUG"

// cmdProjectsCreate creates an empty project with a production environment:
// for analytics or flags of a site served elsewhere, or to configure a
// project before its first deploy.
func cmdProjectsCreate(args []string) int {
	fs := newFlagSet("projects-create", flag.ContinueOnError)
	positional, err := parseInterleaved(fs, args)
	if err != nil || len(positional) != 1 {
		PrintUsage(os.Stderr, projectCreateUsage, "projects")
		return 1
	}
	slug := positional[0]
	if !api.ValidProjectSlug(slug) {
		return printErr("Invalid project slug", fmt.Errorf("%q does not match the project slug contract", slug))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	project, err := client.CreateProject(context.Background(), api.CreateProjectRequest{Slug: slug})
	if err != nil {
		return printErr("Could not create the project", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(project))
	}
	PrintOK(osStdout, "Created project %s with a production environment", project.Slug)
	_, _ = fmt.Fprintf(osStdout, "  Use it in this directory: gregale link %s\n", project.Slug)
	_, _ = fmt.Fprintf(osStdout, "  Count visitors of a website: gregale insight setup --project %s --origin https://YOUR_SITE\n", project.Slug)
	return 0
}
