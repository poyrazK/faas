package apidserver

import (
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/projectapps"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

// ResolveProjectAdoptions runs a project scan's adoption step.
func ResolveProjectAdoptions(project, environment string, atomic, adopt bool, workloads []reposcan.Workload, apps []state.App, accountID string) ([]string, *api.Problem) {
	req := &scanPlanRequest{ProjectSlug: project, Environment: environment, Adopt: adopt}
	if atomic {
		req.SafeRelease = &api.ProjectSafeRelease{}
	}
	adoptions, problem := resolveProjectAdoptions(req, workloads, apps, accountID, "", map[string]string{})
	return projectapps.AdoptedServices(adoptions), problem
}
