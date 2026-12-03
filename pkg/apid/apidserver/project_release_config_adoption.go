package apidserver

import (
	"net/http"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) fillProjectReleaseConfigAdoption(r *http.Request, acct state.Account, project state.Project, diff api.ProjectReleaseActivationDiff, filter api.ProjectReleaseChangeKind, page *api.ProjectReleaseChangeTimeline) {
	if filter != api.ProjectReleaseChangeConfig && !slices.ContainsFunc(page.Items, func(item api.ProjectReleaseChangeEvent) bool { return item.Config != nil }) {
		return
	}
	page.RuntimeConfigAdoption = &api.ProjectReleaseConfigAdoption{
		Status: api.ProjectReleaseConfigAdoptionUnavailable, Workloads: []api.ProjectReleaseConfigAdoptionWorkload{},
	}
	reader, ok := s.store.(state.ProjectReleaseConfigAdoptionReader)
	if !ok {
		return
	}
	observation, err := reader.ProjectReleaseConfigAdoption(r.Context(), acct.ID, project.ID, diff.Environment, diff.Activation.ReleaseID)
	if err != nil {
		logCustomerFailure(s.log, "read release runtime configuration adoption", err)
		return
	}
	page.RuntimeConfigAdoption = &observation
}
