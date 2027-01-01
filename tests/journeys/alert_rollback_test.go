package journeys

import (
	"net/http"
	"testing"
	"time"
)

// TestAlertRollback releases a version that answers server errors, and an
// alert rule with `--action rollback` must return the app to the version
// before it, with a receipt the customer can read (ADR-604, ADR-605).
func TestAlertRollback(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	hidden := hiddenCapabilities(t, tg)
	skipHidden(t, hidden, "alerts")
	skipHidden(t, hidden, "alert-rollbacks")
	slug, base := tg.deployProbe(t, "alert-rollback")
	s := newStory(t)

	if !s.step("release_v2", func(t *testing.T) {
		// The post-release watch rolls a 5xx release back on its own within
		// about two minutes, before this rule can fire. Without it, only the
		// alert can bring v1 back. --rollout cannot be combined with
		// --rollback-on-5xx, so the app's policy makes v2 take all traffic.
		tg.ok(t, time.Minute, "app", slug, "--release-policy", "immediate")
		tg.deployVersion(t, slug, "v2", "--rollback-on-5xx=false")
		expectVersion(t, base, "v2", 2*time.Minute)
	}) {
		return
	}
	// A rollback needs evidence from the release's own complete minutes, so
	// errors flow before the rule exists and until the app is back on v1.
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				get(base + "/status?code=500")
			}
		}
	}()
	defer func() { close(stop); <-stopped }()

	var ruleID string
	if !s.step("add_rule", func(t *testing.T) {
		time.Sleep(3 * time.Minute)
		// Still on v2 here, or something other than the rule rolled it back.
		expectVersion(t, base, "v2", 10*time.Second)
		res := tg.execStdin(t, randomHex(t, 16)+"\n", time.Minute, "alerts", "add", "--app", slug, "--name", tg.slug("rollback"),
			"--metric", "error_rate_pct", "--comparison", "gt", "--threshold", "20", "--window-spec", "5m",
			"--action", "rollback", "--post-deploy-rollback-window", "30m",
			"--webhook-url", base+"/hook", "--webhook-secret-stdin")
		skipUnreleased(t, res.problemCode(), res.problem())
		if res.exit != 0 {
			t.Fatalf("alerts add: %s", res.problem())
		}
		if ruleID = str(object(t, res.stdout), "id"); ruleID == "" {
			t.Fatalf("alerts add printed no id: %s", tail(string(res.stdout), 400))
		}
	}) {
		return
	}
	s.step("back_on_v1", func(t *testing.T) {
		if ruleID == "" {
			t.Skip("no rule: alert rollbacks are not released to this account")
		}
		eventually(t, "the alert rolls v2 back", 12*time.Minute, 10*time.Second, func() (bool, string) {
			r := get(base + "/")
			if r.status == http.StatusOK && str(jsonBody(t, r), "version") == "v1" {
				return true, ""
			}
			res := tg.run(t, time.Minute, "alert", "actions", "--app", slug)
			return false, tail(string(res.stdout), 600)
		})
	})
	s.check("receipt", func(t *testing.T) {
		eventually(t, "a complete rollback receipt", 3*time.Minute, 10*time.Second, func() (bool, string) {
			res := tg.run(t, time.Minute, "alert", "actions", "--app", slug)
			if res.exit != 0 {
				return false, res.problem()
			}
			for _, r := range listOut(t, res.stdout) {
				if str(r, "rule_id") == ruleID && str(r, "status") == "complete" {
					return true, ""
				}
			}
			return false, tail(string(res.stdout), 600)
		})
	})
}
