package journeys

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestEnvironmentPromotion runs a project through staging and production
// (docs/project-environments.md, docs/environment-promotion.md):
//   - staging is copied from production with its own variables and, where the
//     plan holds a second database, its own copy of the rows;
//   - a release to staging leaves production alone;
//   - a promotion puts staging's build live in production, which keeps its
//     own variables and rows;
//   - a promotion that would skip a release command is refused until that is
//     accepted, and a rollback brings the release before it back;
//   - an API key cannot remove an environment's protection;
//   - deleting staging names the database copy it destroys and leaves
//     production serving, also from a fresh boot.
//
// Production is protected, and only a signed-in person can promote into a
// protected environment. A run with an API key checks that refusal and then
// promotes into an unprotected copy of production, "live", instead.
//
// On a plan with one database (Hobby) it runs without one.
func TestEnvironmentPromotion(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	hidden := hiddenCapabilities(t, tg)
	for _, id := range []string{"environments", "environment-promotions"} {
		skipHidden(t, hidden, id)
	}
	project := tg.slug("envprom")
	j := &postgresJourney{tg: tg, bindings: map[string]string{}}
	j.app, j.db = tg.app(t, "envnotes"), tg.slug("envprom-pg")
	// Cleanups run last-registered first: the environments go before the
	// project, the project's binding before the database.
	t.Cleanup(func() { j.purge(t, j.db) })
	t.Cleanup(func() {
		if tg.keep && t.Failed() {
			return
		}
		j.detach(t, j.db)
	})
	t.Cleanup(func() {
		if tg.keep && t.Failed() {
			return
		}
		for _, environment := range []string{"staging", "live"} {
			tg.run(t, 2*time.Minute, "environment", "delete", project, environment, "--yes")
		}
		res := tg.run(t, 2*time.Minute, "project", "delete", project, "--yes")
		if res.exit != 0 && !strings.Contains(res.problem(), "not_found") {
			t.Logf("warning: cleanup could not delete project %s (%s)", project, res.problem())
		}
	})
	production := tg.appURL(j.app)
	// target is the environment staging is promoted to; an API key gets its own.
	target, targetURL, databases := "production", production, 2
	if !tg.useLogin {
		target, databases = "live", 3
	}
	j.base = production
	stagingNotes := *j
	expect := func(t *testing.T, base, version, setting string) {
		t.Helper()
		eventually(t, "GET / serves "+version, 3*time.Minute, 2*time.Second, func() (bool, string) {
			r := get(base + "/")
			if r.err != nil || r.status != 200 {
				return false, r.String()
			}
			doc := jsonBody(t, r)
			return str(doc, "version") == version && str(doc, "setting") == setting, compact(doc)
		})
	}
	// deploy sends one version of the service to an environment; release is
	// its release command, if any.
	deploy := func(t *testing.T, environment, version, release string) cliResult {
		t.Helper()
		dir := t.TempDir()
		src := filepath.Join(dir, "notes")
		if err := os.Rename(postgresProbeSource(t, ""), src); err != nil {
			t.Fatalf("stage the probe: %v", err)
		}
		files := map[string]string{
			filepath.Join(src, "version.txt"):  version + "\n",
			filepath.Join(dir, "compose.yaml"): "services:\n  " + j.app + ":\n    build: ./notes\n    ports: [\"8080:8080\"]\n",
		}
		if release != "" {
			files[filepath.Join(src, "Procfile")] = "web: node server.js\nrelease: " + release + "\n"
		}
		for name, body := range files {
			if err := os.WriteFile(name, []byte(body), 0o644); err != nil {
				t.Fatalf("write %s: %v", name, err)
			}
		}
		tg.deploySlots <- struct{}{}
		defer func() { <-tg.deploySlots }()
		args := []string{"deploy", "--project", "--project-slug", project, "--path", dir,
			"--wait", "--timeout", deployLimit.String(), "--yes"}
		if environment != "production" {
			args = append(args, "--env", environment)
		}
		return tg.exec(t, tg.token, t.TempDir(), deployLimit+5*time.Minute, args...)
	}
	mustDeploy := func(t *testing.T, environment, version, release string) {
		t.Helper()
		if res := deploy(t, environment, version, release); res.exit != 0 {
			t.Fatalf("deploy %s to %s failed (exit %d): %s\noutput: %s", version, environment, res.exit,
				tg.redact(res.problem()), tg.redact(tail(string(res.stdout), 2000)))
		}
	}
	// preview reads the plan of a promotion from staging to the target.
	preview := func(t *testing.T) map[string]any {
		t.Helper()
		return object(t, tg.ok(t, time.Minute, "environment", "preview", project, "--from", "staging", "--to", target).stdout)
	}
	changeKind := func(plan map[string]any) string {
		changes := asSlice(field(plan, "changes"))
		if len(changes) != 1 {
			return ""
		}
		return str(changes[0], "kind")
	}
	// awaitPromotable waits for the target's rollout to end: a promotion is
	// blocked while it shares traffic between two releases.
	awaitPromotable := func(t *testing.T) {
		t.Helper()
		eventually(t, "staging can be promoted", 15*time.Minute, 10*time.Second, func() (bool, string) {
			plan := preview(t)
			return field(plan, "can_promote") == true, compact(field(plan, "blocking_reasons"))
		})
	}
	promote := func(t *testing.T, extra ...string) string {
		t.Helper()
		args := append([]string{"environment", "promote", project, "--from", "staging", "--to", target, "--yes", "--wait"}, extra...)
		doc := object(t, tg.ok(t, 12*time.Minute, args...).stdout)
		id := str(doc, "promotion.promotion_id")
		if field(doc, "succeeded") != true || id == "" {
			t.Fatalf("promotion did not succeed: %s", compact(doc))
		}
		return id
	}
	s := newStory(t)

	s.step("deploy_production", func(t *testing.T) {
		mustDeploy(t, "production", "v1", "")
		tg.ok(t, time.Minute, "app", j.app, "--no-require-authn")
		tg.ok(t, time.Minute, "environment", "env", "set", project, "production", "JOURNEY_SETTING=production", "--plain")
		// A running instance keeps the variables it booted with.
		tg.ok(t, 12*time.Minute, "app", j.app, "restart", "--fresh", "--wait", "--timeout", "10m")
		expect(t, production, "v1", "production")
	})

	withData := !hidden["managed-postgres"] && !hidden["release-commands"]
	if withData {
		s.step("postgres_available", func(t *testing.T) {
			j.available(t)
			// Production's database and a copy for every other environment.
			withData = j.databaseLimit >= databases
		})
	}
	var lastWrite time.Time
	if withData {
		s.step("create_database", func(t *testing.T) {
			tg.ok(t, time.Minute, "postgres", "create", j.db, "--region", j.region)
			j.waitReady(t, j.db)
			j.attach(t, j.db, "DATABASE_URL")
			// The table comes from a release command over a migration
			// binding, as docs/postgres.md tells customers.
			migration := j.bind(t, j.db, "MIGRATION_DATABASE_URL", "--access", "migration")
			mustDeploy(t, "production", "v1", "node server.js migrate create")
			j.unbind(t, j.db, migration)
			j.write(t, "DATABASE_URL", "production-row")
			lastWrite = time.Now()
		})
	}

	var staging string
	s.step("copy_production_to_staging", func(t *testing.T) {
		if !lastWrite.IsZero() {
			// The copy holds rows a moment old, as a branch's does.
			time.Sleep(time.Until(lastWrite.Add(environmentBranchPointLag + time.Second)))
		}
		doc := object(t, tg.ok(t, 2*time.Minute, "environment", "create", project, "staging", "--from", "production").stdout)
		if str(doc, "cloned_from") != "production" || field(doc, "clone.configuration_copied") != true {
			t.Fatalf("staging is no copy of production: %s", compact(doc))
		}
		if shared := compact(field(doc, "clone.shared_resources")); strings.Contains(shared, "managed_postgres_data") {
			t.Fatalf("staging shares production's rows: %s", compact(doc))
		}
		if withData && num(doc, "clone.bindings_copied") != 1 {
			t.Fatalf("staging has no database binding of its own: %s", compact(doc))
		}
		tg.ok(t, time.Minute, "environment", "env", "set", project, "staging", "JOURNEY_SETTING=staging", "--plain")
	})

	s.step("release_to_staging", func(t *testing.T) {
		mustDeploy(t, "staging", "v2", "")
		doc := object(t, tg.ok(t, time.Minute, "environment", "get", project, "staging").stdout)
		workloads := asSlice(field(doc, "workloads"))
		if len(workloads) != 1 {
			t.Fatalf("staging = %s; want the one service", compact(doc))
		}
		staging = strings.TrimSuffix(str(workloads[0], "url"), "/")
		if staging == "" || staging == production {
			t.Fatalf("staging's url = %q; want its own address", staging)
		}
		stagingNotes.base = staging
		expect(t, staging, "v2", "staging")
		expect(t, production, "v1", "production")
	})

	if withData {
		s.check("staging_has_its_own_rows", func(t *testing.T) {
			stagingNotes.expectRows(t, "DATABASE_URL", "production-row")
			stagingNotes.write(t, "DATABASE_URL", "staging-row")
			stagingNotes.expectRows(t, "DATABASE_URL", "production-row", "staging-row")
			j.expectRows(t, "DATABASE_URL", "production-row")
		})
	}

	if target != "production" {
		s.step("api_key_cannot_promote_to_production", func(t *testing.T) {
			res := tg.run(t, time.Minute, "environment", "promote", project, "--from", "staging", "--to", "production", "--yes", "--wait")
			if res.exit == 0 || res.problemCode() != "insufficient_scope" {
				t.Fatalf("an API key promoted to a protected environment: exit %d, %s", res.exit, res.problem())
			}
			expect(t, production, "v1", "production")
		})
		s.check("api_key_asks_a_person_to_approve", func(t *testing.T) {
			res := tg.run(t, 3*time.Minute, "--wait-for-approval", "environment", "promote", project,
				"--from", "staging", "--to", "production", "--yes", "--wait", "--approval-timeout", "1m")
			if stderr := string(res.stderr); res.exit == 0 || !strings.Contains(stderr, "https://") || !strings.Contains(stderr, "nobody approved") {
				t.Fatalf("a review nobody answered: exit %d, %s; want its link, then a refusal", res.exit, tg.redact(tail(stderr, 1500)))
			}
			expect(t, production, "v1", "production")
		})
		s.step("copy_production_to_live", func(t *testing.T) {
			tg.ok(t, 2*time.Minute, "environment", "create", project, target, "--from", "production")
			tg.ok(t, time.Minute, "environment", "env", "set", project, target, "JOURNEY_SETTING="+target, "--plain")
			mustDeploy(t, target, "v1", "")
			doc := object(t, tg.ok(t, time.Minute, "environment", "get", project, target).stdout)
			if workloads := asSlice(field(doc, "workloads")); len(workloads) == 1 {
				targetURL = strings.TrimSuffix(str(workloads[0], "url"), "/")
			}
			if targetURL == "" || targetURL == production || targetURL == staging {
				t.Fatalf("%s = %s; want its own address", target, compact(doc))
			}
			expect(t, targetURL, "v1", target)
		})
	}

	s.step("promote", func(t *testing.T) {
		awaitPromotable(t)
		if kind := changeKind(preview(t)); kind == "unchanged" || kind == "" {
			t.Fatalf("the plan changes nothing: %s", compact(preview(t)))
		}
		promote(t)
		expect(t, targetURL, "v2", target)
		// The same build, not a new one.
		if plan := preview(t); changeKind(plan) != "unchanged" {
			t.Fatalf("%s does not run staging's build after the promotion: %s", target, compact(plan))
		}
		if withData {
			j.expectRows(t, "DATABASE_URL", "production-row")
		}
	})

	var second string
	s.step("skipped_release_command", func(t *testing.T) {
		// Only a target that runs release commands can hold one back.
		if hidden["release-commands"] {
			t.Skip("release commands are not released to this account")
		}
		res := deploy(t, "staging", "v3", "node --version")
		if res.exit != 0 && releasePhaseRefused(res) {
			t.Skipf("release commands are off on this target: %s", tg.redact(tail(res.problem(), 300)))
		}
		if res.exit != 0 {
			t.Fatalf("deploy v3 to staging failed (exit %d): %s", res.exit, tg.redact(res.problem()))
		}
		awaitPromotable(t)
		if skipped := asSlice(field(preview(t), "skipped_release_commands")); !slices.Contains(skipped, any(j.app)) {
			t.Fatalf("the plan does not name the service whose release command it skips: %v", skipped)
		}
		res = tg.run(t, time.Minute, "environment", "promote", project, "--from", "staging", "--to", target, "--yes", "--wait")
		if res.exit == 0 || !strings.Contains(res.problem(), "--skip-release-command") {
			t.Fatalf("promotion that skips a release command: exit %d, %s; want a refusal", res.exit, res.problem())
		}
		expect(t, targetURL, "v2", target)
		second = promote(t, "--skip-release-command")
		expect(t, targetURL, "v3", target)
	})

	s.step("roll_back", func(t *testing.T) {
		if second == "" {
			t.Skip("no second promotion ran")
		}
		doc := object(t, tg.ok(t, 3*time.Minute, "environment", "rollback", project, second, "--to", target, "--yes").stdout)
		if str(doc, "rollback_status") != "rolled_back" {
			t.Fatalf("rollback ended %s", compact(doc))
		}
		expect(t, targetURL, "v2", target)
		history := string(tg.ok(t, time.Minute, "environment", "history", project, target).stdout)
		if !strings.Contains(history, second) || !strings.Contains(history, "rolled_back") {
			t.Fatalf("history does not show the rollback of %s: %s", second, tail(history, 1500))
		}
	})

	s.check("api_key_cannot_unprotect", func(t *testing.T) {
		// Production is protected from the start. A second protected
		// environment could not be cleaned up by a run that uses an API key.
		key := tg.scopedKey(t, "envprom-ci", "deploy:write", "apps:read")
		if res := tg.runAs(t, key, time.Minute, "environment", "unprotect", project, "production"); res.exit == 0 || res.problemCode() != "insufficient_scope" {
			t.Fatalf("a deploy:write key unprotected an environment: exit %d, %s", res.exit, res.problem())
		}
		if doc := object(t, tg.ok(t, time.Minute, "environment", "get", project, "production").stdout); field(doc, "protected") != true {
			t.Fatalf("the environment lost its protection: %s", compact(doc))
		}
	})

	s.step("delete_staging", func(t *testing.T) {
		res := tg.run(t, time.Minute, "environment", "delete", project, "staging")
		plan := object(t, res.stdout)
		if res.exit != 1 || field(plan, "deleted") != false || len(asSlice(field(plan, "would_remove"))) != 1 {
			t.Fatalf("delete without --yes: exit %d, %s %s", res.exit, compact(plan), res.problem())
		}
		if copies := asSlice(field(plan, "would_delete_data.databases")); withData && len(copies) != 1 {
			t.Fatalf("the plan does not name staging's database copy: %s", compact(plan))
		}
		tg.ok(t, 2*time.Minute, "environment", "delete", project, "staging", "--yes")
		eventually(t, "staging stops serving", 2*time.Minute, 3*time.Second, func() (bool, string) {
			r := get(staging + "/")
			return r.status != 200, r.String()
		})
	})

	// The target runs the build staging made, so it must outlive staging.
	s.step("production_unchanged", func(t *testing.T) {
		tg.ok(t, 12*time.Minute, "app", j.app, "restart", "--fresh", "--wait", "--timeout", "10m")
		expect(t, targetURL, "v2", target)
		if target != "production" {
			expect(t, production, "v1", "production")
		}
		if withData {
			j.expectRows(t, "DATABASE_URL", "production-row")
		}
	})
}
