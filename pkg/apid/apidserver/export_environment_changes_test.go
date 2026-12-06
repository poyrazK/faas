package apidserver

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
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
