package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
)

const migrationInitDB = "3226f622-5923-4b47-b5f6-b1a645274070"
const migrationInitOtherDB = "a1ef7c0e-3a49-4084-a0cd-8703626c2091"

func migrationInitTestAPI(t *testing.T, multiple bool) {
	t.Helper()
	items := []api.AppPostgresBinding{
		{ID: "inactive", Database: "pending", Scope: "default", Access: "migration", State: "pending"},
		{ID: "staging", Database: "orders-stage", Scope: "staging", Access: "migration", State: "ready"},
		{ID: "runtime", Database: "orders", Scope: "default", Access: "read_write", State: "ready"},
		{ID: "migration", Database: "orders", Scope: "default", Access: "migration", State: "ready"},
		{ID: "migration-duplicate", Database: "orders", Scope: "default", Access: "migration", State: "ready"},
	}
	if multiple {
		items = append(items, api.AppPostgresBinding{ID: "migration-other", Database: "billing", Scope: "default", Access: "migration", State: "ready"})
	}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer fp_live_test" {
			t.Errorf("unexpected request to %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected request", http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/v1/apps/checkout/postgres-bindings":
			_ = json.NewEncoder(w).Encode(api.AppPostgresBindingList{Items: items})
		case "/v1/postgres/bindings/migration", "/v1/postgres/bindings/migration-duplicate", "/v1/postgres/bindings/migration-other":
			id := filepath.Base(r.URL.Path)
			database := migrationInitDB
			if id == "migration-other" {
				database = migrationInitOtherDB
			}
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresBinding{
				ID: id, DatabaseID: database, Scope: "default", Access: "migration", State: "ready",
			})
		default:
			t.Errorf("unexpected GET %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(backend.Close)
	t.Setenv("FAAS_API", backend.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	t.Setenv("FAAS_COMPLETION_CACHE_PATH", filepath.Join(t.TempDir(), "cache.json"))
}

func runPostgresInitTestCLI(t *testing.T, args ...string) (int, []byte) {
	t.Helper()
	var output bytes.Buffer
	previous := osStdout
	osStdout = &output
	defer func() { osStdout = previous }()
	exit := run(append([]string{"--json", "postgres", "migration"}, args...))
	return exit, output.Bytes()
}

func readMigrationInitReport(t *testing.T, wantExit int, args ...string) postgresMigrationInitReport {
	t.Helper()
	exit, output := runPostgresInitTestCLI(t, append([]string{"init", "--app", "checkout"}, args...)...)
	var report postgresMigrationInitReport
	if err := json.Unmarshal(output, &report); err != nil || exit != wantExit {
		t.Fatalf("init exit=%d, want %d: %s (%v)", exit, wantExit, output, err)
	}
	if bytes.Contains(output, []byte("synthetic row")) || bytes.Contains(output, []byte("SELECT EXISTS")) ||
		bytes.Contains(output, []byte("traffic fixture marker")) {
		t.Fatalf("init exposed SQL inputs: %s", output)
	}
	return report
}

func TestPostgresMigrationInitTraffic(t *testing.T) {
	migrationInitTestAPI(t, false)
	repo := initTestRepo(t)
	t.Chdir(repo)
	const appRoot = "apps/checkout"
	write := func(name, contents string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(contents), 0644); err != nil {
			t.Fatal(err)
		}
	}
	workloadPath := filepath.Join(appRoot, postgresrehearsal.PRTrafficPath)
	verifyMissing := func() {
		t.Helper()
		for _, name := range []string{workloadPath, filepath.Join(appRoot, postgresrehearsal.PRConfigPath)} {
			if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("preview or blocked apply touched %s: %v", name, err)
			}
		}
	}
	write(filepath.Join(appRoot, postgresrehearsal.PRFixturePath), "INSERT INTO orders VALUES (1, 'synthetic row');\n")
	write(filepath.Join(appRoot, postgresrehearsal.PRSmokePath), "SELECT EXISTS (SELECT 1 FROM orders WHERE id = 1);\n")
	readSQL := "/* traffic fixture marker */ SELECT note FROM orders WHERE id = 1;\n"
	writeSQL := "UPDATE orders SET note = 'traffic fixture marker' WHERE id = 1;\n"
	write("traffic-read.sql", readSQL)
	args := []string{"--root", appRoot, "--traffic-read-file", "traffic-read.sql", "--traffic-write-file", "traffic-write.sql"}
	report := readMigrationInitReport(t, 1, "--root", appRoot, "--traffic-read-file", "traffic-read.sql", "--apply")
	if report.Status != "needs_input" || len(report.Findings) != 1 || report.Findings[0].Code != "migration_traffic_sql_pair_required" ||
		len(report.Files) != 4 || report.Files[2].Action != "provide" || report.Findings[0].Path != workloadPath {
		t.Fatalf("expected paired SQL inputs: %+v", report)
	}
	verifyMissing()

	write("traffic-write.sql", "CREATE TABLE bad(id int);")
	report = readMigrationInitReport(t, 1, append(args, "--apply")...)
	if report.Status != "blocked" || len(report.Findings) != 1 || report.Findings[0].Code != postgresrehearsal.InvalidTrafficWorkloadCode ||
		report.Findings[0].Path != workloadPath {
		t.Fatalf("expected hosted workload validation: %+v", report)
	}
	verifyMissing()

	// Each file fits on its own, but the encoded pair exceeds the hosted limit.
	write("traffic-write.sql", "/*"+strings.Repeat("x", postgresrehearsal.MaxTrafficConfigBytes-60)+"*/ DELETE FROM orders WHERE id = 1;")
	if report := readMigrationInitReport(t, 1, append(args, "--dry-run")...); report.Status != "blocked" ||
		len(report.Findings) != 1 || report.Findings[0].Code != postgresrehearsal.InvalidTrafficWorkloadCode {
		t.Fatalf("expected the generated JSON to exceed the workload limit: %+v", report)
	}
	verifyMissing()

	write("traffic-write.sql", writeSQL)
	report = readMigrationInitReport(t, 0, append(args, "--dry-run")...)
	if report.Status != "ready" || len(report.Files) != 4 || report.Files[2].Path != workloadPath || report.Files[2].Action != "create" {
		t.Fatalf("unexpected workload preview: %+v", report)
	}
	verifyMissing()
	report = readMigrationInitReport(t, 0, append(args, "--apply")...)
	if report.Status != "applied" || report.Files[2].Action != "created" || report.Files[3].Path != filepath.Join(appRoot, postgresrehearsal.PRConfigPath) {
		t.Fatalf("expected workload and primary config to be created: %+v", report)
	}
	expected := postgresrehearsal.TrafficWorkload{ReadSQL: readSQL, WriteSQL: writeSQL}
	payload, err := os.ReadFile(workloadPath)
	if err != nil {
		t.Fatal(err)
	}
	if workload, err := postgresrehearsal.ParseTrafficWorkload(payload); err != nil || workload.ReadSQL != expected.ReadSQL || workload.WriteSQL != expected.WriteSQL || len(workload.Workloads) != 0 {
		t.Fatalf("generated file did not round-trip through the hosted validator: %v", err)
	}
	reformatted, err := json.MarshalIndent(expected, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	write(workloadPath, string(reformatted))
	for _, flags := range [][]string{args, {"--root", appRoot}} {
		report = readMigrationInitReport(t, 0, append(flags, "--apply")...)
		if report.Status != "applied" || len(report.Files) != 4 || report.Files[2].Action != "reuse" {
			t.Fatalf("expected the existing workload to be reused: %+v", report)
		}
	}
	write("traffic-write.sql", "DELETE FROM orders WHERE id = 1;")
	report = readMigrationInitReport(t, 1, append(args, "--apply")...)
	if report.Status != "blocked" || report.Files[2].Action != "conflict" ||
		len(report.Findings) != 1 || report.Findings[0].Path != workloadPath || report.Findings[0].Code != "rehearsal_file_conflict" {
		t.Fatalf("expected conflict with the existing workload: %+v", report)
	}
	if after, err := os.ReadFile(workloadPath); err != nil || !bytes.Equal(after, reformatted) {
		t.Fatalf("workload changed during retry or conflict: %v", err)
	}
	var terminal bytes.Buffer
	previous := osStdout
	osStdout = &terminal
	t.Cleanup(func() { osStdout = previous })
	if exit := run(append([]string{"postgres", "migration", "init", "--app", "checkout"}, args...)); exit != 1 ||
		!strings.Contains(terminal.String(), workloadPath) || !strings.Contains(terminal.String(), "rehearsal_file_conflict") ||
		strings.Contains(terminal.String(), "traffic fixture marker") {
		t.Fatalf("unexpected terminal conflict, exit %d: %s", exit, &terminal)
	}
	write(workloadPath, `{"read_sql":"SELECT 1","write_sql":"SELECT 2"}`)
	if report := readMigrationInitReport(t, 1, "--root", appRoot, "--apply"); report.Status != "blocked" ||
		len(report.Findings) != 1 || report.Findings[0].Code != postgresrehearsal.InvalidTrafficWorkloadCode {
		t.Fatalf("invalid existing workload was not reported: %+v", report)
	}
}

func TestPostgresMigrationInitToPreflight(t *testing.T) {
	migrationInitTestAPI(t, false)
	repo := initTestRepo(t)
	t.Chdir(repo)
	const appRoot = "apps/checkout"
	project := filepath.Join(repo, appRoot)
	write := func(name, contents string) {
		t.Helper()
		destination := filepath.Join(project, name)
		if err := os.MkdirAll(filepath.Dir(destination), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(destination, []byte(contents), 0644); err != nil {
			t.Fatal(err)
		}
	}
	verifyMissing := func() {
		t.Helper()
		for _, name := range []string{postgresrehearsal.PRConfigPath, postgresrehearsal.PRFixturePath, postgresrehearsal.PRSmokePath} {
			if _, err := os.Lstat(filepath.Join(project, name)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("preview or blocked apply touched %s: %v", name, err)
			}
		}
	}
	write("migrations/001.sql", "CREATE TABLE orders(id int, note text);\n")
	report := readMigrationInitReport(t, 0, "--root", appRoot, "--dry-run")
	if report.Status != "needs_input" || report.Database == nil || report.Database.ID != migrationInitDB ||
		report.Config == nil || report.Config.SourceDatabaseID != migrationInitDB ||
		len(report.Findings) != 2 || len(report.Files) != 3 || report.Files[0].Action != "provide" ||
		report.Files[1].Action != "provide" || report.Files[2].Action != "create" {
		t.Fatalf("unexpected missing inputs report: %+v", report)
	}
	verifyMissing()
	if report := readMigrationInitReport(t, 1, "--root", appRoot, "--apply"); report.Status != "needs_input" {
		t.Fatalf("apply should require SQL: %+v", report)
	}
	verifyMissing()

	const seed = "INSERT INTO orders VALUES (1, 'synthetic row');\n"
	const smoke = "SELECT EXISTS (SELECT 1 FROM orders WHERE id = 1);\n"
	write("seed-input.sql", seed)
	write("smoke-input.sql", "SELECT 1 = 1;\n")
	args := []string{"--root", appRoot, "--seed-file", appRoot + "/seed-input.sql", "--smoke-file", appRoot + "/smoke-input.sql"}
	if report := readMigrationInitReport(t, 1, append(args, "--apply")...); report.Status != "blocked" ||
		len(report.Findings) != 1 || report.Findings[0].Code != "invalid_smoke_assertion" {
		t.Fatalf("constant smoke assertion was accepted: %+v", report)
	}
	verifyMissing()

	write("smoke-input.sql", smoke)
	if report := readMigrationInitReport(t, 0, args...); report.Status != "ready" || len(report.Findings) != 0 {
		t.Fatalf("unexpected preview: %+v", report)
	}
	verifyMissing()
	report = readMigrationInitReport(t, 0, append(args, "--apply")...)
	if report.Status != "applied" || len(report.Files) != 3 || report.Files[2].Action != "created" {
		t.Fatalf("unexpected apply: %+v", report)
	}
	config, err := os.ReadFile(filepath.Join(project, postgresrehearsal.PRConfigPath))
	if err != nil || string(config) != `{"source_database_id":"`+migrationInitDB+`"}`+"\n" {
		t.Fatalf("unexpected rehearsal config %q: %v", config, err)
	}
	report = readMigrationInitReport(t, 0, "--root", appRoot, "--apply")
	for _, file := range report.Files {
		if report.Status != "applied" || file.Action != "reuse" {
			t.Fatalf("existing file was not reused: %+v", report)
		}
	}
	write("seed-input.sql", "INSERT INTO orders VALUES (2, 'different');\n")
	report = readMigrationInitReport(t, 1, append(args, "--apply")...)
	after, err := os.ReadFile(filepath.Join(project, postgresrehearsal.PRFixturePath))
	if report.Status != "blocked" || len(report.Findings) != 1 || report.Findings[0].Code != "rehearsal_file_conflict" ||
		err != nil || string(after) != seed {
		t.Fatalf("existing seed was not preserved: %+v %v", report, err)
	}
	mustGit(t, repo, "add", "-f", "--", appRoot+"/.gregale", appRoot+"/rehearsal", appRoot+"/migrations")
	mustGit(t, repo, "commit", "-qm", "Enable managed rehearsal")
	mustGit(t, repo, "tag", "rehearsal-base")
	write("migrations/002.sql", "ALTER TABLE orders ADD COLUMN priority integer;\n")
	mustGit(t, repo, "add", "--", appRoot+"/migrations")
	mustGit(t, repo, "commit", "-qm", "Add order priority")
	exit, output := runPostgresInitTestCLI(t, "preflight", "--app", "checkout", "--root", appRoot, "--base-ref", "rehearsal-base")
	var preflight postgresMigrationPreflightReport
	if err := json.Unmarshal(output, &preflight); err != nil || exit != 0 || preflight.Status != "ready" || preflight.NewMigrations != 1 {
		t.Fatalf("first migration did not pass preflight: exit=%d %s (%v)", exit, output, err)
	}
}

func TestPostgresMigrationInitSelectionAndConflicts(t *testing.T) {
	migrationInitTestAPI(t, true)
	repo := initTestRepo(t)
	t.Chdir(repo)
	report := readMigrationInitReport(t, 1, "--dry-run")
	if report.Status != "blocked" || len(report.Candidates) != 2 || report.Candidates[0].Name != "billing" ||
		report.Findings[0].Code != "migration_database_ambiguous" {
		t.Fatalf("expected sorted unique database choices: %+v", report)
	}
	report = readMigrationInitReport(t, 0, "--database", "billing")
	if report.Database == nil || report.Database.ID != migrationInitOtherDB || report.Status != "needs_input" {
		t.Fatalf("could not select the requested database: %+v", report)
	}

	// An existing config chooses the default on retries and is preserved when
	// an explicit selector identifies a different database.
	if err := os.Mkdir(".gregale", 0755); err != nil {
		t.Fatal(err)
	}
	original := []byte("{\n  \"source_database_id\": \"" + migrationInitDB + "\"\n}\n")
	if err := os.WriteFile(postgresrehearsal.PRConfigPath, original, 0644); err != nil {
		t.Fatal(err)
	}
	report = readMigrationInitReport(t, 0)
	if report.Status != "needs_input" || report.Database == nil || report.Database.ID != migrationInitDB || report.Files[2].Action != "reuse" {
		t.Fatalf("existing config did not disambiguate: %+v", report)
	}
	report = readMigrationInitReport(t, 1, "--database", migrationInitOtherDB, "--apply")
	data, err := os.ReadFile(postgresrehearsal.PRConfigPath)
	if report.Status != "blocked" || report.Findings[0].Code != "rehearsal_config_conflict" ||
		err != nil || !bytes.Equal(data, original) {
		t.Fatalf("expected existing config conflict: %+v %v", report, err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, "elsewhere"); err != nil {
		t.Fatal(err)
	}
	report = readMigrationInitReport(t, 1, "--root", "elsewhere", "--apply")
	if report.Status != "blocked" || report.Findings[0].Code != "invalid_app_root" ||
		!strings.Contains(report.NextAction, "--root") {
		t.Fatalf("symlinked root was accepted: %+v", report)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("wrote to a symlinked root: %v %v", entries, err)
	}
}
