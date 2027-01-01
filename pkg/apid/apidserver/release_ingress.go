package apidserver

import (
	"context"
	"log/slog"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidsource"
	"github.com/onebox-faas/faas/pkg/apid/release"
	"github.com/onebox-faas/faas/pkg/state"
)

// deployIngressProblem refuses a deploy that would share traffic with a
// serving release whose public ingress differs. Call it once the request's
// companions are final and before a schedule parks the request.
func (s *server) deployIngressProblem(ctx context.Context, app state.App, req *api.CreateDeploymentRequest) *api.Problem {
	if !release.SharesTraffic(req) {
		return nil
	}
	return s.ingressProblem(ctx, app, req.Scope, "", release.IngressOf(req.Sidecars))
}

// trafficIngressProblem refuses to give a live release part of the traffic
// beside a serving release whose public ingress differs. All or none of the
// traffic leaves one ingress, so it is always allowed.
func (s *server) trafficIngressProblem(ctx context.Context, app state.App, d state.Deployment, percent int) *api.Problem {
	if percent <= 0 || percent >= 100 {
		return nil
	}
	candidate, err := release.StoredIngress(d.Sidecars)
	if err != nil {
		logCustomerFailure(s.log, "read release companions", err)
		return ingressReadProblem()
	}
	return s.ingressProblem(ctx, app, d.Scope, d.ID, candidate)
}

// enqueueIngressProblem is deployIngressProblem for a GitHub push or project
// apply, whose rollout the default release policy filled in. Neither deploys
// companions, so a canary beside a release behind a proxy is refused.
func enqueueIngressProblem(ctx context.Context, store any, log *slog.Logger, app state.App, scope string, params apidsource.EnqueueParams) *api.Problem {
	if params.CanaryTotalSteps == 0 {
		return nil
	}
	live, ok := store.(liveDeploymentReader)
	if !ok {
		return nil
	}
	candidate, err := release.StoredIngress(params.Sidecars)
	if err != nil {
		logCustomerFailure(log, "read release companions", err)
		return ingressReadProblem()
	}
	p := ingressProblem(ctx, live, log, app, scope, "", candidate)
	if p != nil && p.Code == api.CodeReleaseIngressMismatch {
		// A push and a project apply report only the detail.
		p.Detail += " GitHub pushes and project deploys do not include companions. Deploy this app with `gregale deploy`, which reads them from gregale.yaml, or drop the proxy on purpose with `gregale deploy --rollout immediate`."
	}
	return p
}

type liveDeploymentReader interface {
	LiveDeployments(context.Context, string) ([]state.Deployment, error)
}

func (s *server) ingressProblem(ctx context.Context, app state.App, scope, excludeID string, candidate release.Ingress) *api.Problem {
	return ingressProblem(ctx, s.store, s.log, app, scope, excludeID, candidate)
}

func ingressProblem(ctx context.Context, store liveDeploymentReader, log *slog.Logger, app state.App, scope, excludeID string, candidate release.Ingress) *api.Problem {
	serving, differs, err := release.IngressMismatch(ctx, store, app.ID, scope, excludeID, candidate)
	if err != nil {
		logCustomerFailure(log, "compare release ingress", err)
		return ingressReadProblem()
	}
	if !differs {
		return nil
	}
	return api.ErrReleaseIngressMismatch(app.Slug, candidate.String(), serving.String())
}

func ingressReadProblem() *api.Problem {
	return api.ErrInternal("Gregale could not compare this release's public proxy with the serving release's.").WithHint("Retry in a moment.")
}
