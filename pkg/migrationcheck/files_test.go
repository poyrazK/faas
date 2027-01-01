package migrationcheck

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func archive(t *testing.T, files ...string) *bytes.Buffer {
	t.Helper()
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	w := tar.NewWriter(gz)
	for i := 0; i < len(files); i += 2 {
		if err := w.WriteHeader(&tar.Header{Name: files[i], Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(files[i+1]))}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(files[i+1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(w.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	return &out
}

// adr: 20261227090000
func TestMigrationPaths(t *testing.T) {
	for path, want := range map[string]bool{
		"migrations/001_init.sql":                        true,
		"migrations/001_init.up.sql":                     true,
		"migrations/001_init.down.sql":                   false,
		"prisma/migrations/20260101_x/migration.sql":     true,
		"drizzle/0000_x.sql":                             true,
		"src/main/resources/db/migration/V1__init.sql":   true,
		"src/main/resources/db/migration/U1__init.sql":   false,
		"src/main/resources/db/migration/users__all.sql": true,
		"db/migrate/1.SQL":                               true,
		"db/schema.sql":                                  false,
		"migrations/seed.js":                             false,
		"node_modules/lib/migrations/1.sql":              false,
		"tests/migrations/1.sql":                         false,
		".cache/migrations/1.sql":                        false,
	} {
		if got := isMigrationPath(path); got != want {
			t.Errorf("%s = %t, want %t", path, got, want)
		}
	}
}

func TestForwardSQL(t *testing.T) {
	const goose = "-- +goose Up\nCREATE TABLE a ();\n-- +goose Down\nDROP TABLE a;\n"
	if got, want := forwardSQL(goose), "-- +goose Up\nCREATE TABLE a ();\n\n\n"; got != want {
		t.Errorf("goose = %q, want %q", got, want)
	}
	const dbmate = "-- migrate:up\nSELECT 1;\n--   migrate:down\nDROP TABLE a;"
	if got := forwardSQL("-- migrate:down\nDROP TABLE a;\n-- migrate:up\nSELECT 1;"); got != "\n\n-- migrate:up\nSELECT 1;" {
		t.Errorf("down first = %q", got)
	}
	if got := forwardSQL(dbmate); strings.Contains(got, "DROP") {
		t.Errorf("dbmate = %q", got)
	}
}

func TestReadArchive(t *testing.T) {
	ctx := context.Background()
	names := func(files []File) string {
		var out []string
		for _, f := range files {
			out = append(out, fmt.Sprintf("%s new=%t unread=%t", f.Path, f.New, f.Unread))
		}
		return strings.Join(out, "|")
	}
	old, err := ReadArchive(ctx, archive(t, "./migrations/1.sql", "SELECT 1;"), "", nil)
	if err != nil || names(old) != "migrations/1.sql new=false unread=false" || old[0].SQL != "" {
		t.Fatalf("without a baseline = %+v, %v", old, err)
	}
	known := map[string]bool{old[0].Hash: true}
	files, err := ReadArchive(ctx, archive(t, "migrations/3.sql", strings.Repeat("-", api.MigrationCheckMaxFileBytes+1),
		"migrations/2.sql", "SELECT 2;", "migrations/01.sql", "SELECT 1;", "migrations/4.sql", "\xff"), ".", known)
	if err != nil || names(files) != "migrations/01.sql new=false unread=false|migrations/2.sql new=true unread=false|migrations/3.sql new=true unread=true|migrations/4.sql new=true unread=true" ||
		files[1].SQL != "SELECT 2;" {
		t.Fatalf("against a baseline = %q, %v", names(files), err)
	}
	monorepo := []string{"apps/web/migrations/1.sql", "SELECT 1;", "packages/db/migrations/1.sql", "SELECT 2;", "apps/api/main.go", ""}
	if files, err = ReadArchive(ctx, archive(t, monorepo...), "apps/web", nil); err != nil || names(files) != "apps/web/migrations/1.sql new=false unread=false" {
		t.Fatalf("an app with migrations = %q, %v", names(files), err)
	}
	if files, err = ReadArchive(ctx, archive(t, monorepo[2:]...), "apps/api", nil); err != nil || names(files) != "packages/db/migrations/1.sql new=false unread=false" {
		t.Fatalf("an app with a shared database package = %q, %v", names(files), err)
	}
	var many []string
	for i := range api.MigrationCheckMaxFiles + 1 {
		many = append(many, fmt.Sprintf("migrations/%d.sql", i), "")
	}
	if _, err := ReadArchive(ctx, archive(t, many...), "", nil); !errors.Is(err, ErrTooManyFiles) {
		t.Fatalf("too many files: %v", err)
	}
	if _, err := ReadArchive(ctx, strings.NewReader("not gzip"), "", nil); err == nil {
		t.Fatal("a broken archive was read")
	}
}

// adr: 20261227090000
func TestComparePaths(t *testing.T) {
	want := []string{"m/1_a.sql", "m/2_b.sql", "m/002_c.sql", "m/10_a.sql", "m/V1_2__a.sql", "m/V1_10__a.sql", "m/V1_10__a.sql.sql"}
	got := slices.Clone(want)
	slices.Reverse(got)
	slices.SortFunc(got, comparePaths)
	if !slices.Equal(got, want) {
		t.Fatalf("order = %q, want %q", got, want)
	}
}

func TestAnalyzeKnowsOlderTables(t *testing.T) {
	const sql = "CREATE TABLE IF NOT EXISTS users (id int); CREATE INDEX i ON users (id);"
	for name, tc := range map[string]struct {
		old  File
		want string
	}{
		"named before":  {File{Old: "CREATE TABLE Users (id int);"}, api.MigrationCheckRisky},
		"not named":     {File{Old: "CREATE TABLE users_old (id int);"}, api.MigrationCheckClear},
		"old file lost": {File{OldUnread: true}, api.MigrationCheckRisky},
	} {
		var out state.MigrationCheckRecord
		analyze(context.Background(), []File{tc.old, {Path: "2.sql", New: true, SQL: sql}}, &out)
		if out.Status != tc.want {
			t.Errorf("%s = %s %+v, want %s", name, out.Status, out.Risks, tc.want)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out state.MigrationCheckRecord
	if analyze(ctx, []File{{Path: "2.sql", New: true, SQL: sql}}, &out); len(out.Unread) != 1 {
		t.Fatalf("out of time = %+v, want the file listed as unread", out)
	}
}
