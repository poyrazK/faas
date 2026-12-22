package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

// Environment branch lifecycle (ADR-20261031193635, amended 2026-11-12): a
// branch reports its state, moves its expiry, and is made again from its
// parent. The path names the branch itself:
// /v1/projects/{slug}/environments/{environment}/branch.

// environmentBranchTarget loads the branch the path names. It writes the
// problem and reports false when there is none.
func (s *server) environmentBranchTarget(w http.ResponseWriter, r *http.Request, acct state.Account) (state.ProjectEnvironmentBranchStore, state.Project, state.ProjectEnvironmentBranch, bool) {
	if !s.environmentBranchesEnabled() {
		api.WriteProblem(w, environmentBranchesUnavailable())
		return nil, state.Project{}, state.ProjectEnvironmentBranch{}, false
	}
	store, ok := s.store.(state.ProjectEnvironmentBranchStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("environment branches are unavailable"))
		return nil, state.Project{}, state.ProjectEnvironmentBranch{}, false
	}
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return nil, state.Project{}, state.ProjectEnvironmentBranch{}, false
	}
	slug := r.PathValue("environment")
	branch, err := store.ProjectEnvironmentBranchBySlug(r.Context(), acct.ID, project.ID, slug)
	switch {
	case errors.Is(err, state.ErrProjectEnvironmentNotBranch):
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not an environment branch",
			"environment "+slug+" in project "+project.Slug+" is not a branch"))
		return nil, state.Project{}, state.ProjectEnvironmentBranch{}, false
	case errors.Is(err, state.ErrNotFound):
		api.WriteProblem(w, projectEnvironmentNotFound(project.Slug, slug))
		return nil, state.Project{}, state.ProjectEnvironmentBranch{}, false
	case err != nil:
		api.WriteProblem(w, api.ErrCapacity("could not load the environment branch"))
		return nil, state.Project{}, state.ProjectEnvironmentBranch{}, false
	}
	return store, project, branch, true
}

// GET /v1/projects/{slug}/environments/{environment}/branch
func (s *server) getProjectEnvironmentBranch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, project, branch, ok := s.environmentBranchTarget(w, r, acct)
	if !ok {
		return
	}
	ctx := r.Context()
	env, err := s.store.ProjectEnvironmentBySlug(ctx, acct.ID, project.ID, branch.Slug)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not load the environment branch"))
		return
	}
	response := projectEnvironmentResponse(env)
	response.Branch = environmentBranchResponse(branch)
	response.Branch.CreatedAt = branch.CreatedAt.Format(time.RFC3339Nano)
	if response.Branch.Databases, err = s.environmentBranchDatabases(ctx, branch); err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list the branch's database copies"))
		return
	}
	if response.Branch.Buckets, err = s.environmentBranchBuckets(ctx, branch); err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list the branch's buckets"))
		return
	}
	if response.Branch.Workloads, err = s.environmentBranchWorkloadStatus(ctx, store, acct, project, branch); err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list the branch's workloads"))
		return
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *server) environmentBranchDatabases(ctx context.Context, branch state.ProjectEnvironmentBranch) ([]api.ProjectEnvironmentBranchDatabase, error) {
	data, ok := s.store.(state.ProjectEnvironmentBranchDataStore)
	if !ok {
		return nil, nil
	}
	rows, err := data.ListProjectEnvironmentBranchDatabases(ctx, branch.EnvironmentID)
	if err != nil {
		return nil, err
	}
	out := make([]api.ProjectEnvironmentBranchDatabase, 0, len(rows))
	for _, row := range rows {
		out = append(out, api.ProjectEnvironmentBranchDatabase{SourceDatabaseID: row.SourceDatabaseID, Name: row.CopyName, CopyDatabaseID: row.CopyDatabaseID})
	}
	return out, nil
}

// environmentBranchBuckets lists the overlay buckets the branch owns and how
// each reads its parent bucket.
func (s *server) environmentBranchBuckets(ctx context.Context, branch state.ProjectEnvironmentBranch) ([]api.ProjectEnvironmentBranchBucket, error) {
	buckets, ok := s.store.(state.ProjectEnvironmentBranchBucketStore)
	overlays, overlaid := s.store.(state.ObjectBucketOverlayStore)
	if !ok || !overlaid {
		return nil, nil
	}
	rows, err := buckets.ListProjectEnvironmentBranchBuckets(ctx, branch.EnvironmentID)
	if err != nil {
		return nil, err
	}
	out := make([]api.ProjectEnvironmentBranchBucket, 0, len(rows))
	for _, row := range rows {
		b := api.ProjectEnvironmentBranchBucket{SourceBucketID: row.SourceBucketID, CopyBucketID: row.CopyBucketID}
		if row.CopyBucketID != "" {
			overlay, err := overlays.ObjectBucketOverlay(ctx, row.CopyBucketID)
			switch {
			case err == nil:
				b.Name, b.Consistency = overlay.Source.Name, overlay.Consistency
				if overlay.Consistency == state.ObjectBucketOverlayAsOf {
					b.AsOf = overlay.AsOf.UTC().Format(time.RFC3339Nano)
				}
			case !errors.Is(err, state.ErrNotFound):
				return nil, err
			}
		}
		out = append(out, b)
	}
	return out, nil
}

// environmentBranchWorkloadStatus lists the branch's workloads: each one the
// parent serves, with its URL in the branch and its deployment there. A
// workload with no live deployment in the branch reports its newest branch
// deployment instead: starting while it activates, its failure, or that it
// has not gone live within api.EnvironmentBranchActivationStall.
func (s *server) environmentBranchWorkloadStatus(ctx context.Context, store state.ProjectEnvironmentBranchStore, acct state.Account, project state.Project, branch state.ProjectEnvironmentBranch) ([]api.ProjectEnvironmentBranchWorkload, error) {
	parents, err := store.ProjectEnvironmentBranchWorkloads(ctx, acct.ID, project.ID, branch.Slug)
	if err != nil {
		return nil, err
	}
	out := make([]api.ProjectEnvironmentBranchWorkload, 0, len(parents))
	for _, parent := range parents {
		workload := api.ProjectEnvironmentBranchWorkload{Workload: parent.WorkloadSlug, Status: "starting"}
		workload.URL, workload.EnvironmentURL = environmentBranchWorkloadURLs(branch, parent.AppID)
		live, err := s.store.LiveDeploymentForScope(ctx, parent.AppID, branch.Slug)
		switch {
		case err == nil:
			workload.DeploymentID, workload.Status = live.ID, string(live.Status)
		case !errors.Is(err, state.ErrNotFound):
			return nil, err
		default:
			if err := s.describeUnservedEnvironmentBranchWorkload(ctx, branch, parent.AppID, &workload, time.Now()); err != nil {
				return nil, err
			}
		}
		out = append(out, workload)
	}
	return out, nil
}

// POST /v1/projects/{slug}/environments/{environment}/branch/extend
func (s *server) extendProjectEnvironmentBranch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	_, project, branch, ok := s.environmentBranchTarget(w, r, acct)
	if !ok {
		return
	}
	extender, ok := s.store.(state.ProjectEnvironmentBranchExtender)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("environment branches cannot be extended"))
		return
	}
	var req api.ExtendProjectEnvironmentBranchRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid request body", "the body must be a JSON environment branch extend request"))
		return
	}
	ttl, problem := api.MustLimitsFor(acct.Plan).EnvironmentBranchTTL(req.TTL)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if branch.DataState == state.EnvironmentBranchDataPending {
		api.WriteProblem(w, environmentBranchDataPending(branch.Slug))
		return
	}
	ctx := r.Context()
	extended, problem := s.moveEnvironmentBranchExpiry(ctx, extender, acct, project, branch, time.Now().UTC().Add(ttl).Truncate(time.Second), req.TTL == "")
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	env, err := s.store.ProjectEnvironmentBySlug(ctx, acct.ID, project.ID, branch.Slug)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not load the environment branch"))
		return
	}
	response := projectEnvironmentResponse(env)
	response.Branch = environmentBranchResponse(extended)
	response.Branch.CreatedAt = extended.CreatedAt.Format(time.RFC3339Nano)
	writeJSON(w, http.StatusOK, response)
}

// moveEnvironmentBranchExpiry moves a branch's expiry, and its database
// copies' first, to expiresAt. A move past the branch's longest lifetime is
// refused, or with clamp moved to the end of that lifetime instead.
func (s *server) moveEnvironmentBranchExpiry(ctx context.Context, extender state.ProjectEnvironmentBranchExtender, acct state.Account, project state.Project, branch state.ProjectEnvironmentBranch, expiresAt time.Time, clamp bool) (state.ProjectEnvironmentBranch, *api.Problem) {
	copies, err := s.environmentBranchDatabases(ctx, branch)
	if err != nil {
		return state.ProjectEnvironmentBranch{}, api.ErrCapacity("could not list the branch's database copies")
	}
	limits := api.MustLimitsFor(acct.Plan)
	if clamp {
		expiresAt = environmentBranchLifetimeEnd(limits, branch, len(copies) > 0, expiresAt)
	}
	if problem := environmentBranchLifetimeProblem(limits, branch, len(copies) > 0, expiresAt); problem != nil {
		return state.ProjectEnvironmentBranch{}, problem
	}
	// The copies move first: a copy that ended before its branch would take
	// the branch's database away while it still serves.
	for _, copy := range copies {
		if problem := s.moveEnvironmentBranchCopyExpiry(ctx, acct, branch, copy, expiresAt); problem != nil {
			return state.ProjectEnvironmentBranch{}, problem
		}
	}
	extended, err := extender.ExtendProjectEnvironmentBranch(ctx, acct.ID, project.ID, branch.Slug, expiresAt)
	switch {
	case errors.Is(err, state.ErrProjectEnvironmentBranchDataPending):
		return state.ProjectEnvironmentBranch{}, environmentBranchDataPending(branch.Slug)
	case err != nil:
		return state.ProjectEnvironmentBranch{}, api.ErrCapacity("could not extend the environment branch")
	}
	s.audit.Emit(ctx, "project.environment.branch_extended", &acct.ID, map[string]any{
		"project_id": project.ID, "environment_id": branch.EnvironmentID, "environment_slug": branch.Slug,
		"previous_expires_at": branch.ExpiresAt.Format(time.RFC3339), "expires_at": extended.ExpiresAt.Format(time.RFC3339),
		"database_copies": len(copies),
	})
	return extended, nil
}

// environmentBranchLifetimeEnd is expiresAt, or the end of the branch's
// longest lifetime when expiresAt is past it. A branch made on a larger plan
// may already expire later than that; its own expiry is then the end, so a
// move that shortens it is never clamped into the past.
func environmentBranchLifetimeEnd(limits api.Limits, branch state.ProjectEnvironmentBranch, hasCopies bool, expiresAt time.Time) time.Time {
	end := branch.CreatedAt.Add(limits.EnvironmentBranchLifetime(hasCopies)).Truncate(time.Second)
	if branch.ExpiresAt.After(end) {
		end = branch.ExpiresAt
	}
	if expiresAt.After(end) {
		return end
	}
	return expiresAt
}

func environmentBranchDataPending(slug string) *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeEnvironmentBranchDataPending, "Environment branch data is still being copied",
		"branch "+slug+" is still copying its parent's data; extend it once its data is ready")
}

// environmentBranchLifetimeProblem refuses an expiry past the branch's
// longest lifetime: the plan's maximum after its creation, or, with
// database copies, EnvironmentBranchWithDatabasesMaxLifetime, which keeps
// the copies in the plan's PostgreSQL branch allowance. A move that does not
// lengthen the branch is never refused.
func environmentBranchLifetimeProblem(limits api.Limits, branch state.ProjectEnvironmentBranch, hasCopies bool, expiresAt time.Time) *api.Problem {
	lifetime := limits.EnvironmentBranchLifetime(hasCopies)
	why := ""
	if hasCopies {
		why = " A branch with database copies lives at most 7 days, so its copies stay in the plan's PostgreSQL branch allowance."
	}
	limit := branch.CreatedAt.Add(lifetime)
	if !expiresAt.After(limit) || !expiresAt.After(branch.ExpiresAt) {
		return nil
	}
	return api.NewProblem(http.StatusConflict, api.CodeEnvironmentBranchLifetime, "Environment branch lifetime exceeded",
		fmt.Sprintf("branch %s was created at %s and may live until %s; the requested expiry is %s.%s",
			branch.Slug, branch.CreatedAt.Format(time.RFC3339), limit.Format(time.RFC3339), expiresAt.Format(time.RFC3339), why)).
		WithLimit(int64(lifetime/time.Second), int64(expiresAt.Sub(branch.CreatedAt)/time.Second)).
		WithHint("Reset the branch (`gregale environment branch <project> <branch> --reset`) to start a new lifetime.").
		WithDocs("https://gregale.dev/docs/environment-branches#status-extend-and-reset")
}

// moveEnvironmentBranchCopyExpiry ends a copy with its extended branch. A
// copy not yet made, or already being deleted, has nothing to move.
func (s *server) moveEnvironmentBranchCopyExpiry(ctx context.Context, acct state.Account, branch state.ProjectEnvironmentBranch, copy api.ProjectEnvironmentBranchDatabase, expiresAt time.Time) *api.Problem {
	if copy.CopyDatabaseID == "" {
		return nil
	}
	if s.managedPostgres == nil {
		return api.ErrCapacity("managed PostgreSQL is unavailable; the branch was not extended")
	}
	_, err := s.managedPostgres.MoveBranchExpiry(ctx, acct.ID, copy.CopyDatabaseID, expiresAt)
	switch {
	case err == nil, errors.Is(err, managedpostgres.ErrNotFound):
		return nil
	case errors.Is(err, managedpostgres.ErrConflict):
		// Deleted, or not ending on its own (a copy made before copies
		// carried a TTL): the branch's delete removes it either way.
		return nil
	case errors.Is(err, managedpostgres.ErrQuotaExceeded):
		if problem := environmentBranchLifetimeProblem(api.MustLimitsFor(acct.Plan), branch, true, expiresAt); problem != nil {
			return problem
		}
		return api.ErrCapacity("could not extend the branch's database copies; the branch was not extended")
	default:
		if s.log != nil {
			s.log.Error("environment branch copy expiry could not move", "environment_id", branch.EnvironmentID, "database_id", copy.CopyDatabaseID, "err", err)
		}
		return api.ErrCapacity("could not extend the branch's database copies; the branch was not extended")
	}
}

// POST /v1/projects/{slug}/environments/{environment}/branch/reset makes the
// branch again from its parent, with its settings and its lifetime: the
// branch is deleted (its deployments retired, its copies left to the
// reconciler) and created anew with the same slot, so its workloads keep
// their URLs. Work done in the branch is discarded.
func (s *server) resetProjectEnvironmentBranch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, project, branch, ok := s.environmentBranchTarget(w, r, acct)
	if !ok {
		return
	}
	if s.notif == nil {
		api.WriteProblem(w, api.ErrCapacity("environment branches are unavailable"))
		return
	}
	if problem := s.environmentBranchParentProblem(r, acct, project, branch.ParentSlug); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	// A pull request's branch stays its pull request's: githubd only uses a
	// branch with the PR's number, and its data follows the previews setting.
	spec := environmentBranchSpec{parent: branch.ParentSlug, slug: branch.Slug, egress: branch.EgressMode,
		privateNetworks: branch.PrivateNetworks, ttl: environmentBranchResetTTL(api.MustLimitsFor(acct.Plan), branch), pullRequest: branch.PullRequestNumber}
	if problem := s.environmentBranchEgressProblem(spec.egress, spec.privateNetworks); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	// The reset deletes the branch before it makes it again, so what the plan
	// cannot make again is refused while the old branch still exists.
	if problem := s.environmentBranchResetProblem(r.Context(), acct, project, branch.ParentSlug); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	// A reset makes a new branch, so an agent's budget pays for it as for a
	// create; a refused charge leaves the old branch in place.
	commitBudget, answered := s.chargeEnvironmentClone(w, r, acct, project, branch.ParentSlug, true)
	if answered {
		return
	}
	ctx := r.Context()
	// The branch is made again under the same slug, so the old one's
	// credentials leave its scope now rather than with the reconciler.
	if err := s.releaseEnvironmentBranchCredentialsForReset(ctx, branch); err != nil {
		if s.log != nil {
			s.log.Error("environment branch credentials could not be released for reset", "environment_id", branch.EnvironmentID, "err", err)
		}
		api.WriteProblem(w, api.ErrCapacity("could not release the branch's database and bucket credentials; the branch was not reset, try again"))
		return
	}
	if err := store.DeleteProjectEnvironmentBranch(ctx, acct.ID, project.ID, branch.Slug); err != nil {
		if errors.Is(err, state.ErrProjectEnvironmentBranchChildren) {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeEnvironmentBranchHasBranches, "Environment branch has branches",
				"branch "+branch.Slug+" has branches of its own; delete them before resetting it"))
			return
		}
		api.WriteProblem(w, api.ErrCapacity("could not reset the environment branch"))
		return
	}
	// Only now that the old branch is gone: a pull request branch's reset
	// starts from an empty database again. A purge that fails leaves the
	// database to the new branch and the sweep, so the reset goes on.
	if err := s.purgeEnvironmentBranchPreviewDatabases(ctx, branch); err != nil && s.log != nil {
		s.log.Warn("environment branch reset kept its empty databases", "environment_id", branch.EnvironmentID, "err", err)
	}
	response, problem := s.branchProjectEnvironment(ctx, store, acct, project, spec)
	if problem != nil {
		// The old branch is gone; say so, so the caller creates it again.
		problem.Detail = "branch " + branch.Slug + " was deleted but could not be made again: " + problem.Detail
		api.WriteProblem(w, problem)
		return
	}
	commitBudget()
	s.audit.Emit(ctx, "project.environment.branch_reset", &acct.ID, map[string]any{
		"project_id": project.ID, "environment_slug": branch.Slug, "parent_slug": branch.ParentSlug,
		"previous_environment_id": branch.EnvironmentID, "environment_id": response.ID,
	})
	writeJSON(w, http.StatusOK, response)
}

// environmentBranchResetProblem refuses a reset whose create would be refused
// once the old branch was gone: an account that moved to a smaller plan may
// hold more branches than it allows, or a parent whose data its branches
// cannot carry.
func (s *server) environmentBranchResetProblem(ctx context.Context, acct state.Account, project state.Project, parent string) *api.Problem {
	limits := api.MustLimitsFor(acct.Plan)
	if counter, ok := s.store.(state.ProjectEnvironmentBranchCounter); ok {
		count, err := counter.CountProjectEnvironmentBranches(ctx, acct.ID)
		if err != nil {
			return api.ErrCapacity("could not count the account's environment branches; the branch was not reset")
		}
		if count > limits.EnvironmentBranches {
			return api.ErrPlanEnvironmentBranches(limits, count)
		}
	}
	if limits.EnvironmentBranchDataAllowed {
		return nil
	}
	managed, err := s.environmentBindsManagedData(ctx, acct, project, parent)
	if err != nil {
		return api.ErrCapacity("could not read the parent environment; the branch was not reset")
	}
	if managed {
		return api.ErrPlanEnvironmentBranchData(limits, parent)
	}
	return nil
}

// environmentBindsManagedData reports whether a workload of the environment
// binds managed PostgreSQL or object storage, by the secrets the branch
// create counts. It does not need the bindings to be ready.
func (s *server) environmentBindsManagedData(ctx context.Context, acct state.Account, project state.Project, environment string) (bool, error) {
	apps, snapshot, err := s.captureProjectEnvironmentValues(ctx, acct, project, environment)
	if err != nil {
		return false, err
	}
	for _, app := range apps {
		secrets, err := s.store.ListAppSecretsInScope(ctx, acct.ID, app.ID, snapshot.ValueScopes[app.ID])
		if err != nil {
			return false, err
		}
		for _, secret := range secrets {
			if secret.ManagedPostgresBindingID != "" || secret.ManagedObjectStorageCredentialID != "" {
				return true, nil
			}
		}
	}
	return false, nil
}

// environmentBranchResetTTL is the lifetime a reset branch gets: the one it
// was created with, in whole seconds, inside the plan's TTL range.
func environmentBranchResetTTL(limits api.Limits, branch state.ProjectEnvironmentBranch) time.Duration {
	ttl := branch.ExpiresAt.Sub(branch.CreatedAt).Round(time.Second)
	return min(max(ttl, api.EnvironmentBranchMinTTL), limits.EnvironmentBranchLifetime(false))
}

// describeUnservedEnvironmentBranchWorkload fills in a workload with no live
// deployment from the branch's newest deployment of it. Activation only
// waits for the branch's data, so a deployment that has its data and is
// still not live after api.EnvironmentBranchActivationStall is reported
// rather than shown as starting forever.
func (s *server) describeUnservedEnvironmentBranchWorkload(ctx context.Context, branch state.ProjectEnvironmentBranch, appID string, workload *api.ProjectEnvironmentBranchWorkload, now time.Time) error {
	reader, ok := s.store.(interface {
		LatestDeploymentForScope(context.Context, string, string) (state.Deployment, error)
	})
	if !ok {
		return nil
	}
	latest, err := reader.LatestDeploymentForScope(ctx, appID, branch.Slug)
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if latest.CreatedAt.Before(branch.CreatedAt) {
		return nil // an earlier incarnation's deployment
	}
	workload.DeploymentID = latest.ID
	switch {
	case latest.Status == state.DeployFailed:
		workload.Status = string(latest.Status)
		workload.Error = latest.Error
		if workload.Error == "" {
			workload.Error = "the branch deployment failed"
		}
		if latest.ErrorCode != "" {
			workload.Error = latest.ErrorCode + ": " + workload.Error
		}
	case branch.DataState == state.EnvironmentBranchDataReady && now.Sub(latest.CreatedAt) > api.EnvironmentBranchActivationStall:
		workload.Error = fmt.Sprintf("the branch deployment has not gone live after %s (status %s); reset the branch to try again, or contact support if it persists",
			api.EnvironmentBranchActivationStall, latest.Status)
	}
	return nil
}
