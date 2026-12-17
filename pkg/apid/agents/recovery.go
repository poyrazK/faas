// adr: 20261216063414
package agents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apphealth"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	planRollback    = "gregale_plan_rollback"
	requestRollback = "gregale_request_rollback"
	verifyRelease   = "gregale_verify_release"
)

func recoveryTools(app, id map[string]any) []rapTool {
	const current, target = "expected_current_deployment_id", "target_deployment_id"
	return []rapTool{
		objectTool(planRollback, "Check one production rollback pair without changing traffic. Requires a personal agent key.", map[string]any{"app": app, current: id, target: id}, current, target),
		objectTool(requestRollback, "Request human approval for a checked rollback. To resume after review, send the same pair and approval_id in a new call. Never retry an unknown outcome as a new request.", map[string]any{"app": app, current: id, target: id, "approval_id": id}, current, target),
		objectTool(verifyRelease, "Check whether an exact production deployment is the only healthy serving release with ready capacity. Does not send an HTTP probe.", map[string]any{"app": app, "deployment_id": id}, "deployment_id"),
	}
}

func (o *Observations) verify(ctx context.Context, account state.Account, app state.App, id string) (any, error) {
	d, err := o.Store.DeploymentByID(ctx, id)
	if err != nil || d.ID != id || !productionRelease(d, app.ID) || app.PreviewOfSlug != "" {
		return nil, state.ErrNotFound
	}
	a := o.Health(ctx, account, app)
	capacity := a.Capacity
	verified := d.Status == state.DeployLive && d.TrafficPercent == 100 && a.AppID == app.ID && a.Scope == api.DefaultEnvScope &&
		a.Current(time.Now()) && a.Status == apphealth.Healthy && len(a.ServingDeploymentIDs) == 1 && a.ServingDeploymentIDs[0] == id &&
		capacity.Known && capacity.Ready > 0 && capacity.Ready >= capacity.Required && capacity.Unknown == 0 && capacity.Unready == 0
	return map[string]any{"deployment_id": id, "health": healthEvidence(a), "verified_serving": verified, "application_response_verified": false}, nil
}

// ProductionAccess binds the authenticated key and the native guarded write
// functions to this request. A callback URL alone cannot supply these.
type ProductionAccess struct {
	KeyID, AgentName string
	Store            interface {
		state.AgentApprovalStore
		GetAPIKey(context.Context, string, string) (state.APIKey, error)
		ConsumeHostedAgentApproval(context.Context, state.AgentApproval, state.HostedApprovalScope) error
		OrgByPersonalAccount(context.Context, string) (state.Org, error)
		GetCheckedRollback(context.Context, string, string, string) (api.RollbackOperation, error)
	}
	KeyOrgID  string
	EnvWrite  bool
	Apply     func(context.Context, state.Account, state.App, string, any) *api.Problem
	ReviewURL func(string) string
	Check     func(context.Context, state.App, api.RollbackRequest) ([]api.BindingCheckFinding, *api.Problem)
	Start     func(context.Context, state.Account, state.App, api.RollbackRequest) (api.RollbackOperation, *api.Problem)
}

func (c *CallbackCaller) personalProduction(ctx context.Context, app state.App, g CallbackToken) (string, error) {
	r := c.Production
	if r == nil || r.KeyID == "" || c.AppID != "" || c.Account.ID != g.AccountID || g.IssuerOrgID != "" ||
		app.AccountID != g.AccountID || app.PreviewOfSlug != "" || app.Status != state.AppActive {
		return "", state.ErrNotFound
	}
	org, err := r.Store.OrgByPersonalAccount(ctx, g.AccountID)
	if err != nil || !org.Personal || org.ID == "" || app.OrgID != "" && app.OrgID != org.ID || r.KeyOrgID != "" && r.KeyOrgID != org.ID {
		return "", state.ErrNotFound
	}
	return org.ID, nil
}

func (h *Handler) rollback(ctx context.Context, c *CallbackCaller, app state.App, g CallbackToken, inv rapInvocation, args observationArgs) (any, error) {
	r := c.Production
	current, target := args["expected_current_deployment_id"], args["target_deployment_id"]
	mode := app.Manifest.ExecutionMode
	org, err := c.personalProduction(ctx, app, g)
	if err != nil || (mode != "" && mode != api.ExecutionModeRequest && mode != api.ExecutionModeService) ||
		!c.Observe(ctx, app, "GET /v1/apps/{slug}/rollbacks/preflight") || !c.Observe(ctx, app, "POST /v1/apps/{slug}/rollback") {
		return nil, state.ErrNotFound
	}
	if current == target {
		return nil, state.ErrInvalidArgument
	}
	req := api.RollbackRequest{ExpectedCurrentDeploymentID: &current, TargetDeploymentID: &target}
	if inv.Operation == planRollback {
		warnings, problem := r.Check(ctx, app, req)
		if problem != nil {
			return changeBlocked(problem), nil
		}
		codes := []string{}
		for _, warning := range warnings {
			codes = append(codes, warning.Code)
		}
		return map[string]any{"status": "eligible", "requires_approval": true, "warning_codes": codes, "app": app.Slug,
			"expected_current_deployment_id": current, "target_deployment_id": target}, nil
	}
	want := r.approval(g, org, inv.ID, "gregale-rollback-v1")
	want.Method, want.Path = http.MethodPost, "/v1/apps/"+app.Slug+"/rollback"
	want.Reason = "Change production traffic for " + app.Slug + " from " + current + " to " + target + ". No database restore."
	if id := args["approval_id"]; id != "" {
		if id == want.ID {
			return nil, state.ErrInvalidArgument
		}
		want.ID = id
	}
	want.BodySHA256 = rollbackDigest(g, app, want, req)
	req.Reason = "Hosted agent rollback " + want.ID
	if args["approval_id"] == "" {
		return r.propose(ctx, want, func(_ *state.AgentApproval) *api.Problem { _, p := r.Check(ctx, app, req); return p })
	}
	return h.resumeRollback(ctx, g, c, app, req, want)
}

// One proposal per authenticated RAP call. The requested change is deliberately
// absent from the ID so a changed replay conflicts with the original binding.
func (r *ProductionAccess) approval(g CallbackToken, org, call, domain string) state.AgentApproval {
	b, _ := json.Marshal([]string{domain, r.KeyID, g.EndpointID, g.ThreadID, g.IssuedAt.UTC().Format(time.RFC3339Nano), call})
	sum := sha256.Sum256(b)
	id := uuid.UUID(sum[:16])
	id[6], id[8] = (id[6]&15)|0x80, (id[8]&63)|0x80
	expires := time.Now().Add(api.AgentApprovalTTL)
	if g.ExpiresAt.Before(expires) {
		expires = g.ExpiresAt
	}
	return state.AgentApproval{ID: id.String(), KeyID: r.KeyID, AccountID: g.AccountID, OrgID: org, AgentName: r.AgentName,
		Category: api.AgentApprovalProduction, ExpiresAt: expires}
}

// Domain separation keeps this approval unusable for a native JSON POST.
func rollbackDigest(g CallbackToken, app state.App, a state.AgentApproval, req api.RollbackRequest) []byte {
	b, _ := json.Marshal([]string{a.ID, a.KeyID, a.AccountID, a.OrgID, app.ID, app.Slug, g.EndpointID, g.ThreadID,
		g.IssuedAt.UTC().Format(time.RFC3339Nano), g.ExpiresAt.UTC().Format(time.RFC3339Nano), *req.ExpectedCurrentDeploymentID, *req.TargetDeploymentID})
	sum := sha256.Sum256(append([]byte("gregale-hosted-rollback-v1\x00"), b...))
	return sum[:]
}

func matchesApproval(a, want state.AgentApproval) bool {
	return a.ID == want.ID && a.AccountID == want.AccountID && a.OrgID == want.OrgID && a.KeyID == want.KeyID &&
		a.Category == want.Category && a.Method == want.Method && a.Path == want.Path && bytes.Equal(a.BodySHA256, want.BodySHA256)
}

func changeBlocked(p *api.Problem) map[string]string {
	return map[string]string{"status": "blocked", "code": p.Code}
}

func (r *ProductionAccess) propose(ctx context.Context, want state.AgentApproval, check func(*state.AgentApproval) *api.Problem) (any, error) {
	want.ReviewURL = r.ReviewURL(want.ID)
	a, err := r.Store.AgentApproval(ctx, want.ID)
	if errors.Is(err, state.ErrNotFound) {
		if p := check(&want); p != nil {
			return changeBlocked(p), nil
		}
		a, err = r.Store.RequestAgentApproval(ctx, want)
		if errors.Is(err, state.ErrTooManyAgentApprovals) {
			return map[string]string{"status": "blocked", "code": "too_many_pending_approvals"}, nil
		}
		if errors.Is(err, state.ErrConflict) {
			a, err = r.Store.AgentApproval(ctx, want.ID)
		}
	}
	if err != nil {
		return nil, err
	}
	if !matchesApproval(a, want) {
		return nil, state.ErrNotFound
	}
	if want.HostedOrigin != nil {
		inbox, ok := r.Store.(state.HostedApprovalInboxStore)
		if !ok {
			return nil, state.ErrNotFound
		}
		// An exact replay can bind a proposal made before inbox tracking was enabled.
		a.HostedOrigin = want.HostedOrigin
		if err := inbox.BindHostedApproval(ctx, a); err != nil {
			return nil, err
		}
	}
	// A replay of the proposal must never execute, even after approval.
	return map[string]any{"status": "requested", "approval_id": a.ID, "review_url": want.ReviewURL, "expires_at": a.ExpiresAt.UTC().Format(time.RFC3339)}, nil
}

// An uncertain dispatch is resolved only through a passive receipt read.
// No standing permission can substitute for this particular decision.
type productionWrite struct {
	route               string
	check               func() *api.Problem
	progress            func() (any, error)
	execute             func() (any, error)
	executeWithApproval func(state.AgentApproval) (any, error)
}

func (h *Handler) resumeProduction(ctx context.Context, g CallbackToken, c *CallbackCaller, app state.App, want state.AgentApproval, w productionWrite) (any, error) {
	r := c.Production
	a, err := r.Store.AgentApproval(ctx, want.ID)
	if err != nil || !matchesApproval(a, want) {
		return nil, state.ErrNotFound
	}
	switch status := a.EffectiveStatus(time.Now()); status {
	case api.AgentApprovalConsumed:
		return w.progress()
	case api.AgentApprovalApproved:
		if a.DecidedBy != g.AccountID {
			return nil, state.ErrNotFound
		}
	default:
		return map[string]string{"status": status, "approval_id": a.ID}, nil
	}
	if p := w.check(); p != nil {
		return changeBlocked(p), nil
	}
	live, err := h.threadExists(ctx, g)
	if err != nil || !live || !h.now().Before(g.ExpiresAt) || !c.Observe(ctx, app, w.route) {
		return nil, state.ErrNotFound
	}
	if w.executeWithApproval != nil {
		return w.executeWithApproval(a)
	}
	endpoint, p := c.endpoint(ctx, h.Inbox, g.EndpointID)
	if p != nil || !endpoint.Enabled {
		return nil, state.ErrNotFound
	}
	scope := hostedApprovalScope(g, endpoint.AppID, a.OrgID, a.KeyID)
	if err := r.Store.ConsumeHostedAgentApproval(ctx, want, scope); err != nil {
		return w.progress()
	}
	return w.execute()
}

func (h *Handler) resumeRollback(ctx context.Context, g CallbackToken, c *CallbackCaller, app state.App, req api.RollbackRequest, a state.AgentApproval) (any, error) {
	r := c.Production
	return h.resumeProduction(ctx, g, c, app, a, productionWrite{
		route:    "POST /v1/apps/{slug}/rollback",
		check:    func() *api.Problem { _, p := r.Check(ctx, app, req); return p },
		progress: func() (any, error) { return r.progress(ctx, app, a, req) },
		execute: func() (any, error) {
			// No standing grant and no retry after consumption. The native ledger
			// persists this approval UUID as the operation's own attempt identity.
			work := state.ContextWithCheckedRollbackAttempt(ctx, strings.ReplaceAll(a.ID, "-", ""))
			op, problem := r.Start(work, c.Account, app, req)
			if problem != nil {
				return r.progress(ctx, app, a, req)
			}
			return rollbackProgress(op, app, a, req), nil
		}})
}

func (r *ProductionAccess) progress(ctx context.Context, app state.App, a state.AgentApproval, req api.RollbackRequest) (any, error) {
	op, err := r.Store.GetCheckedRollback(ctx, a.AccountID, app.ID, a.ID)
	if err != nil {
		return map[string]string{"status": "unknown", "approval_id": a.ID}, nil
	}
	return rollbackProgress(op, app, a, req), nil
}

func rollbackProgress(op api.RollbackOperation, app state.App, a state.AgentApproval, req api.RollbackRequest) map[string]string {
	if op.ID != a.ID || op.AppID != app.ID || op.Scope != api.DefaultEnvScope || op.Trigger != "" ||
		api.RollbackRequestHash(app.ID, op.CheckedRequest()) != api.RollbackRequestHash(app.ID, req) {
		return map[string]string{"status": "unknown", "approval_id": a.ID}
	}
	return map[string]string{"status": op.Status, "approval_id": a.ID, "operation_id": op.ID, "target_deployment_id": op.TargetDeploymentID}
}
