package api

// ADR-20261020105000 amendment 2: offer to switch a WAF rule to block once
// its false-positive review (ADR-831 amendments 13, 21 and 25) is clean.
// This is the pure part — rules and a review in, offers out.

import (
	"fmt"
	"time"
)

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

// Eligible reports whether the rule could be offered block once its review
// since that time is clean: enabled, enforced, in observe or warn mode,
// EdgeWAFPromotionMinRuleAgeDays old and unchanged since then. Its detections
// need reading only when it is.
func (r EdgeWAFPromotionRule) Eligible(since, now time.Time) bool {
	return r.Enabled && r.Action.Mode != EdgeWAFModeBlock && r.RuleMode != EdgeRuleModeLog &&
		now.Sub(r.CreatedAt) >= EdgeWAFPromotionMinRuleAgeDays*24*time.Hour && !r.UpdatedAt.After(since)
}

// SuggestEdgeWAFPromotions offers block for each enabled, enforced observe
// or warn rule that is EdgeWAFPromotionMinRuleAgeDays old, unchanged since
// the review window began, and whose detections in that window hold no
// group the review calls a likely false positive or leaves undecided
// (excluded groups do not count). review must hold every group, not the
// review endpoint's capped list; detections counts each rule's detected
// requests. A log-mode rule is never scored, so it has no evidence and is
// not offered. A truncated review left detections unread, so it offers
// nothing.
func SuggestEdgeWAFPromotions(rules []EdgeWAFPromotionRule, review EdgeWAFReviewResponse, detections map[string]int, now time.Time) []EdgeWAFPromotion {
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
		if !rule.Eligible(review.Since, now) || !wafReviewClean(review, rule.ID) {
			continue
		}
		reason := fmt.Sprintf("No detections in the last %d days.", days)
		if n := detections[rule.ID]; n > 0 {
			reason = fmt.Sprintf("%d sampled requests detected in the last %d days, none of them a likely false positive or left for review.", n, days)
		}
		reason += fmt.Sprintf(" The rule has run unchanged in %s mode for the whole window.", mode)
		if rule.Action.ParanoiaLevel > 1 {
			reason += fmt.Sprintf(" Block runs at paranoia level 1, which flags less than level %d.", rule.Action.ParanoiaLevel)
		}
		out = append(out, EdgeWAFPromotion{RuleID: rule.ID, RuleName: rule.Name, Mode: mode,
			ParanoiaLevel: max(rule.Action.ParanoiaLevel, 1), Reason: reason})
	}
	return out
}

// wafReviewClean reports whether none of the rule's groups in review is a
// likely false positive or undecided.
func wafReviewClean(review EdgeWAFReviewResponse, ruleID string) bool {
	for _, g := range review.Groups {
		if g.RuleID == ruleID && !g.Excluded && (g.Assessment == EdgeWAFReviewLikelyFalsePositive || g.Assessment == EdgeWAFReviewUndecided) {
			return false
		}
	}
	return true
}
