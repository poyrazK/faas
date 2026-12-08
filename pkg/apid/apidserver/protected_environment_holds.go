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
	// policy is the environment's expiry and channels when it was held.
	policy state.EnvironmentChangePolicy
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
	holder, key, mem, ok := authz.PrincipalFromContext(ctx)
	if ok && mem != nil && mem.OrgID == app.OrgID {
		actor.Role = mem.Role
	}
	if key != nil {
		actor.Key = true
		actor.HolderKey = s.keyActsAsHolder(ctx, key, holder.ID)
		actor.KeyRole = key.OrgRole
		actor.KeyDirect = slices.Contains(key.Scopes, api.ScopeProtectedEnvironmentDirect)
	}
	return actor, nil
}

// keyActsAsHolder reports whether key acts as the person who holds it, as
// organization routes treat it: an account key, or one bound to the
// holder's personal organization (the key `gregale login` mints). App keys
// and keys bound to a company organization do not.
func (s *server) keyActsAsHolder(ctx context.Context, key *state.APIKey, holderID string) bool {
	if key == nil || key.AppID != "" || holderID == "" {
		return false
	}
	if key.OrgID == "" {
		return true
	}
	org, err := s.store.OrgByID(ctx, key.OrgID)
	return err == nil && org.Personal && org.PersonalOwnerAccountID != nil && *org.PersonalOwnerAccountID == holderID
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
	policy, p := s.heldChangePolicy(r.Context(), env)
	if p != nil {
		return nil, p
	}
	zero := 0
	req.TrafficPercent, req.Canary = &zero, nil
	owner := actorAccount(r, state.Account{})
	change := state.EnvironmentChange{
		AccountID: env.AccountID, ProjectID: env.ProjectID, EnvironmentID: env.ID, AppID: app.ID,
		Summary:              envapproval.EncodeSummary(envapproval.DeploySummary{Release: app.Slug, Source: deploySummarySource(req)}),
		RequestedByAccountID: schedulerAccountID(r, owner), RequestedByPrincipal: releaseApprovalActorLabel(r, owner),
		ExpiresAt: time.Now().UTC().Add(policy.TTLOrDefault()),
	}
	return &heldDeploy{environment: env, change: change, policy: policy}, nil
}

// githubPushHold is the GitHub bridge's bridgePushHolder. A push acts like
// a deploy key: it is held in a protected environment of an organization,
// and applies at once in a personal account's.
//
// A GitHub login is not linked to a Gregale account, so the pusher is kept
// by login only and the self-approval check cannot see it.
func (s *server) githubPushHold(ctx context.Context, app state.App, push githubPush) (*heldDeploy, *api.Problem) {
	scope := push.Scope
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
	policy, p := s.heldChangePolicy(ctx, env)
	if p != nil {
		return nil, p
	}
	change := state.EnvironmentChange{
		AccountID: env.AccountID, ProjectID: env.ProjectID, EnvironmentID: env.ID, AppID: app.ID,
		Summary: envapproval.EncodeSummary(envapproval.DeploySummary{
			Release: app.Slug, Source: "github", CommitSHA: push.CommitSHA,
		}),
		RequestedByPrincipal: githubPushPrincipal(push.Login), ExpiresAt: time.Now().UTC().Add(policy.TTLOrDefault()),
	}
	return &heldDeploy{environment: env, change: change, policy: policy}, nil
}

// githubPush is what the bridge knows of a push it may hold.
type githubPush struct {
	Scope     string
	Login     string
	CommitSHA string
}

func githubPushPrincipal(login string) string {
	login = strings.TrimSpace(login)
	if login == "" {
		return "github push"
	}
	principal := "github:" + login
	if len(principal) > api.ProtectedChangePrincipalMax {
		principal = principal[:api.ProtectedChangePrincipalMax]
	}
	return principal
}

// auditGitHubPushHeld records a held push's change, as auditDeploymentHeld
// does for a deploy over the API.
func (s *server) auditGitHubPushHeld(ctx context.Context, app state.App, push githubPush, held state.DeploymentHoldResult) {
	if held.Created.ID == "" {
		return
	}
	defer s.announceHeldChange(ctx, app, held)
	if s.audit == nil {
		return
	}
	actor := githubPushPrincipal(push.Login)
	for _, id := range held.Superseded {
		s.audit.Emit(ctx, "environment.change_superseded", &app.AccountID, map[string]any{
			"app": app.ID, "change": id, "superseded_by": held.Created.ID, "actor": actor,
		})
	}
	s.audit.Emit(ctx, "environment.change_requested", &app.AccountID, map[string]any{
		"app": app.ID, "change": held.Created.ID, "deployment": held.Created.DeploymentID,
		"environment_id": held.Created.EnvironmentID, "kind": string(held.Created.Kind), "actor": actor,
		"commit_sha": push.CommitSHA,
	})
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
// directly there. With the flag off, amendment 9's refusal stands, and a
// release held while it was on still needs its approval: turning the flag
// off approves nothing.
//
// A background re-check (a database switch's worker, say) carries no caller:
// the request that started it already met this check as its caller, so only
// amendment 9's caller-free refusal applies to it.
func (s *server) heldTrafficProblem(ctx context.Context, app state.App, d state.Deployment) *api.Problem {
	_, _, _, hasCaller := authz.PrincipalFromContext(ctx)
	if !s.environmentApprovalsOn(app) {
		if p := protectedEnvironmentReleaseProblem(ctx, s.store, app, d.Scope); p != nil || !hasCaller {
			return p
		}
		return s.heldTrafficProblemFlagOff(ctx, app, d)
	}
	if !hasCaller {
		return nil
	}
	env, direct, p := s.actsDirectlyIn(ctx, app, d.Scope)
	if p != nil || direct {
		return p
	}
	store, ok := s.environmentChanges()
	if !ok {
		return api.ErrCapacity("held changes are unavailable")
	}
	c, found, p := s.heldChangeFor(ctx, store, d)
	if p != nil {
		return p
	}
	return envapproval.TrafficProblem(c, found, schedule.Ref(d), s.projectSlug(ctx, app.ProjectID), env.Slug, time.Now())
}

// heldTrafficProblemFlagOff keeps a release held while the flag was on
// waiting after it is turned off. It reads the release's change first, so a
// release that was never held costs one lookup and never refuses.
func (s *server) heldTrafficProblemFlagOff(ctx context.Context, app state.App, d state.Deployment) *api.Problem {
	store, ok := s.environmentChanges()
	if !ok {
		return nil
	}
	c, found, p := s.heldChangeFor(ctx, store, d)
	if p != nil || !found || c.State == state.EnvironmentChangeApproved {
		return p
	}
	env, direct, p := s.actsDirectlyIn(ctx, app, d.Scope)
	if p != nil || direct {
		return p
	}
	return envapproval.TrafficProblem(c, true, schedule.Ref(d), s.projectSlug(ctx, app.ProjectID), env.Slug, time.Now())
}

func (s *server) heldChangeFor(ctx context.Context, store state.EnvironmentChangeStore, d state.Deployment) (state.EnvironmentChange, bool, *api.Problem) {
	c, err := store.EnvironmentChangeForDeployment(ctx, d.ID)
	if errors.Is(err, state.ErrNotFound) {
		return state.EnvironmentChange{}, false, nil
	}
	if err != nil {
		logCustomerFailure(s.log, "read held change", err)
		return state.EnvironmentChange{}, false, api.ErrInternal("Gregale could not read this release's held change.").WithHint("Retry in a moment.")
	}
	return c, true, nil
}

func (s *server) projectSlug(ctx context.Context, projectID string) string {
	project, err := s.store.ProjectByID(ctx, projectID)
	if err != nil {
		return projectID
	}
	return project.Slug
}

// heldChangeView is the held change shown on a staged release.
func (s *server) heldChangeView(ctx context.Context, d state.Deployment, app state.App) *api.EnvironmentChange {
	store, ok := s.environmentChanges()
	if !ok || !d.TrafficPercentExplicit || d.TrafficPercent != 0 || d.Status.IsTerminal() || app.ProjectID == "" {
		return nil
	}
	live, err := store.EnvironmentChangeForDeployment(ctx, d.ID)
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
	s.fillChangeNames(ctx, c, &names)
	return envapproval.View(c, names, time.Now())
}

// fillChangeNames looks up the project and environment slugs names lacks.
func (s *server) fillChangeNames(ctx context.Context, c state.EnvironmentChange, names *envapproval.Names) {
	if names.Environment != "" && names.Project != "" {
		return
	}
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
}

func (s *server) auditDeploymentHeld(r *http.Request, acct state.Account, app state.App, held state.DeploymentHoldResult) {
	if held.Created.ID == "" {
		return
	}
	defer s.announceHeldChange(r.Context(), app, held)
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
