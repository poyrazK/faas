package gateway

import (
	"net/http"
	"time"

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
// no inspector will see the sample; the account is outside
// edge_waf_sampled_penalty or edge_penalty_box, or outside
// edge_waf_strict_inspection and edge_waf_inline_body, without which the
// in-path check reads no body and leaves out rule families the sampled check
// runs, so the sample would box what this rule never refuses; or the rule
// has no enforced penalty here. The penalty, client and cross-site flag are
// taken from r now; the boxed event is built only if a box is made, because
// the sampled check runs after the request has finished.
func (h *Handler) sampledWAFPenalty(r *http.Request, app App, ruleID string) func(cookiesOnly, oversized bool) {
	if h.penaltyBox == nil || h.wafInspector == nil || !h.sampledWAFPenaltyReleased(app) {
		return nil
	}
	p, ok := h.edgeRulePenalty(r, ruleID)
	if !ok {
		return nil
	}
	ip := challengeClientIP(r)
	if ip == nil {
		return nil
	}
	hit := h.penaltyBox.Hit
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		hit = h.penaltyBox.HitCrossSite
	}
	event := boxedEventLater(r, ruleID, app.ID)
	return func(cookiesOnly, oversized bool) {
		// The same detections that block without boxing in-path never box
		// here: a planted cookie (amendment 18) or an oversized URI.
		if cookiesOnly || oversized || !hit(app.ID, ruleID, ip, p) {
			return
		}
		h.metrics.ObserveEdgePenalty(app.ID, "boxed")
		if rec, ok := h.edgeRuleHits.(PenaltyEventRecorder); ok && rec.SampleEdgePenaltyBox(ruleID) {
			rec.RecordEdgeRuleEvent(event())
		}
	}
}

func (h *Handler) sampledWAFPenaltyReleased(app App) bool {
	for _, flag := range []string{platformflags.EdgeWAFSampledPenalty, platformflags.EdgePenaltyBox,
		platformflags.EdgeWAFStrictInspection, platformflags.EdgeWAFInlineBody} {
		if !h.edgeFeatureReleased(flag, app) {
			return false
		}
	}
	return true
}

// boxedEventLater returns a func that builds r's boxed event when a box is
// made, after r has finished. With a match context it reads only what the
// context fixed at match time and resolves the country then, so a request
// that never boxes costs no GeoIP lookup; without one the event is the
// request's few header fields, copied now. Either way it is stamped with
// the time of the box.
func boxedEventLater(r *http.Request, ruleID, appID string) func() EdgeRuleEvent {
	if m := edgeRuleMatchContextFrom(r.Context()); m != nil {
		return func() EdgeRuleEvent {
			ev := m.event(ruleID, appID, false)
			ev.Outcome = EdgeRuleEventBoxed
			return ev
		}
	}
	ev := outcomeEvent(r, ruleID, appID, EdgeRuleEventBoxed)
	return func() EdgeRuleEvent {
		ev.At = time.Now().UTC()
		return ev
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
