package journeys

import (
	"fmt"
	"testing"
	"time"
)

// TestSpareInstances sets --spare-instances, keeps light traffic on the app
// and expects one instance more than it needs. When the traffic stops the
// spare instance must not hold the app awake (row 43, ADR-20261225153000).
func TestSpareInstances(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	slug, base := tg.deployProbe(t, "spare")
	set := tg.run(t, time.Minute, "app", slug, "--max-concurrency", "2", "--spare-instances", "1", "--idle", "60")
	if set.problemCode() == "plan_feature_gated" {
		t.Skip("spare instances need the Pro or Scale plan")
	}
	if set.exit != 0 {
		t.Fatalf("--spare-instances 1: %s", tg.redact(set.problem()))
	}
	t.Cleanup(func() { tg.run(t, time.Minute, "app", slug, "--spare-instances", "0", "--max-concurrency", "1") })
	s := newStory(t)

	s.step("setting_reads_back", func(t *testing.T) {
		shown := object(t, tg.ok(t, time.Minute, "app", slug).stdout)
		if num(shown, "scaling_policy.spare_instances") != 1 {
			t.Fatalf("scaling_policy = %s", compact(field(shown, "scaling_policy")))
		}
	})
	s.step("spare_runs_under_traffic", func(t *testing.T) {
		started := time.Now()
		eventually(t, "a second instance under one caller's traffic", 2*time.Minute, time.Second, func() (bool, string) {
			r := get(base + "/")
			n := liveInstances(t, tg, slug)
			return n >= 2, fmt.Sprintf("%d live instance(s), last request %s", n, r)
		})
		t.Logf("spare_instance_ready_s=%.1f", time.Since(started).Seconds())
	})
	s.check("quiet_app_still_parks", func(t *testing.T) {
		eventually(t, "no live instance once the app is quiet", 6*time.Minute, 10*time.Second, func() (bool, string) {
			n := liveInstances(t, tg, slug)
			return n == 0, fmt.Sprintf("%d live instance(s)", n)
		})
	})
}
