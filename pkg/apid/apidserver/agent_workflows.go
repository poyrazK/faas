// adr: 20261217124800
package apidserver

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentconnections"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

type agentWorkflowReader struct {
	server  *server
	account state.Account
	org     string
}

func (s *server) agentWorkflowAccess(r *http.Request, c agents.CallbackCaller) *agents.HostedWorkflowAccess {
	p, ok := httpkit.PrincipalFrom(r)
	if !ok || p.Key == nil || c.AppID != "" || p.Key.AppID != "" || p.Key.AccountID != c.Account.ID ||
		p.Key.PlatformTenantID != "" || p.Key.HostingSiteID != "" || p.Key.ProjectLimited || agentconnections.Kind(*p.Key) == "" ||
		!httpkit.APIKeyCarriesScope(*p.Key, api.ScopeAppsRead) {
		return nil
	}
	org, err := s.store.OrgByPersonalAccount(r.Context(), c.Account.ID)
	if err != nil || !org.Personal || org.ID == "" || org.PersonalOwnerAccountID == nil || *org.PersonalOwnerAccountID != c.Account.ID ||
		p.Key.OrgID != "" && p.Key.OrgID != org.ID {
		return nil
	}
	a := agentWorkflowReader{server: s, account: c.Account, org: org.ID}
	out := &agents.HostedWorkflowAccess{List: a.list, Runs: a.runs, Inspect: a.inspect, Receipt: a.receipt}
	if s.agentAPI.Observations.WorkflowResumeEnabled && httpkit.APIKeyCarriesScope(*p.Key, api.ScopeDeployWrite) {
		out.Resume = a.resume
	}
	return out
}

func (a agentWorkflowReader) list(ctx context.Context, app state.App) ([]api.StoredWorkflowResponse, error) {
	live, err := a.server.store.AppByID(ctx, app.ID)
	if err != nil || live.ID != app.ID || live.AccountID != a.account.ID || live.OrgID != app.OrgID ||
		live.OrgID != "" && live.OrgID != a.org || live.Slug != app.Slug || live.Status != state.AppActive ||
		live.PreviewOfSlug != "" || live.PlatformTenantRequired || !a.account.Plan.WorkflowsAllowed() ||
		!a.server.capabilityEnabledFor("workflows", a.account, live) {
		return nil, state.ErrNotFound
	}
	result, err := a.server.storedWorkflowList(ctx, live, a.account)
	return result.StoredWorkflows, err
}

func (a agentWorkflowReader) published(ctx context.Context, app state.App, name string) error {
	items, err := a.list(ctx, app)
	if err != nil {
		return err
	}
	for _, w := range items {
		if w.Name == name && w.Published != nil {
			return nil
		}
	}
	return state.ErrNotFound
}

func (a agentWorkflowReader) runs(ctx context.Context, app state.App, opts state.ListWorkflowRunsOpts) ([]*state.WorkflowRun, int, error) {
	if err := a.published(ctx, app, opts.WorkflowName); err != nil {
		return nil, 0, err
	}
	opts.ProductionOnly = true
	return a.server.store.ListWorkflowRuns(ctx, app.ID, opts)
}

func (a agentWorkflowReader) ownedRun(ctx context.Context, app state.App, id string) (state.WorkflowRun, error) {
	store := a.server.store
	run, err := store.GetWorkflowRun(ctx, id)
	if err != nil || run == nil || run.ID != id || run.AppID != app.ID || run.PlatformTenantID != "" || run.DeploymentID == "" {
		return state.WorkflowRun{}, state.ErrNotFound
	}
	if operations, ok := store.(state.WorkflowOperationStore); ok {
		if _, linked, err := operations.OperationForWorkflowRun(ctx, id); err != nil || linked {
			return state.WorkflowRun{}, state.ErrNotFound
		}
	}
	if err := a.published(ctx, app, run.WorkflowName); err != nil {
		return state.WorkflowRun{}, err
	}
	d, err := store.DeploymentByID(ctx, run.DeploymentID)
	if err != nil || d.AppID != app.ID || d.Scope != api.DefaultEnvScope || d.DeletedAt != nil {
		return state.WorkflowRun{}, state.ErrNotFound
	}
	return *run, nil
}

func (a agentWorkflowReader) inspect(ctx context.Context, app state.App, id string) (state.WorkflowRun, api.WorkflowRunDiagnosticsResponse, error) {
	run, err := a.ownedRun(ctx, app, id)
	if err != nil {
		return run, api.WorkflowRunDiagnosticsResponse{}, err
	}
	store, ok := a.server.store.(state.WorkflowRunDiagnosticsStore)
	if !ok {
		return run, api.WorkflowRunDiagnosticsResponse{}, state.ErrNotFound
	}
	d, err := store.GetWorkflowRunDiagnostics(ctx, state.WorkflowDiagnosticsOptions{RunID: id, AppID: app.ID, AccountID: a.account.ID})
	if err != nil {
		return run, d, err
	}
	if d.RunID != run.ID || d.Status != run.Status || d.WorkflowName != run.WorkflowName || d.DeploymentID != run.DeploymentID ||
		d.Resume.ExpectedResumeCount != run.ResumeCount {
		return run, d, state.ErrConflict
	}
	if !a.server.workflowRuntimeEnabled {
		d.Resume.Eligible = false
		d.Resume.Blockers = append(d.Resume.Blockers, api.WorkflowRecoveryBlocker("runtime_disabled", ""))
	}
	return run, d, nil
}

func (a agentWorkflowReader) resume(ctx context.Context, app state.App, id string, count int, approval state.AgentApproval, review string) (*state.WorkflowResume, error) {
	store, ok := a.server.store.(state.HostedWorkflowResumeStore)
	if !ok || !a.server.workflowRuntimeEnabled {
		return nil, state.ErrWorkflowResumeUnavailable
	}
	if _, err := a.ownedRun(ctx, app, id); err != nil {
		return nil, err
	}
	r, err := store.ResumeHostedWorkflow(ctx, state.WorkflowResumeOptions{RunID: id, AppID: app.ID, AccountID: a.account.ID,
		ExpectedResumeCount: count}, approval, review)
	if err != nil {
		return nil, err
	}
	a.server.audit.Emit(ctx, "workflow.run.resumed", &a.account.ID, map[string]any{
		"app_id": app.ID, "run_id": id, "resume_number": r.ResumeNumber, "approval_id": approval.ID, "source": "hosted_agent",
	})
	return r, nil
}

func (a agentWorkflowReader) receipt(ctx context.Context, app state.App, id string, number int) (*state.WorkflowResume, error) {
	store, ok := a.server.store.(state.WorkflowResumeStore)
	if !ok {
		return nil, state.ErrNotFound
	}
	if _, err := a.ownedRun(ctx, app, id); err != nil {
		return nil, err
	}
	records, err := store.ListWorkflowResumes(ctx, id)
	if err != nil {
		return nil, err
	}
	for _, r := range records {
		if r.RunID == id && r.AccountID == a.account.ID && r.ResumeNumber == number {
			return &r, nil
		}
	}
	return nil, state.ErrNotFound
}

type hostedWorkflowApprovalView struct {
	App, Workflow, RunID, DeploymentID string
	ExpectedResumeCount                int
	ReopenedSteps, PreservedSteps      []string
}

func (s *server) hostedWorkflowApproval(ctx context.Context, approval state.AgentApproval, owner state.Account) (*hostedWorkflowApprovalView, bool) {
	id, review, hosted := state.ParseHostedWorkflowResumePath(approval.Path)
	if !hosted {
		return nil, false
	}
	if approval.Category != api.AgentApprovalProduction || approval.Method != http.MethodPost || owner.ID != approval.AccountID {
		return nil, true
	}
	org, err := s.store.OrgByPersonalAccount(ctx, owner.ID)
	if err != nil || !org.Personal || org.ID != approval.OrgID || org.PersonalOwnerAccountID == nil || *org.PersonalOwnerAccountID != owner.ID {
		return nil, true
	}
	run, err := s.store.GetWorkflowRun(ctx, id)
	if err != nil || run == nil {
		return nil, true
	}
	app, err := s.store.AppByID(ctx, run.AppID)
	if err != nil {
		return nil, true
	}
	a := agentWorkflowReader{server: s, account: owner, org: org.ID}
	current, d, err := a.inspect(ctx, app, id)
	if err != nil || !d.Resume.Eligible || state.HostedWorkflowReviewID(current, d.Resume.ReopenedSteps, d.Resume.PreservedSteps) != review {
		return nil, true
	}
	return &hostedWorkflowApprovalView{App: app.Slug, Workflow: current.WorkflowName, RunID: current.ID,
		DeploymentID: current.DeploymentID, ExpectedResumeCount: current.ResumeCount,
		ReopenedSteps: d.Resume.ReopenedSteps, PreservedSteps: d.Resume.PreservedSteps}, true
}
