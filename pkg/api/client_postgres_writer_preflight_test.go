package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestProjectEnvironmentPromotionWriterPreflightClient(t *testing.T) {
	const qualificationID = "11111111-1111-4111-8111-111111111111"
	evidence := api.ProjectPromotionPostgresWriterEvidence{
		SchemaVersion: 1, App: "orders", PR: 42, Migration: "migrations/002.sql",
		BaseSHA: strings.Repeat("a", 40), HeadSHA: strings.Repeat("b", 40),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		var manifest api.ProjectPromotionPostgresWriterEvidence
		err := json.Unmarshal([]byte(query.Get("postgres_writer_evidence")), &manifest)
		if r.Method != http.MethodGet || r.URL.Path != "/v1/projects/shop/environments/production/promotion-preview" ||
			query.Get("from") != "staging" || query.Get("postgres_writer_qualification") != qualificationID ||
			err != nil || manifest != evidence {
			t.Errorf("unexpected writer preview request: %s %s (%+v, %v)", r.Method, r.URL, manifest, err)
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(api.ProjectEnvironmentPromotionPreviewResponse{
			PostgresWriterPreflight: &api.ProjectPromotionPostgresWriterPreflight{
				QualificationID: qualificationID, ManifestSHA256: evidence.Fingerprint(), ReviewedBaseSHA: evidence.BaseSHA,
				Status: "stale", Code: "postgres_writer_destination_commit_mismatch", NextStep: "Review the new release pair.",
				Destination: &api.ProjectPromotionPostgresWriterRelease{DeploymentID: "target", CommitSHA: strings.Repeat("c", 40)},
			},
		}); err != nil {
			t.Error(err)
		}
	}))
	defer srv.Close()
	client := api.NewClient(srv.URL, "test")
	result, err := client.GetProjectEnvironmentPromotionPreviewWithOptions(t.Context(), "shop", "production", "staging",
		api.ProjectEnvironmentPromotionPreviewOptions{PostgresWriterEvidence: &evidence, PostgresWriterQualificationID: qualificationID})
	if err != nil || result.PostgresWriterPreflight == nil || result.PostgresWriterPreflight.QualificationID != qualificationID ||
		result.PostgresWriterPreflight.Code != "postgres_writer_destination_commit_mismatch" || result.PostgresWriter != nil {
		t.Fatalf("unexpected writer preview: %+v, %v", result, err)
	}

	for _, options := range []api.ProjectEnvironmentPromotionPreviewOptions{
		{PostgresWriterQualificationID: qualificationID},
		{PostgresWriterQualificationID: "invalid", PostgresWriterEvidence: &evidence},
	} {
		if _, err := client.GetProjectEnvironmentPromotionPreviewWithOptions(t.Context(), "shop", "production", "staging", options); err == nil {
			t.Fatalf("accepted invalid writer preview options: %+v", options)
		}
	}
}
