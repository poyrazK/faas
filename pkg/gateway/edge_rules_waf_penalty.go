package gateway

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/platformflags"
)

// Sampled detections and the penalty box (ADR-831 amendment 24). A block
// rule refuses what its in-path check detects, and each refusal counts
// toward the rule's penalty (ADR-20261022105846). The in-path check is
// bounded: it scores the first api.EdgeWAFMaxInlineBodyFields fields of an
// uncompressed body, and under load it can be skipped. The sampled check
// scores the rule's whole inspect_body_bytes later, after the request has
// been served, so an attack it finds cannot be refused; it counts toward the
// penalty instead, and a client that keeps sending one is boxed.

// sampledWAFPenalty returns the func that counts an off-path detection of
// ruleID toward its penalty box, or nil when the detection would not count:
// the account is outside edge_waf_sampled_penalty or edge_penalty_box, or
// the rule has no enforced penalty here. Everything the count needs is taken
// from r now, because the sampled check runs after the request has finished.
func (h *Handler) sampledWAFPenalty(r *http.Request, app App, ruleID string) func(cookiesOnly, oversized bool) {
	if h.penaltyBox == nil || !h.edgeFeatureReleased(platformflags.EdgeWAFSampledPenalty, app) ||
		!h.edgeFeatureReleased(platformflags.EdgePenaltyBox, app) {
		return nil
	}
	p, ok := h.edgeRulePenalty(r, ruleID)
	if !ok {
		return nil
	}
	hit := h.penaltyBox.Hit
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		hit = h.penaltyBox.HitCrossSite
	}
	ip := challengeClientIP(r)
	if ip == nil {
		return nil
	}
	var event *EdgeRuleEvent
	if _, ok := h.edgeRuleHits.(PenaltyEventRecorder); ok {
		ev := outcomeEvent(r, ruleID, app.ID, EdgeRuleEventBoxed)
		event = &ev
	}
	return func(cookiesOnly, oversized bool) {
		// The same detections that block without boxing in-path never box
		// here: a planted cookie (amendment 18) or an oversized URI.
		if cookiesOnly || oversized || !hit(app.ID, ruleID, ip, p) {
			return
		}
		h.metrics.ObserveEdgePenalty(app.ID, "boxed")
		if event != nil {
			h.recordPenaltyBoxEventValue(ruleID, *event)
		}
	}
}

// WithPenalty returns s armed with fn as its penalty count. The gateway arms
// samples itself; this lets an inspector's tests check the call.
func (s WAFSample) WithPenalty(fn func(cookiesOnly, oversized bool)) WAFSample {
	s.penalize = fn
	return s
}

// PenalizeDetection counts the off-path check's detection of this sample
// toward its rule's penalty box when the gateway armed it (ADR-831
// amendment 24); otherwise it does nothing. cookiesOnly and oversized are
// the detection's edgewaf.Result flags: such detections never box.
func (s WAFSample) PenalizeDetection(cookiesOnly, oversized bool) {
	if s.penalize != nil {
		s.penalize(cookiesOnly, oversized)
	}
}
