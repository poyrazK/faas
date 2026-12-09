package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestProjectEnvironmentWriterEvidenceSavesOnlyPassingReleasePair(t *testing.T) {
	current := api.ProjectPromotionPostgresWriterEvidence{
		SchemaVersion: 1, App: "orders", PR: 42, Migration: "apps/orders/migrations/002.sql",
		BaseSHA: strings.Repeat("a", 40), HeadSHA: strings.Repeat("b", 40),
	}
	oldBase := strings.Repeat("c", 40)
	for _, name := range []string{"passing pair", "destination moved", "older server", "different selected deployment", "already saved"} {
		t.Run(name, func(t *testing.T) {
			resetJSONOut(t)
			var output bytes.Buffer
			oldOut, oldJSON := osStdout, jsonOutput
			osStdout, jsonOutput = &output, true
			t.Cleanup(func() { osStdout, jsonOutput = oldOut, oldJSON })
			out := filepath.Join(t.TempDir(), "postgres-writer.json")
			preview := api.ProjectEnvironmentPromotionPreviewResponse{
				ProjectSlug: "shop", FromEnvironment: "staging", ToEnvironment: "production",
				PromotionToken: "must-stay-out-of-manifest-output",
				Changes: []api.ProjectEnvironmentPromotionChange{{
					WorkloadSlug: "orders", SourceDeploymentID: "source", TargetDeploymentID: "destination",
				}},
				FromReleaseSet: &api.ProjectReleaseSetResponse{ID: "source-set"},
				ToReleaseSet:   &api.ProjectReleaseSetResponse{ID: "target-set"},
				PostgresWriter: &api.ProjectPromotionPostgresWriterGate{
					Evidence: current, Status: "passed", Code: "writer_cases_passed", NextStep: "Continue.",
					Source:      &api.ProjectPromotionPostgresWriterRelease{DeploymentID: "source", ReleaseSetID: "source-set", CommitSHA: current.HeadSHA},
					Destination: &api.ProjectPromotionPostgresWriterRelease{DeploymentID: "destination", ReleaseSetID: "target-set", CommitSHA: current.BaseSHA},
					WriterRunID: "88888888-8888-4888-8888-888888888888",
					Cases: []api.PostgresMigrationWriterCase{{PostgresMigrationWriterCaseResult: api.PostgresMigrationWriterCaseResult{
						Name: "legacy-writer", Status: "passed", Code: "writer_case_passed", RowsAffected: 1,
					}}},
				},
			}
			preserved := name == "destination moved" || name == "already saved"
			if preserved {
				if err := os.WriteFile(out, []byte("existing manifest"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			wantCode := "writer_cases_passed"
			switch name {
			case "destination moved":
				preview.PostgresWriter.Status, preview.PostgresWriter.Code = "stale", "commit_pair_changed"
				preview.PostgresWriter.RehearsalBaseSHA, preview.PostgresWriter.RehearsalHeadSHA = oldBase, current.HeadSHA
				wantCode = "commit_pair_changed"
			case "older server":
				preview.PostgresWriter = nil
				wantCode = "postgres_writer_selection_unavailable"
			case "different selected deployment":
				preview.PostgresWriter.Destination.DeploymentID = "other-destination"
				wantCode = "postgres_writer_selection_unavailable"
			}

			body, err := json.Marshal(preview)
			if err != nil {
				t.Fatal(err)
			}
			f := authedFakeAPI(t, string(body), http.StatusOK)
			path := []string{"environment", "writer", "evidence"}
			if name == "destination moved" {
				path = []string{"environment", "writer-evidence"}
			}
			exit := run(append(path, "shop", "--from", "staging", "--to", "production",
				"--app", current.App, "--pr", "42", "--migration", current.Migration, "--out", out, "--json"))
			if (name == "passing pair" && exit != 0) || (name != "passing pair" && exit != 1) {
				t.Fatalf("unexpected exit %d: %s", exit, &output)
			}
			query, err := url.ParseQuery(f.sawQuery)
			if err != nil || f.sawMethod != http.MethodGet || f.sawPath != "/v1/projects/shop/environments/production/promotion-preview" ||
				query.Get("from") != "staging" || query.Has("postgres_writer_evidence") {
				t.Fatalf("unexpected request %s %s?%s", f.sawMethod, f.sawPath, f.sawQuery)
			}
			var selected api.ProjectPromotionPostgresWriterSelection
			if err := json.Unmarshal([]byte(query.Get("postgres_writer_selection")), &selected); err != nil || selected != current.Selection() {
				t.Fatalf("unexpected selection: %+v, %v", selected, err)
			}
			if preserved {
				saved, err := os.ReadFile(out)
				if err != nil || string(saved) != "existing manifest" {
					t.Fatalf("existing manifest changed: %s, %v", saved, err)
				}
			}
			if name == "already saved" {
				return
			}
			var result projectEnvironmentWriterEvidenceResult
			if err := json.Unmarshal(output.Bytes(), &result); err != nil || result.PostgresWriter.Code != wantCode ||
				strings.Contains(output.String(), preview.PromotionToken) {
				t.Fatalf("unexpected JSON result: %s, %v", &output, err)
			}
			if name == "passing pair" {
				manifest, err := readPromotionPostgresWriterManifest(out)
				if err != nil || manifest == nil || *manifest != current || result.Manifest == nil || *result.Manifest != current || result.Path != out {
					t.Fatalf("invalid file or receipt: %+v, %+v, %v", manifest, result, err)
				}
				return
			}
			if result.Manifest != nil || result.Path != "" {
				t.Fatalf("blocked result advertised a manifest: %+v", result)
			}
			if name == "destination moved" && (result.PostgresWriter.Destination.CommitSHA != current.BaseSHA ||
				result.PostgresWriter.RehearsalBaseSHA != oldBase) {
				t.Fatalf("missing current and rehearsed destination commits: %+v", result.PostgresWriter)
			}
			if !preserved {
				if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("blocked check created a file: %v", err)
				}
			}
		})
	}
}
