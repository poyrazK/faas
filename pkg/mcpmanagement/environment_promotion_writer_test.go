package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

type writerPromotionFixture struct {
	*environmentFixture
	manifest     api.ProjectPromotionPostgresWriterEvidence
	gate         *api.ProjectPromotionPostgresWriterGate
	token        string
	previewReads int
}

func newWriterPromotionFixture(t *testing.T) (*writerPromotionFixture, *httptest.Server) {
	t.Helper()
	manifest := api.ProjectPromotionPostgresWriterEvidence{
		SchemaVersion: 1, App: "alpha", PR: 42, Migration: "migrations/042.sql",
		BaseSHA: strings.Repeat("a", 40), HeadSHA: strings.Repeat("b", 40),
	}
	f := &writerPromotionFixture{
		environmentFixture: &environmentFixture{
			projectID: "project-one", productionID: "env-production", stagingID: "env-staging",
			account: "account-one", appID: "app-one", hash: strings.Repeat("d", 64), protected: true,
		},
		manifest: manifest, token: "original-writer-bound-promotion-token",
		gate: &api.ProjectPromotionPostgresWriterGate{
			Evidence: manifest, Status: "passed", Code: "writer_cases_passed", NextStep: "Continue promotion preflight.",
			EnforcedAtPromotion: true, WriterRunID: "12345678-1234-4234-8234-123456789abc",
			Source:      &api.ProjectPromotionPostgresWriterRelease{ReleaseSetID: "staging-set", DeploymentID: "source-release", CommitSHA: manifest.HeadSHA},
			Destination: &api.ProjectPromotionPostgresWriterRelease{ReleaseSetID: "production-set", DeploymentID: "target-release", CommitSHA: manifest.BaseSHA},
			Cases: []api.PostgresMigrationWriterCase{{PostgresMigrationWriterCaseResult: api.PostgresMigrationWriterCaseResult{
				Name: "private-writer-case", Status: "passed", Code: "writer_case_passed", RowsAffected: 1,
			}}},
		},
	}
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/projects/shop/environments/production/promotion-preview" {
			f.serve(w, r)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.previewReads++
		q := r.URL.Query()
		var evidence api.ProjectPromotionPostgresWriterEvidence
		if r.Method != http.MethodGet || q.Get("from") != "staging" || len(q) != 2 ||
			json.Unmarshal([]byte(q.Get("postgres_writer_evidence")), &evidence) != nil || evidence != f.manifest {
			t.Errorf("unexpected promotion preview request %s %s", r.Method, r.URL)
		}
		response := api.ProjectEnvironmentPromotionPreviewResponse{
			ProjectSlug: "shop", FromEnvironment: "staging", ToEnvironment: "production",
			CanPromote: f.gate == nil || f.gate.Status == "passed", ApprovalRequired: f.protected,
			PromotionHash: f.hash, PromotionToken: f.token, PostgresWriter: f.gate,
			FromReleaseSet: &api.ProjectReleaseSetResponse{ID: "staging-set"},
			ToReleaseSet:   &api.ProjectReleaseSetResponse{ID: "production-set"},
			Changes: []api.ProjectEnvironmentPromotionChange{{
				WorkloadSlug: "alpha", SourceDeploymentID: "source-release", TargetDeploymentID: "target-release",
			}},
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(response); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(b.Close)
	return f, b
}

func (f *writerPromotionFixture) moveProduction() {
	f.gate.Destination.CommitSHA = strings.Repeat("c", 40)
	f.gate.Status, f.gate.Code = "stale", "postgres_writer_destination_commit_mismatch"
	f.gate.NextStep = "Use writer evidence covering the release currently serving the destination."
	f.token = ""
}

func TestEnvironmentPromotionWriterManifestRecheckedBeforeApply(t *testing.T) {
	for _, tc := range []struct {
		mode        string
		wantBlocked bool
	}{
		{"production moved", true},
		{"rehearsal changed", true},
		{"same reviewed evidence", false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			f, b := newWriterPromotionFixture(t)
			planStore, path, key := testStateStore(t)
			opts := environmentTestOptions(b, true)
			opts.Capabilities = []string{api.ScopeManagedPostgresRead}
			opts.planStore, opts.planNamespace = planStore, "writer-review"
			cs, ctx := connectConfiguredTestServer(t, b, opts, "2026-07-28")
			args := environmentPlanArgs()
			args["postgres_writer_evidence"] = f.manifest
			plan := callTool(t, ctx, cs, "gregale_plan_environment_promotion", args, false)
			id := environmentPlanID(t, plan)
			var review environmentPromotionWriterReview
			if err := json.Unmarshal(plan["postgres_writer"], &review); err != nil || review.Status != "passed" ||
				review.Source.CommitSHA != f.manifest.HeadSHA || review.Destination.CommitSHA != f.manifest.BaseSHA ||
				review.Manifest != f.manifest || !review.EnforcedAtPromotion || strings.Contains(string(plan["postgres_writer"]), "private-writer-case") {
				t.Fatalf("unexpected writer plan review %s (%v)", plan["postgres_writer"], err)
			}

			// Reopen the saved plan to exercise persistence of the exact reviewed run and manifest.
			if err := cs.Close(); err != nil {
				t.Fatal(err)
			}
			if err := planStore.Close(); err != nil {
				t.Fatal(err)
			}
			restored, err := OpenStateStore(path, key)
			if err != nil {
				t.Fatal(err)
			}
			defer restored.Close()
			opts.planStore = restored
			cs, ctx = connectConfiguredTestServer(t, b, opts, "2026-07-28")
			savedArgs := map[string]any{"project": "shop", "environment": "production", "plan_id": id}
			saved := callTool(t, ctx, cs, "gregale_get_environment_plan", savedArgs, false)
			if !strings.Contains(string(saved["plan"]), `"postgres_writer":`) || strings.Contains(string(saved["plan"]), f.gate.WriterRunID) {
				t.Fatalf("saved review lost the writer verdict or exposed private evidence: %v", saved)
			}

			f.mu.Lock()
			// A fresh native preview token need not have the original issuance time.
			f.token = "refreshed-writer-bound-promotion-token"
			switch tc.mode {
			case "production moved":
				f.moveProduction()
			case "rehearsal changed":
				// Even if the preview reports the same promotion hash, require the reviewed run.
				f.gate.WriterRunID = "87654321-4321-4321-8234-123456789abc"
			}
			f.mu.Unlock()
			if tc.wantBlocked {
				check := callTool(t, ctx, cs, "gregale_check_environment_plan", savedArgs, false)
				if string(check["baseline_check"]) != `"changed"` || !strings.Contains(string(check["drift"]), "postgres_writer") {
					t.Fatalf("plan check missed writer drift: %v", check)
				}
			}
			apply := map[string]any{"plan_id": id}
			if !tc.wantBlocked {
				apply["approval_token"] = "human-review-approval"
			}
			out := callTool(t, ctx, cs, "gregale_apply_environment_promotion", apply, tc.wantBlocked)
			f.mu.Lock()
			defer f.mu.Unlock()
			if tc.wantBlocked {
				if string(out["code"]) != `"plan_stale"` || f.reviewRequests != 0 || f.writes != 0 || f.previewReads != 3 {
					t.Fatalf("writer drift was allowed past preflight: %v, reviews=%d writes=%d previews=%d", out, f.reviewRequests, f.writes, f.previewReads)
				}
				if tc.mode == "production moved" && (!strings.Contains(string(out["message"]), f.manifest.BaseSHA) ||
					!strings.Contains(string(out["message"]), f.gate.Destination.CommitSHA) ||
					!strings.Contains(string(out["message"]), f.gate.Code)) {
					t.Fatalf("writer drift response lost the commit comparison: %v", out)
				}
				return
			}
			if string(out["promotion_id"]) != `"promotion-one"` || f.previewReads != 2 || f.writes != 1 {
				t.Fatalf("reviewed promotion was not submitted exactly once: %v", out)
			}
			var request api.PromoteProjectEnvironmentRequest
			if err := json.Unmarshal([]byte(f.bodies[0]), &request); err != nil || request.PromotionToken != "original-writer-bound-promotion-token" {
				t.Fatalf("apply did not use the original writer-bound token: %+v (%v)", request, err)
			}
		})
	}
}

func TestEnvironmentPromotionWriterRequiresBoundEvidence(t *testing.T) {
	for _, tc := range []struct {
		mode string
		code string
	}{
		{"missing writer verdict", "postgres_writer_admission_unavailable"},
		{"unbound pass", "postgres_writer_admission_unavailable"},
		{"production moved", "postgres_writer_destination_commit_mismatch"},
		{"missing postgres read", "postgres_writer_access_required"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			f, b := newWriterPromotionFixture(t)
			opts := environmentTestOptions(b, true)
			opts.Capabilities = []string{api.ScopeManagedPostgresRead}
			f.mu.Lock()
			switch tc.mode {
			case "missing writer verdict":
				f.gate = nil
			case "unbound pass":
				f.gate.EnforcedAtPromotion = false
			case "production moved":
				f.moveProduction()
			case "missing postgres read":
				opts.Capabilities = nil
			}
			f.mu.Unlock()
			cs, ctx := connectConfiguredTestServer(t, b, opts, "2026-07-28")
			args := environmentPlanArgs()
			args["postgres_writer_evidence"] = f.manifest
			out := callTool(t, ctx, cs, "gregale_plan_environment_promotion", args, true)
			if string(out["code"]) != `"`+tc.code+`"` || out["plan_id"] != nil {
				t.Fatalf("unsafe writer plan response: %v", out)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.writes != 0 || f.reviewRequests != 0 || (tc.mode == "missing postgres read" && f.previewReads != 0) {
				t.Fatalf("blocked writer evidence reached the promotion path: %+v", f)
			}
		})
	}
}
