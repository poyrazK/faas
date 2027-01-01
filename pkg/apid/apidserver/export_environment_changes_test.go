package apidserver

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/state"
)

// DeploymentHoldForTest runs the deploy-time hold decision of a protected
// environment (ADR-20261205155648): the change a held deploy records, and
// whether it is held.
func (s *server) DeploymentHoldForTest(r *http.Request, app state.App, req *api.CreateDeploymentRequest) (state.EnvironmentChange, bool, *api.Problem) {
	hold, p := s.deploymentHold(r, app, req)
	if hold == nil {
		return state.EnvironmentChange{}, false, p
	}
	return hold.change, true, p
}

// GitHubPushHoldForTest runs the GitHub bridge's hold decision for a push.
func (s *server) GitHubPushHoldForTest(ctx context.Context, app state.App, scope string) (state.EnvironmentChange, bool, *api.Problem) {
	hold, p := s.githubPushHold(ctx, app, githubPush{Scope: scope, Login: "octocat", CommitSHA: "abc123"})
	if hold == nil {
		return state.EnvironmentChange{}, false, p
	}
	return hold.change, true, p
}

// StageHeldManifestForTest stages m for a production deploy as the source
// paths do: marked held when the caller's deploy is held, which stages it
// without traffic.
func (s *server) StageHeldManifestForTest(r *http.Request, acct state.Account, app state.App, m *gregalemanifest.Manifest) (bool, *api.Problem) {
	req := &api.CreateDeploymentRequest{}
	hold, p := s.deploymentHold(r, app, req)
	if p != nil {
		return false, p
	}
	sched := &releaseSchedule{hold: hold}
	rollout := state.Deployment{AppID: app.ID, Scope: state.DefaultEnvScope, TrafficPercentExplicit: hold != nil}
	_, p = s.stageSourceDeploymentManifest(sched.stageRequest(r), acct, app, m, rollout, true)
	return hold != nil, p
}

// ApplyBridgeSettingsForTest applies a push's gregale.yaml settings as the
// GitHub bridge does; heldIn names the environment a held push waits in.
func (s *server) ApplyBridgeSettingsForTest(ctx context.Context, acct state.Account, app state.App, m *gregalemanifest.Manifest, heldIn string) *api.Problem {
	_, _, p := s.applyBridgeSourceSettings(ctx, acct, app, m, sourcePush{HeldIn: heldIn})
	return p
}

// ApplyBridgeScopeForTest is ApplyBridgeSettingsForTest for a push that
// deploys to the scope at once.
func (s *server) ApplyBridgeScopeForTest(ctx context.Context, acct state.Account, app state.App, m *gregalemanifest.Manifest, scope string) *api.Problem {
	_, _, p := s.applyBridgeSourceSettings(ctx, acct, app, m, sourcePush{Scope: scope})
	return p
}

// CaptureMailForTest replaces the mailer; the returned func lists what was
// sent as "to: subject".
func (s *server) CaptureMailForTest() func() []string {
	m := &recordingMailer{}
	s.mailer = m
	return func() []string {
		var out []string
		for _, msg := range m.snapshot() {
			out = append(out, strings.Join(msg.To, ",")+": "+msg.Subject)
		}
		return out
	}
}

// AnnounceHeldForTest announces a held deploy as its audit does.
func (s *server) AnnounceHeldForTest(ctx context.Context, app state.App, held state.DeploymentHoldResult) {
	s.announceHeldChange(ctx, app, held)
}

// RecordEnvironmentDecisionForTest audits and announces a decided change.
func (s *server) RecordEnvironmentDecisionForTest(ctx context.Context, acct state.Account, decided state.EnvironmentChange, appSlug string, approve bool) {
	s.recordEnvironmentDecision(ctx, acct, decided, appSlug, approve)
}

// SweepExpiredEnvironmentChangesForTest runs one expiry sweep.
func (s *server) SweepExpiredEnvironmentChangesForTest(ctx context.Context, now time.Time) int {
	return s.sweepExpiredEnvironmentChanges(ctx, now)
}

// ProtectedChangeProblemForTest runs the protected-environment change guard
// (ADR-20261205155648 slices 3–4) for r addressed to pattern on app, as
// appaccess hands it over for a company app, in front of a handler that
// succeeds.
func (s *server) ProtectedChangeProblemForTest(r *http.Request, pattern string, app state.App) *api.Problem {
	return s.ProtectedChangeRunForTest(r, pattern, app, http.StatusOK)
}

// ProtectedChangeRunForTest is ProtectedChangeProblemForTest in front of a
// handler that answers status.
func (s *server) ProtectedChangeRunForTest(r *http.Request, pattern string, app state.App, status int) *api.Problem {
	r.Pattern = pattern
	r = r.WithContext(appaccess.WithBindingGrant(r.Context(), app, state.Account{ID: app.AccountID}))
	change, ok := protectedChangeRoutes[protectedChangePattern(pattern)]
	if !ok {
		return nil
	}
	p, use := s.protectedChangeProblem(r, change)
	if p == nil {
		s.settleApproval(r, use, succeeded(status))
	}
	return p
}

// ProtectedChangeTablesForTest returns the guard's held and exempt routes.
func ProtectedChangeTablesForTest() (held map[string]string, exempt map[string]string) {
	held = map[string]string{}
	for pattern, change := range protectedChangeRoutes {
		held[pattern] = string(change)
	}
	return held, protectedChangeExempt
}

// RollbackHoldForTest runs the protected-environment rollback decision
// (ADR-20261205155648 slice 2): whether a rollback of app to target while
// currentID serves waits for approval.
func (s *server) RollbackHoldForTest(ctx context.Context, app state.App, target state.Deployment, currentID string) (bool, *api.Problem) {
	held, _, p := s.rollbackHoldFor(ctx, app, target, currentID)
	return held != nil, p
}

// UseRollbackApprovalForTest decides a rollback about to apply, as the
// rollback paths do, and settles a claimed approval with applied.
func (s *server) UseRollbackApprovalForTest(ctx context.Context, app state.App, target state.Deployment, currentID string, applied bool) *api.Problem {
	use, p := s.useRollbackApproval(ctx, app, target, currentID)
	if p == nil {
		s.settleRollbackApproval(ctx, use, applied)
	}
	return p
}

// RollbackRefusalForTest runs the check a rollback that restores databases
// meets.
func (s *server) RollbackRefusalForTest(ctx context.Context, app state.App, target state.Deployment, currentID string) *api.Problem {
	return s.rollbackRefusalFor(ctx, app, target, currentID, "a rollback that restores databases")
}

// HoldRollbackForTest records a held rollback for r's caller and returns
// the response it writes.
func (s *server) HoldRollbackForTest(w http.ResponseWriter, r *http.Request, app state.App, target state.Deployment, currentID string) {
	held, _, p := s.rollbackHoldFor(r.Context(), app, target, currentID)
	if p != nil || held == nil {
		api.WriteProblem(w, api.ErrValidation("rollback is not held"))
		return
	}
	s.holdRollback(w, r, state.Account{ID: app.AccountID}, app, held)
}

// ProjectRollbackHoldProblemForTest runs the protected-environment check a
// project rollback start meets.
func (s *server) ProjectRollbackHoldProblemForTest(ctx context.Context, steps []api.ProjectRollbackStep) *api.Problem {
	var plan state.ProjectRollbackRecord
	plan.Steps = steps
	return s.projectRollbackHoldProblem(ctx, plan, "a project rollback")
}
