package api

// ADR-20261020105000 wire types for GET /v1/apps/{slug}/edge-rules/suggestions. Kept
// apart from the suggestion logic so the spec-compliance scan sees only the
// response DTOs.

import "time"

// EdgeRuleRecipeSuggestion recommends one recipe with the parameters it should be
// added with and the observation behind it.
type EdgeRuleRecipeSuggestion struct {
	Recipe string            `json:"recipe"`
	Title  string            `json:"title"`
	Reason string            `json:"reason"`
	Params map[string]string `json:"params,omitempty"`
	// Alternative is a softer recipe for the same observation: challenge
	// browsers instead of rate-limiting or restricting by IP (ADR-831
	// amendment 7). Absent when there is none.
	Alternative *EdgeRuleRecipeSuggestionAlternative `json:"alternative,omitempty"`
}

// EdgeRuleRecipeSuggestionAlternative is the other recipe a suggestion can
// be applied with, and its parameters.
type EdgeRuleRecipeSuggestionAlternative struct {
	Recipe string            `json:"recipe"`
	Title  string            `json:"title"`
	Params map[string]string `json:"params,omitempty"`
}

// EdgeRuleRecipeSuggestionsResponse is GET /v1/apps/{slug}/edge-rules/suggestions.
type EdgeRuleRecipeSuggestionsResponse struct {
	Window      string                     `json:"window"`
	Since       time.Time                  `json:"since"`
	Suggestions []EdgeRuleRecipeSuggestion `json:"suggestions"`
	// WAFPromotions offers to switch WAF rules whose review is clean to
	// block (ADR-20261020105000 amendment 2). Absent when there is none or
	// WAF blocking is not released to the account.
	WAFPromotions []EdgeWAFPromotion `json:"waf_promotions,omitempty"`
}

// EdgeWAFPromotion offers to switch one WAF rule to block. Mode is the
// rule's WAF mode now; RuleMode its edge-rule mode (a log-mode rule is
// never scored and must also be enforced). ParanoiaLevel is the rule's
// level now: block runs at level 1.
type EdgeWAFPromotion struct {
	RuleID        string `json:"rule_id"`
	RuleName      string `json:"rule_name,omitempty"`
	Mode          string `json:"mode"`
	RuleMode      string `json:"rule_mode"`
	ParanoiaLevel int    `json:"paranoia_level"`
	Reason        string `json:"reason"`
}
