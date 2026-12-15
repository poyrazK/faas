package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestMCPProductionVerificationResumesWithoutPlan(t *testing.T) {
	const candidate = "22222222-2222-4222-8222-222222222222"
	const predecessor = "11111111-1111-4111-8111-111111111111"
	const prefix = "/v1/apps/alpha/deployment-promotions/"
	const appID = "app-one"
	const productionCheck = "https://github.com/octo/alpha/runs/42"
	const smokeJob = "https://github.com/octo/alpha/runs/101/jobs/103"
	fixture := &releaseFixture{account: "account-one", app: api.AppResponse{ID: appID, Slug: "alpha", Status: "active"},
		current: predecessor, latest: candidate, deployments: map[string]api.DeploymentResponse{
			candidate:   {ID: candidate, AppID: appID, Scope: "default", Status: "live"},
			predecessor: {ID: predecessor, AppID: appID, Scope: "default", Status: "live", TrafficPercent: 100},
		}}
	var receipt api.DeploymentPromotionReceipt
	checks := 0
	dropReply := func(w http.ResponseWriter) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_ = conn.Close()
	}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, prefix) && r.Method != http.MethodPatch && r.URL.Path != "/v1/deployments/"+candidate+"/timeline" {
			fixture.serveHTTP(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			w.WriteHeader(401)
			return
		}
		fixture.mu.Lock()
		defer fixture.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "PATCH /v1/deployments/" + candidate + "/traffic":
			fixture.writes++
			var body api.UpdateDeploymentTrafficRequest
			attempt := r.Header.Get(api.DeploymentPromotionAttemptHeader)
			if json.NewDecoder(r.Body).Decode(&body) != nil || !api.ValidDeploymentAttemptID(attempt) ||
				body.ExpectedServingDeploymentID == nil || *body.ExpectedServingDeploymentID != predecessor || body.TrafficPercent != 100 {
				t.Error("unbound promotion")
				w.WriteHeader(400)
				return
			}
			hash, _ := api.DeploymentPromotionRequestHash(candidate, body)
			receipt = api.DeploymentPromotionReceipt{AttemptID: attempt, AppID: appID, Scope: "default", DeploymentID: candidate,
				ExpectedServingDeploymentID: predecessor, AcceptedAt: time.Now(), RequestHash: hash}
			d := fixture.deployments[candidate]
			d.TrafficPercent = 100
			fixture.current, fixture.deployments[candidate] = candidate, d
			dropReply(w)
		case "GET " + prefix + receipt.AttemptID:
			_ = json.NewEncoder(w).Encode(receipt)
		case "GET /v1/deployments/" + candidate + "/timeline":
			_ = json.NewEncoder(w).Encode(api.ReleaseTimeline{DeploymentID: candidate, App: "alpha", Scope: "default", Evidence: &api.ReleaseEvidence{
				App: "alpha", AppID: appID, Promotion: &api.ReleasePromotionEvidence{AttemptID: receipt.AttemptID},
				Automation: &api.ReleaseAutomation{Mode: api.ReleaseAutomationEnabled, DeploymentID: candidate,
					Generation: 3, Rollout: api.ReleaseAutomationBalanced, CanaryStep: 4, CanaryTotalSteps: 4,
					Phase: "verification_unavailable", Blocker: "production_response_unavailable"},
				GitHubProductionCheck: &api.ReleaseGitHubProductionCheck{Status: api.ReleaseGitHubCheckVerifying,
					Message: "Waiting for the canonical production response.", URL: productionCheck,
					WorkflowDelivery: &api.ReleaseGitHubWorkflowDelivery{Status: "delivered", EventID: api.GitHubTaskProductionVerified + ":" + candidate,
						Smoke: &api.ReleaseGitHubProductionSmoke{Status: api.GitHubProductionSmokePassed,
							Attempts: []api.ReleaseGitHubProductionSmokeAttempt{
								{Status: api.GitHubProductionSmokePassed, RunID: "101", RunAttempt: 2, JobID: "103", JobURL: smokeJob, UpdatedAt: time.Now()},
								{Status: api.GitHubProductionSmokeFailed, RunID: "101", RunAttempt: 1, JobID: "102", JobURL: "https://github.com/octo/alpha/runs/101/jobs/102", UpdatedAt: time.Now()},
							}}}},
				NextAction: &api.ReleaseNextAction{Kind: api.ReleaseActionResumeVerification, Message: "Resume verification"},
			}})
		case "POST " + prefix + receipt.AttemptID + "/verify":
			checks++
			if checks == 1 {
				dropReply(w)
				return
			}
			_ = json.NewEncoder(w).Encode(api.PromotionServingVerification{Status: api.PromotionServingFailed,
				ExpectedDeploymentID: candidate, ObservedDeploymentID: candidate, HTTPStatus: 503, CheckedAt: time.Now(), URL: "https://alpha.gregale.app/healthz"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(backend.Close)
	opts := Options{APIBase: backend.URL, Token: testToken, AllowWrites: true}
	session, ctx := connectSelectedTestServer(t, backend, opts, "2026-07-28")
	review := callTool(t, ctx, session, "gregale_plan_promotion", map[string]any{
		"app": "alpha", "deployment_id": candidate, "reason": "Verify production after promotion", "verify_production": true,
	}, false)
	promoted := callTool(t, ctx, session, "gregale_promote_deployment", map[string]any{"plan_id": planID(t, review)}, false)
	var resume struct {
		Tool      string                        `json:"tool"`
		Arguments productionPromotionVerifyArgs `json:"arguments"`
	}
	if json.Unmarshal(promoted["resume_production_verification"], &resume) != nil || resume.Tool != productionPromotionVerifyTool ||
		!api.ValidDeploymentAttemptID(resume.Arguments.AttemptID) || resume.Arguments.App != "alpha" {
		t.Fatalf("missing recovery reference: %v", promoted)
	}
	fresh, ctx := connectSelectedTestServer(t, backend, opts, "2026-07-28")
	view := callTool(t, ctx, fresh, "gregale_get_deployment", map[string]any{"deployment_id": candidate}, false)
	if json.Unmarshal(view["release_action"], &resume) != nil || resume.Tool != productionPromotionVerifyTool ||
		!api.ValidDeploymentAttemptID(resume.Arguments.AttemptID) || !strings.Contains(string(view["release_evidence"]), resume.Arguments.AttemptID) ||
		!strings.Contains(string(view["release_evidence"]), `"blocker":"production_response_unavailable"`) ||
		!strings.Contains(string(view["release_evidence"]), `"rollout":"balanced"`) ||
		!strings.Contains(string(view["release_evidence"]), `"canary_step":4`) ||
		!strings.Contains(string(view["release_evidence"]), productionCheck) ||
		!strings.Contains(string(view["release_evidence"]), smokeJob) ||
		!strings.Contains(string(view["release_evidence"]), api.GitHubTaskProductionVerified+":"+candidate) {
		t.Fatalf("deployment ID could not recover the attempt: %v", view)
	}
	var evidence api.ReleaseEvidence
	if err := json.Unmarshal(view["release_evidence"], &evidence); err != nil || evidence.GitHubProductionCheck == nil ||
		evidence.GitHubProductionCheck.WorkflowDelivery == nil || evidence.GitHubProductionCheck.WorkflowDelivery.Smoke == nil {
		t.Fatalf("could not recover the smoke history on a fresh MCP session: %+v (%v)", evidence, err)
	}
	smoke := evidence.GitHubProductionCheck.WorkflowDelivery.Smoke
	if smoke.Status != api.GitHubProductionSmokePassed || len(smoke.Attempts) != 2 ||
		smoke.Attempts[0].RunAttempt != 2 || smoke.Attempts[0].JobURL != smokeJob ||
		smoke.Attempts[1].RunAttempt != 1 || smoke.Attempts[1].Status != api.GitHubProductionSmokeFailed {
		t.Fatalf("wrong smoke attempts: %+v", smoke)
	}
	verified := callTool(t, ctx, fresh, resume.Tool, resume.Arguments, false)
	var proof api.PromotionServingVerification
	var rollback struct {
		Tool      string           `json:"tool"`
		Arguments planRollbackArgs `json:"arguments"`
	}
	if json.Unmarshal(verified["serving_verification"], &proof) != nil || proof.ObservedDeploymentID != candidate || proof.HTTPStatus != 503 ||
		json.Unmarshal(verified["rollback_review"], &rollback) != nil || rollback.Tool != "gregale_plan_rollback" ||
		rollback.Arguments.PromotionAttemptID != receipt.AttemptID || rollback.Arguments.App != "alpha" ||
		rollback.Arguments.TargetDeploymentID != "" || rollback.Arguments.ExpectedCurrentDeploymentID != "" {
		t.Fatalf("resume omitted proof or guarded rollback: %v", verified)
	}
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if fixture.writes != 1 || checks != 2 {
		t.Fatalf("promotion writes=%d checks=%d", fixture.writes, checks)
	}
}
