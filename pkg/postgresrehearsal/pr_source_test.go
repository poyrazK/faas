package postgresrehearsal

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"strings"
	"testing"
)

type prSourceEntry struct{ name, content string }

func testPRSourceArchive(t *testing.T, entries ...prSourceEntry) *bytes.Reader {
	t.Helper()
	var data bytes.Buffer
	zw := gzip.NewWriter(&data)
	tw := tar.NewWriter(zw)
	for _, e := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: "owner-repo-sha/" + e.name, Mode: 0o644, Size: int64(len(e.content))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e.content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(data.Bytes())
}

func TestPostgresMigrationPRPlanDiagnostics(t *testing.T) {
	const database = "3226f622-5923-4b47-b5f6-b1a645274070"
	for _, tt := range []struct {
		name, code, file, revision string
		cause                      error
		change                     func(*PRSource, *PRSource)
	}{
		{"missing seed", "missing_rehearsal_seed", PRFixturePath, "base", ErrPRSourceInvalid,
			func(base, _ *PRSource) { base.Fixture = "" }},
		{"missing smoke", "missing_rehearsal_smoke", PRSmokePath, "head", ErrPRSourceInvalid,
			func(_, head *PRSource) { head.Smoke = "" }},
		{"malformed SQL", "invalid_rehearsal_sql", "migrations/002.sql", "head", ErrPRPlanInvalid,
			func(_, head *PRSource) { head.Migrations["002.sql"] = "  " }},
		{"invalid database", "invalid_source_database_id", PRConfigPath, "base", ErrPRPlanInvalid,
			func(base, _ *PRSource) { base.Config.SourceDatabaseID = "invalid" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			base := PRSource{Config: &PRConfig{SourceDatabaseID: database}, Migrations: map[string]string{"001.sql": "base"},
				Fixture: "base seed", Smoke: "base smoke"}
			head := PRSource{Migrations: map[string]string{"001.sql": "base", "002.sql": "added"}, Smoke: "head smoke"}
			tt.change(&base, &head)
			_, err := BuildPRPlan(base, head, database, strings.Repeat("a", 40), strings.Repeat("b", 40))
			var problem *PRInputError
			if !errors.Is(err, tt.cause) || !errors.As(err, &problem) || problem.Code != tt.code ||
				problem.Path != tt.file || problem.Revision != tt.revision || problem.NextAction == "" {
				t.Fatalf("unexpected diagnostic: %v, %+v", err, problem)
			}
		})
	}
}

func TestPostgresMigrationPRSourceTrustAndOrder(t *testing.T) {
	migrations := []prSourceEntry{{"service/migrations/002.sql", "second"}, {"service/migrations/001.sql", "first"}}
	baseFiles := append(migrations, prSourceEntry{"service/" + PRConfigPath, `{"source_database_id":"trusted"}`},
		prSourceEntry{"service/" + PRLockProbePath, `{"enabled":true}`},
		prSourceEntry{"service/" + PRTrafficPath, `{"read_sql":"SELECT id FROM orders","write_sql":"UPDATE orders SET id=1"}`},
		prSourceEntry{"service/" + PRFixturePath, "trusted seed"}, prSourceEntry{"service/" + PRSmokePath, "base smoke"})
	headFiles := append(migrations, prSourceEntry{"service/" + PRConfigPath, `{"source_database_id":"untrusted"}`},
		prSourceEntry{"service/" + PRLockProbePath, `{"enabled":true}`},
		prSourceEntry{"service/" + PRTrafficPath, `{"read_sql":"SELECT other FROM orders","write_sql":"DELETE FROM orders"}`},
		prSourceEntry{"service/" + PRFixturePath, "untrusted seed"}, prSourceEntry{"service/" + PRSmokePath, "head smoke"},
		prSourceEntry{"service/migrations/003.sql", "third"})
	base, err := ReadPRSource(testPRSourceArchive(t, baseFiles...), "service", true)
	if err != nil || base.Config == nil || base.Config.SourceDatabaseID != "trusted" || !base.LockProbe || base.Fixture != "trusted seed" {
		t.Fatalf("trusted inputs: %+v %v", base, err)
	}
	if base.Traffic == nil || base.Traffic.WriteSQL != "UPDATE orders SET id=1" {
		t.Fatalf("trusted workload was not selected: %+v", base.Traffic)
	}
	head, err := ReadPRSource(testPRSourceArchive(t, headFiles...), "service", false)
	if err != nil || head.Config != nil || head.LockProbe || head.Traffic != nil || head.Fixture != "" || head.Smoke != "head smoke" {
		t.Fatalf("candidate inputs: %+v %v", head, err)
	}
	preview, err := ReadPRSourceWithTrafficPreview(testPRSourceArchive(t, headFiles...), "service", false)
	if err != nil || preview.Traffic != nil || !preview.CandidateTraffic.Present || preview.CandidateTraffic.Finding != nil {
		t.Fatalf("preflight should preview candidate traffic without selecting it for a run: %+v %v", preview, err)
	}
	before, after, err := PRMigrations(base, head)
	if err != nil || len(before) != 2 || before[0] != "first" || len(after) != 1 || after[0] != "third" {
		t.Fatalf("migration order: %v %v %v", before, after, err)
	}
	head.Migrations["001.sql"] = "rewrite"
	if _, _, err := PRMigrations(base, head); !errors.Is(err, ErrPRHistoryChanged) {
		t.Fatalf("rewritten migration accepted: %v", err)
	}
	double := append(baseFiles, prSourceEntry{"service/" + PRFixturePath, "duplicate"})
	if _, err := ReadPRSource(testPRSourceArchive(t, double...), "service", true); !errors.Is(err, ErrPRSourceInvalid) {
		t.Fatalf("duplicate trusted path accepted: %v", err)
	}
}

func TestPostgresMigrationTrafficWorkloadValidation(t *testing.T) {
	for _, payload := range []string{
		`{"read_sql":"SELECT id FROM orders FOR UPDATE","write_sql":"UPDATE orders SET id=1"}`,
		`{"read_sql":"SELECT 1","write_sql":"UPDATE orders SET id=1; COMMIT"}`,
		`{"read_sql":"SELECT 1","write_sql":"CREATE TABLE orders (id int)"}`,
		`{"read_sql":"SELECT 1","write_sql":"UPDATE orders SET id=1","unknown":true}`,
		`{"read_sql":"SELECT 1","write_sql":"UPDATE orders SET id=1","coverage":"all"}`,
		`{"read_sql":"SELECT 1","write_sql":"UPDATE orders SET id=1","budget":{"max_write_extra_ms":-1}}`,
		`{"read_sql":"SELECT 1","write_sql":"UPDATE orders SET id=1","budget":{"max_read_extra_ms":1201}}`,
		`{"read_sql":"SELECT 1","write_sql":"UPDATE orders SET id=1","budget":{"max_write_ms":5}}`,
	} {
		_, err := ReadPRSource(testPRSourceArchive(t, prSourceEntry{PRTrafficPath, payload}), "", true)
		var finding *PRInputError
		if !errors.As(err, &finding) || finding.Code != "invalid_migration_traffic_workload" || finding.Path != PRTrafficPath {
			t.Fatalf("expected invalid workload finding for %q, got %v", payload, err)
		}
	}
	workload, err := ParseTrafficWorkload([]byte(`{"read_sql":"SELECT 1","write_sql":"UPDATE orders SET id=1","budget":{"max_read_extra_ms":0}}`))
	if err != nil || workload.Budget == nil || workload.Budget.MaxReadExtraMS == nil ||
		*workload.Budget.MaxReadExtraMS != 0 || workload.Budget.MaxWriteExtraMS != nil {
		t.Fatalf("explicit zero must survive parsing: %+v (%v)", workload, err)
	}
}

func TestHostedWriterPlanReadsOnlyCandidateFixtures(t *testing.T) {
	const attempt = "3226f622-5923-4b47-b5f6-b1a645274070"
	const valid = `{"cases":[{"name":"checkout","write_sql":"UPDATE orders SET quantity = 2, quantity_bigint = 2 WHERE id = 1","read_sql":"SELECT quantity = 2 FROM orders WHERE id = 1"}]}`
	const file = "rehearsal/writers/002.json"
	migration := prSourceEntry{"app/migrations/001.sql", "CREATE TABLE orders(id integer PRIMARY KEY, quantity integer)"}
	baseArchive := testPRSourceArchive(t, migration,
		prSourceEntry{"app/" + PRConfigPath, `{"source_database_id":"` + attempt + `"}`},
		prSourceEntry{"app/" + PRFixturePath, "INSERT INTO orders VALUES (1, 1)"},
		prSourceEntry{"app/" + PRSmokePath, "SELECT true"},
		prSourceEntry{"app/" + file, valid})
	base, err := ReadPRSourceWithTrafficPreview(baseArchive, "app", true)
	if err != nil || len(base.WriterFixtures) != 0 {
		t.Fatalf("base writer fixture was consumed: %+v (%v)", base, err)
	}
	for _, test := range []struct {
		name, code string
		entries    []prSourceEntry
		wantWork   bool
	}{
		{"configured", "writer_rehearsal_pending", []prSourceEntry{{"app/" + file, valid}}, true},
		{"none", "writer_cases_not_configured", nil, false},
		{"oversized", "invalid_writer_case_config", []prSourceEntry{{"app/" + file, strings.Repeat(" ", MaxStagedWriterConfigBytes+1)}}, false},
		{"duplicated", "invalid_writer_case_config", []prSourceEntry{{"app/" + file, valid}, {"app/" + file, valid}}, false},
		{"unrelated", "writer_cases_not_configured", []prSourceEntry{{"other/" + file, valid}}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			archive := testPRSourceArchive(t, append([]prSourceEntry{migration,
				{"app/migrations/002.sql", "ALTER TABLE orders ALTER COLUMN quantity TYPE bigint"},
				{"app/" + PRSmokePath, "SELECT true"}}, test.entries...)...)
			head, err := ReadPRSourceWithTrafficPreview(archive, "app", false)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := BuildNamedPRPlan(base, head, attempt, strings.Repeat("a", 40), strings.Repeat("b", 40))
			if err != nil {
				t.Fatalf("advisory writer configuration changed ordinary planning: %v", err)
			}
			setup, work := PlanHostedWriters(plan, head, "app")
			if setup == nil || setup.Code != test.code || setup.Path != "app/migrations/002.sql" ||
				setup.FixturePath != "app/"+file || (work != nil) != test.wantWork {
				t.Fatalf("unexpected writer plan: %+v work=%t", setup, work != nil)
			}
		})
	}
}
