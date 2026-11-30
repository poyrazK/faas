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
		prSourceEntry{"service/" + PRFixturePath, "trusted seed"}, prSourceEntry{"service/" + PRSmokePath, "base smoke"})
	headFiles := append(migrations, prSourceEntry{"service/" + PRConfigPath, `{"source_database_id":"untrusted"}`},
		prSourceEntry{"service/" + PRFixturePath, "untrusted seed"}, prSourceEntry{"service/" + PRSmokePath, "head smoke"},
		prSourceEntry{"service/migrations/003.sql", "third"})
	base, err := ReadPRSource(testPRSourceArchive(t, baseFiles...), "service", true)
	if err != nil || base.Config == nil || base.Config.SourceDatabaseID != "trusted" || base.Fixture != "trusted seed" {
		t.Fatalf("trusted inputs: %+v %v", base, err)
	}
	head, err := ReadPRSource(testPRSourceArchive(t, headFiles...), "service", false)
	if err != nil || head.Config != nil || head.Fixture != "" || head.Smoke != "head smoke" {
		t.Fatalf("candidate inputs: %+v %v", head, err)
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
