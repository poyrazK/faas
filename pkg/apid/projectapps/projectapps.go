// Package projectapps holds apid's rules for moving a standalone app into a
// project (ADR-20261219113705, slice 1).
package projectapps

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Stable problem codes for refused moves.
const (
	CodeAlreadyInProject = "project_app_already_in_project"
	CodeNotMovable       = "project_app_not_movable"
	CodeScoped           = "project_app_has_scoped_deployments"
	CodeNameTaken        = "project_workload_name_taken"
	CodeManaged          = "project_app_managed"
	CodeOwnerMismatch    = "project_app_owner_mismatch"
)

// OwnerProblem refuses an app and a project with different owners: a
// project's workloads share its account and organization.
func OwnerProblem(app state.App, project state.Project) *api.Problem {
	if app.AccountID == project.AccountID && app.OrgID == project.OrgID {
		return nil
	}
	return api.NewProblem(http.StatusConflict, CodeOwnerMismatch, "App and project have different owners",
		fmt.Sprintf("app %s and project %s belong to different accounts or workspaces", app.Slug, project.Slug))
}

// Problem maps a store refusal to its API problem; nil for an error that is
// not a refusal.
func Problem(err error, app, project string) *api.Problem {
	var scoped *state.ProjectAppScopedError
	switch {
	case errors.As(err, &scoped):
		return api.NewProblem(http.StatusConflict, CodeScoped, "App has deployments outside production",
			fmt.Sprintf("app %s has deployments in %s; a project gives those environments their own stages, so stop serving them before the move",
				app, strings.Join(scoped.Scopes, ", ")))
	case errors.Is(err, state.ErrProjectAppAlreadyInProject):
		return api.NewProblem(http.StatusConflict, CodeAlreadyInProject, "App is already in a project",
			fmt.Sprintf("app %s is already a workload of a project", app))
	case errors.Is(err, state.ErrProjectAppNotMovable):
		return api.NewProblem(http.StatusUnprocessableEntity, CodeNotMovable, "App cannot join a project",
			fmt.Sprintf("app %s is a preview, sandbox, developer copy or function; only apps move into a project", app))
	case errors.Is(err, state.ErrProjectWorkloadNameTaken):
		return api.NewProblem(http.StatusConflict, CodeNameTaken, "Workload name taken",
			fmt.Sprintf("project %s already has a workload named %s", project, app))
	case errors.Is(err, state.ErrProjectAppManaged):
		return api.NewProblem(http.StatusConflict, CodeManaged, "Project manages its apps",
			fmt.Sprintf("project %s is linked to a repository or has published a release, so apps join it through its source or release workflow", project))
	case errors.Is(err, state.ErrNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", fmt.Sprintf("no app %s or project %s", app, project))
	}
	return nil
}
