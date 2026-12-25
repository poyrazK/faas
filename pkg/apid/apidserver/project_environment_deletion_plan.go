package apidserver

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// projectEnvironmentDeletionPlan names the databases and buckets a delete
// would remove. It uses the delete's own plan, so a preview cannot leave out
// what the delete then takes.
func (s *server) projectEnvironmentDeletionPlan(ctx context.Context, acct state.Account, project state.Project, environment state.ProjectEnvironment) (*api.ProjectEnvironmentDeletionPlan, *api.Problem) {
	out := &api.ProjectEnvironmentDeletionPlan{
		Databases: []api.ProjectEnvironmentDeletionResource{}, Buckets: []api.ProjectEnvironmentDeletionResource{},
	}
	if branches, ok := s.store.(state.ProjectEnvironmentBranchStore); ok {
		_, err := branches.ProjectEnvironmentBranchBySlug(ctx, acct.ID, project.ID, environment.Slug)
		if err == nil {
			out.BranchCopies = true
			return out, nil
		}
		if !errors.Is(err, state.ErrNotFound) {
			return nil, api.ErrCapacity("could not load project environment")
		}
	}
	plan, err := s.planProjectEnvironmentManagedResourceCleanup(ctx, acct, project, environment.Slug)
	if err != nil {
		s.logEnvironmentDeleteFailure(project.ID, environment.Slug, "preview managed resources", err)
		return nil, api.ErrCapacity("could not inspect environment resources")
	}
	seen := map[string]bool{}
	for _, item := range plan.postgres {
		if item.deleteDatabase && !seen[item.database.ID] {
			seen[item.database.ID] = true
			out.Databases = append(out.Databases, api.ProjectEnvironmentDeletionResource{ID: item.database.ID, Name: item.database.Name})
		}
	}
	names := make(map[string]string, len(plan.objectStorage))
	for _, item := range plan.objectStorage {
		names[item.bucket.ID] = item.bucket.Name
	}
	for _, item := range projectEnvironmentCleanupResources(plan).ObjectStorage {
		if item.DeleteBucket && !seen[item.BucketID] {
			seen[item.BucketID] = true
			out.Buckets = append(out.Buckets, api.ProjectEnvironmentDeletionResource{ID: item.BucketID, Name: names[item.BucketID]})
		}
	}
	return out, nil
}

// unprotectEnvironmentProblem lets only a person remove an environment's
// protection. Approvals already refuse automation credentials, and a key that
// could switch protection off would need no approval.
func (s *server) unprotectEnvironmentProblem(r *http.Request, acct state.Account, project state.Project, req api.UpdateProjectEnvironmentRequest) *api.Problem {
	if req.Protected == nil || *req.Protected {
		return nil
	}
	problem := humanApprovalProblem(r)
	if problem == nil {
		return nil
	}
	environment, err := s.store.ProjectEnvironmentBySlug(r.Context(), acct.ID, project.ID, r.PathValue("environment"))
	if errors.Is(err, state.ErrNotFound) {
		return nil // the update answers it
	}
	if err != nil {
		return api.ErrCapacity("could not load project environment")
	}
	if !environment.Protected {
		return nil
	}
	return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "A person must remove this protection",
		"environment protection is removed by a person signed in with MFA (the dashboard or `gregale login`), not by an API key, deploy token or agent key")
}
