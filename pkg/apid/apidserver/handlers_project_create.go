package apidserver

import (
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
