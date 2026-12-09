package main_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
)

func TestPostgresMigrationSuggestUsesCommittedSQL(t *testing.T) {
	repo := t.TempDir()
	t.Chdir(repo)
	parityGit(t, repo, "init", "-q")
	parityGit(t, repo, "config", "user.name", "Migration Test")
	parityGit(t, repo, "config", "user.email", "migration-test@example.com")
	const root = "apps/order service"
	write := func(file, contents string) {
		t.Helper()
		writeParityFile(t, repo, path.Join(root, file), contents)
	}
	write(postgresrehearsal.PRConfigPath, `{"source_database_id":"3226f622-5923-4b47-b5f6-b1a645274070"}`)
	write(postgresrehearsal.PRFixturePath, "INSERT INTO orders VALUES (1);")
	write(postgresrehearsal.PRSmokePath, "SELECT count(*) = 1 FROM orders;")
	write("migrations/001.sql", "CREATE TABLE orders(id integer);")
	parityGit(t, repo, "add", ".")
	parityGit(t, repo, "commit", "-qm", "base")
	const file = "migrations/002.sql"
	const sql = "-- Add index\nCREATE INDEX orders_by_id ON orders(id);\n"
	write(file, sql)
	parityGit(t, repo, "add", ".")
	parityGit(t, repo, "commit", "-qm", "candidate")

	suggest := func(wantExit int, flags ...string) (status, code, diff string) {
		t.Helper()
		args := append([]string{"--json", "postgres", "migration", "suggest", "--root", root, "--base-ref", "HEAD^",
			"--file", path.Join(root, file)}, flags...)
		exit, stdout, stderr := runCLI(t, args...)
		var report struct{ Status, Code, Diff string }
		if err := json.Unmarshal([]byte(stdout), &report); err != nil || exit != wantExit {
			t.Fatalf("suggest exit %d, want %d: %s %s (%v)", exit, wantExit, stdout, stderr, err)
		}
		return report.Status, report.Code, report.Diff
	}
	if status, code, diff := suggest(1); status != "manual_review" || code != "runner_transaction_mode_required" || diff != "" {
		t.Fatalf("unknown runner did not require confirmation: %s %s %s", status, code, diff)
	}
	if status, code, diff := suggest(1, "--runner-transaction-mode", "transactional"); status != "manual_review" || code != "runner_wraps_migrations" || diff != "" {
		t.Fatalf("transactional runner produced an edit: %s %s %s", status, code, diff)
	}
	flags := []string{"--runner-transaction-mode", "nontransactional"}
	status, code, patch := suggest(0, flags...)
	if status != "suggested" || code != "review_concurrent_index" || !strings.Contains(patch, "+CREATE INDEX CONCURRENTLY orders_by_id ON orders(id);") {
		t.Fatalf("unexpected suggestion: %s %s %s", status, code, patch)
	}
	apply := exec.Command("git", "apply", "--check")
	apply.Stdin = strings.NewReader(patch)
	if output, err := apply.CombinedOutput(); err != nil {
		t.Fatalf("preview is not a usable Git patch: %s (%v)", output, err)
	}
	write(file, "SELECT 'uncommitted';")
	if _, _, diff := suggest(0, flags...); diff != patch {
		t.Fatalf("dirty checkout changed the commit-pinned patch: %s", diff)
	}
	if disk, err := os.ReadFile(filepath.Join(repo, root, file)); err != nil || string(disk) != "SELECT 'uncommitted';" {
		t.Fatalf("preview changed the working file: %q (%v)", disk, err)
	}
	if status, code, _ := suggest(1, append(flags, "--verify", "--major", "16")...); status != "inconclusive" || code != "traffic_workload_required" {
		t.Fatalf("verification without a base workload: %s %s", status, code)
	}
}

func TestPostgresMigrationSuggestStagesColumnWidening(t *testing.T) {
	repo := t.TempDir()
	t.Chdir(repo)
	parityGit(t, repo, "init", "-q")
	parityGit(t, repo, "config", "user.name", "Migration Test")
	parityGit(t, repo, "config", "user.email", "migration-test@example.com")
	const root = "apps/orders"
	const file = "migrations/002.sql"
	write := func(name, body string) {
		t.Helper()
		writeParityFile(t, repo, path.Join(root, name), body)
	}
	write(postgresrehearsal.PRConfigPath, `{"source_database_id":"3226f622-5923-4b47-b5f6-b1a645274070"}`)
	write(postgresrehearsal.PRFixturePath, `INSERT INTO orders SELECT i, CASE WHEN i % 8 <> 0 THEN i END FROM generate_series(1, 14000) AS i;`)
	write(postgresrehearsal.PRSmokePath, `SELECT quantity = 1 AND pg_typeof(quantity) = 'integer'::regtype FROM orders WHERE id = 1;`)
	write(postgresrehearsal.PRTrafficPath, `{"workloads":[
		{"name":"checkout","read_sql":"SELECT quantity FROM orders WHERE id = 1","write_sql":"UPDATE orders SET id=id WHERE id=8"},
		{"name":"inventory-sync","read_sql":"SELECT quantity FROM orders WHERE id = 2","write_sql":"UPDATE orders SET id=id WHERE id=16"}
	]}`)
	write("migrations/001.sql", "CREATE TABLE orders(id integer PRIMARY KEY, quantity integer);")
	parityGit(t, repo, "add", ".")
	parityGit(t, repo, "commit", "-qm", "base")
	base := strings.TrimSpace(parityGit(t, repo, "rev-parse", "HEAD"))

	write(file, "-- Widen order quantities\nALTER TABLE orders ALTER COLUMN quantity TYPE bigint;")
	write(postgresrehearsal.PRSmokePath, `SELECT EXISTS (SELECT FROM pg_attribute
		WHERE attrelid = 'orders'::regclass AND attname = 'quantity_bigint' AND atttypid = 'bigint'::regtype);`)
	parityGit(t, repo, "add", ".")
	parityGit(t, repo, "commit", "-qm", "candidate")
	head := strings.TrimSpace(parityGit(t, repo, "rev-parse", "HEAD"))
	write(file, "SELECT 'uncommitted';")

	type replay struct {
		Status           string
		BaseSmoke        *struct{ Status string }        `json:"base_smoke"`
		HeadSmoke        *struct{ Status string }        `json:"head_smoke"`
		TrafficWorkloads []struct{ Name, Status string } `json:"traffic_workloads"`
	}
	type writerCase struct {
		postgresrehearsal.StagedWriterResult
		VerifyArgs []string `json:"verify_args"`
	}
	suggest := func(t *testing.T, wantExit int, flags ...string) (report struct {
		Status, Code, Diff, Path string
		BaseSHA                  string `json:"base_sha"`
		HeadSHA                  string `json:"head_sha"`
		Line                     int
		Staged                   *postgresrehearsal.StagedColumnChange `json:"staged_plan"`
		Expansion, Backfill      *replay
		Writers                  *struct {
			Status, Code, Path string
			Cases              []writerCase
		} `json:"writer_compatibility"`
	}) {
		t.Helper()
		args := []string{"--json", "postgres", "migration", "suggest", "--root", root,
			"--base-ref", base, "--head-ref", head, "--file", path.Join(root, file)}
		exit, stdout, stderr := runCLI(t, append(args, flags...)...)
		if err := json.Unmarshal([]byte(stdout), &report); err != nil || exit != wantExit {
			t.Fatalf("suggest exit %d, want %d: %s %s (%v)", exit, wantExit, stdout, stderr, err)
		}
		return report
	}
	report := suggest(t, 0)
	if report.Status != "suggested" || report.Code != postgresrehearsal.StagedColumnChangeSuggestionCode ||
		report.BaseSHA != base || report.HeadSHA != head || report.Path != path.Join(root, file) ||
		report.Line != 2 || report.Diff != "" || report.Staged == nil ||
		report.Staged.PrimaryKey != "id" || report.Staged.Shadow != "quantity_bigint" ||
		len(report.Staged.Stages) != 6 || report.Staged.Stages[5].SQL != "" {
		t.Fatalf("unexpected staged preview: %+v", report)
	}
	if disk, err := os.ReadFile(filepath.Join(repo, root, file)); err != nil || string(disk) != "SELECT 'uncommitted';" {
		t.Fatalf("preview changed the working file: %q (%v)", disk, err)
	}
	if missing := suggest(t, 1, "--verify", "--major", "16", "--writer-case", "unknown"); missing.Code != "writer_case_not_found" || missing.Expansion != nil {
		t.Fatalf("a missing writer case should block before creating a database: %+v", missing)
	}
	if invalid := suggest(t, 1, "--writer-case", "unknown"); invalid.Code != "writer_case_requires_verification" {
		t.Fatalf("writer case selection should require verification: %+v", invalid)
	}
	if unknown := suggest(t, 1, "--verify", "--major", "16", "--workload", "unknown"); unknown.Code != "traffic_workload_not_found" || unknown.Expansion != nil {
		t.Fatalf("unknown workload should block before creating a database: %+v", unknown)
	}

	t.Run("rehearses_expansion_and_named_backfill", func(t *testing.T) {
		if os.Getenv("TEST_POSTGRES_REPLAY_DOCKER") != "1" {
			t.Skip("requires a local Docker engine and PostgreSQL 16 image")
		}
		verified := suggest(t, 0, "--verify", "--major", "16")
		if verified.Status != "verified" || verified.Code != "staged_column_expansion_backfill_verified" ||
			verified.Writers == nil || verified.Writers.Status != "not_configured" {
			t.Fatalf("expected verified staged backfill: %+v", verified)
		}
		for _, phase := range []*replay{verified.Expansion, verified.Backfill} {
			if phase == nil || phase.Status != "passed" ||
				phase.BaseSmoke == nil || phase.BaseSmoke.Status != "passed" ||
				phase.HeadSmoke == nil || phase.HeadSmoke.Status != "passed" {
				t.Fatalf("expected both smoke checks to pass: %+v", phase)
			}
		}
		if workloads := verified.Backfill.TrafficWorkloads; len(workloads) != 2 ||
			workloads[0].Name != "checkout" || workloads[0].Status != "passed" ||
			workloads[1].Name != "inventory-sync" || workloads[1].Status != "passed" {
			t.Fatalf("expected both named workload budgets to pass: %+v", workloads)
		}
	})

	const writerFile = "rehearsal/writers/002.json"
	write(writerFile, `{"cases":[
		{"name":"insert","write_sql":"INSERT INTO orders VALUES (20000, 21, 21)","read_sql":"SELECT quantity = 21 FROM orders WHERE id = 20000"},
		{"name":"update","write_sql":"UPDATE orders SET quantity = 9, quantity_bigint = 9 WHERE id = 1 AND quantity = 1","read_sql":"SELECT quantity = 9 FROM orders WHERE id = 1"},
		{"name":"clear","write_sql":"UPDATE orders SET quantity = NULL, quantity_bigint = NULL WHERE id = 1 AND quantity = 1","read_sql":"SELECT quantity IS NULL FROM orders WHERE id = 1"},
		{"name":"old-writer","write_sql":"UPDATE orders SET quantity = NULL WHERE id = 1 AND quantity = 1","read_sql":"SELECT quantity IS NULL FROM orders WHERE id = 1"},
		{"name":"broken-read","write_sql":"UPDATE orders SET quantity = 9, quantity_bigint = 9 WHERE id = 1 AND quantity = 1","read_sql":"SELECT false"},
		{"name":"zero-rows","write_sql":"UPDATE orders SET quantity = 9, quantity_bigint = 9 WHERE id = 20000","read_sql":"SELECT true"}
	]}`)
	parityGit(t, repo, "add", path.Join(root, writerFile))
	parityGit(t, repo, "commit", "-qm", "candidate writer cases")
	head = strings.TrimSpace(parityGit(t, repo, "rev-parse", "HEAD"))
	write(writerFile, `{"cases":[]}`)
	if missing := suggest(t, 1, "--verify", "--major", "16", "--writer-case", "unknown"); missing.Code != "writer_case_not_found" || missing.Expansion != nil {
		t.Fatalf("an unknown case should block before database setup: %+v", missing)
	}

	t.Run("detects_writer_incompatibility_and_reruns_a_passing_case", func(t *testing.T) {
		if os.Getenv("TEST_POSTGRES_REPLAY_DOCKER") != "1" {
			t.Skip("requires a local Docker engine and PostgreSQL 16 image")
		}
		failed := suggest(t, 1, "--verify", "--major", "16", "--workload", "checkout")
		if failed.Code != "staged_column_writer_incompatible" || failed.Writers == nil ||
			failed.Writers.Path != path.Join(root, writerFile) || failed.Writers.Status != "failed" ||
			failed.Backfill == nil || failed.Backfill.Status != "passed" {
			t.Fatalf("expected writer failure after successful backfill: %+v", failed)
		}
		cases := failed.Writers.Cases
		if len(cases) != 6 || cases[0].Code != "writer_case_passed" || cases[1].Code != "writer_case_passed" ||
			cases[2].Code != "writer_case_passed" || cases[3].Code != "writer_parity_mismatch" || cases[3].Check != "parity" ||
			cases[4].Code != "writer_legacy_read_assertion_failed" || cases[4].Check != "legacy_read" ||
			cases[5].Code != "writer_no_rows_affected" || cases[5].Check != "write" {
			t.Fatalf("unexpected writer verdicts: %+v", cases)
		}
		wantArgs := []string{"postgres", "migration", "suggest", "--root", root, "--base-ref", base,
			"--head-ref", head, "--file", path.Join(root, file), "--verify", "--major", "16", "--writer-case", "clear", "--json", "--workload", "checkout"}
		if !slices.Equal(cases[2].VerifyArgs, wantArgs) {
			t.Fatalf("unexpected writer replay arguments: %q", cases[2].VerifyArgs)
		}
		exit, stdout, stderr := runCLI(t, cases[2].VerifyArgs...)
		var picked struct {
			Code    string
			Writers struct{ Cases []writerCase } `json:"writer_compatibility"`
		}
		if err := json.Unmarshal([]byte(stdout), &picked); err != nil || exit != 0 ||
			picked.Code != "staged_column_writer_compatibility_verified" ||
			len(picked.Writers.Cases) != 1 || picked.Writers.Cases[0].Name != "clear" {
			t.Fatalf("case rerun exit %d: %s %s (%v)", exit, stdout, stderr, err)
		}
	})
}
