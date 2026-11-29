package apidserver

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type wakeRefillControlTestStore struct {
	*state.MemStore // teststorecheck:allow implements cacheDeployPlanStore, which the store wrapper would hide
	cacheDeployPlanStore
	appID string
	plan  api.CacheDeployPlan
}

const wakeRefillTestRule = "2cb07271-ee06-4d89-94f7-76aa6ce286ef"

func (s *wakeRefillControlTestStore) GetCacheDeployPlan(_ context.Context, app string) (api.CacheDeployPlan, error) {
	if app != s.appID {
		return api.CacheDeployPlan{}, state.ErrNotFound
	}
	return s.plan, nil
}

func (s *wakeRefillControlTestStore) SetCacheWakeRefillPause(_ context.Context, app, rule string, paused bool) (api.CacheDeployPlan, error) {
	if app != s.appID || rule != wakeRefillTestRule {
		return api.CacheDeployPlan{}, state.ErrNotFound
	}
	s.plan.WakeRefillControls = map[string]api.CacheWakeRefillControl{
		wakeRefillTestRule: {Paused: paused, ChangedAt: time.Now()},
	}
	return s.plan, nil
}

func (s *wakeRefillControlTestStore) ListCacheWakeRefillEvidence(context.Context, string) (map[string]api.CacheWakeRefillEvidence, error) {
	return map[string]api.CacheWakeRefillEvidence{wakeRefillTestRule: {Completed: 40, Used: 2, SuggestPause: true}}, nil
}

func TestCacheWakeRefillPauseHandlerReturnsControlWithoutChangingPlan(t *testing.T) {
	ctx := t.Context()
	memory := state.NewMemStore()
	acct, err := memory.CreateAccount(ctx, "wake-control@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := memory.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "shop", Type: state.AppTypeApp, RAMMB: 128, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	store := &wakeRefillControlTestStore{
		MemStore: memory, appID: app.ID,
		plan: api.CacheDeployPlan{Enabled: true, RefillAfterWake: true, Version: "saved-version", RuleIDs: []string{wakeRefillTestRule, "second"}},
	}
	s := newServer(store, slog.New(slog.NewTextHandler(io.Discard, nil)), "apps.example.com", nil)
	for _, tc := range []struct {
		name, body string
		status     int
		paused     bool
	}{
		{"requires explicit flag", `{"rule_id":"` + wakeRefillTestRule + `"}`, 422, false},
		{"scope checks selected plan rule", `{"rule_id":"5f95f6d414f941f9b614b68a6214abdf","paused":true}`, 404, false},
		{"pause with compact ID", `{"rule_id":"` + strings.ReplaceAll(wakeRefillTestRule, "-", "") + `","paused":true}`, 200, true},
		{"resume", `{"rule_id":"` + wakeRefillTestRule + `","paused":false}`, 200, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPatch, "/v1/apps/shop/cache-refresh-plan", strings.NewReader(tc.body))
			req.SetPathValue("slug", app.Slug)
			w := httptest.NewRecorder()
			s.setCacheWakeRefillPause(w, req, acct)
			if w.Code != tc.status {
				t.Fatalf("status = %d, body = %s", w.Code, w.Body)
			}
			if tc.status == 200 {
				var got api.CacheDeployPlan
				if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Version != "saved-version" ||
					len(got.RuleIDs) != 2 || got.WakeRefillControls[wakeRefillTestRule].Paused != tc.paused {
					t.Fatalf("response = %+v, %v", got, err)
				}
			}
		})
	}
	req := httptest.NewRequest(http.MethodGet, "/v1/apps/shop/cache-refresh-plan", nil)
	req.SetPathValue("slug", app.Slug)
	w := httptest.NewRecorder()
	s.getCacheDeployPlan(w, req, acct)
	var got api.CacheDeployPlan
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 ||
		got.WakeRefillEvidence[wakeRefillTestRule].Used != 2 {
		t.Fatalf("plan read = %d %+v, %v", w.Code, got, err)
	}
}
