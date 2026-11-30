package apidserver

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type canaryImpactTestStore struct {
	*state.MemStore               // teststorecheck:allow implements the optional canary impact reader the handler type-asserts
	accountID, appID, candidateID uuid.UUID
	budget, calls                 int
}

func (s *canaryImpactTestStore) ReadCanaryImpact(_ context.Context, accountID, appID, candidateID uuid.UUID, budget int) (api.CanaryImpactResponse, error) {
	s.accountID, s.appID, s.candidateID, s.budget = accountID, appID, candidateID, budget
	s.calls++
	return api.CanaryImpactResponse{Status: "settling", CanaryDeploymentID: candidateID.String(), BudgetMS: budget, Routes: []api.CanaryImpactRoute{}}, nil
}

func TestCanaryImpactScopeAndBudget(t *testing.T) {
	e := setup(t, api.PlanPro)
	app := seedApp(t, e, "canary-impact")
	store := &canaryImpactTestStore{MemStore: e.store}
	e.s.store = store
	e.h = e.s.handler()
	id := uuid.New()
	path := "/v1/apps/canary-impact/route-health/deployments/" + id.String() + "/impact"
	resp := e.do(t, http.MethodGet, path+"?budget_ms=555", nil, nil)
	var out api.CanaryImpactResponse
	if err := json.Unmarshal(resp.Body.Bytes(), &out); err != nil || resp.Code != http.StatusOK || out.Status != "settling" {
		t.Fatalf("canary impact returned %d %s (decode %v)", resp.Code, resp.Body, err)
	}
	if store.calls != 1 || store.appID != uuid.MustParse(app.ID) || store.accountID != uuid.MustParse(e.acct.ID) ||
		store.candidateID != id || store.budget != 555 {
		t.Fatalf("incorrect canary scope: %+v", store)
	}

	resp = e.do(t, http.MethodGet, path+"?budget_ms=0", nil, nil)
	if resp.Code != http.StatusBadRequest || store.calls != 1 {
		t.Fatalf("invalid budget reached canary reader: %d %s", resp.Code, resp.Body)
	}
}

func TestExecutionPathMatchedMinutesRequireExactWindow(t *testing.T) {
	from := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	window := requestAnalyticsWindow{From: from, Until: from.Add(3 * time.Minute)}
	minutes := []string{from.Format(time.RFC3339), from.Add(2 * time.Minute).Format(time.RFC3339)}
	actual, err := requestExecutionMinutes(minutes, true, window)
	if err != nil || len(actual) != 2 || !actual[1].Time.Equal(from.Add(2*time.Minute)) {
		t.Fatalf("an exact matched-minute request should preserve both minutes: %+v %v", actual, err)
	}
	_, err = requestExecutionMinutes(minutes, false, window)
	if err == nil {
		t.Fatal("matched minutes need an exact route and deployment")
	}
	for _, value := range []time.Time{from.Add(time.Second), window.Until, from.Add(-time.Minute)} {
		if _, err := requestExecutionMinutes([]string{value.Format(time.RFC3339)}, true, window); err == nil {
			t.Fatalf("accepted invalid matched minute %s", value)
		}
	}
}
