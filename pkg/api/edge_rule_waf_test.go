package api

import (
	"slices"
	"testing"
)

func TestEdgeRuleWAFActionValidate(t *testing.T) {
	for _, tc := range []struct {
		name    string
		in      EdgeRuleWAFAction
		wantErr bool
		want    EdgeRuleWAFAction
	}{
		{name: "defaults", in: EdgeRuleWAFAction{}, want: EdgeRuleWAFAction{Mode: "observe", ParanoiaLevel: 1, AnomalyThreshold: 5, InspectBodyBytes: EdgeWAFDefaultInspectBodyBytes}},
		{name: "explicit", in: EdgeRuleWAFAction{Mode: "observe", ParanoiaLevel: 2, AnomalyThreshold: 10, ExcludeRuleIDs: []int{942100, 920350, 942100}, InspectBodyBytes: MaxEdgeWAFInspectBodyBytes},
			want: EdgeRuleWAFAction{Mode: "observe", ParanoiaLevel: 2, AnomalyThreshold: 10, ExcludeRuleIDs: []int{920350, 942100}, InspectBodyBytes: MaxEdgeWAFInspectBodyBytes}},
		{name: "body cap too large", in: EdgeRuleWAFAction{InspectBodyBytes: MaxEdgeWAFInspectBodyBytes + 1}, wantErr: true},
		{name: "negative body cap", in: EdgeRuleWAFAction{InspectBodyBytes: -1}, wantErr: true},
		{name: "warn mode", in: EdgeRuleWAFAction{Mode: "warn"},
			want: EdgeRuleWAFAction{Mode: "warn", ParanoiaLevel: 1, AnomalyThreshold: 5, InspectBodyBytes: EdgeWAFDefaultInspectBodyBytes}},
		{name: "block mode", in: EdgeRuleWAFAction{Mode: "block", ParanoiaLevel: 1},
			want: EdgeRuleWAFAction{Mode: "block", ParanoiaLevel: 1, AnomalyThreshold: 5, InspectBodyBytes: EdgeWAFDefaultInspectBodyBytes}},
		{name: "block at paranoia level 2", in: EdgeRuleWAFAction{Mode: "block", ParanoiaLevel: 2}, wantErr: true},
		{name: "warn at paranoia level 2", in: EdgeRuleWAFAction{Mode: "warn", ParanoiaLevel: 2}, wantErr: true},
		{name: "unknown mode", in: EdgeRuleWAFAction{Mode: "deny"}, wantErr: true},
		{name: "paranoia level 3", in: EdgeRuleWAFAction{ParanoiaLevel: 3}, wantErr: true},
		{name: "negative threshold", in: EdgeRuleWAFAction{AnomalyThreshold: -1}, wantErr: true},
		{name: "threshold too high", in: EdgeRuleWAFAction{AnomalyThreshold: MaxEdgeWAFAnomalyThreshold + 1}, wantErr: true},
		{name: "non-CRS rule ID", in: EdgeRuleWAFAction{ExcludeRuleIDs: []int{12345}}, wantErr: true},
		{name: "too many exclusions", in: EdgeRuleWAFAction{ExcludeRuleIDs: make([]int, MaxEdgeWAFExcludedRules+1)}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.in
			prob := got.Validate()
			if (prob != nil) != tc.wantErr {
				t.Fatalf("Validate() problem = %v, wantErr %v", prob, tc.wantErr)
			}
			if tc.wantErr {
				return
			}
			if got.Mode != tc.want.Mode || got.ParanoiaLevel != tc.want.ParanoiaLevel ||
				got.AnomalyThreshold != tc.want.AnomalyThreshold || got.InspectBodyBytes != tc.want.InspectBodyBytes || !slices.Equal(got.ExcludeRuleIDs, tc.want.ExcludeRuleIDs) {
				t.Errorf("Validate() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestEdgeRulesWAFPerApp(t *testing.T) {
	for plan, want := range map[Plan]int{PlanFree: 1, PlanHobby: 2, PlanPro: 5, PlanScale: 20} {
		limits, ok := LimitsFor(plan)
		if !ok {
			t.Fatalf("no limits for %s", plan)
		}
		if limits.EdgeRulesWAFPerApp != want {
			t.Errorf("%s EdgeRulesWAFPerApp = %d, want %d", plan, limits.EdgeRulesWAFPerApp, want)
		}
	}
}

func TestEdgeRuleEventWAFSummary(t *testing.T) {
	if got := (EdgeRuleEventResponse{Outcome: "matched"}).WAFSummary(); got != "" {
		t.Errorf("plain event summary = %q, want empty", got)
	}
	e := EdgeRuleEventResponse{Outcome: "blocked", WAFRuleIDs: []int{942100, 941100}, WAFCategories: []string{"sqli", "xss"}, WAFScore: 10}
	if got, want := e.WAFSummary(), "sqli, xss · CRS 942100, 941100 · score 10"; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
	gm := EdgeRuleEventResponse{RuleID: EdgeWAFEmergencyRuleUUID("GM-0001"), Outcome: "detected", WAFRuleIDs: []int{10001}}
	if got, want := gm.WAFSummary(), "Gregale emergency rule GM-0001"; got != want {
		t.Errorf("emergency summary = %q, want %q", got, want)
	}
	// ADR-831 amendment 27: where it matched follows the summary.
	e.WAFLocations = []string{"ARGS:q", "REQUEST_HEADERS:referer"}
	if got, want := e.WAFSummary(), "sqli, xss · CRS 942100, 941100 · score 10 · in ARGS:q, REQUEST_HEADERS:referer"; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
	gm.WAFLocations = []string{"REQUEST_BODY"}
	if got, want := gm.WAFSummary(), "Gregale emergency rule GM-0001 · in REQUEST_BODY"; got != want {
		t.Errorf("emergency summary = %q, want %q", got, want)
	}
}

// adr: 831 amendment 12 — one in-path check slot per processor but one,
// never fewer than two or more than sixteen.
func TestEdgeWAFInlineSlots(t *testing.T) {
	for procs, want := range map[int]int{0: 2, 1: 2, 2: 2, 3: 2, 4: 3, 8: 7, 17: 16, 64: 16} {
		if got := EdgeWAFInlineSlots(procs); got != want {
			t.Errorf("EdgeWAFInlineSlots(%d) = %d, want %d", procs, got, want)
		}
	}
}

// adr: 20261202210153 decision 5, amendment 1 — a pool of their own, half
// the kind=waf in-path slots rounded up, at least two.
func TestEdgeWAFEmergencySlots(t *testing.T) {
	for procs, want := range map[int]int{1: 2, 4: 2, 8: 4, 16: 8, 64: 8} {
		if got := EdgeWAFEmergencySlots(procs); got != want {
			t.Errorf("EdgeWAFEmergencySlots(%d) = %d, want %d", procs, got, want)
		}
	}
}

// adr: 831 amendment 31 — lower plans spend less of a gateway, and only Pro
// and above reach paranoia level 2.
func TestEdgeWAFPlanLimits(t *testing.T) {
	plans := []Plan{PlanFree, PlanHobby, PlanPro, PlanScale}
	for i, plan := range plans[1:] {
		lo, hi := EdgeWAFLimitsFor(plans[i]), EdgeWAFLimitsFor(plan)
		if lo.InlineMsPerSecond > hi.InlineMsPerSecond || lo.SampledMsPerSecond > hi.SampledMsPerSecond || lo.InlineMsBurst > hi.InlineMsBurst || lo.SampledMsBurst > hi.SampledMsBurst {
			t.Errorf("%s budget %+v exceeds %s budget %+v", plans[i], lo, plan, hi)
		}
	}
	if free := EdgeWAFLimitsFor(PlanFree); free.InlineMsPerSecond != 25 || free.SampledMsPerSecond != 20 {
		t.Errorf("Free budget = %+v, want 25 in-path and 20 sampled ms/s", free)
	}
	if hobby := EdgeWAFLimitsFor(PlanHobby); hobby.InlineMsPerSecond != 50 || hobby.SampledMsPerSecond != 40 {
		t.Errorf("Hobby budget = %+v, want 50 in-path and 40 sampled ms/s", hobby)
	}
	if got := EdgeWAFLimitsFor("unknown"); got != EdgeWAFLimitsFor(PlanPro) {
		t.Errorf("unknown plan budget = %+v, want Pro's", got)
	}
	for plan, allowed := range map[Plan]bool{PlanFree: false, PlanHobby: false, PlanPro: true, PlanScale: true} {
		a := EdgeRuleWAFAction{ParanoiaLevel: 2}
		if prob := a.Validate(); prob != nil {
			t.Fatal(prob)
		}
		if got := a.ValidateForPlan(plan, 0) == nil; got != allowed {
			t.Errorf("paranoia level 2 on %s allowed = %v, want %v", plan, got, allowed)
		}
		if prob := a.ValidateForPlan(plan, 2); prob != nil {
			t.Errorf("a stored paranoia level 2 on %s refused: %v", plan, prob)
		}
		a.ParanoiaLevel = 1
		if prob := a.ValidateForPlan(plan, 0); prob != nil {
			t.Errorf("paranoia level 1 on %s refused: %v", plan, prob)
		}
	}
}
