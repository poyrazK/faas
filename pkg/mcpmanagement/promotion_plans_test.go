package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"

	"github.com/onebox-faas/faas/pkg/api"
)

// A deployment staged at 0% by the CLI or an earlier session (no plan in this
// server) is promoted through a promotion plan; the plan refuses anything
// that is not the app's latest staged revision.
func TestPlanPromotionPromotesAStagedDeployment(t *testing.T) {
	f, cs, ctx := newReleaseFixture(t, true)
	f.mu.Lock()
	f.deployments["release-new"] = api.DeploymentResponse{ID: "release-new", AppID: "app-one", Kind: "image", Status: "live", Scope: "default", TrafficPercent: 0}
	f.latest = "release-new"
	f.mu.Unlock()

	for name, args := range map[string]map[string]any{
		"serving":    {"app": "alpha", "deployment_id": "release-base", "reason": "Promote"},
		"superseded": {"app": "alpha", "deployment_id": "release-old", "reason": "Promote"},
		"missing":    {"app": "alpha", "deployment_id": "release-gone", "reason": "Promote"},
	} {
		if out := callTool(t, ctx, cs, "gregale_plan_promotion", args, true); out == nil {
			t.Fatalf("%s: no refusal", name)
		}
	}

	out := callTool(t, ctx, cs, "gregale_plan_promotion", map[string]any{"app": "alpha", "deployment_id": "release-new", "reason": "Promote staged image"}, false)
	if string(out["expected_current_deployment_id"]) != `"release-base"` || !strings.Contains(string(out["traffic_effect"]), "release-new") {
		t.Fatalf("plan=%s", out)
	}
	args := map[string]any{"plan_id": planID(t, out)}
	out = callTool(t, ctx, cs, "gregale_promote_deployment", args, false)
	if !strings.Contains(string(out["deployment"]), `"traffic_percent":100`) {
		t.Fatalf("promoted=%s", out)
	}
	callTool(t, ctx, cs, "gregale_promote_deployment", args, false)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.current != "release-new" {
		t.Fatalf("serving=%s", f.current)
	}
}

func TestPlanPromotionRefusesAnOlderStagedRevision(t *testing.T) {
	f, cs, ctx := newReleaseFixture(t, true)
	f.mu.Lock()
	f.deployments["release-new"] = api.DeploymentResponse{ID: "release-new", AppID: "app-one", Status: "live", Scope: "default", TrafficPercent: 0}
	f.latest = "release-newer"
	f.mu.Unlock()
	out := callTool(t, ctx, cs, "gregale_plan_promotion", map[string]any{"app": "alpha", "deployment_id": "release-new", "reason": "Promote"}, true)
	if string(out["code"]) != `"not_latest"` {
		t.Fatalf("refusal=%s", out)
	}
}

func TestPlanPromotionReportsRequiredBrowserCheck(t *testing.T) {
	f, cs, ctx := newReleaseFixture(t, true)
	const baseline = "11111111-1111-4111-8111-111111111111"
	const deployment = "22222222-2222-4222-8222-222222222222"
	sha := strings.Repeat("a", 40)
	receipt, err := apihostingreceipt.Encode(apihostingreceipt.Receipt{SchemaVersion: apihostingreceipt.SchemaVersion,
		AppID: f.app.ID, DeploymentID: deployment, Profile: frameworkprofile.Profile{Version: frameworkprofile.Version},
		Smoke: apihostingreceipt.SmokeResult{Status: apihostingreceipt.SmokeVerified, Path: "/healthz",
			DeploymentID: deployment, StatusCode: 200, Verification: apihostingreceipt.VerificationHTTPHealth,
			Authentication: apihostingreceipt.AuthenticationPlatformChallenge}})
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.current, f.latest = baseline, deployment
	f.deployments[baseline] = api.DeploymentResponse{ID: baseline, AppID: f.app.ID, Status: "live", Scope: "default", TrafficPercent: 100}
	f.mu.Unlock()
	writeCandidate := func(outcome, firstFailure string) {
		stage, err := json.Marshal(map[string]any{
			"staged_response_path": "/healthz", "staged_predecessor_deployment_id": baseline,
			"staged_browser_check_spec": "tests/production.spec.ts",
			"staged_browser_check": api.PreviewBrowserCheck{CommitSHA: sha, DeploymentID: deployment,
				ObservedDeployment: deployment, WorkflowRunID: "1234", Outcome: outcome, FirstFailure: firstFailure},
		})
		if err != nil {
			t.Fatal(err)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.deployments[deployment] = api.DeploymentResponse{ID: deployment, AppID: f.app.ID, Status: "live",
			Scope: "default", CommitSHA: sha, SourceURL: "github://octo/fastapi@" + sha, StageState: stage, APIHostingReceipt: receipt}
	}
	args := map[string]any{"app": "alpha", "deployment_id": deployment, "reason": "Promote checked release"}
	writeCandidate(api.PreviewBrowserCheckFailed, "FastAPI renders docs")
	failed := callTool(t, ctx, cs, "gregale_plan_promotion", args, true)
	if string(failed["code"]) != `"staged_browser_check_required"` ||
		!strings.Contains(string(failed["message"]), "FastAPI renders docs") ||
		!strings.Contains(string(failed["message"]), "https://github.com/octo/fastapi/actions/runs/1234") {
		t.Fatalf("missing browser check diagnosis: %s", failed)
	}
	writeCandidate(api.PreviewBrowserCheckPassed, "")
	plan := callTool(t, ctx, cs, "gregale_plan_promotion", args, false)
	if !strings.Contains(string(plan["staged_response"]), deployment) ||
		!strings.Contains(string(plan["staged_response"]), "https://github.com/octo/fastapi/actions/runs/1234") {
		t.Fatalf("missing browser check in promotion plan: %s", plan)
	}

	f.mu.Lock()
	aborted := f.deployments[deployment]
	aborted.RolloutState, aborted.CanaryTotalSteps = "aborted", 4
	f.deployments[deployment] = aborted
	f.mu.Unlock()

	if refused := callTool(t, ctx, cs, "gregale_plan_promotion", args, true); string(refused["code"]) != `"canary_aborted"` {
		t.Fatalf("planning an aborted rollout returned %s", refused)
	}
	applyArgs := map[string]any{"plan_id": planID(t, plan)}
	if refused := callTool(t, ctx, cs, "gregale_promote_deployment", applyArgs, true); string(refused["code"]) != `"canary_aborted"` {
		t.Fatalf("applying an earlier plan for an aborted rollout returned %s", refused)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.current != baseline {
		t.Fatalf("aborted candidate replaced the serving release: %s", f.current)
	}
}

func TestPlanPromotionRequiresGitHubJobForExactRelease(t *testing.T) {
	const baseline = "11111111-1111-4111-8111-111111111111"
	const candidate = "22222222-2222-4222-8222-222222222222"
	const run = "https://github.com/octo/shop/actions/runs/23/attempts/2"
	sha := strings.Repeat("a", 40)
	app := api.AppResponse{ID: "app-one", Slug: "alpha", Status: "active"}
	receipt, err := apihostingreceipt.Encode(apihostingreceipt.Receipt{SchemaVersion: apihostingreceipt.SchemaVersion,
		AppID: app.ID, DeploymentID: candidate, Profile: frameworkprofile.Profile{Version: frameworkprofile.Version},
		Smoke: apihostingreceipt.SmokeResult{Status: apihostingreceipt.SmokeVerified, Path: "/healthz", DeploymentID: candidate,
			StatusCode: 200, Verification: apihostingreceipt.VerificationHTTPHealth, Authentication: apihostingreceipt.AuthenticationPlatformChallenge}})
	if err != nil {
		t.Fatal(err)
	}
	fixture := &releaseFixture{account: "account-one", app: app, current: baseline, latest: candidate,
		deployments: map[string]api.DeploymentResponse{
			baseline: {ID: baseline, AppID: app.ID, Scope: "default", Status: "live", TrafficPercent: 100},
			candidate: {ID: candidate, AppID: app.ID, Scope: "default", Status: "live", CommitSHA: sha, APIHostingReceipt: receipt,
				StageState: json.RawMessage(`{"staged_response_path":"/healthz","staged_predecessor_deployment_id":"` + baseline +
					`","staged_github_check":{"selector":".github/workflows/ci.yml:tests"}}`)},
		}}
	evidence := api.GitHubReleaseCheckEvidence{Workflow: ".github/workflows/ci.yml", Job: "tests", Status: api.GitHubReleaseCheckFailed, CommitSHA: sha, RunURL: run}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/deployments/"+candidate+"/timeline" {
			fixture.serveHTTP(w, r)
			return
		}
		fixture.mu.Lock()
		defer fixture.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(api.ReleaseTimeline{DeploymentID: candidate, App: app.Slug, Scope: "default",
			Evidence: &api.ReleaseEvidence{App: app.Slug, AppID: app.ID,
				Staging: &api.ReleaseStagingEvidence{Path: "/healthz", Status: "verified", GitHubCheck: &evidence}}})
	}))
	t.Cleanup(backend.Close)
	session, ctx := connectSelectedTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, AllowWrites: true}, "2026-07-28")
	args := map[string]any{"app": "alpha", "deployment_id": candidate, "reason": "Review the required job"}
	view := callTool(t, ctx, session, "gregale_get_deployment", map[string]any{"deployment_id": candidate}, false)
	if !strings.Contains(string(view["release_evidence"]), run) || !strings.Contains(string(view["release_evidence"]), sha) {
		t.Fatalf("release evidence omitted the required job: %s", view)
	}
	blocked := callTool(t, ctx, session, "gregale_plan_promotion", args, true)
	if string(blocked["code"]) != `"staged_github_check_required"` || !strings.Contains(string(blocked["message"]), run) {
		t.Fatalf("promotion omitted the blocked check and its run: %s", blocked)
	}
	fixture.mu.Lock()
	evidence.Status, evidence.CommitSHA = api.GitHubReleaseCheckPassed, strings.Repeat("b", 40)
	fixture.mu.Unlock()
	callTool(t, ctx, session, "gregale_plan_promotion", args, true)
	fixture.mu.Lock()
	evidence.CommitSHA = sha
	fixture.mu.Unlock()
	if plan := callTool(t, ctx, session, "gregale_plan_promotion", args, false); string(plan["expected_current_deployment_id"]) != `"`+baseline+`"` {
		t.Fatalf("passing job did not unlock exact guarded review: %s", plan)
	}
}
