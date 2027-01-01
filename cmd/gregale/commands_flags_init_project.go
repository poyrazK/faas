// adr: 20261114150000 — the first flag of an app that has no project yet.
package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/onebox-faas/faas/pkg/api"
)

// flagInitProject is where `flag init` puts the flag, and what it did to get
// there. Most apps are deployed on their own, and only a project has flags.
type flagInitProject struct {
	Slug    string
	App     string
	Created bool
	Moved   bool
	// Linked reports that commands in this checkout find the project without
	// --project.
	Linked bool
}

// flagInitTarget returns the project of the checkout's app, or of app when it
// is set. An app on its own is moved into a project with the app's name,
// created when needed, once the person confirms. ownApp says the checkout named
// the app, so the checkout may be linked to its project. A non-zero result is
// the exit code.
func flagInitTarget(ctx context.Context, client *Client, app, environment string, yes, ownApp bool) (flagInitProject, int) {
	target := flagInitProject{App: app}
	current, err := client.GetApp(ctx, app)
	if err != nil {
		return target, printErr("Could not read app "+app, err)
	}
	if current.ProjectID != "" {
		target.Slug, err = projectSlugByID(ctx, client, current.ProjectID)
		if err != nil {
			return target, printErr("Could not find the app's project", err)
		}
		target.Linked = linkFlagInitProject(target, ownApp)
		return target, 0
	}
	if environment != "production" {
		return target, printErr("Flag not created", fmt.Errorf("app %s is in no project, and a new project has only the production environment; leave --environment out", app))
	}
	target.Slug = app
	if !api.ValidProjectSlug(app) {
		return target, printErr("Flag not created", fmt.Errorf("app name %q cannot be a project name; run %s project create SLUG, %s project add-app SLUG %s, then this command with --project SLUG", app, recoveryCLI(), recoveryCLI(), app))
	}
	_, err = client.GetProject(ctx, target.Slug)
	exists := err == nil
	if err != nil && !isNotFound(err) {
		return target, printErr("Could not read project "+target.Slug, err)
	}
	if !yes {
		if code := confirmYesNo(flagInitQuestion(target, exists), "--yes", "moving the app into a project"); code != 0 {
			return target, code
		}
	}
	if !exists {
		if _, err := client.CreateProject(ctx, api.CreateProjectRequest{Slug: target.Slug}); err != nil {
			return target, printErr("Could not create the project", err)
		}
		target.Created = true
	}
	if _, err := client.AddAppToProject(ctx, target.Slug, api.AddProjectAppRequest{App: app}); err != nil {
		code := printErr("Could not move the app into the project", err)
		if target.Created && !jsonOutput {
			_, _ = fmt.Fprintf(osStderr, "  Project %s was created and is empty. Run this command again, or delete it: %s project rm %s --yes\n", target.Slug, recoveryCLI(), target.Slug)
		}
		return target, code
	}
	target.Moved = true
	target.Linked = linkFlagInitProject(target, ownApp)
	return target, 0
}

func flagInitQuestion(target flagInitProject, exists bool) string {
	action := fmt.Sprintf("Create project %s and move app %s into it?", target.Slug, target.App)
	if exists {
		action = fmt.Sprintf("Move app %s into your existing project %s?", target.App, target.Slug)
	}
	return "Flags belong to a project, and this app has none. " + action +
		" It keeps running with the same URL, domains, secrets and deployments; a move cannot be undone yet."
}

func projectSlugByID(ctx context.Context, client *Client, id string) (string, error) {
	projects, err := client.ListProjects(ctx)
	if err != nil {
		return "", fmt.Errorf("list projects: %w", err)
	}
	for _, p := range projects {
		if p.ID == id {
			return p.Slug, nil
		}
	}
	return "", errors.New("the app is in a project this account cannot list; pass --project")
}

// linkFlagInitProject makes the checkout's link to the app name its project
// too, so later commands need no --project. A link to another app or project
// stays as it is, and only the checkout's own app adds a missing link.
func linkFlagInitProject(target flagInitProject, ownApp bool) bool {
	link, path, err := findProjectContext(".")
	root := ""
	switch {
	case err == nil && link.App == target.App && link.Project == "":
		root = filepath.Dir(filepath.Dir(path))
	case err == nil:
		return link.Project == target.Slug
	case !ownApp || !errors.Is(err, errProjectContextNotFound):
		return false
	default:
		if root, err = projectContextRoot("."); err != nil {
			return false
		}
	}
	if _, err := saveProjectContext(root, localProjectContext{Version: projectContextVersion, Project: target.Slug, App: target.App}); err != nil {
		return false
	}
	_ = ensureProjectContextIgnored(root)
	return true
}
