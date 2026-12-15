package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type schemaPromotionFixture struct {
	*environmentFixture
	manifest          api.ProjectPromotionPostgresSchemaManifest
	gate              *api.ProjectPromotionPostgresSchemaGate
	token             string
	previews          int
	admissionProblem  *api.Problem
	admissionRefusals int
}

func newSchemaPromotionFixture(t *testing.T) (*schemaPromotionFixture, *httptest.Server, Options) {
	t.Helper()
	const projectID = "11111111-1111-4111-8111-111111111111"
	const productionID = "22222222-2222-4222-8222-222222222222"
	const databaseID = "33333333-3333-4333-8333-333333333333"
	f := &schemaPromotionFixture{
		environmentFixture: &environmentFixture{
			projectID: projectID, productionID: productionID, stagingID: "env-staging", hash: strings.Repeat("e", 64),
			account: "account-one", appID: "app-one", protected: true,
		},
		manifest: api.ProjectPromotionPostgresSchemaManifest{
			SchemaVersion: 1, ProjectID: projectID, EnvironmentID: productionID,
			Databases: []api.ProjectPromotionPostgresSchemaBaseline{{DatabaseID: databaseID, SHA256: strings.Repeat("a", 64)}},
		},
		token: "original-schema-bound-promotion-token",
	}
	f.gate = &api.ProjectPromotionPostgresSchemaGate{
		ManifestSHA256: f.manifest.Fingerprint(), Status: "match", Code: "postgres_schema_matches_baselines",
		NextStep:  "The current schema matches the approved baseline.",
		Databases: []api.ProjectPromotionPostgresSchemaRow{{DatabaseID: databaseID, Status: "match", Code: "postgres_schema_matches_baseline"}},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/projects/shop/environments/production/promote" {
			f.mu.Lock()
			problem := f.admissionProblem
			if problem != nil {
				f.admissionRefusals++
			}
			f.mu.Unlock()
			if problem != nil {
				api.WriteProblem(w, problem)
				return
			}
		}
		if r.URL.Path != "/v1/projects/shop/environments/production/promotion-preview" {
			f.serve(w, r)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.previews++
		w.Header().Set("Content-Type", "application/json")
		query := r.URL.Query()
		var supplied api.ProjectPromotionPostgresSchemaManifest
		if r.Method != http.MethodGet || query.Get("from") != "staging" ||
			json.Unmarshal([]byte(query.Get("postgres_schema_baselines")), &supplied) != nil ||
			supplied.Fingerprint() != f.manifest.Fingerprint() {
			t.Errorf("promotion preview did not use the original schema manifest")
		}
		_ = json.NewEncoder(w).Encode(api.ProjectEnvironmentPromotionPreviewResponse{
			ProjectSlug: "shop", FromEnvironment: "staging", ToEnvironment: "production", ApprovalRequired: f.protected,
			CanPromote: f.gate == nil || f.gate.Status == "match", PromotionHash: f.hash, PromotionToken: f.token,
			PostgresSchema: f.gate,
			Changes:        []api.ProjectEnvironmentPromotionChange{{WorkloadSlug: "alpha", SourceDeploymentID: "source-release", TargetDeploymentID: "target-release"}},
		})
	}))
	t.Cleanup(srv.Close)
	opts := environmentTestOptions(srv, true)
	opts.Capabilities = []string{api.ScopeAppsRead, api.ScopeProjectEnvironmentRead, api.ScopeManagedPostgresRead}
	for key, grant := range opts.Environments.Named {
		grant.ProjectID = projectID
		if grant.Environment == "production" {
			grant.EnvironmentID = productionID
		}
		opts.Environments.Named[key] = grant
	}
	return f, srv, opts
}

func TestEnvironmentPromotionSchemaManifestRecheckedBeforeApply(t *testing.T) {
	for _, tc := range []struct {
		name, status, verdictCode, rowCode, errorCode, recovery string
	}{
		{"destination drifted", "drift", "postgres_schema_drift", "postgres_schema_drift", api.CodePromotionPostgresSchemaNeedsReview, "inspect"},
		{"database inventory changed", "unknown", "postgres_schema_inventory_mismatch", "postgres_schema_database_not_bound", api.CodePromotionPostgresSchemaNeedsReview, "inspect"},
		{"temporary catalog outage", "unknown", "postgres_schema_evidence_unavailable", "postgres_schema_catalog_unavailable", api.CodePromotionPostgresSchemaUnavailable, "retry_same_plan"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, srv, opts := newSchemaPromotionFixture(t)
			store, path, key := testStateStore(t)
			opts.planStore, opts.planNamespace = store, "schema-review"
			cs, ctx := connectConfiguredTestServer(t, srv, opts, "2026-07-28")
			args := environmentPlanArgs()
			args["postgres_schema_baselines"] = f.manifest
			plan := callTool(t, ctx, cs, "gregale_plan_environment_promotion", args, false)
			id := environmentPlanID(t, plan)
			var review api.ProjectPromotionPostgresSchemaGate
			if err := json.Unmarshal(plan["postgres_schema"], &review); err != nil || !review.Matches(f.manifest) ||
				review.ManifestSHA256 != f.manifest.Fingerprint() || strings.Contains(string(plan["postgres_schema"]), f.manifest.Databases[0].SHA256) {
				t.Fatalf("unexpected schema review %s (%v)", plan["postgres_schema"], err)
			}
			if err := cs.Close(); err != nil {
				t.Fatal(err)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			restored, err := OpenStateStore(path, key)
			if err != nil {
				t.Fatal(err)
			}
			defer restored.Close()
			opts.planStore = restored
			cs, ctx = connectConfiguredTestServer(t, srv, opts, "2026-07-28")
			savedArgs := map[string]any{"project": "shop", "environment": "production", "plan_id": id}
			saved := callTool(t, ctx, cs, "gregale_get_environment_plan", savedArgs, false)
			if !strings.Contains(string(saved["plan"]), f.manifest.Fingerprint()) ||
				strings.Contains(string(saved["plan"]), f.manifest.Databases[0].SHA256) {
				t.Fatalf("saved review lost the schema fingerprint or leaked a baseline: %s", saved["plan"])
			}
			f.mu.Lock()
			originalGate := f.gate
			rows := []api.ProjectPromotionPostgresSchemaRow{{DatabaseID: f.manifest.Databases[0].DatabaseID, Status: tc.status, Code: tc.rowCode}}
			if tc.verdictCode == "postgres_schema_inventory_mismatch" {
				rows = append(rows, api.ProjectPromotionPostgresSchemaRow{DatabaseID: "44444444-4444-4444-8444-444444444444", Status: "unknown", Code: "postgres_schema_baseline_missing"})
			}
			f.gate = &api.ProjectPromotionPostgresSchemaGate{
				ManifestSHA256: f.manifest.Fingerprint(), Status: tc.status, Code: tc.verdictCode,
				Databases: rows, NextStep: "PRIVATE_NATIVE_SCHEMA_NOTE",
			}
			f.token = ""
			f.mu.Unlock()
			applyArgs := map[string]any{"plan_id": id}
			out := callTool(t, ctx, cs, "gregale_apply_environment_promotion", applyArgs, true)
			var recovery Recovery
			if err := json.Unmarshal(out["recovery"], &recovery); err != nil || recovery.Action != tc.recovery ||
				string(out["code"]) != `"`+tc.errorCode+`"` || string(out["outcome"]) != `"refused"` {
				t.Fatalf("unexpected schema refusal: %v (%v)", out, err)
			}
			if recovery.Action == "inspect" {
				if recovery.Tool != "gregale_check_environment_plan" || len(recovery.Arguments) != len(savedArgs) ||
					recovery.Arguments["plan_id"] != id || recovery.Arguments["project"] != "shop" || recovery.Arguments["environment"] != "production" {
					t.Fatalf("schema refusal lost its scoped diagnosis call: %+v", recovery)
				}
				savedArgs = recovery.Arguments
			}
			check := callTool(t, ctx, cs, "gregale_check_environment_plan", savedArgs, false)
			var observation environmentPlanSchemaObservation
			evidence := check["postgres_schema"]
			if err := json.Unmarshal(evidence, &observation); err != nil || observation.CheckedAt.IsZero() ||
				observation.ManifestSHA256 != f.manifest.Fingerprint() || observation.Status != tc.status ||
				observation.Code != tc.verdictCode || !slices.Equal(observation.Databases, rows) ||
				strings.Contains(string(evidence), "PRIVATE_NATIVE_SCHEMA_NOTE") || strings.Contains(string(evidence), f.manifest.Databases[0].SHA256) {
				t.Fatalf("plan check lost or leaked schema evidence: %s (%v)", evidence, err)
			}
			if recovery.Action == "inspect" && (string(check["baseline_check"]) != `"changed"` || !strings.Contains(string(check["drift"]), "postgres_schema")) {
				t.Fatalf("plan check missed the schema change: %v", check)
			}
			f.mu.Lock()
			reviews, writes := f.reviewRequests, f.writes
			f.gate, f.token = originalGate, "fresh-schema-bound-promotion-token"
			f.mu.Unlock()
			if reviews != 0 || writes != 0 {
				t.Fatalf("schema refusal requested approval or submitted the promotion: reviews=%d writes=%d", reviews, writes)
			}
			if tc.recovery != "retry_same_plan" {
				return
			}
			if recovery.Tool != applyEnvironmentPromotionTool || len(recovery.Arguments) != 1 || recovery.Arguments["plan_id"] != id {
				t.Fatalf("invalid same-plan retry: %+v", recovery)
			}
			pending := callTool(t, ctx, cs, recovery.Tool, recovery.Arguments, false)
			if string(pending["status"]) != `"approval_pending"` {
				t.Fatalf("recovered plan did not preserve human approval: %v", pending)
			}
			f.mu.Lock()
			f.approved = true
			f.mu.Unlock()
			success := callTool(t, ctx, cs, recovery.Tool, recovery.Arguments, false)
			f.mu.Lock()
			defer f.mu.Unlock()
			if string(success["promotion_id"]) != `"promotion-one"` || f.reviewRequests != 1 || f.writes != 1 {
				t.Fatalf("same-plan retry did not submit the reviewed promotion once: %v", success)
			}
			var request api.PromoteProjectEnvironmentRequest
			if err := json.Unmarshal([]byte(f.bodies[0]), &request); err != nil ||
				request.PromotionToken != "original-schema-bound-promotion-token" || f.keys[0] != "gmcp-env-promote-"+id {
				t.Fatal("same-plan retry changed the reviewed token or idempotency key")
			}
		})
	}
}

func TestEnvironmentPromotionSchemaAdmissionDiagnosisSurvivesRestart(t *testing.T) {
	f, backend, opts := newSchemaPromotionFixture(t)
	store, path, key := testStateStore(t)
	opts.planStore, opts.planNamespace = store, "schema-admission"
	cs, ctx := connectConfiguredTestServer(t, backend, opts, "2026-07-28")
	args := environmentPlanArgs()
	args["postgres_schema_baselines"] = f.manifest
	planID := environmentPlanID(t, callTool(t, ctx, cs, "gregale_plan_environment_promotion", args, false))
	checkedAt := time.Now().UTC().Truncate(time.Second)
	row := api.ProjectPromotionPostgresSchemaRow{DatabaseID: f.manifest.Databases[0].DatabaseID, Status: "drift", Code: "postgres_schema_drift"}
	problem := api.NewProblem(http.StatusConflict, api.CodePromotionPostgresSchemaNeedsReview, "Promotion blocked", "Review the destination database.")
	problem.PromotionSchemaCheck = &api.ProjectPromotionPostgresSchemaObservation{
		CheckedAt: checkedAt,
		Verdict: api.ProjectPromotionPostgresSchemaGate{
			ManifestSHA256: f.manifest.Fingerprint(), Status: "drift", Code: "postgres_schema_drift",
			Databases: []api.ProjectPromotionPostgresSchemaRow{row}, NextStep: "PRIVATE_SCHEMA_DEFINITION",
		},
	}
	f.mu.Lock()
	f.admissionProblem = problem
	f.mu.Unlock()
	out := callTool(t, ctx, cs, "gregale_apply_environment_promotion", map[string]any{"plan_id": planID, "approval_token": "private-human-approval"}, true)
	var recovery Recovery
	if err := json.Unmarshal(out["recovery"], &recovery); err != nil || recovery.Action != "inspect" ||
		recovery.Tool != "gregale_check_environment_plan" || recovery.Arguments["plan_id"] != planID {
		t.Fatalf("missing admission diagnosis: %v (%v)", out, err)
	}
	if err := cs.Close(); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	restored, err := OpenStateStore(path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	opts.planStore = restored
	cs, ctx = connectConfiguredTestServer(t, backend, opts, "2026-07-28")
	check := callTool(t, ctx, cs, recovery.Tool, recovery.Arguments, false)
	var observation environmentPlanSchemaObservation
	if err := json.Unmarshal(check["postgres_schema"], &observation); err != nil || !observation.CheckedAt.Equal(checkedAt) ||
		!slices.Equal(observation.Databases, []api.ProjectPromotionPostgresSchemaRow{row}) ||
		string(check["apply_eligibility"]) != `"blocked"` || strings.Contains(string(check["postgres_schema"]), "PRIVATE_SCHEMA_DEFINITION") {
		t.Fatalf("recorded admission diagnosis missing or unsafe: %v (%v)", check, err)
	}
	if err := cs.Close(); err != nil {
		t.Fatal(err)
	}
	opts.Capabilities = []string{api.ScopeAppsRead, api.ScopeProjectEnvironmentRead}
	cs, ctx = connectConfiguredTestServer(t, backend, opts, "2026-07-28")
	check = callTool(t, ctx, cs, recovery.Tool, recovery.Arguments, false)
	if len(check["postgres_schema"]) != 0 {
		t.Fatalf("admission diagnosis escaped PostgreSQL read consent: %v", check)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.admissionRefusals != 1 || f.previews != 2 || f.reviewRequests != 0 || f.approvalPolls != 0 || f.writes != 0 {
		t.Fatalf("diagnosis changed the review, reread the catalog or applied the promotion: %+v", f.environmentFixture)
	}
}

func TestEnvironmentPromotionSchemaRequiresBoundEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		previews   int
	}{
		{"missing verdict", "postgres_schema_admission_unavailable", 1},
		{"missing promotion token", "postgres_schema_admission_unavailable", 1},
		{"wrong fingerprint", "postgres_schema_admission_unavailable", 1},
		{"wrong destination", "invalid_argument", 0},
		{"missing PostgreSQL read", codePromotionPostgresSchemaAccess, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, srv, opts := newSchemaPromotionFixture(t)
			manifest := f.manifest
			f.mu.Lock()
			switch tc.name {
			case "missing verdict":
				f.gate = nil
			case "missing promotion token":
				f.token = ""
			case "wrong fingerprint":
				f.gate.ManifestSHA256 = strings.Repeat("f", 64)
			case "wrong destination":
				manifest.EnvironmentID = "44444444-4444-4444-8444-444444444444"
			case "missing PostgreSQL read":
				opts.Capabilities = []string{api.ScopeAppsRead, api.ScopeProjectEnvironmentRead}
			}
			f.mu.Unlock()
			cs, ctx := connectConfiguredTestServer(t, srv, opts, "2026-07-28")
			args := environmentPlanArgs()
			args["postgres_schema_baselines"] = manifest
			out := callTool(t, ctx, cs, "gregale_plan_environment_promotion", args, true)
			f.mu.Lock()
			defer f.mu.Unlock()
			if string(out["code"]) != `"`+tc.code+`"` || f.previews != tc.previews || f.reviewRequests != 0 || f.writes != 0 {
				t.Fatalf("unchecked schema evidence reached planning: %v, previews=%d", out, f.previews)
			}
		})
	}
}
