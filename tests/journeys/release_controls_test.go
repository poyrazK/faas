package journeys

import (
	"strings"
	"testing"
	"time"
)

// TestReleaseControls uses the controls that decide who ships and when, one
// after the other on one app (rows 28 to 31): a freeze refuses a release
// until someone overrides it with a reason, a scheduled release waits with
// no traffic until its time, a gate aborts a canary that only the gate can
// tell from a good one, and a release that needs approval waits in its
// canary until it is rejected. A person approves in the dashboard, signed
// in, so the journey checks that the CLI is refused and rejects instead.
func TestReleaseControls(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	hidden := hiddenCapabilities(t, tg)
	for _, id := range []string{"deploy-freezes", "scheduled-releases", "release-gates", "release-approvals"} {
		skipHidden(t, hidden, id)
	}
	slug, base := tg.deployProbe(t, "controls")
	// What a CI job holds: it can deploy, and must not lift a control.
	ciKey := tg.scopedKey(t, "controls-ci", "deploy:write", "apps:read")
	s := newStory(t)

	s.step("freeze_refuses_release", func(t *testing.T) {
		freeze := object(t, tg.ok(t, time.Minute, "release", "freeze", "create", "--app", slug,
			"--for", "2h", "--reason", "e2e-journeys freeze").stdout)
		if str(freeze, "id") == "" {
			t.Fatalf("freeze create printed no id: %s", compact(freeze))
		}
		status := object(t, tg.ok(t, time.Minute, "release", "freeze", "status", "--app", slug).stdout)
		if field(status, "frozen") != true {
			t.Fatalf("freeze status right after the freeze: %s", compact(status))
		}
		res := releaseNoWait(t, tg, slug, "v2")
		if res.exit == 0 || res.problemCode() != "release_frozen" {
			t.Fatalf("deploy during a freeze: exit %d, %s; want release_frozen", res.exit, res.problem())
		}
		expectVersion(t, base, "v1", time.Minute)
	})
	s.check("ci_key_cannot_lift_freeze", func(t *testing.T) {
		id := activeFreeze(t, tg, slug)
		if res := tg.runAs(t, ciKey, time.Minute, "release", "freeze", "lift", id, "--app", slug); res.exit == 0 {
			t.Fatal("a deploy:write key lifted the freeze")
		}
		if activeFreeze(t, tg, slug) != id {
			t.Fatal("the freeze is gone after a refused lift")
		}
	})
	s.step("override_freeze", func(t *testing.T) {
		tg.deployVersion(t, slug, "v2", "--rollout", "immediate", "--override-freeze", "e2e-journeys hotfix")
		expectVersion(t, base, "v2", 2*time.Minute)
	})
	s.step("lift_freeze", func(t *testing.T) {
		tg.ok(t, time.Minute, "release", "freeze", "lift", activeFreeze(t, tg, slug), "--app", slug)
		status := object(t, tg.ok(t, time.Minute, "release", "freeze", "status", "--app", slug).stdout)
		if field(status, "frozen") != false {
			t.Fatalf("freeze status after the lift: %s", compact(status))
		}
	})

	var scheduled string
	s.step("schedule_release", func(t *testing.T) {
		scheduled = releaseID(t, releaseNoWait(t, tg, slug, "v3", "--rollout", "immediate", "--at", "+6h"))
		waitRelease(t, tg, scheduled, "the scheduled release is built", deployLimit, func(dep map[string]any) bool {
			return str(dep, "status") == "live"
		})
		sr := object(t, tg.ok(t, time.Minute, "release", "schedule", "get", scheduled).stdout)
		if str(sr, "state") != "scheduled" {
			t.Fatalf("schedule of a waiting release: %s", compact(sr))
		}
		expectVersion(t, base, "v2", time.Minute)
	})
	s.step("scheduled_release_starts", func(t *testing.T) {
		tg.ok(t, time.Minute, "release", "schedule", "set", scheduled, "--at", "now", "--rollout", "immediate")
		expectVersion(t, base, "v3", 5*time.Minute)
		sr := object(t, tg.ok(t, time.Minute, "release", "schedule", "get", scheduled).stdout)
		if str(sr, "state") != "started" {
			t.Fatalf("schedule of a release that serves: %s", compact(sr))
		}
	})

	s.step("gate_aborts_canary", func(t *testing.T) {
		skipHidden(t, hidden, "synthetic-checks")
		check := str(object(t, tg.ok(t, time.Minute, "alert", "check", "create", "--app", slug, "--name", "gate-check",
			"--path", "/gate-check", "--expect-status", "200", "--every-minutes", "5").stdout), "id")
		// The gate goes first: a check that a gate probes cannot be deleted.
		defer tg.run(t, time.Minute, "alert", "check", "delete", "--app", slug, "--yes", check)
		tg.ok(t, time.Minute, "release", "gate", "create", "--app", slug, "--name", "gate-check",
			"--check", "gate-check", "--min-samples", "2")
		defer tg.run(t, time.Minute, "release-gates", "rm", "gate-check", "--app", slug, "--yes")
		// Stages longer than the gate needs for its probes, one a minute.
		id := releaseID(t, releaseNoWait(t, tg, slug, "gatefail", "--canary-preset", "slow"))
		dep := waitRelease(t, tg, id, "the gate aborts the canary", deployLimit+15*time.Minute, func(dep map[string]any) bool {
			return str(dep, "rollout_state") == "aborted" || str(dep, "rollout_state") == "complete"
		})
		if str(dep, "rollout_state") != "aborted" || str(dep, "rollout_decision.rule") != "abort_release_gate" {
			t.Fatalf("release that fails its gate: state %s, decision %s; want aborted by abort_release_gate",
				str(dep, "rollout_state"), compact(field(dep, "rollout_decision")))
		}
		expectVersion(t, base, "v3", 2*time.Minute)
	})

	var waiting string
	s.step("release_waits_for_approval", func(t *testing.T) {
		created := tg.execStdin(t, fakeSlackWebhook+"\n", time.Minute, "alert", "channel", "create",
			"--name", tg.slug("controls"), "--kind", "slack", "--secret-stdin")
		if created.exit != 0 {
			t.Fatalf("alert channel create: %s", created.problem())
		}
		channel := str(object(t, created.stdout), "id")
		// Registered on the journey: the channel outlives this step, and it
		// cannot be deleted while the policy names it.
		s.t.Cleanup(func() {
			tg.run(t, time.Minute, "release", "approval", "disable", "--app", slug)
			tg.run(t, time.Minute, "alert", "channel", "delete", channel)
		})
		tg.ok(t, time.Minute, "release", "approval", "require", "--app", slug, "--approvals", "1", "--notify", tg.slug("controls"))
		res := releaseNoWait(t, tg, slug, "v4", "--rollout", "immediate")
		if res.exit == 0 || res.problemCode() != "release_approval_canary_required" {
			t.Fatalf("immediate deploy under an approval policy: exit %d, %s; want release_approval_canary_required", res.exit, res.problem())
		}
		waiting = releaseID(t, releaseNoWait(t, tg, slug, "v4"))
		eventually(t, "the release waits for approval", deployLimit+5*time.Minute, 10*time.Second, func() (bool, string) {
			res := tg.run(t, time.Minute, "release", "approval", "pending", "--app", slug)
			return res.exit == 0 && strings.Contains(string(res.stdout), waiting), tail(string(res.stdout), 400) + res.problem()
		})
	})
	s.check("cli_cannot_approve", func(t *testing.T) {
		res := tg.run(t, time.Minute, "release", "approve", waiting)
		if res.exit == 0 || res.problemCode() != "release_approval_session_required" {
			t.Fatalf("approve with an API credential: exit %d, %s; want release_approval_session_required", res.exit, res.problem())
		}
	})
	s.check("ci_key_cannot_remove_policy", func(t *testing.T) {
		if res := tg.runAs(t, ciKey, time.Minute, "release", "approval", "disable", "--app", slug); res.exit == 0 {
			t.Fatal("a deploy:write key removed the approval policy")
		}
	})
	s.step("reject_release", func(t *testing.T) {
		tg.ok(t, time.Minute, "release", "reject", waiting, "--reason", "e2e-journeys reject")
		waitRelease(t, tg, waiting, "the rejected release is aborted", 5*time.Minute, func(dep map[string]any) bool {
			return str(dep, "rollout_state") == "aborted"
		})
		if seen := servedVersions(base, 10, nil); seen["v3"] != 10 {
			t.Fatalf("production served %v after the rejection, want only v3", seen)
		}
	})
}

// releaseNoWait submits a version of the probe and returns at once, for a
// release that is refused or that waits on something.
func releaseNoWait(t *testing.T, tg *target, slug, version string, extra ...string) cliResult {
	t.Helper()
	tg.deploySlots <- struct{}{}
	defer func() { <-tg.deploySlots }()
	args := append([]string{"deploy", "--name", slug, "--path", probeSource(t, version), "--no-wait",
		"--yes", "--no-require-authn", "--reason", "e2e-journeys run " + tg.runID}, extra...)
	return tg.exec(t, tg.token, t.TempDir(), 10*time.Minute, args...)
}

func releaseID(t *testing.T, res cliResult) string {
	t.Helper()
	if res.exit != 0 {
		t.Fatalf("deploy failed (exit %d): %s", res.exit, res.problem())
	}
	doc := object(t, res.stdout)
	id := str(doc, "id")
	if id == "" {
		t.Fatalf("deploy --no-wait printed no id: %s", compact(doc))
	}
	return id
}

// waitRelease polls a release until done, and fails at once when its build
// or readiness failed.
func waitRelease(t *testing.T, tg *target, id, what string, timeout time.Duration, done func(map[string]any) bool) map[string]any {
	t.Helper()
	var dep map[string]any
	eventually(t, what, timeout, 10*time.Second, func() (bool, string) {
		res := tg.run(t, time.Minute, "release", "get", id)
		if res.exit != 0 {
			return false, res.problem()
		}
		dep = object(t, res.stdout)
		if done(dep) {
			return true, ""
		}
		if str(dep, "status") == "failed" {
			t.Fatalf("release %s failed: %s", id, tail(string(res.stdout), 1500))
		}
		return false, "status " + str(dep, "status") + ", rollout " + str(dep, "rollout_state")
	})
	return dep
}

func activeFreeze(t *testing.T, tg *target, slug string) string {
	t.Helper()
	status := object(t, tg.ok(t, time.Minute, "release", "freeze", "status", "--app", slug).stdout)
	active, _ := field(status, "active").([]any)
	if len(active) != 1 {
		t.Fatalf("want one active freeze: %s", compact(status))
	}
	return str(active[0], "id")
}
