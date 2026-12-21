// adr: 20261216093500
package agents

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type preparedChange struct {
	body    any
	summary string
}

func (a *AppChanges) prepare(ctx context.Context, c *CallbackCaller, app state.App, args changeArgs, route string) (preparedChange, *api.Problem) {
	if route == envRoute {
		return a.environment(ctx, app, args)
	}
	if mode := app.Manifest.ExecutionMode; mode != "" && mode != api.ExecutionModeRequest {
		return preparedChange{}, api.ErrValidation("Requires a request app.")
	}
	if route == responseRoute {
		return a.Releases.responsePlan(ctx, app, args)
	}
	review, err := a.Store.ReadReleaseReview(ctx, app.ID, api.DefaultEnvScope)
	if err != nil || review.AppID != app.ID || review.EnvironmentID != "" || review.Protected ||
		(review.Scope != "" && review.Scope != api.DefaultEnvScope) || (route != promotionRoute && len(review.ServingDeploymentIDs) > 1) {
		return preparedChange{}, api.ErrCapacity("A current standalone release review is required.")
	}
	if route == scaleRoute {
		return a.scale(c.Account, app, review, args)
	}
	if !c.Account.EmailVerified() {
		return preparedChange{}, api.ErrEmailVerificationRequired()
	}
	if !c.Account.Plan.TrafficSplitAllowed() {
		return preparedChange{}, api.ErrPlanTrafficSplitNotAllowed(c.Account.Plan)
	}
	if route == promotionRoute {
		return a.Releases.promotion(ctx, c.Account, app, review, args.Deployment)
	}
	zero := 0
	return preparedChange{
		body:    api.CreateDeploymentRequest{Image: args.Image, Scope: api.DefaultEnvScope, TrafficPercent: &zero, ExpectedReview: &review},
		summary: fmt.Sprintf("Stage %s on %s with zero traffic.", args.Image, app.Slug),
	}, nil
}

func (a *AppChanges) scale(account state.Account, app state.App, review api.AppReleaseReview, args changeArgs) (preparedChange, *api.Problem) {
	if len(review.ServingDeploymentIDs) != 1 || review.ServingDeploymentIDs[0] != review.LatestDeploymentID {
		return preparedChange{}, api.NewProblem(409, api.CodeDeploySettingsConflict, "Review the active release", "Scaling requires the latest release to serve alone.")
	}
	previous := a.Policy(app.ScalingPolicy)
	snapshot := api.DeploySettingsSnapshot(api.AppResponse{ScalingPolicy: previous})
	minimum, maximum := app.MinInstances, 0
	if previous != nil {
		minimum, maximum = previous.MinInstances, previous.MaxInstances
	}
	summary := fmt.Sprintf("Scale %s from min %d, max %d to min %d, max %d. Zero max means plan default. Costs may change.",
		app.Slug, minimum, maximum, *args.Min, *args.Max)
	next := ScalingBounds(previous, *args.Min, *args.Max)
	req := api.UpdateAppRequest{ScalingPolicy: &next, SetScalingPolicy: true, DeploySettingsCondition: &api.AppDeploySettingsCondition{
		ExpectedAppID: app.ID, ExpectedDeploymentID: review.LatestDeploymentID,
		ExpectedSettings: map[string]json.RawMessage{"scaling_policy": snapshot["scaling_policy"]},
	}}
	if err := req.DeploySettingsCondition.Validate(req); err != nil {
		return preparedChange{}, api.ErrValidation("Invalid scaling change.")
	}
	if p := a.CheckScale(account, app, &req); p != nil {
		return preparedChange{}, p
	}
	return preparedChange{body: req, summary: summary}, nil
}

// ScalingBounds is the same policy replacement for estimates and writes.
// Match the CLI defaults only for absent cooldowns in new or legacy policies.
func ScalingBounds(previous *api.ScalingPolicy, minimum, maximum int) api.ScalingPolicy {
	var next api.ScalingPolicy
	if previous != nil {
		next = *previous
	}
	if next.ScaleOutCooldownS == 0 {
		next.ScaleOutCooldownS = 5
	}
	if next.ScaleInCooldownS == 0 {
		next.ScaleInCooldownS = 60
	}
	next.MinInstances, next.MaxInstances = minimum, maximum
	return next
}

func (a *AppChanges) environment(ctx context.Context, app state.App, args changeArgs) (preparedChange, *api.Problem) {
	revisions, err := a.Store.ListConfigRevisions(ctx, app.ID, api.DefaultEnvScope, 1)
	if err != nil {
		return preparedChange{}, api.ErrCapacity("Cannot read the configuration revision.")
	}
	var revision int64
	if len(revisions) > 0 {
		revision = revisions[0].Revision
	}
	// The native request ID is derived from the approved intent at dispatch.
	req := api.EnvBatchRequest{ExpectedAppID: app.ID, ExpectedRevision: &revision}
	summary := fmt.Sprintf("Delete public variable %s on %s at revision %d.", args.Key, app.Slug, revision)
	if args.Action == "delete" {
		req.Delete = []string{args.Key}
	} else {
		req.Values = map[string]string{args.Key: args.Value}
		summary = fmt.Sprintf("Set public variable %s=%q on %s at revision %d.", args.Key, args.Value, app.Slug, revision)
	}
	return preparedChange{body: req, summary: summary}, nil
}

func (p preparedChange) reviewID(route string, app state.App) (string, error) {
	// Hash the native preconditions as well as the exact desired change.
	data, err := json.Marshal([]any{"hosted-app-plan-v1", app.ID, app.Slug, route, p.body, p.summary})
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:]), nil
}

func (h *Handler) reviewChange(ctx context.Context, c *CallbackCaller, app state.App, org string, g CallbackToken, inv rapInvocation, args changeArgs) (any, error) {
	a := h.Observations.Changes
	route, read := deployRoute, reviewRoute
	switch inv.Operation {
	case listDeployments, getDeployment, getPromotion:
		return a.Releases.read(ctx, c, app, inv.Operation, args)
	case requestResponse:
		route, read = responseRoute, summaryRoute
	case planPromotion, requestPromotion:
		if !c.Observe(ctx, app, summaryRoute) || !c.Observe(ctx, app, promotionReceiptRoute) {
			return nil, state.ErrNotFound
		}
		route = promotionRoute
	case planScaling, requestScaling:
		route = scaleRoute
	case planEnv, requestEnv:
		if !c.Production.EnvWrite {
			return nil, state.ErrNotFound
		}
		route, read = envRoute, revisionsRoute
	}
	if !c.Observe(ctx, app, read) || !c.Observe(ctx, app, route) {
		return nil, state.ErrNotFound
	}
	if args.Review == "" && route != responseRoute {
		plan, p := a.prepare(ctx, c, app, args, route)
		if p != nil {
			return changeBlocked(p), nil
		}
		id, err := plan.reviewID(route, app)
		if err != nil {
			return nil, err
		}
		result := map[string]any{"status": "planned", "app": app.Slug, "review_id": id, "summary": plan.summary, "requires_approval": true}
		if route == scaleRoute && h.Observations.CostsEnabled && c.Inventory != nil {
			if estimate, err := c.Inventory.scalingEstimate(ctx, c, app, *args.Min, *args.Max); err == nil {
				result["cost"] = estimate
			}
		}
		if traffic, ok := plan.body.(api.UpdateDeploymentTrafficRequest); ok {
			result["deployment_id"] = args.Deployment
			result["previous_deployment_id"] = *traffic.ExpectedServingDeploymentID
			result["traffic_percent"] = traffic.TrafficPercent
		}
		return result, nil
	}
	return h.authorizeChange(ctx, c, app, org, g, inv, args, route)
}

func (h *Handler) authorizeChange(ctx context.Context, c *CallbackCaller, app state.App, org string, g CallbackToken, inv rapInvocation, args changeArgs, route string) (any, error) {
	want := c.Production.approval(g, org, inv.ID, "gregale-app-change-v1")
	if args.Approval != "" {
		if want.ID == args.Approval {
			return nil, state.ErrInvalidArgument
		}
		want.ID = args.Approval
	}
	method, path, _ := strings.Cut(route, " ")
	want.Method, want.Path = method, strings.NewReplacer("{slug}", app.Slug, "{id}", args.Deployment, "{deployment}", args.Deployment).Replace(path)
	// The caller supplies the plan fingerprint, never the prior state or body.
	resume := args.Approval != ""
	args.App, args.Approval = app.Slug, ""
	data, _ := json.Marshal([]any{want.ID, want.KeyID, want.AccountID, org, app.ID, route, args, g.EndpointID, g.ThreadID,
		g.IssuedAt.UTC().Format(time.RFC3339Nano), g.ExpiresAt.UTC().Format(time.RFC3339Nano)})
	digest := sha256.Sum256(append([]byte("gregale-app-change-v1\x00"), data...))
	want.BodySHA256 = digest[:]
	return h.submitChange(ctx, c, g, app, args, route, want, resume)
}

func (h *Handler) submitChange(ctx context.Context, c *CallbackCaller, g CallbackToken, app state.App, args changeArgs, route string, want state.AgentApproval, resume bool) (any, error) {
	a := h.Observations.Changes
	var plan preparedChange
	check := func() *api.Problem {
		next, p := a.prepare(ctx, c, app, args, route)
		if p != nil {
			return p
		}
		id, err := next.reviewID(route, app)
		// A probe has no separate plan. Its exact app, deployment and GET
		// path are part of the approval digest and the target is rechecked.
		if err != nil || (route != responseRoute && id != args.Review) || len(next.summary) > api.MaxAgentReasonChars {
			return api.NewProblem(409, "review_changed", "Plan changed", "Plan the change again.")
		}
		plan = next
		return nil
	}
	if !resume {
		return c.Production.propose(ctx, want, func(request *state.AgentApproval) *api.Problem {
			if p := check(); p != nil {
				return p
			}
			request.Reason = plan.summary
			return nil
		})
	}
	// Keep native attempt identities separate from public approval IDs.
	id := uuid.UUID(want.BodySHA256[:16])
	id[6], id[8] = (id[6]&15)|0x80, (id[8]&63)|0x80
	progress := func() (any, error) { return a.receipt(ctx, app, want.ID, id.String(), route, args), nil }
	return h.resumeProduction(ctx, g, c, app, want, productionWrite{
		route: route, check: check, progress: progress,
		execute: func() (any, error) {
			if req, ok := plan.body.(api.DeploymentResponseCheckRequest); ok {
				return a.Releases.checkResponse(ctx, app, args, req, want.ID), nil
			}
			if p := c.Production.Apply(ctx, c.Account, app, id.String(), plan.body); p != nil && p.Status >= 400 && p.Status < 500 {
				return changeBlocked(p), nil
			}
			return progress()
		},
	})
}

// A consumed approval is never dispatched again. Only durable receipts or
// a fresh comparison can confirm an outcome after a lost response.
func (a *AppChanges) receipt(ctx context.Context, app state.App, approval, id, route string, args changeArgs) map[string]any {
	out := map[string]any{"status": "unknown", "approval_id": approval}
	switch route {
	case promotionRoute:
		out = a.Releases.receipt(ctx, app, strings.ReplaceAll(id, "-", ""), args.Deployment)
		out["approval_id"] = approval
	case responseRoute:
		// Responses are ephemeral. Never reissue a consumed GET.
		out["deployment_id"] = args.Deployment
	case deployRoute:
		attempt := strings.ReplaceAll(id, "-", "")
		out["attempt_id"] = attempt
		r, err := a.Store.DeploymentSubmission(ctx, app.ID, attempt)
		if err == nil && r.AttemptID == attempt && r.AppID == app.ID && r.DeploymentID != "" {
			out["status"], out["deployment_id"] = "accepted", r.DeploymentID
		}
	case envRoute:
		out["request_id"] = id
		r, err := a.Store.EnvBatchReceipt(ctx, app.AccountID, app.ID, api.DefaultEnvScope, id, "")
		if err == nil && r.AppID == app.ID && r.RequestID == id && r.Scope == api.DefaultEnvScope {
			out["status"], out["revision"] = "applied", r.ConfigChange.Revision
		}
	case scaleRoute:
		current, err := a.Store.AppByID(ctx, app.ID)
		if err == nil && current.ID == app.ID && current.AccountID == app.AccountID && current.ScalingPolicy != nil &&
			current.ScalingPolicy.MinInstances == *args.Min && current.ScalingPolicy.MaxInstances == *args.Max {
			out["status"], out["min_instances"], out["max_instances"] = "bounds_match", *args.Min, *args.Max
		}
	}
	return out
}
