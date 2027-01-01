package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	"github.com/onebox-faas/faas/pkg/state"
)

// createProject creates an empty project with its production environment
// (ADR-20261231200000). The first deploy into the slug reuses the row, as a
// second deploy does.
func (s *server) createProject(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.CreateProjectRequest
	if err := decodeJSON(r, &req); err != nil || !api.ValidProjectSlug(req.Slug) {
		api.WriteProblem(w, api.ErrValidation("slug must be 1 to 63 of a-z, 0-9 and -, starting and ending with a letter or digit"))
		return
	}
	projects, err := s.store.ListProjectsForAccount(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list projects"))
		return
	}
	for _, p := range projects {
		if p.Slug == req.Slug {
			api.WriteProblem(w, projectExists(req.Slug))
			return
		}
	}
	if len(projects) >= api.ProjectsMaxPerAccount {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "project_limit", "Project limit reached",
			"delete a project you no longer use, then try again").WithLimit(api.ProjectsMaxPerAccount, int64(len(projects))))
		return
	}
	project, err := s.store.CreateProject(r.Context(), state.Project{AccountID: acct.ID, OrgID: projectaccess.OrganizationID(r.Context()), Slug: req.Slug})
	if errors.Is(err, state.ErrConflict) {
		api.WriteProblem(w, projectExists(req.Slug))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not create project"))
		return
	}
	s.audit.Emit(r.Context(), "project.created", &acct.ID, map[string]any{"project_id": project.ID, "project": project.Slug})
	response, problem := s.projectResponse(r, acct, project)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeJSON(w, http.StatusCreated, response)
}

func projectExists(slug string) *api.Problem {
	return api.NewProblem(http.StatusConflict, "project_exists", "Project exists", fmt.Sprintf("a project named %s already exists", slug))
}

// bindFirstDeployRepository gives a project created empty the repository and
// branch of its first deploy, as an insert would have. A project that has a
// repository or apps keeps what it has (ADR-20261231200000).
func (s *server) bindFirstDeployRepository(ctx context.Context, existing, deploy state.Project) (state.Project, *api.Problem) {
	if deploy.RepoFullName == "" || existing.RepoFullName != "" || existing.InstallID != 0 {
		return existing, nil
	}
	apps, err := s.store.AppsForProject(ctx, existing.AccountID, existing.ID)
	if err != nil {
		return existing, api.ErrCapacity("could not read the project's services")
	}
	if len(apps) > 0 {
		return existing, nil
	}
	branch := deploy.ProductionBranch
	if branch == "" {
		branch = existing.ProductionBranch
	}
	bound, err := s.store.UpdateProjectBinding(ctx, existing.AccountID, existing.ID, deploy.RepoFullName, branch, deploy.InstallID)
	if errors.Is(err, state.ErrConflict) {
		owner, ok := s.projectOwningRepo(ctx, state.Project{AccountID: existing.AccountID, Slug: existing.Slug, RepoFullName: deploy.RepoFullName, InstallID: deploy.InstallID})
		if ok {
			return existing, repositoryHasProject(deploy.RepoFullName, owner.Slug)
		}
	}
	if err != nil {
		return existing, api.ErrCapacity("could not link the repository to the project")
	}
	return bound, nil
}

// repositoryHasProject: an account has one project per repository
// (projects_account_install_repo_uniq).
func repositoryHasProject(repo, slug string) *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeValidation, "Repository already has a project",
		fmt.Sprintf("%s is already deployed as project %q; deploy to it with --project-slug %s, or delete that project first", repo, slug, slug))
}
