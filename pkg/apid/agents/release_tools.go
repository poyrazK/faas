// adr: 20261216153300
package agents

import (
	"context"
	"fmt"
	"path"
	"regexp"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	listDeployments  = "gregale_list_deployments"
	getDeployment    = "gregale_get_deployment"
	requestResponse  = "gregale_request_response_check"
	planPromotion    = "gregale_plan_promotion"
	requestPromotion = "gregale_request_promotion"
	getPromotion     = "gregale_get_promotion"

	listDeploymentsRoute  = "GET /v1/apps/{slug}/deployments"
	responseRoute         = "POST /v1/apps/{slug}/deployments/{deployment}/response-check"
	promotionRoute        = "PATCH /v1/deployments/{id}/traffic"
	promotionReceiptRoute = "GET /v1/apps/{slug}/deployment-promotions/{attempt_id}"
)

type ReleaseStore interface {
	state.DeploymentPromotionReceiptStore
	DeploymentByID(context.Context, string) (state.Deployment, error)
	ListDeploymentsForApp(context.Context, string, int, int) ([]state.Deployment, error)
}

// ReleaseTools uses native, scoped reads and an exact-target response check.
// The only traffic writer is the existing reviewed production dispatch.
type ReleaseTools struct {
	Store     ReleaseStore
	Preflight func(context.Context, state.Account, state.App, state.Deployment) *api.Problem
	Probe     func(context.Context, string, string, api.DeploymentResponseCheckRequest) (api.DeploymentResponseCheckResult, *api.Problem)
}

var releasePath = regexp.MustCompile("^/[A-Za-z0-9_./~-]{0,95}$")

func releaseTools() []rapTool {
	app := map[string]any{"type": "string", "description": "Standalone personal app slug. Defaults to the inbox app."}
	id := map[string]any{"type": "string", "description": "Exact deployment ID from a deployment receipt or gregale_list_deployments."}
	approval := map[string]any{"type": "string", "format": "uuid", "description": "Resume this exact approved request with a fresh call ID."}
	return []rapTool{
		objectTool(listDeployments, "List recent production deployments with status and traffic. Use next_offset for older entries.", map[string]any{
			"app": app, "offset": map[string]any{"type": "integer", "minimum": 0, "maximum": 10000},
		}),
		objectTool(getDeployment, "Read one deployment's build status, materialization and traffic without waking it.", map[string]any{"app": app, "deployment_id": id}, "deployment_id"),
		objectTool(requestResponse, "Request owner approval for one GET to the exact live deployment. May wake it. Returns only HTTP status. Resume with approval_id.", map[string]any{
			"app": app, "deployment_id": id, "path": map[string]any{"type": "string", "pattern": releasePath.String(), "description": "Public app-relative check path without secrets, query or fragment."}, "approval_id": approval,
		}, "deployment_id", "path"),
		objectTool(planPromotion, "Check the latest zero-traffic deployment against the serving release and promotion gates. No traffic change.", map[string]any{"app": app, "deployment_id": id}, "deployment_id"),
		objectTool(requestPromotion, "Request owner approval to move 100% of traffic to the planned deployment. Resume with approval_id. Never retry an unknown result as a new request.", map[string]any{
			"app": app, "deployment_id": id, "review_id": map[string]any{"type": "string", "pattern": "^[0-9a-f]{64}$"}, "approval_id": approval,
		}, "deployment_id", "review_id"),
		objectTool(getPromotion, "Read a retained promotion receipt by attempt_id. Acceptance does not prove current traffic or health.", map[string]any{
			"app": app, "attempt_id": map[string]any{"type": "string", "pattern": "^[0-9a-f]{32}$"},
		}, "attempt_id"),
	}
}

func validReleaseArgs(op string, a changeArgs) bool {
	switch op {
	case listDeployments:
		return a.Offset >= 0 && a.Offset <= 10000
	case getPromotion:
		return api.ValidDeploymentAttemptID(a.Attempt)
	case requestResponse:
		return api.ValidDeploymentResponseCheckID(a.Deployment) && releasePath.MatchString(a.Path) &&
			path.Clean(a.Path) == a.Path && api.ValidStagedProductionVerificationPath(a.Path)
	case getDeployment, planPromotion, requestPromotion:
		return api.ValidDeploymentResponseCheckID(a.Deployment)
	}
	return false
}

func releaseInfo(d state.Deployment) map[string]any {
	return map[string]any{
		"deployment_id": d.ID, "revision": d.Revision, "created_at": d.CreatedAt.UTC(),
		"status": d.Status, "rollout": d.RolloutState, "traffic_percent": d.TrafficPercent,
		"materialized": d.RootfsKey != "" && d.ImageDigest != "", "live": d.Status == state.DeployLive,
	}
}

func (r *ReleaseTools) target(ctx context.Context, app state.App, id string) (state.Deployment, error) {
	d, err := r.Store.DeploymentByID(ctx, id)
	if err != nil || d.ID != id || !productionRelease(d, app.ID) || d.DeletedAt != nil {
		return state.Deployment{}, state.ErrNotFound
	}
	return d, nil
}

func (r *ReleaseTools) read(ctx context.Context, c *CallbackCaller, app state.App, op string, args changeArgs) (any, error) {
	switch op {
	case getDeployment:
		if !c.Observe(ctx, app, summaryRoute) {
			return nil, state.ErrNotFound
		}
		d, err := r.target(ctx, app, args.Deployment)
		if err != nil {
			return nil, err
		}
		return releaseInfo(d), nil
	case getPromotion:
		if !c.Observe(ctx, app, promotionReceiptRoute) {
			return nil, state.ErrNotFound
		}
		return r.receipt(ctx, app, args.Attempt, ""), nil
	case listDeployments:
		if !c.Observe(ctx, app, listDeploymentsRoute) {
			return nil, state.ErrNotFound
		}
		const page = 8
		rows, err := r.Store.ListDeploymentsForApp(ctx, app.ID, page+1, args.Offset)
		if err != nil {
			return nil, err
		}
		items := []map[string]any{}
		for _, d := range rows[:min(page, len(rows))] {
			if productionRelease(d, app.ID) && d.DeletedAt == nil && api.ValidDeploymentResponseCheckID(d.ID) {
				items = append(items, releaseInfo(d))
			}
		}
		out := map[string]any{"app": app.Slug, "deployments": items}
		if len(rows) > page && args.Offset+page <= 10000 {
			out["next_offset"] = args.Offset + page
		}
		return out, nil
	}
	return nil, state.ErrNotFound
}

func (r *ReleaseTools) receipt(ctx context.Context, app state.App, attempt, expected string) map[string]any {
	out := map[string]any{"status": "unknown", "attempt_id": attempt}
	rec, err := r.Store.DeploymentPromotionReceipt(ctx, app.ID, attempt)
	if err != nil || rec.AppID != app.ID || rec.AttemptID != attempt || rec.Scope != api.DefaultEnvScope ||
		rec.ProjectID != "" || rec.EnvironmentID != "" || !api.ValidDeploymentResponseCheckID(rec.DeploymentID) ||
		expected != "" && rec.DeploymentID != expected {
		return out
	}
	out["status"], out["deployment_id"] = "accepted", rec.DeploymentID
	out["previous_deployment_id"], out["accepted_at"] = rec.ExpectedServingDeploymentID, rec.AcceptedAt
	return out
}

func (r *ReleaseTools) promotion(ctx context.Context, acct state.Account, app state.App, review api.AppReleaseReview, id string) (preparedChange, *api.Problem) {
	if review.Scope != api.DefaultEnvScope || review.ProjectID != "" || review.ConfigurationHash == "" ||
		review.LatestDeploymentID != id || len(review.ServingDeploymentIDs) > 1 {
		return preparedChange{}, api.NewProblem(409, api.CodeReleaseReviewChanged, "Review the release", "Promotion requires the latest staged candidate without a traffic split.")
	}
	candidate, err := r.target(ctx, app, id)
	if err != nil || candidate.Status != state.DeployLive || candidate.TrafficPercent != 0 ||
		candidate.RootfsKey == "" || candidate.ImageDigest == "" || state.AbortedCanaryCandidate(candidate) {
		return preparedChange{}, api.ErrValidation("The latest candidate must be live, materialized and at zero traffic.")
	}
	// A non-nil pointer to "" tells the native transaction to require
	// zero serving predecessors. Omitting the pointer would lose the guard.
	current := ""
	summary := fmt.Sprintf("Start serving 100%% of production traffic on %s with %s. No deployment is serving.", app.Slug, id)
	if len(review.ServingDeploymentIDs) == 1 {
		current = review.ServingDeploymentIDs[0]
		serving, err := r.target(ctx, app, current)
		if err != nil || !api.ValidDeploymentResponseCheckID(current) || current == id || serving.Status != state.DeployLive || serving.TrafficPercent != 100 {
			return preparedChange{}, api.ErrValidation("A single production deployment must be serving all traffic.")
		}
		summary = fmt.Sprintf("Move 100%% of production traffic on %s from %s to %s.", app.Slug, current, id)
	}
	if p := r.Preflight(ctx, acct, app, candidate); p != nil {
		return preparedChange{}, p
	}
	req := api.UpdateDeploymentTrafficRequest{TrafficPercent: 100, ExpectedServingDeploymentID: &current, ExpectedReview: &review}
	return preparedChange{body: req, summary: summary}, nil
}

func (r *ReleaseTools) responsePlan(ctx context.Context, app state.App, args changeArgs) (preparedChange, *api.Problem) {
	d, err := r.target(ctx, app, args.Deployment)
	req := api.DeploymentResponseCheckRequest{AppID: app.ID, Scope: api.DefaultEnvScope, Path: args.Path}
	if err != nil || d.Status != state.DeployLive || req.Validate() != nil {
		return preparedChange{}, api.ErrValidation("An exact live production deployment is required.")
	}
	return preparedChange{body: req, summary: fmt.Sprintf("Send one GET %s to %s deployment %s. May wake the app. Return HTTP status only.", args.Path, app.Slug, d.ID)}, nil
}

func (r *ReleaseTools) checkResponse(ctx context.Context, app state.App, args changeArgs, req api.DeploymentResponseCheckRequest, approval string) map[string]any {
	out := map[string]any{"approval_id": approval, "deployment_id": args.Deployment, "status": "unknown"}
	result, p := r.Probe(ctx, app.Slug, args.Deployment, req)
	if p == nil && result.Matches(req, args.Deployment) {
		out["status"], out["http_status"] = "checked", result.HTTPStatus
		out["http_2xx"], out["public_access_verified"] = result.HTTPStatus >= 200 && result.HTTPStatus < 300, false
	}
	return out
}
