// adr: 20261217124800
package agents_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestAgentHostedWorkflowApproval(t *testing.T) {
	c, o, call := newInventoryCall(t)
	s := o.Store.(*evidenceStore)
	configureStorageApproval(t, c, s)
	run := state.WorkflowRun{ID: uuid.NewString(), AppID: s.app.ID, WorkflowName: "billing", Status: "dead",
		DeploymentID: uuid.NewString(), DefinitionSnapshot: json.RawMessage(`{"private-definition":true}`)}
	d := api.WorkflowRunDiagnosticsResponse{RunID: run.ID, WorkflowName: run.WorkflowName, Status: run.Status,
		DeploymentID: run.DeploymentID, StateReason: "dead", Steps: []api.WorkflowDiagnosticStep{{StepName: "submit", Status: "dead"}},
		Resume: api.WorkflowResumePreview{Eligible: true, ReopenedSteps: []string{"submit"}, PreservedSteps: []string{"store"}}}
	writes := 0
	record := &state.WorkflowResume{RunID: run.ID, ResumeNumber: 1, PreviousStatus: "dead", ResumedSteps: []string{"submit"}}
	c.Workflows = &agents.HostedWorkflowAccess{
		List: func(context.Context, state.App) ([]api.StoredWorkflowResponse, error) {
			return []api.StoredWorkflowResponse{{Name: run.WorkflowName, Draft: api.WorkflowSpec{Name: "private-snapshot"}}}, nil
		},
		Runs: func(_ context.Context, app state.App, opts state.ListWorkflowRunsOpts) ([]*state.WorkflowRun, int, error) {
			if app.ID != run.AppID || opts.WorkflowName != "billing" || opts.Status != "dead" {
				t.Fatal(app.ID, opts)
			}
			return []*state.WorkflowRun{&run}, 1, nil
		},
		Inspect: func(_ context.Context, app state.App, id string) (state.WorkflowRun, api.WorkflowRunDiagnosticsResponse, error) {
			if app.ID != run.AppID || id != run.ID {
				return state.WorkflowRun{}, api.WorkflowRunDiagnosticsResponse{}, state.ErrNotFound
			}
			return run, d, nil
		},
		Resume: func(ctx context.Context, app state.App, id string, count int, approval state.AgentApproval, review string) (*state.WorkflowResume, error) {
			if id != run.ID || app.ID != run.AppID || count != 0 || approval.DecidedBy != callbackAccount ||
				review != state.HostedWorkflowReviewID(run, d.Resume.ReopenedSteps, d.Resume.PreservedSteps) {
				t.Fatal(id, count, approval.DecidedBy)
			}
			usedID, used, err := s.ConsumeAgentApproval(ctx, state.AgentApprovalBinding{KeyID: approval.KeyID,
				Method: approval.Method, Path: approval.Path, BodySHA256: approval.BodySHA256})
			if err != nil || !used || usedID != approval.ID {
				t.Fatal(usedID, used, err)
			}
			writes++
			return record, nil
		},
		Receipt: func(_ context.Context, app state.App, id string, number int) (*state.WorkflowResume, error) {
			if app.ID != run.AppID || id != run.ID || number != 1 || writes != 1 {
				t.Fatal(id, number, writes)
			}
			return record, nil
		},
	}
	reject := func(op string, args map[string]any) {
		t.Helper()
		if body := call(op, args); !strings.Contains(body, "unavailable") {
			t.Fatal(op, body)
		}
	}
	invoke := func(op string, args map[string]any, status string) map[string]any {
		t.Helper()
		var out map[string]any
		body := call(op, args)
		if json.Unmarshal([]byte(body), &out) != nil || out["status"] != status {
			t.Fatal(op, body)
		}
		return out
	}
	const plan, request = "plan_workflow_resume", "request_workflow_resume"
	args := map[string]any{"run_id": run.ID}
	reject("list_stored_workflows", map[string]any{})
	o.StoredWorkflowsEnabled = true
	if body := call("list_stored_workflows", map[string]any{}); !strings.Contains(body, "billing") {
		t.Fatal(body)
	}
	if body := call("list_stored_workflow_runs", map[string]any{"workflow_name": "billing", "status": "dead"}); !strings.Contains(body, run.ID) {
		t.Fatal(body)
	}
	invoke("diagnose_workflow_run", args, "dead")
	reject("diagnose_workflow_run", map[string]any{"run_id": uuid.NewString()})
	reject(plan, args)
	o.WorkflowResumeEnabled = true
	propose := func(approve bool) map[string]any {
		t.Helper()
		preview := invoke(plan, args, "planned")
		if preview["reopened_count"] != float64(1) || preview["preserved_count"] != float64(1) {
			t.Fatal(preview)
		}
		req := map[string]any{"run_id": run.ID, "review_id": preview["review_id"], "expected_resume_count": preview["expected_resume_count"]}
		id := invoke(request, req, "requested")["approval_id"].(string)
		req["approval_id"] = id
		invoke(request, req, "pending")
		if err := s.DecideAgentApproval(t.Context(), id, approve, callbackAccount, ""); err != nil {
			t.Fatal(err)
		}
		return req
	}
	invoke(request, propose(false), "denied")
	stale := propose(true)
	run.UpdatedAt = time.Now()
	invoke(request, stale, "blocked")
	fresh := propose(true)
	swapped := maps.Clone(fresh)
	swapped["expected_resume_count"] = 1
	reject(request, swapped)
	first := invoke(request, fresh, "resumed")
	second := invoke(request, fresh, "resumed")
	if first["resume_number"] != second["resume_number"] || writes != 1 {
		t.Fatal(first, second, writes)
	}
}

func TestAgentHostedWorkflowPgResume(t *testing.T) {
	f := newEventFixture(t, "")
	s := state.NewPgStore(f.pool)
	ctx := t.Context()
	account, err := s.CreateAccount(ctx, "workflow-"+uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	owner := account.ID
	org, err := s.OrgByPersonalAccount(ctx, owner)
	if errors.Is(err, state.ErrNotFound) {
		org, err = s.CreateOrg(ctx, state.Org{Slug: state.PersonalOrgSlug(owner), Personal: true, PersonalOwnerAccountID: &owner})
	}
	if err != nil {
		t.Fatal(err)
	}
	app, err := s.CreateApp(ctx, state.App{AccountID: owner, OrgID: org.ID, Slug: "workflow-" + uuid.NewString(),
		Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 2})
	if err != nil {
		t.Fatal(err)
	}
	ep, err := s.CreateManagedRealtimeEndpointIfUnderQuota(ctx, state.ManagedRealtimeEndpoint{
		ID: uuid.NewString(), AccountID: owner, AppID: app.ID, Enabled: true,
		CallbackURL: "https://app.example/inbox", CallbackAuthTokenSealed: []byte("sealed"), AuthTokenSealed: []byte{},
		ConnectPath: "/connect", MessagePath: "/message", DisconnectPath: "/disconnect",
		MaxConnections: 5, MaxMessageBytes: 4096, MaxConnectionAgeSeconds: 3600,
	}, 10, 10)
	if err != nil {
		t.Fatal(err)
	}
	_, keyHash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	key, err := s.CreateAPIKey(ctx, owner, keyHash, "workflow-agent", []string{api.ScopeAgent, api.ScopeAppsRead, api.ScopeDeployWrite})
	if err != nil {
		t.Fatal(err)
	}
	spec := api.WorkflowSpec{Name: "reconcile", Steps: []api.WorkflowStepSpec{{Name: "write", Run: "write", Retry: &api.WorkflowRetrySpec{MaxAttempts: 2}}}}
	definitions, _ := json.Marshal([]api.WorkflowSpec{spec})
	dep, err := s.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage,
		ImageDigest: "sha256:abc", Status: state.DeployPending, Workflows: definitions})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MarkDeploymentLive(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	snapshot, _ := json.Marshal(spec)
	run := &state.WorkflowRun{AppID: app.ID, DeploymentID: dep.ID, WorkflowName: spec.Name,
		Input: json.RawMessage(`{}`), DefinitionSnapshot: snapshot}
	if err := s.CreateWorkflowRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateWorkflowSteps(ctx, run.ID, []*state.WorkflowStep{{StepName: "write", Input: run.Input}}); err != nil {
		t.Fatal(err)
	}
	if claimed, err := s.ClaimNextDueWorkflowRun(ctx); err != nil || claimed == nil || claimed.ID != run.ID {
		t.Fatalf("claim run: %+v %v", claimed, err)
	}
	if _, err := s.StartWorkflowStep(ctx, run.ID, "write", 1, run.Input); err != nil {
		t.Fatal(err)
	}
	code, message := 503, "unavailable"
	if err := s.MarkWorkflowStepAttemptStatus(ctx, run.ID, "write", state.WorkflowStepStatusDead, 1, &code, nil, &message); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkWorkflowRunStatus(ctx, run.ID, state.WorkflowRunStatusDead, nil, &message); err != nil {
		t.Fatal(err)
	}
	before, err := s.GetWorkflowRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	d, err := s.GetWorkflowRunDiagnostics(ctx, state.WorkflowDiagnosticsOptions{RunID: run.ID, AppID: app.ID, AccountID: owner})
	if err != nil || !d.Resume.Eligible {
		t.Fatalf("diagnostics: %+v %v", d.Resume, err)
	}
	review := state.HostedWorkflowReviewID(*before, d.Resume.ReopenedSteps, d.Resume.PreservedSteps)
	legacy := &state.WorkflowRun{AppID: app.ID, WorkflowName: spec.Name, Input: run.Input, DefinitionSnapshot: snapshot}
	if err := s.CreateWorkflowRun(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	scoped, total, err := s.ListWorkflowRuns(ctx, app.ID, state.ListWorkflowRunsOpts{WorkflowName: spec.Name, ProductionOnly: true})
	if err != nil || len(scoped) != 1 || total != 1 || scoped[0].ID != run.ID {
		t.Fatal(scoped, total, err)
	}
	approval := func(review string) state.AgentApproval {
		t.Helper()
		id := uuid.NewString()
		digest := sha256.Sum256([]byte(id))
		want, err := s.RequestAgentApproval(ctx, state.AgentApproval{ID: id, KeyID: key.ID, AccountID: owner, OrgID: org.ID,
			Category: api.AgentApprovalProduction, Method: "POST", Path: state.HostedWorkflowResumePath(run.ID, review),
			BodySHA256: digest[:], ExpiresAt: time.Now().Add(time.Minute)})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.DecideAgentApproval(ctx, want.ID, true, owner, ""); err != nil {
			t.Fatal(err)
		}
		want.HostedOrigin = &state.HostedApprovalOrigin{Kind: state.HostedApprovalWorkflowResume, Scope: state.HostedApprovalScope{
			AccountID: owner, OrgID: org.ID, KeyID: key.ID, AppID: app.ID, EndpointID: ep.ID,
			ThreadID: "workflow", IssuedAt: f.now.Truncate(time.Microsecond), ExpiresAt: f.now.Add(time.Hour),
		}}
		return want
	}
	opts := state.WorkflowResumeOptions{RunID: run.ID, AppID: app.ID, AccountID: owner}
	staleReview := strings.Repeat("f", 64)
	stale := approval(staleReview)
	if _, err := s.ResumeHostedWorkflow(ctx, opts, stale, staleReview); !errors.Is(err, state.ErrWorkflowResumeConflict) {
		t.Fatal("stale plan", err)
	}
	if got, err := s.AgentApproval(ctx, stale.ID); err != nil || got.Status != api.AgentApprovalApproved {
		t.Fatal("stale attempt consumed approval", got.Status, err)
	}

	revoked := approval(review)
	revoked.HostedOrigin.Scope.ThreadID = "revoked"
	if _, err := f.store.RevokeCallbacks(ctx, owner, ep.ID, revoked.HostedOrigin.Scope.ThreadID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResumeHostedWorkflow(ctx, opts, revoked, review); !errors.Is(err, state.ErrNotFound) {
		t.Fatal("revoked callback resumed the workflow", err)
	}
	if got, err := s.AgentApproval(ctx, revoked.ID); err != nil || got.Status != api.AgentApprovalApproved {
		t.Fatal("revoked callback consumed the approval", got.Status, err)
	}

	first, second := approval(review), approval(review)
	type attempt struct {
		id      string
		receipt *state.WorkflowResume
		err     error
	}
	results := make(chan attempt, 2)
	for _, want := range []state.AgentApproval{first, second} {
		go func() {
			record, err := s.ResumeHostedWorkflow(ctx, opts, want, review)
			results <- attempt{want.ID, record, err}
		}()
	}
	successes := 0
	for range 2 {
		got := <-results
		record, err := s.AgentApproval(ctx, got.id)
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case got.err == nil && record.Status == api.AgentApprovalConsumed && got.receipt != nil && got.receipt.ResumeNumber == 1:
			successes++
		case errors.Is(got.err, state.ErrWorkflowResumeConflict) && record.Status == api.AgentApprovalApproved:
			// The losing approval cannot be used to claim this receipt.
		default:
			t.Fatal(got, record.Status)
		}
	}
	receipts, err := s.ListWorkflowResumes(ctx, run.ID)
	if err != nil || successes != 1 || len(receipts) != 1 || receipts[0].ResumeNumber != 1 {
		t.Fatal(successes, receipts, err)
	}
}
