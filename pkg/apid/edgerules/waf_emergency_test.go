package edgerules

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261202210153 — an emergency rule's events and review groups are
// labelled "Gregale emergency rule GM-NNNN", retired rules included; an
// unknown rule id stays unnamed.
func TestWAFEmergencyEventLabels(t *testing.T) {
	now := time.Now().UTC()
	gm := api.EdgeWAFEmergencyRuleUUID("GM-0042")
	events := []state.EdgeRuleEvent{
		{ID: 2, RuleID: gm, AppID: "a1", OccurredAt: now, Outcome: state.EdgeRuleEventBlocked, ClientIP: "203.0.113.9", Path: "/", WAFRuleIDs: []int{10042}},
		{ID: 1, RuleID: "11111111-1111-4111-8111-111111111111", AppID: "a1", OccurredAt: now.Add(-time.Second), Outcome: state.EdgeRuleEventDetected},
	}
	out := EdgeRuleEventsResponse(now.Add(-time.Hour), events, nil, 10)
	if len(out.Events) != 2 {
		t.Fatalf("events = %+v", out.Events)
	}
	if e := out.Events[0]; e.RuleName != "Gregale emergency rule GM-0042" || e.RuleKind != string(state.EdgeRuleKindWAF) || e.RuleID != gm {
		t.Errorf("emergency event = %+v", e)
	}
	if e := out.Events[1]; e.RuleName != "" || e.RuleKind != "" {
		t.Errorf("unknown rule event = %+v, want no name", e)
	}

	review := WAFReview(now.Add(-time.Hour), events[:1], nil, false)
	if len(review.Groups) != 1 || review.Groups[0].RuleName != "Gregale emergency rule GM-0042" {
		t.Fatalf("review = %+v", review.Groups)
	}
}
