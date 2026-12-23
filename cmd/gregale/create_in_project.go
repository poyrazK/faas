package main

import (
	"context"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
)

// createProjectID resolves `--project SLUG` for a command that creates its
// own app (`auth create`, `data-api create`) to the project's ID, which the
// app create request takes. An app made in a project is copied by the
// project's full environment clones (ADR-590); one made outside a project is
// not, and no command moves it into one later. Empty slug: no project.
func createProjectID(ctx context.Context, client *api.Client, slug string) (string, error) {
	if slug == "" {
		return "", nil
	}
	if !api.ValidProjectSlug(slug) {
		return "", fmt.Errorf("%q is not a project slug", slug)
	}
	project, err := client.GetProject(ctx, slug)
	if err != nil {
		return "", err
	}
	return project.ID, nil
}

// resumedAppInProject checks that a resumed app is in the project --project
// named. A resume never moves an app: an app outside the project is an error
// rather than a silent standalone app.
func resumedAppInProject(app api.AppResponse, projectSlug, projectID string) error {
	if projectID == "" || app.ProjectID == projectID {
		return nil
	}
	if app.ProjectID == "" {
		return fmt.Errorf("app %s is not in project %s, and resume does not move an app into a project; create a new app with --project instead", app.Slug, projectSlug)
	}
	return fmt.Errorf("app %s is in another project, not %s", app.Slug, projectSlug)
}
