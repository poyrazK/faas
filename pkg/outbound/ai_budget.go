package outbound

import (
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

// validateAIAdmissionSpec bounds the ADR-991 admission inputs shared by
// every backend.
func validateAIAdmissionSpec(spec AdmissionSpec) error {
	if spec.AIReservedTokens < 0 || spec.AIReservedTokens > 3*api.OutboundAIMaxTokensPerResponse ||
		spec.AIReservedCostMillicents < 0 || spec.AIReservedCostMillicents > api.MaxOutboundAICostMillicents {
		return fmt.Errorf("%w: AI reservation is outside the supported range", ErrInvalidIntegration)
	}
	if spec.BindingRequestsPerMinute != nil && (spec.BindingAppID == "" || *spec.BindingRequestsPerMinute < 1 ||
		*spec.BindingRequestsPerMinute > api.MaxOutboundAIRequestsPerMinute) {
		return fmt.Errorf("%w: binding requests-per-minute limit is invalid", ErrInvalidIntegration)
	}
	if spec.BindingTokensPerMinute != nil && (spec.BindingAppID == "" || *spec.BindingTokensPerMinute < 1 ||
		*spec.BindingTokensPerMinute > api.MaxOutboundAITokensPerMinute) {
		return fmt.Errorf("%w: binding tokens-per-minute limit is invalid", ErrInvalidIntegration)
	}
	if spec.AIEndUser != "" && !api.ValidOutboundAIUserID(spec.AIEndUser) {
		return fmt.Errorf("%w: AI end user is invalid", ErrInvalidIntegration)
	}
	if !validAITags(spec.AITags) {
		return fmt.Errorf("%w: AI usage tags are invalid", ErrInvalidIntegration)
	}
	for _, limit := range spec.AITagDailyCostLimits {
		if limit < 1 || limit > api.MaxOutboundAICostMillicents {
			return fmt.Errorf("%w: AI tag limit is invalid", ErrInvalidIntegration)
		}
	}
	if (spec.UserDailyAITokenLimit != nil && (*spec.UserDailyAITokenLimit < 1 || *spec.UserDailyAITokenLimit > api.MaxOutboundAITokensPerDay)) ||
		(spec.UserDailyAICostLimit != nil && (*spec.UserDailyAICostLimit < 1 || *spec.UserDailyAICostLimit > api.MaxOutboundAICostMillicents)) {
		return fmt.Errorf("%w: per-end-user AI limit is invalid", ErrInvalidIntegration)
	}
	if spec.AICustomer != "" && uuid.Validate(spec.AICustomer) != nil {
		return fmt.Errorf("%w: AI customer is invalid", ErrInvalidIntegration)
	}
	if (spec.CustomerDailyAITokenLimit != nil && (*spec.CustomerDailyAITokenLimit < 1 || *spec.CustomerDailyAITokenLimit > api.MaxOutboundAITokensPerDay)) ||
		(spec.CustomerDailyAICostLimit != nil && (*spec.CustomerDailyAICostLimit < 1 || *spec.CustomerDailyAICostLimit > api.MaxOutboundAICostMillicents)) {
		return fmt.Errorf("%w: per-customer AI limit is invalid", ErrInvalidIntegration)
	}
	if spec.AITraceID != "" && !api.ValidOutboundAITraceID(spec.AITraceID) {
		return fmt.Errorf("%w: AI trace is invalid", ErrInvalidIntegration)
	}
	if limits := spec.AITraceLimits; limits.calls < 0 || limits.calls > api.MaxOutboundAITraceCalls || limits.cost < 0 ||
		limits.cost > api.MaxOutboundAICostMillicents || limits.repeats < 0 || limits.repeats > api.MaxOutboundAITraceRepeatedToolCalls {
		return fmt.Errorf("%w: AI trace limit is invalid", ErrInvalidIntegration)
	}
	return nil
}

// aiBudgetState is the settled AI usage the admission row holds for today
// and this calendar month (ADR-988, ADR-990), plus the reservations of live
// leases (ADR-991).
type aiBudgetState struct {
	dailyTokens, bindingTokens, dailyCost, monthlyCost  int64
	inflightTokens, inflightBindingTokens, inflightCost int64
	// The call's end user today and its live reservations (ADR-994).
	userTokens, userCost, inflightUserTokens, inflightUserCost int64
	// userUntracked marks a new end user the day's tracking cap leaves no
	// row for; with per-user limits set it is refused (ADR-996).
	userUntracked bool
	// The call's customer today and its live reservations
	// (ADR-20261212122309).
	customerTokens, customerCost, inflightCustomerTokens, inflightCustomerCost int64
	// tags are the call's limited tags, cost budgets checked with the rest.
	tags []aiTagState
}

// aiBudgetLimits are the effective AI limits; nil means unlimited. The
// user limits apply only to a call that names an end user.
type aiBudgetLimits struct {
	dailyTokens, bindingTokens, dailyCost, monthlyCost *int64
	userTokens, userCost                               *int64
	// customerTokens and customerCost apply only to a call that names a
	// customer (ADR-20261212122309).
	customerTokens, customerCost *int64
	// suppliedCredit is what the account's allowance and credit leave for
	// Gregale-supplied models; settled use is already taken off it.
	suppliedCredit *int64
	// customerTokensFromPlan and customerCostFromPlan report that the
	// customer's tenant plan set that limit (ADR-20261219084814 §5): a
	// bigger plan would lift it, so its refusal carries an upgrade link.
	customerTokensFromPlan, customerCostFromPlan bool
}

// aiReservation is one call's admission-time estimate (ADR-991).
type aiReservation struct {
	tokens, cost int64
	// estimate is the usage the reservation priced; a billable call whose
	// usage cannot be read settles at it (ADR-996, ADR-997).
	estimate AIUsage
}

// positiveLimit maps a stored COALESCE(limit, 0) value to an optional limit.
func positiveLimit(value int64) *int64 {
	if value <= 0 {
		return nil
	}
	return &value
}

func aiBudgetLimitsFromSpec(spec AdmissionSpec) aiBudgetLimits {
	limits := aiBudgetLimits{
		dailyTokens: spec.DailyAITokenLimit, bindingTokens: spec.BindingDailyAITokenLimit,
		dailyCost: spec.DailyAICostLimit, monthlyCost: spec.MonthlyAICostLimit,
	}
	if spec.AIEndUser != "" {
		limits.userTokens, limits.userCost = spec.UserDailyAITokenLimit, spec.UserDailyAICostLimit
	}
	return limits
}

func aiReservationFromSpec(spec AdmissionSpec) aiReservation {
	if spec.CustomerKey {
		return aiReservation{tokens: max(spec.AIReservedTokens, 0)}
	}
	return aiReservation{tokens: max(spec.AIReservedTokens, 0), cost: max(spec.AIReservedCostMillicents, 0)}
}

// aiBudgetExhausted reports the first AI budget the call cannot fit and how
// long until it resets. A budget rejects once settled usage reaches it, and
// also when settled usage plus live reservations plus this call's
// reservation would pass it (ADR-991), so a limit is a hard cap for the
// gateway's estimate.
func aiBudgetExhausted(utcNow time.Time, state aiBudgetState, limits aiBudgetLimits, reserve aiReservation) (string, time.Duration, bool) {
	reason, retry, _, limited := aiBudgetFit(utcNow, state, limits, reserve)
	return reason, retry, limited
}

// aiBudgetFit is aiBudgetExhausted that also reports, for a refusal caused
// by the call's own reservation, the room every AI budget leaves.
//
// A spent budget is reported first, whichever check finds it: a call whose
// reservation does not fit one budget while another is spent waits for the
// spent one's reset (review of #8235). The call's tags are cost budgets too.
func aiBudgetFit(utcNow time.Time, state aiBudgetState, limits aiBudgetLimits, reserve aiReservation) (string, time.Duration, *AIBudgetLeft, bool) {
	nextDay := time.Date(utcNow.Year(), utcNow.Month(), utcNow.Day()+1, 0, 0, 0, 0, time.UTC)
	nextMonth := time.Date(utcNow.Year(), utcNow.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	if state.userUntracked && (limits.userTokens != nil || limits.userCost != nil) {
		// ADR-996: an end user the cap cannot track cannot be limited, so
		// with per-user limits set it is refused rather than let through.
		return ReasonUserTrackingFull, retryUntil(utcNow, nextDay), nil, true
	}
	type budgetCheck struct {
		limit            *int64
		used, held, call int64
		reason           string
		resets           time.Time
	}
	checks := []budgetCheck{
		{limits.dailyTokens, state.dailyTokens, state.inflightTokens, reserve.tokens, ReasonDailyTokenLimit, nextDay},
		{limits.bindingTokens, state.bindingTokens, state.inflightBindingTokens, reserve.tokens, ReasonDailyTokenLimit, nextDay},
		{limits.dailyCost, state.dailyCost, state.inflightCost, reserve.cost, ReasonDailyCostLimit, nextDay},
		{limits.monthlyCost, state.monthlyCost, state.inflightCost, reserve.cost, ReasonMonthlyCostLimit, nextMonth},
		{limits.userTokens, state.userTokens, state.inflightUserTokens, reserve.tokens, ReasonUserDailyTokenLimit, nextDay},
		{limits.userCost, state.userCost, state.inflightUserCost, reserve.cost, ReasonUserDailyCostLimit, nextDay},
		{limits.customerTokens, state.customerTokens, state.inflightCustomerTokens, reserve.tokens, ReasonCustomerDailyTokenLimit, nextDay},
		{limits.customerCost, state.customerCost, state.inflightCustomerCost, reserve.cost, ReasonCustomerDailyCostLimit, nextDay},
	}
	checks = append(checks, budgetCheck{limits.suppliedCredit, 0, state.inflightCost, reserve.cost, ReasonSuppliedCredit, nextMonth})
	for _, tag := range state.tags {
		checks = append(checks, budgetCheck{&tag.limit, tag.used, tag.held, reserve.cost, ReasonTagDailyCostLimit, nextDay})
	}
	for _, check := range checks {
		if check.limit != nil && check.used >= *check.limit {
			return check.reason, retryUntil(utcNow, check.resets), nil, true
		}
	}
	for _, check := range checks {
		if check.limit == nil {
			continue
		}
		switch {
		case check.used+check.call > *check.limit:
			// The budget is not spent, but this call's own reservation does
			// not fit what is left: a smaller output ceiling would (prod
			// hunt 2026-11-28: a call naming no max_tokens was told the
			// budget was exhausted, retry in 15 h, at 9% used).
			left := aiBudgetRoom(state, limits)
			return check.reason + ReasonReservationSuffix, retryUntil(utcNow, check.resets), &left, true
		case check.used+check.held+check.call > *check.limit:
			// Calls in flight hold the rest; it frees as they settle. A
			// customer's limit is not reached by held calls, so its refusal
			// names them (code review of #8792) and publishes no event. Held
			// credit is not used up, which would answer 402 without a retry.
			if check.reason == ReasonSuppliedCredit || check.reason == ReasonCustomerDailyTokenLimit || check.reason == ReasonCustomerDailyCostLimit {
				return check.reason + ReasonHeldSuffix, aiBudgetHeldRetry, nil, true
			}
			return check.reason, aiBudgetHeldRetry, nil, true
		}
	}
	return "", 0, nil, false
}

// aiBudgetRoom is what every AI budget, tags included, leaves after settled
// usage, the smallest of each kind; -1 when none of a kind applies. Calls in
// flight are not subtracted: a call sized to the room they leave would take
// it all, and every concurrent call would then be refused as if it could
// never fit, though it fits once they settle (review of #8235). A capped
// call sized to the settled room waits for them like any held call.
func aiBudgetRoom(state aiBudgetState, limits aiBudgetLimits) AIBudgetLeft {
	left := AIBudgetLeft{Tokens: -1, CostMillicents: -1}
	room := func(current *int64, limit *int64, used int64) {
		if limit == nil {
			return
		}
		r := max(*limit-used, 0)
		if *current < 0 || r < *current {
			*current = r
		}
	}
	room(&left.Tokens, limits.dailyTokens, state.dailyTokens)
	room(&left.Tokens, limits.bindingTokens, state.bindingTokens)
	room(&left.Tokens, limits.userTokens, state.userTokens)
	room(&left.Tokens, limits.customerTokens, state.customerTokens)
	room(&left.CostMillicents, limits.dailyCost, state.dailyCost)
	room(&left.CostMillicents, limits.monthlyCost, state.monthlyCost)
	room(&left.CostMillicents, limits.userCost, state.userCost)
	room(&left.CostMillicents, limits.customerCost, state.customerCost)
	room(&left.CostMillicents, limits.suppliedCredit, 0)
	for _, tag := range state.tags {
		room(&left.CostMillicents, &tag.limit, tag.used)
	}
	return left
}

// ReasonReservationSuffix marks a budget refusal caused by the call's own
// reservation rather than spent budget: daily_cost_limit_reservation.
const ReasonReservationSuffix = "_reservation"

// aiBudgetHeldRetry is the Retry-After of a call refused because calls in
// flight hold the budget it needs: most settle within seconds, not at the
// budget's reset; a few stream for minutes, so clients back off rather than
// retry each second.
const aiBudgetHeldRetry = 5 * time.Second

// aiMinuteState is an app's usage in the current UTC minute.
type aiMinuteState struct {
	requests, tokens, inflightTokens int64
}

// aiMinuteExhausted applies an app's per-minute limits (ADR-991). Requests
// count admitted calls; tokens count settled tokens in the window, live
// reservations and this call's reservation.
func aiMinuteExhausted(utcNow time.Time, state aiMinuteState, requestsPerMinute, tokensPerMinute *int64, reserve aiReservation) (string, time.Duration, bool) {
	nextMinute := utcNow.Truncate(time.Minute).Add(time.Minute)
	if requestsPerMinute != nil && state.requests >= *requestsPerMinute {
		return ReasonRequestsPerMinute, retryUntil(utcNow, nextMinute), true
	}
	if tokensPerMinute != nil && (state.tokens >= *tokensPerMinute || state.tokens+state.inflightTokens+reserve.tokens > *tokensPerMinute) {
		return ReasonTokensPerMinute, retryUntil(utcNow, nextMinute), true
	}
	return "", 0, false
}

func retryUntil(now, resets time.Time) time.Duration {
	retry := resets.Sub(now)
	if retry < time.Millisecond {
		retry = time.Millisecond
	}
	return retry
}
