package journeys

import (
	"strings"
	"testing"
	"time"
)

// TestReleaseCause rolls a failing release back and asks what broke it
// (ADR-20270101150000). The probe is not deployed from GitHub, so the answer
// must name the failing route and say why it knows no commits.
func TestReleaseCause(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	skipHidden(t, hiddenCapabilities(t, tg), "release-cause")
	slug, _ := tg.deployProbe(t, "cause")
	s := newStory(t)
	cause := func(t *testing.T, revision string) map[string]any {
		t.Helper()
		return object(t, tg.ok(t, time.Minute, "release", "cause", revision, "--app", slug).stdout)
	}

	s.step("first_release_has_nothing_to_compare", func(t *testing.T) {
		if got := cause(t, "v1"); str(got, "status") != "first_release" {
			t.Fatalf("cause of the first release: %s", compact(got))
		}
	})
	s.step("rolled_back_release_names_its_failing_route", func(t *testing.T) {
		tg.deployVersion(t, slug, "v2", "--rollout", "immediate", "--rollback-on-5xx=false")
		for range 5 {
			get(tg.appURL(slug) + "/fail")
		}
		tg.ok(t, 3*time.Minute, "app", "rollback", slug, "--yes")
		// Telemetry arrives in batches.
		eventually(t, "the failing route is listed", 3*time.Minute, 10*time.Second, func() (bool, string) {
			got := cause(t, "v2")
			if got["rolled_back"] != true || str(got, "status") != "unavailable" || str(got, "note") == "" {
				return false, compact(got)
			}
			for _, f := range items(got, "failures") {
				if str(f, "kind") == "failing_route" && strings.Contains(str(f, "route"), "/fail") {
					return true, ""
				}
			}
			return false, compact(got)
		})
	})
	s.check("revert_needs_a_connected_repository", func(t *testing.T) {
		res := tg.run(t, time.Minute, "release", "cause", "v2", "--app", slug, "--open-revert", "--commit", strings.Repeat("a", 40))
		if res.exit == 0 || res.problemCode() != "release_revert_refused" {
			t.Fatalf("revert: exit %d, %s; want release_revert_refused", res.exit, res.problem())
		}
	})
}
