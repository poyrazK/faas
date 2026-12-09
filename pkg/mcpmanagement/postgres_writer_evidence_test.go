package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresWriterEvidence(t *testing.T) {
	args := postgresWriterEvidenceArgs{
		Project: "shop", FromEnvironment: "staging", ToEnvironment: "production",
		App: "checkout", PR: 42, Migration: "apps/checkout/migrations/042.sql",
	}
	base, head, moved := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	for _, tc := range []struct {
		name, mode, code string
		wantError        bool
		wantManifest     bool
		wantPreview      bool
	}{
		{"passing manifest", "passed", "writer_cases_passed", false, true, true},
		{"production moved", "stale", "commit_pair_changed", false, false, true},
		{"pending rehearsal", "pending", "writer_rehearsal_pending", false, false, true},
		{"older server", "missing_gate", "postgres_writer_selection_unavailable", false, false, true},
		{"wrong destination deployment", "wrong_deployment", "invalid_response", true, false, true},
		{"wrong release set", "wrong_release_set", "invalid_response", true, false, true},
		{"different PR", "wrong_pr", "invalid_response", true, false, true},
		{"passing verdict without cases", "incomplete_pass", "invalid_response", true, false, true},
		{"missing production consent", "missing_consent", "environment_access_denied", true, false, false},
		{"missing workload consent", "missing_workload", "app_access_denied", true, false, false},
		{"replaced source environment", "replaced_source", "environment_access_denied", true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var previewReads atomic.Int32
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("writer evidence made a %s request", r.Method)
					http.NotFound(w, r)
					return
				}
				var response any
				switch r.URL.Path {
				case "/v1/projects/shop":
					response = api.ProjectResponse{
						ProjectSummaryResponse: api.ProjectSummaryResponse{Slug: "shop", ID: "project-id"},
						Workloads:              []api.ProjectWorkloadResponse{{Slug: "checkout"}, {Slug: "unconsented-worker"}},
					}
				case "/v1/projects/shop/environments/staging":
					id := "staging-id"
					if tc.mode == "replaced_source" && previewReads.Load() != 0 {
						id = "replacement-id"
					}
					response = api.ProjectEnvironmentResponse{ID: id, Slug: "staging", ProjectID: "project-id"}
				case "/v1/projects/shop/environments/production":
					response = api.ProjectEnvironmentResponse{ID: "production-id", Slug: "production", ProjectID: "project-id"}
				case "/v1/apps/checkout":
					response = api.AppResponse{ID: "app-id", Slug: "checkout", ProjectID: "project-id"}
				case "/v1/projects/shop/environments/production/promotion-preview":
					previewReads.Add(1)
					q := r.URL.Query()
					var selection api.ProjectPromotionPostgresWriterSelection
					if err := json.Unmarshal([]byte(q.Get("postgres_writer_selection")), &selection); err != nil ||
						q.Get("from") != "staging" || len(q) != 2 ||
						selection != (api.ProjectPromotionPostgresWriterSelection{App: args.App, PR: args.PR, Migration: args.Migration}) {
						t.Errorf("unexpected preview query %v, decoded selection %+v", q, selection)
					}
					gate := &api.ProjectPromotionPostgresWriterGate{
						Evidence: api.ProjectPromotionPostgresWriterEvidence{
							SchemaVersion: 1, App: args.App, PR: args.PR, Migration: args.Migration, BaseSHA: base, HeadSHA: head,
						},
						Status: "passed", Code: "writer_cases_passed", NextStep: "Continue promotion preflight.",
						Source:      &api.ProjectPromotionPostgresWriterRelease{ReleaseSetID: "source-set", DeploymentID: "source-deploy", CommitSHA: head},
						Destination: &api.ProjectPromotionPostgresWriterRelease{ReleaseSetID: "target-set", DeploymentID: "target-deploy", CommitSHA: base},
						WriterRunID: "11111111-1111-4111-8111-111111111111",
						Cases: []api.PostgresMigrationWriterCase{{
							PostgresMigrationWriterCaseResult: api.PostgresMigrationWriterCaseResult{
								Name: "private-case", Status: "passed", Code: "writer_case_passed", RowsAffected: 1,
							},
						}},
					}
					switch tc.mode {
					case "stale":
						gate.Status, gate.Code, gate.NextStep = "stale", tc.code, "Review the rehearsal for the current release pair."
						gate.Destination.CommitSHA, gate.Evidence.BaseSHA = moved, moved
						gate.RehearsalBaseSHA, gate.RehearsalHeadSHA = base, head
					case "pending":
						gate.Status, gate.Code = "pending", tc.code
					case "missing_gate":
						gate = nil
					case "wrong_deployment":
						gate.Destination.DeploymentID = "unrelated-deployment"
					case "wrong_release_set":
						gate.Source.ReleaseSetID = "unrelated-release"
					case "wrong_pr":
						gate.Evidence.PR++
					case "incomplete_pass":
						gate.Cases = nil
					}
					response = api.ProjectEnvironmentPromotionPreviewResponse{
						ProjectSlug: "shop", FromEnvironment: "staging", ToEnvironment: "production",
						PromotionToken: "private-promotion-token", PostgresWriter: gate,
						FromReleaseSet: &api.ProjectReleaseSetResponse{ID: "source-set"},
						ToReleaseSet:   &api.ProjectReleaseSetResponse{ID: "target-set"},
						Changes: []api.ProjectEnvironmentPromotionChange{{
							WorkloadSlug: "checkout", SourceDeploymentID: "source-deploy", TargetDeploymentID: "target-deploy",
						}},
					}
				default:
					t.Errorf("unexpected request %s", r.URL)
					http.NotFound(w, r)
					return
				}
				if err := json.NewEncoder(w).Encode(response); err != nil {
					t.Error(err)
				}
			}))
			t.Cleanup(backend.Close)
			grants := map[string]EnvironmentGrant{
				"shop/staging": {Project: "shop", ProjectID: "project-id", Environment: "staging", EnvironmentID: "staging-id", Apps: map[string]string{"checkout": "app-id"}},
			}
			if tc.mode != "missing_consent" {
				destination := EnvironmentGrant{Project: "shop", ProjectID: "project-id", Environment: "production", EnvironmentID: "production-id"}
				if tc.mode != "missing_workload" {
					destination.Apps = map[string]string{"checkout": "app-id"}
				}
				grants["shop/production"] = destination
			}
			client, ctx := connectSelectedTestServer(t, backend, Options{
				APIBase: backend.URL, Capabilities: []string{api.ScopeManagedPostgresRead}, Toolsets: []string{ToolsetDiagnose},
				AllowedApps: map[string]string{"checkout": "app-id"}, Environments: &EnvironmentConsent{Named: grants},
			}, "2025-11-25")
			out := callTool(t, ctx, client, postgresWriterEvidenceTool, args, tc.wantError)
			if reads := previewReads.Load(); reads > 1 || (reads == 1) != tc.wantPreview {
				t.Fatalf("promotion preview reads = %d, want preview %t", reads, tc.wantPreview)
			}
			if string(out["code"]) != `"`+tc.code+`"` || (out["manifest"] != nil) != tc.wantManifest {
				t.Fatalf("unexpected writer evidence response %v", out)
			}
			if tc.wantError {
				return
			}
			raw, err := json.Marshal(out)
			if err != nil {
				t.Fatal(err)
			}
			var result postgresWriterEvidenceResult
			if err := json.Unmarshal(raw, &result); err != nil {
				t.Fatal(err)
			}
			if result.Status == "" || result.NextStep == "" || result.Retryable != (tc.mode == "pending") ||
				strings.Contains(string(raw), "private-") || strings.Contains(string(raw), "writer_run_id") {
				t.Fatalf("unexpected writer projection %s", raw)
			}
			if tc.wantManifest && (!result.Manifest.Valid() || result.Manifest.BaseSHA != base || result.Manifest.HeadSHA != head) {
				t.Fatalf("manifest does not pin the exact release pair: %+v", result.Manifest)
			}
			if tc.mode == "stale" && (result.Status != "stale" || result.Destination == nil || result.Destination.CommitSHA != moved || result.RehearsalBase != base) {
				t.Fatalf("stale verdict lost the commit comparison: %s", raw)
			}
		})
	}
}

func TestPostgresWriterEvidenceCatalogRequiresReadAccess(t *testing.T) {
	const endpoint = "https://api.example.test"
	for _, tc := range []struct {
		name, toolset string
		scopes        []string
		wantListed    bool
	}{
		{"PostgreSQL reader", ToolsetDiagnose, []string{api.ScopeManagedPostgresRead}, true},
		{"without PostgreSQL scope", ToolsetDiagnose, []string{api.ScopeProjectEnvironmentRead}, false},
		{"core catalog", ToolsetCore, []string{api.ScopeManagedPostgresRead}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, m, err := newManagementServer(api.NewClient(endpoint, testToken), Options{
				APIBase: endpoint, Toolsets: []string{tc.toolset}, Capabilities: tc.scopes, Environments: &EnvironmentConsent{},
			})
			if err != nil {
				t.Fatal(err)
			}
			if m.toolNames[postgresWriterEvidenceTool] != tc.wantListed || m.toolWrites[postgresWriterEvidenceTool] {
				t.Fatal("unexpected writer evidence catalog or write annotation")
			}
		})
	}
}
