package apidserver

import (
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/projectapps"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

const RuntimeConfigProjectAddAppManaged = runtimeConfigProjectAddAppManaged

// ResolveProjectAdoptions runs a project scan's adoption step.
// sent is whether the client sent the adopt field; repo links the project to
// a repository.
func ResolveProjectAdoptions(project, environment, repo string, atomic, adopt, sent bool, workloads []reposcan.Workload, apps []state.App, accountID string) ([]string, *api.Problem) {
	req := &scanPlanRequest{ProjectSlug: project, Environment: environment, RepoFullName: repo, Adopt: adopt, AdoptSet: sent}
	if atomic {
		req.SafeRelease = &api.ProjectSafeRelease{}
	}
	adoptions, problem := resolveProjectAdoptions(req, workloads, apps, accountID, "", map[string]string{})
	return projectapps.AdoptedServices(adoptions), problem
}
