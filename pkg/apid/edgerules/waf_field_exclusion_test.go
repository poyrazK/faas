package edgerules

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 831 — amendment 30: detections group by field too, and the review
// suggests an exclusion for that field and path. Shell commands are likely
// only in one body or query field; without a known field, or in a header,
// they stay for review.
func TestWAFReviewFieldSuggestions(t *testing.T) {
	t0 := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	ips := []string{"198.51.100.1", "203.0.113.2", "192.0.2.3"}
	events := func(path string, crs int, locations ...[]string) []state.EdgeRuleEvent {
		var out []state.EdgeRuleEvent
		for i, ip := range ips {
			e := wafEvent(int64(i+1), t0.Add(time.Duration(i)*90*time.Minute), state.EdgeRuleEventDetected, path, ip, crs)
			e.WAFLocations = locations[i%len(locations)]
			out = append(out, e)
		}
		return out
	}
	for name, tc := range map[string]struct {
		events     []state.EdgeRuleEvent
		want       string
		wantField  string
		wantPath   string
		wantReason string
	}{
		"shell text in one body field": {events: events("/api/posts", 932230, []string{"ARGS:json.body"}),
			want: api.EdgeWAFReviewLikelyFalsePositive, wantField: "ARGS:json.body", wantPath: "/api/posts"},
		"array indexes are one field": {events: events("/orders/17", 942100, []string{"ARGS:json.items.0.q"}, []string{"ARGS:json.items.4.q"}),
			want: api.EdgeWAFReviewLikelyFalsePositive, wantField: "ARGS:json.items.*.q", wantPath: "/orders/{id}"},
		"shell in a header is a probe": {events: events("/", 932230, []string{"REQUEST_HEADERS:user-agent"}),
			want: api.EdgeWAFReviewUndecided, wantField: "REQUEST_HEADERS:user-agent", wantPath: "/", wantReason: "not in one known body or query field"},
		"shell in several fields": {events: events("/api/posts", 932230, []string{"ARGS:json.body", "ARGS:json.title"}),
			want: api.EdgeWAFReviewUndecided, wantReason: "sent shell commands"},
		"shell on a path that cannot be limited": {events: events("/api%2fposts", 932230, []string{"ARGS:json.body"}),
			want: api.EdgeWAFReviewUndecided, wantField: "ARGS:json.body", wantReason: "sent shell commands"},
		"SQL text without a known field keeps the whole-rule exclusion": {events: events("/search", 942100, nil),
			want: api.EdgeWAFReviewLikelyFalsePositive},
	} {
		t.Run(name, func(t *testing.T) {
			resp := WAFReview(t0.Add(-time.Hour), tc.events, nil, false)
			if len(resp.Groups) != 1 {
				t.Fatalf("groups = %+v", resp.Groups)
			}
			g := resp.Groups[0]
			if g.Assessment != tc.want || g.Field != tc.wantField || !strings.Contains(g.Reason, tc.wantReason) {
				t.Fatalf("group = %+v, want %s in %q", g, tc.want, tc.wantField)
			}
			if tc.wantPath == "" {
				if g.SuggestedExclusion != nil {
					t.Fatalf("suggested %+v", *g.SuggestedExclusion)
				}
				return
			}
			if want := (api.EdgeWAFFieldExclusion{RuleID: g.CRSRuleID, Field: tc.wantField, Path: tc.wantPath}); g.SuggestedExclusion == nil || *g.SuggestedExclusion != want {
				t.Fatalf("suggested %+v, want %+v", g.SuggestedExclusion, want)
			}
		})
	}

	// Two fields are two groups, and an exclusion for one marks only it.
	mixed := append(events("/api/posts", 932230, []string{"ARGS:json.body"}), events("/api/posts", 932230, []string{"ARGS:json.title"})...)
	rules := []state.EdgeRule{{ID: "r1", Kind: state.EdgeRuleKindWAF, Action: state.EdgeRuleAction{Kind: state.EdgeRuleKindWAF, WAF: &state.EdgeRuleWAFAction{
		Mode: api.EdgeWAFModeBlock, ExcludeFields: []api.EdgeWAFFieldExclusion{{RuleID: 932230, Field: "ARGS:json.body"}}}}}}
	excluded := map[string]bool{}
	for _, g := range WAFReview(t0.Add(-time.Hour), mixed, rules, false).Groups {
		excluded[g.Field] = g.Excluded
	}
	if len(excluded) != 2 || !excluded["ARGS:json.body"] || excluded["ARGS:json.title"] {
		t.Fatalf("excluded by field = %v", excluded)
	}
}

// adr: 831 — amendment 30: field exclusions are added and removed without
// touching the rest of the action, and other updates keep them.
func TestWAFFieldExclusionsUpdate(t *testing.T) {
	kept := api.EdgeWAFFieldExclusion{RuleID: 932230, Field: "ARGS:json.body", Path: "/api/posts"}
	row := state.EdgeRule{ID: "r1", Kind: state.EdgeRuleKindWAF, Action: state.EdgeRuleAction{Kind: state.EdgeRuleKindWAF,
		WAF: &state.EdgeRuleWAFAction{Mode: api.EdgeWAFModeObserve, ParanoiaLevel: 1, AnomalyThreshold: 5, InspectBodyBytes: 4096,
			ExcludeRuleIDs: []int{920350}, ExcludeFields: []api.EdgeWAFFieldExclusion{kept, {RuleID: 942100, Field: "ARGS:q"}}}}}
	action := func(update api.UpdateEdgeRuleRequest, prob *api.Problem) api.EdgeRuleWAFAction {
		t.Helper()
		var a api.EdgeRuleWAFAction
		if prob != nil || update.Action == nil || json.Unmarshal(*update.Action, &a) != nil {
			t.Fatalf("update = %+v, %v", update, prob)
		}
		return a
	}
	added := api.EdgeWAFFieldExclusion{RuleID: 932250, Field: "ARGS:json.body"}
	got := action(WAFExclusionsUpdate(row, api.EdgeWAFExclusionsRequest{AddFields: []api.EdgeWAFFieldExclusion{added},
		RemoveFields: []api.EdgeWAFFieldExclusion{{RuleID: 942100, Field: "ARGS_GET:q"}}}))
	if !slices.Equal(got.ExcludeFields, []api.EdgeWAFFieldExclusion{kept, added}) || !slices.Equal(got.ExcludeRuleIDs, []int{920350}) || got.InspectBodyBytes != 4096 {
		t.Fatalf("action = %+v", got)
	}
	if got := action(WAFExclusionsUpdate(row, api.EdgeWAFExclusionsRequest{Add: []int{942190}})); len(got.ExcludeFields) != 2 {
		t.Fatalf("a rule ID exclusion dropped fields: %+v", got)
	}
	if got := action(wafBlockUpdate(row)); len(got.ExcludeFields) != 2 {
		t.Fatalf("switching to block dropped fields: %+v", got)
	}
	if len(row.Action.WAF.ExcludeFields) != 2 || row.Action.WAF.ExcludeFields[0] != kept {
		t.Fatalf("the stored rule was changed: %+v", row.Action.WAF.ExcludeFields)
	}
	if _, prob := WAFExclusionsUpdate(row, api.EdgeWAFExclusionsRequest{AddFields: []api.EdgeWAFFieldExclusion{added}, RemoveFields: []api.EdgeWAFFieldExclusion{added}}); prob == nil {
		t.Error("the same field in add and remove accepted")
	}
}
