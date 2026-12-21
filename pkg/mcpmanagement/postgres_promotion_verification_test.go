package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresPromotionVerificationConsent(t *testing.T) {
	const promotion = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	const prefix = "/v1/projects/shop"
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case prefix:
			_ = json.NewEncoder(w).Encode(api.ProjectResponse{ProjectSummaryResponse: api.ProjectSummaryResponse{ID: "p", Slug: "shop"}})
		case prefix + "/environments/prod":
			_ = json.NewEncoder(w).Encode(api.ProjectEnvironmentResponse{ID: "dst", Slug: "prod", ProjectID: "p"})
		case prefix + "/environments/staging":
			_ = json.NewEncoder(w).Encode(api.ProjectEnvironmentResponse{ID: "src", Slug: "staging", ProjectID: "p"})
		case prefix + "/environments/prod/promotions/" + promotion + "/postgres-verification":
			if r.URL.Query().Get("explain") != "true" {
				t.Error("missing explanation opt-in")
			}
			_ = json.NewEncoder(w).Encode(api.PostgresPromotionVerification{
				ProjectID: "p", Project: "shop", EnvironmentID: "dst", Environment: "prod", FromEnvironment: "staging",
				PromotionID: promotion, Status: "regressed", Code: "query_regression_detected", Thresholds: api.DefaultPostgresPromotionQueryAlertThresholds(),
				Explanation: &api.PostgresPromotionVerificationExplanation{Scope: "database_wide", MatchingQueryCount: 1},
			})
		case prefix + "/environments/prod/promotions/" + promotion + "/postgres-timeline":
			if r.URL.Query().Get("by_binding") != "true" || r.URL.Query().Get("saved") != "true" {
				t.Error("missing saved binding breakdown opt-in")
			}
			_ = json.NewEncoder(w).Encode(api.PostgresPromotionTimeline{
				ProjectID: "p", Project: "shop", EnvironmentID: "dst", Environment: "prod", FromEnvironment: "staging",
				PromotionID: promotion, Scope: "database_wide",
				Snapshot: &api.PostgresPromotionTimelineSnapshot{Status: "saved", Code: "timeline_saved", SchemaVersion: 1},
				Events:   []api.PostgresPromotionTimelineEvent{{Kind: "database_compute_started", Source: "compute_activity", Phase: "rollout"}},
				Sources: api.PostgresPromotionTimelineSources{QueryErrors: api.PostgresPromotionTimelineQueryErrors{
					ByBinding: &api.PostgresPromotionTimelineBindingBreakdown{Groups: []api.PostgresPromotionTimelineBindingGroup{{Kind: "unattributed"}}},
				}},
			})
		default:
			t.Errorf("unexpected API call %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(backend.Close)
	m := &management{client: api.NewClient(backend.URL, "test"), opts: Options{Environments: &EnvironmentConsent{
		Named: map[string]EnvironmentGrant{"shop/prod": {ProjectID: "p", EnvironmentID: "dst"}},
	}}}
	args := postgresPromotionVerificationArgs{Project: "shop", Environment: "prod", PromotionID: promotion, Explain: true}
	if _, err := m.getPostgresPromotionVerification(t.Context(), args); err == nil {
		t.Fatal("verification bypassed source consent")
	}
	timelineArgs := postgresPromotionTimelineArgs{Project: "shop", Environment: "prod", PromotionID: promotion, ByBinding: true, Saved: true}
	if _, err := m.getPostgresPromotionTimeline(t.Context(), timelineArgs); err == nil {
		t.Fatal("timeline bypassed source consent")
	}
	m.opts.Environments.Named["shop/staging"] = EnvironmentGrant{ProjectID: "p", EnvironmentID: "src"}
	result, err := m.getPostgresPromotionVerification(t.Context(), args)
	if err != nil {
		t.Fatal(err)
	}
	guarded := result.(*guardedRead)
	report := guarded.value.(api.PostgresPromotionVerification)
	if err := guarded.check(t.Context()); err != nil || report.Status != "regressed" ||
		report.Explanation == nil || report.Explanation.MatchingQueryCount != 1 {
		t.Fatalf("unexpected guarded verification %+v, error %v", guarded.value, err)
	}
	result, err = m.getPostgresPromotionTimeline(t.Context(), timelineArgs)
	if err != nil {
		t.Fatal(err)
	}
	guarded = result.(*guardedRead)
	timeline := guarded.value.(api.PostgresPromotionTimeline)
	if err := guarded.check(t.Context()); err != nil || len(timeline.Events) != 1 || timeline.Events[0].Phase != "rollout" ||
		timeline.Sources.QueryErrors.ByBinding == nil || len(timeline.Sources.QueryErrors.ByBinding.Groups) != 1 ||
		timeline.Snapshot == nil || timeline.Snapshot.SchemaVersion != 1 {
		t.Fatalf("unexpected guarded timeline %+v, error %v", timeline, err)
	}
}
