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
		report.BaseMigrations != 1 || report.NewMigrations != 1 || report.Findings == nil || len(report.Findings) != 0 {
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

	write("migrations/001.sql", "CREATE TABLE orders (id int, changed int);")
	commit("rewrite deployed migration")
	report = preflight("origin/main", "HEAD", root, 1)
	if report.Status != "blocked" || len(report.Findings) != 1 || report.Findings[0].Code != "migration_history_changed" ||
		report.Findings[0].Path != root+"/migrations/001.sql" || report.Findings[0].Revision != "head" {
		t.Fatalf("unexpected rewritten migration report: %+v", report)
	}
}
