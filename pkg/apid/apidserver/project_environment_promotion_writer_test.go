package apidserver

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestReadPromotionPostgresWriterEvidence(t *testing.T) {
	want := api.ProjectPromotionPostgresWriterEvidence{
		SchemaVersion: 1, App: "orders", PR: 42, Migration: "apps/orders/migrations/002.sql",
		BaseSHA: strings.Repeat("a", 40), HeadSHA: strings.Repeat("b", 40),
	}
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	valid := string(raw)
	for _, tc := range []struct {
		name   string
		values []string
		valid  bool
	}{
		{"omitted", nil, true},
		{"valid", []string{valid}, true},
		{"duplicate parameter", []string{valid, valid}, false},
		{"empty input", []string{""}, false},
		{"oversized", []string{valid + strings.Repeat(" ", api.MaxPromotionPostgresWriterEvidenceBytes)}, false},
		{"caller supplied status", []string{strings.TrimSuffix(valid, "}") + `,"status":"passed"}`}, false},
		{"trailing JSON", []string{valid + "{}"}, false},
		{"un-pinned SHA", []string{strings.Replace(valid, want.HeadSHA, "main", 1)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query := make(url.Values)
			for _, value := range tc.values {
				query.Add("postgres_writer_evidence", value)
			}
			request := httptest.NewRequest("GET", "/promotion-preview?"+query.Encode(), nil)
			evidence, selection, err := readPromotionPostgresWriterInputs(request)
			if selection != nil || (err == nil) != tc.valid || tc.valid && (tc.values == nil && evidence != nil || tc.values != nil && (evidence == nil || *evidence != want)) {
				t.Fatalf("got evidence %+v and error %v", evidence, err)
			}
		})
	}
}

func TestReadPromotionPostgresWriterSelection(t *testing.T) {
	const valid = `{"app":"orders","pr":42,"migration":"apps/orders/migrations/002.sql"}`
	want := api.ProjectPromotionPostgresWriterSelection{App: "orders", PR: 42, Migration: "apps/orders/migrations/002.sql"}
	for _, tc := range []struct {
		name  string
		query url.Values
		valid bool
	}{
		{"selection", url.Values{"postgres_writer_selection": {valid}}, true},
		{"duplicate selection", url.Values{"postgres_writer_selection": {valid, valid}}, false},
		{"mixed inputs", url.Values{"postgres_writer_selection": {valid}, "postgres_writer_evidence": {"{}"}}, false},
		{"caller supplied SHA", url.Values{"postgres_writer_selection": {strings.TrimSuffix(valid, "}") + `,"base_sha":"main"}`}}, false},
		{"missing PR", url.Values{"postgres_writer_selection": {strings.Replace(valid, `,"pr":42`, "", 1)}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest("GET", "/promotion-preview?"+tc.query.Encode(), nil)
			evidence, selection, err := readPromotionPostgresWriterInputs(request)
			if evidence != nil || (err == nil) != tc.valid || tc.valid && (selection == nil || *selection != want) {
				t.Fatalf("got manifest %+v, selection %+v and error %v", evidence, selection, err)
			}
		})
	}
}

func TestPromotionWriterAccessBlocksPreview(t *testing.T) {
	plan := projectEnvironmentPromotionPlan{Preview: api.ProjectEnvironmentPromotionPreviewResponse{
		CanPromote: true, PromotionToken: "preview-token",
	}}
	request := httptest.NewRequest("GET", "/promotion-preview", nil)
	evidence := api.ProjectPromotionPostgresWriterEvidence{App: "orders"}
	new(server).attachPromotionPostgresWriter(request, state.Account{}, &plan, evidence)
	preview := plan.Preview
	if preview.CanPromote || preview.PromotionToken != "" || len(preview.BlockingReasons) != 1 ||
		preview.PostgresWriter == nil || preview.PostgresWriter.Code != "postgres_writer_access_required" ||
		preview.PostgresWriter.Evidence != evidence {
		t.Fatalf("unauthorized writer preview: %+v", preview)
	}
}

func TestPromotionWriterSelectionReadsReleaseCommitsOnlyWithAccess(t *testing.T) {
	selection := api.ProjectPromotionPostgresWriterSelection{App: "orders", PR: 42, Migration: "migrations/002.sql"}
	acct := state.Account{ID: "account"}
	source, destination := strings.Repeat("a", 40), strings.Repeat("b", 40)
	for _, allowed := range []bool{false, true} {
		plan := projectEnvironmentPromotionPlan{
			Preview: api.ProjectEnvironmentPromotionPreviewResponse{CanPromote: true, PromotionToken: "preview-token"},
			Sources: map[string]state.Deployment{"orders": {CommitSHA: source}},
			Targets: map[string]state.Deployment{"orders": {CommitSHA: destination}},
		}
		request := httptest.NewRequest("GET", "/promotion-preview", nil)
		if allowed {
			request = request.WithContext(authmw.WithPrincipal(request.Context(), acct, &state.APIKey{
				Scopes: []string{api.ScopeManagedPostgresRead},
			}, nil))
		}
		new(server).attachSelectedPromotionPostgresWriter(request, acct, &plan, selection)
		gate := plan.Preview.PostgresWriter
		if gate == nil || gate.Evidence.Selection() != selection || plan.Preview.CanPromote || plan.Preview.PromotionToken != "" {
			t.Fatalf("expected a blocked selection when no rehearsal store is configured: %+v", plan.Preview)
		}
		if allowed {
			if gate.Code != "postgres_writer_evidence_unavailable" || gate.Evidence.BaseSHA != destination || gate.Evidence.HeadSHA != source {
				t.Fatalf("authorized selection lost its release commits: %+v", gate)
			}
		} else if gate.Code != "postgres_writer_access_required" || gate.Evidence.BaseSHA != "" || gate.Evidence.HeadSHA != "" {
			t.Fatalf("unauthorized selection exposed release commits: %+v", gate)
		}
	}
}

type writerLineageFixture struct {
	t        *testing.T
	receipt  state.ProjectEnvironmentPromotion
	workload state.ProjectEnvironmentPromotionWorkload
	origin   state.Deployment
}

func (f writerLineageFixture) ProjectEnvironmentPromotionByID(_ context.Context, account, project, target, id string) (state.ProjectEnvironmentPromotion, []state.ProjectEnvironmentPromotionWorkload, error) {
	f.t.Helper()
	if account != "owner" || project != "shop" || target != "production" || id != f.receipt.ID {
		f.t.Fatalf("unexpected receipt lookup: %s/%s/%s/%s", account, project, target, id)
	}
	return f.receipt, []state.ProjectEnvironmentPromotionWorkload{f.workload}, nil
}

func (f writerLineageFixture) DeploymentByID(_ context.Context, id string) (state.Deployment, error) {
	if id != f.origin.ID {
		return state.Deployment{}, state.ErrNotFound
	}
	return f.origin, nil
}

func TestPromotionWriterDeploymentRootFollowsCopiedRelease(t *testing.T) {
	const promotionID = "77fb7991-c4d0-431a-962c-f602ea2f6bda"
	app := state.App{ID: "app-id", AccountID: "owner", Slug: "orders", RootDir: "apps/orders"}
	origin := state.Deployment{
		ID: "original", AppID: app.ID, Scope: "staging", Kind: state.DeploymentKindGitHub,
		CommitSHA: strings.Repeat("a", 40), SourceRoot: app.RootDir,
	}
	origin.SourceURL = "github://acme/orders@" + origin.CommitSHA
	copied := origin
	copied.ID, copied.Scope, copied.SourceRoot = "copied", state.DefaultEnvScope, ""
	copied.Reason = projectEnvironmentPromotionDeploymentReason(promotionID)
	fixture := writerLineageFixture{
		t: t, origin: origin,
		receipt: state.ProjectEnvironmentPromotion{ID: promotionID, FromEnvironment: "staging", ToEnvironment: "production"},
		workload: state.ProjectEnvironmentPromotionWorkload{
			WorkloadSlug: app.Slug, SourceDeploymentID: origin.ID, TargetDeploymentID: copied.ID,
		},
	}
	if root, ok := promotionWriterDeploymentRoot(t.Context(), fixture, app, "shop", copied); !ok || root != app.RootDir {
		t.Fatalf("copied deployment's source directory = %q, %t", root, ok)
	}
	wrongTarget := fixture
	wrongTarget.workload.TargetDeploymentID = "other"
	if _, ok := promotionWriterDeploymentRoot(t.Context(), wrongTarget, app, "shop", copied); ok {
		t.Fatal("accepted a receipt for another deployment")
	}
	wrongOrigin := fixture
	wrongOrigin.origin.AppID = "other"
	if _, ok := promotionWriterDeploymentRoot(t.Context(), wrongOrigin, app, "shop", copied); ok {
		t.Fatal("accepted an origin owned by another workload")
	}
}
