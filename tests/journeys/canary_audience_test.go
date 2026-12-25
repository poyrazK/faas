package journeys

import (
	"testing"
	"time"
)

// TestCanaryAudience releases to one chosen customer first
// (ADR-20261224150000): that customer gets the new release while everybody
// else stays on the current one, the stage does not end without their
// requests, and the usual canary then reaches everyone. The set time is the
// shortest allowed, 5 minutes.
func TestCanaryAudience(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	hidden := hiddenCapabilities(t, tg)
	for _, id := range []string{"canary-audience", "flag-customers"} {
		skipHidden(t, hidden, id)
	}
	slug, base := tg.deployProbe(t, "audience")
	chosen, other := tg.attrCustomer(t, slug, "chosen"), tg.attrCustomer(t, slug, "other")
	as := func(c attrCustomer) map[string]string { return map[string]string{"Authorization": "Bearer " + c.key} }
	s := newStory(t)

	s.check("unknown_customer_refused", func(t *testing.T) {
		if res := releaseNoWait(t, tg, slug, "v2", "--canary-audience", "customer:ref:"+tg.slug("nobody")); res.exit == 0 {
			t.Fatal("a release for an unknown customer was accepted")
		}
	})

	var id string
	started := time.Now()
	s.step("chosen_customer_gets_the_release", func(t *testing.T) {
		id = releaseID(t, releaseNoWait(t, tg, slug, "v2", "--canary-audience", "customer:ref:"+tg.slug("flags-chosen"), "--canary-audience-for", "5m"))
		dep := waitRelease(t, tg, id, "the release is in its customer stage", deployLimit, func(dep map[string]any) bool {
			return str(dep, "status") == "live" && str(dep, "rollout_state") == "rolling_out"
		})
		if num(dep, "traffic_percent") != 0 || len(str(dep, "canary_audience.duration")) == 0 {
			t.Fatalf("customer stage = %s", compact(dep))
		}
		started = time.Now()
		eventually(t, "the chosen customer gets v2", 2*time.Minute, 2*time.Second, func() (bool, string) {
			seen := servedVersions(base, 3, as(chosen))
			return seen["v2"] == 3, compact(seen)
		})
	})
	s.step("everyone_else_stays", func(t *testing.T) {
		if seen := servedVersions(base, 15, as(other)); seen["v1"] != 15 {
			t.Fatalf("another customer was served %v, want only v1", seen)
		}
		if seen := servedVersions(base, 15, nil); seen["v1"] != 15 {
			t.Fatalf("requests without a customer were served %v, want only v1", seen)
		}
	})
	s.step("stage_waits_for_requests", func(t *testing.T) {
		// Fewer than 20 requests so far, and the set time passes.
		time.Sleep(time.Until(started.Add(7 * time.Minute)))
		dep := object(t, tg.ok(t, time.Minute, "release", "get", id).stdout)
		if num(dep, "canary_step") != 0 || str(dep, "rollout_state") != "rolling_out" {
			t.Fatalf("the customer stage ended without its requests: %s", compact(dep))
		}
	})
	s.step("canary_reaches_everyone", func(t *testing.T) {
		if seen := servedVersions(base, 30, as(chosen)); seen["v2"] != 30 {
			t.Fatalf("the chosen customer was served %v, want only v2", seen)
		}
		dep := waitRelease(t, tg, id, "the rollout completes", 30*time.Minute, func(dep map[string]any) bool {
			if state := str(dep, "rollout_state"); state == "aborted" {
				t.Fatalf("rollout aborted: %s", compact(dep))
			}
			servedVersions(base, 10, nil)
			return str(dep, "rollout_state") == "complete"
		})
		if num(dep, "traffic_percent") != 100 {
			t.Fatalf("completed release = %s", compact(dep))
		}
		if seen := servedVersions(base, 10, nil); seen["v2"] != 10 {
			t.Fatalf("after the rollout production serves %v, want only v2", seen)
		}
	})
}
