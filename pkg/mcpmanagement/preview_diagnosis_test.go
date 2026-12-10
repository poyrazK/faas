package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPreviewDiagnosisMCPByPRRespectsWorkloadConsent(t *testing.T) {
	head := strings.Repeat("a", 40)
	failure := &api.PreviewEnvironmentFailure{
		CommitSHA: head, Workload: "background-worker", ParentApp: "worker", Stage: "image_build",
		DeploymentID: applicationResponseDeploymentID,
		LogsURL:      "https://gregale.dev/dashboard/apps/pr-42-worker?deployment=" + applicationResponseDeploymentID,
	}
	diagnosis := api.PreviewEnvironmentDiagnosis{CommitSHA: head, Phase: "failed", VerificationStatus: "pending",
		Failure: failure, NextAction: "Open the exact deployment logs to diagnose the failing workload."}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("preview inspection sent %s", r.Method)
		}
		var result any
		switch r.URL.Path {
		case "/v1/apps/alpha":
			result = api.AppResponse{Slug: "alpha", ID: applicationResponseAppID}
		case "/v1/apps/worker":
			result = api.AppResponse{Slug: "worker", ID: "worker-id"}
		case "/v1/preview/pr-42-alpha":
			result = api.PreviewResourceResponse{App: api.AppResponse{ID: "preview-id", Slug: "pr-42-alpha",
				PreviewOfSlug: "alpha", PreviewPRNumber: 42}, LatestDeployment: &api.DeploymentResponse{ID: "old-head"}}
		case "/v1/preview/pr-42-alpha/environment":
			result = api.PreviewEnvironmentStatusResponse{RootSlug: "pr-42-alpha", PRNumber: 42, CommitSHA: head,
				Phase: diagnosis.Phase, Diagnosis: &diagnosis, Members: []api.PreviewEnvironmentMemberResponse{{AppID: "preview-id", Slug: "pr-42-alpha"}}}
		default:
			t.Errorf("unexpected API request %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(result)
	}))
	defer backend.Close()
	for _, test := range []struct {
		name string
		apps map[string]string
		see  bool
	}{
		{"root only", map[string]string{"alpha": applicationResponseAppID}, false},
		{"root and worker", map[string]string{"alpha": applicationResponseAppID, "worker": "worker-id"}, true},
		{"worker identity changed", map[string]string{"alpha": applicationResponseAppID, "worker": "replaced-worker"}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			session, ctx := connectConfiguredTestServer(t, backend, Options{APIBase: backend.URL, AllowedApps: test.apps}, "2026-07-28")
			callTool(t, ctx, session, "gregale_get_preview", previewArgs{App: "unconsented", PRNumber: 42}, true)
			callTool(t, ctx, session, "gregale_get_preview", previewArgs{App: "alpha", Preview: "pr-42-alpha", PRNumber: 42}, true)
			result := callTool(t, ctx, session, "gregale_get_preview", previewArgs{App: "alpha", PRNumber: 42}, false)
			var got api.PreviewEnvironmentDiagnosis
			if err := json.Unmarshal(result["diagnosis"], &got); err != nil {
				t.Fatal(err)
			}
			if got.CommitSHA != head || got.VerificationStatus != "pending" || got.NextAction == "" || result["latest_deployment"] != nil {
				t.Fatalf("preview result = %+v, diagnosis = %+v", result, got)
			}
			if test.see && !reflect.DeepEqual(got, diagnosis) {
				t.Fatalf("MCP did not return the API diagnosis: %+v", got)
			}
			if !test.see && (got.Failure != nil || strings.Contains(string(result["diagnosis"]), "background-worker")) {
				t.Fatalf("MCP exposed another workload: %s", result["diagnosis"])
			}
		})
	}
}

func TestPreviewReproductionMCPPinsConsentedParent(t *testing.T) {
	head := strings.Repeat("a", 40)
	const repo, slug = "octo/api", "pr-42-alpha"
	plan := api.PreviewReproductionPlan{PreviewSlug: slug, ParentApp: "alpha", RepoFullName: repo, PRNumber: 42,
		CommitSHA: head, SourceRoot: "services/api", RequirementsKnown: true,
		RequiredKeys: []string{"API_TOKEN", "DATABASE_URL"}, PostgresKeys: []string{"DATABASE_URL"}, Command: "unverified command"}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("preview reproduction sent %s", r.Method)
		}
		var result any
		switch r.URL.Path {
		case "/v1/apps/alpha":
			result = api.AppResponse{Slug: "alpha", ID: applicationResponseAppID}
		case "/v1/preview/" + slug:
			result = api.PreviewResourceResponse{App: api.AppResponse{ID: "preview-id", Slug: slug, PreviewOfSlug: "alpha", PreviewPRNumber: 42}}
		case "/v1/preview/" + slug + "/environment":
			result = api.PreviewEnvironmentStatusResponse{RootSlug: slug, RepoFullName: repo, PRNumber: 42, CommitSHA: head,
				Phase: "failed", Reproduction: &plan, Members: []api.PreviewEnvironmentMemberResponse{{AppID: "preview-id", Slug: slug}}}
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(result)
	}))
	defer backend.Close()
	session, ctx := connectConfiguredTestServer(t, backend, Options{APIBase: backend.URL,
		AllowedApps: map[string]string{"alpha": applicationResponseAppID}}, "2026-07-28")
	callTool(t, ctx, session, "gregale_get_preview", previewArgs{App: "beta", Preview: slug}, true)
	result := callTool(t, ctx, session, "gregale_get_preview", previewArgs{App: "alpha", PRNumber: 42}, false)
	var got api.PreviewReproductionPlan
	if err := json.Unmarshal(result["reproduction"], &got); err != nil || got.CommitSHA != head || got.SourceRoot != "services/api" ||
		got.Command != plan.LocalCommand() || !reflect.DeepEqual(got.RequiredKeys, plan.RequiredKeys) {
		t.Fatalf("reproduction plan = %+v, %v", got, err)
	}
}
