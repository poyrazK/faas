package outbound

// adr: 20261212122309 — slice 4: a customer's daily AI limits (the
// integration's, or the customer's own) refuse its calls before the
// provider with 429 outbound_ai_customer_limit, naming the limit and the
// observed use; other customers and unattributed calls are not limited.

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestAICustomerDailyTokenLimit(t *testing.T) {
	limit := int64(100)
	f := newAICustomerFixture(t, func(i *Integration) { i.AICustomerDailyTokenLimit = &limit })
	other := uuid.NewString()
	f.backend.SetAICustomer(f.integration.AccountID, "ref:other", other)
	// Each call settles 50 tokens: two fit the customer's 100.
	for range 2 {
		if got := f.call("ref:acme"); got.Code != http.StatusOK {
			t.Fatalf("call under the limit = %d %s", got.Code, got.Body.String())
		}
	}
	got := f.call("ref:acme")
	if got.Code != http.StatusTooManyRequests || got.Header().Get("X-Gregale-Outbound-Rejection") != ReasonCustomerDailyTokenLimit ||
		got.Header().Get("Retry-After") == "" {
		t.Fatalf("call over the limit = %d %v %s", got.Code, got.Header(), got.Body.String())
	}
	// The day's limit resets at midnight UTC, too far off for an SDK to wait
	// for, except in its last minute.
	if wait, err := strconv.Atoi(got.Header().Get("Retry-After")); err != nil || (wait > sdkRetryWaitLimit) != (got.Header().Get(ShouldRetryHeader) == "false") {
		t.Fatalf("Retry-After %q with %s %q", got.Header().Get("Retry-After"), ShouldRetryHeader, got.Header().Get(ShouldRetryHeader))
	}
	var problem api.Problem
	if err := json.Unmarshal(got.Body.Bytes(), &problem); err != nil {
		t.Fatal(err)
	}
	if problem.Code != CodeAICustomerLimit || problem.Limit == nil || *problem.Limit != 100 || problem.Observed == nil ||
		*problem.Observed != 100 || problem.LimitKind != "ai_customer_daily_tokens" || problem.DocsURL == "" {
		t.Fatalf("problem = %+v", problem)
	}
	if len(*f.forwarded) != 2 {
		t.Fatalf("the refused call reached the provider: %d calls", len(*f.forwarded))
	}
	// 50 of 100 tokens crossed nothing; 100 crossed 80% once; the refusal
	// published reached once, however often the customer retries.
	_ = f.call("ref:acme")
	events := f.backend.AICustomerLimitEvents()
	today := time.Now().UTC().Format("2006-01-02")
	want := []AICustomerLimitEvent{
		{IntegrationID: f.integration.ID, TenantID: f.tenant, UsageDate: today, Type: api.AIEventCustomerLimitThreshold, Limit: "tokens", Percent: 100},
		{IntegrationID: f.integration.ID, TenantID: f.tenant, UsageDate: today, Type: api.AIEventCustomerLimitReached, Limit: "tokens"},
	}
	if len(events) != 2 || events[0] != want[0] || events[1] != want[1] {
		t.Fatalf("events = %+v", events)
	}
	// Another customer and an unattributed call have their own room.
	if got := f.call("ref:other"); got.Code != http.StatusOK {
		t.Fatalf("other customer = %d", got.Code)
	}
	if got := f.call(); got.Code != http.StatusOK {
		t.Fatalf("unattributed call = %d", got.Code)
	}
	// The customer's own limit replaces the integration's.
	own := int64(1_000)
	f.backend.SetAICustomerLimit(f.integration.ID, f.tenant, &own, nil)
	if got := f.call("ref:acme"); got.Code != http.StatusOK {
		t.Fatalf("call under the customer's own limit = %d %s", got.Code, got.Body.String())
	}
	f.backend.SetAICustomerLimit(f.integration.ID, f.tenant, nil, nil)
	if got := f.call("ref:acme"); got.Code != http.StatusTooManyRequests {
		t.Fatalf("call after removing the customer's own limit = %d", got.Code)
	}
}

func TestAICustomerOwnCostLimitWithoutDefaults(t *testing.T) {
	f := newAICustomerFixture(t, nil)
	if got := f.call("ref:acme"); got.Code != http.StatusOK {
		t.Fatalf("first call = %d %s", got.Code, got.Body.String())
	}
	day, _ := f.backend.AICustomerUsage(f.integration.ID, f.tenant)
	// The customer's own cost limit is what it has spent: the next call
	// is refused although the integration sets no per-customer limit.
	spent := day.CostMillicents
	f.backend.SetAICustomerLimit(f.integration.ID, f.tenant, nil, &spent)
	got := f.call("ref:acme")
	var problem api.Problem
	_ = json.Unmarshal(got.Body.Bytes(), &problem)
	if got.Code != http.StatusTooManyRequests || problem.Code != CodeAICustomerLimit || problem.LimitKind != "ai_customer_daily_cost" ||
		problem.Observed == nil || *problem.Observed != spent {
		t.Fatalf("over the customer's cost limit = %d %+v", got.Code, problem)
	}
}

func TestAICustomerBudgetFit(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	tokens := int64(100)
	limits := aiBudgetLimits{customerTokens: &tokens}
	// Live reservations hold the rest: retry soon, not at the reset.
	state := aiBudgetState{customerTokens: 60, inflightCustomerTokens: 30}
	reason, retry, _, limited := aiBudgetFit(now, state, limits, aiReservation{tokens: 20})
	// The held refusal is not the limit reached: its own reason and code,
	// and no refusal (so no event) naming the settled use.
	if !limited || reason != ReasonCustomerDailyTokenLimit+ReasonHeldSuffix || retry != aiBudgetHeldRetry ||
		aiCustomerRefusal(reason, state, limits) != nil || aiCustomerRefusal(ReasonCustomerDailyTokenLimit, state, limits) != nil {
		t.Fatalf("held = %q %v %v", reason, retry, limited)
	}
	if code, _ := admissionRefusalProblem(reason); code != CodeAICustomerLimitHeld {
		t.Fatalf("held code = %q", code)
	}
	// A reservation larger than the room is a reservation refusal, not
	// the customer's use.
	reason, _, left, _ := aiBudgetFit(now, state, limits, aiReservation{tokens: 50})
	if reason != ReasonCustomerDailyTokenLimit+ReasonReservationSuffix || left == nil || left.Tokens != 40 ||
		aiCustomerRefusal(reason, state, limits) != nil {
		t.Fatalf("reservation = %q %+v", reason, left)
	}
	reached := aiBudgetState{customerTokens: 100}
	if refusal := aiCustomerRefusal(ReasonCustomerDailyTokenLimit, reached, limits); refusal == nil ||
		*refusal != (AICustomerLimitRefusal{Kind: "tokens", Limit: 100, Observed: 100}) {
		t.Fatalf("refusal = %+v", refusal)
	}
	if err := validateAIAdmissionSpec(AdmissionSpec{AICustomer: "ref:acme"}); err == nil {
		t.Fatal("a non-UUID customer passed validation")
	}
}

// A batch the customer's call created holds the customer's limit until it
// settles (code review of #8792: batches bypassed per-customer limits).
func TestAICustomerBatchHoldsLimit(t *testing.T) {
	customer := uuid.NewString()
	state := &memoryState{}
	state.batches = map[string]*memoryBatch{
		"b1": {batch: AIBatch{ID: "b1", ReservedTokens: 70, ReservedCostMillicents: 9, PlatformTenantID: customer}},
		"b2": {batch: AIBatch{ID: "b2", ReservedTokens: 5, PlatformTenantID: uuid.NewString()}},
		"b3": {batch: AIBatch{ID: "b3", ReservedTokens: 500, PlatformTenantID: customer}, settled: true},
	}
	got := state.inflightReservations("", "", customer)
	if got.customerTokens != 70 || got.customerCost != 9 || got.tokens != 75 {
		t.Fatalf("inflight = %+v", got)
	}
}
