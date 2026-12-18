// adr: 20261117215858
package managedpostgres

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
)

func TestDataAPICatalogPreviewAgainstPostgres(t *testing.T) {
	pool := pgtest.OpenDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := pool.Exec(ctx, `CREATE TABLE public.catalog_preview_test (secret text); INSERT INTO public.catalog_preview_test VALUES ('customer-row-must-not-appear'); ALTER TABLE public.catalog_preview_test ENABLE ROW LEVEL SECURITY; CREATE POLICY catalog_preview_policy ON public.catalog_preview_test FOR SELECT USING (true)`); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig.Copy())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	result, err := RunReadOnlyStatement(ctx, conn, ReadOnlyQueryRequest{SQL: api.DataAPICatalogPreviewSQL, MaxRows: QueryMaxRows, MaxBytes: QueryMaxValueBytes})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Columns) != 12 || result.Truncated {
		t.Fatalf("unexpected result: %+v", result)
	}
	var found bool
	for _, row := range result.Rows {
		for _, value := range row {
			if value != nil && strings.Contains(*value, "customer-row-must-not-appear") {
				t.Fatal("customer row returned")
			}
		}
		if row[3] != nil && *row[3] == "catalog_preview_test" {
			found = true
			if *row[4] != "r" || *row[5] != "t" || *row[10] != "1" {
				t.Fatalf("unexpected table metadata: %+v", row)
			}
		}
	}
	if !found {
		t.Fatal("table metadata missing")
	}
}

func TestManagedPostgresSchemaAgainstPostgres(t *testing.T) {
	pool := pgtest.OpenDatabase(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `
		CREATE TABLE public."Orders" (id bigint, note text, PRIMARY KEY (id));
		CREATE INDEX orders_note ON public."Orders" (note) WHERE note IS NOT NULL;
		INSERT INTO public."Orders" VALUES (1, 'customer-row-must-not-appear');
		CREATE TABLE public.empty_table ();
		CREATE SCHEMA unrelated;
		CREATE TABLE unrelated.invisible_in_snapshot (id integer);
	`); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig.Copy())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	result, err := RunReadOnlyStatement(ctx, conn, ReadOnlyQueryRequest{SQL: api.ManagedPostgresSchemaSQL, MaxRows: QueryMaxRows, MaxBytes: QueryMaxValueBytes})
	if err != nil || result.Truncated || len(result.Columns) != 4 {
		t.Fatalf("unexpected catalog %+v %v", result, err)
	}
	objects := make(map[[3]string]string)
	for _, row := range result.Rows {
		if len(row) != 4 || row[0] == nil || row[1] == nil || row[2] == nil || row[3] == nil {
			t.Fatalf("unexpected row %+v", row)
		}
		if *row[1] == "invisible_in_snapshot" || strings.Contains(*row[3], "customer-row-must-not-appear") {
			t.Fatal("unrelated schema or customer row returned")
		}
		objects[[3]string{*row[0], *row[1], *row[2]}] = *row[3]
	}
	for _, expected := range []struct {
		key        [3]string
		definition string
	}{
		{[3]string{"schema", "", "public"}, ""},
		{[3]string{"relation", "empty_table", ""}, "r"},
		{[3]string{"column", "Orders", "id"}, "bigint NOT NULL (position 1)"},
		{[3]string{"primary_key", "Orders", "Orders_pkey"}, "PRIMARY KEY (id)"},
		{[3]string{"index", "Orders", "orders_note"}, `ON public."Orders" USING btree (note) WHERE (note IS NOT NULL)`},
	} {
		if got, ok := objects[expected.key]; !ok || !strings.Contains(got, expected.definition) {
			t.Errorf("metadata for %q = %q, expected %q", expected.key, got, expected.definition)
		}
	}
}

func TestRunReadOnlyStatementAgainstPostgres(t *testing.T) {
	pool := pgtest.OpenDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if _, err := pool.Exec(ctx, `CREATE TABLE agent_query_rows (id int PRIMARY KEY, note text); INSERT INTO agent_query_rows SELECT g, CASE WHEN g = 2 THEN NULL ELSE 'row ' || g END FROM generate_series(1, 5) g`); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig.Copy())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	run := func(sql string, maxRows, maxBytes int) (ReadOnlyQueryResult, error) {
		return RunReadOnlyStatement(ctx, conn, ReadOnlyQueryRequest{SQL: sql, MaxRows: maxRows, MaxBytes: maxBytes})
	}

	got, err := run(`SELECT id, note FROM agent_query_rows ORDER BY id`, 3, QueryMaxValueBytes)
	if err != nil {
		t.Fatal(err)
	}
	if got.RowCount != 3 || !got.Truncated || len(got.Columns) != 2 || got.Columns[0].Type != "int4" || *got.Rows[0][0] != "1" || got.Rows[1][1] != nil {
		t.Fatalf("result = %+v", got)
	}
	if got, err = run(`SELECT note FROM agent_query_rows ORDER BY id`, 10, 10); err != nil || got.RowCount != 3 || !got.Truncated { // "row 1", NULL, "row 3" fill 10 bytes
		t.Fatalf("byte cap: %+v %v", got, err)
	}

	// A capped result ends the statement instead of draining the rest.
	start := time.Now()
	if got, err = run(`SELECT a.g, repeat('x', 100) FROM generate_series(1, 20000) a(g), generate_series(1, 20000) b(g)`, 1, QueryMaxValueBytes); err != nil || got.RowCount != 1 || !got.Truncated {
		t.Fatalf("large capped query: %+v %v", got, err)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("capped query took %s; the statement kept running", took)
	}

	var queryErr *QueryError
	for sql, state := range map[string]string{
		`DELETE FROM agent_query_rows`:                            "25006", // read-only transaction
		`CREATE TABLE agent_query_new (id int)`:                   "25006",
		`SELECT 1; DELETE FROM agent_query_rows`:                  "42601", // one statement only
		`SELECT pg_sleep(10)`:                                     "57014", // statement timeout
		`SELECT missing_column FROM agent_query_rows`:             "42703",
		`SET TRANSACTION READ WRITE`:                              "25001",
		`SELECT set_config('transaction_read_only', 'off', true)`: "25001",
	} {
		_, err := run(sql, 10, QueryMaxValueBytes)
		if !errors.As(err, &queryErr) || queryErr.SQLState != state {
			t.Errorf("%s: err = %v, want SQLSTATE %s", sql, err, state)
		}
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_query_rows`).Scan(&count); err != nil || count != 5 {
		t.Fatalf("rows after refused writes = %d %v", count, err)
	}
	// The connection is still usable after errors, and nothing leaked out of
	// the rolled-back transactions.
	var timeout, readOnly string
	if err := conn.QueryRow(ctx, `SELECT current_setting('statement_timeout'), current_setting('transaction_read_only')`).Scan(&timeout, &readOnly); err != nil || timeout != "0" || readOnly != "off" {
		t.Fatalf("session settings leaked: timeout=%q read_only=%q %v", timeout, readOnly, err)
	}
}

func TestValidateQuerySQL(t *testing.T) {
	for _, sql := range []string{"", "   ", "select 1\x00", strings.Repeat("x", QueryMaxSQLBytes+1)} {
		if ValidateQuerySQL(sql) == nil {
			t.Errorf("accepted %q", sql[:min(len(sql), 20)])
		}
	}
	if err := ValidateQuerySQL("select 1"); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreDrillQueriesUseBoundKeysAndRejectFilteredRows(t *testing.T) {
	pool := pgtest.OpenDatabase(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `
		CREATE TABLE public.drill_integers (id bigint PRIMARY KEY);
		INSERT INTO public.drill_integers VALUES (1001);
		CREATE VIEW public.drill_view AS SELECT id FROM public.drill_integers WHERE false;
		CREATE TABLE public.drill_text (id text PRIMARY KEY);
		INSERT INTO public.drill_text VALUES ('customer''s marker');
	`); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig.Copy())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	for _, test := range []struct {
		table, kind, key, status, code string
	}{
		{"public.drill_integers", api.RestoreDrillRowExists, "1001", "passed", "restore_drill_row_check_passed"},
		{"public.drill_integers", api.RestoreDrillRowAbsent, "1002", "passed", "restore_drill_row_check_passed"},
		{"public.drill_integers", api.RestoreDrillRowExists, "1002", "failed", "restore_drill_row_missing"},
		{"public.drill_text", api.RestoreDrillRowExists, "customer's marker", "passed", "restore_drill_row_check_passed"},
		{"public.drill_view", api.RestoreDrillRowAbsent, "1001", "error", "restore_drill_row_check_unavailable"},
	} {
		check := api.ManagedPostgresRestoreDrillRowCheck{Name: "marker", Kind: test.kind, Table: test.table, KeyColumn: "id", KeyValue: test.key}
		result, err := RunReadOnlyStatement(ctx, conn, restoreDrillRowQuery(check))
		verdict := restoreDrillRowVerdict(check, result, err)
		if verdict.Status != test.status || verdict.Code != test.code {
			t.Errorf("%s %s: got %+v, want %s %s (%v)", test.kind, test.table, verdict, test.status, test.code, err)
		}
	}

	// A domain over a pg_catalog type keeps the pg_catalog operator; a base
	// type from outside pg_catalog (citext) is refused, not compared as text.
	if _, err := pool.Exec(ctx, `
		CREATE DOMAIN public.drill_label AS text;
		CREATE TABLE public.drill_domain (id public.drill_label PRIMARY KEY);
		INSERT INTO public.drill_domain VALUES ('marker');
	`); err != nil {
		t.Fatal(err)
	}
	keyChecks := []struct{ table, key, status, code string }{
		{"public.drill_domain", "marker", "passed", "restore_drill_row_check_passed"},
	}
	if _, err := pool.Exec(ctx, `
		CREATE EXTENSION IF NOT EXISTS citext WITH SCHEMA public;
		CREATE TABLE public.drill_citext (id public.citext PRIMARY KEY);
		INSERT INTO public.drill_citext VALUES ('alice@example.com');
	`); err != nil {
		t.Logf("citext unavailable, skipping its case: %v", err)
	} else {
		keyChecks = append(keyChecks, struct{ table, key, status, code string }{
			"public.drill_citext", "Alice@example.com", "error", "restore_drill_key_type_unsupported"})
	}
	for _, test := range keyChecks {
		check := api.ManagedPostgresRestoreDrillRowCheck{Name: "marker", Kind: api.RestoreDrillRowExists, Table: test.table, KeyColumn: "id", KeyValue: test.key}
		result, err := RunReadOnlyStatement(ctx, conn, restoreDrillRowQuery(check))
		if verdict := restoreDrillRowVerdict(check, result, err); verdict.Status != test.status || verdict.Code != test.code {
			t.Errorf("%s: got %+v, want %s %s (%v)", test.table, verdict, test.status, test.code, err)
		}
	}

	if _, err := conn.Exec(ctx, `ALTER TABLE public.drill_integers ENABLE ROW LEVEL SECURITY; SET ROLE pg_read_all_data`); err != nil {
		t.Fatal(err)
	}
	check := api.ManagedPostgresRestoreDrillRowCheck{Name: "marker", Kind: api.RestoreDrillRowAbsent,
		Table: "public.drill_integers", KeyColumn: "id", KeyValue: "1001"}
	result, err := RunReadOnlyStatement(ctx, conn, restoreDrillRowQuery(check))
	if verdict := restoreDrillRowVerdict(check, result, err); verdict.Status != "error" {
		t.Fatalf("RLS filtered an existing row into an absence verdict: %+v", verdict)
	}
}
