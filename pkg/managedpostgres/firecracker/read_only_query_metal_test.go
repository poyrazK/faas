//go:build metal && linux

// adr: 1027, 20261117215858
package firecracker

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

// `postgres query` and the customer restore drill on a database VM, through
// pgproxy: a parked database wakes, the statement can only read, its caps
// and timeout end it, and a restored copy answers a drill's row check.
func TestMetalReadOnlyQueries(t *testing.T) {
	workdir, base := os.Getenv("FAAS_DBVM_WORKDIR"), os.Getenv("FAAS_DBVM_BASE")
	if workdir == "" || base == "" {
		t.Skip("set FAAS_DBVM_WORKDIR and FAAS_DBVM_BASE to run the driver metal test")
	}
	st := newMetalStack(t, workdir, base)
	p, connect := st.p, connectThroughProxy(st.proxyAddr)
	p.WithConnector(connect)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	source, target := uuid.NewString(), uuid.NewString()
	t.Cleanup(func() {
		_ = st.sched.Delete(context.Background(), target)
		_ = st.sched.Delete(context.Background(), source)
	})
	spec := devSpec()
	spec.RestoreWindowSeconds = 3600
	provisionReady(ctx, t, p, managedpostgres.ProvisionRequest{ResourceID: source, Spec: spec})
	migrate := func(sql string) {
		t.Helper()
		m, err := p.IssueCredentials(ctx, managedpostgres.CredentialRequest{ProviderResourceID: source, IdentityKey: "mig", Access: managedpostgres.CredentialMigration})
		if err != nil {
			t.Fatal(err)
		}
		conn, err := connect(ctx, m)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close(ctx) }()
		if _, err := conn.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	query := func(id, sql string, maxRows int) (managedpostgres.ReadOnlyQueryResult, error) {
		return p.QueryReadOnly(ctx, managedpostgres.ReadOnlyQueryRequest{ProviderResourceID: id, SQL: sql, MaxRows: maxRows, MaxBytes: managedpostgres.QueryMaxValueBytes})
	}
	one := func(id, sql string) string {
		t.Helper()
		got, err := query(id, sql, 1)
		if err != nil || len(got.Rows) != 1 || got.Rows[0][0] == nil {
			t.Fatalf("%s = %+v, %v", sql, got, err)
		}
		return *got.Rows[0][0]
	}
	migrate(`CREATE TABLE orders (id bigint PRIMARY KEY, note text); INSERT INTO orders SELECT n, 'order ' || n FROM generate_series(1, 5000) n;
 CREATE SCHEMA private; CREATE TABLE private.keys (v text); INSERT INTO private.keys VALUES ('hidden')`)

	if err := st.sched.Park(ctx, source); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if got := one(source, "SELECT count(*) FROM orders"); got != "5000" {
		t.Fatalf("count on a parked database = %s", got)
	}
	t.Logf("first query on a parked database: %v", time.Since(started).Round(time.Millisecond))

	for _, tc := range []struct{ sql, state string }{
		{"INSERT INTO orders VALUES (0, 'x')", "25006"},
		{"CREATE TABLE evil (id int)", "25006"},
		{"SELECT v FROM private.keys", "42501"},
		{"SELECT 1; SELECT 2", "42601"},
		{"SELEC 1", "42601"},
		{"SELECT pg_sleep(60)", "57014"},
	} {
		started := time.Now()
		_, err := query(source, tc.sql, 1)
		var queryErr *managedpostgres.QueryError
		if !errors.As(err, &queryErr) || queryErr.SQLState != tc.state || time.Since(started) > 15*time.Second {
			t.Errorf("%s = %v after %v, want SQLSTATE %s", tc.sql, err, time.Since(started), tc.state)
		}
	}
	// The row cap cancels the rest of the statement through the proxy. In
	// FROM, generate_series would build every row before the first.
	started = time.Now()
	got, err := query(source, "SELECT generate_series(1, 1000000000)", 10)
	if err != nil || got.RowCount != 10 || !got.Truncated {
		t.Fatalf("capped query = %d rows, truncated %v, %v", got.RowCount, got.Truncated, err)
	}
	t.Logf("capped query: %v", time.Since(started).Round(time.Millisecond))

	// A SECURITY DEFINER function open to everyone reads as its owner.
	migrate(`CREATE FUNCTION public.peek() RETURNS text LANGUAGE sql SECURITY DEFINER AS 'SELECT v FROM private.keys';
 GRANT EXECUTE ON FUNCTION public.peek() TO PUBLIC`)
	if _, err := query(source, "SELECT public.peek()", 1); !errors.Is(err, managedpostgres.ErrConflict) {
		t.Fatalf("query with a public SECURITY DEFINER function = %v, want ErrConflict", err)
	}
	migrate("DROP FUNCTION public.peek()")

	// A customer drill: restore to before a delete, then check a row.
	time.Sleep(1100 * time.Millisecond)
	point := time.Now().UTC().Truncate(time.Microsecond)
	time.Sleep(1100 * time.Millisecond)
	migrate("DELETE FROM orders WHERE id = 42")
	restore := managedpostgres.RestoreRequest{ResourceID: target, SourceResourceID: source, Spec: spec, PointInTime: point, IdempotencyKey: "drill"}
	obs, err := p.Restore(ctx, restore)
	for err == nil && obs.Status == managedpostgres.ProviderStatusPending {
		time.Sleep(250 * time.Millisecond)
		obs, err = p.Inspect(ctx, target)
	}
	if err != nil || obs.Status != managedpostgres.ProviderStatusReady {
		t.Fatalf("restore: %+v, %v", obs, err)
	}
	for id, want := range map[string]string{source: "f", target: "t"} {
		got, err := p.QueryReadOnly(ctx, managedpostgres.ReadOnlyQueryRequest{ProviderResourceID: id, SQL: `SELECT EXISTS (SELECT 1 FROM "public"."orders" WHERE "id" = $1)`,
			Arguments: []string{"42"}, RestoreDrillTable: `"public"."orders"`, RestoreDrillKey: "id", MaxRows: 1, MaxBytes: 16})
		if err != nil || len(got.Rows) != 1 || *got.Rows[0][0] != want {
			t.Errorf("row 42 in %s = %+v, %v, want %s", id, got, err, want)
		}
	}
}
