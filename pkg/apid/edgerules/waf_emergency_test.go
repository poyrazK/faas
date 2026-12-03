package edgerules

import (
	"context"
	"fmt"
	"strings"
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

// emergencyReviewStore serves events, the app's emergency exclusions, and
// records which rules events were read for.
type emergencyReviewStore struct {
	events   []state.EdgeRuleEvent
	excluded []string
	queried  []string
}

func (s *emergencyReviewStore) RecordEdgeRuleEvents(context.Context, []state.EdgeRuleEvent) error {
	return nil
}

func (s *emergencyReviewStore) PruneEdgeRuleEvents(context.Context, time.Time) (int64, error) {
	return 0, nil
}

func (s *emergencyReviewStore) ListEdgeRuleEvents(_ context.Context, q state.EdgeRuleEventQuery) ([]state.EdgeRuleEvent, error) {
	s.queried = append(s.queried, q.RuleID)
	var out []state.EdgeRuleEvent
	for _, e := range s.events {
		if e.Outcome == q.Outcome && (q.RuleID == "" || e.RuleID == q.RuleID) {
			out = append(out, e)
		}
	}
	return out, nil
}

func (s *emergencyReviewStore) ListAppWAFEmergencyExclusions(_ context.Context, appID string) ([]state.AppWAFEmergencyExclusion, error) {
	var out []state.AppWAFEmergencyExclusion
	for _, id := range s.excluded {
		out = append(out, state.AppWAFEmergencyExclusion{AppID: appID, RuleID: id})
	}
	return out, nil
}

func (s *emergencyReviewStore) AddAppWAFEmergencyExclusion(context.Context, string, string, string, int) (bool, error) {
	return false, nil
}

func (s *emergencyReviewStore) RemoveAppWAFEmergencyExclusion(context.Context, string, string) (bool, error) {
	return false, nil
}

// adr: 20261202210153 — the review tells a customer to turn an emergency
// rule off for the app, never to add its SecLang id as a CRS exclusion, and
// marks a rule the app excludes as excluded.
func TestWAFReviewEmergencyGroups(t *testing.T) {
	now := time.Now().UTC()
	gm := api.EdgeWAFEmergencyRuleUUID("GM-0042")
	var events []state.EdgeRuleEvent
	for i := range 6 {
		events = append(events, state.EdgeRuleEvent{ID: int64(i + 1), RuleID: gm, AppID: "a1", OccurredAt: now.Add(-time.Duration(i) * time.Hour),
			Outcome: state.EdgeRuleEventDetected, ClientIP: "203.0." + string(rune('0'+i)) + ".9", Path: "/login", WAFRuleIDs: []int{10042}})
	}
	q := state.EdgeRuleEventQuery{AppID: "a1", Since: now.Add(-48 * time.Hour), Limit: api.EdgeWAFReviewMaxEvents + 1}

	review, err := ReviewWAFDetections(context.Background(), &emergencyReviewStore{events: events}, q, nil, []string{gm})
	if err != nil || len(review.Groups) != 1 {
		t.Fatalf("review = %+v, %v", review.Groups, err)
	}
	g := review.Groups[0]
	if g.Assessment == api.EdgeWAFReviewLikelyFalsePositive || strings.Contains(g.Reason, "waf update") ||
		!strings.Contains(g.Reason, "gregale edge rule emergency disable GM-0042") {
		t.Errorf("group = %s: %s, want the emergency disable command", g.Assessment, g.Reason)
	}

	review, err = ReviewWAFDetections(context.Background(), &emergencyReviewStore{events: events, excluded: []string{"GM-0042"}}, q, nil, []string{gm})
	if err != nil || len(review.Groups) != 1 {
		t.Fatalf("review = %+v, %v", review.Groups, err)
	}
	if g := review.Groups[0]; !g.Excluded || g.Assessment != api.EdgeWAFReviewExcluded || g.RuleName != "Gregale emergency rule GM-0042" {
		t.Errorf("excluded group = %+v", g)
	}
}

// adr: 20261202210153 — the block offer reads only the candidate rules'
// detections, so emergency matches cannot fill the review bound and hold
// the offer back.
func TestWAFPromotionEventsSkipEmergencyMatches(t *testing.T) {
	now := time.Now().UTC()
	own := "11111111-1111-4111-8111-111111111111"
	gm := api.EdgeWAFEmergencyRuleUUID("GM-0001")
	store := &emergencyReviewStore{}
	for i := range api.EdgeWAFReviewMaxEvents + 10 {
		store.events = append(store.events, state.EdgeRuleEvent{ID: int64(i + 1), RuleID: gm, AppID: "a1", OccurredAt: now, Outcome: state.EdgeRuleEventBlocked})
	}
	store.events = append(store.events, state.EdgeRuleEvent{ID: 1 << 20, RuleID: own, AppID: "a1", OccurredAt: now, Outcome: state.EdgeRuleEventDetected})
	q := state.EdgeRuleEventQuery{AppID: "a1", Since: now.Add(-time.Hour), Limit: api.EdgeWAFReviewMaxEvents + 1}
	events, truncated, err := wafPromotionEvents(context.Background(), store, q, []api.EdgeWAFPromotionRule{{ID: own}})
	if err != nil || truncated || len(events) != 1 || events[0].RuleID != own {
		t.Fatalf("events = %d truncated=%v err=%v, want the rule's one detection", len(events), truncated, err)
	}
	for _, id := range store.queried {
		if id != own {
			t.Errorf("read events for rule %q, want only %q", id, own)
		}
	}
}

// The block offer's read is bounded for the app, not per candidate rule.
func TestWAFPromotionEventsBoundedForTheApp(t *testing.T) {
	now := time.Now().UTC()
	store := &emergencyReviewStore{}
	var candidates []api.EdgeWAFPromotionRule
	for r := range 4 {
		id := fmt.Sprintf("11111111-1111-4111-8111-%012d", r)
		candidates = append(candidates, api.EdgeWAFPromotionRule{ID: id})
		for range api.EdgeWAFReviewMaxEvents {
			for _, outcome := range []string{state.EdgeRuleEventDetected, state.EdgeRuleEventWarned} {
				store.events = append(store.events, state.EdgeRuleEvent{ID: int64(len(store.events) + 1), RuleID: id, AppID: "a1", OccurredAt: now, Outcome: outcome})
			}
		}
	}
	q := state.EdgeRuleEventQuery{AppID: "a1", Since: now.Add(-time.Hour), Limit: api.EdgeWAFReviewMaxEvents + 1}
	events, truncated, err := wafPromotionEvents(context.Background(), store, q, candidates)
	if err != nil || !truncated || len(events) > 4*api.EdgeWAFReviewMaxEvents {
		t.Fatalf("events = %d truncated=%v err=%v, want a truncated read near the bound", len(events), truncated, err)
	}
}

// adr: 20261202210153 — the review reads the app's own WAF rules before the
// emergency rules, under one bound, so a flood of emergency matches cannot
// push the app's own detections out.
func TestReviewWAFDetectionsKeepsOwnRulesFirst(t *testing.T) {
	now := time.Now().UTC()
	own := state.EdgeRule{ID: "11111111-1111-4111-8111-111111111111", AppID: "a1", Kind: state.EdgeRuleKindWAF,
		Action: state.EdgeRuleAction{WAF: &state.EdgeRuleWAFAction{Mode: "observe"}}}
	gm := api.EdgeWAFEmergencyRuleUUID("GM-0001")
	store := &emergencyReviewStore{}
	for i := range 3 * api.EdgeWAFReviewMaxEvents {
		store.events = append(store.events, state.EdgeRuleEvent{ID: int64(i + 1), RuleID: gm, AppID: "a1", OccurredAt: now,
			Outcome: []string{state.EdgeRuleEventDetected, state.EdgeRuleEventBlocked}[i%2], ClientIP: "203.0.113.9", Path: "/", WAFRuleIDs: []int{10001}})
	}
	store.events = append(store.events, state.EdgeRuleEvent{ID: 1 << 30, RuleID: own.ID, AppID: "a1", OccurredAt: now,
		Outcome: state.EdgeRuleEventDetected, ClientIP: "198.51.100.7", Path: "/login", WAFRuleIDs: []int{942100}})
	q := state.EdgeRuleEventQuery{AppID: "a1", Since: now.Add(-time.Hour), Limit: api.EdgeWAFReviewMaxEvents + 1}
	review, err := ReviewWAFDetections(context.Background(), store, q, []state.EdgeRule{own}, []string{gm})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, g := range review.Groups {
		found = found || g.RuleID == own.ID && g.CRSRuleID == 942100
	}
	if !found || !review.Truncated || review.Scanned > 3*api.EdgeWAFReviewMaxEvents {
		t.Fatalf("own group found=%v truncated=%v scanned=%d", found, review.Truncated, review.Scanned)
	}
	if store.queried[0] != own.ID {
		t.Errorf("read %v first, want the app's own rule", store.queried[0])
	}
}
