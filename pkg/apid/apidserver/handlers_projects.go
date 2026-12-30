package apidserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	"github.com/onebox-faas/faas/pkg/apid/trafficproblem"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/reqbudget"
	"github.com/onebox-faas/faas/pkg/state"
)

// projectEnvironmentCloner is optional on the large state.Store interface so
// narrow test embedders and external adapters remain source-compatible.
type projectEnvironmentCloner interface {
	CloneProjectEnvironment(context.Context, state.ProjectEnvironmentClone, api.Limits) (state.ProjectEnvironment, state.ProjectEnvironmentCloneResult, error)
}

func (s *server) listProjects(w http.ResponseWriter, r *http.Request, acct state.Account) {
	projects, err := s.store.ListProjectsForAccount(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list projects"))
		return
	}
	out := make([]api.ProjectSummaryResponse, 0, len(projects))
	for _, project := range projects {
		visible, err := projectaccess.Visible(r.Context(), s.store, actorAccount(r, acct), projectaccess.Credential(r), project)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not filter project access"))
			return
		}
		if !visible {
			continue
		}
		apps, listErr := s.store.AppsForProject(r.Context(), acct.ID, project.ID)
		if listErr != nil {
			api.WriteProblem(w, api.ErrCapacity("could not list project workloads"))
			return
		}
		out = append(out, projectSummaryResponse(project, len(apps)))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) getProject(w http.ResponseWriter, r *http.Request, acct state.Account) {
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return
	}
	response, problem := s.projectResponse(r, acct, project)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if r.URL.Query().Get("include_rollback") == "true" {
		store, ok := s.store.(state.ProjectDeployRollbackStore)
		if !ok {
			api.WriteProblem(w, api.ErrCapacity("project deployment membership is unavailable"))
			return
		}
		batch, err := store.LatestProjectRollbackBatch(r.Context(), project.AccountID, project.ID)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not read project deployment membership"))
			return
		}
		response.RollbackBatch = batch
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *server) updateProject(w http.ResponseWriter, r *http.Request, acct state.Account) {
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return
	}
	var req api.UpdateProjectRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	if req.RepoFullName == nil && req.ProductionBranch == nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Empty update", "repo_full_name or production_branch is required"))
		return
	}

	// A company project's repository resolves through its organization's
	// installations only (ADR-20261110200000).
	installOwner, problem := s.projectInstallOwner(r.Context(), acct, project)
	if problem != nil && req.RepoFullName != nil && strings.TrimSpace(*req.RepoFullName) != "" {
		api.WriteProblem(w, problem)
		return
	}
	repo, branch, installID := project.RepoFullName, project.ProductionBranch, project.InstallID
	if req.ProductionBranch != nil {
		branch = strings.TrimSpace(*req.ProductionBranch)
		if !validProjectBranch(branch) {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid production branch", "production_branch must be a valid non-empty Git ref name"))
			return
		}
	}
	if req.RepoFullName != nil {
		repo = strings.TrimSpace(*req.RepoFullName)
		if repo == "" {
			installID = 0
		} else {
			if !validProjectRepoFullName(repo) {
				api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
					"Invalid repository", "repo_full_name must be owner/name"))
				return
			}
			if repo != project.RepoFullName || installID == 0 {
				resolved, problem := s.resolveRepositoryInstallation(r.Context(), installOwner, repo)
				if problem != nil {
					api.WriteProblem(w, problem)
					return
				}
				installID = resolved
			}
		}
	}

	updated, err := s.store.UpdateProjectBinding(r.Context(), project.AccountID, project.ID, repo, branch, installID)
	if err != nil {
		switch {
		case errors.Is(err, state.ErrNotFound):
			api.WriteProblem(w, projectNotFound(project.Slug))
		case errors.Is(err, state.ErrConflict):
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeValidation,
				"Repository already bound", "another project already uses this repository binding"))
		default:
			api.WriteProblem(w, api.ErrCapacity("could not update project"))
		}
		return
	}
	s.audit.Emit(r.Context(), "project.updated", &acct.ID, map[string]any{
		"project_id": updated.ID, "slug": updated.Slug,
		"repo_full_name": updated.RepoFullName, "production_branch": updated.ProductionBranch,
	})
	response, problem := s.projectResponse(r, acct, updated)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *server) previewDeleteProject(w http.ResponseWriter, r *http.Request, acct state.Account) {
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return
	}
	response, problem := s.projectResponse(r, acct, project)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	preview, problem := s.projectDeletePreview(r, acct, project, response)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *server) projectDeletePreview(r *http.Request, acct state.Account, project state.Project, response api.ProjectResponse) (api.ProjectDeletePreviewResponse, *api.Problem) {
	preview := api.ProjectDeletePreviewResponse{Project: response.ProjectSummaryResponse, Workloads: response.Workloads}
	apps, err := s.store.AppsForProject(r.Context(), acct.ID, project.ID)
	if err != nil {
		return api.ProjectDeletePreviewResponse{}, api.ErrCapacity("could not inspect project workloads")
	}
	for _, app := range apps {
		domains, domainErr := s.store.ListDomainsForApp(r.Context(), app.ID)
		env, envErr := s.store.ListAppEnv(r.Context(), acct.ID, app.ID)
		crons, cronErr := s.store.ListCronsForApp(r.Context(), app.ID)
		if domainErr != nil || envErr != nil || cronErr != nil {
			return api.ProjectDeletePreviewResponse{}, api.ErrCapacity("could not inspect project dependencies")
		}
		preview.DomainCount += len(domains)
		preview.EnvCount += len(env)
		preview.CronCount += len(crons)
	}
	return preview, nil
}

// projectStagesRemainProblem refuses deleting a project that still has stage
// environments. Deleting the project row cascades its environments without
// the managed-resource cleanup environment deletion runs, so stage databases,
// buckets and credentials would be left behind.
func (s *server) projectStagesRemainProblem(r *http.Request, acct state.Account, project state.Project) *api.Problem {
	environments, err := s.store.ListProjectEnvironments(r.Context(), acct.ID, project.ID)
	if err != nil {
		return api.ErrCapacity("could not inspect project environments")
	}
	var stages []string
	for _, environment := range environments {
		if !state.IsProductionScope(environment.Slug) {
			stages = append(stages, environment.Slug)
		}
	}
	if len(stages) > 0 {
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Project has stage environments",
			"delete its stage environments first, which removes their managed resources: "+strings.Join(stages, ", "))
	}
	// An unfinished full clone may hold restored databases before its target
	// environment exists; the cascade would orphan them.
	if clones, ok := s.store.(state.ProjectEnvironmentCloneActivityStore); ok {
		unfinished, err := clones.UnfinishedProjectEnvironmentClonesForProject(r.Context(), project.ID)
		if err != nil {
			return api.ErrCapacity("could not inspect project environment clones")
		}
		if unfinished > 0 {
			return api.NewProblem(http.StatusConflict, api.CodeConflict, "Project has a running environment clone",
				"wait until its full environment clones are ready or compensated, then delete their stages")
		}
	}
	return nil
}

func (s *server) projectDeleteProblem(project state.Project, err error) *api.Problem {
	switch {
	case errors.Is(err, state.ErrNotFound):
		return projectNotFound(project.Slug)
	case errors.Is(err, state.ErrProjectCloneRecordsRetained):
		s.log.Warn("apid: project delete blocked by environment clone records", "project_id", project.ID)
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Project deletion is blocked",
			"a finished environment clone still holds records of the managed data it copied; contact support to remove them")
	case errors.Is(err, state.ErrConflict):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Project deletion is blocked",
			"project resources changed; inspect its environments and running clones before deleting")
	default:
		s.log.Error("apid: delete project", "project_id", project.ID, "err", err)
		return api.ErrCapacity("could not delete project")
	}
}

func (s *server) deleteProject(w http.ResponseWriter, r *http.Request, acct state.Account) {
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return
	}
	if problem := s.projectStagesRemainProblem(r, acct, project); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if r.URL.Query().Get(projectDetachServicesParam) != "true" {
		if problem := s.projectServiceCallsProblem(r, acct, project); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	checked, ok := s.store.(state.CheckedProjectDeleteStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("guarded project deletion is unavailable"))
		return
	}
	if err := checked.DeleteProjectIfNoStages(r.Context(), acct.ID, project.ID); err != nil {
		api.WriteProblem(w, s.projectDeleteProblem(project, err))
		return
	}
	s.audit.Emit(r.Context(), "project.deleted", &acct.ID, map[string]any{
		"project_id": project.ID, "slug": project.Slug,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) loadProject(w http.ResponseWriter, r *http.Request, acct state.Account) (state.Project, bool) {
	slug := r.PathValue("slug")
	project, err := s.store.ProjectBySlug(r.Context(), acct.ID, slug)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, projectNotFound(slug))
		} else {
			api.WriteProblem(w, api.ErrCapacity("could not load project"))
		}
		return state.Project{}, false
	}
	return project, true
}

// projectWorkloadDependencies are the services an app's declared bindings
// name: its Compose depends_on within the project (ADR-20261026193018).
func projectWorkloadDependencies(app state.App) []string {
	var out []string
	for _, binding := range app.Manifest.ServiceBindings {
		if service := binding.Service; service != "" && !slices.Contains(out, service) {
			out = append(out, service)
		}
	}
	sort.Strings(out)
	return out
}

func (s *server) projectResponse(r *http.Request, acct state.Account, project state.Project) (api.ProjectResponse, *api.Problem) {
	apps, err := s.store.AppsForProject(r.Context(), acct.ID, project.ID)
	if err != nil {
		return api.ProjectResponse{}, api.ErrCapacity("could not list project workloads")
	}
	exclusions, err := s.store.LookupDeploymentScopeExclusions(r.Context(), acct.ID, project.ID)
	if err != nil {
		return api.ProjectResponse{}, api.ErrCapacity("could not list project exclusions")
	}
	response := api.ProjectResponse{
		ProjectSummaryResponse: projectSummaryResponse(project, len(apps)),
		Workloads:              make([]api.ProjectWorkloadResponse, 0, len(apps)),
		Exclusions:             make([]string, 0, len(exclusions)),
	}
	var latest time.Time
	for _, app := range apps {
		workload := api.ProjectWorkloadResponse{Slug: app.Slug, WorkloadName: app.WorkloadName, Status: string(app.Status),
			DependsOn: projectWorkloadDependencies(app)}
		deployment, deployErr := s.store.LatestDeployment(r.Context(), app.ID)
		if deployErr == nil {
			workload.DeploymentStatus = string(deployment.Status)
			workload.RolloutState = deployment.RolloutState
			if deployment.Status == state.DeployLive {
				workload.TrafficPercent = deployment.TrafficPercent
			}
			if deployment.BuildID != "" {
				if build, buildErr := s.store.BuildByID(r.Context(), deployment.BuildID); buildErr == nil {
					workload.BuildStatus = string(build.Status)
				}
			}
			if deployment.CreatedAt.After(latest) {
				latest = deployment.CreatedAt
				response.LastReconciliationStatus = workload.DeploymentStatus
				response.LastBuildStatus = workload.BuildStatus
			}
		} else if !errors.Is(deployErr, state.ErrNotFound) {
			return api.ProjectResponse{}, api.ErrCapacity("could not load project deployment status")
		}
		response.Workloads = append(response.Workloads, workload)
	}
	for _, exclusion := range exclusions {
		response.Exclusions = append(response.Exclusions, exclusion.Slug)
	}
	sort.Strings(response.Exclusions)
	return response, nil
}

func projectSummaryResponse(project state.Project, workloadCount int) api.ProjectSummaryResponse {
	return projectaccess.Summary(project, workloadCount)
}

func validProjectBranch(branch string) bool {
	if branch == "" || len(branch) > 255 || strings.HasPrefix(branch, "/") || strings.HasSuffix(branch, "/") || strings.Contains(branch, "..") {
		return false
	}
	// ContainsAny takes literal characters, not a regular-expression range.
	// Check controls explicitly so hyphenated branches remain valid.
	for _, r := range branch {
		if r <= 0x20 || r == 0x7f {
			return false
		}
	}
	return !strings.ContainsAny(branch, "~^:?*[\\")
}

func projectNotFound(slug string) *api.Problem {
	return api.NewProblem(http.StatusNotFound, api.CodeNotFound,
		"Project not found", "no project exists with slug "+slug)
}

func (s *server) listProjectEnvironments(w http.ResponseWriter, r *http.Request, acct state.Account) {
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return
	}
	environments, err := s.store.ListProjectEnvironments(r.Context(), acct.ID, project.ID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, projectNotFound(project.Slug))
		} else {
			api.WriteProblem(w, api.ErrCapacity("could not list project environments"))
		}
		return
	}
	out := make([]api.ProjectEnvironmentResponse, 0, len(environments))
	for _, environment := range environments {
		out = append(out, projectEnvironmentResponse(environment))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) getProjectEnvironment(w http.ResponseWriter, r *http.Request, acct state.Account) {
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return
	}
	environment, err := s.store.ProjectEnvironmentBySlug(r.Context(), acct.ID, project.ID, r.PathValue("environment"))
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, projectEnvironmentNotFound(project.Slug, r.PathValue("environment")))
		} else {
			api.WriteProblem(w, api.ErrCapacity("could not load project environment"))
		}
		return
	}
	response := projectEnvironmentResponse(environment)
	if r.URL.Query().Get("include") == "deletion" {
		plan, problem := s.projectEnvironmentDeletionPlan(r.Context(), acct, project, environment)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		response.Deletion = plan
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *server) createProjectEnvironment(w http.ResponseWriter, r *http.Request, acct state.Account) {
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return
	}
	req, problem := decodeCreateProjectEnvironmentRequest(r)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if problem := projectaccess.ValidateEnvironmentCreation(r, req); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if req.FromEnvironment != "" {
		if problem := s.protectedEnvironmentChangeProblem(r, acct, project.ID, req.FromEnvironment, "copy a protected project environment"); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	if limits := api.MustLimitsFor(acct.Plan); !limits.ProjectEnvironmentsAllowed {
		api.WriteProblem(w, api.ErrPlanProjectEnvironments(limits))
		return
	}
	if req.Full {
		api.WriteProblem(w, s.fullProjectEnvironmentCloneProblem(r, acct, project))
		return
	}
	commitBudget, answered := s.chargeEnvironmentClone(w, r, acct, project, req.FromEnvironment, false)
	if answered {
		return
	}
	if req.FromEnvironment != "" {
		// Copying databases and buckets outlasts the request budget, and
		// stopping halfway leaves copies to clean up.
		ctx, cancel := reqbudget.Detached(r.Context(), api.ProjectEnvironmentCreateTimeout)
		defer cancel()
		r = r.WithContext(ctx)
	}
	environment, clone, err := s.persistProjectEnvironment(r, acct, project, req)
	if err != nil {
		s.logEnvironmentCreateFailure(r.Context(), project.ID, req, err)
		writeCreateProjectEnvironmentError(w, project.Slug, req, acct, err)
		return
	}
	commitBudget()
	s.audit.Emit(r.Context(), "project.environment.created", &acct.ID, map[string]any{
		"project_id": project.ID, "project_slug": project.Slug,
		"environment_id": environment.ID, "environment_slug": environment.Slug,
		"protected": environment.Protected, "cloned_from": req.FromEnvironment,
		"variables_copied": clone.VariablesCopied, "secrets_copied": clone.SecretsCopied,
		"secret_references_copied": clone.SecretReferencesCopied,
		"project_secrets_copied":   clone.ProjectSecretsCopied,
		"bindings_copied":          clone.BindingsCopied, "routes_copied": clone.RoutesCopied, "policies_copied": clone.PoliciesCopied,
	})
	response := projectEnvironmentResponse(environment)
	if req.FromEnvironment != "" {
		response.ClonedFrom = req.FromEnvironment
		sharedResources := []string{"domains", "policies"}
		for _, resource := range clone.SharedResources {
			if !slices.Contains(sharedResources, resource) {
				sharedResources = append(sharedResources, resource)
			}
		}
		response.Clone = &api.ProjectEnvironmentCloneResponse{
			ConfigurationCopied: clone.ConfigurationCopied, VariablesCopied: clone.VariablesCopied,
			SecretsCopied: clone.SecretsCopied, WorkloadsCopied: clone.WorkloadsCopied,
			SecretReferencesCopied: clone.SecretReferencesCopied,
			ProjectSecretsCopied:   clone.ProjectSecretsCopied,
			BindingsCopied:         clone.BindingsCopied, RoutesCopied: clone.RoutesCopied, PoliciesCopied: clone.PoliciesCopied, SharedResources: sharedResources,
			CacheVariablesRemoved: clone.CacheVariablesRemoved, NotCopied: clone.NotCopied,
		}
	}
	writeJSON(w, http.StatusCreated, response)
}

func decodeCreateProjectEnvironmentRequest(r *http.Request) (api.CreateProjectEnvironmentRequest, *api.Problem) {
	var req api.CreateProjectEnvironmentRequest
	if err := decodeJSON(r, &req); err != nil {
		return req, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error())
	}
	req.Slug, req.FromEnvironment = strings.TrimSpace(req.Slug), strings.TrimSpace(req.FromEnvironment)
	if !api.ValidProjectEnvironmentSlug(req.Slug) {
		return req, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid environment slug", "slug must contain 1-33 lowercase letters, numbers, or internal hyphens")
	}
	if req.FromEnvironment != "" && (!api.ValidProjectEnvironmentSlug(req.FromEnvironment) || req.FromEnvironment == req.Slug) {
		return req, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid source environment", "from_environment must name a different project environment")
	}
	if req.ShareResources && req.FromEnvironment == "" {
		return req, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid resource sharing option", "share_resources is only valid when cloning with from_environment")
	}
	if req.Full && (req.FromEnvironment == "" || req.ShareResources) {
		return req, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid full clone", "full requires from_environment and isolated resources")
	}
	return req, nil
}

func (s *server) persistProjectEnvironment(r *http.Request, acct state.Account, project state.Project, req api.CreateProjectEnvironmentRequest) (state.ProjectEnvironment, state.ProjectEnvironmentCloneResult, error) {
	ctx := r.Context()
	protected := req.Protected != nil && *req.Protected
	if req.FromEnvironment == "" {
		environment, err := s.store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{
			AccountID: acct.ID, ProjectID: project.ID, Slug: req.Slug, Protected: protected,
		})
		return environment, state.ProjectEnvironmentCloneResult{}, err
	}
	cloner, ok := s.store.(projectEnvironmentCloner)
	if !ok {
		return state.ProjectEnvironment{}, state.ProjectEnvironmentCloneResult{}, errors.New("project environment cloning is unavailable")
	}
	if _, err := s.store.ProjectEnvironmentBySlug(ctx, acct.ID, project.ID, req.Slug); err == nil {
		return state.ProjectEnvironment{}, state.ProjectEnvironmentCloneResult{}, state.ErrConflict
	} else if !errors.Is(err, state.ErrNotFound) {
		return state.ProjectEnvironment{}, state.ProjectEnvironmentCloneResult{}, err
	}
	apps, snapshot, err := s.captureProjectEnvironmentValues(ctx, acct, project, req.FromEnvironment)
	if err != nil {
		return state.ProjectEnvironment{}, state.ProjectEnvironmentCloneResult{}, err
	}
	bindingPlans, err := s.planProjectEnvironmentBindingClones(ctx, acct, apps, snapshot.ValueScopes, req.ShareResources)
	if err != nil {
		return state.ProjectEnvironment{}, state.ProjectEnvironmentCloneResult{}, err
	}
	var preparedBindingIDs []string
	preparedSecretCount := 0
	var preparedCleanup []func(context.Context) error
	if !req.ShareResources && len(bindingPlans) > 0 {
		preparedBindingIDs, preparedSecretCount, preparedCleanup, err = s.prepareIsolatedProjectEnvironmentBindings(r, acct, project, req.Slug, bindingPlans)
		if err != nil {
			return state.ProjectEnvironment{}, state.ProjectEnvironmentCloneResult{}, err
		}
	}
	clone := state.ProjectEnvironmentClone{
		AccountID: acct.ID, ProjectID: project.ID, SourceSlug: req.FromEnvironment,
		TargetSlug: req.Slug, TargetProtected: protected, ShareResources: req.ShareResources,
		ManagedBindingsPrepared:   len(preparedBindingIDs) > 0,
		PreparedManagedBindingIDs: preparedBindingIDs, PreparedManagedSecretCount: preparedSecretCount,
		ExpectedSourceValueScopes: snapshot.ValueScopes, ExpectedSourceValuesHash: snapshot.Hash,
	}
	environment, result, err := cloner.CloneProjectEnvironment(ctx, clone, api.MustLimitsFor(acct.Plan))
	if err != nil {
		// A concurrent clone may have committed after our early existence check.
		// Its environment may now depend on these deterministic resources, so
		// never compensate them until we know the target was not created.
		if _, lookupErr := s.store.ProjectEnvironmentBySlug(context.WithoutCancel(ctx), acct.ID, project.ID, req.Slug); lookupErr == nil {
			return state.ProjectEnvironment{}, result, err
		} else if !errors.Is(lookupErr, state.ErrNotFound) {
			return state.ProjectEnvironment{}, result, &projectEnvironmentBindingCloneError{
				cause: err, cleanup: fmt.Errorf("could not determine whether the target environment committed: %w", lookupErr),
			}
		}
		if cleanupErr := cleanupProjectEnvironmentBindingClone(context.WithoutCancel(ctx), preparedCleanup); cleanupErr != nil {
			return state.ProjectEnvironment{}, result, &projectEnvironmentBindingCloneError{cause: err, cleanup: cleanupErr}
		}
		return state.ProjectEnvironment{}, result, err
	}
	// A cache binding serves one environment (ADR-20261116192126 amendment 5).
	result.CacheVariablesRemoved = s.dropClonedCacheVariables(ctx, acct, apps, req.FromEnvironment, req.Slug)
	if !req.ShareResources {
		result.BindingsCopied = len(preparedBindingIDs)
		return environment, result, nil
	}
	if len(bindingPlans) == 0 {
		return environment, result, nil
	}
	count, sharedKinds, bindErr := s.cloneProjectEnvironmentBindings(r, acct, req.Slug, bindingPlans)
	if bindErr != nil {
		var compensation *projectEnvironmentBindingCloneError
		if errors.As(bindErr, &compensation) && compensation.cleanup != nil {
			if s.log != nil {
				s.log.Error("project environment clone resource compensation incomplete", "project_id", project.ID, "environment", logsanitize.Field(req.Slug), "err", logsanitize.FieldAny(bindErr))
			}
			return state.ProjectEnvironment{}, result, bindErr
		}
		rollbacker, supported := s.store.(interface {
			RollbackProjectEnvironmentClone(context.Context, string, string, string) error
		})
		if supported {
			if rollbackErr := rollbacker.RollbackProjectEnvironmentClone(context.WithoutCancel(ctx), acct.ID, project.ID, req.Slug); rollbackErr != nil && !errors.Is(rollbackErr, state.ErrNotFound) {
				bindErr = errors.Join(errProjectEnvironmentCloneCleanup, bindErr, fmt.Errorf("remove incomplete cloned environment: %w", rollbackErr))
			}
		} else {
			bindErr = errors.Join(errProjectEnvironmentCloneCleanup, bindErr, errors.New("incomplete cloned environment could not be rolled back by this state store"))
		}
		return state.ProjectEnvironment{}, result, bindErr
	}
	result.BindingsCopied = count
	result.SharedResources = sharedKinds
	return environment, result, nil
}

// logEnvironmentCreateFailure records why an environment create or clone
// failed. A prod clone on 2026-12-06 answered "Clone cleanup incomplete"
// with no log line naming the step that failed or the cleanup that did not
// finish. Error text in the chain is sentinel-level (provider adapters keep
// raw provider text out of it); reason adds the adapters' loggable reasons.
func (s *server) logEnvironmentCreateFailure(ctx context.Context, projectID string, req api.CreateProjectEnvironmentRequest, err error) {
	if s.log == nil {
		return
	}
	level := slog.LevelError
	var quota *state.ProjectEnvironmentCloneQuotaError
	if errors.Is(err, state.ErrConflict) || errors.Is(err, state.ErrNotFound) || errors.As(err, &quota) ||
		errors.Is(err, state.ErrProjectEnvironmentCleanupPending) {
		level = slog.LevelWarn
	}
	s.log.Log(context.WithoutCancel(ctx), level, "project environment create failed",
		"project_id", projectID, "environment", logsanitize.Field(req.Slug),
		"from_environment", logsanitize.Field(req.FromEnvironment), "share_resources", req.ShareResources,
		"cleanup_incomplete", errors.Is(err, errProjectEnvironmentCloneCleanup),
		"reason", logsanitize.Field(managedpostgres.LoggableReason(err)),
		"err", logsanitize.FieldAny(err))
}

func writeCreateProjectEnvironmentError(w http.ResponseWriter, projectSlug string, req api.CreateProjectEnvironmentRequest, acct state.Account, err error) {
	var quota *state.ProjectEnvironmentCloneQuotaError
	switch {
	case errors.Is(err, state.ErrProjectEnvironmentLimit):
		api.WriteProblem(w, api.ErrProjectEnvironmentLimit())
	case errors.Is(err, state.ErrProjectEnvironmentCloneTargetValues):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Values already saved for this name",
			"variables or secrets are already saved under the scope "+req.Slug+" in this project, and the copy would mix with them; remove them (gregale env ls --scope "+req.Slug+") or choose another name"))
	case errors.Is(err, state.ErrProjectEnvironmentCloneSourceChanged):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Source environment changed",
			"variables or secrets of "+req.FromEnvironment+" changed while it was being copied; nothing was created, so try again"))
	case errors.Is(err, state.ErrProjectEnvironmentCleanupPending):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "environment_cleanup_pending", "Environment cleanup in progress",
			"Managed resources from the previous environment are still being removed. Retry after cleanup finishes."))
	case errors.Is(err, errProjectEnvironmentCloneCleanup):
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity, "Clone cleanup incomplete",
			"resource cleanup could not be confirmed; the target environment may exist. Inspect it before retrying."))
	case errors.Is(err, state.ErrProjectEnvironmentCloneManagedBindings):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Managed bindings require recreation",
			"Gregale could not recreate one or more managed bindings in isolation; retry with --share-resources only if access to the source data is intentional"))
	case errors.Is(err, errIsolatedObjectStorageCloneUnsupported):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Isolated object-storage clone unavailable",
			"the selected object-storage provider cannot copy objects between buckets; retry with --share-resources only if access to the source bucket data is intentional"))
	case errors.Is(err, managedpostgres.ErrUnavailable), errors.Is(err, managedpostgres.ErrNotFound),
		errors.Is(err, managedpostgres.ErrConflict), errors.Is(err, managedpostgres.ErrInvalid),
		errors.Is(err, managedpostgres.ErrUnsupported), errors.Is(err, managedpostgres.ErrQuotaExceeded),
		errors.Is(err, managedpostgres.ErrUsageStale):
		api.WriteProblem(w, managedPostgresManifestProblem(err, "the managed PostgreSQL environment clone could not be completed"))
	case errors.As(err, &quota) && quota.Resource == "secrets":
		api.WriteProblem(w, api.ErrPlanLimitSecrets(api.MustLimitsFor(acct.Plan), quota.Observed))
	case errors.As(err, &quota):
		api.WriteProblem(w, api.ErrPlanLimitEnvVars(api.MustLimitsFor(acct.Plan), quota.Observed))
	case errors.Is(err, state.ErrNotFound) && req.FromEnvironment != "":
		api.WriteProblem(w, projectEnvironmentNotFound(projectSlug, req.FromEnvironment))
	case errors.Is(err, state.ErrNotFound):
		api.WriteProblem(w, projectNotFound(projectSlug))
	case errors.Is(err, state.ErrConflict):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict,
			"Environment already exists", "the project already has an environment with this slug"))
	default:
		api.WriteProblem(w, trafficproblem.Policy(err, api.ErrCapacity("could not create project environment")))
	}
}

func (s *server) updateProjectEnvironment(w http.ResponseWriter, r *http.Request, acct state.Account) {
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return
	}
	var req api.UpdateProjectEnvironmentRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	if req.Empty() {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Empty update",
			"protected, promotion_backup_max_age_seconds, promotion_backup_warn_before_seconds, change_expiry_minutes or notify_channels is required"))
		return
	}
	if err := req.ValidateChangePolicy(); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	if problem := s.checkPromotionBackupUpdate(r, acct, req); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	// Channel names resolve before anything is written.
	channelIDs, problem := s.environmentChangeChannelIDs(r.Context(), acct.ID, req.NotifyChannels)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if problem := s.unprotectEnvironmentProblem(r, acct, project, req); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	environment, problem := s.updateEnvironmentProtection(r.Context(), acct, project, r.PathValue("environment"), req)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	policy, problem := s.updateEnvironmentChangePolicy(r.Context(), acct, project, environment, req.ChangeExpiryMinutes, channelIDs)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	response := s.projectEnvironmentPolicyResponse(r.Context(), acct.ID, environment, policy)
	s.audit.Emit(r.Context(), "project.environment.updated", &acct.ID, environmentUpdateDetail(project, environment, req, response))
	writeJSON(w, http.StatusOK, response)
}

// checkPromotionBackupUpdate validates the promotion backup policy fields:
// valid durations, admin scope, and native PostgreSQL operations when the
// policy is turned on.
func (s *server) checkPromotionBackupUpdate(r *http.Request, acct state.Account, req api.UpdateProjectEnvironmentRequest) *api.Problem {
	age, warn := req.PromotionBackupMaxAgeSeconds, req.PromotionBackupWarnBeforeSeconds
	if age == nil && warn == nil {
		return nil
	}
	if age != nil && !api.ValidPromotionBackupMaxAgeSeconds(*age) || warn != nil && !api.ValidPromotionBackupMaxAgeSeconds(*warn) {
		return api.ErrValidation("backup policy durations must be between 0 and 9223372036 seconds")
	}
	if p, ok := principalFrom(r); !ok || !principalHasScope(p, []string{api.ScopeAdmin}) {
		return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Administrator required", "changing the promotion backup policy requires admin scope")
	}
	if (age != nil && *age > 0 || warn != nil && *warn > 0) && (s.managedPostgres == nil || !s.nativePostgresOperationsEnabled(flagSubject(r, actorAccount(r, acct)))) {
		return promotionBackupUnavailable(nil)
	}
	return nil
}

// updateEnvironmentProtection writes protection and the promotion backup
// policy when the request sets them, and otherwise reads the environment.
func (s *server) updateEnvironmentProtection(ctx context.Context, acct state.Account, project state.Project, slug string, req api.UpdateProjectEnvironmentRequest) (state.ProjectEnvironment, *api.Problem) {
	var (
		environment state.ProjectEnvironment
		err         error
	)
	age, warn := req.PromotionBackupMaxAgeSeconds, req.PromotionBackupWarnBeforeSeconds
	switch {
	case age != nil || warn != nil:
		environment, err = s.store.UpdateProjectEnvironmentProtectionSettings(ctx, acct.ID, project.ID, slug,
			state.ProjectEnvironmentProtectionUpdate{Protected: req.Protected, BackupMaxAgeSeconds: age, BackupWarnBeforeSeconds: warn})
	case req.Protected != nil:
		environment, err = s.store.UpdateProjectEnvironmentProtection(ctx, acct.ID, project.ID, slug, *req.Protected)
	default:
		environment, err = s.store.ProjectEnvironmentBySlug(ctx, acct.ID, project.ID, slug)
	}
	switch {
	case err == nil:
		return environment, nil
	case errors.Is(err, state.ErrNotFound):
		return environment, projectEnvironmentNotFound(project.Slug, slug)
	case errors.Is(err, state.ErrProjectEnvironmentBackupProtection):
		return environment, api.NewProblem(http.StatusConflict, api.CodeConflict, "Environment protection required",
			"protect the environment before enabling the backup policy, or disable the backup policy before removing protection")
	case errors.Is(err, state.ErrProjectEnvironmentBackupWarning):
		return environment, api.ErrValidation(err.Error())
	case errors.Is(err, state.ErrProjectEnvironmentBranchProtected):
		return environment, api.NewProblem(http.StatusConflict, api.CodeConflict, "Environment branch cannot be protected",
			"a branch is deleted at its expiry, so it cannot be protected")
	case errors.Is(err, state.ErrProjectEnvironmentCloneUnfinished):
		return environment, api.NewProblem(http.StatusConflict, api.CodeConflict, "Environment clone unfinished",
			"the environment is still being cloned; protect it once its clone is ready")
	default:
		return environment, api.ErrCapacity("could not update project environment")
	}
}

// environmentUpdateDetail is the audit detail of an environment update.
func environmentUpdateDetail(project state.Project, environment state.ProjectEnvironment, req api.UpdateProjectEnvironmentRequest, response api.ProjectEnvironmentResponse) map[string]any {
	detail := map[string]any{
		"project_id": project.ID, "project_slug": project.Slug,
		"environment_id": environment.ID, "environment_slug": environment.Slug,
		"protected": environment.Protected, "change_expiry_minutes": response.ChangeExpiryMinutes,
		"notify_channels": response.NotifyChannels,
	}
	if req.PromotionBackupMaxAgeSeconds != nil {
		detail["promotion_backup_max_age_seconds"] = environment.PromotionBackupMaxAgeSeconds
		detail["promotion_backup_policy_revision"] = environment.PromotionBackupPolicyRevision
	}
	if req.PromotionBackupMaxAgeSeconds != nil || req.PromotionBackupWarnBeforeSeconds != nil {
		detail["promotion_backup_warn_before_seconds"] = environment.PromotionBackupWarnBeforeSeconds
	}
	return detail
}

// logEnvironmentDeleteFailure records why an environment delete answered 503;
// Hunt 32 H32-36 saw "could not delete project environment" with no log
// line to explain it.
func (s *server) logEnvironmentDeleteFailure(projectID, environmentSlug, step string, err error) {
	if s.log != nil {
		s.log.Error("project environment delete failed", "project_id", projectID, "environment", environmentSlug, "step", step, "err", err)
	}
}

func (s *server) deleteProjectEnvironment(w http.ResponseWriter, r *http.Request, acct state.Account) {
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return
	}
	environmentSlug := r.PathValue("environment")
	environment, err := s.store.ProjectEnvironmentBySlug(r.Context(), acct.ID, project.ID, environmentSlug)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, projectEnvironmentNotFound(project.Slug, environmentSlug))
		} else {
			s.logEnvironmentDeleteFailure(project.ID, environmentSlug, "load environment", err)
			api.WriteProblem(w, api.ErrCapacity("could not load project environment"))
		}
		return
	}
	// ADR-20261031193635: a branch retires its own deployments on delete.
	if s.deleteProjectEnvironmentBranch(w, r, acct, project, environment) {
		return
	}
	retire := r.URL.Query().Get("retire_deployments") == "true"
	if retire {
		// Prod hunt r89: the caller confirmed tearing the environment down.
		r = r.WithContext(state.WithEnvironmentDeleteRetiresDeployments(r.Context()))
	}
	resourceCleanup, err := s.planProjectEnvironmentManagedResourceCleanup(r.Context(), acct, project, environmentSlug)
	if err != nil {
		s.logEnvironmentDeleteFailure(project.ID, environmentSlug, "inspect managed resources", err)
		if errors.Is(err, managedpostgres.ErrUnavailable) || errors.Is(err, managedpostgres.ErrConflict) ||
			errors.Is(err, managedpostgres.ErrNotFound) {
			api.WriteProblem(w, managedPostgresManifestProblem(err, "managed resources could not be inspected; the environment was not deleted"))
		} else {
			api.WriteProblem(w, api.ErrCapacity("could not inspect environment resources; the environment was not deleted"))
		}
		return
	}
	cleanupResources := projectEnvironmentCleanupResources(resourceCleanup)
	var cleanupJob state.ProjectEnvironmentCleanupJob
	var cleanupStore state.ProjectEnvironmentCleanupStore
	if !cleanupResources.Empty() {
		var supported bool
		cleanupStore, supported = s.store.(state.ProjectEnvironmentCleanupStore)
		if !supported {
			api.WriteProblem(w, api.ErrCapacity("durable managed-resource cleanup is unavailable; the environment was not deleted"))
			return
		}
		cleanupJob, err = cleanupStore.DeleteProjectEnvironmentWithCleanup(
			r.Context(), acct.ID, project.ID, environmentSlug, cleanupResources,
			uuid.NewString(), projectEnvironmentCleanupLeaseDuration,
		)
	} else {
		err = s.store.DeleteProjectEnvironment(r.Context(), acct.ID, project.ID, environmentSlug)
	}
	if err != nil {
		switch {
		case errors.Is(err, state.ErrNotFound):
			api.WriteProblem(w, projectEnvironmentNotFound(project.Slug, environmentSlug))
		case errors.Is(err, state.ErrEnvironmentInvocationWorkBusy):
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, "environment_work_busy",
				"Environment work is running", "wait for running work to finish or for expired claims to be released before deleting the environment"))
		case errors.Is(err, state.ErrInvocationEnvironmentWorkIsolation):
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, "environment_work_ownership_conflict",
				"Environment work ownership conflict", "work ownership is inconsistent; the environment was not deleted"))
		case errors.Is(err, state.ErrProjectEnvironmentBranchChildren):
			api.WriteProblem(w, environmentHasBranchesProblem(environmentSlug))
		case errors.Is(err, state.ErrConflict):
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict,
				"Project environment cannot be deleted", environmentDeleteConflictDetail(retire)))
		default:
			s.logEnvironmentDeleteFailure(project.ID, environmentSlug, "delete environment", err)
			api.WriteProblem(w, api.ErrCapacity("could not delete project environment"))
		}
		return
	}
	s.audit.Emit(r.Context(), "project.environment.deleted", &acct.ID, map[string]any{
		"project_id": project.ID, "project_slug": project.Slug,
		"environment_id": environment.ID, "environment_slug": environment.Slug,
		"retired_deployments": retire,
	})
	s.revokeEnvironmentCacheGrants(context.WithoutCancel(r.Context()), acct, project.ID, environmentSlug)
	if cleanupJob.ID != "" {
		cleanupErr := s.cleanupProjectEnvironmentManagedResourcePayload(context.WithoutCancel(r.Context()), acct, cleanupJob.Resources)
		if cleanupErr == nil {
			cleanupErr = cleanupStore.CompleteProjectEnvironmentCleanup(context.WithoutCancel(r.Context()), cleanupJob.ID, cleanupJob.LeaseToken)
		} else {
			retryErr := cleanupStore.RetryProjectEnvironmentCleanup(
				context.WithoutCancel(r.Context()), cleanupJob.ID, cleanupJob.LeaseToken,
				time.Now().UTC().Add(projectEnvironmentCleanupRetryDelay(cleanupJob.AttemptCount+1)),
			)
			cleanupErr = errors.Join(cleanupErr, retryErr)
		}
		if cleanupErr != nil {
			if s.log != nil {
				s.log.Error("project environment managed resource cleanup incomplete", "project_id", project.ID, "environment", environmentSlug, "err", cleanupErr)
			}
			s.audit.Emit(context.WithoutCancel(r.Context()), "project.environment.resource_cleanup_failed", &acct.ID, map[string]any{
				"project_id": project.ID, "project_slug": project.Slug, "environment_slug": environmentSlug,
			})
			w.WriteHeader(http.StatusAccepted)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func projectEnvironmentResponse(environment state.ProjectEnvironment) api.ProjectEnvironmentResponse {
	return api.ProjectEnvironmentResponse{
		ID: environment.ID, ProjectID: environment.ProjectID, Slug: environment.Slug,
		PromotionBackupPolicy:            projectEnvironmentBackupPolicy(environment),
		PromotionBackupWarnBeforeSeconds: environment.PromotionBackupWarnBeforeSeconds,
		Protected:                        environment.Protected,
		CreatedAt:                        environment.CreatedAt.UTC().Format(time.RFC3339Nano),
		UpdatedAt:                        environment.UpdatedAt.UTC().Format(time.RFC3339Nano),
	}
}

func projectEnvironmentNotFound(projectSlug, environmentSlug string) *api.Problem {
	return api.NewProblem(http.StatusNotFound, api.CodeNotFound,
		"Project environment not found", "no environment "+environmentSlug+" exists in project "+projectSlug)
}

// environmentDeleteConflictDetail names the way through a refused delete: a
// live deployment is retired by confirming the teardown.
func environmentDeleteConflictDetail(retired bool) string {
	if retired {
		return "production and protected environments cannot be deleted, and neither can one whose clone or promotion is still running; " +
			"remove the protection (gregale environment unprotect) or wait for the work to finish, then try again"
	}
	return "only unprotected, non-production environments without live or in-progress deployments can be deleted; " +
		"to stop and remove the environment's deployments with it, repeat with retire_deployments=true (CLI: --yes)"
}
