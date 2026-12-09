//go:build !no_pg

package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/productionregression"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPreviewProductionRollbackFromReceiptFastAPI(t *testing.T) {
	for _, scenario := range []struct {
		name       string
		cli, stale bool
	}{
		{"hosted_mcp", false, false},
		{"cli", true, false},
		{"hosted_mcp_stale", false, true},
		{"cli_stale", true, true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			testPreviewProductionHandoffFastAPI(t, scenario.cli, scenario.stale, previewRollback)
		})
	}
}

type rollbackPreviewFixture struct {
	server                 *server
	store                  *state.PgStore
	app                    state.App
	predecessor, candidate string
	comparison             string
	lastPassing            bool
	admin, agent           *api.Client
	runCLI                 func(...string) ([]byte, string, error)
	call                   func(string, map[string]any, any)
	callRaw                func(string, map[string]any) *mcp.CallToolResult
	reconnect              func()
	stageNewer             func() state.Deployment
	countRollbacks         func() int
	interruptAfterCutover  func()
	recoverOperation       func() string
	useDefaultCore         func()
	useDecoy               func()
	decoyStatus            func() int
	probes                 func() int32
	runVerifier            func()
	releaseLease           func(string)
}

type previewProductionArtifactFixture struct{}

func runFreshRollbackVerifier(ctx context.Context, apiServer *server, store *state.PgStore) {
	verifier := &server{store: store, log: apiServer.log, notif: apiServer.notif, servingPromotionProbe: apiServer.servingPromotionProbe}
	verifier.runRollbackCheckPass(ctx, store)
}

func (previewProductionArtifactFixture) CheckPresent(context.Context, string, string) error {
	return nil
}

func testPreviewProductionReceiptRollback(t *testing.T, f rollbackPreviewFixture, useCLI, stale bool) {
	t.Helper()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	attempt, err := api.NewDeploymentPromotionAttemptID()
	must(err)
	_, err = f.admin.PatchDeploymentTrafficIfServing(api.ContextWithDeploymentPromotionAttempt(ctx, attempt), f.candidate, 100, f.predecessor)
	must(err)
	failure, err := f.agent.VerifyDeploymentPromotion(ctx, f.app.Slug, attempt, api.PromotionServingVerificationRequest{})
	must(err)
	if failure.Status != api.PromotionServingFailed || failure.HTTPStatus != http.StatusInternalServerError ||
		failure.ExpectedDeploymentID != f.candidate || failure.ObservedDeploymentID != f.candidate {
		t.Fatalf("expected a FastAPI production failure from the promoted release: %+v", failure)
	}
	t.Logf("Promotion %s attributed FastAPI HTTP 500 to %s.", attempt, f.candidate)
	wrongSource, err := api.NewDeploymentPromotionAttemptID()
	must(err)
	rollbackAttempt, err := api.NewDeploymentPromotionAttemptID()
	must(err)
	_, err = f.admin.CheckedRollback(api.ContextWithRollbackAttempt(ctx, rollbackAttempt), f.app.Slug, api.RollbackRequest{
		TargetDeploymentID: &f.predecessor, ExpectedCurrentDeploymentID: &f.candidate, PromotionAttemptID: wrongSource,
	})
	var conflict *api.APIError
	if !errors.As(err, &conflict) || conflict.Problem.Code != api.CodeReleaseReviewChanged || f.countRollbacks() != 0 {
		t.Fatalf("rollback accepted an unbound promotion failure: %v", err)
	}
	testApprovedPreviewRollback(ctx, t, f, useCLI, stale, attempt, "")
}

func testApprovedPreviewRollback(ctx context.Context, t *testing.T, f rollbackPreviewFixture, useCLI, stale bool, attempt, incident string) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	cliArgs := []string{"release", "rollback", "--poll-interval", "100ms", "--timeout", "30s"}
	reason := "Restore the predecessor after FastAPI returned HTTP 500"
	planArgs := map[string]any{"app": f.app.Slug, "reason": reason}
	if f.comparison != "" {
		cliArgs = append(cliArgs, "--app", f.app.Slug, "--from-comparison", f.comparison)
		planArgs["comparison_id"] = f.comparison
		if useCLI {
			_, stderr, err := f.runCLI(cliArgs...)
			if err == nil || !strings.Contains(stderr, "--yes") || !strings.Contains(stderr, "Verify GET /catalog") ||
				!strings.Contains(stderr, f.predecessor) || !strings.Contains(stderr, f.candidate) {
				t.Fatalf("CLI did not review the exact comparison rollback before confirmation: %s (%v)", stderr, err)
			}
		}
	} else if incident != "" {
		cliArgs = append(cliArgs, "--from-incident", incident, "--reason", reason)
		planArgs["incident_id"] = incident
	} else {
		cliArgs = append(cliArgs, "--app", f.app.Slug, "--from-promotion", attempt)
		planArgs["promotion_attempt_id"] = attempt
	}
	if f.lastPassing {
		cliArgs = append(cliArgs, "--to-last-passing", f.predecessor)
		planArgs["last_passing_deployment_id"] = f.predecessor
		planArgs["reason"] = "Restore the last passing release for GET /catalog"
	}
	const rollbackTool = "gregale_apply_rollback"
	var planID, approvalID string
	if useCLI && f.comparison == "" {
		if incident != "" || f.lastPassing {
			_, stderr, err := f.runCLI(cliArgs...)
			if err == nil || !strings.Contains(stderr, "--yes") || !strings.Contains(stderr, "Verify GET /catalog") ||
				!strings.Contains(stderr, f.predecessor) || !strings.Contains(stderr, f.candidate) {
				t.Fatalf("rollback did not show the review before confirmation: %s (%v)", stderr, err)
			}
			if f.lastPassing && !strings.Contains(stderr, "Last passing GET /catalog · HTTP 200 from "+f.predecessor) {
				t.Fatalf("CLI rollback review omitted the passing check: %s", stderr)
			}
		}
		cliArgs = append(cliArgs, "--yes")
		_, stderr, err := f.runCLI(cliArgs...)
		if err == nil || !strings.Contains(stderr, api.CodeApprovalRequired) {
			t.Fatalf("rollback did not request approval: %s (%v)", stderr, err)
		}
		approvals, err := f.agent.ListAgentApprovals(ctx)
		must(err)
		for _, approval := range approvals.Items {
			if approval.Path == "/v1/apps/"+f.app.Slug+"/rollback" && approval.Method == http.MethodPost && approval.Status == api.AgentApprovalPending {
				approvalID = approval.ID
			}
		}
	} else {
		var plan struct {
			ID         string                            `json:"plan_id"`
			Target     string                            `json:"target_deployment_id"`
			Current    string                            `json:"expected_current_deployment_id"`
			Path       string                            `json:"rollback_verify_path"`
			Incident   string                            `json:"incident_id"`
			Comparison string                            `json:"comparison_id"`
			Passing    *productionregression.Observation `json:"last_passing"`
		}
		f.call("gregale_plan_rollback", planArgs, &plan)
		if plan.ID == "" || plan.Target != f.predecessor || plan.Current != f.candidate || plan.Path != "/catalog" || plan.Incident != incident || plan.Comparison != f.comparison {
			t.Fatalf("rollback plan chose a different release pair: %+v", plan)
		}
		if f.lastPassing && (plan.Passing == nil || plan.Passing.DeploymentID != f.predecessor ||
			plan.Passing.HTTPStatus != http.StatusOK || !api.ValidDeploymentAttemptID(plan.Passing.AttemptID) || plan.Passing.CheckedAt.IsZero()) {
			t.Fatalf("MCP rollback review omitted the passing check: %+v", plan)
		}
		planID = plan.ID
		pending := f.callRaw(rollbackTool, map[string]any{"plan_id": planID})
		raw, err := json.Marshal(pending.StructuredContent)
		must(err)
		var problem struct {
			Code     string                       `json:"code"`
			Approval api.AgentApprovalPendingInfo `json:"approval"`
		}
		must(json.Unmarshal(raw, &problem))
		if !pending.IsError || problem.Code != api.CodeApprovalRequired || problem.Approval.ReviewURL == "" {
			t.Fatalf("rollback did not ask for approval: %s", raw)
		}
		approvalID = problem.Approval.ID
		f.reconnect()
	}
	approval, err := f.store.AgentApproval(ctx, approvalID)
	must(err)
	if approval.Status != api.AgentApprovalPending || len(approval.BodySHA256) == 0 || f.countRollbacks() != 0 {
		t.Fatalf("rollback applied before approval: %+v", approval)
	}
	serving, err := f.server.soleProductionDeployment(ctx, f.app.ID)
	must(err)
	if serving != f.candidate {
		t.Fatalf("the approval wait changed traffic to %s", serving)
	}
	if stale {
		newer := f.stageNewer()
		_, err := f.admin.PatchDeploymentTrafficIfServing(ctx, newer.ID, 100, f.candidate)
		must(err)
		must(f.store.DecideAgentApproval(ctx, approval.ID, true, f.app.AccountID, "Reviewed the original rollback"))
		if useCLI || f.comparison != "" {
			_, stderr, err := f.runCLI(append(cliArgs, "--yes")...)
			if err == nil || !strings.Contains(stderr, "rollback_deployment_changed") {
				t.Fatalf("stale CLI rollback was not blocked: %s (%v)", stderr, err)
			}
		}
		if !useCLI {
			refused := f.callRaw(rollbackTool, map[string]any{"plan_id": planID})
			body, err := json.Marshal(refused.StructuredContent)
			must(err)
			if !refused.IsError || !strings.Contains(string(body), "plan_stale") {
				t.Fatalf("stale MCP rollback was not blocked: %s", body)
			}
		}
		request := api.RollbackRequest{TargetDeploymentID: &f.predecessor, ExpectedCurrentDeploymentID: &f.candidate}
		write := ctx
		if f.comparison != "" {
			write = api.ContextWithRollbackAttempt(ctx, api.ComparisonRollbackAttemptID(f.app.ID, f.comparison, attempt))
			request.PromotionAttemptID, request.ComparisonID = attempt, f.comparison
		} else if f.lastPassing {
			id, err := api.NewDeploymentPromotionAttemptID()
			must(err)
			write = api.ContextWithRollbackAttempt(ctx, id)
			request.PromotionAttemptID, request.RestoreLastPassing = attempt, true
		}
		_, err = f.admin.CheckedRollback(write, f.app.Slug, request)
		var conflict *api.APIError
		if !errors.As(err, &conflict) || conflict.Problem.Code != "rollback_deployment_changed" {
			t.Fatalf("atomic rollback guard accepted stale traffic: %v", err)
		}
		serving, err = f.server.soleProductionDeployment(ctx, f.app.ID)
		must(err)
		if serving != newer.ID || f.countRollbacks() != 0 {
			t.Fatalf("stale rollback changed traffic: %s", serving)
		}
		t.Logf("Original rollback became stale after %s took traffic. It kept 100%%.", newer.ID)
		return
	}

	must(f.store.DecideAgentApproval(ctx, approval.ID, true, f.app.AccountID, "Reviewed the known-good predecessor"))
	type rollbackResult struct {
		Operation  api.RollbackOperation            `json:"rollback_operation"`
		Proof      api.PromotionServingVerification `json:"serving_verification"`
		Incident   string                           `json:"incident_id"`
		Comparison string                           `json:"comparison_id"`
	}
	var operationID string
	if incident != "" || f.comparison != "" {
		if useCLI && f.comparison == "" {
			out, stderr, err := f.runCLI(append(cliArgs, "--timeout", "5s")...)
			var accepted api.RollbackOperation
			if err == nil || json.Unmarshal(out, &accepted) != nil || accepted.ID == "" || accepted.Status == "complete" {
				t.Fatalf("expected an accepted CLI request interrupted while waiting: %s %s (%v)", out, stderr, err)
			}
			operationID = accepted.ID
		} else {
			var accepted rollbackResult
			f.call(rollbackTool, map[string]any{"plan_id": planID}, &accepted)
			if accepted.Operation.ID == "" || accepted.Operation.Status == "complete" || accepted.Incident != incident ||
				accepted.Comparison != f.comparison {
				t.Fatalf("expected an accepted pending MCP rollback: %+v", accepted)
			}
			operationID = accepted.Operation.ID
			f.reconnect()
		}
		if f.countRollbacks() != 1 {
			t.Fatal("the interrupted request must leave exactly one accepted rollback")
		}
		t.Logf("Interrupted while rollback %s was pending. A fresh client will resume it.", operationID)
	}
	workerCtx, stop := context.WithCancel(ctx)
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		f.server.runCheckedRollbackWorker(workerCtx)
	}()
	defer func() { stop(); <-workerDone }()
	var checkedAt time.Time
	var retained *api.PromotionServingVerification
	if useCLI && incident == "" {
		before := f.probes()
		f.interruptAfterCutover()
		output, stderr, err := f.runCLI(cliArgs...)
		lost := f.recoverOperation()
		if err == nil || lost == "" || operationID != "" && lost != operationID || f.probes() != before || f.countRollbacks() != 1 {
			t.Fatalf("expected a dropped CLI connection after one cutover and before any verification: %s %s (%v)", output, stderr, err)
		}
		operationID = lost
		if f.comparison != "" {
			f.reconnect()
			var draft struct {
				api.ProductionReplayDraft
				Next *struct {
					Tool      string         `json:"tool"`
					Arguments map[string]any `json:"arguments"`
				} `json:"next"`
			}
			f.call("gregale_get_production_comparison_draft", map[string]any{"app": f.app.Slug, "comparison_id": f.comparison}, &draft)
			if draft.Production == nil || draft.Production.Rollback == nil || draft.Production.Rollback.ComparisonID != f.comparison ||
				draft.Production.Rollback.ID != operationID || draft.Production.Rollback.Status != "complete" ||
				draft.Next == nil || draft.Next.Tool != "gregale_get_rollback" || draft.Next.Arguments["operation_id"] != operationID {
				t.Fatalf("fresh hosted MCP did not recover the rollback by comparison ID: %+v", draft)
			}
		} else {
			f.useDefaultCore()
		}
		read := func() api.PromotionServingVerification {
			t.Helper()
			var status api.RollbackOperation
			f.call("gregale_get_rollback", map[string]any{"app": f.app.Slug, "operation_id": operationID}, &status)
			if status.ID != operationID || status.Status != "complete" || status.PromotionAttemptID != attempt ||
				status.VerificationPath != "/catalog" || status.ComparisonID != f.comparison || status.ServingVerification == nil {
				t.Fatalf("fresh hosted MCP lost the rollback verification receipt: %+v", status)
			}
			return *status.ServingVerification
		}
		if pending := read(); pending.Status != api.PromotionServingPending || pending.HTTPStatus != 0 {
			t.Fatalf("cutover did not record a pending verification: %+v", pending)
		}
		f.useDecoy()
		f.runVerifier()
		if pending := read(); pending.Status != api.PromotionServingPending || pending.HTTPStatus != 0 ||
			f.decoyStatus() != http.StatusOK || f.probes() != before+1 {
			t.Fatalf("HTTP 200 from the replaced release must leave verification pending: %+v", pending)
		}
		f.releaseLease(operationID)
		f.runVerifier()
		result := read()
		if result.Status != api.PromotionServingVerified || !result.MatchesExpectedDeployment(f.predecessor) ||
			!result.VerifiesExpectedDeployment() || result.ProductionVerificationPath() != "/catalog" || f.probes() != before+2 {
			t.Fatalf("fresh verifier did not retain FastAPI proof from the restored release: %+v", result)
		}
		raw, stderr, err := f.runCLI("release", "rollback", "status", f.app.Slug, "--operation", operationID, "--wait")
		var status api.RollbackOperation
		if err != nil || json.Unmarshal(raw, &status) != nil || status.ServingVerification == nil || *status.ServingVerification != result {
			t.Fatalf("CLI rollback status disagreed with fresh MCP: %s %s (%v)", raw, stderr, err)
		}
		retained = &result
		t.Logf("CLI disconnected after cutover. Rollback %s kept pending after a wrong-release HTTP 200 and fresh hosted MCP recovered GET /catalog HTTP 200 from %s.", operationID, f.predecessor)
	}
	for range 2 {
		var result rollbackResult
		if useCLI {
			output, stderr, err := f.runCLI(cliArgs...)
			if err != nil {
				t.Fatalf("rollback resume failed: %s %s (%v)", output, stderr, err)
			}
			must(json.Unmarshal(output, &result))
		} else {
			deadline := time.Now().Add(30 * time.Second)
			for {
				f.call(rollbackTool, map[string]any{"plan_id": planID}, &result)
				if result.Proof.Status == api.PromotionServingVerified || result.Operation.Status == "failed" || time.Now().After(deadline) {
					break
				}
				if result.Proof.Status == api.PromotionServingPending && incident == "" {
					f.runVerifier()
				}
				time.Sleep(100 * time.Millisecond)
			}
		}
		if result.Operation.Status != "complete" || result.Operation.ID == "" || operationID != "" && operationID != result.Operation.ID ||
			result.Proof.HTTPStatus != http.StatusOK || !result.Proof.VerifiesExpectedDeployment() || result.Proof.ObservedDeploymentID != f.predecessor ||
			(incident != "" && (result.Incident != incident || result.Proof.ProductionVerificationPath() != "/catalog")) ||
			(f.comparison != "" && (result.Comparison != f.comparison || result.Operation.ComparisonID != f.comparison ||
				result.Operation.PromotionAttemptID != attempt || result.Proof.ProductionVerificationPath() != "/catalog")) {
			t.Fatalf("rollback completion did not prove the exact predecessor: %+v", result)
		}
		if f.lastPassing {
			status := result.Operation
			if !useCLI {
				f.call("gregale_get_rollback", map[string]any{"app": f.app.Slug, "operation_id": status.ID}, &status)
			}
			if !status.RestoreLastPassing || status.PromotionAttemptID != attempt || status.TargetDeploymentID != f.predecessor ||
				status.CurrentDeploymentID != f.candidate || result.Proof.ProductionVerificationPath() != "/catalog" {
				t.Fatalf("rollback completion lost its last passing evidence binding: %+v", status)
			}
		}
		operationID = result.Operation.ID
		checkedAt = result.Proof.CheckedAt
		if retained != nil && *retained != result.Proof {
			t.Fatalf("rollback retry changed its stored proof: %+v", result.Proof)
		}
	}
	accepted, err := f.store.GetCheckedRollback(ctx, f.app.AccountID, f.app.ID, operationID)
	must(err)
	approval, err = f.store.AgentApproval(ctx, approval.ID)
	must(err)
	serving, err = f.server.soleProductionDeployment(ctx, f.app.ID)
	must(err)
	if accepted.AuditID == "" || accepted.TargetDeploymentID != f.predecessor || accepted.CurrentDeploymentID != f.candidate ||
		serving != f.predecessor || f.countRollbacks() != 1 || approval.Status != api.AgentApprovalConsumed {
		t.Fatalf("rollback did not consume one approval and commit one cutover: %+v", accepted)
	}
	if accepted.CompletedAt == nil || checkedAt.Before(*accepted.CompletedAt) {
		t.Fatalf("serving proof at %s preceded committed rollback %s", checkedAt, accepted.ID)
	}
	t.Logf("One rollback %s restored %s after approval %s. FastAPI returned HTTP 200 from that release.", operationID, f.predecessor, approval.ID)
}
