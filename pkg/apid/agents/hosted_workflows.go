// adr: 20261217124800
package agents

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	storedWorkflowList = "gregale_list_stored_workflows"
	storedWorkflowRuns = "gregale_list_stored_workflow_runs"
	storedWorkflowDiag = "gregale_diagnose_workflow_run"
	storedWorkflowPlan = "gregale_plan_workflow_resume"
	storedWorkflowAsk  = "gregale_request_workflow_resume"

	storedWorkflowListRoute    = "GET /v1/apps/{slug}/workflows/stored"
	storedWorkflowRunsRoute    = "GET /v1/apps/{slug}/workflows/runs"
	workflowDiagnosticsRoute   = "GET /v1/workflows/runs/{id}/diagnostics"
	workflowResumeRoute        = "POST /v1/workflows/runs/{id}/resume"
	workflowResumeHistoryRoute = "GET /v1/workflows/runs/{id}/resumes"
	workflowEvidencePage       = 4
)

type HostedWorkflowAccess struct {
	List    func(context.Context, state.App) ([]api.StoredWorkflowResponse, error)
	Runs    func(context.Context, state.App, state.ListWorkflowRunsOpts) ([]*state.WorkflowRun, int, error)
	Inspect func(context.Context, state.App, string) (state.WorkflowRun, api.WorkflowRunDiagnosticsResponse, error)
	Resume  func(context.Context, state.App, string, int, state.AgentApproval, string) (*state.WorkflowResume, error)
	Receipt func(context.Context, state.App, string, int) (*state.WorkflowResume, error)
}

func (o *Observations) hostedWorkflowTools() []rapTool {
	if !o.StoredWorkflowsEnabled {
		return nil
	}
	id := map[string]any{"type": "string", "format": "uuid"}
	offset := map[string]any{"type": "integer", "minimum": 0, "maximum": api.AppResourceInventoryMaxOffset}
	out := []rapTool{
		objectTool(storedWorkflowList, "List production stored workflows for this hosted inbox app. Page with next_offset.", map[string]any{"offset": offset}),
		objectTool(storedWorkflowRuns, "List runs of a named stored workflow with an optional status filter. Page with next_offset.",
			map[string]any{"workflow_name": map[string]any{"type": "string", "minLength": 1, "maxLength": api.WorkflowWebhookNameMaxBytes},
				"offset": offset, "status": map[string]any{"type": "string", "enum": []string{"pending", "running", "awaiting_event", "succeeded", "failed", "dead"}}}, "workflow_name"),
		objectTool(storedWorkflowDiag, "Diagnose a stored workflow run. Read why it is waiting or failed, its step states and blockers. Page with next_offset.",
			map[string]any{"run_id": id, "offset": offset}, "run_id"),
	}
	if o.WorkflowResumeEnabled {
		out = append(out,
			objectTool(storedWorkflowPlan, "Preview a single stored workflow continuation and return the review ID, resume count, and steps that would reopen or stay as they are.",
				map[string]any{"run_id": id, "offset": offset}, "run_id"),
			objectTool(storedWorkflowAsk, "Request owner approval for one reviewed stored workflow continuation. After approval, call again with the same arguments and approval_id.",
				map[string]any{"run_id": id, "approval_id": id, "review_id": map[string]any{"type": "string", "pattern": pgDigest.String()},
					"expected_resume_count": map[string]any{"type": "integer", "minimum": 0, "maximum": api.WorkflowRunMaxResumes}},
				"run_id", "review_id", "expected_resume_count"))
	}
	return out
}

type hostedWorkflowArgs struct {
	Name       string `json:"workflow_name"`
	Status     string `json:"status"`
	RunID      string `json:"run_id"`
	Offset     int    `json:"offset"`
	ReviewID   string `json:"review_id"`
	ApprovalID string `json:"approval_id"`
	Count      int    `json:"expected_resume_count"`
}

func (o *Observations) parseHostedWorkflow(inv rapInvocation) (hostedWorkflowArgs, bool) {
	var a hostedWorkflowArgs
	for _, t := range o.hostedWorkflowTools() {
		if t.Name != inv.Operation {
			continue
		}
		fields, ok := changeFields(inv.Arguments, t.InputSchema)
		if !ok || json.Unmarshal(inv.Arguments, &a) != nil ||
			fields["workflow_name"] && (a.Name == "" || len(a.Name) > api.WorkflowWebhookNameMaxBytes || strings.ContainsRune(a.Name, 0)) ||
			fields["status"] && (a.Status == "" || !api.ValidWorkflowRunStatus(a.Status)) ||
			fields["run_id"] && !eventUUID(a.RunID) || fields["approval_id"] && !eventUUID(a.ApprovalID) ||
			fields["review_id"] && !pgDigest.MatchString(a.ReviewID) || a.Offset < 0 || a.Offset > api.AppResourceInventoryMaxOffset ||
			a.Count < 0 || a.Count > api.WorkflowRunMaxResumes {
			return a, false
		}
		return a, true
	}
	return a, false
}

func (h *Handler) hostedWorkflowTool(ctx context.Context, g CallbackToken, inv rapInvocation, c *CallbackCaller) *api.Problem {
	if c == nil {
		return api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized, "Agent key required", "Stored workflow tools require a live agent key.")
	}
	unavailable := func() *api.Problem {
		return h.answerTool(ctx, g, inv, "Stored workflow unavailable for this inbox app, credential or request.")
	}
	o := h.Observations
	if o == nil || c.Workflows == nil || c.Observe == nil || c.AppID != "" || c.Account.ID != g.AccountID || g.IssuerOrgID != "" {
		return unavailable()
	}
	args, ok := o.parseHostedWorkflow(inv)
	if !ok || !validMCPCallIDs(inv) {
		return unavailable()
	}
	work, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	ep, p := c.endpoint(work, h.Inbox, g.EndpointID)
	if p != nil || !ep.Enabled {
		return errCallbackGone
	}
	app, err := o.resolve(work, c, ep, "")
	if err != nil || app.AccountID != g.AccountID || app.Status != state.AppActive || app.PreviewOfSlug != "" || app.PlatformTenantRequired {
		return unavailable()
	}
	if !c.Observe(work, app, hostedWorkflowRoute(inv.Operation)) {
		return unavailable()
	}
	var out any
	if inv.Operation == storedWorkflowPlan || inv.Operation == storedWorkflowAsk {
		out, err = h.hostedWorkflowWrite(work, g, inv, c, app, args)
	} else {
		out, err = c.Workflows.inspect(work, app, inv.Operation, args)
	}
	if err != nil {
		return unavailable()
	}
	return h.reportEvidence(ctx, g, inv, out, nil)
}

func hostedWorkflowRoute(op string) string {
	switch op {
	case storedWorkflowList:
		return storedWorkflowListRoute
	case storedWorkflowRuns:
		return storedWorkflowRunsRoute
	case storedWorkflowAsk:
		return workflowResumeRoute
	default:
		return workflowDiagnosticsRoute
	}
}

func workflowEvidenceWindow[T any](items []T, offset int) ([]T, bool) {
	start := min(offset, len(items))
	end := min(start+workflowEvidencePage, len(items))
	return items[start:end], end < len(items)
}

func (a *HostedWorkflowAccess) inspect(ctx context.Context, app state.App, op string, args hostedWorkflowArgs) (any, error) {
	switch op {
	case storedWorkflowList:
		items, err := a.List(ctx, app)
		if err != nil {
			return nil, err
		}
		page, more := workflowEvidenceWindow(items, args.Offset)
		out := make([]map[string]any, 0, len(page))
		for _, w := range page {
			out = append(out, map[string]any{"name": w.Name, "source": w.Source, "enabled": w.Enabled,
				"published": w.Published != nil, "published_version": w.PublishedVersion, "failure_paused": w.FailurePaused})
		}
		return pagedObservationItems(out, args.Offset, more), nil
	case storedWorkflowRuns:
		runs, _, err := a.Runs(ctx, app, state.ListWorkflowRunsOpts{
			WorkflowName: args.Name, Status: args.Status, Offset: args.Offset, Limit: workflowEvidencePage + 1,
		})
		if err != nil {
			return nil, err
		}
		page, more := workflowEvidenceWindow(runs, 0)
		out := make([]map[string]any, 0, len(page))
		for _, r := range page {
			out = append(out, map[string]any{"run_id": r.ID, "workflow_name": r.WorkflowName, "status": r.Status,
				"deployment_id": r.DeploymentID, "resume_count": r.ResumeCount, "created_at": r.CreatedAt.UTC().Format(time.RFC3339)})
		}
		return pagedObservationItems(out, args.Offset, more), nil
	case storedWorkflowDiag:
		_, d, err := a.Inspect(ctx, app, args.RunID)
		if err != nil {
			return nil, err
		}
		page, more := workflowEvidenceWindow(d.Steps, args.Offset)
		items := make([]map[string]any, 0, len(page))
		for _, item := range page {
			items = append(items, map[string]any{"name": item.StepName, "status": item.Status, "kind": item.Kind,
				"attempt": item.Attempt, "next_retry_at": item.NextRetryAt, "next_check_at": item.NextCheckAt})
		}
		out := pagedObservationItems(items, args.Offset, more)
		out["run_id"], out["workflow_name"], out["status"] = d.RunID, d.WorkflowName, d.Status
		out["state_reason"], out["next_wake_at"], out["stale_lease"] = d.StateReason, d.NextWakeAt, d.StaleLease
		out["deployment_id"], out["eligible_to_resume"], out["blockers"] = d.DeploymentID, d.Resume.Eligible, d.Resume.Blockers
		return out, nil
	}
	return nil, state.ErrNotFound
}

func (h *Handler) hostedWorkflowWrite(ctx context.Context, g CallbackToken, inv rapInvocation, c *CallbackCaller,
	app state.App, a hostedWorkflowArgs) (any, error) {
	org, err := c.personalProduction(ctx, app, g)
	if err != nil || c.Workflows.Resume == nil || !c.Observe(ctx, app, workflowDiagnosticsRoute) || !c.Observe(ctx, app, workflowResumeRoute) {
		return nil, state.ErrNotFound
	}
	if inv.Operation == storedWorkflowPlan {
		run, d, err := c.Workflows.Inspect(ctx, app, a.RunID)
		if err != nil {
			return nil, err
		}
		return workflowResumePlanEvidence(run, d, a.Offset), nil
	}
	want := c.Production.approval(g, org, inv.ID, "hosted-workflow-approval-v1")
	if a.ApprovalID != "" {
		if a.ApprovalID == want.ID {
			return nil, state.ErrInvalidArgument
		}
		want.ID = a.ApprovalID
	}
	want.Method, want.Path = http.MethodPost, state.HostedWorkflowResumePath(a.RunID, a.ReviewID)
	raw, _ := json.Marshal([]any{"hosted-workflow-resume-v1", want.ID, want.KeyID, want.AccountID, org,
		app.ID, app.Slug, api.DefaultEnvScope, g.EndpointID, g.ThreadID, g.IssuedAt.UTC(), g.ExpiresAt.UTC(), a.RunID, a.Count, a.ReviewID})
	digest := sha256.Sum256(raw)
	want.BodySHA256 = digest[:]
	check := func() *api.Problem {
		run, d, err := c.Workflows.Inspect(ctx, app, a.RunID)
		if err != nil || !d.Resume.Eligible || run.ResumeCount != a.Count ||
			state.HostedWorkflowReviewID(run, d.Resume.ReopenedSteps, d.Resume.PreservedSteps) != a.ReviewID {
			return api.NewProblem(409, "review_changed", "Review required", "Read the current workflow diagnostics and plan a new continuation.")
		}
		return nil
	}
	if a.ApprovalID == "" {
		h.recordHostedApproval(g, app, state.HostedApprovalWorkflowResume, &want)
		return c.Production.propose(ctx, want, func(approval *state.AgentApproval) *api.Problem {
			if p := check(); p != nil {
				return p
			}
			approval.Reason = "Resume a failed stored workflow run in " + app.Slug + ". Review the steps that will reopen and the steps whose state will be preserved."
			return nil
		})
	}
	progress := func() (any, error) {
		if !c.Observe(ctx, app, workflowResumeHistoryRoute) {
			return nil, state.ErrNotFound
		}
		r, err := c.Workflows.Receipt(ctx, app, a.RunID, a.Count+1)
		if err != nil || r == nil {
			return workflowResumeUnknown(want.ID, a.RunID), nil
		}
		return workflowResumeReceipt(want.ID, r), nil
	}
	return h.resumeProduction(ctx, g, c, app, want, productionWrite{
		route: workflowResumeRoute, check: check, progress: progress,
		executeWithApproval: func(approved state.AgentApproval) (any, error) {
			approved.HostedOrigin = &state.HostedApprovalOrigin{Kind: state.HostedApprovalWorkflowResume,
				Scope: hostedApprovalScope(g, app.ID, approved.OrgID, approved.KeyID)}
			r, resumeErr := c.Workflows.Resume(ctx, app, a.RunID, a.Count, approved, a.ReviewID)
			if resumeErr == nil && r != nil {
				return workflowResumeReceipt(want.ID, r), nil
			}
			live, err := c.Production.Store.AgentApproval(ctx, want.ID)
			if err == nil && matchesApproval(live, want) && live.Status == api.AgentApprovalConsumed {
				return progress()
			}
			if errors.Is(resumeErr, state.ErrWorkflowResumeConflict) || errors.Is(resumeErr, state.ErrWorkflowResumeUnavailable) ||
				errors.Is(resumeErr, state.ErrWorkflowResumeUnsafe) || errors.Is(resumeErr, state.ErrWorkflowRunQuotaExceeded) {
				return map[string]string{"status": "blocked", "code": "resume_unavailable", "approval_id": want.ID}, nil
			}
			return workflowResumeUnknown(want.ID, a.RunID), nil
		},
	})
}

func workflowResumePlanEvidence(run state.WorkflowRun, d api.WorkflowRunDiagnosticsResponse, offset int) map[string]any {
	status := "blocked"
	out := map[string]any{"run_id": run.ID, "workflow_name": run.WorkflowName, "deployment_id": run.DeploymentID,
		"expected_resume_count": run.ResumeCount, "blockers": d.Resume.Blockers, "requires_approval": true}
	if d.Resume.Eligible {
		status = "planned"
		out["review_id"] = state.HostedWorkflowReviewID(run, d.Resume.ReopenedSteps, d.Resume.PreservedSteps)
	}
	out["status"] = status
	reopen, moreOpen := workflowEvidenceWindow(d.Resume.ReopenedSteps, offset)
	keep, moreKeep := workflowEvidenceWindow(d.Resume.PreservedSteps, offset)
	out["reopened_steps"], out["preserved_steps"] = reopen, keep
	out["reopened_count"], out["preserved_count"] = len(d.Resume.ReopenedSteps), len(d.Resume.PreservedSteps)
	if moreOpen || moreKeep {
		out["next_offset"] = offset + workflowEvidencePage
	}
	return out
}

func workflowResumeReceipt(approval string, r *state.WorkflowResume) map[string]any {
	return map[string]any{"status": "resumed", "approval_id": approval, "run_id": r.RunID,
		"resume_number": r.ResumeNumber, "previous_status": r.PreviousStatus, "reopened_count": len(r.ResumedSteps),
		"created_at": r.CreatedAt.UTC().Format(time.RFC3339Nano)}
}

func workflowResumeUnknown(approval, run string) map[string]any {
	return map[string]any{"status": "unknown", "approval_id": approval, "run_id": run}
}
