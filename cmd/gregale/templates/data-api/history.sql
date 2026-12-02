-- Data API row history (ADR-20261130180000). `gregale data-api history add`
-- writes this before each table's part, so every statement here can run
-- again. A trigger on each tracked table records inserts, updates (changed
-- columns only) and deletes in gregale_history.entries, inside the writing
-- transaction, with who made the change. The schema is not exposed: callers
-- read a row's history through history_<table>(row_key), and RLS on the
-- entries shows only the history of rows the caller can read. Restores
-- (amendment 1) run as the caller too, so they need the caller's own write
-- rights on the table.

CREATE SCHEMA IF NOT EXISTS gregale_history;
REVOKE ALL ON SCHEMA gregale_history FROM PUBLIC;
GRANT USAGE ON SCHEMA gregale_history TO PUBLIC;

-- What each tracked table records: its primary key columns, the columns
-- never recorded (the owner's --exclude plus vectors and tsvectors) and how
-- long entries are kept.
CREATE TABLE IF NOT EXISTS gregale_history.tracked (
  relation_schema text NOT NULL CHECK (relation_schema ~ '^[a-z_][a-z0-9_]{0,62}$'),
  relation_name text NOT NULL CHECK (relation_name ~ '^[a-z_][a-z0-9_]{0,62}$'),
  key_columns text[] NOT NULL CHECK (cardinality(key_columns) BETWEEN 1 AND 32),
  excluded_columns text[] NOT NULL DEFAULT '{}',
  keep interval CHECK (keep IS NULL OR keep >= interval '1 day'),
  PRIMARY KEY (relation_schema, relation_name)
);
GRANT SELECT ON gregale_history.tracked TO PUBLIC;

CREATE TABLE IF NOT EXISTS gregale_history.entries (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  relation_schema text NOT NULL,
  relation_name text NOT NULL,
  row_key jsonb NOT NULL,
  op text NOT NULL CHECK (op IN ('insert', 'update', 'delete')),
  changed text[] NOT NULL DEFAULT '{}',
  old_values jsonb,
  new_values jsonb,
  truncated boolean NOT NULL DEFAULT false,
  actor_sub text CHECK (octet_length(actor_sub) <= 255),
  actor_access text NOT NULL CHECK (actor_access IN ('user', 'anonymous', 'server', 'cron', 'sql', 'other')),
  actor_job text CHECK (octet_length(actor_job) <= 64),
  request_id text CHECK (octet_length(request_id) <= 64),
  restored_from bigint,
  txid bigint NOT NULL DEFAULT txid_current(),
  changed_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX IF NOT EXISTS gregale_history_entries_row ON gregale_history.entries (relation_schema, relation_name, row_key, id DESC);
CREATE INDEX IF NOT EXISTS gregale_history_entries_age ON gregale_history.entries (relation_schema, relation_name, changed_at);
ALTER TABLE gregale_history.entries ENABLE ROW LEVEL SECURITY;
GRANT SELECT ON gregale_history.entries TO PUBLIC;

-- The Data API's own login. Only it may read deleted rows' entries (server
-- keys and jobs): the claim that marks them, request.jwt.claims, is a
-- setting any SQL session can give itself, so it is trusted only from the
-- session the Data API opened. Set below.
CREATE TABLE IF NOT EXISTS gregale_history.runtime (
  only_row boolean PRIMARY KEY DEFAULT true CHECK (only_row),
  login name NOT NULL
);
REVOKE ALL ON gregale_history.runtime FROM PUBLIC;
GRANT SELECT ON gregale_history.runtime TO PUBLIC;

-- row_exists says whether the row is still there, whoever may read it. Only
-- visible() calls it, for server and cron callers reading deleted rows, and
-- only the Data API login may execute it.
CREATE OR REPLACE FUNCTION gregale_history.row_exists(rel_schema text, rel_name text, key jsonb) RETURNS boolean
LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
  cols text[];
  found boolean;
BEGIN
  SELECT key_columns INTO cols FROM gregale_history.tracked WHERE relation_schema = rel_schema AND relation_name = rel_name;
  IF cols IS NULL THEN RETURN false; END IF;
  EXECUTE format('SELECT EXISTS (SELECT 1 FROM %1$I.%2$I t, jsonb_populate_record(NULL::%1$I.%2$I, $1) k WHERE %3$s)', rel_schema, rel_name,
    (SELECT string_agg(format('t.%1$I = k.%1$I', c), ' AND ') FROM unnest(cols) c)) INTO found USING key;
  RETURN found;
END $$;
REVOKE ALL ON FUNCTION gregale_history.row_exists(text, text, jsonb) FROM PUBLIC;

-- visible runs as the caller: an entry is readable when the caller can read
-- its row now under the row's own policies. A deleted row's history is
-- readable only by server keys and scheduled jobs.
CREATE OR REPLACE FUNCTION gregale_history.visible(rel_schema text, rel_name text, key jsonb) RETURNS boolean
LANGUAGE plpgsql STABLE SECURITY INVOKER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
  cols text[];
  found boolean := false;
  access text := coalesce(nullif(current_setting('request.jwt.claims', true), '')::jsonb ->> 'gregale_access', '');
BEGIN
  SELECT key_columns INTO cols FROM gregale_history.tracked WHERE relation_schema = rel_schema AND relation_name = rel_name;
  IF cols IS NULL THEN RETURN false; END IF;
  BEGIN
    EXECUTE format('SELECT EXISTS (SELECT 1 FROM %1$I.%2$I t, jsonb_populate_record(NULL::%1$I.%2$I, $1) k WHERE %3$s)', rel_schema, rel_name,
      (SELECT string_agg(format('t.%1$I = k.%1$I', c), ' AND ') FROM unnest(cols) c)) INTO found USING key;
  EXCEPTION WHEN insufficient_privilege THEN
    found := false;
  END;
  IF found THEN RETURN true; END IF;
  IF access NOT IN ('server', 'cron') OR session_user IS DISTINCT FROM (SELECT login FROM gregale_history.runtime) THEN
    RETURN false;
  END IF;
  RETURN NOT gregale_history.row_exists(rel_schema, rel_name, key);
END $$;
REVOKE ALL ON FUNCTION gregale_history.visible(text, text, jsonb) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION gregale_history.visible(text, text, jsonb) TO PUBLIC;

-- Record the Data API login: the one named by gregale.data_api_role (SET
-- LOCAL before this migration), the data_api role paired with this
-- migration binding's marker, or the local development role
-- gregale_data_api.
DO $$
DECLARE
  runtime text := nullif(current_setting('gregale.data_api_role', true), '');
  binding text := substring(coalesce(shobj_description((SELECT oid FROM pg_roles WHERE rolname = session_user), 'pg_authid'), '')
    FROM '^gregale:credential:v1:([0-9a-f]{40}):migration$');
BEGIN
  IF runtime IS NULL AND binding IS NOT NULL THEN
    SELECT rolname INTO runtime FROM pg_roles
     WHERE rolcanlogin AND shobj_description(oid, 'pg_authid') = 'gregale:credential:v1:' || binding || ':data_api';
  END IF;
  IF runtime IS NULL THEN
    SELECT rolname INTO runtime FROM pg_roles WHERE rolname = 'gregale_data_api' AND rolcanlogin;
  END IF;
  IF runtime IS NULL OR NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = runtime AND rolcanlogin) THEN
    RAISE EXCEPTION 'cannot tell which role the Data API logs in as'
      USING ERRCODE = '42704', HINT = 'Run this migration with the API''s migration binding, or SET LOCAL gregale.data_api_role = ''<role>'' first.';
  END IF;
  INSERT INTO gregale_history.runtime (login) VALUES (runtime)
    ON CONFLICT (only_row) DO UPDATE SET login = EXCLUDED.login;
  EXECUTE format('GRANT EXECUTE ON FUNCTION gregale_history.row_exists(text, text, jsonb) TO %I', runtime);
END
$$;

DROP POLICY IF EXISTS gregale_history_readers ON gregale_history.entries;
CREATE POLICY gregale_history_readers ON gregale_history.entries FOR SELECT
  USING (gregale_history.visible(relation_schema, relation_name, row_key));

-- record writes one entry per changed row as the owner, which RLS skips.
-- Updates keep only the changed columns; an update changing only excluded
-- columns records nothing. Entries over 64 KiB keep the changed column
-- names without values. When the table keeps entries for a limited time, a
-- write now and then deletes a batch of expired ones.
CREATE OR REPLACE FUNCTION gregale_history.record() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
  t gregale_history.tracked;
  whole jsonb;
  o jsonb;
  n jsonb;
  ch text[] := '{}';
  key jsonb;
  claims jsonb := coalesce(nullif(current_setting('request.jwt.claims', true), '')::jsonb, '{}'::jsonb);
  access text;
  cut boolean := false;
BEGIN
  SELECT * INTO t FROM gregale_history.tracked WHERE relation_schema = TG_TABLE_SCHEMA AND relation_name = TG_TABLE_NAME;
  IF NOT FOUND THEN RETURN NULL; END IF;
  IF TG_OP = 'DELETE' THEN whole := to_jsonb(OLD); ELSE whole := to_jsonb(NEW); END IF;
  SELECT jsonb_object_agg(c, whole -> c) INTO key FROM unnest(t.key_columns) c;
  IF TG_OP <> 'INSERT' THEN o := to_jsonb(OLD) - t.excluded_columns; END IF;
  IF TG_OP <> 'DELETE' THEN n := to_jsonb(NEW) - t.excluded_columns; END IF;
  IF TG_OP = 'UPDATE' THEN
    SELECT coalesce(array_agg(e.key ORDER BY e.key), '{}') INTO ch FROM jsonb_each(n) e WHERE o -> e.key IS DISTINCT FROM e.value;
    IF cardinality(ch) = 0 THEN RETURN NULL; END IF;
    o := (SELECT jsonb_object_agg(e.key, e.value) FROM jsonb_each(o) e WHERE e.key = ANY (ch));
    n := (SELECT jsonb_object_agg(e.key, e.value) FROM jsonb_each(n) e WHERE e.key = ANY (ch));
  END IF;
  IF coalesce(octet_length(o::text), 0) + coalesce(octet_length(n::text), 0) > 65536 THEN
    IF TG_OP <> 'UPDATE' THEN SELECT coalesce(array_agg(e ORDER BY e), '{}') INTO ch FROM jsonb_object_keys(coalesce(n, o)) e; END IF;
    o := NULL; n := NULL; cut := true;
  END IF;
  access := claims ->> 'gregale_access';
  IF access IS NULL THEN
    access := CASE WHEN claims = '{}'::jsonb THEN 'sql' ELSE 'other' END;
  ELSIF access NOT IN ('user', 'anonymous', 'server', 'cron') THEN
    access := 'other';
  END IF;
  INSERT INTO gregale_history.entries (relation_schema, relation_name, row_key, op, changed, old_values, new_values, truncated, actor_sub, actor_access, actor_job, request_id, restored_from)
  VALUES (TG_TABLE_SCHEMA, TG_TABLE_NAME, key, lower(TG_OP), ch, o, n, cut,
    CASE WHEN access = 'sql' THEN left(session_user::text, 255) ELSE left(claims ->> 'sub', 255) END,
    access, left(claims ->> 'gregale_cron_job', 64), left(claims ->> 'gregale_request_id', 64),
    nullif(current_setting('gregale_history.restoring', true), '')::bigint);
  IF t.keep IS NOT NULL AND random() < 0.01 THEN
    DELETE FROM gregale_history.entries WHERE id IN (
      SELECT id FROM gregale_history.entries
       WHERE relation_schema = TG_TABLE_SCHEMA AND relation_name = TG_TABLE_NAME AND changed_at < now() - t.keep
       ORDER BY changed_at LIMIT 500);
  END IF;
  RETURN NULL;
END $$;
REVOKE ALL ON FUNCTION gregale_history.record() FROM PUBLIC;

-- The entry history_<table> returns, shared by every tracked table.
DO $gregale_history_type$
BEGIN
  IF to_regtype('{{schema}}.history_entry') IS NULL THEN
    CREATE TYPE {{schema}}.history_entry AS (
      id bigint, op text, changed text[], old_values jsonb, new_values jsonb, truncated boolean,
      actor_sub text, actor_access text, actor_job text, request_id text, changed_at timestamptz, restored_from bigint);
  END IF;
END
$gregale_history_type$;

-- restore_entry (amendment 1) puts back what one entry changed, or with
-- as_of the whole row as it was right after the entry, as the caller: RLS
-- and grants decide whether it may write the row. It returns the step; a
-- non-empty conflicts list means a later change touched the same columns
-- (restore() then rolls everything back unless forced). Excluded and
-- generated columns are never written.
CREATE OR REPLACE FUNCTION gregale_history.restore_entry(entry_id bigint, as_of boolean, force boolean) RETURNS jsonb
LANGUAGE plpgsql VOLATILE SECURITY INVOKER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
  e gregale_history.entries;
  l gregale_history.entries;
  t gregale_history.tracked;
  rel text;
  cond text;
  skip text[];
  cur jsonb;
  target jsonb;
  conflicts text[] := '{}';
  cols text[];
  action text := 'none';
  n bigint;
BEGIN
  SELECT * INTO e FROM gregale_history.entries WHERE id = $1;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'history entry % does not exist or the caller cannot read its row', $1 USING ERRCODE = 'P0002';
  END IF;
  IF e.truncated THEN
    RAISE EXCEPTION 'history entry % kept no values (over 64 KiB); restore it by hand', $1 USING ERRCODE = '22023';
  END IF;
  SELECT * INTO t FROM gregale_history.tracked WHERE relation_schema = e.relation_schema AND relation_name = e.relation_name;
  rel := format('%I.%I', e.relation_schema, e.relation_name);
  cond := (SELECT string_agg(format('t.%1$I = k.%1$I', c), ' AND ') FROM unnest(t.key_columns) c);
  SELECT t.excluded_columns || coalesce(array_agg(a.attname::text), '{}') INTO skip FROM pg_attribute a
   WHERE a.attrelid = rel::regclass AND a.attnum > 0 AND NOT a.attisdropped AND a.attgenerated <> '';
  EXECUTE format('SELECT to_jsonb(t) FROM %1$s t, jsonb_populate_record(NULL::%1$s, $1) k WHERE %2$s', rel, cond) INTO cur USING e.row_key;
  cur := cur - skip;
  IF $2 THEN
    -- Walk back from the row as it is now through every later change.
    target := cur;
    FOR l IN SELECT * FROM gregale_history.entries
      WHERE relation_schema = e.relation_schema AND relation_name = e.relation_name AND row_key = e.row_key AND id > e.id ORDER BY id DESC LOOP
      IF l.truncated OR (l.op = 'update' AND target IS NULL) THEN
        RAISE EXCEPTION 'the history after entry % is incomplete (entry %); restore the row by hand', e.id, l.id USING ERRCODE = '22023';
      END IF;
      target := CASE l.op WHEN 'update' THEN target || (l.old_values - skip) WHEN 'delete' THEN l.old_values - skip ELSE NULL END;
    END LOOP;
    IF (e.op = 'delete') <> (target IS NULL) THEN
      RAISE EXCEPTION 'the history after entry % is incomplete; restore the row by hand', e.id USING ERRCODE = '22023';
    END IF;
  ELSIF e.op = 'update' THEN
    IF cur IS NULL THEN
      RAISE EXCEPTION 'the row of entry % no longer exists; restore its delete first', e.id USING ERRCODE = '22023';
    END IF;
    SELECT coalesce(array_agg(c ORDER BY c), '{}') INTO conflicts FROM unnest(e.changed) c
     WHERE NOT c = ANY (skip) AND cur -> c IS DISTINCT FROM e.new_values -> c;
    target := cur || (e.old_values - skip);
  ELSIF e.op = 'delete' THEN
    IF cur IS NOT NULL THEN conflicts := ARRAY['(the row exists again)']; END IF;
    target := CASE WHEN cur IS NULL THEN e.old_values - skip ELSE cur || (e.old_values - skip) END;
  ELSE
    IF cur IS NOT NULL THEN
      SELECT coalesce(array_agg(c ORDER BY c), '{}') INTO conflicts FROM jsonb_object_keys(e.new_values - skip) c WHERE cur -> c IS DISTINCT FROM e.new_values -> c;
    END IF;
    target := NULL;
  END IF;
  PERFORM set_config('gregale_history.restoring', e.id::text, true);
  IF target IS NULL AND cur IS NOT NULL THEN
    action := 'delete';
    EXECUTE format('DELETE FROM %1$s t USING jsonb_populate_record(NULL::%1$s, $1) k WHERE %2$s', rel, cond) USING e.row_key;
    GET DIAGNOSTICS n = ROW_COUNT;
  ELSIF target IS NOT NULL AND cur IS NULL THEN
    action := 'insert';
    SELECT array_agg(quote_ident(c) ORDER BY c) INTO cols FROM jsonb_object_keys(target) c;
    EXECUTE format('INSERT INTO %1$s (%2$s) OVERRIDING SYSTEM VALUE SELECT %2$s FROM jsonb_populate_record(NULL::%1$s, $1)', rel, array_to_string(cols, ', ')) USING target;
    GET DIAGNOSTICS n = ROW_COUNT;
  ELSIF target IS NOT NULL THEN
    SELECT array_agg(quote_ident(c) ORDER BY c) INTO cols FROM jsonb_object_keys(target) c WHERE cur -> c IS DISTINCT FROM target -> c;
    IF cols IS NOT NULL THEN
      action := 'update';
      EXECUTE format('UPDATE %1$s t SET (%3$s) = (SELECT %3$s FROM jsonb_populate_record(NULL::%1$s, $2)) FROM jsonb_populate_record(NULL::%1$s, $1) k WHERE %2$s',
        rel, cond, array_to_string(cols, ', ')) USING e.row_key, target;
      GET DIAGNOSTICS n = ROW_COUNT;
    END IF;
  END IF;
  PERFORM set_config('gregale_history.restoring', '', true);
  IF action <> 'none' AND n <> 1 THEN
    RAISE EXCEPTION 'the caller may not % the row of entry % (row-level security)', action, e.id USING ERRCODE = '42501';
  END IF;
  -- Report only the columns that change.
  IF action = 'update' THEN
    SELECT jsonb_object_agg(c, cur -> c), jsonb_object_agg(c, target -> c) INTO cur, target
      FROM jsonb_object_keys(target) c WHERE cur -> c IS DISTINCT FROM target -> c;
  END IF;
  RETURN jsonb_build_object('entry_id', e.id, 'table', e.relation_schema || '.' || e.relation_name, 'row_key', e.row_key,
    'action', action, 'before', cur, 'after', target, 'conflicts', to_jsonb(conflicts));
END $$;
REVOKE ALL ON FUNCTION gregale_history.restore_entry(bigint, boolean, boolean) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION gregale_history.restore_entry(bigint, boolean, boolean) TO PUBLIC;

-- restore applies entries in the order given, newest first, in one
-- transaction. A dry run, or a conflict without force, rolls every step back
-- and still reports them.
CREATE OR REPLACE FUNCTION gregale_history.restore(entry_ids bigint[], as_of boolean, force boolean, dry_run boolean) RETURNS jsonb
LANGUAGE plpgsql VOLATILE SECURITY INVOKER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
  steps jsonb := '[]';
  step jsonb;
  refused boolean := false;
  applied boolean := false;
  i bigint;
BEGIN
  IF cardinality($1) > 1000 THEN
    RAISE EXCEPTION 'a restore covers at most 1000 entries, not %', cardinality($1) USING ERRCODE = '22023';
  END IF;
  BEGIN
    FOREACH i IN ARRAY $1 LOOP
      step := gregale_history.restore_entry(i, $2, $3);
      steps := steps || jsonb_build_array(step);
      refused := refused OR (jsonb_array_length(step -> 'conflicts') > 0 AND NOT $3);
    END LOOP;
    IF $4 OR refused THEN
      RAISE EXCEPTION 'rolled back' USING ERRCODE = 'GH001';
    END IF;
    applied := true;
  EXCEPTION WHEN SQLSTATE 'GH001' THEN
    applied := false;
  END;
  RETURN jsonb_build_object('applied', applied, 'dry_run', $4, 'refused', refused, 'steps', steps);
END $$;
REVOKE ALL ON FUNCTION gregale_history.restore(bigint[], boolean, boolean, boolean) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION gregale_history.restore(bigint[], boolean, boolean, boolean) TO PUBLIC;

-- The API's restore calls, run as the caller. history_restore puts back one
-- entry (or the row as of it); history_undo_request undoes every change one
-- request made, or the latest run of a scheduled job.
CREATE OR REPLACE FUNCTION {{schema}}.history_restore(entry_id bigint, as_of boolean DEFAULT false, force boolean DEFAULT false, dry_run boolean DEFAULT false)
  RETURNS jsonb LANGUAGE sql VOLATILE SECURITY INVOKER SET search_path = pg_catalog AS $body$
    SELECT gregale_history.restore(ARRAY[$1], coalesce($2, false), coalesce($3, false), coalesce($4, false))
  $body$;
REVOKE ALL ON FUNCTION {{schema}}.history_restore(bigint, boolean, boolean, boolean) FROM PUBLIC;
COMMENT ON FUNCTION {{schema}}.history_restore(bigint, boolean, boolean, boolean) IS '@gregale:rpc';

CREATE OR REPLACE FUNCTION {{schema}}.history_undo_request(request_id text DEFAULT NULL, job text DEFAULT NULL, force boolean DEFAULT false, dry_run boolean DEFAULT false)
  RETURNS jsonb LANGUAGE plpgsql VOLATILE SECURITY INVOKER SET search_path = pg_catalog, pg_temp AS $body$
DECLARE
  rid text := $1;
  ids bigint[];
BEGIN
  IF (rid IS NULL) = ($2 IS NULL) THEN
    RAISE EXCEPTION 'name a request_id or a job, not both' USING ERRCODE = '22023';
  END IF;
  IF rid IS NULL THEN
    SELECT e.request_id INTO rid FROM gregale_history.entries e WHERE e.actor_job = $2 AND e.request_id IS NOT NULL ORDER BY e.id DESC LIMIT 1;
    IF rid IS NULL THEN
      RAISE EXCEPTION 'job % made no change the caller can see', $2 USING ERRCODE = 'P0002';
    END IF;
  END IF;
  SELECT array_agg(e.id ORDER BY e.id DESC) INTO ids FROM gregale_history.entries e WHERE e.request_id = rid;
  IF ids IS NULL THEN
    RAISE EXCEPTION 'request % made no change the caller can see', rid USING ERRCODE = 'P0002';
  END IF;
  RETURN gregale_history.restore(ids, false, coalesce($3, false), coalesce($4, false)) || jsonb_build_object('request_id', rid);
END $body$;
REVOKE ALL ON FUNCTION {{schema}}.history_undo_request(text, text, boolean, boolean) FROM PUBLIC;
COMMENT ON FUNCTION {{schema}}.history_undo_request(text, text, boolean, boolean) IS '@gregale:rpc';
