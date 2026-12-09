package apidserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/promotion"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPromotionPostgresSchemaRejectsDifferentDestination(t *testing.T) {
	const project = "11111111-1111-4111-8111-111111111111"
	const environment = "22222222-2222-4222-8222-222222222222"
	const database = "33333333-3333-4333-8333-333333333333"
	manifest := api.ProjectPromotionPostgresSchemaManifest{
		SchemaVersion: 1, ProjectID: project, EnvironmentID: environment,
		Databases: []api.ProjectPromotionPostgresSchemaBaseline{{DatabaseID: database, SHA256: strings.Repeat("b", 64)}},
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	target := "/promotion-preview?postgres_schema_baselines=" + url.QueryEscape(string(raw))
	req := httptest.NewRequest(http.MethodGet, target, nil)
	decoded, err := readPromotionPostgresSchemaBaselines(req)
	if err != nil || decoded == nil || decoded.EnvironmentID != environment {
		t.Fatalf("schema manifest = %+v, err = %v", decoded, err)
	}
	if _, err := readPromotionPostgresSchemaBaselines(httptest.NewRequest(http.MethodGet, target+"&postgres_schema_baselines=ignored", nil)); err == nil {
		t.Fatal("duplicate manifest accepted")
	}
	srv := &server{}
	plan := projectEnvironmentPromotionPlan{
		ProjectID: project, TargetEnvironment: state.ProjectEnvironment{ID: database, Slug: "production"},
		Preview: api.ProjectEnvironmentPromotionPreviewResponse{CanPromote: true, PromotionToken: "preview-token"},
	}
	srv.attachPromotionPostgresSchema(req, state.Account{}, &plan, *decoded)
	if plan.Preview.CanPromote || plan.Preview.PromotionToken != "" || plan.Preview.PostgresSchema == nil ||
		plan.Preview.PostgresSchema.Code != "postgres_schema_destination_mismatch" {
		t.Fatalf("schema gate accepted a replaced destination: %+v", plan.Preview)
	}
}

func TestPromotionSchemaBindsReviewedManifest(t *testing.T) {
	const project = "11111111-1111-4111-8111-111111111111"
	const environment = "22222222-2222-4222-8222-222222222222"
	token, err := projectEnvironmentPromotionToken("account", project, "shop", "staging", "production", "", "", "", "", "", false, "base")
	if err != nil {
		t.Fatal(err)
	}
	baselines := []api.ProjectPromotionPostgresSchemaBaseline{
		{DatabaseID: "33333333-3333-4333-8333-333333333333", SHA256: strings.Repeat("a", 64)},
		{DatabaseID: "44444444-4444-4444-8444-444444444444", SHA256: strings.Repeat("b", 64)},
	}
	bind := func(baselines []api.ProjectPromotionPostgresSchemaBaseline) string {
		t.Helper()
		manifest := api.ProjectPromotionPostgresSchemaManifest{
			SchemaVersion: 1, ProjectID: project, EnvironmentID: environment, Databases: baselines,
		}
		plan := projectEnvironmentPromotionPlan{
			ProjectID: project, TargetEnvironment: state.ProjectEnvironment{ID: environment},
			Preview: api.ProjectEnvironmentPromotionPreviewResponse{PromotionHash: "base", PromotionToken: token},
		}
		if problem := bindPromotionPostgresSchema(&plan, &manifest); problem != nil {
			t.Fatal(problem)
		}
		wire, err := promotion.DecodeToken(plan.Preview.PromotionToken)
		if err != nil || wire.PostgresSchema == nil || wire.PostgresSchema.Fingerprint() != manifest.Fingerprint() ||
			wire.PromotionHash != plan.Preview.PromotionHash || wire.PromotionHash == "base" {
			t.Fatalf("token and approval identities differ: %+v %v", wire, err)
		}
		return wire.PromotionHash
	}
	reviewed := bind(baselines)
	reordered := []api.ProjectPromotionPostgresSchemaBaseline{baselines[1], baselines[0]}
	if bind(reordered) != reviewed {
		t.Fatal("manifest order changed the promotion identity")
	}
	reordered[0].SHA256 = strings.Repeat("c", 64)
	if bind(reordered) == reviewed {
		t.Fatal("new baseline reused the promotion identity")
	}
}

func TestPromotionSchemaAdmissionRetryGuidance(t *testing.T) {
	for _, tc := range []struct {
		status, code string
		httpStatus   int
		retryable    bool
	}{
		{"unknown", "postgres_schema_unavailable", http.StatusServiceUnavailable, true},
		{"drift", "postgres_schema_drift", http.StatusConflict, false},
		{"unknown", "postgres_schema_inventory_mismatch", http.StatusConflict, false},
	} {
		check := api.ProjectPromotionPostgresSchemaObservation{
			Verdict: api.ProjectPromotionPostgresSchemaGate{Status: tc.status, Code: tc.code},
		}
		problem := promotionSchemaAdmissionProblem(check)
		if problem.Status != tc.httpStatus || problem.Retryable == nil || *problem.Retryable != tc.retryable ||
			problem.PromotionSchemaCheck == nil || problem.PromotionSchemaCheck.Verdict.Code != tc.code {
			t.Fatalf("unexpected guidance for %s: %+v", tc.code, problem)
		}
	}
}
