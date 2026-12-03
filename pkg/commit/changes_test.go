// adr: 20261112140000
package commit

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
)

func TestValidateChangeFeeds(t *testing.T) {
	ok := ChangeFeed{Name: "orders", Table: "public.orders", Columns: []string{"id", "status"}}
	for _, tc := range []struct {
		name  string
		feeds []ChangeFeed
		valid bool
	}{
		{"one", []ChangeFeed{ok}, true},
		{"ops", []ChangeFeed{{Name: "o", Table: "o", Columns: []string{"id"}, Operations: []string{"insert", "delete"}}}, true},
		{"none", nil, false},
		{"upper-name", []ChangeFeed{{Name: "Orders", Table: "o", Columns: []string{"id"}}}, false},
		{"long-name", []ChangeFeed{{Name: strings.Repeat("a", 41), Table: "o", Columns: []string{"id"}}}, false},
		{"no-table", []ChangeFeed{{Name: "o", Columns: []string{"id"}}}, false},
		{"control-table", []ChangeFeed{{Name: "o", Table: "o\n", Columns: []string{"id"}}}, false},
		{"no-columns", []ChangeFeed{{Name: "o", Table: "o"}}, false},
		{"dup-column", []ChangeFeed{{Name: "o", Table: "o", Columns: []string{"id", "id"}}}, false},
		{"long-column", []ChangeFeed{{Name: "o", Table: "o", Columns: []string{strings.Repeat("c", 64)}}}, false},
		{"bad-op", []ChangeFeed{{Name: "o", Table: "o", Columns: []string{"id"}, Operations: []string{"truncate"}}}, false},
		{"dup-op", []ChangeFeed{{Name: "o", Table: "o", Columns: []string{"id"}, Operations: []string{"insert", "insert"}}}, false},
		{"dup-feed", []ChangeFeed{ok, ok}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateChangeFeeds(tc.feeds); (err == nil) != tc.valid {
				t.Fatalf("valid=%v err=%v", tc.valid, err)
			}
		})
	}
	many := make([]ChangeFeed, MaxChangeFeeds+1)
	for i := range many {
		many[i] = ChangeFeed{Name: "f" + strings.Repeat("a", i), Table: "t", Columns: []string{"id"}}
	}
	if ValidateChangeFeeds(many) == nil {
		t.Fatal("more than MaxChangeFeeds feeds accepted")
	}
}

func TestChangesRelayRoleAndURL(t *testing.T) {
	id := uuid.New()
	role, err := ChangesRelayRole(id.String())
	if err != nil || !strings.HasPrefix(role, ChangesRelayRolePrefix) || len(role) > 63 {
		t.Fatalf("role=%q err=%v", role, err)
	}
	if _, err := ChangesRelayRole("not-a-uuid"); err == nil {
		t.Fatal("non-UUID source accepted")
	}
	raw, err := ChangesRelayURL("db.example.com", 0, "shop", role, "p@ss/word")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(raw, "sslmode=verify-full") || !strings.Contains(raw, ":5432/shop") {
		t.Fatalf("url %q", raw)
	}
}

// changesFixture is a database with an orders table written by a role that
// holds no privilege on the outbox.
func changesFixture(t *testing.T) (*pgxpool.Pool, string) {
	t.Helper()
	pool := pgtest.OpenDatabase(t)
	ctx := t.Context()
	writer := "writer_" + strings.ReplaceAll(uuid.NewString()[:8], "-", "")
	for _, stmt := range []string{
		`CREATE TABLE public.orders (id int PRIMARY KEY, status text NOT NULL, total int, secret text)`,
		`CREATE TABLE public.invoices (id int PRIMARY KEY, amount int)`,
		`CREATE TABLE public.nokey (id int)`,
		`CREATE ROLE ` + writer + ` NOLOGIN`,
		`GRANT INSERT, UPDATE, DELETE, SELECT ON public.orders, public.invoices TO ` + writer,
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DROP OWNED BY `+writer)
		_, _ = pool.Exec(context.Background(), `DROP ROLE IF EXISTS `+writer)
	})
	return pool, writer
}

func install(t *testing.T, pool *pgxpool.Pool, in ChangesInstall) (ChangesInstallResult, error) {
	t.Helper()
	ctx := t.Context()
	if in.RelayPassword == "" && !in.PreserveRelayPassword {
		pw, err := NewRelayPassword()
		if err != nil {
			t.Fatal(err)
		}
		in.RelayPassword = pw
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	res, err := InstallChanges(ctx, tx, in)
	if err != nil {
		return res, err
	}
	role := res.RelayRole
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DROP OWNED BY `+role)
		_, _ = pool.Exec(context.Background(), `DROP ROLE IF EXISTS `+role)
	})
	return res, tx.Commit(ctx)
}

// asRole runs stmt as role inside a transaction that is rolled back on error.
func asRole(ctx context.Context, pool *pgxpool.Pool, role string, stmts ...string) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+pgx.Identifier{role}.Sanitize()); err != nil {
		return err
	}
	for _, s := range stmts {
		if _, err := tx.Exec(ctx, s); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

type outboxRow struct {
	Type    string
	Payload map[string]any
}

func outboxRows(t *testing.T, pool *pgxpool.Pool) []outboxRow {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT event_type, payload FROM public.gregale_outbox ORDER BY created_at, event_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []outboxRow
	for rows.Next() {
		var r outboxRow
		var raw []byte
		if err := rows.Scan(&r.Type, &raw); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &r.Payload); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPostgresChangesCaptureFromUngrantedWriter(t *testing.T) {
	pool, writer := changesFixture(t)
	ctx := t.Context()
	source := uuid.NewString()
	res, err := install(t, pool, ChangesInstall{SourceID: source, Feeds: []ChangeFeed{
		{Name: "orders", Table: "public.orders", Columns: []string{"id", "status", "total"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	// The writer has no outbox grant; capture must not refuse its writes.
	if err := asRole(ctx, pool, writer,
		`INSERT INTO public.orders VALUES (1, 'new', 10, 's1')`,
		`UPDATE public.orders SET status = 'paid' WHERE id = 1`,
		`UPDATE public.orders SET secret = 's2' WHERE id = 1`, // not allowlisted: no event
		`DELETE FROM public.orders WHERE id = 1`,
	); err != nil {
		t.Fatal(err)
	}
	got := outboxRows(t, pool)
	wantTypes := []string{"database.orders.insert", "database.orders.update", "database.orders.delete"}
	if len(got) != len(wantTypes) {
		t.Fatalf("got %d events, want %d: %+v", len(got), len(wantTypes), got)
	}
	for i, w := range wantTypes {
		if got[i].Type != w {
			t.Fatalf("event %d type %q, want %q", i, got[i].Type, w)
		}
		b, _ := json.Marshal(got[i].Payload)
		if strings.Contains(string(b), "secret") || strings.Contains(string(b), "s1") {
			t.Fatalf("event %d leaks a column that is not allowlisted: %s", i, b)
		}
		if got[i].Payload["table"] != "public.orders" || got[i].Payload["feed"] != "orders" {
			t.Fatalf("event %d identity: %s", i, b)
		}
		if key, _ := got[i].Payload["key"].(map[string]any); key["id"] != float64(1) {
			t.Fatalf("event %d key: %s", i, b)
		}
	}
	if got[0].Payload["before"] != nil || got[2].Payload["after"] != nil {
		t.Fatalf("insert before / delete after must be null: %+v", got)
	}
	upd := got[1].Payload
	if upd["before"].(map[string]any)["status"] != "new" || upd["after"].(map[string]any)["status"] != "paid" {
		t.Fatalf("update images: %+v", upd)
	}
	// Writers cannot forge change events.
	if err := asRole(ctx, pool, writer, `INSERT INTO public.gregale_outbox(event_id,event_type,payload) VALUES (gen_random_uuid(),'database.orders.insert','{}')`); err == nil {
		t.Fatal("a writer without a grant inserted into the outbox")
	}
	// The relay role reads, deletes and writes delivery columns only.
	if err := asRole(ctx, pool, res.RelayRole,
		`SELECT event_id FROM public.gregale_outbox FOR UPDATE SKIP LOCKED`,
		`UPDATE public.gregale_outbox SET lease_token = gen_random_uuid(), attempts = attempts + 1`,
		`SELECT source_id FROM public.gregale_commit_binding`,
	); err != nil {
		t.Fatalf("relay role lacks delivery access: %v", err)
	}
	for _, forbidden := range []string{
		`UPDATE public.gregale_outbox SET payload = '{}'`,
		`UPDATE public.gregale_outbox SET event_type = 'x'`,
		`INSERT INTO public.gregale_outbox(event_id,event_type,payload) VALUES (gen_random_uuid(),'x','{}')`,
		`UPDATE public.gregale_commit_binding SET source_id = gen_random_uuid()`,
		`SELECT * FROM public.orders`,
	} {
		if err := asRole(ctx, pool, res.RelayRole, forbidden); err == nil {
			t.Fatalf("relay role allowed %q", forbidden)
		}
	}
	// The verifier, never the plaintext, is stored.
	var stored string
	if err := pool.QueryRow(ctx, `SELECT rolpassword FROM pg_authid WHERE rolname = $1`, res.RelayRole).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stored, "SCRAM-SHA-256$4096:") {
		t.Fatalf("relay password stored as %q", stored[:min(len(stored), 20)])
	}
}

func TestPostgresChangesNarrowOperationsAndDroppedColumn(t *testing.T) {
	pool, writer := changesFixture(t)
	ctx := t.Context()
	if _, err := install(t, pool, ChangesInstall{SourceID: uuid.NewString(), Feeds: []ChangeFeed{
		{Name: "orders", Table: "orders", Columns: []string{"id", "status", "total"}, Operations: []string{"update"}},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := asRole(ctx, pool, writer, `INSERT INTO public.orders VALUES (1, 'new', 10, NULL)`); err != nil {
		t.Fatal(err)
	}
	if n := len(outboxRows(t, pool)); n != 0 {
		t.Fatalf("insert captured by an update-only feed: %d events", n)
	}
	if _, err := pool.Exec(ctx, `ALTER TABLE public.orders DROP COLUMN total`); err != nil {
		t.Fatal(err)
	}
	// A dropped allowlisted column is reported, and the write still succeeds.
	if err := asRole(ctx, pool, writer, `UPDATE public.orders SET status = 'paid' WHERE id = 1`); err != nil {
		t.Fatalf("capture refused a write after a column drop: %v", err)
	}
	got := outboxRows(t, pool)
	if len(got) != 1 {
		t.Fatalf("want one update event, got %+v", got)
	}
	missing, _ := got[0].Payload["missing_columns"].([]any)
	if len(missing) != 1 || missing[0] != "total" {
		t.Fatalf("missing_columns: %+v", got[0].Payload)
	}
}

func TestPostgresChangesReconcileAndRefusals(t *testing.T) {
	pool, _ := changesFixture(t)
	ctx := t.Context()
	source := uuid.NewString()
	both := []ChangeFeed{
		{Name: "orders", Table: "public.orders", Columns: []string{"id", "status"}},
		{Name: "invoices", Table: "public.invoices", Columns: []string{"id", "amount"}},
	}
	if _, err := install(t, pool, ChangesInstall{SourceID: source, Feeds: both}); err != nil {
		t.Fatal(err)
	}
	// Re-installing with one feed removes the other and rotates the relay.
	res, err := install(t, pool, ChangesInstall{SourceID: source, Feeds: both[:1]})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Removed) != 1 || !strings.HasSuffix(res.Removed[0], "gregale_changes_invoices") {
		t.Fatalf("removed %v", res.Removed)
	}
	var triggers int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_trigger WHERE tgname LIKE 'gregale\_changes\_%' AND NOT tgisinternal`).Scan(&triggers); err != nil || triggers != 1 {
		t.Fatalf("triggers=%d err=%v", triggers, err)
	}
	// A feed moved to another table leaves nothing behind on the old one.
	// A reconfiguration with a working login reuses that login's password.
	var verifier string
	if err := pool.QueryRow(ctx, `SELECT rolpassword FROM pg_authid WHERE rolname=$1`, res.RelayRole).Scan(&verifier); err != nil {
		t.Fatal(err)
	}
	moved := []ChangeFeed{{Name: "orders", Table: "public.invoices", Columns: []string{"id", "amount"}}}
	if res, err = install(t, pool, ChangesInstall{SourceID: source, Feeds: moved, PreserveRelayPassword: true}); err != nil || len(res.Removed) != 1 {
		t.Fatalf("move: removed=%v err=%v", res.Removed, err)
	}
	var unchanged bool
	if err := pool.QueryRow(ctx, `SELECT rolpassword=$2 FROM pg_authid WHERE rolname=$1`, res.RelayRole, verifier).Scan(&unchanged); err != nil || !unchanged {
		t.Fatalf("reconfigured relay password unchanged=%t: %v", unchanged, err)
	}
	// One database feeds exactly one source.
	if _, err := install(t, pool, ChangesInstall{SourceID: uuid.NewString(), Feeds: moved}); !errors.Is(err, ErrDatabaseBound) {
		t.Fatalf("second source: %v", err)
	}
	for name, feeds := range map[string][]ChangeFeed{
		"no primary key":   {{Name: "n", Table: "public.nokey", Columns: []string{"id"}}},
		"key not allowed":  {{Name: "o", Table: "public.orders", Columns: []string{"status"}}},
		"unknown column":   {{Name: "o", Table: "public.orders", Columns: []string{"id", "nope"}}},
		"unknown table":    {{Name: "o", Table: "public.nope", Columns: []string{"id"}}},
		"outbox as source": {{Name: "o", Table: "public.gregale_outbox", Columns: []string{"event_id"}}},
	} {
		if _, err := install(t, pool, ChangesInstall{SourceID: source, Feeds: feeds}); err == nil {
			t.Fatalf("%s: install accepted", name)
		}
	}
}

func TestPostgresChangesSchemaOwnerAndUnsafeRole(t *testing.T) {
	pool, _ := changesFixture(t)
	ctx := t.Context()
	owner := "owner_" + strings.ReplaceAll(uuid.NewString()[:8], "-", "")
	for _, stmt := range []string{
		`CREATE ROLE ` + owner + ` NOLOGIN`,
		`ALTER TABLE public.orders OWNER TO ` + owner,
		`GRANT CREATE ON SCHEMA public TO ` + owner,
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DROP OWNED BY `+owner)
		_, _ = pool.Exec(context.Background(), `DROP ROLE IF EXISTS `+owner)
	})
	if _, err := install(t, pool, ChangesInstall{SourceID: uuid.NewString(), SchemaOwner: owner,
		Feeds: []ChangeFeed{{Name: "orders", Table: "public.orders", Columns: []string{"id", "status"}}}}); err != nil {
		t.Fatal(err)
	}
	var fnOwner, outboxOwner string
	if err := pool.QueryRow(ctx, `SELECT pg_get_userbyid(proowner) FROM pg_proc WHERE proname = 'gregale_changes_capture'`).Scan(&fnOwner); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT tableowner FROM pg_tables WHERE schemaname='public' AND tablename='gregale_outbox'`).Scan(&outboxOwner); err != nil {
		t.Fatal(err)
	}
	if fnOwner != owner || outboxOwner != owner {
		t.Fatalf("capture function owned by %q and outbox by %q, want %q", fnOwner, outboxOwner, owner)
	}

	other := uuid.NewString()
	role, _ := ChangesRelayRole(other)
	if _, err := pool.Exec(ctx, `CREATE ROLE `+role+` LOGIN CREATEDB`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DROP ROLE IF EXISTS `+role) })
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	pw, _ := NewRelayPassword()
	if _, err := InstallChanges(ctx, tx, ChangesInstall{SourceID: other, RelayPassword: pw,
		Feeds: []ChangeFeed{{Name: "orders", Table: "public.orders", Columns: []string{"id"}}}}); !errors.Is(err, ErrRelayRoleUnsafe) {
		t.Fatalf("elevated relay role: %v", err)
	}
}

func TestPostgresChangesKeepsEquivalentNumericKeysInOneLane(t *testing.T) {
	pool, _ := changesFixture(t)
	ctx := t.Context()
	// An already installed feed can have queued keys containing numeric scale.
	if _, err := pool.Exec(ctx, Schema+`
 ALTER TABLE public.gregale_outbox ADD COLUMN group_key text;
 CREATE TABLE public.numeric_orders(id numeric, metadata jsonb, status text, PRIMARY KEY(id,metadata));
 INSERT INTO public.numeric_orders VALUES (1.00,'[2.0,{"x":3.00}]','original');
 INSERT INTO public.gregale_outbox(event_id,event_type,payload,group_key) VALUES
   (gen_random_uuid(), 'database.orders.insert', '{"feed":"orders","operation":"insert","key":{"id":1.00,"metadata":[2.0,{"x":3.00}]}}',
    'orders:{"id": 1.00, "metadata": [2.0, {"x": 3.00}]}');`); err != nil {
		t.Fatal(err)
	}
	in := ChangesInstall{SourceID: uuid.NewString(), Feeds: []ChangeFeed{
		{Name: "orders", Table: "public.numeric_orders", Columns: []string{"id", "metadata", "status"}},
	}}
	if _, err := install(t, pool, in); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE public.numeric_orders SET id=1,metadata='[2,{"x":3}]',status='first' WHERE id=1;
 UPDATE public.numeric_orders SET id=1.0,metadata='[2.000,{"x":3.0}]',status='second' WHERE id=1;`); err != nil {
		t.Fatal(err)
	}
	var count, groups int
	if err := pool.QueryRow(ctx, `SELECT count(*),count(DISTINCT group_key) FROM public.gregale_outbox
 WHERE group_key='orders:{"id": 1, "metadata": [2, {"x": 3}]}'`).Scan(&count, &groups); err != nil || count != 3 || groups != 1 {
		t.Fatalf("old and new events use different lanes: count=%d groups=%d err=%v", count, groups, err)
	}
}

func TestPostgresChangesTimestampKeyUsesOneLaneAcrossZones(t *testing.T) {
	pool, _ := changesFixture(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `CREATE TABLE public.temporal(id timestamptz PRIMARY KEY, status text)`); err != nil {
		t.Fatal(err)
	}
	in := ChangesInstall{SourceID: uuid.NewString(), Feeds: []ChangeFeed{
		{Name: "orders", Table: "public.temporal", Columns: []string{"id", "status"}},
	}}
	if _, err := install(t, pool, in); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `SET LOCAL TIME ZONE 'UTC'; INSERT INTO public.temporal VALUES('2026-12-02 12:00:00+00','first');`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `SET LOCAL TIME ZONE 'America/New_York'; UPDATE public.temporal SET status='second';
 INSERT INTO public.gregale_outbox(event_id,event_type,payload,group_key) VALUES(gen_random_uuid(),'database.orders.update',
 '{"feed":"orders","table":"public.temporal","key":{"id":"2026-12-02T07:00:00-05:00"}}',
 'orders:{"id": "2026-12-02T07:00:00-05:00"}');`); err != nil {
		t.Fatal(err)
	}
	if _, err := install(t, pool, in); err != nil {
		t.Fatal(err)
	}
	var count, groups, historical int
	if err := pool.QueryRow(ctx, `SELECT count(*),count(DISTINCT group_key),
 count(*) FILTER (WHERE payload->'key'->>'id'='2026-12-02T07:00:00-05:00') FROM public.gregale_outbox`).
		Scan(&count, &groups, &historical); err != nil || count != 3 || groups != 1 || historical != 1 {
		t.Fatalf("timestamp keys diverged or historical payload changed: count=%d groups=%d historical=%d err=%v", count, groups, historical, err)
	}
}

func TestPostgresChangesKeepsOrderingLaneAcrossPrimaryKeyChanges(t *testing.T) {
	pool, _ := changesFixture(t)
	ctx := t.Context()
	source := uuid.NewString()
	in := ChangesInstall{SourceID: source, Feeds: []ChangeFeed{
		{Name: "orders", Table: "public.orders", Columns: []string{"id", "status"}},
	}}
	if _, err := install(t, pool, in); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO public.orders(id,status,total) VALUES(1,'created',10);
 UPDATE public.gregale_outbox SET next_attempt_at=now()+interval '1 day';
 UPDATE public.orders SET id=2,status='moved' WHERE id=1;
 UPDATE public.orders SET status='paid' WHERE id=2;
 DELETE FROM public.orders WHERE id=2;
 INSERT INTO public.orders(id,status,total) VALUES(3,'unrelated',10)`); err != nil {
		t.Fatal(err)
	}
	var groups int
	if err := pool.QueryRow(ctx, `SELECT count(DISTINCT group_key) FROM public.gregale_outbox WHERE payload->'key'->>'id' IN ('1','2')`).Scan(&groups); err != nil || groups != 1 {
		t.Fatalf("moved row has %d lanes, error %v", groups, err)
	}
	relay := Relay{Pool: pool, SourceID: source, Acceptor: acceptFunc(func(_ context.Context, event Event) (Receipt, error) {
		if event.GroupKey != `orders:{"id": 3}` {
			t.Errorf("delivered blocked lane %s", event.GroupKey)
		}
		return Receipt{ID: uuid.NewString(), OperationID: uuid.NewString()}, nil
	})}
	if n, err := relay.Tick(ctx); n != 1 || err != nil {
		t.Fatalf("unrelated deliveries: %d, %v", n, err)
	}
}

func TestPostgresChangesReinstallLetsCaptureWriterFinish(t *testing.T) {
	pool, _ := changesFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	in := ChangesInstall{SourceID: uuid.NewString(), Feeds: []ChangeFeed{
		{Name: "orders", Table: "public.orders", Columns: []string{"id", "status"}},
	}}
	if _, err := install(t, pool, in); err != nil {
		t.Fatal(err)
	}
	writer, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Rollback(ctx) }()
	if _, err := writer.Exec(ctx, `LOCK TABLE public.orders IN ROW EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	in.PreserveRelayPassword = true
	done := make(chan error, 1)
	go func() {
		refresh, err := pool.Begin(ctx)
		if err != nil {
			done <- err
			return
		}
		defer func() { _ = refresh.Rollback(ctx) }()
		if _, err := InstallChanges(ctx, refresh, in); err != nil {
			done <- err
			return
		}
		done <- refresh.Commit(ctx)
	}()
	for {
		var waiting bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_catalog.pg_locks
 WHERE relation='public.orders'::regclass AND mode='AccessExclusiveLock' AND NOT granted)`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("reinstall exited before waiting for the writer: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	if _, err := writer.Exec(ctx, `INSERT INTO public.orders(id,status) VALUES(42,'concurrent')`); err != nil {
		t.Fatalf("capture aborted the writer: %v", err)
	}
	if err := writer.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("reinstall did not resume: %v", err)
	}
}

func TestPostgresChangesKeepsReusedKeyIndependent(t *testing.T) {
	pool, _ := changesFixture(t)
	ctx := t.Context()
	in := ChangesInstall{SourceID: uuid.NewString(), Feeds: []ChangeFeed{
		{Name: "orders", Table: "public.orders", Columns: []string{"id", "status"}},
	}}
	if _, err := install(t, pool, in); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO public.orders(id,status) VALUES(1,'original');
 UPDATE public.orders SET id=2 WHERE id=1;
 INSERT INTO public.orders(id,status) VALUES(1,'replacement');
 UPDATE public.orders SET status='replacement update' WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	var total, natural, replacement, replacementGroups int
	if err := pool.QueryRow(ctx, `SELECT count(*),count(*) FILTER(WHERE group_key='orders:{"id": 1}'),
 count(*) FILTER(WHERE group_key LIKE 'orders:row:%'),
 count(DISTINCT group_key) FILTER(WHERE group_key LIKE 'orders:row:%') FROM public.gregale_outbox`).
		Scan(&total, &natural, &replacement, &replacementGroups); err != nil || total != 4 || natural != 2 || replacement != 2 || replacementGroups != 1 {
		t.Fatalf("wrong lanes: total=%d natural=%d replacement=%d groups=%d err=%v", total, natural, replacement, replacementGroups, err)
	}
}

func TestPostgresChangesReusesKeyAfterMovedRowWasDeleted(t *testing.T) {
	pool, _ := changesFixture(t)
	ctx := t.Context()
	in := ChangesInstall{SourceID: uuid.NewString(), Feeds: []ChangeFeed{
		{Name: "orders", Table: "public.orders", Columns: []string{"id", "status"}},
	}}
	if _, err := install(t, pool, in); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO public.orders(id,status) VALUES(1,'first incarnation');
 UPDATE public.orders SET id=2 WHERE id=1;
 DELETE FROM public.orders WHERE id=2;
 UPDATE public.gregale_outbox SET blocked_code='invalid_event' WHERE event_type='database.orders.insert';
 INSERT INTO public.orders(id,status) VALUES(1,'second incarnation');`); err != nil {
		t.Fatal(err)
	}
	relay := Relay{Pool: pool, SourceID: in.SourceID, Acceptor: acceptFunc(func(_ context.Context, event Event) (Receipt, error) {
		if !strings.HasPrefix(event.GroupKey, "orders:row:") {
			t.Errorf("replacement row inherited ordering group %q", event.GroupKey)
		}
		return Receipt{ID: uuid.NewString(), OperationID: uuid.NewString()}, nil
	})}
	if delivered, err := relay.Tick(ctx); err != nil || delivered != 1 {
		t.Fatalf("replacement row blocked by old row: delivered=%d err=%v", delivered, err)
	}
}

func TestPostgresChangesUnqualifiedTableAndRemove(t *testing.T) {
	pool, writer := changesFixture(t)
	ctx := t.Context()
	source := uuid.NewString()
	// The managed owner session pins search_path to pg_catalog: an
	// unqualified table must still resolve in public.
	if _, err := pool.Exec(ctx, `ALTER DATABASE `+pgx.Identifier{pgtestDatabase(t, pool)}.Sanitize()+` SET search_path = pg_catalog`); err != nil {
		t.Fatal(err)
	}
	pool.Reset()
	res, err := install(t, pool, ChangesInstall{SourceID: source, Feeds: []ChangeFeed{
		{Name: "orders", Table: "orders", Columns: []string{"id", "status"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RemoveChanges(ctx, tx, uuid.NewString(), ""); !errors.Is(err, ErrDatabaseBound) {
		t.Fatalf("remove with a different source: %v", err)
	}
	removed, err := RemoveChanges(ctx, tx, source, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if len(removed) != 1 {
		t.Fatalf("removed %v", removed)
	}
	var roleLeft bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_roles WHERE rolname = $1)`, res.RelayRole).Scan(&roleLeft); err != nil || roleLeft {
		t.Fatalf("relay role left behind (%v)", err)
	}
	if err := asRole(ctx, pool, writer, `INSERT INTO public.orders VALUES (9, 'new', 1, NULL)`); err != nil {
		t.Fatal(err)
	}
	if n := len(outboxRows(t, pool)); n != 0 {
		t.Fatalf("capture continued after removal: %d events", n)
	}
	// Removing again is a no-op.
	tx, err = pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if again, err := RemoveChanges(ctx, tx, source, ""); err != nil || len(again) != 0 {
		t.Fatalf("second removal: %v %v", again, err)
	}
}

func pgtestDatabase(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var name string
	if err := pool.QueryRow(t.Context(), `SELECT current_database()`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	return name
}

// The verifier must match what PostgreSQL computes for the same password and
// salt, or the relay login would never authenticate.
func TestPostgresChangesSCRAMVerifierMatchesServer(t *testing.T) {
	pool := pgtest.OpenDatabase(t)
	ctx := t.Context()
	role := "scram_" + strings.ReplaceAll(uuid.NewString()[:8], "-", "")
	password := "correct-horse-battery-staple-0123456789"
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SET LOCAL password_encryption = 'scram-sha-256'`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `CREATE ROLE `+role+` LOGIN PASSWORD '`+password+`'`); err != nil {
		t.Fatal(err)
	}
	var server string
	if err := tx.QueryRow(ctx, `SELECT rolpassword FROM pg_authid WHERE rolname = $1`, role).Scan(&server); err != nil {
		t.Fatal(err)
	}
	// SCRAM-SHA-256$<iter>:<salt>$<stored>:<server>
	parts := strings.SplitN(strings.TrimPrefix(server, "SCRAM-SHA-256$"), "$", 2)
	iterSalt := strings.SplitN(parts[0], ":", 2)
	if iterSalt[0] != "4096" {
		t.Skipf("server uses %s iterations", iterSalt[0])
	}
	salt, err := base64.StdEncoding.DecodeString(iterSalt[1])
	if err != nil {
		t.Fatal(err)
	}
	mine, err := scramVerifierWithSalt(password, salt)
	if err != nil {
		t.Fatal(err)
	}
	if mine != server {
		t.Fatalf("verifier mismatch:\n mine   %s\n server %s", mine, server)
	}
}

// Captured rows flow through the unchanged Commit relay.
func TestPostgresChangesRelayTick(t *testing.T) {
	pool, writer := changesFixture(t)
	ctx := t.Context()
	source := uuid.NewString()
	if _, err := install(t, pool, ChangesInstall{SourceID: source,
		Feeds: []ChangeFeed{{Name: "orders", Table: "public.orders", Columns: []string{"id", "status"}}}}); err != nil {
		t.Fatal(err)
	}
	if err := asRole(ctx, pool, writer, `INSERT INTO public.orders VALUES (7, 'new', 1, NULL)`); err != nil {
		t.Fatal(err)
	}
	acc := &recordingAcceptor{}
	relay := Relay{ContractVersion: 1, SourceID: source, Pool: pool, Acceptor: acc, Lease: time.Second, RetryDelay: time.Second}
	if err := QualifySchemaVersion(ctx, pool, 1); err != nil {
		t.Fatal(err)
	}
	n, err := relay.Tick(ctx)
	if err != nil || n != 1 || len(acc.events) != 1 {
		t.Fatalf("accepted=%d err=%v events=%+v", n, err, acc.events)
	}
	e := acc.events[0]
	if e.Type != "database.orders.insert" || e.Validate() != nil {
		t.Fatalf("event %+v", e)
	}
}

type recordingAcceptor struct{ events []Event }

func (a *recordingAcceptor) Accept(_ context.Context, e Event) (Receipt, error) {
	a.events = append(a.events, e)
	return Receipt{ID: uuid.NewString(), InvocationID: uuid.NewString()}, nil
}

func TestPostgresChangesReinstallRepairsOrderingIndex(t *testing.T) {
	pool, _ := changesFixture(t)
	ctx := t.Context()
	in := ChangesInstall{SourceID: uuid.NewString(), Feeds: []ChangeFeed{
		{Name: "orders", Table: "public.orders", Columns: []string{"id", "status"}},
	}}
	if _, err := install(t, pool, in); err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	importTx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = importTx.Rollback(ctx) }()
	if _, err := importTx.Exec(ctx, "SET LOCAL session_replication_role=replica"); err != nil {
		t.Fatal(err)
	}
	if _, err := importTx.Exec(ctx, `INSERT INTO public.gregale_outbox(event_id,event_type,payload,group_key)
 VALUES ($1,'database.orders.insert','{}','orders:imported')`, id); err != nil {
		t.Fatal(err)
	}
	if err := importTx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var heads int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM public.gregale_changes_heads").Scan(&heads); err != nil || heads != 0 {
		t.Fatalf("import should bypass the ordering index: heads=%d err=%v", heads, err)
	}
	in.PreserveRelayPassword = true
	if _, err := install(t, pool, in); err != nil {
		t.Fatal(err)
	}
	relay := Relay{Pool: pool, SourceID: in.SourceID, Acceptor: acceptFunc(func(_ context.Context, event Event) (Receipt, error) {
		if event.ID != id {
			t.Errorf("received %s, want %s", event.ID, id)
		}
		return Receipt{ID: uuid.NewString(), OperationID: uuid.NewString()}, nil
	})}
	if delivered, err := relay.Tick(ctx); err != nil || delivered != 1 {
		t.Fatalf("imported event remained invisible: delivered=%d err=%v", delivered, err)
	}
}

func TestPostgresChangesBatchLeaseDoesNotWaitForWriterGroups(t *testing.T) {
	pool, _ := changesFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	in := ChangesInstall{SourceID: uuid.NewString(), Feeds: []ChangeFeed{
		{Name: "orders", Table: "public.orders", Columns: []string{"id", "status"}},
	}}
	if _, err := install(t, pool, in); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO public.orders(id,status) VALUES (2,'initial'); INSERT INTO public.orders(id,status) VALUES (1,'initial');`); err != nil {
		t.Fatal(err)
	}
	writer, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := writer.Exec(ctx, `UPDATE public.orders SET status='writer' WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	accepting, resume, done := make(chan struct{}, 1), make(chan struct{}), make(chan error, 1)
	relay := Relay{Pool: pool, SourceID: in.SourceID, Batch: 2, Acceptor: acceptFunc(func(ctx context.Context, _ Event) (Receipt, error) {
		select {
		case accepting <- struct{}{}:
		default:
		}
		select {
		case <-resume:
		case <-ctx.Done():
			return Receipt{}, ctx.Err()
		}
		return Receipt{ID: uuid.NewString(), OperationID: uuid.NewString()}, nil
	})}
	go func() {
		count, err := relay.Tick(ctx)
		if err == nil && count != 2 {
			err = errors.New("relay did not drain the leased batch")
		}
		done <- err
	}()
	select {
	case <-accepting:
	case <-ctx.Done():
		t.Fatal("leasing waited on a group held by a customer writer")
	}
	if _, err := writer.Exec(ctx, `UPDATE public.orders SET status='writer' WHERE id=2`); err != nil {
		t.Fatalf("capture aborted the writer's second row: %v", err)
	}
	if err := writer.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	close(resume)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestPostgresChangesBusyGroupDoesNotStopOtherCheckpoints(t *testing.T) {
	pool, writerRole := changesFixture(t)
	ctx := t.Context()
	in := ChangesInstall{SourceID: uuid.NewString(), Feeds: []ChangeFeed{
		{Name: "orders", Table: "public.orders", Columns: []string{"id", "status"}},
	}}
	if _, err := install(t, pool, in); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO public.orders(id,status) VALUES (1,'initial'),(2,'initial');
 UPDATE public.gregale_outbox SET next_attempt_at=next_attempt_at - interval '10 seconds' WHERE group_key='orders:{"id": 1}'`); err != nil {
		t.Fatal(err)
	}
	writer, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Rollback(ctx) }()
	if _, err := writer.Exec(ctx, "SET LOCAL ROLE "+writerRole); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Exec(ctx, "UPDATE public.orders SET status='writer' WHERE id=1"); err != nil {
		t.Fatal(err)
	}

	var groups []string
	relay := Relay{Pool: pool, SourceID: in.SourceID, Batch: 2, Acceptor: acceptFunc(func(_ context.Context, event Event) (Receipt, error) {
		groups = append(groups, event.GroupKey)
		return Receipt{ID: uuid.NewString(), OperationID: uuid.NewString()}, nil
	})}
	poll, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	delivered, err := relay.Tick(poll)
	if delivered != 1 || err == nil || poll.Err() != nil || len(groups) != 2 {
		t.Fatalf("relay did not checkpoint the free group: delivered=%d groups=%q err=%v", delivered, groups, err)
	}
	var acceptedGroup string
	if err := pool.QueryRow(ctx, `SELECT group_key FROM public.gregale_outbox WHERE accepted_at IS NOT NULL`).Scan(&acceptedGroup); err != nil || acceptedGroup != `orders:{"id": 2}` {
		t.Fatalf("checkpointed group=%q err=%v", acceptedGroup, err)
	}
}
