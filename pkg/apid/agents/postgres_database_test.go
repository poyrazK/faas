// adr: 20261216175400
package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

// Run the reviewed script on a private customer database and read it back
// through the same read-only transaction helper used by managed providers.
func TestAgentPostgresCustomerDatabase(t *testing.T) {
	pool := pgtest.OpenDatabase(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `CREATE TABLE public.orders (id integer PRIMARY KEY, "région" text); INSERT INTO public.orders VALUES (7)`); err != nil {
		t.Fatal(err)
	}
	read := func(ctx context.Context, id string, q managedpostgres.ReadOnlyQueryRequest) (api.ManagedPostgresQueryResponse, error) {
		conn, err := pool.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Release()
		read, err := managedpostgres.RunReadOnlyStatement(ctx, conn.Conn(), q)
		out := api.ManagedPostgresQueryResponse{DatabaseID: id, Rows: read.Rows, RowCount: read.RowCount, Truncated: read.Truncated}
		for _, column := range read.Columns {
			out.Columns = append(out.Columns, api.ManagedPostgresQueryColumn{Name: column.Name, Type: column.Type})
		}
		return out, err
	}
	schema := func(ctx context.Context, id, relation string) (api.ManagedPostgresQueryResponse, error) {
		q := managedpostgres.ReadOnlyQueryRequest{SQL: api.ManagedPostgresSchemaSQL,
			MaxRows: managedpostgres.QueryMaxRows, MaxBytes: managedpostgres.QueryMaxValueBytes}
		if relation != "" {
			q.SQL, q.Args = api.ManagedPostgresRelationSchemaSQL, []any{relation}
		}
		return read(ctx, id, q)
	}
	migrationSchema := func(ctx context.Context, id string) (api.ManagedPostgresQueryResponse, error) {
		return read(ctx, id, managedpostgres.ReadOnlyQueryRequest{
			SQL: api.ManagedPostgresMigrationSchemaSQL, MaxRows: 100, MaxBytes: managedpostgres.QueryMaxValueBytes,
		})
	}
	exercisePostgresApproval(t, migrationSchema, func(script []byte) {
		conn, err := pool.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Release()
		// Simulate DDL after the API has prepared the reviewed task.
		for _, change := range []struct{ alter, undo string }{
			{"ADD COLUMN changed integer", "DROP COLUMN changed"},
			{"ALTER COLUMN id SET DEFAULT 9", "ALTER COLUMN id DROP DEFAULT"},
			{"ADD CONSTRAINT positive_id CHECK (id > 0)", "DROP CONSTRAINT positive_id"},
		} {
			if _, err := conn.Exec(ctx, "ALTER TABLE public.orders "+change.alter); err != nil {
				t.Fatal(err)
			}
			_, err = conn.Exec(ctx, string(script))
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "55000" {
				t.Fatalf("stale review after %s: %v", change.alter, err)
			}
			if _, err := conn.Exec(ctx, "ROLLBACK; ALTER TABLE public.orders "+change.undo); err != nil {
				t.Fatal(err)
			}
		}
		// Move the original out of the public catalog and substitute an
		// ordinary table with the same visible schema.
		if _, err := conn.Exec(ctx, `CREATE SCHEMA held;
			ALTER TABLE public.orders SET SCHEMA held;
			CREATE TABLE public.orders (id integer PRIMARY KEY, "région" text)`); err != nil {
			t.Fatal(err)
		}
		_, err = conn.Exec(ctx, string(script))
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "55000" {
			t.Fatalf("review accepted a replacement table: %v", err)
		}
		if _, err := conn.Exec(ctx, "ROLLBACK; DROP TABLE public.orders; ALTER TABLE held.orders SET SCHEMA public"); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(ctx, string(script)); err != nil {
			t.Fatal(err)
		}
	})
	c, _, b, call := pgFixture(t)
	c.Postgres.Query = func(ctx context.Context, id string, q api.ManagedPostgresQueryRequest) (api.ManagedPostgresQueryResponse, error) {
		return read(ctx, id, managedpostgres.ReadOnlyQueryRequest{SQL: q.SQL, MaxRows: q.MaxRows, MaxBytes: managedpostgres.QueryMaxValueBytes})
	}
	query := func(sql string) string {
		return call("query_postgres", map[string]any{"database_id": b.ID, "sql": sql})
	}
	for _, sql := range []string{"INSERT INTO public.orders (id) VALUES (8)", "SELECT 1; SELECT 2"} {
		if body := query(sql); !strings.Contains(body, "unavailable") {
			t.Fatal(body)
		}
	}
	raw := query("SELECT id, note FROM public.orders")
	var out api.ManagedPostgresQueryResponse
	if json.Unmarshal([]byte(raw), &out) != nil || len(out.Rows) != 1 || len(out.Rows[0]) != 2 || *out.Rows[0][0] != "7" || out.Rows[0][1] != nil || out.Columns[1].Type != "text" {
		t.Fatal(raw)
	}
	columns := make([]string, managedpostgres.QueryMaxRows)
	for i := range columns {
		columns[i] = fmt.Sprintf("field_%d integer", i)
	}
	if _, err := pool.Exec(ctx, "CREATE TABLE public.unrelated ("+strings.Join(columns, ",")+")"); err != nil {
		t.Fatal(err)
	}
	c.Postgres.Schema = schema
	full, err := schema(ctx, b.ID, "")
	if err != nil || !full.Truncated {
		t.Fatalf("expected the full catalog to hit its row limit, truncated=%t: %v", full.Truncated, err)
	}
	body := call("get_postgres_schema", map[string]any{"database_id": b.ID, "relation": "orders"})
	if !strings.Contains(body, `"name":"note"`) || !strings.Contains(body, "primary_key") ||
		!strings.Contains(body, `"catalog_truncated":false`) || strings.Contains(body, "unrelated") {
		t.Fatal(body)
	}
}
