//go:build !no_pg

package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/productionregression"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestPreviewProductionDiagnosisFastAPI(t *testing.T) {
	testPreviewProductionHandoffFastAPI(t, true, false, previewDiagnosis)
}

func TestProductionRegressionBoundaryFastAPI(t *testing.T) {
	testPreviewProductionHandoffFastAPI(t, true, false, previewProductionRegressionBoundary)
}

func TestProductionFirstFailingRepairFastAPI(t *testing.T) {
	testPreviewProductionHandoffFastAPI(t, false, false, previewProductionFirstFailingRepair)
}

func TestProductionLastPassingRollbackFastAPI(t *testing.T) {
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
			testPreviewProductionHandoffFastAPI(t, scenario.cli, scenario.stale, previewProductionLastPassingRollback)
		})
	}
}

func testProductionRegressionBoundary(t *testing.T, f productionDiagnosisFixture, stage func(string) string, fail func(string), removeReceipt func(string), onConfirmed func([4]string, string)) {
	t.Helper()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	var deployments, attempts [4]string
	deployment, predecessor := f.candidate, f.predecessor
	for i, status := range []int{200, 200, 500, 500} {
		if i > 0 {
			predecessor, deployment = deployment, stage(deployment)
		}
		if status == 500 {
			fail(deployment)
		}
		attempt, err := api.NewDeploymentPromotionAttemptID()
		must(err)
		_, err = f.admin.PatchDeploymentTrafficIfServing(api.ContextWithDeploymentPromotionAttempt(ctx, attempt), deployment, 100, predecessor)
		must(err)
		proof, err := f.agent.VerifyDeploymentPromotion(ctx, f.app.Slug, attempt, api.PromotionServingVerificationRequest{})
		must(err)
		if proof.HTTPStatus != status || proof.ObservedDeploymentID != deployment || proof.ProductionVerificationPath() != "/catalog" {
			t.Fatalf("release %d returned unexpected FastAPI proof: %+v", i+1, proof)
		}
		deployments[i], attempts[i] = deployment, attempt
	}
	f.reconnect()

	type diagnosed struct {
		Regression         productionregression.Result           `json:"production_regression"`
		FirstFailingRepair *previewrepro.ProductionRepairHandoff `json:"first_failing_repair"`
		RollbackCommand    string                                `json:"rollback_review_command"`
		RollbackReview     *struct {
			Tool      string `json:"tool"`
			Arguments struct {
				App     string `json:"app"`
				Attempt string `json:"promotion_attempt_id"`
				Target  string `json:"last_passing_deployment_id"`
			} `json:"arguments"`
		} `json:"rollback_review"`
	}
	read := func() (diagnosed, diagnosed) {
		t.Helper()
		raw, stderr, err := f.runCLI("release", "diagnose", "--app", f.app.Slug, "--from-promotion", attempts[3])
		if err != nil {
			t.Fatalf("CLI diagnosis failed: %s (%v)", stderr, err)
		}
		var cli, hosted diagnosed
		must(json.Unmarshal(raw, &cli))
		f.call("gregale_get_incident_bundle", map[string]any{"app": f.app.Slug, "promotion_attempt_id": attempts[3]}, &hosted)
		return cli, hosted
	}
	cli, hosted := read()
	for surface, got := range map[string]productionregression.Result{"CLI": cli.Regression, "hosted MCP": hosted.Regression} {
		if got.Outcome != "confirmed" || got.CheckPath != "/catalog" || got.Gap != nil ||
			got.SelectedFailure.DeploymentID != deployments[3] || got.SelectedFailure.AttemptID != attempts[3] ||
			got.LastPassing == nil || got.LastPassing.DeploymentID != deployments[1] || got.LastPassing.HTTPStatus != 200 ||
			got.FirstFailing == nil || got.FirstFailing.DeploymentID != deployments[2] || got.FirstFailing.AttemptID != attempts[2] || got.FirstFailing.HTTPStatus != 500 ||
			got.ReleaseDiff == nil || got.ReleaseDiff.FromDeploymentID != deployments[1] || got.ReleaseDiff.ToDeploymentID != deployments[2] ||
			got.ReleaseDiff.APIPath != "/v1/deployments/"+deployments[2]+"/diff?against="+deployments[1] {
			t.Fatalf("%s did not identify the exact passing-to-failing boundary: %+v", surface, got)
		}
	}
	wantCommand := "gregale release rollback --app " + f.app.Slug + " --from-promotion " + attempts[3] + " --to-last-passing " + deployments[1]
	if cli.RollbackCommand != wantCommand || hosted.RollbackReview == nil || hosted.RollbackReview.Tool != "gregale_plan_rollback" ||
		hosted.RollbackReview.Arguments.App != f.app.Slug || hosted.RollbackReview.Arguments.Attempt != attempts[3] ||
		hosted.RollbackReview.Arguments.Target != deployments[1] {
		t.Fatalf("rollback review did not pin the selected failure and last passing release: %s %+v", cli.RollbackCommand, hosted.RollbackReview)
	}
	_, err := f.agent.GetReleaseDiff(ctx, deployments[2], deployments[1])
	must(err)
	t.Logf("CLI and hosted MCP linked confirmed releases %s (HTTP 200) and %s (HTTP 500) from failure %s.", deployments[1], deployments[2], deployments[3])
	if onConfirmed != nil {
		onConfirmed(deployments, attempts[3])
		return
	}

	removeReceipt(attempts[2])
	cli, hosted = read()
	for surface, got := range map[string]productionregression.Result{"CLI": cli.Regression, "hosted MCP": hosted.Regression} {
		if got.Outcome != "inconclusive" || got.Gap == nil || got.Gap.DeploymentID != deployments[2] || got.Gap.Reason != "receipt_unavailable" ||
			got.EarliestObservedFailure.DeploymentID != deployments[3] || got.FirstFailing != nil || got.ReleaseDiff != nil {
			t.Fatalf("%s did not report the missing release receipt: %+v", surface, got)
		}
	}
	if cli.RollbackCommand != "" || hosted.RollbackReview != nil {
		t.Fatal("an inconclusive diagnosis offered a rollback review")
	}
	if cli.FirstFailingRepair != nil || hosted.FirstFailingRepair != nil {
		t.Fatal("an inconclusive diagnosis offered a first failing repair")
	}
	_, stderr, err := f.runCLI("release", "rollback", "--app", f.app.Slug, "--from-promotion", attempts[3], "--to-last-passing", deployments[1], "--yes")
	if err == nil || !strings.Contains(stderr, api.CodeReleaseReviewChanged) {
		t.Fatalf("CLI accepted pre-gap rollback evidence: %s (%v)", stderr, err)
	}
	refused := f.callRaw("gregale_plan_rollback", map[string]any{"app": f.app.Slug, "promotion_attempt_id": attempts[3],
		"last_passing_deployment_id": deployments[1], "reason": "Previously reviewed FastAPI recovery"})
	body, err := json.Marshal(refused.StructuredContent)
	must(err)
	if !refused.IsError || !strings.Contains(string(body), api.CodeReleaseReviewChanged) {
		t.Fatalf("MCP accepted pre-gap rollback evidence: %s", body)
	}
	rollbackAttempt, err := api.NewDeploymentPromotionAttemptID()
	must(err)
	_, err = f.admin.CheckedRollback(api.ContextWithRollbackAttempt(ctx, rollbackAttempt), f.app.Slug, api.RollbackRequest{
		TargetDeploymentID: &deployments[1], ExpectedCurrentDeploymentID: &deployments[3],
		PromotionAttemptID: attempts[3], RestoreLastPassing: true,
	})
	var problem *api.APIError
	if !errors.As(err, &problem) || problem.Problem.Code != api.CodeReleaseReviewChanged {
		t.Fatalf("native rollback accepted pre-gap evidence: %v", err)
	}
	t.Logf("After removing receipt %s, CLI and hosted MCP reported a gap for %s.", attempts[2], deployments[2])
}

// The fixture ingress publishes the exact observation through the native
// telemetry store. The gateway tests cover minting and authenticating its ID.
func recordProductionFailureFixture(ctx context.Context, store *state.PgStore, app state.App, response routeprobe.ServingResult, path, body string) (string, error) {
	var payload struct {
		ErrorClass string `json:"error_class"`
		Release    string `json:"release"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil || payload.ErrorClass != "http_5xx" || payload.Release != response.DeploymentID {
		return "", fmt.Errorf("FastAPI did not report the fixture error on %s", response.DeploymentID)
	}
	requestID := wire.NewRequestID()
	started, _ := wire.RequestIDMintedAt(requestID)
	traceID := wire.NewRequestID()
	err := store.InsertRequestTelemetryBatchWithLogEvents(ctx, []state.RequestTelemetryInsert{{
		EventID: uuid.NewString(), PublicRequestID: requestID,
		Params: sqlc.InsertRequestTelemetryParams{
			AccountID: state.NewPgtypeUUID(uuid.MustParse(app.AccountID)),
			AppID:     state.NewPgtypeUUID(uuid.MustParse(app.ID)), DeploymentID: state.NewPgtypeUUID(uuid.MustParse(response.DeploymentID)),
			ReceivedAt: state.NewPgtypeTime(started.Add(12 * time.Millisecond)), Route: "GET " + path, Method: "GET",
			Status: int32(response.HTTPStatus), LatencyMs: 12, Count: 1, TraceID: pgtype.Text{String: traceID, Valid: true},
			UaFamily: "__unknown__", ReferrerHost: "__none__", Country: "__unknown__",
			GuestDurationMs: 8, GuestRuntime: "python313", GuestOutcome: "http_error", GuestErrorClass: payload.ErrorClass,
		},
	}})
	if err != nil {
		return "", err
	}
	err = store.RecordRequestIDJournal(ctx, state.RequestIDJournalEntry{
		ID: uuid.NewString(), AccountID: app.AccountID, AppID: app.ID, RequestID: requestID, TraceID: traceID,
		ReceivedAt: started, ExpiresAt: started.Add(time.Hour),
	})
	return requestID, err
}

type productionDiagnosisFixture struct {
	store                  *state.PgStore
	app                    state.App
	predecessor, candidate string
	admin, agent           *api.Client
	runCLI                 func(...string) ([]byte, string, error)
	reconnect              func()
	call                   func(string, map[string]any, any)
	callRaw                func(string, map[string]any) *mcp.CallToolResult
	stageNewer             func() state.Deployment
	recordDecoy            func(string)
	removeEvidence         func(string)
}

func testPreviewProductionFailureDiagnosis(t *testing.T, f productionDiagnosisFixture) {
	t.Helper()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	promote := func(deployment, predecessor string) string {
		t.Helper()
		attempt, err := api.NewDeploymentPromotionAttemptID()
		must(err)
		_, err = f.admin.PatchDeploymentTrafficIfServing(api.ContextWithDeploymentPromotionAttempt(ctx, attempt), deployment, 100, predecessor)
		must(err)
		return attempt
	}
	promotion := promote(f.candidate, f.predecessor)
	proof, err := f.agent.VerifyDeploymentPromotion(ctx, f.app.Slug, promotion, api.PromotionServingVerificationRequest{})
	must(err)
	if proof.Status != api.PromotionServingFailed || proof.HTTPStatus != http.StatusInternalServerError ||
		proof.ObservedDeploymentID != f.candidate || !api.ValidPromotionServingRequestID(proof.RequestID) {
		t.Fatalf("production result did not retain the exact FastAPI request: %+v", proof)
	}
	verifyOut, verifyStderr, verifyErr := f.runCLI("release", "traffic", "verify", "--app", f.app.Slug, "--attempt", promotion)
	if verifyErr == nil || !strings.Contains(string(verifyOut), "gregale release diagnose --app "+f.app.Slug+" --from-promotion "+promotion) {
		t.Fatalf("failed production verification did not offer diagnosis: %s %s (%v)", verifyOut, verifyStderr, verifyErr)
	}
	newer := f.stageNewer()
	legacyAttempt := promote(newer.ID, f.candidate)
	f.recordDecoy(newer.ID)
	legacyReceipt, err := f.admin.GetDeploymentPromotionReceipt(ctx, f.app.Slug, legacyAttempt)
	must(err)
	_, err = f.store.SavePromotionServingVerification(ctx, legacyReceipt, false, api.PromotionServingVerification{
		Status: api.PromotionServingFailed, ExpectedDeploymentID: newer.ID, ObservedDeploymentID: newer.ID,
		HTTPStatus: http.StatusInternalServerError, CheckedAt: time.Now(),
	})
	must(err)
	f.reconnect()

	type outcome struct {
		Promotion string `json:"promotion_attempt_id"`
		Evidence  struct {
			Request api.DebugTelemetryRequestItem `json:"request"`
			Result  struct {
				Request api.DebugTelemetryRequestItem `json:"request"`
			} `json:"result"`
		} `json:"evidence"`
	}
	assertEvidence := func(surface string, read outcome, request api.DebugTelemetryRequestItem) {
		t.Helper()
		if read.Promotion != promotion || request.RequestID != proof.RequestID || request.DeploymentID != f.candidate ||
			request.Status != http.StatusInternalServerError || request.Count != 1 || request.Guest == nil || request.Guest.ErrorClass != "http_5xx" {
			t.Fatalf("%s did not recover the exact failing FastAPI request: %+v", surface, request)
		}
	}
	raw, stderr, err := f.runCLI("release", "diagnose", "--app", f.app.Slug, "--from-promotion", promotion)
	if err != nil {
		t.Fatalf("CLI diagnosis failed: %s (%v)", stderr, err)
	}
	var cli, hosted outcome
	must(json.Unmarshal(raw, &cli))
	assertEvidence("CLI", cli, cli.Evidence.Request)
	const incidentTool = "gregale_get_incident_bundle"
	f.call(incidentTool, map[string]any{"app": f.app.Slug, "promotion_attempt_id": promotion}, &hosted)
	assertEvidence("hosted MCP", hosted, hosted.Evidence.Result.Request)
	t.Logf("After %s took production traffic and returned a separate HTTP 500, both fresh sessions recovered HTTP 500 from %s, exact request %s, error class http_5xx.", newer.ID, f.candidate, proof.RequestID)

	assertUnavailable := func(attempt, code string) {
		t.Helper()
		_, stderr, err := f.runCLI("release", "diagnose", "--app", f.app.Slug, "--from-promotion", attempt)
		if err == nil || !strings.Contains(stderr, code) {
			t.Fatalf("CLI did not report %s: %s (%v)", code, stderr, err)
		}
		result := f.callRaw(incidentTool, map[string]any{"app": f.app.Slug, "promotion_attempt_id": attempt})
		raw, err := json.Marshal(result.StructuredContent)
		must(err)
		if !result.IsError || !strings.Contains(string(raw), code) {
			t.Fatalf("hosted MCP did not report %s: %s", code, raw)
		}
	}
	assertUnavailable(legacyAttempt, "promotion_request_not_captured")
	f.removeEvidence(f.candidate)
	assertUnavailable(promotion, "promotion_request_evidence_unavailable")
	t.Log("Both entry points distinguished a legacy receipt with no request ID from expired request evidence.")
}
