package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
)

func TestPostgresMigrationPreflightLocalCommits(t *testing.T) {
	repo := initTestRepo(t)
	const root = "apps/checkout"
	write := func(name, content string) {
		t.Helper()
		dest := filepath.Join(repo, root, name)
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dest, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(message string) {
		t.Helper()
		mustGit(t, repo, "add", "-f", "--", root)
		mustGit(t, repo, "commit", "-qm", message)
	}
	write("migrations/001.sql", "CREATE TABLE orders (id int);")
	write(postgresrehearsal.PRFixturePath, "INSERT INTO orders VALUES (1);")
	write(postgresrehearsal.PRSmokePath, "SELECT count(*) = 1 FROM orders;")
	commit("base schema before opt-in")
	mustGit(t, repo, "tag", "before-opt-in")

	write(postgresrehearsal.PRConfigPath, `{"source_database_id":"3226f622-5923-4b47-b5f6-b1a645274070"}`)
	commit("opt in")
	mustGit(t, repo, "update-ref", "refs/remotes/origin/main", "HEAD")
	base, err := runGitCmd(repo, "rev-parse", "origin/main")
	if err != nil {
		t.Fatal(err)
	}

	// The hosted rehearsal and preflight use the base's config and fixture.
	write(postgresrehearsal.PRConfigPath, "invalid candidate config")
	write(postgresrehearsal.PRFixturePath, "")
	write("migrations/002.sql", "ALTER TABLE orders ADD COLUMN note text;")
	commit("append migration")
	mustGit(t, repo, "tag", "candidate")
	head, err := runGitCmd(repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	write("migrations/001.sql", "uncommitted change")
	mustGit(t, repo, "config", "tar.tar.gz.command", "false")

	t.Setenv("FAAS_TOKEN", "")
	t.Setenv("FAAS_API", "http://127.0.0.1:1")
	t.Chdir(filepath.Join(repo, root))
	var output bytes.Buffer
	previous := osStdout
	osStdout = &output
	t.Cleanup(func() { osStdout = previous })
	preflight := func(base, head, root string, wantExit int) postgresMigrationPreflightReport {
		t.Helper()
		output.Reset()
		args := []string{"--json", "postgres", "migration", "preflight", "--app", "checkout", "--root", root, "--base-ref", base}
		if head != "" {
			args = append(args, "--head-ref", head)
		}
		if exit := run(args); exit != wantExit {
			t.Fatalf("exit=%d, want %d: %s", exit, wantExit, &output)
		}
		var report postgresMigrationPreflightReport
		if err := json.Unmarshal(output.Bytes(), &report); err != nil {
			t.Fatalf("unexpected report %q: %v", output.String(), err)
		}
		if strings.Contains(output.String(), "ALTER TABLE") || strings.Contains(output.String(), "3226f622") {
			t.Fatalf("preflight leaked SQL or the database ID: %s", &output)
		}
		return report
	}

	report := preflight("origin/main", "", root, 0)
	if report.Status != "ready" || report.App != "checkout" || report.Root != root ||
		report.BaseSHA != strings.TrimSpace(base) || report.HeadSHA != strings.TrimSpace(head) ||
		report.BaseMigrations != 1 || report.NewMigrations != 1 || report.Findings == nil || len(report.Findings) != 0 ||
		report.LockRisks == nil || len(report.LockRisks) != 0 {
		t.Fatalf("unexpected ready report: %+v", report)
	}
	for _, tt := range []struct {
		base, head, root, status, code, path, revision string
		exit                                           int
	}{
		{"origin/main", "origin/main", root, "skipped", "no_new_migrations", root + "/migrations", "head", 0},
		{"before-opt-in", "candidate", root, "skipped", "repository_not_opted_in", root + "/" + postgresrehearsal.PRConfigPath, "base", 0},
		{"origin/main", "unknown-head", root, "blocked", "local_ref_unavailable", "", "head", 1},
		{"origin/main", "candidate", "apps/missing", "blocked", "app_root_missing", "apps/missing", "base", 1},
	} {
		report := preflight(tt.base, tt.head, tt.root, tt.exit)
		if report.Status != tt.status || len(report.Findings) != 1 || report.Findings[0].Code != tt.code ||
			report.Findings[0].Path != tt.path || report.Findings[0].Revision != tt.revision || report.Findings[0].NextAction == "" {
			t.Fatalf("%s: unexpected report %+v", tt.code, report)
		}
	}

	write("migrations/003.sql", "-- rollout candidate\nCREATE INDEX lookup ON orders (id);\n\nALTER TABLE orders ALTER COLUMN id TYPE bigint;")
	mustGit(t, repo, "add", "-f", "--", root+"/migrations/003.sql")
	mustGit(t, repo, "commit", "-qm", "add advisory migration")
	report = preflight("origin/main", "HEAD", root, 0)
	if report.Status != "ready" || len(report.Findings) != 0 || len(report.LockRisks) != 2 ||
		report.LockRisks[0].Path != root+"/migrations/003.sql" || report.LockRisks[0].Line != 2 ||
		report.LockRisks[0].Table != "orders" || report.LockRisks[0].Code != "index_build_blocks_writes" ||
		report.LockRisks[1].Line != 4 || report.LockRisks[1].Code != "column_type_change_may_rewrite" {
		t.Fatalf("unexpected lock risk report: %+v", report)
	}
	output.Reset()
	if exit := run([]string{"postgres", "migration", "preflight", "--root", root, "--base-ref", "origin/main"}); exit != 0 ||
		!strings.Contains(output.String(), "index_build_blocks_writes at \"apps/checkout/migrations/003.sql\" line 2") {
		t.Fatalf("unexpected human preflight output with exit %d: %s", exit, &output)
	}

	write("migrations/001.sql", "CREATE TABLE orders (id int, changed int);")
	commit("rewrite deployed migration")
	report = preflight("origin/main", "HEAD", root, 1)
	if report.Status != "blocked" || len(report.Findings) != 1 || report.Findings[0].Code != "migration_history_changed" ||
		report.Findings[0].Path != root+"/migrations/001.sql" || report.Findings[0].Revision != "head" {
		t.Fatalf("unexpected rewritten migration report: %+v", report)
	}
}

func TestPostgresMigrationPreflightTrafficSetup(t *testing.T) {
	repo := initTestRepo(t)
	t.Chdir(repo)
	t.Setenv("FAAS_TOKEN", "")
	t.Setenv("FAAS_API", "http://127.0.0.1:1")
	const root = "apps/checkout"
	workloadPath := root + "/" + postgresrehearsal.PRTrafficPath
	write := func(name, content string) {
		t.Helper()
		dest := filepath.Join(repo, root, name)
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dest, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(tag string) {
		t.Helper()
		mustGit(t, repo, "add", "-f", "--", root)
		mustGit(t, repo, "commit", "-qm", tag)
		mustGit(t, repo, "tag", tag)
	}
	write("migrations/001.sql", "CREATE TABLE orders (id int);")
	write(postgresrehearsal.PRFixturePath, "INSERT INTO orders VALUES (1);")
	write(postgresrehearsal.PRSmokePath, "SELECT count(*) = 1 FROM orders;")
	commit("unenrolled")
	write(postgresrehearsal.PRConfigPath, `{"source_database_id":"3226f622-5923-4b47-b5f6-b1a645274070"}`)
	commit("without-traffic")
	write(postgresrehearsal.PRTrafficPath, `{"read_sql":"SELECT id FROM orders /* traffic fixture marker */","write_sql":"UPDATE orders SET id=1"}`)
	commit("with-traffic")
	write(postgresrehearsal.PRTrafficPath, `{"read_sql":"SELECT id FROM orders","write_sql":"SELECT 1"}`)
	commit("invalid-traffic")
	// Working-tree edits cannot alter either selected commit.
	write(postgresrehearsal.PRTrafficPath, `{"read_sql":"SELECT id FROM orders","write_sql":"DELETE FROM orders"}`)

	for _, tc := range []struct {
		name, base, head, rehearsal, setup, code, revision string
		exit                                               int
	}{
		{"disabled", "without-traffic", "without-traffic", "skipped", "disabled", "traffic_workload_missing", "", 0},
		{"setup-only PR", "without-traffic", "with-traffic", "skipped", "pending_base_merge", "traffic_workload_pending_base_merge", "head", 0},
		{"first enrollment", "unenrolled", "with-traffic", "skipped", "pending_base_merge", "traffic_workload_pending_base_merge", "head", 0},
		{"after merge", "with-traffic", "with-traffic", "skipped", "enabled", "traffic_workload_enabled", "base", 0},
		{"invalid proposed setup", "without-traffic", "invalid-traffic", "skipped", "invalid", postgresrehearsal.InvalidTrafficWorkloadCode, "head", 0},
		{"valid base with invalid candidate workload", "with-traffic", "invalid-traffic", "skipped", "enabled", "traffic_workload_enabled", "base", 0},
		{"invalid base", "invalid-traffic", "invalid-traffic", "blocked", "invalid", postgresrehearsal.InvalidTrafficWorkloadCode, "base", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exit, output := runPostgresInitTestCLI(t, "preflight", "--root", root, "--base-ref", tc.base, "--head-ref", tc.head)
			var report postgresMigrationPreflightReport
			if err := json.Unmarshal(output, &report); err != nil || exit != tc.exit || report.Status != tc.rehearsal || report.NewMigrations != 0 {
				t.Fatalf("unexpected preflight, exit %d: %s (%v)", exit, output, err)
			}
			setup := report.TrafficSetup
			if setup == nil || setup.Status != tc.setup || setup.Code != tc.code || setup.Path != workloadPath ||
				setup.Revision != tc.revision || setup.NextAction == "" {
				t.Fatalf("unexpected traffic setup: %+v", setup)
			}
			if tc.setup == "disabled" && !strings.Contains(setup.NextAction, "gregale postgres migration init") {
				t.Fatalf("missing setup command: %s", setup.NextAction)
			}
			if len(report.Findings) != 1 || tc.rehearsal == "blocked" && report.Findings[0] != trafficSetupFinding(setup) ||
				tc.rehearsal == "skipped" && report.Findings[0].Code == postgresrehearsal.InvalidTrafficWorkloadCode {
				t.Fatalf("unexpected rehearsal findings: %+v", report.Findings)
			}
			if bytes.Contains(output, []byte("traffic fixture marker")) || bytes.Contains(output, []byte("UPDATE orders")) {
				t.Fatalf("preflight exposed workload SQL: %s", output)
			}
		})
	}

	var terminal bytes.Buffer
	previous := osStdout
	osStdout = &terminal
	t.Cleanup(func() { osStdout = previous })
	args := []string{"postgres", "migration", "preflight", "--root", root}
	if exit := run(append(args, "--base-ref", "without-traffic", "--head-ref", "with-traffic")); exit != 0 ||
		!strings.Contains(terminal.String(), "Traffic setup: pending_base_merge") ||
		!strings.Contains(terminal.String(), "Merge the workload into the linked production branch") {
		t.Fatalf("missing terminal activation guidance, exit %d: %s", exit, &terminal)
	}
	terminal.Reset()
	if exit := run(append(args, "--base-ref", "invalid-traffic", "--head-ref", "invalid-traffic")); exit != 1 ||
		!strings.Contains(terminal.String(), "Traffic setup: invalid") ||
		strings.Count(terminal.String(), postgresrehearsal.InvalidTrafficWorkloadCode) != 1 ||
		!strings.Contains(terminal.String(), "Revision: base") {
		t.Fatalf("missing terminal validation details, exit %d: %s", exit, &terminal)
	}
}
