package journeys

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestMigrationCheck deploys an app with a release command and SQL migrations
// (ADR-20261227090000). The release command does not run them: the check reads
// files and needs no database.
func TestMigrationCheck(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	hidden := hiddenCapabilities(t, tg)
	skipHidden(t, hidden, "migration-check")
	skipHidden(t, hidden, "release-commands")
	slug := tg.app(t, "sqlcheck")
	s := newStory(t)
	source := func(t *testing.T, migrations ...string) string {
		t.Helper()
		dir := probeSource(t, "v1")
		files := map[string]string{"Procfile": "web: node server.js\nrelease: node --version\n"}
		for i, sql := range migrations {
			files[filepath.Join("migrations", string(rune('1'+i))+".sql")] = sql
		}
		if err := os.Mkdir(filepath.Join(dir, "migrations"), 0o755); err != nil {
			t.Fatal(err)
		}
		for name, body := range files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	check := func(t *testing.T, revision string) map[string]any {
		t.Helper()
		return object(t, tg.ok(t, time.Minute, "release", "migrations", revision, "--app", slug).stdout)
	}
	const table, dropped = "CREATE TABLE users (id int, email text);\n", "ALTER TABLE users DROP COLUMN email;\n"

	if !s.step("first_release_has_no_risks", func(t *testing.T) {
		tg.deploy(t, slug, "--path", source(t, table))
		if got := check(t, "v1"); str(got, "status") != "first_release" {
			t.Fatalf("check of the first release: %s", compact(got))
		}
	}) {
		return
	}
	s.step("new_migration_is_reported", func(t *testing.T) {
		tg.deploy(t, slug, "--path", source(t, table, dropped), "--rollout", "immediate")
		got := check(t, "v2")
		risks := items(got, "risks")
		if str(got, "status") != "risky" || len(risks) != 1 || str(risks[0], "code") != "column_dropped" || str(risks[0], "path") != "migrations/2.sql" {
			t.Fatalf("check of the second release: %s", compact(got))
		}
	})
	s.step("blocked_deploy_leaves_the_release_serving", func(t *testing.T) {
		tg.ok(t, time.Minute, "app", "update", slug, "--migration-check", "block")
		res := tg.run(t, 5*time.Minute, "deploy", "--name", slug, "--path", source(t, table, dropped, "DROP TABLE users;\n"), "--yes", "--wait")
		if res.exit == 0 || res.problemCode() != "migration_risks_found" {
			t.Fatalf("deploy: exit %d, %s; want migration_risks_found", res.exit, res.problem())
		}
		if left := tg.run(t, time.Minute, "release", "migrations", "v3", "--app", slug); left.exit == 0 {
			t.Fatalf("the refused deploy left a release: %s", tail(string(left.stdout), 800))
		}
	})
	s.step("accepted_deploy_goes_on", func(t *testing.T) {
		tg.deploy(t, slug, "--path", source(t, table, dropped, "DROP TABLE users;\n"), "--rollout", "immediate", "--accept-migration-risks")
		if got := check(t, "v3"); str(got, "status") != "risky" || got["accepted"] != true {
			t.Fatalf("check of the accepted release: %s", compact(got))
		}
	})
}
