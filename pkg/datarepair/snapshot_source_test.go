package datarepair

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261226150000 — a snapshot restores into a server without the
// source's roles, and an operator can leave a large unrelated table out.

func TestSnapshotSourceNamesOnlyRolesTheDumpNeeds(t *testing.T) {
	e, _, _ := fixture(t, 1)
	ctx := t.Context()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	policy, setting, unused := "Policy 'role' "+suffix, "setting_"+suffix, "unused_"+suffix
	var database string
	if err := e.Pool.QueryRow(ctx, `SELECT current_database()`).Scan(&database); err != nil {
		t.Fatal(err)
	}
	quote := func(name string) string { return pgx.Identifier{name}.Sanitize() }
	for _, role := range []string{policy, setting, unused} {
		if _, err := e.Pool.Exec(ctx, `CREATE ROLE `+quote(role)); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		clean := context.WithoutCancel(ctx)
		for _, sql := range []string{`DROP TABLE tenant_rows`, `ALTER ROLE ` + quote(setting) + ` IN DATABASE ` + quote(database) + ` RESET ALL`,
			`DROP ROLE ` + quote(policy), `DROP ROLE ` + quote(setting), `DROP ROLE ` + quote(unused)} {
			if _, err := e.Pool.Exec(clean, sql); err != nil {
				t.Error(err)
			}
		}
	})
	if _, err := e.Pool.Exec(ctx, `CREATE TABLE tenant_rows(id int); ALTER TABLE tenant_rows ENABLE ROW LEVEL SECURITY;
CREATE POLICY mine ON tenant_rows TO `+quote(policy)+` USING (true); CREATE POLICY everyone ON tenant_rows USING (true);
ALTER ROLE `+quote(setting)+` IN DATABASE `+quote(database)+` SET statement_timeout='5s'`); err != nil {
		t.Fatal(err)
	}
	got, err := readSnapshotSource(ctx, e.Pool.Config().ConnConfig, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(got.roles, `\gexec`) != 2 || !strings.Contains(got.roles, "NOLOGIN") || !strings.Contains(got.roles, setting) ||
		!strings.Contains(got.roles, suffix) || strings.Contains(got.roles, unused) || got.excluded != nil {
		t.Fatalf("roles for the restore = %s", got.roles)
	}
	// Existing roles are left alone, so psql must accept the input twice.
	psql, err := exec.LookPath("psql")
	if err != nil {
		t.Skip("psql is not installed")
	}
	cfg := e.Pool.Config().ConnConfig
	cmd := exec.CommandContext(ctx, psql, "-X", "-v", "ON_ERROR_STOP=1", "-q", "-h", cfg.Host, "-p", strconv.Itoa(int(cfg.Port)), "-U", cfg.User, "-d", cfg.Database)
	cmd.Env = append(os.Environ(), "PGPASSWORD="+cfg.Password)
	cmd.Stdin = strings.NewReader("BEGIN;\nDROP POLICY mine ON tenant_rows;\nDROP ROLE " + quote(policy) + ";\n" + got.roles + got.roles +
		"SELECT 1/count(*) FROM pg_roles WHERE rolname=" + "'" + strings.ReplaceAll(policy, "'", "''") + "' AND NOT rolcanlogin;\nROLLBACK;\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("psql refused the role list: %s", out)
	}
}

func TestSnapshotSourceRefusesTablesARepairCouldReach(t *testing.T) {
	e, _, _ := fixture(t, 1)
	ctx := t.Context()
	if _, err := e.Pool.Exec(ctx, `CREATE SCHEMA "Logs"; CREATE TABLE "Logs"."Raw events"(id int PRIMARY KEY);
CREATE TABLE event_details(id int REFERENCES "Logs"."Raw events");
CREATE TABLE sales(product_id bigint REFERENCES products ON DELETE CASCADE);
CREATE VIEW product_names AS SELECT id FROM products; CREATE TABLE parts(id int) PARTITION BY RANGE(id);
CREATE TABLE parts_1 PARTITION OF parts DEFAULT`); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		tables []string
		want   string
	}{
		"both sides of a foreign key":  {[]string{`"Logs"."Raw events"`, "event_details"}, `"Logs"."Raw events" "public"."event_details"`},
		"referenced by a kept table":   {[]string{`"Logs"."Raw events"`}, ""},
		"references the repaired rows": {[]string{"sales"}, ""},
		"enrolled":                     {[]string{"products"}, ""},
		"repair ledger":                {[]string{"gregale_repair.plans"}, ""},
		"view":                         {[]string{"product_names"}, ""},
		"partition":                    {[]string{"parts_1"}, ""},
		"missing":                      {[]string{"event_details", "no_such_table"}, ""},
		"not a name":                   {[]string{"a;b c"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := readSnapshotSource(ctx, e.Pool.Config().ConnConfig, tc.tables)
			if (err == nil) != (tc.want != "") || err == nil && strings.Join(got.excluded, " ") != tc.want {
				t.Fatalf("excluded %q, %v", got.excluded, err)
			}
		})
	}
}

func TestSnapshotPassesSourceFactsAndReportsItsSizeLimit(t *testing.T) {
	program := filepath.Join(t.TempDir(), "pg-dump-fixture")
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(program, []byte("#!/bin/sh\nset -eu\n"+body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write(`case "$*" in *'--exclude-table="Logs"."Raw events"'*) printf 'dump';; *) exit 3;; esac`)
	r := SnapshotExporter{SourceURL: "postgresql://writer@127.0.0.1/catalog?sslmode=disable", DumpBinary: program, ExcludeTables: []string{"logs"},
		readSource: func(_ context.Context, _ *pgx.ConnConfig, tables []string) (snapshotSource, error) {
			if len(tables) != 1 || tables[0] != "logs" {
				t.Errorf("tables = %q", tables)
			}
			return snapshotSource{roles: "roles\n", excluded: []string{`"Logs"."Raw events"`}}, nil
		}}
	if dump, _, err := r.snapshot(t.Context()); err != nil || !bytes.Equal(dump, []byte("roles\ndump")) {
		t.Fatalf("snapshot = %q, %v", dump, err)
	}
	write("head -c " + strconv.Itoa(api.DataRepairMaxSnapshotBytes>>20+1) + "m /dev/zero")
	if _, _, err := r.snapshot(t.Context()); !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "larger than 64 MiB") {
		t.Fatalf("oversized snapshot: %v", err)
	}
}

func TestParseExcludedTables(t *testing.T) {
	if got, err := ParseExcludedTables(" logs.events, audit"); err != nil || strings.Join(got, "|") != "logs.events|audit" {
		t.Fatal(got, err)
	}
	if got, err := ParseExcludedTables(""); err != nil || got != nil {
		t.Fatal(got, err)
	}
	for _, raw := range []string{",", "a,", "a, a", strings.Repeat("t,", api.DataRepairMaxExcludedTables) + "t"} {
		if _, err := ParseExcludedTables(raw); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted %.20q: %v", raw, err)
		}
	}
}
