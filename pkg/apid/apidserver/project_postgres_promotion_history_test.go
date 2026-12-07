package apidserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPostgresPromotionHistoryRequiresAccountWideRead(t *testing.T) {
	s := &server{}
	for _, key := range []state.APIKey{
		{Scopes: []string{api.ScopeAppsRead}},
		{Scopes: []string{api.ScopeManagedPostgresRead}, AppID: "app"},
		{Scopes: []string{api.ScopeManagedPostgresRead}, ProjectLimited: true},
	} {
		r := httptest.NewRequest(http.MethodGet, "/v1/projects/shop/environments/production/promotions?postgres=true", nil)
		r = r.WithContext(authmw.WithPrincipal(r.Context(), state.Account{ID: "account"}, &key, nil))
		w := httptest.NewRecorder()
		s.listProjectEnvironmentPromotions(w, r, state.Account{ID: "account"})
		if w.Code != http.StatusForbidden {
			t.Fatalf("history authorization status for %+v = %d, want 403", key, w.Code)
		}
	}
}

type postgresPromotionHistoryTestStore struct {
	state.Store // teststorecheck:allow supplies the optional promotion history reader that statetest.Store would hide
	calls       int
	ids         []string
	env         string
	org         string
}

func (s *postgresPromotionHistoryTestStore) PostgresPromotionCaptureHistory(_ context.Context, env, org string, ids []string, _ time.Time) (map[string]api.PostgresPromotionCaptureHistoryItem, error) {
	s.calls++
	s.ids, s.env, s.org = ids, env, org
	return map[string]api.PostgresPromotionCaptureHistoryItem{"newer": {
		Status: "captured",
		SavedTimeline: &api.PostgresPromotionCaptureTimeline{
			Snapshot: api.PostgresPromotionTimelineSnapshot{Status: "saved", Code: "timeline_saved"},
			FollowUp: &api.PostgresPromotionTimelineCall{
				Tool: api.PostgresPromotionTimelineTool,
				Arguments: api.PostgresPromotionTimelineArguments{
					Project: "shop", Environment: "production", PromotionID: "newer", Saved: true, ByBinding: true,
				},
			},
		},
	}}, nil
}

func TestPostgresPromotionHistoryEnrichesPageInOneRead(t *testing.T) {
	store := &postgresPromotionHistoryTestStore{}
	s := &server{store: store}
	acct := state.Account{ID: "account"}
	ctx := managedpostgres.WithOwnership(t.Context(), "org", acct.ID)
	page := []api.ProjectEnvironmentPromotionSummaryResponse{{PromotionID: "newer"}, {PromotionID: "older"}}
	if problem := s.attachPostgresPromotionHistory(ctx, acct, "production-id", page); problem != nil {
		t.Fatal(problem)
	}
	if store.calls != 1 || store.env != "production-id" || store.org != "org" ||
		!reflect.DeepEqual(store.ids, []string{"newer", "older"}) || page[0].PostgresCapture == nil ||
		page[0].PostgresCapture.SavedTimeline == nil || page[0].PostgresCapture.SavedTimeline.FollowUp == nil ||
		page[0].PostgresCapture.SavedTimeline.FollowUp.Arguments.PromotionID != "newer" ||
		page[1].PostgresCapture == nil || page[1].PostgresCapture.SavedTimeline == nil ||
		page[1].PostgresCapture.SavedTimeline.Snapshot.Status != "not_recorded" {
		t.Fatalf("unexpected page %+v, read scope %s/%s %v", page, store.org, store.env, store.ids)
	}
}
