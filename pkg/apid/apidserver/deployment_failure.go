package apidserver

import (
	"cmp"
	"context"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) withDeploymentFailureEvidence(ctx context.Context, deployment api.DeploymentResponse) api.DeploymentResponse {
	if deployment.Status != string(state.DeployFailed) {
		return deployment
	}
	evidence := &api.DeploymentFailureEvidence{Stage: api.FailedDeploymentStage(deployment)}
	deployment.FailureEvidence = evidence
	live, err := s.store.LiveDeployments(ctx, deployment.AppID)
	if err != nil {
		return deployment
	}
	serving := make([]api.DeploymentServingRelease, 0, len(live))
	scope := cmp.Or(deployment.Scope, api.DefaultEnvScope)
	for _, release := range live {
		if release.ID != deployment.ID && cmp.Or(release.Scope, api.DefaultEnvScope) == scope && release.TrafficPercent > 0 {
			serving = append(serving, api.DeploymentServingRelease{
				DeploymentID: release.ID, Revision: release.Revision, TrafficPercent: release.TrafficPercent,
			})
		}
	}
	evidence.ServingReleases = &serving
	return deployment
}
