package gateway

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 831 amendment 31 — a sample carries the app's plan for its budget, and
// a level 2 rule kept through a downgrade runs at level 1.
func TestWAFSamplePlan(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	for plan, want := range map[api.Plan]int{api.PlanFree: 1, api.PlanHobby: 1, api.PlanPro: 2, api.PlanScale: 2} {
		s := newWAFSample(r, App{ID: "app-1", Plan: plan}, &EdgeRuleWAFResolved{ID: "r1", ParanoiaLevel: 2})
		if s.Plan != plan || s.ParanoiaLevel != want {
			t.Errorf("sample on %s: plan %q, paranoia level %d, want level %d", plan, s.Plan, s.ParanoiaLevel, want)
		}
	}
}
