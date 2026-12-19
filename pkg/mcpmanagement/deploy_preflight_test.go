package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func preflightHealth() api.AppHealthResponse {
	h := recoveryHealthFixture(time.Now().UTC(), "release-base", 100, 0)
	h.Scope, h.ProjectID, h.EnvironmentID, h.LatestDeploymentID = "default", "", "", "release-base"
	return h
}

func TestDeployPreflightReviewHandoff(t *testing.T) {
	f, _, _ := newReleaseFixture(t, true)
	var failures, sourceReviews atomic.Int64
	var missingBinding atomic.Bool
	sha := strings.Repeat("b", 40)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/apps/alpha/health":
			h := preflightHealth()
			f.mu.Lock()
			h.LatestDeploymentID = f.latest
			f.mu.Unlock()
			h.Requests.ServerErrors = failures.Load()
			_ = json.NewEncoder(w).Encode(h)
		case "/v1/apps/alpha/operation-preview":
			_ = json.NewEncoder(w).Encode(nativePreviewFixture(r.URL.Query().Get("operation")))
		case "/v1/apps/alpha/source-review":
			var in api.SourceReviewRequest
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in != (api.SourceReviewRequest{Repo: "octo/shop", Ref: sha, CheckConfiguration: true}) {
				t.Errorf("unexpected source request %+v: %v", in, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			sourceReviews.Add(1)
			report := api.SourceConfigurationPreflight{AppID: "app-one", App: "alpha", Scope: "default", CommitSHA: sha,
				Status: api.SourceConfigurationReady, Checks: []api.SourceConfigurationCheck{}}
			if missingBinding.Load() {
				report.Status = api.SourceConfigurationBlocked
				report.Checks = append(report.Checks, api.SourceConfigurationCheck{Kind: "managed_postgres", Key: "DATABASE_URL", Status: "missing"})
			}
			_ = json.NewEncoder(w).Encode(api.SourceReviewResponse{AppID: report.AppID, Repo: in.Repo, CommitSHA: sha,
				InstallationID: 55, RepositoryID: 12, ConfigurationPreflight: &report,
				ReleaseReview: api.AppReleaseReview{AppID: report.AppID, ConfigurationHash: strings.Repeat("a", 64), LatestDeploymentID: "release-base", ServingDeploymentIDs: []string{"release-base"}}})
		default:
			f.serveHTTP(w, r)
		}
	}))
	defer server.Close()
	cs, ctx := connectConfiguredTestServer(t, server, Options{APIBase: server.URL, Token: testToken, AllowWrites: true, Toolsets: []string{ToolsetRelease}}, "2026-07-28")
	read := func(args preflightArgs) deploymentReadiness {
		t.Helper()
		out := callTool(t, ctx, cs, "gregale_preflight", args, false)
		if out["plan_id"] != nil {
			t.Fatal("preflight created a proposal")
		}
		return decodeField[deploymentReadiness](t, out, "deployment_readiness")
	}
	expectChanged := func(review *reviewToolInputs) {
		t.Helper()
		out := callTool(t, ctx, cs, review.Tool, review.PinnedArguments, true)
		if string(out["code"]) != `"preflight_changed"` {
			t.Fatalf("unexpected plan error: %s", out["code"])
		}
	}
	if d := read(preflightArgs{App: "alpha"}); d.Status != "no_observed_blockers" || d.Review != nil {
		t.Fatalf("generic check invented a candidate or treated deferred quota as a failure: %+v", d)
	}
	image := preflightArgs{App: "alpha", Image: testImage}
	d := read(image)
	if d.Status != "no_observed_blockers" || d.Review == nil || d.Review.Tool != "gregale_plan_deploy" || d.Review.Status != "available" ||
		!slices.Equal(d.Review.RequiredInputs, []string{"reason"}) || len(d.Review.PinnedArguments["preflight_digest"]) != 64 ||
		d.Review.PinnedArguments["image"] != testImage || d.Review.PinnedArguments["reason"] != "" {
		t.Fatalf("image handoff: %+v, %+v", d, d.Review)
	}
	inputs := d.Review.PinnedArguments
	inputs["reason"] = "Review the checked image"
	plan := callTool(t, ctx, cs, d.Review.Tool, inputs, false)
	if plan["plan_id"] == nil {
		t.Fatal("missing reviewed plan")
	}
	inputs["image"] = strings.Replace(testImage, "/app@", "/other@", 1)
	expectChanged(d.Review)
	inputs["image"] = testImage
	f.mu.Lock()
	f.latest = "release-next"
	f.mu.Unlock()
	expectChanged(d.Review)
	f.mu.Lock()
	f.latest = "release-base"
	f.app.RAMMB++
	f.mu.Unlock()
	expectChanged(d.Review)
	failures.Store(50)
	d = read(image)
	if d.Status != "needs_attention" || d.Review == nil || len(d.Warnings) != 1 || d.Warnings[0].Code != "request_errors" {
		t.Fatalf("missed errors under an otherwise healthy assessment: %+v", d)
	}
	failures.Store(0)
	source := preflightArgs{App: "alpha", Repo: "octo/shop", CommitSHA: sha}
	d = read(source)
	if d.Status != "no_observed_blockers" || d.Review == nil || d.Review.Tool != "gregale_plan_source_deploy" ||
		d.Review.PinnedArguments["ref"] != sha || d.Review.PinnedArguments["repo"] != source.Repo {
		t.Fatalf("source handoff: %+v, %+v", d, d.Review)
	}
	d.Review.PinnedArguments["reason"] = "Review this commit"
	plan = callTool(t, ctx, cs, d.Review.Tool, d.Review.PinnedArguments, false)
	if plan["plan_id"] == nil || strings.Contains(string(plan["source"]), "configuration_preflight") {
		t.Fatal("expected a plan without a stored preflight report")
	}
	d.Review.PinnedArguments["ref"] = "main"
	expectChanged(d.Review)
	d.Review.PinnedArguments["ref"] = sha
	missingBinding.Store(true)
	expectChanged(d.Review)
	if d = read(source); d.Status != "blocked" || d.Review != nil || len(d.Blockers) != 1 || d.Blockers[0].Code != "configuration_blocked" {
		t.Fatalf("missing binding: %+v", d)
	}
	if sourceReviews.Load() != 4 || f.writes != 0 {
		t.Fatalf("source checks=%d, mutations=%d", sourceReviews.Load(), f.writes)
	}
	for _, args := range []preflightArgs{{App: "alpha", Image: "team/app:latest"}, {App: "alpha", Image: testImage, Repo: source.Repo, CommitSHA: sha}, {App: "alpha", Image: testImage, Operation: "restart"}} {
		callTool(t, ctx, cs, "gregale_preflight", args, true)
	}
	if out := callTool(t, ctx, cs, "gregale_preflight", preflightArgs{App: "alpha", Operation: "restart"}, false); out["deployment_readiness"] != nil {
		t.Fatal("deployment guidance leaked into restart")
	}
}

func TestDeployPreflightNamedWorkload(t *testing.T) {
	f, _, opts := namedStageOptions(t)
	var scenario atomic.Value
	scenario.Store("ready")
	f.mode = api.ExecutionModeService
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state := scenario.Load().(string)
		switch r.URL.Path {
		case "/v1/apps/alpha/operation-preview":
			p := nativePreviewFixture("deploy")
			p.Scope, p.ProjectID, p.EnvironmentID = "staging", "project-one", "env-staging"
			switch state {
			case "foreign":
				p.EnvironmentID = "other"
			case "account":
				p.Admission = "blocked"
				p.Checks["account"] = api.AppOperationCheck{Status: "blocked", Reason: "untrusted-text"}
			case "plan":
				p.Checks["plan"] = api.AppOperationCheck{Status: "unknown", Reason: "plan_unavailable"}
			}
			_ = json.NewEncoder(w).Encode(p)
			return
		case "/v1/apps/alpha/health":
			h := recoveryHealthFixture(time.Now().UTC(), "stage-base", 100, 0)
			h.EnvironmentID, h.LatestDeploymentID = "env-staging", "stage-base"
			switch state {
			case "stale":
				h.EvaluatedAt = time.Now().Add(-time.Hour).Format(time.RFC3339Nano)
			case "drift":
				h.LatestDeploymentID = "stage-other"
			case "split":
				h.ServingDeploymentIDs = append(h.ServingDeploymentIDs, "stage-other")
			case "failed":
				h.Triage = &api.AppHealthTriage{Code: api.AppHealthTriageFailedRelease, Summary: "untrusted-text"}
			}
			_ = json.NewEncoder(w).Encode(h)
			return
		case "/v1/apps/alpha/release-review":
			if state == "split" {
				f.mu.Lock()
				review := f.review()
				f.mu.Unlock()
				review.ServingDeploymentIDs = append(review.ServingDeploymentIDs, "stage-other")
				_ = json.NewEncoder(w).Encode(review)
				return
			}
		case "/v1/deployments/stage-base":
			if state == "active" {
				_ = json.NewEncoder(w).Encode(api.DeploymentResponse{ID: "stage-base", AppID: "app-one", Scope: "staging", Status: "live", RolloutState: "rolling_out"})
				return
			}
		}
		f.serve(w, r)
	}))
	defer server.Close()
	opts.APIBase = server.URL
	opts.Toolsets = []string{ToolsetRelease}
	cs, ctx := connectConfiguredTestServer(t, server, opts, "2026-07-28")
	args := preflightArgs{App: "alpha", Project: "shop", Environment: "staging", Image: testImage}
	for _, tc := range []struct{ scenario, status, code string }{
		{"ready", "no_observed_blockers", ""},
		{"active", "blocked", "rollout_active"},
		{"account", "blocked", "native_account"},
		{"foreign", "inconclusive", "admission_unconfirmed"},
		{"plan", "inconclusive", "admission_unconfirmed"},
		{"split", "blocked", "release_split"},
		{"stale", "inconclusive", "health_unconfirmed"},
		{"drift", "inconclusive", "release_changed"},
		{"failed", "needs_attention", "failed_release"},
		{"protected", "blocked", "protected_environment"},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			scenario.Store(tc.scenario)
			f.mu.Lock()
			f.protected = tc.scenario == "protected"
			f.mu.Unlock()
			out := callTool(t, ctx, cs, "gregale_preflight", args, false)
			d := decodeField[deploymentReadiness](t, out, "deployment_readiness")
			if d.Status != tc.status || strings.Contains(string(out["deployment_readiness"]), "untrusted-text") {
				t.Fatalf("assessment: %+v", d)
			}
			findings := slices.Concat(d.Blockers, d.Unknowns, d.Warnings)
			if tc.code != "" && (len(findings) != 1 || findings[0].Code != tc.code || findings[0].Action == "") {
				t.Fatalf("findings: %+v", findings)
			}
			if tc.status == "blocked" || tc.status == "inconclusive" {
				if d.Review != nil {
					t.Fatal("review offered without evidence")
				}
				return
			}
			if d.Review == nil || d.Review.Tool != "gregale_plan_workload_rollout" || d.Review.PinnedArguments["project"] != "shop" || d.Review.PinnedArguments["environment"] != "staging" {
				t.Fatalf("scope lost: %+v", d.Review)
			}
			d.Review.PinnedArguments["reason"] = "Review service update"
			callTool(t, ctx, cs, d.Review.Tool, d.Review.PinnedArguments, false)
		})
	}
	if f.writes != 0 {
		t.Fatal("preflight mutated an environment")
	}
}
