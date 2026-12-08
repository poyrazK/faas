package apidserver

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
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
