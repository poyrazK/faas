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
	slug := tg.app(t, "cause")
	v1 := tg.deployVersion(t, slug, "v1")
	base := tg.appURL(slug)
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
		// Without the post-release watch only the rollback below brings v1
		// back. --rollout cannot be combined with --rollback-on-5xx, so the
		// app's policy makes v2 take all traffic.
		tg.ok(t, time.Minute, "app", slug, "--release-policy", "immediate")
		v2 := tg.deployVersion(t, slug, "v2", "--rollback-on-5xx=false")
		expectVersion(t, base, "v2", 2*time.Minute)
		for range 10 {
			get(base + "/status?code=500")
		}
		tg.ok(t, 27*time.Minute, "rollback", slug, "--to", str(v1, "id"), "--expected-current", str(v2, "id"),
			"--reason", "e2e-journeys run "+tg.runID, "--wait", "--timeout", "25m")
		// Telemetry arrives in batches.
		eventually(t, "the failing route is listed", 3*time.Minute, 10*time.Second, func() (bool, string) {
			got := cause(t, "v2")
			if got["rolled_back"] != true || str(got, "status") != "unavailable" || str(got, "note") == "" {
				return false, compact(got)
			}
			for _, f := range items(got, "failures") {
				if str(f, "kind") == "failing_route" && strings.Contains(str(f, "route"), "/status") {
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
