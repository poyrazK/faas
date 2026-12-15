package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
)

func TestPostgresMigrationReplayValidatesBeforeDocker(t *testing.T) {
	write, commit, replay := postgresMigrationReplayFixture(t)
	// A skipped or invalid source must never reach a Docker context.
	t.Setenv("DOCKER_HOST", "tcp://unreachable.example:2376")
	if got := replay("HEAD", 0); got.Status != "skipped" || got.Code != "no_new_migrations" || got.BaseSHA != got.HeadSHA {
		t.Fatalf("expected an exact-pair skip, got %+v", got)
	}
	write("migrations/001.sql", "CREATE TABLE different(id int);")
	commit("rewrite deployed migration")
	if got := replay("HEAD", 1); got.Status != "blocked" || got.Code != "migration_history_changed" ||
		got.File != "apps/orders/migrations/001.sql" || got.Revision != "head" {
		t.Fatalf("rewritten migration was not blocked before Docker: %+v", got)
	}
	write("migrations/001.sql", "CREATE TABLE orders(id int PRIMARY KEY);")
	write("migrations/002.sql", "ALTER TABLE orders ADD COLUMN label text;")
	commit("valid new migration")
	if got := replay("HEAD", 1, "--require-traffic-pass"); got.Status != "insufficient_evidence" ||
		got.Code != api.PostgresMigrationTrafficWorkloadRequired || got.Phase != "preflight" {
		t.Fatalf("missing base workload reached Docker: %+v", got)
	}
	if got := replay("HEAD", 1); got.Status != "blocked" || got.Code != "docker_local_required" || got.Phase != "prepare" {
		t.Fatalf("remote Docker was not rejected: %+v", got)
	}
}

func TestPostgresMigrationReplayDocker(t *testing.T) {
	if os.Getenv("TEST_POSTGRES_REPLAY_DOCKER") != "1" {
		t.Skip("requires a local Docker engine and PostgreSQL 16 image")
	}
	write, commit, replay := postgresMigrationReplayFixture(t)
	write("migrations/002.sql", "ALTER TABLE orders ADD COLUMN label text;")
	write("migrations/010.sql", "SELECT 'replay-private-literal' FROM missing_replay_table;")
	commit("invalid candidate migration")
	sqlFailure := replay("HEAD", 1)
	if sqlFailure.Status != "failed" || sqlFailure.Phase != postgresrehearsal.PhaseCandidateMigrations ||
		sqlFailure.Code != "sql_failed" || sqlFailure.SQLState != "42P01" ||
		sqlFailure.File != "apps/orders/migrations/010.sql" || sqlFailure.Revision != "head" {
		t.Fatalf("expected candidate SQL diagnostics: %+v", sqlFailure)
	}
	write("migrations/010.sql", "UPDATE orders SET label = 'new' WHERE id = 1;")
	write(postgresrehearsal.PRSmokePath, "SELECT label = 'missing' FROM orders WHERE id = 1;")
	commit("valid SQL with a failing post-migration assertion")
	smokeFailure := replay("HEAD", 1)
	if smokeFailure.Status != "failed" || smokeFailure.Phase != postgresrehearsal.PhaseCandidateSmoke ||
		smokeFailure.Code != "runtime_incompatible" || smokeFailure.BaseSmoke == nil || smokeFailure.BaseSmoke.Status != "passed" ||
		smokeFailure.HeadSmoke == nil || smokeFailure.HeadSmoke.Code != "assertion_failed" ||
		smokeFailure.File != "apps/orders/rehearsal/smoke.sql" || smokeFailure.Revision != "head" {
		t.Fatalf("expected both post-migration smoke results: %+v", smokeFailure)
	}
	write(postgresrehearsal.PRSmokePath, "SELECT label = 'new' AND NOT (SELECT rolsuper FROM pg_roles WHERE rolname = current_user) FROM orders WHERE id = 1;")
	commit("passing candidate assertion")
	// Replay reads the committed smoke query even with a dirty worktree.
	write(postgresrehearsal.PRSmokePath, "SELECT false;")
	passed := replay("HEAD", 0)
	if passed.Status != "passed" || passed.Phase != "complete" || passed.Code != "replay_passed" ||
		passed.HeadSmoke == nil || passed.HeadSmoke.Status != "passed" || passed.File != "" ||
		passed.BaseSHA != sqlFailure.BaseSHA || passed.HeadSHA == smokeFailure.HeadSHA || passed.Major != 16 {
		t.Fatalf("expected replay of committed inputs: %+v", passed)
	}
}

func TestPostgresMigrationReplayTrafficDocker(t *testing.T) {
	if os.Getenv("TEST_POSTGRES_REPLAY_DOCKER") != "1" {
		t.Skip("requires a local Docker engine and PostgreSQL 16 image")
	}
	t.Run("single_file", func(t *testing.T) {
		write, commit, replay := postgresMigrationReplayFixture(t)
		write(postgresrehearsal.PRTrafficPath, `{"read_sql":"SELECT id FROM orders","write_sql":"UPDATE orders SET id=id WHERE id=1","budget":{"max_write_extra_ms":1200}}`)
		commit("committed base workload")
		mustGit(t, ".", "tag", "-f", "replay-base")
		// The candidate config must not replace the trusted base workload.
		write(postgresrehearsal.PRTrafficPath, `{"read_sql":"SELECT id FROM wrong_workload","write_sql":"UPDATE wrong_workload SET id=1"}`)
		write("migrations/002.sql", "SELECT 1;")
		write("migrations/010.sql", "BEGIN; CREATE INDEX orders_test ON orders(id); SELECT pg_sleep(1.2); COMMIT;")
		commit("candidate with index contention")
		withoutTraffic := replay("HEAD", 0)
		if withoutTraffic.Traffic != nil || withoutTraffic.TrafficBudget != nil {
			t.Fatalf("plain replay unexpectedly ran traffic: %+v", withoutTraffic)
		}
		locked := replay("HEAD", 1, "--require-traffic-pass")
		if locked.Status != "failed" || locked.Code != api.PostgresMigrationTrafficLockTimeout || locked.Phase != "traffic_budget" ||
			locked.File != "apps/orders/migrations/010.sql" || locked.TrafficBudget == nil || locked.TrafficBudget.Operation != "write" ||
			locked.TrafficBudget.LimitMS == nil || *locked.TrafficBudget.LimitMS != api.PostgresMigrationTrafficLockBudgetMS ||
			locked.BaseSmoke == nil || locked.BaseSmoke.Status != "passed" || locked.HeadSmoke == nil || locked.HeadSmoke.Status != "passed" {
			t.Fatalf("expected attributed write timeout with both smoke checks passing: %+v", locked)
		}
		write("migrations/002.sql", "CREATE TABLE unrelated(id int); SELECT pg_sleep(0.6);")
		write("migrations/010.sql", "SELECT 1;")
		commit("candidate with overlapping traffic and no order lock")
		if got := replay("HEAD", 0, "--require-traffic-pass"); got.Status != "passed" ||
			got.Code != api.PostgresMigrationTrafficBudgetPassed || got.Traffic == nil ||
			got.Traffic.Path != "apps/orders/migrations/002.sql" {
			t.Fatalf("expected measured pass: %+v", got)
		}
		mustGit(t, ".", "checkout", "-q", "replay-base")
		write(postgresrehearsal.PRTrafficPath, `{"read_sql":"SELECT id FROM orders","write_sql":"UPDATE orders SET nonexistent=1"}`)
		commit("base with unavailable workload baseline")
		mustGit(t, ".", "tag", "-f", "replay-base")
		write("migrations/002.sql", "ALTER TABLE orders ADD COLUMN label text;")
		commit("new migration beside an unavailable workload")
		if got := replay("HEAD", 1, "--require-traffic-pass"); got.Status != "insufficient_evidence" ||
			got.Code != api.PostgresMigrationTrafficSamplesMissing || got.Traffic == nil || got.Traffic.Code != "baseline_failed" ||
			got.Traffic.During != nil || got.HeadSmoke == nil || got.HeadSmoke.Status != "passed" {
			t.Fatalf("a missing baseline masked successful SQL or passed the traffic gate: %+v", got)
		}
	})
	t.Run("all_flagged", func(t *testing.T) {
		write, commit, replay := postgresMigrationReplayFixture(t)
		write(postgresrehearsal.PRTrafficPath, `{"read_sql":"SELECT id FROM orders","write_sql":"UPDATE orders SET id=id WHERE id=1","coverage":"all_flagged"}`)
		write("migrations/001.sql", "CREATE TABLE orders(id int PRIMARY KEY); CREATE TABLE inventory(id int);")
		commit("base enables per-file coverage")
		mustGit(t, ".", "tag", "-f", "replay-base")
		write(postgresrehearsal.PRTrafficPath, `{"read_sql":"SELECT id FROM orders","write_sql":"UPDATE orders SET id=id WHERE id=1"}`)
		write("migrations/002.sql", "CREATE INDEX inventory_idx ON inventory(id); SELECT pg_sleep(0.6);")
		write("migrations/010.sql", "BEGIN; CREATE INDEX orders_test ON orders(id); SELECT pg_sleep(1.2); COMMIT;")
		commit("two flagged migrations with a later lock timeout")
		preflight := inspectPostgresMigrationPreflight(t.Context(), "", "apps/orders", "replay-base", "HEAD")
		if coverage := preflight.TrafficCoverage; coverage == nil || len(coverage.Files) != 2 ||
			coverage.Files[0].Path != "apps/orders/migrations/002.sql" || coverage.Files[1].Path != "apps/orders/migrations/010.sql" ||
			coverage.Files[0].Status != "scheduled" || coverage.Files[1].Status != "scheduled" {
			t.Fatalf("preflight did not schedule both files from the trusted base policy: %+v", coverage)
		}
		allFlagged := replay("HEAD", 1, "--require-traffic-pass")
		if coverage := allFlagged.TrafficCoverage; allFlagged.Status != "failed" ||
			allFlagged.Code != api.PostgresMigrationTrafficLockTimeout || allFlagged.File != "apps/orders/migrations/010.sql" ||
			allFlagged.TrafficBudget == nil || allFlagged.TrafficBudget.Operation != "write" ||
			allFlagged.BaseSmoke == nil || allFlagged.BaseSmoke.Status != "passed" || allFlagged.HeadSmoke == nil || allFlagged.HeadSmoke.Status != "passed" ||
			coverage == nil || len(coverage.Files) != 2 || coverage.Files[0].Status != "passed" || coverage.Files[1].Status != "failed" {
			t.Fatalf("later lock violation did not fail the local gate: %+v, coverage %+v", allFlagged, coverage)
		}
	})
	t.Run("named_workloads", func(t *testing.T) {
		write, commit, replay := postgresMigrationReplayFixture(t)
		write(postgresrehearsal.PRTrafficPath, `{"coverage":"all_flagged","workloads":[
			{"name":"checkout","read_sql":"SELECT id FROM orders","write_sql":"UPDATE orders SET id=id WHERE id=1"},
			{"name":"inventory-sync","read_sql":"SELECT id FROM inventory","write_sql":"UPDATE inventory SET id=id WHERE id=1"}
		]}`)
		write("migrations/001.sql", "CREATE TABLE orders(id int PRIMARY KEY); CREATE TABLE inventory(id int PRIMARY KEY);")
		write(postgresrehearsal.PRFixturePath, "INSERT INTO orders VALUES (1); INSERT INTO inventory VALUES (1);")
		commit("named base cases")
		mustGit(t, ".", "tag", "-f", "replay-base")
		write("migrations/002.sql", "BEGIN; CREATE INDEX inventory_idx ON inventory(id); SELECT pg_sleep(1.2); COMMIT;")
		commit("candidate locks inventory writes")
		preflight := inspectPostgresMigrationPreflight(t.Context(), "", "apps/orders", "replay-base", "HEAD")
		if cases := preflight.TrafficWorkloads; len(cases) != 2 || cases[1].Name != "inventory-sync" ||
			cases[1].TrafficCoverage == nil || cases[1].TrafficCoverage.Files[0].Path != "apps/orders/migrations/002.sql" {
			t.Fatalf("preflight did not show named probe schedule: %+v", preflight)
		}
		all := replay("HEAD", 1, "--require-traffic-pass")
		if cases := all.TrafficWorkloads; len(cases) != 2 || cases[0].Status != "passed" || cases[1].Status != "failed" ||
			all.TrafficBudget == nil || all.TrafficBudget.Workload != "inventory-sync" || all.Code != api.PostgresMigrationTrafficLockTimeout {
			t.Fatalf("named case did not fail the aggregate replay: %+v, cases %+v", all, cases)
		}
		target := replay("HEAD", 1, "--workload", "inventory-sync")
		if cases := target.TrafficWorkloads; len(cases) != 1 || cases[0].Name != "inventory-sync" ||
			target.Code != api.PostgresMigrationTrafficLockTimeout || target.File != "apps/orders/migrations/002.sql" {
			t.Fatalf("case-specific replay did not reproduce the lock timeout: %+v", target)
		}
		if unknown := replay("HEAD", 1, "--workload", "unknown"); unknown.Code != "traffic_workload_not_found" || unknown.Phase != "preflight" {
			t.Fatalf("unknown workload should block before Docker: %+v", unknown)
		}
	})
}

func postgresMigrationReplayFixture(t *testing.T) (func(string, string), func(string), func(string, int, ...string) postgresMigrationReplayReport) {
	t.Helper()
	repo := initTestRepo(t)
	t.Chdir(repo)
	const root = "apps/orders"
	write := func(relative, content string) {
		t.Helper()
		file := filepath.Join(repo, root, relative)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(message string) {
		t.Helper()
		mustGit(t, repo, "add", "--", root)
		mustGit(t, repo, "commit", "-qm", message)
	}
	write(postgresrehearsal.PRConfigPath, `{"source_database_id":"3226f622-5923-4b47-b5f6-b1a645274070"}`)
	write("migrations/001.sql", "CREATE TABLE orders(id int PRIMARY KEY);")
	write(postgresrehearsal.PRFixturePath, "INSERT INTO orders VALUES (1);")
	write(postgresrehearsal.PRSmokePath, "SELECT count(*) = 1 FROM orders;")
	commit("deployed base")
	mustGit(t, repo, "tag", "replay-base")
	replay := func(head string, wantExit int, flags ...string) postgresMigrationReplayReport {
		t.Helper()
		exit, output := runPostgresInitTestCLI(t, append([]string{"replay", "--root", root, "--base-ref", "replay-base", "--head-ref", head, "--major", "16"}, flags...)...)
		var report postgresMigrationReplayReport
		if err := json.Unmarshal(output, &report); err != nil || exit != wantExit || report.Cleanup != nil || report.NextAction == "" {
			t.Fatalf("replay exit %d, want %d: %s (%v)", exit, wantExit, output, err)
		}
		if bytes.Contains(output, []byte("replay-private-literal")) ||
			bytes.Contains(output, []byte("3226f622-5923-4b47-b5f6-b1a645274070")) {
			t.Fatalf("replay leaked committed SQL or source database ID: %s", output)
		}
		return report
	}
	return write, commit, replay
}
