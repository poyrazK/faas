package outboundai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/aitasks"
	"github.com/onebox-faas/faas/pkg/state"
)

type fallbackRepo struct {
	checkedRepo
	scope aitasks.Scope
}

func (s *fallbackRepo) Review(_ context.Context, k aitasks.Scope) (aitasks.Review, error) {
	s.scope = k
	// The API must omit the extension even when a store returns it while dark.
	return aitasks.Review{FallbackAnalysis: &aitasks.FallbackReview{}}, nil
}

func (s *fallbackRepo) Decide(_ context.Context, k aitasks.Scope, d aitasks.Decision) (aitasks.Rollout, error) {
	s.scope = k
	return aitasks.Rollout{}, nil
}

func TestRolloutFallbackVisibility(t *testing.T) {
	s, mem, acct, _ := newTestService(t)
	app := state.App{ID: uuid.NewString()}
	s.Host = developmentHost{testHost{mem}, app}
	repo := &fallbackRepo{}
	s.Rollouts = repo
	id := uuid.NewString()
	s.RolloutsEnabled = func(state.Account) bool { return true }
	get := func(method, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/", strings.NewReader(body))
		r.SetPathValue("rollout", id)
		w := httptest.NewRecorder()
		s.TaskRollout(w, r, acct)
		return w
	}
	for _, on := range []bool{false, true, false} {
		s.FallbackAnalysisEnabled = func(a state.Account) bool { return a.ID == acct.ID && on }
		s.QualityCostEnabled = func(state.Account) bool { return !on }
		list := serve(s.TaskRollout, acct, http.MethodGet, "/", "", "")
		if list.Code != 200 || strings.Contains(list.Body.String(), "fallback_analysis_enabled") != on {
			t.Fatal(list.Body)
		}
		result := get("GET", "")
		if result.Code != 200 || result.Header().Get("Cache-Control") != "no-store" || strings.Contains(result.Body.String(), `"fallback_analysis"`) != on ||
			repo.scope.FallbackAnalysis != on || repo.scope.QualityCost == on || repo.scope.App != app.ID || repo.scope.Account != acct.ID || repo.scope.ID != id {
			t.Fatal(repo.scope, result.Body)
		}
		if w := get("POST", `{"action":"promote","revision":12}`); w.Code != 200 || repo.scope.FallbackAnalysis {
			t.Fatal(repo.scope, w.Body)
		}
	}
	s.FallbackAnalysisEnabled = func(state.Account) bool { return true }
	s.RolloutsEnabled = func(state.Account) bool { return false }
	if get("GET", "").Code != 404 {
		t.Fatal("must require task canaries")
	}
}
