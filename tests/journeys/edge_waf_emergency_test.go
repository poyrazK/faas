package journeys

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// TestEdgeWAFEmergencyRules lists the Gregale WAF emergency rules an app of
// its own runs (ADR-20261202210153) and, when Gregale runs any, excludes the
// first one, checks the list shows it excluded, and includes it again. A
// rule id Gregale never issued is refused. Which rules run is the
// operator's: with none active the exclusion steps skip.
func TestEdgeWAFEmergencyRules(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	slug := tg.app(t, "waf-emergency")
	s := newStory(t)

	list := func(t *testing.T) (rules []map[string]any, exclusions []string) {
		t.Helper()
		doc := object(t, tg.ok(t, time.Minute, "edge", "rule", "emergency", "list", "--app", slug).stdout)
		if raw, ok := field(doc, "rules").([]any); ok {
			for _, r := range raw {
				if m, ok := r.(map[string]any); ok {
					rules = append(rules, m)
				}
			}
		} else {
			t.Fatalf("list printed no rules array: %v", doc)
		}
		if raw, ok := field(doc, "exclusions").([]any); ok {
			for _, e := range raw {
				if id, ok := e.(string); ok {
					exclusions = append(exclusions, id)
				}
			}
		}
		return rules, exclusions
	}

	var rule string
	s.step("list", func(t *testing.T) {
		rules, exclusions := list(t)
		if len(exclusions) != 0 {
			t.Fatalf("a new app excludes %v", exclusions)
		}
		for _, r := range rules {
			if mode := str(r, "mode"); mode != "observe" && mode != "block" {
				t.Errorf("rule %s listed with mode %q", str(r, "id"), mode)
			}
			if !strings.HasPrefix(str(r, "id"), "GM-") {
				t.Errorf("rule id %q is not GM-NNNN", str(r, "id"))
			}
		}
		if len(rules) > 0 {
			rule = str(rules[0], "id")
		}
	})
	s.check("unknown_rule_refused", func(t *testing.T) {
		res := tg.run(t, time.Minute, "edge", "rule", "emergency", "disable", "GM-9999", "--app", slug)
		if res.exit == 0 {
			t.Fatalf("excluding a rule Gregale never issued succeeded: %s", res.stdout)
		}
	})
	s.step("disable", func(t *testing.T) {
		if rule == "" {
			t.Skip("Gregale runs no emergency rule now; nothing to exclude")
		}
		tg.ok(t, time.Minute, "edge", "rule", "emergency", "disable", rule, "--app", slug)
		rules, exclusions := list(t)
		if !slices.Contains(exclusions, rule) {
			t.Fatalf("exclusions %v after disabling %s", exclusions, rule)
		}
		for _, r := range rules {
			if str(r, "id") == rule && field(r, "excluded") != true {
				t.Fatalf("%s not marked excluded: %v", rule, r)
			}
		}
	})
	s.step("enable", func(t *testing.T) {
		if rule == "" {
			t.Skip("Gregale runs no emergency rule now; nothing to include")
		}
		tg.ok(t, time.Minute, "edge", "rule", "emergency", "enable", rule, "--app", slug)
		if _, exclusions := list(t); slices.Contains(exclusions, rule) {
			t.Fatalf("%s still excluded after enabling: %v", rule, exclusions)
		}
	})
}
