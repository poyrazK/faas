package journeys

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestFlagsFreePlan is a Free customer using Gregale Flags
// (ADR-20261210122852 §2): flags, rules, rollouts, inspect and edge routing
// work, and what needs events (an experiment, an ingest key, a saved insight)
// is refused with 402 plan_feature_gated before anything is created. It runs
// only on a Free account (the free-plan-journeys fixture) and skips on any
// other plan or while Flags are off for the account.
func TestFlagsFreePlan(t *testing.T) {
	tg := needs(t, tierFull, true)
	if plan := str(object(t, tg.ok(t, time.Minute, "whoami").stdout), "plan"); plan != "free" {
		t.Skipf("the account is on %s; this journey needs a Free account", plan)
	}
	project := tg.slug("flags-free")
	if res := tg.run(t, time.Minute, "flag", "list", "--project", project); res.exit != 0 && strings.Contains(res.problem(), "Flags unavailable") {
		t.Skip("Flags are off for this account on this target (customer_flags)")
	}
	web := tg.app(t, "flfree")
	t.Cleanup(func() {
		if tg.keep && t.Failed() {
			return
		}
		res := tg.run(t, 2*time.Minute, "project", "delete", project, "--yes")
		if res.exit != 0 && !strings.Contains(res.problem(), "not_found") {
			t.Logf("warning: cleanup could not delete project %s (%s)", project, res.problem())
		}
	})
	s := newStory(t)

	if !s.step("deploy_project", func(t *testing.T) {
		dir := flagsWebSource(t, tg.api)
		compose := "services:\n  " + web + ":\n    build: ./web\n    ports: [\"8080:8080\"]\n"
		if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose), 0o644); err != nil {
			t.Fatalf("write compose.yaml: %v", err)
		}
		tg.deploySlots <- struct{}{}
		defer func() { <-tg.deploySlots }()
		res := tg.exec(t, tg.token, t.TempDir(), deployLimit+5*time.Minute, "deploy", "--project",
			"--project-slug", project, "--path", dir, "--wait", "--timeout", deployLimit.String(), "--yes")
		if res.exit != 0 {
			t.Fatalf("project deploy failed (exit %d): %s\noutput: %s", res.exit, tg.redact(res.problem()),
				tg.redact(tail(string(res.stdout), 2000)))
		}
	}) {
		return
	}

	var ruleID string
	if !s.step("flags_rules_rollout_inspect", func(t *testing.T) {
		tg.ok(t, time.Minute, "flag", "create", "checkout", "--variants", "legacy,new", "--owner", "e2e-journeys", "--project", project)
		tg.ok(t, time.Minute, "flag", "rollout", "set", "checkout", "50", "--project", project)
		tg.ok(t, time.Minute, "flag", "create", "journey-plan", "--project", project)
		tg.ok(t, time.Minute, "flag", "rule", "create", "journey-plan", "--id", "pro", "--attr", "plan=pro", "--project", project)
		// Without a customer id, inspect explains the decision from the
		// current configuration as customer_missing.
		res := tg.ok(t, time.Minute, "flag", "inspect", "--project", project, "--key", "journey-plan", "--attr", "plan=pro")
		if doc := object(t, res.stdout); num(doc, "config_version") < 1 || str(doc, "reason") != "customer_missing" {
			t.Fatalf("inspect on Free: %s", compact(doc))
		}
		doc := object(t, tg.ok(t, time.Minute, "flag", "get", "--project", project).stdout)
		flags, _ := field(doc, "flags").([]any)
		for _, f := range flags {
			if str(f, "key") == "checkout" {
				if rules, _ := field(f, "rules").([]any); len(rules) > 0 {
					ruleID = str(rules[0], "id")
				}
			}
		}
		if ruleID == "" {
			t.Fatalf("checkout has no rollout rule: %s", compact(doc))
		}
	}) {
		return
	}

	// Free registers flag customers within its lifetime caps (10 tenants,
	// 10 keys, 50 consumers; ADR-20261210122852 amendment 3). The tenant's
	// fixed external ref makes reruns reuse one tenant; each run adds one
	// consumer and one key on its own app, which go with the app.
	s.check("register_customer", func(t *testing.T) {
		tenant := str(object(t, tg.ok(t, time.Minute, "api", "tenant", "add", "--external-ref", "e2ej-flags-free-customer", "--name", "E2E flags Free customer").stdout), "id")
		consumer := str(object(t, tg.ok(t, time.Minute, "api", "consumer", "create", web, "--external-ref", "e2ej-flags-free-customer", "--name", "E2E flags Free customer").stdout), "id")
		if tenant == "" || consumer == "" {
			t.Fatalf("register on Free: tenant %q consumer %q", tenant, consumer)
		}
		tg.ok(t, time.Minute, "api", "tenant", "consumer", "link", "--id", tenant, "--consumer-id", consumer)
		out := tg.ok(t, time.Minute, "api", "consumer", "key", "create", web, consumer, "--name", tg.slug("flags-free-key"), "--scopes", "read")
		key := consumerKeyRe.FindString(string(out.stdout))
		if key == "" {
			t.Fatal("consumer key create on Free printed no ck_ key")
		}
		tg.addSensitive(key)
		res := tg.ok(t, time.Minute, "flag", "inspect", "--project", project, "--key", "checkout", "--customer-id", tenant)
		if doc := object(t, res.stdout); str(doc, "reason") == "customer_missing" || str(doc, "reason") == "" {
			t.Fatalf("inspect for a registered Free customer: %s", compact(doc))
		}
	})

	s.check("edge_routing", func(t *testing.T) {
		tg.ok(t, time.Minute, "flag", "edge", "set", "checkout", "--path", "/page", "--variant", "new", "--rewrite", "/page-b", "--project", project)
		tg.ok(t, time.Minute, "flag", "edge", "delete", "checkout", "--project", project)
	})

	refused := func(t *testing.T, what string, args ...string) {
		t.Helper()
		res := tg.run(t, time.Minute, append(args, "--project", project)...)
		if res.exit == 0 {
			t.Fatalf("%s was created on Free: %s", what, tail(string(res.stdout), 500))
		}
		if res.problemCode() != "plan_feature_gated" {
			t.Fatalf("%s on Free = %s, want plan_feature_gated", what, tg.redact(res.problem()))
		}
	}
	s.check("experiment_refused", func(t *testing.T) {
		refused(t, "an experiment", "flag", "experiment", "create", "checkout-exp", "--flag", "checkout", "--rule", ruleID,
			"--control", "legacy", "--metric", "order_completed", "--no-guardrails")
	})
	s.check("ingest_key_refused", func(t *testing.T) {
		refused(t, "an ingest key", "insight", "key", "create", "backend")
	})
	s.check("saved_insight_refused", func(t *testing.T) {
		refused(t, "a saved insight", "insight", "saved", "create", "orders", "--kind", "events", "--event", "order_completed", "--days", "1")
	})
}
