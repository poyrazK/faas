// adr: 20261205155648 — slice 2: a rollback a developer or API key asks for
// in a protected project environment waits as a held change until an owner
// or admin approves it, then runs while the release it replaces still
// serves.
package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/envapproval"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/state"
)

// heldRollback is a rollback that must wait for approval.
type heldRollback struct {
	environment state.ProjectEnvironment
	target      state.Deployment
	currentID   string
}

// rollbackHoldFor decides a caller's rollback of app to target while
// currentID serves. Both results are nil when it applies at once: the flag
// is off, the environment is not protected or the caller acts directly.
// approved is the approved rollback to target that lets this caller roll
// back now; the path that applies the rollback claims it (useRollbackApproval)
// so it is used once. Otherwise the rollback is held. Background rollbacks
// carry no caller and are never held (decision 5).
func (s *server) rollbackHoldFor(ctx context.Context, app state.App, target state.Deployment, currentID string) (held *heldRollback, approved *state.EnvironmentChange, problem *api.Problem) {
	if !s.environmentApprovalsOn(app) {
		return nil, nil, nil
	}
	store, ok := s.environmentChanges()
	if !ok {
		return nil, nil, nil
	}
	if _, _, _, hasCaller := authz.PrincipalFromContext(ctx); !hasCaller {
		return nil, nil, nil
	}
	env, direct, p := s.actsDirectlyIn(ctx, app, target.Scope)
	if p != nil || direct {
		return nil, nil, p
	}
	held = &heldRollback{environment: env, target: target, currentID: currentID}
	c, err := store.ApprovedRollback(ctx, app.ID, env.ID, target.ID)
	switch {
	case errors.Is(err, state.ErrNotFound):
	case err != nil:
		logCustomerFailure(s.log, "read approved rollback", err)
		return nil, nil, api.ErrInternal("Gregale could not read this rollback's approval.").WithHint("Retry in a moment.")
	default:
		policy, p := s.heldChangePolicy(ctx, env)
		if p != nil {
			return nil, nil, p
		}
		if envapproval.ApprovedRollbackApplies(c, currentID, policy.TTLOrDefault(), time.Now()) {
			return nil, &c, nil
		}
	}
	return held, nil, nil
}

// rollbackRefusalFor refuses a rollback, on a path that cannot hold one,
// that a caller who does not act directly asks for in a protected
// environment. An approved plain rollback does not stand for it: the
// approver never saw this kind of rollback (a project rollback, one that
// restores databases).
func (s *server) rollbackRefusalFor(ctx context.Context, app state.App, target state.Deployment, currentID, what string) *api.Problem {
	held, approved, p := s.rollbackHoldFor(ctx, app, target, currentID)
	if p != nil {
		return p
	}
	if approved != nil {
		held = &heldRollback{environment: state.ProjectEnvironment{Slug: environmentSlugForScope(target.Scope)}}
	}
	if held != nil {
		return rollbackNeedsApprovalProblem(held, what)
	}
	return nil
}

// useRollbackApproval decides the rollback a path is about to apply: nil
// use and problem when it applies without approval; a claimed use of the
// approval that lets it apply, to be settled with whether it applied; else
// the problem refusing it.
func (s *server) useRollbackApproval(ctx context.Context, app state.App, target state.Deployment, currentID string) (*approvalUse, *api.Problem) {
	held, approved, p := s.rollbackHoldFor(ctx, app, target, currentID)
	switch {
	case p != nil:
		return nil, p
	case held != nil:
		return nil, rollbackNeedsApprovalProblem(held, "rolling back")
	case approved == nil:
		return nil, nil
	}
	use, err := s.claimApproval(ctx, *approved, time.Now())
	if errors.Is(err, state.ErrEnvironmentChangeNotPending) {
		// Another request used the approval first.
		return nil, api.ErrProtectedChangeNeedsApprover(environmentSlugForScope(target.Scope), "rolling back").
			WithHint("This rollback's approval was already used; roll back again to ask for approval anew.")
	}
	if err != nil {
		return nil, api.ErrInternal("Gregale could not use this rollback's approval.").WithHint("Retry in a moment.")
	}
	return use, nil
}

// settleRollbackApproval keeps a claimed rollback approval when the
// rollback applied and gives it back when it did not.
func (s *server) settleRollbackApproval(ctx context.Context, use *approvalUse, applied bool) {
	if use == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	if applied {
		if s.audit != nil {
			c := use.change
			s.audit.Emit(ctx, "environment.change_applied", &c.AccountID, map[string]any{
				"change": c.ID, "environment_id": c.EnvironmentID, "kind": string(c.Kind),
			})
		}
		return
	}
	if store, ok := s.environmentChanges(); ok {
		if err := store.ReleaseApprovedChange(ctx, use.change.ID, use.at); err != nil {
			logCustomerFailure(s.log, "give back rollback approval", err)
		}
	}
}

// rollbackNeedsApprovalProblem refuses a rollback that would need a held
// change on a path that cannot record one.
func rollbackNeedsApprovalProblem(h *heldRollback, what string) *api.Problem {
	return api.ErrProtectedChangeNeedsApprover(h.environment.Slug, what)
}

// holdRollback records h and answers 428 with the held change.
func (s *server) holdRollback(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App, h *heldRollback) {
	ctx := r.Context()
	store, ok := s.environmentChanges()
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("held changes are unavailable"))
		return
	}
	policy, p := s.heldChangePolicy(ctx, h.environment)
	if p != nil {
		api.WriteProblem(w, p)
		return
	}
	owner := actorAccount(r, state.Account{})
	held, err := store.HoldRollback(ctx, state.EnvironmentChange{
		AccountID: h.environment.AccountID, ProjectID: h.environment.ProjectID, EnvironmentID: h.environment.ID,
		AppID: app.ID, RollbackDeploymentID: h.target.ID,
		Summary:              envapproval.EncodeRollbackSummary(s.rollbackSummary(ctx, app, h)),
		RequestedByAccountID: schedulerAccountID(r, owner), RequestedByPrincipal: releaseApprovalActorLabel(r, owner),
		ExpiresAt: time.Now().UTC().Add(policy.TTLOrDefault()),
	})
	if err != nil {
		logCustomerFailure(s.log, "record held rollback", err)
		api.WriteProblem(w, api.ErrInternal("Gregale could not record this rollback for approval.").WithHint("Retry in a moment."))
		return
	}
	s.auditDeploymentHeld(r, acct, app, held)
	// A held rollback answers like a held request, 428 with the change, so a
	// client that does not know held changes reports it as not done. The
	// requester repeats the rollback once it is approved (amendment 6).
	api.WriteProblem(w, s.heldRequestAnswer(r, app, held.Created))
}

func (s *server) rollbackSummary(ctx context.Context, app state.App, h *heldRollback) envapproval.RollbackSummary {
	summary := envapproval.RollbackSummary{Release: app.Slug, FromDeployment: h.currentID, To: deploymentRef(h.target)}
	if h.currentID != "" {
		if current, err := s.store.DeploymentByID(ctx, h.currentID); err == nil {
			summary.From = deploymentRef(current)
		}
	}
	return summary
}

// deploymentRef is a release's customer-facing handle: vN when it has a
// revision, else its id.
func deploymentRef(d state.Deployment) string {
	if d.Revision > 0 {
		return fmt.Sprintf("v%d", d.Revision)
	}
	return d.ID
}

// heldPlainRollback holds a plain rollback a caller who does not act
// directly asks for in a protected environment. It reports whether it
// answered the request.
func (s *server) heldPlainRollback(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App, req api.RollbackRequest) bool {
	if !s.mightHoldRollback(r.Context(), app) {
		return false
	}
	plan, problem := s.planRollback(r, acct, app, req)
	if problem != nil {
		// rollbackAppCore plans again and answers the same problem.
		return false
	}
	held, _, problem := s.rollbackHoldFor(r.Context(), app, plan.target, plan.current.ID)
	if problem != nil {
		api.WriteProblem(w, problem)
		return true
	}
	if held == nil {
		return false // rollbackAppCore claims an approval that lets it apply
	}
	s.holdRollback(w, r, acct, app, held)
	return true
}

// projectRollbackHoldProblem refuses a project rollback, or its undo, that
// would move a protected environment for someone who does not act directly:
// a project rollback cannot be held yet (ADR-20261205155648 amendment 5).
func (s *server) projectRollbackHoldProblem(ctx context.Context, plan state.ProjectRollbackRecord, what string) *api.Problem {
	for _, step := range plan.Steps {
		if step.Status != "planned" || step.AppID == "" || step.TargetID == "" {
			continue
		}
		app, err := s.store.AppByID(ctx, step.AppID)
		if err != nil {
			return api.ErrCapacity("could not read the project's apps")
		}
		if p := s.rollbackRefusalFor(ctx, app, state.Deployment{ID: step.TargetID, Scope: step.Scope}, step.CurrentID, what); p != nil {
			return p
		}
	}
	return nil
}

// mightHoldRollback reports, before a rollback is planned, whether it could
// be held: the flag is on, the app is in a project and the caller would not
// act directly in a protected environment. It spares owners and admins
// planning a rollback twice.
func (s *server) mightHoldRollback(ctx context.Context, app state.App) bool {
	if app.ProjectID == "" || !s.environmentApprovalsOn(app) {
		return false
	}
	if _, ok := s.environmentChanges(); !ok {
		return false
	}
	actor, p := s.environmentActor(ctx, app)
	return p != nil || !envapproval.ActsDirectly(actor)
}

// personRollbackTrigger reports whether a rollback with trigger is one a
// person or key asks for, which a protected environment holds. Automatic
// rollbacks never wait (decision 5).
func personRollbackTrigger(trigger string) bool {
	return trigger == state.RollbackTriggerManual || trigger == state.RollbackTriggerAlert
}
