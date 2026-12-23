package gateway

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeConsumerPlanStore struct {
	policy      ConsumerPlanPolicy
	policyErr   error
	decision    ConsumerPlanDecision
	policyCalls int
	admitUnits  []int64
	admitRoutes []string
	admitted    []ConsumerPlanPolicy
}

func (f *fakeConsumerPlanStore) ConsumerPlanPolicy(context.Context, string, string, string) (ConsumerPlanPolicy, error) {
	f.policyCalls++
	return f.policy, f.policyErr
}

func (f *fakeConsumerPlanStore) AdmitConsumerPlanRequest(_ context.Context, _, _ string, policy ConsumerPlanPolicy, route string, units int64) (ConsumerPlanDecision, error) {
	f.admitUnits = append(f.admitUnits, units)
	f.admitRoutes = append(f.admitRoutes, route)
	f.admitted = append(f.admitted, policy)
	return f.decision, nil
}

func planRequest(route string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/generate", nil)
	r = r.WithContext(withAuthenticated(r.Context(), Authenticated{ConsumerID: "consumer-1"}))
	return withBillingRoute(r, route)
}

// adr: 953
func TestEnforceConsumerPlan(t *testing.T) {
	app := App{ID: "app-1", AccountID: "acct-1"}
	t.Run("unlimited plans skip admission and cache the policy", func(t *testing.T) {
		store := &fakeConsumerPlanStore{}
		h := (&Handler{apiMonetization: monetizationOn}).WithConsumerPlanStore(store)
		for range 3 {
			if !h.enforceConsumerPlan(httptest.NewRecorder(), planRequest("GET /items"), &statusRecorder{}, app, false) {
				t.Fatal("unlimited plan denied")
			}
		}
		if store.policyCalls != 1 || len(store.admitUnits) != 0 {
			t.Fatalf("policy calls = %d, admissions = %d; want 1 cached lookup and no admission", store.policyCalls, len(store.admitUnits))
		}
	})
	t.Run("monthly caps count weighted units", func(t *testing.T) {
		store := &fakeConsumerPlanStore{policy: ConsumerPlanPolicy{MaxUnitsPerMonth: 100, RouteWeights: map[string]int64{"POST /generate": 20}},
			decision: ConsumerPlanDecision{Allowed: true}}
		h := (&Handler{apiMonetization: monetizationOn}).WithConsumerPlanStore(store)
		h.enforceConsumerPlan(httptest.NewRecorder(), planRequest("POST /generate"), &statusRecorder{}, app, false)
		h.enforceConsumerPlan(httptest.NewRecorder(), planRequest("GET /items"), &statusRecorder{}, app, false)
		if len(store.admitUnits) != 2 || store.admitUnits[0] != 20 || store.admitUnits[1] != 1 {
			t.Fatalf("admitted units = %v, want [20 1]", store.admitUnits)
		}
	})
	t.Run("denials return 429 and are not billed", func(t *testing.T) {
		store := &fakeConsumerPlanStore{policy: ConsumerPlanPolicy{MaxRequestsPerMinute: 1},
			decision: ConsumerPlanDecision{Scope: "minute", Limit: 1, Observed: 1, RetryAfterSeconds: 30}}
		h := (&Handler{apiMonetization: monetizationOn}).WithConsumerPlanStore(store)
		w, r := httptest.NewRecorder(), planRequest("GET /items")
		if h.enforceConsumerPlan(w, r, &statusRecorder{}, app, false) {
			t.Fatal("over-limit request admitted")
		}
		if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "30" ||
			w.Header().Get("x-faas-rate-limit-scope") != "consumer-plan-minute" || r.Context().Value(suppressFinancialUsageKey{}) != true {
			t.Fatalf("code=%d headers=%v suppressed=%v", w.Code, w.Header(), r.Context().Value(suppressFinancialUsageKey{}))
		}
	})
	t.Run("unverifiable admission fails closed", func(t *testing.T) {
		store := &fakeConsumerPlanStore{policyErr: errors.New("db down")}
		h := (&Handler{apiMonetization: monetizationOn}).WithConsumerPlanStore(store)
		w := httptest.NewRecorder()
		if h.enforceConsumerPlan(w, planRequest("GET /items"), &statusRecorder{}, app, false) || w.Code != http.StatusServiceUnavailable {
			t.Fatalf("code=%d, want 503", w.Code)
		}
	})
	t.Run("anonymous traffic and smoke probes are not plan-limited", func(t *testing.T) {
		store := &fakeConsumerPlanStore{policyErr: errors.New("must not be called")}
		h := (&Handler{apiMonetization: monetizationOn}).WithConsumerPlanStore(store)
		anonymous := httptest.NewRequest(http.MethodGet, "/", nil)
		if !h.enforceConsumerPlan(httptest.NewRecorder(), anonymous, &statusRecorder{}, app, false) ||
			!h.enforceConsumerPlan(httptest.NewRecorder(), planRequest("GET /items"), &statusRecorder{}, app, true) {
			t.Fatal("anonymous or smoke traffic was plan-limited")
		}
	})
}

// adr: 20261209184216 — a member with their own cap is admitted against it
// on an otherwise unlimited plan; past it they get 429
// consumer_member_limit_exceeded without the team's upgrade link, which
// only owners and admins are shown.
func TestEnforceConsumerMemberCap(t *testing.T) {
	app := App{ID: "app-1", AccountID: "acct-1"}
	members := map[string]ConsumerPlanMember{"owner": {Manager: true}, "capped": {MonthlyUnitCap: 5}, "free": {}}
	memberRequest := func(memberID string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/generate", nil)
		r = r.WithContext(withAuthenticated(r.Context(), Authenticated{ConsumerID: "consumer-1", ConsumerMemberID: memberID}))
		return withBillingRoute(r, "GET /items")
	}
	t.Run("only a capped member is admitted against a counter", func(t *testing.T) {
		store := &fakeConsumerPlanStore{policy: ConsumerPlanPolicy{Members: members}, decision: ConsumerPlanDecision{Allowed: true}}
		h := (&Handler{apiMonetization: monetizationOn}).WithConsumerPlanStore(store)
		for _, id := range []string{"owner", "free", "capped"} {
			if !h.enforceConsumerPlan(httptest.NewRecorder(), memberRequest(id), &statusRecorder{}, app, false) {
				t.Fatalf("%s denied", id)
			}
		}
		if len(store.admitted) != 1 || store.admitted[0].MemberID != "capped" || store.admitted[0].MemberMonthlyUnitCap != 5 {
			t.Fatalf("admitted policies = %+v", store.admitted)
		}
	})
	t.Run("past the member cap", func(t *testing.T) {
		store := &fakeConsumerPlanStore{policy: ConsumerPlanPolicy{Members: members},
			decision: ConsumerPlanDecision{Scope: "member_month", Limit: 5, Observed: 5, RetryAfterSeconds: 3600}}
		h := (&Handler{apiMonetization: monetizationOn}).WithConsumerPlanStore(store)
		w := httptest.NewRecorder()
		if h.enforceConsumerPlan(w, memberRequest("capped"), &statusRecorder{}, app, false) {
			t.Fatal("capped member admitted")
		}
		body := w.Body.String()
		if w.Code != http.StatusTooManyRequests || !strings.Contains(body, "consumer_member_limit_exceeded") || strings.Contains(body, "upgrade_url") {
			t.Fatalf("code=%d body=%s", w.Code, body)
		}
	})
	for _, tc := range []struct {
		member string
		offers bool
	}{{"owner", true}, {"free", false}, {"", true}} {
		if got := (ConsumerPlanPolicy{Members: members}).offersUpgrade(tc.member); got != tc.offers {
			t.Errorf("offersUpgrade(%q) = %v, want %v", tc.member, got, tc.offers)
		}
	}
	if !(ConsumerPlanPolicy{}).offersUpgrade("anyone") {
		t.Error("a consumer without a team hides its upgrade link")
	}
}

// adr: 1306 — a spend-capped consumer gets a 402 on any plan, before any
// counter is written, and the request is not billed.
func TestEnforceConsumerSpendCap(t *testing.T) {
	store := &fakeConsumerPlanStore{policy: ConsumerPlanPolicy{SpendCapped: true, SpendCapMillicents: 0, SpendDueMillicents: 125000, SpendCurrency: "EUR"}}
	h := (&Handler{apiMonetization: monetizationOn}).WithConsumerPlanStore(store)
	w, r := httptest.NewRecorder(), planRequest("GET /items")
	if h.enforceConsumerPlan(w, r, &statusRecorder{}, App{ID: "app-1", AccountID: "acct-1"}, false) {
		t.Fatal("spend-capped consumer admitted")
	}
	if w.Code != http.StatusPaymentRequired || !strings.Contains(w.Body.String(), "consumer_spend_cap_reached") ||
		!strings.Contains(w.Body.String(), `"observed":125000`) || len(store.admitUnits) != 0 ||
		w.Header().Get("x-faas-rate-limit-scope") != "consumer-spend-cap" || r.Context().Value(suppressFinancialUsageKey{}) != true {
		t.Fatalf("code=%d body=%s admissions=%d", w.Code, w.Body, len(store.admitUnits))
	}
}
