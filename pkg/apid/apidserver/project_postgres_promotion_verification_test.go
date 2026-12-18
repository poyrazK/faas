package apidserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

type postgresVerificationTestStore struct {
	state.Store // teststorecheck:allow supplies optional promotion evidence readers that statetest.Store would hide
	t           *testing.T
}

func (s postgresVerificationTestStore) ProjectBySlug(_ context.Context, account, slug string) (state.Project, error) {
	if account != "account" || slug != "shop" {
		s.t.Fatal("unexpected project read", account, slug)
	}
	return state.Project{ID: "project", Slug: "shop"}, nil
}

func (s postgresVerificationTestStore) ProjectEnvironmentBySlug(_ context.Context, account, project, slug string) (state.ProjectEnvironment, error) {
	if account != "account" || project != "project" || slug != "prod" {
		s.t.Fatal("unexpected environment read", account, project, slug)
	}
	return state.ProjectEnvironment{ID: "env", ProjectID: project, Slug: slug}, nil
}

func (s postgresVerificationTestStore) PostgresPromotionVerification(_ context.Context, env state.ProjectEnvironment, org, id string, budget api.PostgresPromotionQueryAlertThresholds, explain bool, now time.Time) (api.PostgresPromotionVerification, error) {
	if env.ID != "env" || org != "org" {
		s.t.Fatal("unscoped verification", env, org)
	}
	if id == "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb" {
		return api.PostgresPromotionVerification{}, state.ErrNotFound
	}
	report := api.PostgresPromotionVerification{
		PromotionID: id, Environment: env.Slug, Status: api.PostgresPromotionVerificationPending, Thresholds: budget, CheckedAt: now,
	}
	if explain {
		report.Status = api.PostgresPromotionVerificationRegressed
		report.Explanation = &api.PostgresPromotionVerificationExplanation{Scope: "database_wide", MatchingQueryCount: 1}
	}
	return report, nil
}

func TestPostgresPromotionVerificationHTTP(t *testing.T) {
	s := &server{store: postgresVerificationTestStore{t: t}}
	acct := state.Account{ID: "account"}
	const id = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	for _, tc := range []struct {
		name, promotion, query string
		limited                bool
		status                 int
	}{
		{"exact report", id, "?min_slowdown_percent=40", false, 200},
		{"explained report", id, "?min_slowdown_percent=40&explain=true", false, 200},
		{"duplicate explain", id, "?explain=false&explain=true", false, 400},
		{"invalid explain", id, "?explain=1", false, 400},
		{"unknown promotion", "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb", "", false, 404},
		{"latest rejected", "latest", "", false, 400},
		{"duplicate budget", id, "?min_slowdown_percent=40&min_slowdown_percent=50", false, 400},
		{"limited key denied", id, "", true, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/verification"+tc.query, nil)
			key := &state.APIKey{Scopes: []string{api.ScopeManagedPostgresRead}, ProjectLimited: tc.limited}
			ctx := authmw.WithPrincipal(r.Context(), acct, key, nil)
			r = r.WithContext(managedpostgres.WithOwnership(ctx, "org", acct.ID))
			r.SetPathValue("slug", "shop")
			r.SetPathValue("environment", "prod")
			r.SetPathValue("promotion", tc.promotion)
			w := httptest.NewRecorder()
			s.getPostgresPromotionVerification(w, r, acct)
			if w.Code != tc.status {
				t.Fatalf("status %d, want %d: %s", w.Code, tc.status, w.Body.String())
			}
			if w.Code == http.StatusOK {
				var report api.PostgresPromotionVerification
				if err := json.Unmarshal(w.Body.Bytes(), &report); err != nil || report.PromotionID != id ||
					report.Thresholds.MinLatencyIncreasePercent != 40 ||
					report.Thresholds.MinAddedExecutionMSPerMinute != 1000 || w.Header().Get("Cache-Control") != "no-store" {
					t.Fatalf("report %+v, error %v", report, err)
				}
				if (report.Explanation != nil) != (r.URL.Query().Get("explain") == "true") {
					t.Fatalf("unexpected explanation %+v", report.Explanation)
				}
			}
		})
	}
}

func (s postgresVerificationTestStore) PostgresPromotionTimeline(_ context.Context, env state.ProjectEnvironment, org, id string, byBinding bool, now time.Time) (api.PostgresPromotionTimeline, error) {
	if env.ID != "env" || org != "org" {
		s.t.Fatal("unscoped timeline", env, org)
	}
	if id == "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb" {
		return api.PostgresPromotionTimeline{}, state.ErrNotFound
	}
	report := api.PostgresPromotionTimeline{
		PromotionID: id, Environment: env.Slug, Scope: "database_wide", CheckedAt: now,
		Events: []api.PostgresPromotionTimelineEvent{{Kind: "release_cutover", At: now, Source: "comparison", Phase: "rollout"}},
	}
	if byBinding {
		report.Sources.QueryErrors.ByBinding = &api.PostgresPromotionTimelineBindingBreakdown{Groups: []api.PostgresPromotionTimelineBindingGroup{}}
	}
	return report, nil
}

func (s postgresVerificationTestStore) PostgresPromotionSavedTimeline(ctx context.Context, env state.ProjectEnvironment, org, id string, byBinding bool, now time.Time) (api.PostgresPromotionTimeline, error) {
	report, err := s.PostgresPromotionTimeline(ctx, env, org, id, byBinding, now)
	if err == nil {
		report.Snapshot = &api.PostgresPromotionTimelineSnapshot{Status: "saved", Code: "timeline_saved", SchemaVersion: 1, SavedAt: &now}
	}
	return report, err
}

func TestPostgresPromotionTimelineHTTP(t *testing.T) {
	s := &server{store: postgresVerificationTestStore{t: t}}
	acct := state.Account{ID: "account"}
	const id = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	for _, tc := range []struct {
		name, promotion, query string
		limited                bool
		status                 int
	}{
		{"exact timeline", id, "", false, 200},
		{"binding groups", id, "?by_binding=true", false, 200},
		{"saved binding groups", id, "?by_binding=true&saved=true", false, 200},
		{"duplicate saved selector", id, "?saved=true&saved=false", false, 400},
		{"duplicate filter", id, "?by_binding=true&by_binding=false", false, 400},
		{"unknown promotion", "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb", "", false, 404},
		{"latest rejected", "latest", "", false, 400},
		{"limited key denied", id, "?by_binding=true&saved=true", true, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/timeline"+tc.query, nil)
			key := &state.APIKey{Scopes: []string{api.ScopeManagedPostgresRead}, ProjectLimited: tc.limited}
			ctx := authmw.WithPrincipal(r.Context(), acct, key, nil)
			r = r.WithContext(managedpostgres.WithOwnership(ctx, "org", acct.ID))
			r.SetPathValue("slug", "shop")
			r.SetPathValue("environment", "prod")
			r.SetPathValue("promotion", tc.promotion)
			w := httptest.NewRecorder()
			s.getPostgresPromotionTimeline(w, r, acct)
			if w.Code != tc.status {
				t.Fatalf("status %d, want %d: %s", w.Code, tc.status, w.Body.String())
			}
			if w.Code == http.StatusOK {
				var report api.PostgresPromotionTimeline
				if err := json.Unmarshal(w.Body.Bytes(), &report); err != nil || report.PromotionID != id ||
					len(report.Events) != 1 || report.Events[0].Phase != "rollout" || w.Header().Get("Cache-Control") != "no-store" ||
					(report.Sources.QueryErrors.ByBinding != nil) != (r.URL.Query().Get("by_binding") == "true") ||
					(report.Snapshot != nil) != (r.URL.Query().Get("saved") == "true") {
					t.Fatalf("report %+v, error %v", report, err)
				}
			}
		})
	}
}

func TestPostgresErrorHistoryWindow(t *testing.T) {
	const interval = "from=2026-12-05T12:00:00Z&until=2026-12-05T12:30:00Z"
	const id = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	for _, tc := range []struct {
		query, binding string
		ok             bool
	}{
		{interval, "", true},
		{interval + "&binding=" + id, id, true},
		{interval + "&binding=unattributed", "unattributed", true},
		{interval + "&binding=checkout", "", false},
		{interval + "&binding=unattributed&binding=" + id, "", false},
		{interval + "&since_seconds=3600", "", false},
		{"from=2026-12-05T12:00:00Z&binding=" + id, "", false},
		{"from=2026-12-05T12:00:00Z&until=2026-12-04T12:30:00Z", "", false},
	} {
		t.Run(tc.query, func(t *testing.T) {
			query, err := url.ParseQuery(tc.query)
			if err != nil {
				t.Fatal(err)
			}
			window, problem := postgresErrorHistoryWindow(id, query)
			if (problem == nil) != tc.ok || (tc.ok && (window.DatabaseID != id || window.Binding != tc.binding ||
				window.Until.Sub(window.From) != 30*time.Minute)) {
				t.Fatalf("unexpected window %+v, problem %+v", window, problem)
			}
		})
	}
}
