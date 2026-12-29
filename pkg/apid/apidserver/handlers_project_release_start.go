package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/approval"
	"github.com/onebox-faas/faas/pkg/apid/deploystaging"
	"github.com/onebox-faas/faas/pkg/apid/releasestart"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

// projectReleaseStartReason marks the deployments a release start copies.
const projectReleaseStartReason = "production release start/"

// releaseSetConflictDetail explains a refused publication. Production releases
// take only deployments made for the production environment, which a project
// deploy never is until its first release (ADR-20261223170000).
func (s *server) releaseSetConflictDetail(ctx context.Context, environment string, members []state.ProjectReleaseMember) string {
	for _, member := range members {
		d, err := s.store.DeploymentByID(ctx, member.DeploymentID)
		if err == nil && environment == "production" && state.IsProductionScope(d.Scope) && d.Scope != environment {
			detail := "deployment " + d.ID + " serves production but was not made for a production release"
			if s.runtimeBool(runtimeConfigProjectReleaseStart, false) {
				detail += "; start the project's first release with gregale environment release-sets start"
			}
			return detail
		}
	}
	return "all project workloads need a live eligible deployment (traffic-bearing, explicitly dark, or retained) and revision_pin_ttl_seconds at least as long as the release TTL"
}

// projectReleaseStart resolves a start request's project and service.
func (s *server) projectReleaseStart(w http.ResponseWriter, r *http.Request, acct state.Account) (state.Project, releasestart.Service, bool) {
	var service releasestart.Service
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return project, service, false
	}
	if r.PathValue("environment") != "production" {
		api.WriteProblem(w, api.ErrValidation("a release start applies to the production environment"))
		return project, service, false
	}
	if !s.runtimeBool(runtimeConfigProjectReleaseStart, false) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeProjectReleaseStartNotEnabled,
			"Not available yet", "starting a project's first production release is not available yet"))
		return project, service, false
	}
	starts, startsOK := s.store.(state.ProjectReleaseStartStore)
	active, activeOK := s.store.(state.ProjectReleaseSetReader)
	if !startsOK || !activeOK {
		api.WriteProblem(w, api.ErrCapacity("project release starts are unavailable"))
		return project, service, false
	}
	return project, releasestart.Service{Store: s.store, Starts: starts, Active: active, Steps: s.projectReleaseStartSteps()}, true
}

func (s *server) projectReleaseStartSteps() releasestart.Steps {
	reason := projectReleaseStartReason + uuid.NewString()
	steps := releasestart.Steps{ChallengeDelay: routeProbeChallengeDelay, Warn: s.log.Warn}
	steps.Admit = func(ctx context.Context, app state.App) *api.Problem {
		return s.protectedDeployProblem(ctx, app, "production", "starting production releases")
	}
	steps.NeedsApproval = func(ctx context.Context, app state.App) (bool, error) {
		approvals, ok := s.store.(state.ReleaseApprovalStore)
		if !ok {
			return false, nil
		}
		policy, err := approvals.ReleaseApprovalPolicy(ctx, app.ID)
		if errors.Is(err, state.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		dark := state.Deployment{AppID: app.ID, Scope: "production", Status: state.DeployLive, TrafficPercentExplicit: true}
		return approval.ParkedNeedsCanary(&policy, app, dark), nil
	}
	steps.Bind, steps.Unbind = s.bindReleaseStartPostgres, s.unbindReleaseStartPostgres
	steps.BindBucket, steps.BucketKeyRevoked = s.bindReleaseStartBucket, s.object.ReleaseStartKeyRevoked
	steps.Copy = func(ctx context.Context, source state.Deployment) (state.Deployment, error) {
		ctx = s.durable.PromotionContext(ctx) // the copy gets the source's validator bundle
		created, err := copyProjectEnvironmentDeployment(ctx, s.store, source, "production", reason, true)
		if err == nil {
			return created, nil
		}
		// Return a half-made copy so the start retires it.
		deployments, listErr := s.store.ListDeploymentsForApp(context.WithoutCancel(ctx), source.AppID, 0, 0)
		if listErr != nil {
			return state.Deployment{}, errors.Join(err, listErr)
		}
		if i := slices.IndexFunc(deployments, func(d state.Deployment) bool { return d.Reason == reason }); i >= 0 {
			return deployments[i], err
		}
		return state.Deployment{}, err
	}
	steps.Retired = func(ctx context.Context, member state.ProjectReleaseMember) {
		payload, err := json.Marshal(map[string]string{"kind": "release_start", "status": string(state.DeploySuperseded),
			"app_id": member.AppID, "deployment_id": member.DeploymentID, "to": member.DeploymentID})
		if err == nil {
			err = s.notif.Notify(ctx, db.NotifyDeploymentChanged, string(payload))
		}
		if err != nil {
			s.log.WarnContext(ctx, "apid: notify retired release copy; the reaper drains it", "deployment_id", member.DeploymentID, "err", err)
		}
	}
	steps.Guard = func(ctx context.Context, members []state.ProjectReleaseMember) *api.Problem {
		if problem := s.releaseSetMembersGuardProblem(ctx, "production", false, members); problem != nil {
			return problem
		}
		if err := s.durable.CheckProjectValidatorMembers(ctx, members); err != nil {
			return api.ErrCapacity("validator artifact preflight blocked project publication")
		}
		return nil
	}
	steps.Challenge = func(ctx context.Context, appID, deploymentID string) (string, error) {
		return deploystaging.PublishRouteProbeChallenge(ctx, "production", appID, deploymentID, func(ctx context.Context, payload string) error {
			return s.notif.Notify(ctx, db.NotifyRouteProbeChallenge, payload)
		})
	}
	if s.routeProbes != nil {
		steps.Probe = s.routeProbes.Probe
	}
	return steps
}

// bindReleaseStartPostgres gives app its own production login on the database
// its default binding sourceID uses. Data is not copied.
func (s *server) bindReleaseStartPostgres(ctx context.Context, app state.App, sourceID string) (string, *api.Problem) {
	if s.managedPostgresBindings == nil {
		return "", api.ErrCapacity("managed PostgreSQL is unavailable")
	}
	source, err := s.managedPostgresBindings.Get(ctx, app.AccountID, sourceID)
	if err != nil {
		return "", postgresBindingProblem(err)
	}
	binding, created, err := s.managedPostgresBindings.CreateWithResult(ctx, managedpostgres.CreateBindingRequest{
		AccountID: app.AccountID, DatabaseAccountID: source.DatabaseAccountID, DatabaseID: source.DatabaseID,
		AppID: app.ID, Scope: "production", EnvironmentKey: source.EnvironmentKey, Access: source.Access,
	})
	id := ""
	if created {
		id = binding.ID
		s.audit.Emit(ctx, "managed_postgres.binding.created", &app.AccountID, map[string]any{
			"binding_id": binding.ID, "database_id": binding.DatabaseID, "app_id": binding.AppID,
			"scope": binding.Scope, "access": binding.Access, "release_start_of": sourceID,
		})
	}
	if err != nil {
		return id, postgresBindingProblem(err)
	}
	if binding.State != managedpostgres.BindingStateReady {
		return id, api.ErrCapacity("the database did not give " + app.Slug + " a production login in time; production still serves as before, retry")
	}
	return id, nil
}

// bindReleaseStartBucket gives app its own production key on the bucket its
// default binding sourceID uses. Objects are not copied.
func (s *server) bindReleaseStartBucket(ctx context.Context, app state.App, sourceID string) (state.ProjectReleaseStartBucketKey, *api.Problem) {
	none := state.ProjectReleaseStartBucketKey{}
	account, err := s.store.AccountByID(ctx, app.AccountID)
	if err != nil {
		return none, api.ErrCapacity("could not read the account of " + app.Slug)
	}
	held, err := s.object.HeldComputeBindings(ctx, app)
	if err != nil {
		return none, api.ErrCapacity("could not read the bucket bindings of " + app.Slug)
	}
	i := slices.IndexFunc(held, func(b state.HeldObjectS3ComputeBinding) bool { return b.Credential.ID == sourceID })
	if i < 0 {
		return none, api.NewProblem(http.StatusConflict, api.CodeConflict, "Production changed", "a bucket binding of "+app.Slug+" was deleted after the plan; plan again")
	}
	credential, problem := s.object.CopyComputeBindingToProduction(ctx, account, app, held[i])
	if problem != nil {
		return none, problem
	}
	return state.ProjectReleaseStartBucketKey{BucketID: credential.BucketID, ID: credential.ID}, nil
}

func (s *server) unbindReleaseStartPostgres(ctx context.Context, app state.App, bindingID string) error {
	binding, err := s.managedPostgresBindings.Delete(ctx, app.AccountID, bindingID)
	if errors.Is(err, managedpostgres.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	s.audit.Emit(ctx, "managed_postgres.binding.deleted", &app.AccountID, map[string]any{
		"binding_id": binding.ID, "database_id": binding.DatabaseID, "app_id": binding.AppID,
	})
	return nil
}

func (s *server) previewProjectReleaseStart(w http.ResponseWriter, r *http.Request, acct state.Account, project state.Project, service releasestart.Service, replace bool) (releasestart.Preview, bool) {
	limits, ok := api.LimitsFor(acct.Plan)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("could not read plan limits"))
		return releasestart.Preview{}, false
	}
	preview, err := service.Preview(r.Context(), project, limits, replace)
	if err != nil {
		s.log.WarnContext(r.Context(), "apid: plan project release start", "project_id", project.ID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not plan the project's first release"))
		return preview, false
	}
	return preview, true
}

func (s *server) planProjectReleaseStart(w http.ResponseWriter, r *http.Request, acct state.Account) {
	project, service, ok := s.projectReleaseStart(w, r, acct)
	if !ok {
		return
	}
	replace := false
	if raw := r.URL.Query().Get("replace_production_values"); raw != "" {
		var err error
		if replace, err = strconv.ParseBool(raw); err != nil {
			api.WriteProblem(w, api.ErrValidation("replace_production_values must be true or false"))
			return
		}
	}
	if preview, ok := s.previewProjectReleaseStart(w, r, acct, project, service, replace); ok {
		writeJSON(w, http.StatusOK, preview.Plan)
	}
}

func (s *server) startProjectRelease(w http.ResponseWriter, r *http.Request, acct state.Account) {
	project, service, ok := s.projectReleaseStart(w, r, acct)
	if !ok {
		return
	}
	var req api.StartProjectReleaseRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	// Replacing deletes values, which a deploy key alone may not do.
	if req.ReplaceProductionValues && (!middleware.HasScope(r, api.ScopesSecretsWriteSurface...) || !middleware.HasScope(r, api.ScopesEnvWriteSurface...)) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Forbidden",
			"replacing production values needs an API key with the secrets:write and env:write scopes"))
		return
	}
	preview, ok := s.previewProjectReleaseStart(w, r, acct, project, service, req.ReplaceProductionValues)
	if !ok {
		return
	}
	switch {
	case !preview.Plan.Ready:
		blocker := preview.Plan.Blockers[0]
		detail := blocker.Message
		if blocker.App != "" {
			detail = blocker.App + ": " + detail
		}
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeProjectReleaseStartBlocked, "Release cannot start", detail))
		return
	case req.PlanHash != preview.Plan.PlanHash:
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Plan changed", "plan the release start again and confirm the new plan_hash"))
		return
	case s.notif == nil || s.routeProbes == nil || !s.routeProbes.Configured():
		api.WriteProblem(w, api.ErrCapacity("release copies cannot be checked right now; retry"))
		return
	}
	// The start finishes, or cleans up, even when the client goes away.
	ctx := context.WithoutCancel(r.Context())
	release, problem := service.Apply(ctx, project, preview)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	s.audit.Emit(ctx, "project.release.started", &acct.ID, map[string]any{
		"project_id": project.ID, "project_slug": project.Slug, "release_id": release.ID, "apps": len(release.Members)})
	writeJSON(w, http.StatusCreated, api.StartProjectReleaseResponse{Release: projectReleaseSetResponse(release), Plan: preview.Plan})
}
