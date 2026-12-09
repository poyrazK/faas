package apidserver_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/apid/managedpg"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPromotionWriterPreflightChecksRunningDestination(t *testing.T) {
	srv, store, acct, project, app := apidserver.NewProjectLifecycleFixture(t)
	ctx := t.Context()
	if _, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{
		AccountID: acct.ID, ProjectID: project.ID, Slug: "staging",
	}); err != nil {
		t.Fatal(err)
	}
	manifest := app.Manifest
	manifest.RevisionPinTTLSeconds = 3600
	app, err := store.UpdateApp(ctx, app.ID, state.UpdateAppParams{Manifest: &manifest})
	if err != nil {
		t.Fatal(err)
	}
	evidence := api.ProjectPromotionPostgresWriterEvidence{
		SchemaVersion: 1, App: app.Slug, PR: 42, Migration: "migrations/002.sql",
		BaseSHA: strings.Repeat("a", 40), HeadSHA: strings.Repeat("b", 40),
	}
	runningSHA := strings.Repeat("c", 40)
	publish := func(environment, sha string) state.ProjectReleaseSet {
		t.Helper()
		deployment, err := store.CreateDeployment(ctx, state.Deployment{
			AppID: app.ID, Scope: environment, Kind: state.DeploymentKindGitHub,
			CommitSHA: sha, ImageDigest: "sha256:" + sha, Status: state.DeployPending,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDeploymentLive(ctx, deployment.ID); err != nil {
			t.Fatal(err)
		}
		release, err := store.PublishProjectReleaseSet(ctx, acct.ID, project.ID, environment, 1800,
			[]state.ProjectReleaseMember{{AppID: app.ID, DeploymentID: deployment.ID}})
		if err != nil {
			t.Fatal(err)
		}
		return release
	}
	source := publish("staging", evidence.HeadSHA)
	publish("production", evidence.BaseSHA)
	qualification := createProjectEnvironmentQualificationForTest(t, store, acct, project, "staging", source.ID, "passed", "passed")
	destination := publish("production", runningSHA)
	allowed, err := managedpg.ParseRollout("writer_rehearsal", "*")
	if err != nil {
		t.Fatal(err)
	}
	// Commit drift must be reported before the service accesses retained PR evidence.
	srv.SetPromotionWriterRehearsalForTest(new(managedpg.MigrationRehearsalStore), allowed)
	encoded, err := json.Marshal(evidence)
	if err != nil {
		t.Fatal(err)
	}
	handler := srv.Handler()
	for _, tc := range []struct {
		name, qualificationID, code string
		scopes                      []string
		exposeDestination           bool
	}{
		{"scoped CI", qualification.ID, "postgres_writer_destination_commit_mismatch", []string{api.ScopeProjectEnvironmentRead, api.ScopeProjectEnvironmentQualify}, true},
		{"read only", qualification.ID, "postgres_writer_preflight_access_required", []string{api.ScopeProjectEnvironmentRead}, false},
		{"unmatched qualification", "11111111-1111-4111-8111-111111111111", "postgres_writer_source_qualification_changed", []string{api.ScopeProjectEnvironmentRead, api.ScopeProjectEnvironmentQualify}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			token, hash, err := api.GenerateAPIKey()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.CreateAPIKey(ctx, acct.ID, hash, tc.name, tc.scopes); err != nil {
				t.Fatal(err)
			}
			query := url.Values{
				"from": {"staging"}, "postgres_writer_qualification": {tc.qualificationID}, "postgres_writer_evidence": {string(encoded)},
			}
			req := httptest.NewRequest(http.MethodGet, "/v1/projects/shop/environments/production/promotion-preview?"+query.Encode(), nil)
			req.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			var preview api.ProjectEnvironmentPromotionPreviewResponse
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &preview) != nil || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("writer preview: %d %s", w.Code, w.Body.String())
			}
			v := preview.PostgresWriterPreflight
			if preview.CanPromote || preview.PromotionToken != "" || preview.PostgresWriter != nil ||
				v == nil || v.Code != tc.code || v.QualificationID != tc.qualificationID || v.ManifestSHA256 != evidence.Fingerprint() ||
				v.ReviewedBaseSHA != evidence.BaseSHA || v.Retryable || (v.Destination != nil) != tc.exposeDestination {
				t.Fatalf("unexpected writer preflight: %s", w.Body.String())
			}
			if tc.exposeDestination && (v.Status != "stale" || v.Destination.CommitSHA != runningSHA ||
				v.Destination.ReleaseSetID != destination.ID || v.Source == nil || v.Source.CommitSHA != evidence.HeadSHA) {
				t.Fatalf("writer release pair: %s", w.Body.String())
			}
		})
	}
}
