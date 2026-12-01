package api

// ADR-20261020105000 amendment 2: offer to switch a WAF rule to block once
// its false-positive review (ADR-831 amendments 13, 21 and 25) is clean.
// This is the pure part — rules and a review in, offers out.

import (
	"fmt"
	"time"
)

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

// EdgeWAFPromotionRule is the part of a kind=waf rule the offer reads.
type EdgeWAFPromotionRule struct {
	ID        string
	Name      string
	Enabled   bool
	RuleMode  string
	Action    EdgeRuleWAFAction
	CreatedAt time.Time
	UpdatedAt time.Time
}

// SuggestEdgeWAFPromotions offers block for each enabled observe or warn
// rule that is EdgeWAFPromotionMinRuleAgeDays old, unchanged since the
// review window began, and whose detections in that window hold no group
// the review calls a likely false positive or leaves undecided (excluded
// groups do not count). A truncated review left detections unread, so it
// offers nothing.
func SuggestEdgeWAFPromotions(rules []EdgeWAFPromotionRule, review EdgeWAFReviewResponse, now time.Time) []EdgeWAFPromotion {
	if review.Truncated {
		return nil
	}
	days := max(int(now.Sub(review.Since).Hours()/24), 1)
	var out []EdgeWAFPromotion
	for _, rule := range rules {
		mode := rule.Action.Mode
		if mode == "" {
			mode = EdgeWAFModeObserve
		}
		if !rule.Enabled || (mode == EdgeWAFModeBlock && rule.RuleMode != EdgeRuleModeLog) ||
			now.Sub(rule.CreatedAt) < EdgeWAFPromotionMinRuleAgeDays*24*time.Hour || rule.UpdatedAt.After(review.Since) {
			continue
		}
		detections, clean := wafReviewOfRule(review, rule.ID)
		if !clean {
			continue
		}
		reason := fmt.Sprintf("No detections in the last %d days.", days)
		if detections > 0 {
			reason = fmt.Sprintf("%d sampled detections in the last %d days, none of them a likely false positive or left for review.", detections, days)
		}
		reason += fmt.Sprintf(" The rule has run unchanged in %s mode for the whole window.", mode)
		if rule.Action.ParanoiaLevel > 1 {
			reason += fmt.Sprintf(" Block runs at paranoia level 1, which flags less than level %d.", rule.Action.ParanoiaLevel)
		}
		ruleMode := rule.RuleMode
		if ruleMode == "" {
			ruleMode = EdgeRuleModeEnforce
		}
		out = append(out, EdgeWAFPromotion{RuleID: rule.ID, RuleName: rule.Name, Mode: mode, RuleMode: ruleMode,
			ParanoiaLevel: max(rule.Action.ParanoiaLevel, 1), Reason: reason})
	}
	return out
}

// wafReviewOfRule sums the rule's detections in review and reports whether
// none of its groups is a likely false positive or undecided.
func wafReviewOfRule(review EdgeWAFReviewResponse, ruleID string) (int, bool) {
	detections := 0
	for _, g := range review.Groups {
		if g.RuleID != ruleID {
			continue
		}
		detections += g.Events
		if !g.Excluded && (g.Assessment == EdgeWAFReviewLikelyFalsePositive || g.Assessment == EdgeWAFReviewUndecided) {
			return detections, false
		}
	}
	return detections, true
}
