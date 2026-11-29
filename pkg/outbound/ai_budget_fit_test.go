package outbound

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Review of #8235: the room ignores calls in flight, so a capped call does
// not leave concurrent calls refused as never fitting; a spent budget is
// named before a reservation refusal; tags are budgets like the rest.
func TestBudgetFitRoomAndOrder(t *testing.T) {
	now := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	limit := int64Ref(1000)
	// Nothing settled, a capped call of 1000 in flight: the room is still
	// 1000, and that call's twin, capped to it, waits as held.
	reason, _, left, limited := aiBudgetFit(now, aiBudgetState{inflightCost: 1000}, aiBudgetLimits{dailyCost: limit}, aiReservation{cost: 2560})
	if !limited || reason != ReasonDailyCostLimit+ReasonReservationSuffix || left == nil || left.CostMillicents != 1000 {
		t.Fatalf("oversized call beside one in flight = %q, %+v", reason, left)
	}
	if reason, retry, _, _ := aiBudgetFit(now, aiBudgetState{inflightCost: 1000}, aiBudgetLimits{dailyCost: limit}, aiReservation{cost: 1000}); reason != ReasonDailyCostLimit || retry != aiBudgetHeldRetry {
		t.Fatalf("capped twin = %q retry %s, want held", reason, retry)
	}
	// Daily unspent but too small for the call, monthly spent: the monthly
	// cap and its reset, not a reservation refusal.
	reason, retry, left, _ := aiBudgetFit(now, aiBudgetState{monthlyCost: 1000}, aiBudgetLimits{dailyCost: int64Ref(500), monthlyCost: limit}, aiReservation{cost: 2560})
	if reason != ReasonMonthlyCostLimit || left != nil || retry < 24*time.Hour {
		t.Fatalf("monthly spent = %q, retry %s, left %+v", reason, retry, left)
	}
	// A tag budget refuses an oversized call as a reservation refusal and
	// bounds the room.
	tags := []aiTagState{{tag: "team=a", limit: 300, used: 100}}
	reason, _, left, _ = aiBudgetFit(now, aiBudgetState{tags: tags}, aiBudgetLimits{dailyCost: limit}, aiReservation{cost: 2560})
	if reason != ReasonDailyCostLimit+ReasonReservationSuffix || left == nil || left.CostMillicents != 200 {
		t.Fatalf("tagged oversized call = %q, %+v; want the tag's 200 left", reason, left)
	}
	reason, _, left, _ = aiBudgetFit(now, aiBudgetState{tags: tags}, aiBudgetLimits{}, aiReservation{cost: 2560})
	if reason != ReasonTagDailyCostLimit+ReasonReservationSuffix || left == nil || left.CostMillicents != 200 {
		t.Fatalf("tag-only oversized call = %q, %+v", reason, left)
	}
	if reason, _, _, _ := aiBudgetFit(now, aiBudgetState{tags: []aiTagState{{tag: "team=a", limit: 300, used: 300}}}, aiBudgetLimits{}, aiReservation{cost: 1}); reason != ReasonTagDailyCostLimit {
		t.Fatalf("spent tag = %q", reason)
	}
}

// A capped call's reservation also fits the app's tokens-per-minute guard,
// which counts its ceiling (review of #8235).
func TestOutputCapFitsTheTokensPerMinuteGuard(t *testing.T) {
	perMinute := int64(2000)
	integration := Integration{AIProvider: api.OutboundAIProviderOpenAI, AIPrices: ResolveAIPrices([]api.OutboundAIPriceEntry{
		{ModelPrefix: "m-test", InputMillicentsPerMTok: 10_000, OutputMillicentsPerMTok: 20_000},
	}), BindingAIGuardrails: map[string]AIGuardrails{"app-1": {TokensPerMinute: &perMinute}}}
	body := `{"model":"m-test","messages":[]}`
	ai := &aiRequest{body: []byte(body)}
	request := httptest.NewRequest(http.MethodPost, "http://gateway.test/", strings.NewReader(body))
	plan, rejection := planAICall(request, integration, "app-1", "/v1/chat/completions", ai, nil)
	if rejection != nil {
		t.Fatal(rejection)
	}
	if _, ok := capOutputToBudget(request, integration, plan, ai, AIBudgetLeft{Tokens: -1, CostMillicents: 300}); !ok || plan.reserve.tokens > perMinute {
		t.Fatalf("capped = %t, reserved tokens %d over the %d per-minute guard", ok, plan.reserve.tokens, perMinute)
	}
}

func TestGatewayRefusalDropsTheOutputCapHeader(t *testing.T) {
	recorder := httptest.NewRecorder()
	recorder.Header().Set(AIOutputCappedHeader, "1000")
	writeProblem(recorder, http.StatusServiceUnavailable, "outbound_credential_unavailable", "x", "")
	if recorder.Header().Get(AIOutputCappedHeader) != "" {
		t.Fatal("a refusal before the provider answered kept the output-cap header")
	}
}
