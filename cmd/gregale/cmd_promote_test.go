package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestGitPromote(t *testing.T) {
	const repo = "https://github.com/acme/api"
	const previewID = "4a4800c9-42e8-4050-a58a-98f5bf49ebaa"
	const stageID = "f404e6c2-650e-4b15-90d5-b0b2fd5860e3"
	const publicURL = "https://service.gregale.app/ready"
	const previewURL = "https://preview.gregale.app"
	for _, tc := range []struct {
		name, input      string
		args             []string
		exit             int
		writes, contains string
	}{
		{"stage and activate", "y\ny\nn\n", []string{"promote", previewURL}, 0, "stage activate", "Verified HTTP 200"},
		{"decline stage", "\n", []string{"promote", repo}, 0, "", "0% traffic"},
		{"decline activation", "y\n\n", []string{"promote"}, 0, "stage", publicURL},
		{"json review", "", []string{"--json", "promote"}, 0, "", "stage_production"},
		{"resume stage", "y\nn\n", []string{"resume", repo}, 0, "activate", "Verified HTTP 200"},
		{"resume activation", "n\n", []string{"resume"}, 0, "", "Verified HTTP 200"},
		{"decline retry", "n\n", []string{"resume", repo}, 0, "", "Production"},
		{"wrong public release", "y\ny\n", []string{"promote"}, 1, "stage activate", ""},
		{"changed accepted stage", "y\n", []string{"promote"}, 1, "stage", ""},
		{"wrong stage", "y\n", []string{"promote"}, 1, "stage", ""},
		{"changed hostname", "y\ny\n", []string{"promote"}, 1, "stage activate", ""},
		{"configuration", "y\n", []string{"promote"}, 1, "stage", "Set the value privately"},
		{"unknown target", "", []string{"promote", "https://other.invalid"}, 1, "", ""},
		{"no implicit yes", "", []string{"promote", "--yes"}, 1, "", ""},
		{"reject PR", "", []string{"promote", repo + "/pull/23"}, 1, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr := startTestEnvironment(t)
			t.Setenv("FAAS_TOKEN", "test-token")
			pipeStdin(t, tc.input)
			var writes []string
			sha := strings.Repeat("c", 40)
			proof := func(app, id string) *api.PreviewVerificationResponse {
				return &api.PreviewVerificationResponse{Verified: true, RootSlug: app, CommitSHA: sha, DeploymentID: id, CheckedPath: "/ready", CheckedAt: time.Now(), HTTPStatus: 200}
			}
			preview := api.FirstGitPreview{OperationID: "exact-operation", App: "service", PreviewApp: "preview", PreviewURL: previewURL, RepositoryURL: repo, BaseBranch: "main", CheckPath: "/ready", Visibility: api.AppVisibilityInternal, CommitSHA: sha, DeploymentID: previewID, Status: "verified", Verified: true, Proof: proof("preview", previewID)}
			if tc.name == "resume stage" || tc.name == "resume activation" {
				preview.NextActions = []api.FirstGitNextAction{{ID: strings.ReplaceAll(tc.name, " ", "_"), DeploymentID: stageID}}
			}
			if tc.name == "decline retry" {
				preview.NextActions = []api.FirstGitNextAction{{ID: "resume_stage", DeploymentID: stageID}}
			}
			var paths []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path := strings.TrimPrefix(r.URL.Path, "/v1/first-git-previews")
				paths = append(paths, path)
				if path == "" {
					writeJSONTest(w, api.FirstGitPreviewList{Items: []api.FirstGitPreview{preview}})
					return
				}
				var op api.FirstGitPreviewOperation
				if json.NewDecoder(r.Body).Decode(&op) != nil || op.OperationID != preview.OperationID {
					t.Error("operation changed")
				}
				if tc.name == "json review" && path != "/status" {
					t.Error("JSON review made an active request")
				}
				if !op.StageProduction && !op.ActivateProduction {
					writeJSONTest(w, preview)
					return
				}
				out := preview
				out.DeploymentID, out.Proof, out.Status, out.Verified, out.NextActions = "", nil, "review_required", false, nil
				if op.StageProduction {
					out.Production = &api.FirstGitProductionStage{PreviewDeploymentID: previewID, Scope: api.DefaultEnvScope}
					out.NextActions = []api.FirstGitNextAction{{ID: "stage_production", RequiresApproval: true}}
					if path == "/apply" {
						writes = append(writes, "stage")
						if tc.name == "configuration" {
							out.Status = "configuration_required"
							out.SecretEntry = &api.FirstGitPreviewSecretEntry{Scope: api.DefaultEnvScope, EntryURL: "https://gregale.dev/owner"}
							writeJSONTest(w, out)
							return
						}
						if tc.name == "changed accepted stage" {
							writeJSONTest(w, map[string]string{"id": "4787a261-90ff-46f6-ad6c-07ff325cb1e4"})
							return
						}
						writeJSONTest(w, map[string]string{"id": stageID})
						return
					}
					if tc.name == "decline retry" {
						out.DeploymentID, out.Status, out.DeploymentState = stageID, "pending", "pending"
					} else if tc.name == "resume stage" || len(writes) > 0 {
						out.DeploymentID, out.Status = stageID, "ready_for_verification"
						if path == "/verify" {
							out.Verified, out.Status, out.Proof = true, "verified", proof(out.App, stageID)
							if tc.name == "wrong stage" {
								out.Proof.DeploymentID = previewID
							}
						}
					}
				} else {
					exp := time.Now().Add(time.Minute)
					out.DeploymentID = stageID
					out.Activation = &api.FirstGitProductionActivation{ProductionURL: publicURL, TrafficPercent: 100, Visibility: api.AppVisibilityPublic}
					if path == "/status" && tc.name != "resume activation" {
						out.Activation.ReviewToken, out.Activation.ReviewExpiresAt = "private-review-token", &exp
					} else {
						out.Visibility, out.Status = api.AppVisibilityPublic, "pending"
						if path == "/apply" {
							if op.ActivationReview != "private-review-token" {
								t.Error("did not use reviewed activation")
							}
							writes = append(writes, "activate")
							if tc.name == "changed hostname" {
								out.Activation.ProductionURL = "https://service.example.test/ready"
							}
						}
						if path == "/verify" {
							out.Status, out.Verified = "verified", true
							out.Activation.Proof = &api.PromotionServingVerification{Status: "verified", URL: publicURL, ExpectedDeploymentID: stageID, ObservedDeploymentID: stageID, HTTPStatus: 200, CheckedAt: time.Now()}
							if tc.name == "wrong public release" {
								out.Activation.Proof.ObservedDeploymentID = previewID
							}
						}
					}
				}
				writeJSONTest(w, out)
			}))
			defer srv.Close()
			t.Setenv("FAAS_API", srv.URL)
			code := run(tc.args)
			if code != tc.exit || strings.Join(writes, " ") != tc.writes || !strings.Contains(stdout.String(), tc.contains) || strings.Contains(stdout.String(), "private-review-token") {
				t.Fatalf("exit %d, writes %v, stdout %s, stderr %s", code, writes, stdout.String(), stderr())
			}
			if tc.name == "decline retry" {
				// Declining the retry must stop: no stage, continue or verify.
				for _, path := range paths {
					if path != "" && path != "/status" {
						t.Fatalf("declined retry still called %s (all: %v)", path, paths)
					}
				}
			}
		})
	}
}
