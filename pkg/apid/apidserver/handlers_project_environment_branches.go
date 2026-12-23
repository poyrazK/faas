package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state"
)

// Environment branches (ADR-20261031193635). Creating a branch copies the
// parent's configuration in one transaction and publishes the parent's built
// artifacts as branch deployments. Nothing boots: schedd activates each
// deployment without a VM and its first request cold boots.

func (s *server) environmentBranchesEnabled() bool {
	return s.runtimeBool(runtimeConfigEnvironmentBranches, false)
}

func environmentBranchesUnavailable() *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeEnvironmentBranchUnavailable,
		"Environment branches are unavailable", "environment branches are not enabled on this platform")
}

// POST /v1/projects/{slug}/environments/{environment}/branches
func (s *server) createProjectEnvironmentBranch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.environmentBranchesEnabled() {
		api.WriteProblem(w, environmentBranchesUnavailable())
		return
	}
	store, ok := s.store.(state.ProjectEnvironmentBranchStore)
	if !ok || s.notif == nil {
		api.WriteProblem(w, api.ErrCapacity("environment branches are unavailable"))
		return
	}
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return
	}
	parent := r.PathValue("environment")
	if problem := s.environmentBranchParentProblem(r, acct, project, parent); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	var req api.CreateProjectEnvironmentBranchRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid request body", "the body must be a JSON environment branch request"))
		return
	}
	if !api.ValidProjectEnvironmentSlug(req.Slug) || req.Slug == "production" || req.Slug == parent {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid environment branch",
			"slug must be a valid environment slug that differs from production and the parent"))
		return
	}
	ttl, problem := api.MustLimitsFor(acct.Plan).EnvironmentBranchTTL(req.TTL)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	egress := req.Egress
	if egress == "" {
		egress = api.EnvironmentBranchEgressLive
	}
	if problem := s.environmentBranchEgressProblem(egress, req.PrivateNetworks); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	// An agent's budget pays for the branch's warm instances; the charge
	// stands only once the branch exists (#7140).
	commitBudget, answered := s.chargeEnvironmentClone(w, r, acct, project, parent, true)
	if answered {
		return
	}
	response, problem := s.branchProjectEnvironment(r.Context(), store, acct, project, environmentBranchSpec{
		parent: parent, slug: req.Slug, ttl: ttl, egress: egress, privateNetworks: req.PrivateNetworks,
	})
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	commitBudget()
	writeJSON(w, http.StatusCreated, response)
}

// environmentBranchSpec is what a branch is made from: by a create, or by a
// reset that makes the branch again with its settings.
type environmentBranchSpec struct {
	parent, slug, egress, privateNetworks string
	ttl                                   time.Duration
	// pullRequest marks a branch githubd asked for (ADR-20261113121342).
	pullRequest int
}

// branchProjectEnvironment creates a branch and publishes its workloads. A
// branch whose workloads cannot be published is deleted again.
func (s *server) branchProjectEnvironment(ctx context.Context, store state.ProjectEnvironmentBranchStore, acct state.Account, project state.Project, spec environmentBranchSpec) (api.ProjectEnvironmentResponse, *api.Problem) {
	limits := api.MustLimitsFor(acct.Plan)
	env, branch, _, err := store.CreateProjectEnvironmentBranch(ctx, state.ProjectEnvironmentBranchCreate{
		AccountID: acct.ID, ProjectID: project.ID, ParentSlug: spec.parent, Slug: spec.slug,
		BranchPointLag: environmentBranchPointLag,
		ExpiresAt:      time.Now().UTC().Add(spec.ttl), EgressMode: spec.egress, PrivateNetworks: spec.privateNetworks,
		PullRequestNumber: spec.pullRequest,
		MaxDepth:          api.EnvironmentBranchMaxDepth, MaxBranches: limits.EnvironmentBranches,
		ContainedObjects: s.environmentBranchContainedObjectsEnabled, RefuseManagedData: !limits.EnvironmentBranchDataAllowed,
		OmitCrons: !limits.EnvironmentBranchCronsAllowed,
	}, limits)
	if err != nil {
		return api.ProjectEnvironmentResponse{}, s.environmentBranchCreateProblem(ctx, acct, project, spec.parent, spec.slug, limits, err)
	}
	workloads, err := s.publishEnvironmentBranchWorkloads(ctx, store, acct, project, branch)
	if err != nil {
		if s.log != nil {
			s.log.Error("environment branch workloads could not be published", "project_id", project.ID, "environment", branch.Slug, "err", err)
		}
		if cleanupErr := store.DeleteProjectEnvironmentBranch(context.WithoutCancel(ctx), acct.ID, project.ID, branch.Slug); cleanupErr != nil && s.log != nil {
			s.log.Error("environment branch compensation failed; the expiry sweep will retire it", "project_id", project.ID, "environment", branch.Slug, "err", cleanupErr)
		}
		return api.ProjectEnvironmentResponse{}, api.ErrCapacity("could not publish the branch's workloads; the branch was not created")
	}
	if branch.DataState == state.EnvironmentBranchDataPending {
		s.wakeEnvironmentBranchData()
	}
	s.audit.Emit(ctx, "project.environment.branched", &acct.ID, map[string]any{
		"project_id": project.ID, "project_slug": project.Slug, "environment_id": env.ID, "environment_slug": env.Slug,
		"parent_slug": branch.ParentSlug, "expires_at": branch.ExpiresAt.Format(time.RFC3339), "workloads": len(workloads),
	})
	response := projectEnvironmentResponse(env)
	response.Branch = environmentBranchResponse(branch)
	response.Branch.Workloads = workloads
	return response, nil
}

// environmentBranchParentProblem refuses a company-project member who may
// not branch the parent: a protected parent needs the approve action
// (projectaccess.BranchParent). A missing parent is left to the create, which
// reports it.
func (s *server) environmentBranchParentProblem(r *http.Request, acct state.Account, project state.Project, parent string) *api.Problem {
	return s.protectedEnvironmentChangeProblem(r, acct, project.ID, parent, "branch a protected project environment")
}

// protectedEnvironmentChangeProblem refuses a company-project member who may
// not make a change that a protected environment reserves for approvers
// (projectaccess.ProtectedEnvironmentChange). A missing environment is left to
// the operation, which reports it.
func (s *server) protectedEnvironmentChangeProblem(r *http.Request, acct state.Account, projectID, environment, what string) *api.Problem {
	if _, shared := projectaccess.From(r.Context()); !shared {
		return nil
	}
	env, err := s.store.ProjectEnvironmentBySlug(r.Context(), acct.ID, projectID, environment)
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	if err != nil {
		return api.ErrCapacity("could not load project environment")
	}
	return projectaccess.ProtectedEnvironmentChange(r, env, what)
}

// publishEnvironmentBranchWorkloads creates one branch deployment per parent
// workload and hands each to schedd's prime, which activates it without a
// boot. A lost notification is recovered by schedd's prime recovery, which
// re-primes deployments left in snapshotting.
func (s *server) publishEnvironmentBranchWorkloads(ctx context.Context, store state.ProjectEnvironmentBranchStore, acct state.Account, project state.Project, branch state.ProjectEnvironmentBranch) ([]api.ProjectEnvironmentBranchWorkload, error) {
	parents, err := store.ProjectEnvironmentBranchWorkloads(ctx, acct.ID, project.ID, branch.Slug)
	if err != nil {
		return nil, err
	}
	workloads := make([]api.ProjectEnvironmentBranchWorkload, 0, len(parents))
	for _, parent := range parents {
		d, err := store.CreateDeploymentForEnvironmentBranch(ctx, acct.ID, project.ID, branch.Slug, parent.AppID)
		if err != nil {
			return nil, fmt.Errorf("branch workload %q: %w", parent.WorkloadSlug, err)
		}
		// With data pending, the branch data reconciler primes the deployment
		// once the database copies exist.
		if branch.DataState == state.EnvironmentBranchDataReady {
			payload, err := json.Marshal(map[string]string{"app_id": d.AppID, "deployment_id": d.ID})
			if err != nil {
				return nil, err
			}
			if err := s.notif.Notify(ctx, db.NotifySnapshotPrime, string(payload)); err != nil && s.log != nil {
				s.log.Warn("environment branch activation notification failed; prime recovery will retry", "deployment_id", d.ID, "err", err)
			}
		}
		workload := api.ProjectEnvironmentBranchWorkload{
			Workload: parent.WorkloadSlug, DeploymentID: d.ID, SourceDeployment: parent.SourceDeploymentID, Status: string(d.Status),
		}
		workload.URL, workload.EnvironmentURL = environmentBranchWorkloadURLs(branch, parent.AppID)
		workloads = append(workloads, workload)
	}
	return workloads, nil
}

// environmentBranchWorkloadURLs returns a branch workload's stable URL,
// built from the branch's slot so a reset keeps it, and the URL of this
// incarnation, built from its environment ID. A branch made before slots has
// only the environment URL.
func environmentBranchWorkloadURLs(branch state.ProjectEnvironmentBranch, appID string) (url, environmentURL string) {
	environmentURL = projectEnvironmentWorkloadURL(branch.EnvironmentID, appID)
	if branch.SlotID == "" {
		return environmentURL, ""
	}
	return projectEnvironmentWorkloadURL(branch.SlotID, appID), environmentURL
}

func (s *server) environmentBranchCreateProblem(ctx context.Context, acct state.Account, project state.Project, parent, slug string, limits api.Limits, err error) *api.Problem {
	var managed *state.ProjectEnvironmentCloneManagedBindingsError
	var quota *state.ProjectEnvironmentCloneQuotaError
	var crons *state.CronQuotaError
	switch {
	case errors.Is(err, state.ErrProjectEnvironmentBranchContainedObjects):
		return api.NewProblem(http.StatusConflict, api.CodeEnvironmentBranchContainedObjects,
			"Contained environment branch cannot use object storage",
			"the parent environment binds object storage, and the bridge object relay contained branches reach their buckets through is switched off. Create the branch with live egress.")
	case errors.As(err, &managed) && !limits.EnvironmentBranchDataAllowed:
		return api.ErrPlanEnvironmentBranchData(limits, parent)
	case errors.As(err, &managed):
		return api.NewProblem(http.StatusConflict, api.CodeEnvironmentBranchManagedData,
			"Environment branch cannot copy the parent's managed data",
			fmt.Sprintf("the parent environment binds %d managed secret(s) that environment branches cannot copy", managed.ManagedSecretCount))
	case errors.As(err, &quota):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Environment branch exceeds a configuration quota",
			fmt.Sprintf("workload %s would hold %d %s; the plan allows %d", quota.WorkloadSlug, quota.Observed, quota.Resource, quota.Limit))
	case errors.As(err, &crons):
		return api.NewProblem(http.StatusForbidden, api.CodePlanCronQuota, "Environment branch exceeds the cron limit",
			fmt.Sprintf("a branch copies its parent's crons, which would make %d in the %s; the %s plan allows %d", crons.Observed, crons.Scope, limits.Plan, crons.Limit)).
			WithLimit(int64(crons.Limit), int64(crons.Observed))
	case errors.Is(err, state.ErrProjectEnvironmentBranchLimit):
		observed := limits.EnvironmentBranches
		if store, ok := s.store.(state.ProjectEnvironmentBranchStore); ok {
			if listed, listErr := store.ListProjectEnvironmentBranches(ctx, acct.ID, project.ID); listErr == nil && len(listed) > observed {
				observed = len(listed)
			}
		}
		return api.ErrPlanEnvironmentBranches(limits, observed)
	case errors.Is(err, state.ErrProjectEnvironmentBranchDepth):
		return api.NewProblem(http.StatusConflict, api.CodeEnvironmentBranchDepth, "Environment branch is too deep",
			fmt.Sprintf("a branch of a branch may go %d levels deep", api.EnvironmentBranchMaxDepth))
	case errors.Is(err, state.ErrInvalidArgument):
		return api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid environment branch", "the branch request is invalid")
	case errors.Is(err, state.ErrNotFound):
		return projectEnvironmentNotFound(project.Slug, parent)
	case errors.Is(err, state.ErrConflict):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Environment already exists",
			"environment "+slug+" already exists or is reserved in project "+project.Slug)
	default:
		if s.log != nil {
			s.log.Error("environment branch create failed", "project_id", project.ID, "parent", parent, "slug", slug, "err", err)
		}
		return api.ErrCapacity("could not create the environment branch")
	}
}

// GET /v1/projects/{slug}/environments/{environment}/branches lists the
// direct branches of an environment.
func (s *server) listProjectEnvironmentBranches(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.environmentBranchesEnabled() {
		api.WriteProblem(w, environmentBranchesUnavailable())
		return
	}
	store, ok := s.store.(state.ProjectEnvironmentBranchStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("environment branches are unavailable"))
		return
	}
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return
	}
	parent := r.PathValue("environment")
	if _, err := s.store.ProjectEnvironmentBySlug(r.Context(), acct.ID, project.ID, parent); err != nil {
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, projectEnvironmentNotFound(project.Slug, parent))
		} else {
			api.WriteProblem(w, api.ErrCapacity("could not load project environment"))
		}
		return
	}
	branches, err := store.ListProjectEnvironmentBranches(r.Context(), acct.ID, project.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list environment branches"))
		return
	}
	out := api.ProjectEnvironmentBranchListResponse{Branches: []api.ProjectEnvironmentBranchSummary{}}
	for _, b := range branches {
		if b.ParentSlug != parent {
			continue
		}
		out.Branches = append(out.Branches, api.ProjectEnvironmentBranchSummary{
			Slug: b.Slug, Parent: b.ParentSlug, BranchPoint: b.BranchPoint.Format(time.RFC3339Nano),
			ExpiresAt: b.ExpiresAt.Format(time.RFC3339Nano), Egress: b.EgressMode, PrivateNetworks: b.PrivateNetworks, Depth: b.Depth,
			Data: b.DataState, DataError: b.DataError, CreatedAt: b.CreatedAt.Format(time.RFC3339Nano),
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func environmentBranchResponse(b state.ProjectEnvironmentBranch) *api.ProjectEnvironmentBranchResponse {
	return &api.ProjectEnvironmentBranchResponse{
		Parent: b.ParentSlug, BranchPoint: b.BranchPoint.Format(time.RFC3339Nano),
		ExpiresAt: b.ExpiresAt.Format(time.RFC3339Nano), Egress: b.EgressMode, PrivateNetworks: b.PrivateNetworks, Depth: b.Depth,
		Data: b.DataState, DataError: b.DataError,
	}
}

// deleteProjectEnvironmentBranch retires a branch's deployments and deletes
// it. It reports whether the environment was a branch at all, so the
// ordinary delete handles everything else.
func (s *server) deleteProjectEnvironmentBranch(w http.ResponseWriter, r *http.Request, acct state.Account, project state.Project, environment state.ProjectEnvironment) bool {
	store, ok := s.store.(state.ProjectEnvironmentBranchStore)
	if !ok {
		return false
	}
	branch, err := store.ProjectEnvironmentBranchBySlug(r.Context(), acct.ID, project.ID, environment.Slug)
	if errors.Is(err, state.ErrNotFound) {
		return false
	} else if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not load project environment"))
		return true
	}
	if err := store.DeleteProjectEnvironmentBranch(r.Context(), acct.ID, project.ID, environment.Slug); err != nil {
		switch {
		case errors.Is(err, state.ErrProjectEnvironmentBranchChildren):
			api.WriteProblem(w, environmentHasBranchesProblem(environment.Slug))
		case errors.Is(err, state.ErrNotFound):
			api.WriteProblem(w, projectEnvironmentNotFound(project.Slug, environment.Slug))
		case errors.Is(err, state.ErrEnvironmentInvocationWorkBusy):
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, "environment_work_busy",
				"Environment work is running", "wait for running work to finish or for expired claims to be released before deleting the environment"))
		case errors.Is(err, state.ErrConflict):
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict,
				"Environment branch cannot be deleted", "the branch is protected or changed while it was being deleted"))
		default:
			if s.log != nil {
				s.log.Error("environment branch delete failed", "project_id", project.ID, "environment", environment.Slug, "err", err)
			}
			api.WriteProblem(w, api.ErrCapacity("could not delete the environment branch"))
		}
		return true
	}
	s.freeDeletedEnvironmentBranch(context.WithoutCancel(r.Context()), branch)
	s.audit.Emit(r.Context(), "project.environment.deleted", &acct.ID, map[string]any{
		"project_id": project.ID, "project_slug": project.Slug,
		"environment_id": environment.ID, "environment_slug": environment.Slug, "branch": true,
	})
	w.WriteHeader(http.StatusNoContent)
	return true
}

func environmentHasBranchesProblem(slug string) *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeEnvironmentBranchHasBranches, "Environment has branches",
		"delete the branches of "+slug+" before deleting it")
}

// environmentBranchEgressProblem admits live egress, contained egress once
// the operator gate is on (slice 6a), and simulated egress once rehearsal
// containment and simulation are on too (slice 6b): its twins rehearse
// through them.
func (s *server) environmentBranchEgressProblem(egress, privateNetworks string) *api.Problem {
	switch {
	case privateNetworks != "" && privateNetworks != api.EnvironmentBranchPrivateNetworksOff && privateNetworks != api.EnvironmentBranchPrivateNetworksJoin:
		return api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid environment branch private networks",
			"private_networks must be off or join")
	case privateNetworks == api.EnvironmentBranchPrivateNetworksJoin && egress != api.EnvironmentBranchEgressLive:
		return api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid environment branch private networks",
			"only a live branch can join private networks; a "+egress+" branch reaches only its own branch's services")
	case egress == api.EnvironmentBranchEgressLive:
		return nil
	case egress != api.EnvironmentBranchEgressContained && egress != api.EnvironmentBranchEgressSimulated:
		return api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid environment branch egress",
			"egress must be live, contained or simulated")
	case !s.environmentBranchContainmentEnabled:
		return api.NewProblem(http.StatusConflict, api.CodeEnvironmentBranchUnavailable, "Contained environment branches are unavailable",
			egress+" egress is not enabled on this platform; create the branch with live egress")
	case egress == api.EnvironmentBranchEgressSimulated && (!s.rehearsalNetworkEnabled || !s.rehearsalSimulationEnabled):
		return api.NewProblem(http.StatusConflict, api.CodeEnvironmentBranchUnavailable, "Simulated environment branches are unavailable",
			"simulated egress needs rehearsal containment and action simulation, which are not enabled on this platform")
	}
	return nil
}
