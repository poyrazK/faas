package gateway

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/routeprobe"
)

type cacheCheck struct {
	nonce, ruleID, matchedRuleID string
	decision                     *trafficDecision
}

type cacheCheckVerifier struct {
	consume func(context.Context, string, string, string, string, string) (bool, error)
	slots   chan struct{}
}

func (h *Handler) WithCacheCheckVerifier(consume func(context.Context, string, string, string, string, string) (bool, error)) {
	h.cacheCheckVerifier = &cacheCheckVerifier{consume: consume, slots: make(chan struct{}, 8)}
}

func (h *Handler) takeCacheCheck(r *http.Request) *cacheCheck {
	nonce, id := routeprobe.TakeCacheCheck(r.Header)
	verifier := h.cacheCheckVerifier
	if nonce == "" || verifier == nil || verifier.consume == nil || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		return nil
	}
	// Refuse diagnostic treatment when the verifier is busy or unavailable.
	// Unverified requests continue through normal routing and accounting.
	select {
	case verifier.slots <- struct{}{}:
		defer func() { <-verifier.slots }()
	default:
		return nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), 250*time.Millisecond)
	defer cancel()
	if authorized, err := verifier.consume(ctx, nonce, id, r.Host, r.Method, r.URL.RequestURI()); err != nil || !authorized {
		return nil
	}
	return &cacheCheck{nonce: nonce, ruleID: id}
}

func (s *statusRecorder) cacheCheckProof() string {
	check := s.cacheCheck
	if check == nil {
		return ""
	}
	outcome, reason, age := "unconfirmed", "no_cache_decision", "-"
	switch check.matchedRuleID {
	case check.ruleID:
		var cacheOutcome string
		if decision := check.decision; decision != nil {
			decision.Lock()
			cacheOutcome = decision.cache
			decision.Unlock()
		}
		reason = "-"
		switch cacheOutcome {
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
