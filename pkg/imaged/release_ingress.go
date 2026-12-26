package imaged

import (
	"context"
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/release"
	"github.com/onebox-faas/faas/pkg/state"
)

// refuseIngressMismatchSinceDeploy fails dep at go-live when it would share
// traffic with a release whose public proxy differs. apid checks this when it
// accepts the deploy, but another release can take the traffic while dep
// builds, and the gateway answers no request of an app whose serving releases
// disagree on their proxy.
func (h *Handler) refuseIngressMismatchSinceDeploy(ctx context.Context, app state.App, dep state.Deployment) (bool, error) {
	split := dep.TrafficPercentExplicit && dep.TrafficPercent > 0 && dep.TrafficPercent < 100
	if dep.Status == state.DeployLive || dep.CanaryTotalSteps <= 0 && !split {
		return false, nil
	}
	candidate, err := release.StoredIngress(dep.Sidecars)
	if err != nil {
		return false, fmt.Errorf("imaged: read release companions: %w", err)
	}
	serving, differs, err := release.IngressMismatch(ctx, h.store, dep.AppID, dep.Scope, dep.ID, candidate)
	if err != nil {
		return false, fmt.Errorf("imaged: compare release proxies before go-live: %w", err)
	}
	if !differs {
		return false, nil
	}
	p := api.ErrReleaseIngressMismatch(app.Slug, candidate.String(), serving.String())
	detail := p.Detail + " The serving release changed while this one was built; it did not go live. Deploy again, with `--rollout immediate` to change the proxy."
	if _, err := h.store.SetDeploymentFailed(ctx, dep.ID, p.Code, detail); err != nil {
		if errors.Is(err, state.ErrDeploymentActivationStale) {
			return true, nil
		}
		return true, fmt.Errorf("imaged: fail release with another proxy: %w", err)
	}
	h.log.Info("imaged: release refused at go-live, its public proxy differs from the serving release's", "deployment_id", dep.ID, "app_id", app.ID)
	h.notifyDeploymentState(ctx, dep.AppID, dep.ID, state.DeployFailed)
	return true, nil
}
