// adr: 20261205144951
package journeys

import (
	"strings"
	"testing"
	"time"
)

// TestSecretRotation covers rotation hygiene (ADR-20261205144951): a group
// key set with --rotate-every gets a policy, the audit reports it with its
// due date and never its value, the policy outlives a re-set of the value,
// and clearing it takes the key out of the report. It sets no owner default,
// which would cover every other journey's keys.
func TestSecretRotation(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	probe := tg.run(t, time.Minute, "secrets", "rotation", "list")
	if msg := strings.ToLower(probe.problem()); probe.exit != 0 && (strings.Contains(msg, "unknown") || probe.problemCode() == "not_found") {
		t.Skip("this CLI or server has no secret rotation policies (a release before ADR-20261205144951)")
	}
	group := tg.slug("rot")
	const key = "E2E_ROTATION_KEY"
	value := randomHex(t, 32)
	tg.addSensitive(value)
	t.Cleanup(func() {
		if tg.keep && t.Failed() {
			return
		}
		if res := tg.run(t, time.Minute, "secret-group", "delete", group, "--yes"); res.exit != 0 && res.problemCode() != "not_found" {
			t.Logf("warning: cleanup secret-group delete %s: %s", group, tg.redact(res.problem()))
		}
	})
	reportItem := func(t *testing.T) map[string]any {
		t.Helper()
		res := tg.ok(t, time.Minute, "secrets", "audit", "--json")
		if strings.Contains(string(res.stdout), value) {
			t.Fatal("secrets audit printed a value")
		}
		items, _ := object(t, res.stdout)["items"].([]any)
		for _, item := range items {
			if str(item, "group") == group && str(item, "key") == key {
				m, _ := item.(map[string]any)
				return m
			}
		}
		return nil
	}
	s := newStory(t)

	if !s.step("set_with_rotate_every", func(t *testing.T) {
		tg.ok(t, time.Minute, "secret-group", "create", group)
		if res := tg.execStdin(t, key+"="+value+"\n", time.Minute, "secret-group", "set", group, "--from-stdin", "--rotate-every", "30d"); res.exit != 0 {
			t.Fatalf("secret-group set --rotate-every = exit %d, %s", res.exit, tg.redact(res.problem()))
		}
	}) {
		return
	}
	s.check("policy_listed", func(t *testing.T) {
		doc := object(t, tg.ok(t, time.Minute, "secrets", "rotation", "list", "--json").stdout)
		policies, _ := doc["policies"].([]any)
		for _, p := range policies {
			if str(p, "group") == group && str(p, "key") == key && num(p, "every_days") == 30 {
				return
			}
		}
		t.Errorf("rotation list has no 30-day policy for %s %s: %s", group, key, tail(compact(doc), 400))
	})
	s.check("audit_reports_due_date", func(t *testing.T) {
		item := reportItem(t)
		if item == nil {
			t.Fatalf("secrets audit does not report %s %s", group, key)
		}
		due, err := time.Parse(time.RFC3339, str(item, "due_at"))
		if err != nil || str(item, "status") != "ok" || str(item, "policy_source") != "key" || num(item, "every_days") != 30 {
			t.Fatalf("report item = %s", compact(item))
		}
		if want := time.Now().Add(30 * 24 * time.Hour); due.Before(want.Add(-time.Hour)) || due.After(want.Add(time.Hour)) {
			t.Errorf("due_at %s, want about %s", due, want.UTC().Format(time.RFC3339))
		}
	})
	s.check("fail_on_stale_passes_when_nothing_overdue_here", func(t *testing.T) {
		// Other keys of the journey account may be overdue; only check that
		// the flag runs and reports from policies.
		res := tg.run(t, time.Minute, "secrets", "audit", "--fail-on-stale")
		if res.exit != 0 && !strings.Contains(strings.ToLower(res.problem()), "overdue") {
			t.Errorf("secrets audit --fail-on-stale = exit %d, %s", res.exit, tg.redact(res.problem()))
		}
	})
	s.check("policy_outlives_reset", func(t *testing.T) {
		if res := tg.execStdin(t, key+"="+value+"\n", time.Minute, "secret-group", "set", group, "--from-stdin"); res.exit != 0 {
			t.Fatalf("secret-group set again = exit %d, %s", res.exit, tg.redact(res.problem()))
		}
		if item := reportItem(t); item == nil || num(item, "every_days") != 30 {
			t.Errorf("after setting the same value again the policy is gone: %v", item)
		}
	})
	s.check("clear_removes_from_report", func(t *testing.T) {
		tg.ok(t, time.Minute, "secrets", "rotation", "clear", key, "--group", group)
		if item := reportItem(t); item != nil {
			t.Errorf("cleared policy still reported: %s", compact(item))
		}
	})
}
