package postgresdiagnosis

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPromotionQueryImpactUsesSavedEvidenceAfterRollback(t *testing.T) {
	const promotionID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	now := time.Now().UTC()
	target := IncidentTarget{DatabaseID: "db-1", AppID: "app-1", EnvironmentID: "env-1"}
	metadata := api.PostgresPromotionQueryCaptureMetadata{PromotionID: promotionID, DatabaseID: target.DatabaseID,
		AppID: target.AppID, EnvironmentID: target.EnvironmentID, CapturedAt: &now, Status: "captured"}
	promotion := api.ProjectEnvironmentPromotionStatusResponse{PromotionID: promotionID, RollbackStatus: "rolled_back",
		PostgresQueryCapture: &api.PostgresPromotionQueryCapture{PostgresPromotionQueryCaptureMetadata: metadata,
			Result: &api.PostgresPromotionQueryImpact{Scope: "database_wide", PromotionID: promotionID, Status: "compared",
				Comparison: &api.PostgresQueryComparison{Verdict: "compared"}}}}
	// Nil live reader proves retrieval does not depend on retained samples.
	got := ComparePromotionQueryImpact(t.Context(), nil, target, promotion, now.Add(48*time.Hour))
	if got.Status != "compared" || got.Capture == nil || got.Capture.CapturedAt == nil || !got.Capture.CapturedAt.Equal(now) {
		t.Fatalf("expected saved comparison after rollback: %+v", got)
	}
	target.DatabaseID = "db-other"
	got = ComparePromotionQueryImpact(t.Context(), nil, target, promotion, now)
	if got.Code != "promotion_rolled_back" || got.Capture != nil || got.Comparison != nil {
		t.Fatalf("saved comparison crossed database identity: %+v", got)
	}
}

func TestPromotionQueryImpact(t *testing.T) {
	const promotionID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	const previousID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	const releaseID = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	const databaseID = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	const projectPath = "/v1/orgs/acme/projects/shop/environments/production"
	const queryPath = "/v1/orgs/acme/postgres/databases/" + databaseID + "/query-insights"
	target := IncidentTarget{AppID: "app-id", App: "checkout", ProjectID: "project-id", DatabaseID: databaseID, Scope: "production", Organization: "acme"}
	cutover := time.Date(2026, time.November, 26, 10, 0, 0, 123000, time.UTC)
	confirmed := cutover.Add(2 * time.Minute)
	beforeStart, afterEnd := cutover.Add(-30*time.Minute), confirmed.Add(30*time.Minute)
	boot := beforeStart.Add(-2 * time.Hour)
	const ttl = 3600
	expires := cutover.Add(ttl * time.Second)
	previous := api.ProjectReleaseSetResponse{ID: previousID, ProjectID: target.ProjectID, Environment: target.Scope, TTLSeconds: ttl,
		ExpiresAt: &expires, CreatedAt: beforeStart.Add(-time.Second),
		Members: []api.ProjectReleaseSetMemberResponse{{AppID: target.AppID, DeploymentID: "previous-deployment"}}}
	active := api.ProjectReleaseSetResponse{ID: releaseID, ProjectID: target.ProjectID, Environment: target.Scope, Active: true,
		CreatedAt: cutover.Add(-time.Second), Members: []api.ProjectReleaseSetMemberResponse{{AppID: target.AppID, DeploymentID: "target-deployment"}}}
	for _, tc := range []struct {
		name string
		code string
		now  time.Time
	}{
		{"comparison", "promotion_query_windows_compared", afterEnd},
		{"restart", "mixed_database_boots", afterEnd},
		{"coverage", "low_coverage", afterEnd},
		{"older_server", "query_window_unavailable", afterEnd},
		{"previous_release_unavailable", "release_history_unavailable", afterEnd},
		{"previous_release_still_active", "cutover_unverified", afterEnd},
		{"new_release", "release_changed_again", afterEnd},
		{"active_changed_during_read", "release_changed_again", afterEnd},
		{"rollback", "promotion_rolled_back", afterEnd},
		{"still_sampling", "waiting_for_samples", afterEnd.Add(-time.Second)},
		{"expired", "history_expired", cutover.Add(24 * time.Hour)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var queryReads, activeReads, previousReads atomic.Int32
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected method %s", r.Method)
					http.Error(w, "method", http.StatusMethodNotAllowed)
					return
				}
				var body any
				switch r.URL.Path {
				case "/v1/orgs/acme/projects":
					body = []api.ProjectSummaryResponse{{ID: target.ProjectID, Slug: "shop"}}
				case projectPath + "/promotions/" + promotionID:
					promotion := api.ProjectEnvironmentPromotionStatusResponse{PromotionID: promotionID, ProjectSlug: "shop", ToEnvironment: target.Scope,
						Status: "succeeded", VerificationStatus: "verified", CompletedAt: confirmed.Format(time.RFC3339Nano),
						CreatedAt:    cutover.Add(-4 * time.Minute).Format(time.RFC3339Nano),
						ReleaseGraph: &api.ProjectEnvironmentPromotionReleaseGraphResponse{TargetReleaseSetID: releaseID, PreviousTargetReleaseSetID: previousID}}
					if tc.name == "rollback" {
						promotion.RollbackStatus = "rolled_back"
					}
					body = promotion
				case projectPath + "/release-sets/" + previousID:
					if previousReads.Add(1) == 1 && tc.name == "previous_release_unavailable" {
						http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
						return
					}
					retired := previous
					if tc.name == "previous_release_still_active" {
						retired.Active = true
					}
					body = retired
				case projectPath + "/release-sets/active":
					current := active
					if activeReads.Add(1) == 2 && tc.name == "active_changed_during_read" {
						current.ID = "other-release"
					}
					body = current
				case projectPath + "/release-sets":
					history := []api.ProjectReleaseSetResponse{active, previous}
					if tc.name == "new_release" {
						newer := active
						newer.ID, newer.CreatedAt = "other-release", confirmed.Add(time.Minute)
						history = append([]api.ProjectReleaseSetResponse{newer}, history...)
					}
					body = api.ProjectReleaseSetListResponse{Items: history}
				case queryPath:
					queryReads.Add(1)
					from, fromErr := time.Parse(time.RFC3339Nano, r.URL.Query().Get("from"))
					to, toErr := time.Parse(time.RFC3339Nano, r.URL.Query().Get("to"))
					isBefore := from.Equal(beforeStart) && to.Equal(cutover)
					isAfter := from.Equal(confirmed) && to.Equal(afterEnd)
					if fromErr != nil || toErr != nil || !(isBefore || isAfter) || r.URL.Query().Has("since_seconds") {
						t.Errorf("unexpected Query Insights request %s", r.URL)
					}
					boots := 1
					report := api.ManagedPostgresQueryInsights{DatabaseID: databaseID, Enabled: true, Since: from, Until: &to,
						ObservedBoots: &boots, ObservedThrough: &to, ObservedSeconds: 1800,
						Queries: []api.ManagedPostgresQueryInsight{
							{QueryID: "1", BootAt: boot, Calls: 100, TotalExecutionMS: 1000},
							{QueryID: "2", BootAt: boot, Calls: 100, TotalExecutionMS: 5000},
						}}
					if isAfter {
						report.Queries[0].Calls = 200
						report.Queries[0].TotalExecutionMS, report.Queries[1].TotalExecutionMS = 4000, 1000
						switch tc.name {
						case "restart":
							boots = 2 // A second boot may have no queries in the ranking.
						case "coverage":
							last := from.Add(20 * time.Minute)
							report.ObservedThrough, report.ObservedSeconds = &last, 1200
						case "older_server":
							report.Until = nil
						}
					}
					body = report
				default:
					t.Errorf("unexpected request %s", r.URL)
					http.NotFound(w, r)
					return
				}
				_ = json.NewEncoder(w).Encode(body)
			}))
			t.Cleanup(backend.Close)
			client := api.NewClient(backend.URL, "fixture").WithProjectOrganization(target.Organization)
			got := ReadPromotionQueryImpact(t.Context(), client, target, promotionID, tc.now)
			if got.Code != tc.code || got.Scope != "database_wide" {
				t.Fatalf("unexpected impact: %+v", got)
			}
			switch tc.name {
			case "comparison":
				if got.Status != "compared" || got.CutoverAt == nil || !got.CutoverAt.Equal(cutover) ||
					got.Comparison == nil || len(got.Comparison.Queries) != 2 || got.Comparison.Queries[0].QueryID != "1" ||
					got.Comparison.Queries[0].Verdict != "slower" || !got.Comparison.Queries[0].LatencyIncreased ||
					!got.Comparison.Queries[0].CallRateIncreased || queryReads.Load() != 2 || activeReads.Load() != 2 {
					t.Fatalf("unexpected successful impact: %+v", got)
				}
			case "previous_release_unavailable":
				if queryReads.Load() != 0 {
					t.Fatal("comparison read query samples without a previous release")
				}
				retried := ReadPromotionQueryImpact(t.Context(), client, target, promotionID, tc.now)
				if retried.Code != "promotion_query_windows_compared" || queryReads.Load() != 2 {
					t.Fatalf("comparison did not recover: %+v", retried)
				}
			case "still_sampling", "expired", "new_release", "rollback", "previous_release_still_active":
				if got.Status != "insufficient_evidence" || queryReads.Load() != 0 {
					t.Fatalf("inconclusive promotion read Query Insights: %+v", got)
				}
			}
		})
	}
}
