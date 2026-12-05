package routepolicydiff

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestCompareRedactsSelectorsAndActions(t *testing.T) {
	old := api.EdgeRuleResponse{ID: "rate", Kind: "throttle", Enabled: true, MatchMethods: []string{"POST"}, MatchPath: "/checkout",
		MatchHost: "private.old.example", MatchHeaders: map[string]string{"X-Private": "old-token"},
		Action: json.RawMessage(`{"throttle":{"requests_per_second":2,"key_by":"jwt","jwt_claim_name":"old-claim"}}`)}
	next := old
	next.Action = json.RawMessage(`{"throttle":{"requests_per_second":1,"key_by":"jwt","jwt_claim_name":"new-claim"}}`)
	next.MatchHost, next.MatchHeaders = "private.new.example", map[string]string{"X-Private": "new-token"}
	next.Priority, next.Enabled = 5, false
	removed := api.EdgeRuleResponse{ID: "remove", Kind: "redirect", Action: json.RawMessage(`{"sensitive_redirect":"private-url"}`)}
	added := api.EdgeRuleResponse{ID: "add", Kind: "headers", Action: json.RawMessage(`{"header":"secret-header-value"}`)}
	var out api.ReleaseDiffRoutePolicy
	Compare([]api.EdgeRuleResponse{removed, old}, []api.EdgeRuleResponse{next, added}, &out)
	if out.Status != api.ReleaseDiffRoutePolicyComplete || out.ChangeCount != 3 || out.UnknownCount != 0 ||
		out.Changes[0].Change != api.ReleaseDiffAdded || out.Changes[2].Change != api.ReleaseDiffRemoved {
		t.Fatalf("policy diff = %+v", out)
	}
	change := out.Changes[1]
	if change.RuleID != old.ID || !slices.Equal(change.ChangedFields, []string{"priority", "enabled", "host_match", "header_conditions", "action"}) ||
		*change.Before.RequestsPerSecond != 2 || *change.After.RequestsPerSecond != 1 || change.After.Enabled || !change.After.HostScoped {
		t.Fatalf("updated rule = %+v", change)
	}
	wire, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, hidden := range []string{"private.old", "private.new", "old-token", "new-token", "X-Private", "old-claim", "new-claim", "private-url", "secret-header-value"} {
		if strings.Contains(string(wire), hidden) {
			t.Errorf("policy report exposed %q: %s", hidden, wire)
		}
	}
}

func TestCompareIgnoresOrderingAndRetainsKnownChanges(t *testing.T) {
	base := api.EdgeRuleResponse{ID: "rule", Kind: "headers", MatchMethods: []string{"POST", "GET"},
		MatchHeaders: map[string]string{"X-Mode": "v1"}, Action: json.RawMessage(`{"one":1,"two":2}`)}
	next := base
	next.Action = json.RawMessage(`{"two":2, "one":1}`)
	next.MatchMethods, next.MatchHeaders = []string{"GET", "POST"}, map[string]string{"x-mode": "v1"}
	var out api.ReleaseDiffRoutePolicy
	Compare([]api.EdgeRuleResponse{base}, []api.EdgeRuleResponse{next}, &out)
	if out.Status != api.ReleaseDiffRoutePolicyComplete || out.ChangeCount != 0 {
		t.Fatalf("equivalent rules differ: %+v", out)
	}
	next.Action, next.MatchPath = nil, "/checkout"
	Compare([]api.EdgeRuleResponse{base}, []api.EdgeRuleResponse{next}, &out)
	if out.Status != api.ReleaseDiffRoutePolicyPartial || out.ChangeCount != 1 || out.UnknownCount != 1 ||
		!slices.Equal(out.Changes[0].ChangedFields, []string{"path_match"}) {
		t.Fatalf("known fields lost when an action was invalid: %+v", out)
	}
}

func TestCompareStructuredMatchIgnoresConditionOrder(t *testing.T) {
	match := func() *api.EdgeRuleMatchExpr {
		return &api.EdgeRuleMatchExpr{All: []api.EdgeRuleMatchExpr{
			{Field: "method", Op: "eq", Value: "GET"},
			{Not: &api.EdgeRuleMatchExpr{Any: []api.EdgeRuleMatchExpr{
				{Field: "path", Op: "eq", Value: "/admin"},
				{Field: "path", Op: "eq", Value: "/internal"},
			}}},
		}}
	}
	base := api.EdgeRuleResponse{ID: "rule", Kind: "throttle", Match: match(), Action: json.RawMessage(`{}`)}
	next := base
	next.Match = match()
	slices.Reverse(next.Match.All[1].Not.Any)
	slices.Reverse(next.Match.All)
	var out api.ReleaseDiffRoutePolicy
	Compare([]api.EdgeRuleResponse{base}, []api.EdgeRuleResponse{next}, &out)
	if out.Status != api.ReleaseDiffRoutePolicyComplete || out.ChangeCount != 0 {
		t.Fatalf("reordering a conjunction and nested disjunction should have no net effect: %+v", out)
	}

	next.Match.All[0].Not.Any[0].Value = "/other"
	Compare([]api.EdgeRuleResponse{base}, []api.EdgeRuleResponse{next}, &out)
	if out.ChangeCount != 1 || !slices.Equal(out.Changes[0].ChangedFields, []string{"match_expression"}) {
		t.Fatalf("a changed selector should be reported: %+v", out)
	}
}

func TestCompareStructuredMembershipUsesSets(t *testing.T) {
	for _, op := range []string{"in", "not_in"} {
		t.Run(op, func(t *testing.T) {
			base := api.EdgeRuleResponse{ID: "rule", Kind: "throttle", Action: json.RawMessage(`{}`),
				Match: &api.EdgeRuleMatchExpr{Field: "method", Op: op, Values: []string{"GET", "POST"}}}
			next := base
			next.Match = &api.EdgeRuleMatchExpr{Field: "method", Op: op, Values: []string{"POST", "GET", "POST"}}
			var out api.ReleaseDiffRoutePolicy
			Compare([]api.EdgeRuleResponse{base}, []api.EdgeRuleResponse{next}, &out)
			if out.Status != api.ReleaseDiffRoutePolicyComplete || out.ChangeCount != 0 {
				t.Fatalf("equivalent membership predicates differ: %+v", out)
			}

			next.Match.Values[1] = "PUT"
			Compare([]api.EdgeRuleResponse{base}, []api.EdgeRuleResponse{next}, &out)
			if out.ChangeCount != 1 || !slices.Equal(out.Changes[0].ChangedFields, []string{"match_expression"}) {
				t.Fatalf("changed membership was missed: %+v", out)
			}
		})
	}
}

func TestCompareLimitsChangesButPreservesCount(t *testing.T) {
	rules := make([]api.EdgeRuleResponse, api.ReleaseDiffRoutePolicyChangesMax+2)
	for i := range rules {
		rules[i] = api.EdgeRuleResponse{ID: fmt.Sprintf("%03d", len(rules)-i), Kind: "route", Action: json.RawMessage(`{}`)}
	}
	var out api.ReleaseDiffRoutePolicy
	Compare(nil, rules, &out)
	if out.ChangeCount != len(rules) || len(out.Changes) != api.ReleaseDiffRoutePolicyChangesMax || !out.Truncated || out.Changes[0].RuleID != "001" {
		t.Fatalf("uncapped or unordered results: got %d of %d", len(out.Changes), out.ChangeCount)
	}
}
