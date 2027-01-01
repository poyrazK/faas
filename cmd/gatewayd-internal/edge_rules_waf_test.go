package main

import (
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func wafStateRule(id string, priority int, path string, action *state.EdgeRuleWAFAction) state.EdgeRule {
	return state.EdgeRule{
		ID: id, AccountID: "acct_1", AppID: "app_1",
		MatchPath: path, Priority: priority, Enabled: true,
		Kind:   state.EdgeRuleKindWAF,
		Action: state.EdgeRuleAction{Kind: state.EdgeRuleKindWAF, WAF: action},
	}
}

func TestCompileWAFRules(t *testing.T) {
	valid := &state.EdgeRuleWAFAction{Mode: "observe", ParanoiaLevel: 2, AnomalyThreshold: 8, ExcludeRuleIDs: []int{942100}, InspectBodyBytes: 32768,
		ExcludeFields: []api.EdgeWAFFieldExclusion{{RuleID: 932230, Field: "ARGS:json.body", Path: "/api/posts"}}}
	disabled := wafStateRule("disabled", 0, "/*", valid)
	disabled.Enabled = false
	otherKind := wafStateRule("other", 1, "/*", valid)
	otherKind.Kind = state.EdgeRuleKindRoute
	rules, parseErrs := compileWAFRules([]state.EdgeRule{
		disabled,
		otherKind,
		wafStateRule("missing-action", 2, "/*", nil),
		wafStateRule("unknown-mode", 3, "/*", &state.EdgeRuleWAFAction{Mode: "deny"}),
		wafStateRule("bad-glob", 4, "[unclosed", valid),
		wafStateRule("second", 20, "/*", &state.EdgeRuleWAFAction{Mode: "block"}),
		wafStateRule("first", 10, "/api/*", valid),
	})
	// A value apid would refuse fails the host closed like a bad glob
	// (ADR-091 amendment 2026-11-02); a missing action is edgeRuleShapeError's.
	if len(parseErrs) != 2 || parseErrs[0].RuleID != "unknown-mode" || parseErrs[1].RuleID != "bad-glob" {
		t.Errorf("parse errors = %v, want unknown-mode and bad-glob", parseErrs)
	}
	if len(rules) != 2 || rules[0].ID != "first" || rules[1].ID != "second" {
		t.Fatalf("compiled = %+v, want [first second]", rules)
	}
	first := rules[0]
	if first.Mode != "observe" || first.ParanoiaLevel != 2 || first.AnomalyThreshold != 8 || first.InspectBodyBytes != 32768 || !slices.Equal(first.ExcludeRuleIDs, []int{942100}) {
		t.Errorf("first = %+v, want stored scoring values", first)
	}
	if !slices.Equal(first.ExcludeFields, valid.ExcludeFields) {
		t.Errorf("exclude_fields = %+v, want %+v", first.ExcludeFields, valid.ExcludeFields)
	}
	// A row written without effective values compiles with the defaults
	// apid would have stored.
	if rules[1].Mode != "block" || rules[1].ParanoiaLevel != 1 || rules[1].AnomalyThreshold != 5 || rules[1].InspectBodyBytes != 8192 {
		t.Errorf("second = %+v, want block with defaults PL1 / threshold 5 / 8 KiB body", rules[1])
	}
}
