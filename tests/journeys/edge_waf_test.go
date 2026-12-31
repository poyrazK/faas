package journeys

import (
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"
)

// TestEdgeWAF takes a kind=waf rule on an app of its own through what an
// owner does (ADR-831): observe detects without refusing, block refuses, the
// review names the field a false positive is in, and excluding the CRS rule
// for that field and path lets it through while the same text in another
// field or on another path is still refused (amendment 30). The text is a
// shell snippet, a documented false positive that trips one CRS rule.
func TestEdgeWAF(t *testing.T) {
	const (
		crsRule = 932235
		snippet = "make+build+%26%26+make+test"
		inField = "/status?code=200&q=" + snippet
	)
	tg := needs(t, tierFull, true)
	t.Parallel()
	slug, base := tg.deployProbe(t, "waf")
	s := newStory(t)
	var rule string

	// every checks each gateway straight after a change, as TestEdgeRules does.
	every := func(t *testing.T, what, path string, status int) {
		t.Helper()
		for i := range edgeProbeRequests {
			r := edgeFetch(http.MethodGet, base+path)
			if r.status != status || (status == http.StatusForbidden && failureCode(r) != "waf_blocked") {
				t.Fatalf("%s: request %d of %d returned %s, want %d", what, i+1, edgeProbeRequests, r, status)
			}
		}
	}
	exclusion := func(t *testing.T, change string) {
		t.Helper()
		tg.ok(t, time.Minute, "edge", "rule", "waf", "update", rule, change, strconv.Itoa(crsRule), "--field", "ARGS:q", "--path", "/status")
	}

	s.step("observe", func(t *testing.T) {
		rule = createEdgeRule(t, tg, slug, "--kind", "waf", "--match-path", "/**")
		every(t, "observe", inField, http.StatusOK)
		eventually(t, "the detection is listed", 3*time.Minute, 10*time.Second, func() (bool, string) {
			res := tg.run(t, time.Minute, "edge", "rule", "events", "--app", slug, "--rule", rule, "--outcome", "detected")
			if res.exit != 0 {
				return false, res.problem()
			}
			events, _ := field(object(t, res.stdout), "events").([]any)
			return len(events) > 0, "no detected event yet"
		})
	})
	s.step("block", func(t *testing.T) {
		tg.ok(t, time.Minute, "edge", "rule", "update", rule, "--kind", "waf", "--waf-mode", "block")
		every(t, "snippet in block", inField, http.StatusForbidden)
		every(t, "ordinary request in block", "/status?code=200&q=make+a+cake", http.StatusOK)
	})
	s.check("review", func(t *testing.T) {
		groups, _ := field(object(t, tg.ok(t, time.Minute, "edge", "rule", "waf", "review", "--app", slug, "--rule", rule).stdout), "groups").([]any)
		if !slices.ContainsFunc(groups, func(raw any) bool {
			g, _ := raw.(map[string]any)
			x, _ := field(g, "suggested_exclusion").(map[string]any)
			return num(g, "crs_rule_id") == crsRule && str(g, "field") == "ARGS:q" && str(x, "field") == "ARGS:q" && str(x, "path") == "/status"
		}) {
			t.Fatalf("no group suggests excluding %d in ARGS:q on /status: %v", crsRule, groups)
		}
	})
	s.step("exclude_field", func(t *testing.T) {
		exclusion(t, "--add")
		every(t, "snippet in the excluded field", inField, http.StatusOK)
		every(t, "snippet in another field", "/status?code=200&note="+snippet, http.StatusForbidden)
		every(t, "snippet on another path", "/?q="+snippet, http.StatusForbidden)
	})
	s.step("include_again", func(t *testing.T) {
		exclusion(t, "--remove")
		every(t, "snippet after the exclusion is removed", inField, http.StatusForbidden)
	})
}
