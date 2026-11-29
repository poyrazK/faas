package gateway

import (
	"net/http"
	"strconv"

	"github.com/onebox-faas/faas/pkg/routeprobe"
)

type cacheCheck struct {
	nonce, ruleID, matchedRuleID string
}

func takeCacheCheck(r *http.Request) *cacheCheck {
	nonce, id := routeprobe.TakeCacheCheck(r.Header)
	if nonce == "" || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		return nil
	}
	return &cacheCheck{nonce: nonce, ruleID: id}
}

func (s *statusRecorder) cacheCheckProof(code int) string {
	check := s.cacheCheck
	if check == nil {
		return ""
	}
	outcome, reason, age := "unconfirmed", "no_cache_decision", "-"
	switch check.matchedRuleID {
	case check.ruleID:
		decision := trafficDecisionEvidence(s.trafficResponseContext(), code, false)
		reason = "-"
		switch decision.cache {
		case "hit":
			outcome = "hit"
		case "stale_while_revalidate_served", "stale_if_error_served", "stale_while_waking":
			outcome = "stale"
		case "miss":
			outcome = "miss"
			if !s.platformProblem && responseForbidsSharedCaching(s.Header()) {
				reason = "response_cache_control"
			}
		case "bypass_authed":
			outcome, reason = "bypassed", "credentials"
		case "bypass_uncacheable":
			outcome, reason = "bypassed", "request_ineligible"
		default:
			reason = "no_cache_decision"
		}
		if outcome == "hit" || outcome == "stale" {
			if seconds, err := strconv.ParseInt(s.Header().Get("Age"), 10, 64); err == nil && seconds >= 0 {
				age = strconv.FormatInt(seconds, 10)
			}
		}
	case "":
	default:
		reason = "different_rule"
	}
	return check.nonce + " " + outcome + " " + reason + " " + age
}
