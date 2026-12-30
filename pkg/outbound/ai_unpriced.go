package outbound

import "net/http"

// unpricedRejection refuses a billable call whose model has no price while a
// cost cap applies to it (ADR 20261027132936): the cap could not count it.
var unpricedRejection = &aiCallRejection{http.StatusForbidden, "outbound_ai_model_unpriced",
	"The model has no price, so the integration's cost caps cannot count it; add it to the integration's price list or allow unmetered calls"}

// unreadModelRejection refuses a call under a cost cap whose model the gateway
// did not find: the body is too large to read whole, and its start does not
// name the model.
var unreadModelRejection = &aiCallRejection{http.StatusRequestEntityTooLarge, "outbound_ai_request_too_large",
	"The AI request body is too large for the gateway to find its model, which the integration's cost caps need; put \"model\" first in the body"}

// aiCostCapApplies reports whether a cost cap counts a call: the
// integration's daily or monthly cost limit, the end-user cost limit when the
// call names an end user, a tag cost limit on one of its tags, or a trace
// cost limit when it has a trace.
func aiCostCapApplies(integration Integration, endUser string, tags []string, traceID string) bool {
	switch {
	case integration.DailyAICostLimit != nil || integration.MonthlyAICostLimit != nil:
		return true
	case endUser != "" && integration.AIUserDailyCostLimit != nil:
		return true
	case len(tagDailyCostLimits(integration, tags)) > 0:
		return true
	default:
		return traceID != "" && integration.traceLimits().cost > 0
	}
}

// aiModelPriced reports whether a call's model has a price, in the
// integration's list or the catalog.
func aiModelPriced(integration Integration, usage AIUsage) bool {
	_, ok := aiPriceFor(integration, usage.priceModel())
	return ok
}

// checkAICallPriced refuses a billable call the cost caps could not count.
// allow_unmetered lets it through outside them, as it does other calls the
// gateway cannot meter (ADR-1432).
func checkAICallPriced(integration Integration, plan *aiCallPlan, endUser string, tags []string, traceID string) *aiCallRejection {
	if plan == nil || plan.unmetered || !plan.endpoint.billable() || integration.AIAllowUnmetered ||
		!aiCostCapApplies(integration, endUser, tags, traceID) || aiModelPriced(integration, plan.reserve.estimate) {
		return nil
	}
	if plan.bodyUnread && plan.facts.model == "" {
		return unreadModelRejection
	}
	return unpricedRejection
}

// aiSettledCost prices a settled call exactly. An answer whose own model
// has no price is priced as the model the call asked for. The second result
// is false when neither has a price.
func aiSettledCost(integration Integration, usage AIUsage, requestModel string) (aiExactCost, bool) {
	if price, ok := aiPriceFor(integration, usage.priceModel()); ok {
		return priceExactCost(price, usage), true
	}
	if requestModel != "" && requestModel != usage.Model {
		asked := usage
		asked.Model = requestModel
		if price, ok := aiPriceFor(integration, asked.priceModel()); ok {
			return priceExactCost(price, usage), true
		}
	}
	return aiExactCost{}, false
}
