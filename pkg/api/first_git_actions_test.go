package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestFirstGitAcceptedDeployment(t *testing.T) {
	const id = "4a4800c9-42e8-4050-a58a-98f5bf49ebaa"
	for _, stage := range []bool{false, true} {
		for _, tc := range []struct {
			name, accepted, operation string
			wantError                 bool
		}{
			{"same release", id, "review", false},
			{"different release", "f404e6c2-650e-4b15-90d5-b0b2fd5860e3", "review", true},
			{"different review", id, "other", true},
			{"missing acceptance", "", "review", true},
		} {
			name := "preview"
			if stage {
				name = "stage"
			}
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var req api.FirstGitPreviewOperation
					if json.NewDecoder(r.Body).Decode(&req) != nil || req.OperationID != "review" || req.StageProduction != stage {
						t.Error("request changed the operation or production target")
					}
					switch r.URL.Path {
					case "/v1/first-git-previews/apply":
						w.WriteHeader(http.StatusAccepted)
						_ = json.NewEncoder(w).Encode(map[string]string{"id": tc.accepted})
					case "/v1/first-git-previews/status":
						_ = json.NewEncoder(w).Encode(api.FirstGitPreview{OperationID: tc.operation, DeploymentID: id, Status: "pending"})
					default:
						t.Error("unexpected request", r.URL.Path)
					}
				}))
				defer s.Close()
				c := api.NewClient(s.URL, "test")
				submit := c.ApplyFirstGitPreview
				if stage {
					submit = c.StageFirstGitProduction
				}
				out, err := submit(t.Context(), "review")
				if (err != nil) != tc.wantError || err == nil && out.DeploymentID != id {
					t.Fatalf("deployment %q, error %v", out.DeploymentID, err)
				}
			})
		}
	}
}

func TestFirstGitExactProductionEvidence(t *testing.T) {
	const preview = "4a4800c9-42e8-4050-a58a-98f5bf49ebaa"
	const id = "f404e6c2-650e-4b15-90d5-b0b2fd5860e3"
	const url = "https://service.gregale.app/ready"
	row := api.FirstGitPreview{App: "service", Status: "verified", Verified: true, Visibility: api.AppVisibilityInternal, CommitSHA: strings.Repeat("c", 40), CheckPath: "/ready", DeploymentID: id}
	row.Production = &api.FirstGitProductionStage{PreviewDeploymentID: preview, Scope: api.DefaultEnvScope}
	row.Proof = &api.PreviewVerificationResponse{RootSlug: row.App, CommitSHA: row.CommitSHA, CheckedPath: row.CheckPath, DeploymentID: id, HTTPStatus: http.StatusOK, CheckedAt: time.Now(), Verified: true}
	if !row.HasExactStageProof(preview) || row.HasExactStageProof(id) {
		t.Fatal("stage lost the original preview identity")
	}
	row.Proof.CheckedPath = "/other"
	if row.HasExactStageProof(preview) {
		t.Fatal("stage accepted another path")
	}
	row.Production, row.Proof, row.Visibility = nil, nil, api.AppVisibilityPublic
	row.Activation = &api.FirstGitProductionActivation{Visibility: api.AppVisibilityPublic, ProductionURL: url, TrafficPercent: 100,
		Proof: &api.PromotionServingVerification{Status: api.PromotionServingVerified, URL: url, ExpectedDeploymentID: id, ObservedDeploymentID: id, HTTPStatus: http.StatusCreated, CheckedAt: time.Now()}}
	if !row.HasExactActivationProof() {
		t.Fatal("valid public proof was rejected")
	}
	row.Activation.Proof.ObservedDeploymentID = preview
	if row.HasExactActivationProof() {
		t.Fatal("public proof accepted the preview deployment")
	}
}
