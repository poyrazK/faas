package migrations_test

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
)

// Postgres allows a regex repetition count of at most 255, and only reports a
// larger one when the check runs: the migration applies and every write fails.
func TestSchemaChecksUseValidRegexRepetitionCounts(t *testing.T) {
	raw, err := os.ReadFile("../schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	match := regexp.MustCompile(`!?~\*?\s*'((?:[^']|'')*)'`)
	count := regexp.MustCompile(`\{(\d+)(?:,(\d*))?\}`)
	patterns := 0
	for _, m := range match.FindAllStringSubmatch(string(raw), -1) {
		patterns++
		for _, c := range count.FindAllStringSubmatch(m[1], -1) {
			for _, n := range c[1:] {
				if v, _ := strconv.Atoi(n); v > 255 {
					t.Errorf("pattern %q repeats %d times; Postgres allows 255. Use + and a length check", m[1], v)
				}
			}
		}
	}
	if patterns < 100 {
		t.Fatalf("found only %d patterns in schema.sql; the scan no longer matches its format", patterns)
	}
}

func TestAgeKeyCheckRegexRepetitionMigration(t *testing.T) {
	pool := pgtest.Open(t)
	ctx := t.Context()
	raw, err := migrations.FS.ReadFile("20261225100951100_age_key_check_regex_repetition.sql")
	if err != nil {
		t.Fatal(err)
	}
	up := strings.SplitN(string(raw), "-- +goose Down", 2)[0]
	drops := regexp.MustCompile(`ALTER TABLE (\w+) DROP CONSTRAINT IF EXISTS (\w+);`).FindAllStringSubmatch(up, -1)
	if len(drops) != 14 {
		t.Fatalf("migration replaces %d checks, want 14", len(drops))
	}
	column := func(table string) string {
		m := regexp.MustCompile(`ALTER TABLE ` + table + ` ADD CONSTRAINT \w+\s+CHECK \((\w+) ~`).FindStringSubmatch(up)
		if m == nil {
			t.Fatalf("no new check for %s", table)
		}
		return m[1]
	}
	classic := "age1" + strings.Repeat("q", 58)
	hybrid := "age1pq1" + strings.Repeat("q", 1952)
	for _, d := range drops {
		col := column(d[1])
		if _, err := pool.Exec(ctx, `CREATE TABLE `+d[1]+` (`+col+` text, CONSTRAINT `+d[2]+
			` CHECK (`+col+` ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]{1,2041})$'))`); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO `+d[1]+` VALUES ($1)`, classic); err == nil {
			t.Fatalf("%s: the old check accepted a key; this test no longer reproduces the bug", d[1])
		}
	}
	for range 2 { // the second run is a replay
		if _, err := pool.Exec(ctx, up); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range drops {
		insert := `INSERT INTO ` + d[1] + ` VALUES ($1)`
		for _, ok := range []string{classic, hybrid, "age1pq1" + strings.Repeat("q", 2041)} {
			if _, err := pool.Exec(ctx, insert, ok); err != nil {
				t.Errorf("%s refused a %d-character key: %v", d[1], len(ok), err)
			}
		}
		for _, bad := range []string{"", "age1", classic + "q", "age1pq1", strings.ToUpper(hybrid), "age1pq1" + strings.Repeat("q", 2042)} {
			if _, err := pool.Exec(ctx, insert, bad); err == nil {
				t.Errorf("%s accepted an invalid %d-character key", d[1], len(bad))
			}
		}
	}
}
