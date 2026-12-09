package datamove_test

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/datamove"
)

// TestMoveFromSupabase runs a whole move between two databases of a real
// PostgreSQL: DATA_MOVE_TEST_DATABASE_URL names a superuser connection, and
// pg_dump/pg_restore come from PATH or DATA_MOVE_TEST_PG_BIN.
func TestMoveFromSupabase(t *testing.T) {
	admin := os.Getenv("DATA_MOVE_TEST_DATABASE_URL")
	if admin == "" {
		t.Skip("DATA_MOVE_TEST_DATABASE_URL is not set")
	}
	tools, err := datamove.FindTools(os.Getenv("DATA_MOVE_TEST_PG_BIN"))
	if err != nil {
		t.Skip(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	srcURL, dstURL := setupDatabases(ctx, t, admin)
	seed := connect(ctx, t, srcURL)
	exec(ctx, t, seed, supabaseFixture)

	source, target := connect(ctx, t, srcURL), connect(ctx, t, dstURL)
	usersFile := filepath.Join(t.TempDir(), "users.jsonl")
	res, err := datamove.Move(ctx, source, target, datamove.Options{Kind: datamove.Supabase, SourceURL: srcURL, Tools: tools, UsersFile: usersFile})
	if err != nil {
		t.Fatalf("move: %v", err)
	}
	users, err := os.ReadFile(usersFile)
	info, statErr := os.Stat(usersFile)
	if err != nil || statErr != nil || res.Users != 2 || info.Mode().Perm() != 0o600 {
		t.Fatalf("users file: %d users, %v, %v, %v", res.Users, err, statErr, info)
	}
	for _, want := range []string{`"id": "11111111-1111-1111-1111-111111111111"`, `"encrypted_password": "$2a$10$`, `"raw_user_meta_data": {"name": "A"}`, `"identities": [{"email": "b@example.com", "provider": "github", "provider_id": "4242"}]`} {
		if !strings.Contains(string(users), want) {
			t.Errorf("users file lacks %s:\n%s", want, users)
		}
	}
	if strings.Contains(string(users), "secret-token") {
		t.Error("the users file carries a confirmation token")
	}
	if res.Rows != 12 || res.Policies != 3 || res.Grants == 0 {
		t.Fatalf("rows %d policies %d grants %d, want 12, 3 and some", res.Rows, res.Policies, res.Grants)
	}
	problems := fmt.Sprint(res.State.Problems)
	for _, want := range []string{"public.profiles foreign key profiles_id_fkey", "public.user_ids", "public.first_user_ids", "policy custom_only", "public.read_users()", "public.notes trigger notes_webhook", "public.user_emails"} {
		if !strings.Contains(problems, want) {
			t.Errorf("problems %s do not name %s", problems, want)
		}
	}

	stx, err := seed.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	storage, err := datamove.InspectStorage(ctx, stx)
	_ = stx.Rollback(ctx)
	if err != nil {
		t.Fatalf("inspect storage: %v", err)
	}
	if len(storage.Objects) != 1 || storage.Objects[0] != (datamove.StorageObject{Bucket: "Avatars", Name: "u1/me.png", Owner: "11111111-1111-1111-1111-111111111111", ContentType: "image/png", Size: 7}) || storage.Buckets["Avatars"] != "avatars" {
		t.Errorf("storage %+v", storage)
	}
	if problems := fmt.Sprint(storage.Problems); !strings.Contains(problems, "bucket 2024") || !strings.Contains(problems, "bucket Avatars") || !strings.Contains(problems, "storage policy own files") || !strings.Contains(problems, "bucket avatars goes by avatars on the Data API, as bucket Avatars does") {
		t.Errorf("storage problems %s", problems)
	}

	// The Data API's login sees what each Supabase role saw.
	check := connect(ctx, t, dstURL)
	exec(ctx, t, check, `SET ROLE move_login`)
	for _, c := range []struct {
		claims string
		want   int
	}{
		{`{"gregale_access":"user","sub":"11111111-1111-1111-1111-111111111111"}`, 2},
		{`{"gregale_access":"user","sub":"not-a-uuid"}`, 0},
		{`{"gregale_access":"anonymous"}`, 1},
		{`{"gregale_access":"server","gregale_server_key":"m"}`, 0},
		{`{"gregale_access":"server","gregale_server_key":"a","gregale_agent":"bot"}`, 0},
		{`{"gregale_access":"server","gregale_server_key":"a","sub":"11111111-1111-1111-1111-111111111111"}`, 2},
		{`{"gregale_access":"server","gregale_server_key":"a"}`, 4},
	} {
		var n int
		exec(ctx, t, check, `SELECT set_config('request.jwt.claims', $1, false)`, c.claims)
		if err := check.QueryRow(ctx, `SELECT count(*) FROM api.notes`).Scan(&n); err != nil || n != c.want {
			t.Errorf("claims %s: %d rows (%v), want %d", c.claims, n, err, c.want)
		}
	}
	var count int64
	if err := check.QueryRow(ctx, `SELECT api.note_count()`).Scan(&count); err != nil || count != 4 {
		t.Errorf("api.note_count() = %d, %v; its search_path should follow the move", count, err)
	}
	exec(ctx, t, check, `RESET ROLE`)
	exec(ctx, t, check, `INSERT INTO api.notes (owner, body) VALUES ('11111111-1111-1111-1111-111111111111', 'new on gregale')`)

	checks, err := datamove.Verify(ctx, source, target, res.State)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	for _, c := range checks {
		if c.Table == "public.notes" && (c.Match() || c.TargetRows != 5) {
			t.Errorf("notes check %+v: the extra Gregale row should show", c)
		}
		if c.Table == "public.profiles" && !c.Match() {
			t.Errorf("profiles check %+v", c)
		}
	}
	exec(ctx, t, check, `DELETE FROM api.notes WHERE body = 'new on gregale'`)
	// Gregale hands out tickets the source never did; a top-up must not rewind.
	exec(ctx, t, check, `SELECT nextval('api.tickets_seq'), nextval('api.tickets_seq'), nextval('api.tickets_seq')`)

	// Writes on the source after the copy: reported, then topped up.
	exec(ctx, t, seed, `INSERT INTO public.notes (owner, body, mood) VALUES ('22222222-2222-2222-2222-222222222222', 'late', 'sad');
UPDATE public.notes SET body = 'edited', meta = '{"v": 2}' WHERE body = 'first';
DELETE FROM public.notes WHERE body = 'pub hello';
INSERT INTO public.events VALUES (2, '2026-04-01');
UPDATE public.contacts SET name = 'Ann';
INSERT INTO public.contacts VALUES ('b@example.com', 'B');
TRUNCATE public.carts;
INSERT INTO public.log VALUES ('two');
SELECT pg_stat_force_next_flush()`)
	for _, table := range []string{"public.notes", "public.events", "public.contacts", "public.log"} {
		waitForCounters(ctx, t, source, table, res.State)
	}
	checks, err = datamove.Verify(ctx, source, target, res.State)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	for _, c := range checks {
		if c.Table == "public.notes" && (c.Match() || c.ChangedSinceCopy == 0) {
			t.Errorf("notes check %+v: source writes should show", c)
		}
	}
	top, err := datamove.TopUp(ctx, source, target, res.State, nil)
	if err != nil {
		t.Fatalf("top-up: %v", err)
	}
	if fmt.Sprint(top.Tables) != "[public.carts public.contacts public.events public.notes]" || len(top.Problems) != 1 || top.Problems[0].Object != "public.log" {
		t.Fatalf("top-up %+v", top)
	}
	// The keyless table it could not merge is reported again next time.
	again, err := datamove.TopUp(ctx, source, target, res.State, nil)
	if err != nil || len(again.Tables) != 0 || len(again.Problems) != 1 {
		t.Fatalf("second top-up %+v, %v", again, err)
	}
	checks, err = datamove.Verify(ctx, source, target, res.State)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	for _, c := range checks {
		if c.Table == "public.log" {
			if c.Match() || c.ChangedSinceCopy == 0 {
				t.Errorf("the keyless table should still differ: %+v", c)
			}
			continue
		}
		if !c.Match() || c.ChangedSinceCopy != 0 {
			t.Errorf("after top-up %+v", c)
		}
	}
	var ticket int64
	if err := check.QueryRow(ctx, `SELECT nextval('api.tickets_seq')`).Scan(&ticket); err != nil || ticket != 4 {
		t.Errorf("after the top-up api.tickets_seq gave %d, %v; want 4 (it must not rewind)", ticket, err)
	}
	var reinsert bool
	if err := check.QueryRow(ctx, `SELECT has_table_privilege('move_login', 'api.audit_log', 'INSERT')`).Scan(&reinsert); err != nil || reinsert {
		t.Errorf("api.audit_log INSERT %v, %v: the move re-granted a table it did not create", reinsert, err)
	}
	var kept, enabled string
	if err := check.QueryRow(ctx, `SELECT coalesce(to_regclass('public.app_own')::text, ''), (SELECT tgenabled::text FROM pg_trigger WHERE tgname = 'mark_edit' AND tgrelid = 'api.notes'::regclass)`).Scan(&kept, &enabled); err != nil || kept != "app_own" || enabled != "O" {
		t.Errorf("public.app_own %q, trigger %q, %v: the move must leave the target's own public tables and turn triggers back on", kept, enabled, err)
	}
	exec(ctx, t, check, `INSERT INTO api.notes (owner, body) VALUES ('11111111-1111-1111-1111-111111111111', 'after top-up')`)
}

const supabaseFixture = `
CREATE SCHEMA extensions;
CREATE EXTENSION pgcrypto WITH SCHEMA extensions;
CREATE SCHEMA auth;
CREATE TABLE auth.users (id uuid PRIMARY KEY, email text, encrypted_password text, email_confirmed_at timestamptz, confirmation_token text, raw_user_meta_data jsonb, created_at timestamptz DEFAULT now());
CREATE TABLE auth.identities (provider_id text, user_id uuid REFERENCES auth.users (id), provider text, identity_data jsonb);
CREATE FUNCTION auth.uid() RETURNS uuid LANGUAGE sql STABLE AS $$ SELECT nullif(current_setting('request.jwt.claim.sub', true), '')::uuid $$;
INSERT INTO auth.users (id, email, encrypted_password, email_confirmed_at, confirmation_token, raw_user_meta_data) VALUES
  ('11111111-1111-1111-1111-111111111111', 'a@example.com', '$2a$10$abcdefghijklmnopqrstuuabcdefghijklmnopqrstuvwxyz01234', now(), 'secret-token', '{"name": "A"}'),
  ('22222222-2222-2222-2222-222222222222', 'b@example.com', NULL, NULL, NULL, NULL);
INSERT INTO auth.identities VALUES ('4242', '22222222-2222-2222-2222-222222222222', 'github', '{"email": "b@example.com"}');
CREATE SCHEMA storage;
CREATE TABLE storage.buckets (id text PRIMARY KEY, name text, public boolean);
CREATE TABLE storage.objects (id uuid DEFAULT gen_random_uuid(), bucket_id text REFERENCES storage.buckets (id), name text, owner uuid, owner_id text, metadata jsonb);
ALTER TABLE storage.objects ENABLE ROW LEVEL SECURITY;
CREATE POLICY "own files" ON storage.objects USING (owner_id = auth.uid()::text);
INSERT INTO storage.buckets VALUES ('Avatars', 'Avatars', true), ('avatars', 'avatars', false), ('2024', '2024', false);
INSERT INTO storage.objects (bucket_id, name, metadata) VALUES ('avatars', 'u1/me.png', '{"size": 9}');
INSERT INTO storage.objects (bucket_id, name, owner_id, metadata) VALUES
  ('Avatars', 'u1/me.png', '11111111-1111-1111-1111-111111111111', '{"mimetype": "image/png", "size": 7}'),
  ('Avatars', 'u1/.emptyFolderPlaceholder', NULL, '{}'),
  ('2024', 'report.pdf', NULL, '{"size": 3}');
CREATE TYPE public.mood AS ENUM ('ok', 'sad');
CREATE TABLE public.profiles (id uuid PRIMARY KEY REFERENCES auth.users (id), name text NOT NULL);
CREATE TABLE public.notes (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  owner uuid NOT NULL REFERENCES public.profiles (id),
  body text,
  meta jsonb,
  mood public.mood NOT NULL DEFAULT 'ok',
  token text NOT NULL DEFAULT encode(extensions.gen_random_bytes(8), 'hex'),
  created_at timestamptz NOT NULL DEFAULT now(),
  body_length int GENERATED ALWAYS AS (length(body)) STORED
);
CREATE INDEX notes_owner ON public.notes (owner);
CREATE FUNCTION public.mark_edit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN NEW.body := NEW.body || '+'; RETURN NEW; END $$;
CREATE TRIGGER mark_edit BEFORE UPDATE ON public.notes FOR EACH ROW EXECUTE FUNCTION public.mark_edit();
CREATE SCHEMA supabase_functions;
CREATE FUNCTION supabase_functions.http_request() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$;
CREATE TRIGGER notes_webhook AFTER INSERT ON public.notes FOR EACH ROW EXECUTE FUNCTION supabase_functions.http_request();
COMMENT ON TABLE public.notes IS 'notes';
ALTER TABLE public.notes ENABLE ROW LEVEL SECURITY;
CREATE POLICY own_notes ON public.notes FOR ALL TO authenticated USING (owner = auth.uid()) WITH CHECK (owner = auth.uid());
CREATE POLICY public_read ON public.notes FOR SELECT TO anon USING (body LIKE 'pub%');
CREATE POLICY custom_only ON public.notes FOR SELECT TO move_custom USING (true);
COMMENT ON POLICY custom_only ON public.notes IS 'not moved';
GRANT SELECT ON public.notes TO anon, authenticated;
CREATE VIEW public.user_ids AS SELECT id FROM auth.users;
CREATE VIEW public.first_user_ids AS SELECT id FROM public.user_ids LIMIT 1;
CREATE TABLE public.contacts (email text NOT NULL, name text, CONSTRAINT contacts_email UNIQUE (email) INCLUDE (name));
INSERT INTO public.contacts VALUES ('a@example.com', 'A');
CREATE TABLE public.carts (id int PRIMARY KEY);
INSERT INTO public.carts VALUES (1), (2);
CREATE TABLE public.events (id int NOT NULL, at date NOT NULL, PRIMARY KEY (id, at)) PARTITION BY RANGE (at);
CREATE TABLE public.events_2026 PARTITION OF public.events FOR VALUES FROM ('2026-01-01') TO ('2027-01-01');
INSERT INTO public.events VALUES (1, '2026-03-01');
CREATE TABLE public.log (line text PRIMARY KEY DEFERRABLE INITIALLY DEFERRED);
CREATE SEQUENCE public.tickets_seq;
CREATE SCHEMA "Billing";
CREATE TABLE "Billing".invoices (id int PRIMARY KEY);
INSERT INTO "Billing".invoices VALUES (1);
INSERT INTO public.log VALUES ('one');
CREATE POLICY only_mine ON public.notes AS RESTRICTIVE FOR SELECT TO authenticated USING (owner = auth.uid());
COMMENT ON VIEW public.user_ids IS 'not moved';
CREATE MATERIALIZED VIEW public.user_emails AS SELECT id, email FROM auth.users;
CREATE UNIQUE INDEX user_emails_id ON public.user_emails (id);
COMMENT ON COLUMN public.user_emails.email IS 'not moved';
COMMENT ON COLUMN public.user_ids.id IS 'not moved';
CREATE FUNCTION public.note_count() RETURNS bigint LANGUAGE sql STABLE SET search_path = public AS $$ SELECT count(*) FROM notes $$;
CREATE FUNCTION public.read_users() RETURNS bigint LANGUAGE plpgsql AS $$ BEGIN RETURN (SELECT count(*) FROM auth.users); END $$;
INSERT INTO public.profiles VALUES ('11111111-1111-1111-1111-111111111111', 'a'), ('22222222-2222-2222-2222-222222222222', 'b');
INSERT INTO public.notes (owner, body, meta) VALUES
  ('11111111-1111-1111-1111-111111111111', 'first', '{"v": 1}'),
  ('11111111-1111-1111-1111-111111111111', 'second', NULL),
  ('22222222-2222-2222-2222-222222222222', 'pub hello', '[1, 2]'),
  ('22222222-2222-2222-2222-222222222222', 'other', '{}');
SELECT pg_stat_force_next_flush();
`

// setupDatabases creates a Supabase-like source and a Gregale-like target:
// the target's owner gives the api schema's tables to a login that cannot
// bypass row-level security, as a managed Data API binding does.
func setupDatabases(ctx context.Context, t *testing.T, admin string) (string, string) {
	t.Helper()
	conn := connect(ctx, t, admin)
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	src, dst := "move_src_"+suffix, "move_dst_"+suffix
	exec(ctx, t, conn, `DO $$ BEGIN
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'anon') THEN CREATE ROLE anon NOLOGIN; END IF;
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'authenticated') THEN CREATE ROLE authenticated NOLOGIN; END IF;
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'service_role') THEN CREATE ROLE service_role NOLOGIN BYPASSRLS; END IF;
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'move_custom') THEN CREATE ROLE move_custom NOLOGIN; END IF;
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'move_owner') THEN CREATE ROLE move_owner LOGIN; END IF;
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'move_login') THEN CREATE ROLE move_login LOGIN NOBYPASSRLS; END IF;
END $$`)
	exec(ctx, t, conn, "CREATE DATABASE "+src)
	exec(ctx, t, conn, "CREATE DATABASE "+dst+" OWNER move_owner")
	t.Cleanup(func() {
		ctx := context.WithoutCancel(ctx)
		for _, db := range []string{src, dst} {
			_, _ = conn.Exec(ctx, "DROP DATABASE IF EXISTS "+db+" WITH (FORCE)")
		}
		_ = conn.Close(ctx)
	})
	u, err := url.Parse(admin)
	if err != nil {
		t.Fatal(err)
	}
	srcURL := *u
	srcURL.Path = "/" + src
	dstAdmin := *u
	dstAdmin.Path = "/" + dst
	owner := *u
	owner.Path, owner.User = "/"+dst, url.User("move_owner")
	setup := connect(ctx, t, dstAdmin.String())
	exec(ctx, t, setup, `CREATE SCHEMA api AUTHORIZATION move_owner;
GRANT USAGE ON SCHEMA api TO move_login;
ALTER DEFAULT PRIVILEGES FOR ROLE move_owner IN SCHEMA api GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO move_login;
ALTER DEFAULT PRIVILEGES FOR ROLE move_owner IN SCHEMA api GRANT USAGE, SELECT ON SEQUENCES TO move_login;
GRANT move_login TO move_owner;
CREATE TABLE public.app_own (x int);
CREATE TABLE api.audit_log (x int);
ALTER TABLE api.audit_log OWNER TO move_owner;
GRANT SELECT ON api.audit_log TO move_login`)
	return srcURL.String(), owner.String()
}

// waitForCounters waits until the statistics collector has seen the
// source's writes.
func waitForCounters(ctx context.Context, t *testing.T, conn *pgx.Conn, table string, state *datamove.State) {
	t.Helper()
	var before int64
	for _, tbl := range state.Tables {
		if tbl.String() == table {
			before = tbl.Changes
		}
	}
	for range 50 {
		counters, err := datamove.Counters(ctx, conn)
		if err != nil {
			t.Fatal(err)
		}
		if counters[table] > before {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("%s counters never moved past %d", table, before)
}

func connect(ctx context.Context, t *testing.T, dsn string) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(context.WithoutCancel(ctx)) })
	return conn
}

func exec(ctx context.Context, t *testing.T, conn *pgx.Conn, sql string, args ...any) {
	t.Helper()
	if _, err := conn.Exec(ctx, sql, args...); err != nil {
		t.Fatalf("%s: %v", strings.SplitN(sql, "\n", 2)[0], err)
	}
}
