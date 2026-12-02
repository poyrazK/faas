package api

import (
	"strings"
	"testing"
	"time"
)

// ADR-20261020105000 amendment 2: the WAF is suggested from the attack
// surface an app's own traffic shows, only on plans with WAF rules and only
// when no enabled WAF rule exists.
func TestSuggestEdgeRuleRecipesWAF(t *testing.T) {
	writes := []EdgeRuleRecipeSuggestionRoute{{Method: "POST", Path: "/api/orders", Requests: 150}, {Method: "PATCH", Path: "/api/orders/{id}", Requests: 60}}
	probes := []EdgeRuleRecipeSuggestionRoute{{Method: "GET", Path: "/.env", Requests: 25}}
	quiet := []EdgeRuleRecipeSuggestionRoute{{Method: "POST", Path: "/api/orders", Requests: 199}, {Method: "GET", Path: "/", Requests: 50000}}
	wafRule := EdgeRuleRecipeSuggestionRule{Kind: "waf", MatchPath: "/api/**", Enabled: true}
	cases := []struct {
		name    string
		signals EdgeRuleRecipeSuggestionSignals
		want    string // substring of the reason, or "" for no WAF suggestion
	}{
		{"writes", EdgeRuleRecipeSuggestionSignals{Days: 7, WAFAllowed: true, Routes: writes}, "210 POST, PUT, PATCH or DELETE requests"},
		{"probes", EdgeRuleRecipeSuggestionSignals{Days: 7, WAFAllowed: true, Routes: probes}, "25 requests probing scanner paths"},
		{"both", EdgeRuleRecipeSuggestionSignals{Days: 1, WAFAllowed: true, Routes: append(append([]EdgeRuleRecipeSuggestionRoute{}, writes...), probes...)}, "requests and 25 requests probing scanner paths in the last day"},
		{"below floors", EdgeRuleRecipeSuggestionSignals{Days: 7, WAFAllowed: true, Routes: quiet}, ""},
		{"plan without WAF", EdgeRuleRecipeSuggestionSignals{Days: 7, Routes: writes}, ""},
		{"any enabled WAF rule", EdgeRuleRecipeSuggestionSignals{Days: 7, WAFAllowed: true, Routes: writes, Rules: []EdgeRuleRecipeSuggestionRule{wafRule}}, ""},
		{"disabled WAF rule", EdgeRuleRecipeSuggestionSignals{Days: 7, WAFAllowed: true, Routes: writes, Rules: []EdgeRuleRecipeSuggestionRule{{Kind: "waf", MatchPath: "/**"}}}, "210 POST"},
		{"recipe added", EdgeRuleRecipeSuggestionSignals{Days: 7, WAFAllowed: true, Routes: writes, Rules: []EdgeRuleRecipeSuggestionRule{{Kind: "waf", MatchPath: "/**", Description: EdgeRuleRecipeDescription(EdgeRuleRecipeInspectAttacks)}}}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got *EdgeRuleRecipeSuggestion
			for _, sg := range SuggestEdgeRuleRecipes(tc.signals) {
				if sg.Recipe == EdgeRuleRecipeInspectAttacks {
					got = &sg
				}
			}
			switch {
			case tc.want == "" && got != nil:
				t.Fatalf("unexpected WAF suggestion: %+v", got)
			case tc.want != "" && got == nil:
				t.Fatalf("no WAF suggestion, want one with %q", tc.want)
			case got != nil && !strings.Contains(got.Reason, tc.want):
				t.Fatalf("reason = %q, want it to contain %q", got.Reason, tc.want)
			}
		})
	}
}

// The WAF suggestion ranks right after the bot one, so the cap of five
// does not drop it behind path suggestions.
func TestSuggestEdgeRuleRecipesWAFSurvivesCap(t *testing.T) {
	routes := []EdgeRuleRecipeSuggestionRoute{
		{Method: "POST", Path: "/login", Requests: 400}, {Method: "POST", Path: "/signup", Requests: 350},
		{Method: "GET", Path: "/admin", Requests: 30}, {Method: "GET", Path: "/.env", Requests: 30},
	}
	got := SuggestEdgeRuleRecipes(EdgeRuleRecipeSuggestionSignals{Days: 7, WAFAllowed: true, TotalRequests: 1000, BotRequests: 600, Routes: routes})
	if len(got) != edgeRuleSuggestMax || got[1].Recipe != EdgeRuleRecipeInspectAttacks {
		ids := make([]string, len(got))
		for i, sg := range got {
			ids[i] = sg.Recipe
		}
		t.Fatalf("suggestions = %v, want %d with %s second", ids, edgeRuleSuggestMax, EdgeRuleRecipeInspectAttacks)
	}
}

func TestSuggestEdgeWAFPromotions(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	since := now.Add(-7 * 24 * time.Hour)
	old, settled := now.Add(-30*24*time.Hour), since.Add(-time.Hour)
	rule := func(id, mode string) EdgeWAFPromotionRule {
		return EdgeWAFPromotionRule{ID: id, Name: id, Enabled: true, RuleMode: EdgeRuleModeEnforce,
			Action: EdgeRuleWAFAction{Mode: mode}, CreatedAt: old, UpdatedAt: settled}
	}
	group := func(ruleID, assessment string, excluded bool) EdgeWAFReviewGroup {
		return EdgeWAFReviewGroup{RuleID: ruleID, Events: 4, Assessment: assessment, Excluded: excluded}
	}
	young := rule("young", EdgeWAFModeObserve)
	young.CreatedAt = now.Add(-10 * 24 * time.Hour)
	changed := rule("changed", EdgeWAFModeObserve)
	changed.UpdatedAt = now.Add(-2 * 24 * time.Hour)
	disabled := rule("disabled", EdgeWAFModeObserve)
	disabled.Enabled = false
	// A log-mode rule is never scored: no review can vouch for it.
	logObserve := rule("log-observe", EdgeWAFModeObserve)
	logObserve.RuleMode = EdgeRuleModeLog
	logBlock := rule("log-block", EdgeWAFModeBlock)
	logBlock.RuleMode = EdgeRuleModeLog
	pl2 := rule("pl2", EdgeWAFModeObserve)
	pl2.Action.ParanoiaLevel = 2
	rules := []EdgeWAFPromotionRule{
		rule("quiet", ""), rule("attacks", EdgeWAFModeWarn), rule("fp", EdgeWAFModeObserve), rule("undecided", EdgeWAFModeObserve),
		rule("excluded-fp", EdgeWAFModeObserve), rule("blocking", EdgeWAFModeBlock), young, changed, disabled, logObserve, logBlock, pl2,
	}
	review := EdgeWAFReviewResponse{Since: since, Groups: []EdgeWAFReviewGroup{
		group("attacks", EdgeWAFReviewLikelyAttack, false), group("attacks", EdgeWAFReviewLikelyAttack, false),
		group("fp", EdgeWAFReviewLikelyFalsePositive, false), group("undecided", EdgeWAFReviewUndecided, false),
		group("excluded-fp", EdgeWAFReviewLikelyFalsePositive, true),
	}}
	// One request that trips two CRS rules is in two groups but one event.
	detections := map[string]int{"attacks": 4}
	got := map[string]EdgeWAFPromotion{}
	for _, p := range SuggestEdgeWAFPromotions(rules, review, detections, now) {
		got[p.RuleID] = p
	}
	want := []string{"quiet", "attacks", "excluded-fp", "pl2"}
	if len(got) != len(want) {
		t.Fatalf("promotions = %+v, want %v", got, want)
	}
	for _, id := range want {
		if _, ok := got[id]; !ok {
			t.Fatalf("no promotion for %s; got %+v", id, got)
		}
	}
	if p := got["quiet"]; p.Mode != EdgeWAFModeObserve || !strings.Contains(p.Reason, "No detections in the last 7 days") {
		t.Errorf("quiet = %+v", p)
	}
	if p := got["attacks"]; p.Mode != EdgeWAFModeWarn || !strings.Contains(p.Reason, "4 sampled requests detected") {
		t.Errorf("attacks = %+v", p)
	}
	if p := got["pl2"]; p.ParanoiaLevel != 2 || !strings.Contains(p.Reason, "paranoia level 1") {
		t.Errorf("pl2 = %+v", p)
	}
	review.Truncated = true
	if p := SuggestEdgeWAFPromotions(rules, review, detections, now); p != nil {
		t.Fatalf("truncated review promoted %+v", p)
	}
}
