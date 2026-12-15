package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestProjectEnvironmentPreviewWriterFlagBlocksWhenEvidenceIsMissing(t *testing.T) {
	resetJSONOut(t)
	evidence := api.ProjectPromotionPostgresWriterEvidence{
		SchemaVersion: 1, App: "orders", PR: 42, Migration: "apps/orders/migrations/002.sql",
		BaseSHA: strings.Repeat("a", 40), HeadSHA: strings.Repeat("b", 40),
	}
	content, err := json.Marshal(evidence)
	if err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(t.TempDir(), "postgres-writer.json")
	if err := os.WriteFile(manifest, content, 0o600); err != nil {
		t.Fatal(err)
	}
	f := authedFakeAPI(t, `{"project_slug":"shop","from_environment":"staging","to_environment":"production","can_promote":true,"promotion_token":"older-server-token"}`, http.StatusOK)
	var out bytes.Buffer
	previousOut, oldJSON := osStdout, jsonOutput
	osStdout, jsonOutput = &out, true
	t.Cleanup(func() { osStdout, jsonOutput = previousOut, oldJSON })
	if code := cmdProjectsEnvironmentPromotionPreview([]string{"shop", "--from", "staging", "--to", "production", "--postgres-writer-evidence", manifest}); code != 1 {
		t.Fatalf("missing writer evidence reported exit %d: %s", code, &out)
	}
	if f.sawMethod != http.MethodGet || f.sawPath != "/v1/projects/shop/environments/production/promotion-preview" {
		t.Fatalf("request route: %s %s", f.sawMethod, f.sawPath)
	}
	query, err := url.ParseQuery(f.sawQuery)
	if err != nil || query.Get("from") != "staging" || query.Get("postgres_writer_evidence") != string(content) {
		t.Fatalf("unexpected writer evidence query: %s, %v", f.sawQuery, err)
	}
	var preview api.ProjectEnvironmentPromotionPreviewResponse
	if err := json.Unmarshal(out.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	if preview.CanPromote || preview.PromotionToken != "" || preview.PostgresWriter == nil ||
		preview.PostgresWriter.Evidence != evidence || preview.PostgresWriter.Code != "postgres_writer_preflight_unavailable" {
		t.Fatalf("missing writer evidence did not block preview: %s", &out)
	}
}

func TestProjectEnvironmentPromoteWriterRefusesPreviewOnlyServer(t *testing.T) {
	resetJSONOut(t)
	evidence := api.ProjectPromotionPostgresWriterEvidence{
		SchemaVersion: 1, App: "orders", PR: 42, Migration: "apps/orders/migrations/002.sql",
		BaseSHA: strings.Repeat("a", 40), HeadSHA: strings.Repeat("b", 40),
	}
	content, err := json.Marshal(evidence)
	if err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(t.TempDir(), "postgres-writer.json")
	if err := os.WriteFile(manifest, content, 0o600); err != nil {
		t.Fatal(err)
	}
	preview, err := json.Marshal(api.ProjectEnvironmentPromotionPreviewResponse{
		ProjectSlug: "shop", FromEnvironment: "staging", ToEnvironment: "production",
		CanPromote: true, PromotionToken: "preview-only-token",
		Changes: []api.ProjectEnvironmentPromotionChange{{
			WorkloadSlug: "orders", SourceDeploymentID: "source", TargetDeploymentID: "destination",
		}},
		PostgresWriter: &api.ProjectPromotionPostgresWriterGate{
			Evidence: evidence, Status: "passed", Code: "writer_cases_passed", NextStep: "Continue.",
			Source:      &api.ProjectPromotionPostgresWriterRelease{DeploymentID: "source", CommitSHA: evidence.HeadSHA},
			Destination: &api.ProjectPromotionPostgresWriterRelease{DeploymentID: "destination", CommitSHA: evidence.BaseSHA},
			WriterRunID: "88888888-8888-4888-8888-888888888888",
			Cases: []api.PostgresMigrationWriterCase{{PostgresMigrationWriterCaseResult: api.PostgresMigrationWriterCaseResult{
				Name: "legacy-writer", Status: "passed", Code: "writer_case_passed", RowsAffected: 1,
			}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	f := authedFakeAPI(t, string(preview), http.StatusOK)
	var out bytes.Buffer
	oldOut, oldJSON := osStdout, jsonOutput
	osStdout, jsonOutput = &out, true
	t.Cleanup(func() { osStdout, jsonOutput = oldOut, oldJSON })
	code := cmdProjectsEnvironmentPromote([]string{"shop", "--from", "staging", "--to", "production", "--postgres-writer-evidence", manifest, "--yes"})
	if code != 1 || f.sawMethod != http.MethodGet || !strings.Contains(out.String(), "postgres_writer_admission_unavailable") {
		t.Fatalf("preview-only server: exit=%d last request=%s %s output=%s", code, f.sawMethod, f.sawPath, &out)
	}
}
