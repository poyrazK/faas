// adr: 20261205155648 — a protected project environment holds a developer's
// or API key's deploy, staged without traffic, until an owner or admin
// approves it.
package apidserver

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/envapproval"
	"github.com/onebox-faas/faas/pkg/apid/freeze"
	"github.com/onebox-faas/faas/pkg/apid/schedule"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// heldDeploy is a deploy held for approval, prepared before the deployment
// exists.
type heldDeploy struct {
	environment state.ProjectEnvironment
	change      state.EnvironmentChange
}

// environmentApprovalsOn reports whether protected environments hold changes
// for app's organization.
func (s *server) environmentApprovalsOn(app state.App) bool {
	return s.platformFlagFor(platformflags.ProtectedEnvironmentApprovals,
		platformflags.Subject{AccountID: app.AccountID, OrgID: app.OrgID})
}

func (s *server) environmentChanges() (state.EnvironmentChangeStore, bool) {
	store, ok := s.store.(state.EnvironmentChangeStore)
	return store, ok
}

// environmentSlugForScope names the project environment a deployment scope
// lands in: the production scopes all land in production.
func environmentSlugForScope(scope string) string {
	scope = strings.TrimSpace(scope)
	if state.IsProductionScope(scope) {
		return "production"
	}
	return scope
}

// protectedEnvironmentFor returns the protected project environment app
// releases into at scope. ok is false when the app is in no project, or the
// environment does not exist or is not protected. Lookup failures refuse.
func protectedEnvironmentFor(ctx context.Context, store any, app state.App, scope string) (state.ProjectEnvironment, bool, *api.Problem) {
	if app.ProjectID == "" {
		return state.ProjectEnvironment{}, false, nil
	}
	lookup, ok := store.(projectEnvironmentLookup)
	if !ok {
		return state.ProjectEnvironment{}, false, nil
	}
	env, err := lookup.ProjectEnvironmentBySlug(ctx, app.AccountID, app.ProjectID, environmentSlugForScope(scope))
	if errors.Is(err, state.ErrNotFound) {
		return state.ProjectEnvironment{}, false, nil
	}
	if err != nil {
		return state.ProjectEnvironment{}, false, api.ErrCapacity("could not read the project environment")
	}
	return env, env.Protected, nil
}

// environmentActor describes who acts on app for envapproval: the caller's
// role in app's organization and the key it came with. A personal
// account's one person and its keys act as the owner.
func (s *server) environmentActor(ctx context.Context, app state.App) (envapproval.Actor, *api.Problem) {
	owner, err := freeze.Owner(ctx, s.store, app)
	if err != nil {
		logCustomerFailure(s.log, "read app organization for protected environment", err)
		return envapproval.Actor{}, api.ErrCapacity("could not read the app's organization")
	}
	if owner.OrgID == "" {
		return envapproval.Actor{Personal: true}, nil
	}
	var actor envapproval.Actor
	_, key, mem, ok := authz.PrincipalFromContext(ctx)
	if ok && mem != nil && mem.OrgID == app.OrgID {
		actor.Role = mem.Role
	}
	if key != nil {
		actor.Key = true
		actor.KeyRole = key.OrgRole
		actor.KeyDirect = slices.Contains(key.Scopes, api.ScopeProtectedEnvironmentDirect)
	}
	return actor, nil
}

// actsDirectlyIn reports whether the caller's change to app in scope
// applies at once: the flag is off, the environment is not protected, or the
// caller is an owner or admin (or a key they gave that power).
func (s *server) actsDirectlyIn(ctx context.Context, app state.App, scope string) (state.ProjectEnvironment, bool, *api.Problem) {
	env, protected, p := protectedEnvironmentFor(ctx, s.store, app, scope)
	if p != nil || !protected {
		return env, true, p
	}
	actor, p := s.environmentActor(ctx, app)
	if p != nil {
		return env, false, p
	}
	return env, envapproval.ActsDirectly(actor), nil
}

// deploymentHold prepares holding a deploy in a protected environment: the
// release is staged without traffic and its change waits for approval.
// Nil when the deploy applies at once.
func (s *server) deploymentHold(r *http.Request, app state.App, req *api.CreateDeploymentRequest) (*heldDeploy, *api.Problem) {
	if !s.environmentApprovalsOn(app) {
		return nil, nil
	}
	if _, ok := s.environmentChanges(); !ok {
		return nil, nil
	}
	env, direct, p := s.actsDirectlyIn(r.Context(), app, req.Scope)
	if p != nil || direct {
		return nil, p
	}
	zero := 0
	req.TrafficPercent, req.Canary = &zero, nil
	owner := actorAccount(r, state.Account{})
	change := state.EnvironmentChange{
		AccountID: env.AccountID, ProjectID: env.ProjectID, EnvironmentID: env.ID, AppID: app.ID,
		Summary:              envapproval.EncodeSummary(envapproval.DeploySummary{Release: app.Slug, Source: deploySummarySource(req)}),
		RequestedByAccountID: schedulerAccountID(r, owner), RequestedByPrincipal: releaseApprovalActorLabel(r, owner),
		ExpiresAt: time.Now().UTC().Add(envapproval.TTL()),
	}
	return &heldDeploy{environment: env, change: change}, nil
}

// githubPushHold is the GitHub bridge's bridgePushHolder. A push acts like
// a deploy key: it is held in a protected environment of an organization,
// and applies at once in a personal account's.
func (s *server) githubPushHold(ctx context.Context, app state.App, scope string) (*heldDeploy, *api.Problem) {
	if _, ok := s.environmentChanges(); !ok || !s.environmentApprovalsOn(app) {
		return nil, protectedEnvironmentReleaseProblem(ctx, s.store, app, scope)
	}
	env, protected, p := protectedEnvironmentFor(ctx, s.store, app, scope)
	if p != nil || !protected {
		return nil, p
	}
	owner, err := freeze.Owner(ctx, s.store, app)
	if err != nil {
		logCustomerFailure(s.log, "read app organization for protected environment", err)
		return nil, api.ErrCapacity("could not read the app's organization")
	}
	if owner.OrgID == "" {
		return nil, nil
	}
	change := state.EnvironmentChange{
		AccountID: env.AccountID, ProjectID: env.ProjectID, EnvironmentID: env.ID, AppID: app.ID,
		Summary:              envapproval.EncodeSummary(envapproval.DeploySummary{Release: app.Slug, Source: "github"}),
		RequestedByPrincipal: "github push", ExpiresAt: time.Now().UTC().Add(envapproval.TTL()),
	}
	return &heldDeploy{environment: env, change: change}, nil
}

func deploySummarySource(req *api.CreateDeploymentRequest) string {
	if img := strings.TrimSpace(req.Image); img != "" {
		return img
	}
	return ""
}

// protectedDeployProblem replaces amendment 9's refusal while the flag is
// on: a deploy that cannot be held yet (a release set, say) applies only
// for an owner or admin.
func (s *server) protectedDeployProblem(ctx context.Context, app state.App, scope, what string) *api.Problem {
	if !s.environmentApprovalsOn(app) {
		return protectedEnvironmentReleaseProblem(ctx, s.store, app, scope)
	}
	env, direct, p := s.actsDirectlyIn(ctx, app, scope)
	if p != nil || direct {
		return p
	}
	return api.NewProblem(http.StatusConflict, api.CodeProjectEnvironmentApprovalRequired, "Protected environment",
		"The "+env.Slug+" environment is protected: "+what+" there needs an owner or admin.").
		WithHint("Deploy the app instead to ask for approval, or ask an owner or admin.")
}

// heldTrafficProblem refuses traffic for a release staged in a protected
// environment unless its held change was approved or the caller acts
// directly there. With the flag off, amendment 9's refusal stands.
func (s *server) heldTrafficProblem(ctx context.Context, app state.App, d state.Deployment) *api.Problem {
	if !s.environmentApprovalsOn(app) {
		return protectedEnvironmentReleaseProblem(ctx, s.store, app, d.Scope)
	}
	env, direct, p := s.actsDirectlyIn(ctx, app, d.Scope)
	if p != nil || direct {
		return p
	}
	store, ok := s.environmentChanges()
	if !ok {
		return api.ErrCapacity("held changes are unavailable")
	}
	live, err := store.LiveEnvironmentChangeForDeployment(ctx, d.ID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		logCustomerFailure(s.log, "read held change", err)
		return api.ErrInternal("Gregale could not read this release's held change.").WithHint("Retry in a moment.")
	}
	return envapproval.TrafficProblem(live, err == nil, schedule.Ref(d), env.Slug, time.Now())
}

// heldChangeView is the held change shown on a staged release.
func (s *server) heldChangeView(ctx context.Context, d state.Deployment, app state.App) *api.EnvironmentChange {
	store, ok := s.environmentChanges()
	if !ok || !d.TrafficPercentExplicit || d.TrafficPercent != 0 || d.Status.IsTerminal() || app.ProjectID == "" {
		return nil
	}
	live, err := store.LiveEnvironmentChangeForDeployment(ctx, d.ID)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			s.log.Warn("load held change", "deployment_id", d.ID, "err", err)
		}
		return nil
	}
	view := s.environmentChangeView(ctx, live, app.Slug)
	return &view
}

func (s *server) environmentChangeView(ctx context.Context, c state.EnvironmentChange, appSlug string) api.EnvironmentChange {
	names := envapproval.Names{App: appSlug, BaseURL: strings.TrimRight(s.cliAuthURLBase, "/")}
	if envs, ok := s.store.(interface {
		ProjectEnvironmentByID(context.Context, string) (state.ProjectEnvironment, error)
	}); ok {
		if env, err := envs.ProjectEnvironmentByID(ctx, c.EnvironmentID); err == nil {
			names.Environment = env.Slug
		}
	}
	if project, err := s.store.ProjectByID(ctx, c.ProjectID); err == nil {
		names.Project = project.Slug
	}
	return envapproval.View(c, names, time.Now())
}

func (s *server) auditDeploymentHeld(r *http.Request, acct state.Account, app state.App, held state.DeploymentHoldResult) {
	if s.audit == nil {
		return
	}
	actor := configActor(r, actorAccount(r, acct))
	for _, id := range held.Superseded {
		s.audit.Emit(r.Context(), "environment.change_superseded", &acct.ID, map[string]any{
			"app": app.ID, "change": id, "superseded_by": held.Created.ID, "actor": actor,
		})
	}
	s.audit.Emit(r.Context(), "environment.change_requested", &acct.ID, map[string]any{
		"app": app.ID, "change": held.Created.ID, "deployment": held.Created.DeploymentID,
		"environment_id": held.Created.EnvironmentID, "kind": string(held.Created.Kind), "actor": actor,
	})
}
