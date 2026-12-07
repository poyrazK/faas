-- Data API embeddings (ADR-20261129170000). `gregale data-api search add
-- --embed-with MODEL` writes this before each table's part, so every
-- statement here can run again. A trigger on each embedded table queues the
-- rows whose source text changed in {{schema}}.gregale_embed_jobs, inside the
-- writing transaction. The Data API claims queued rows, embeds their text
-- through the AI gateway and stores the vectors.

CREATE SCHEMA IF NOT EXISTS gregale_embed;
REVOKE ALL ON SCHEMA gregale_embed FROM PUBLIC;

-- What each embedded table embeds, written by its migration.
CREATE TABLE IF NOT EXISTS {{schema}}.gregale_embed_targets (
  relation_name text PRIMARY KEY CHECK (relation_name ~ '^[a-z_][a-z0-9_]{0,62}$'),
  embedding_column text NOT NULL CHECK (embedding_column ~ '^[a-z_][a-z0-9_]{0,62}$'),
  source_columns text[] NOT NULL CHECK (cardinality(source_columns) BETWEEN 1 AND 16),
  model text NOT NULL CHECK (model ~ '^[A-Za-z0-9][A-Za-z0-9._:/@-]{0,127}$'),
  dimensions integer NOT NULL CHECK (dimensions BETWEEN 1 AND 2000),
  match_function text NOT NULL CHECK (match_function ~ '^[a-z][a-z0-9_]{0,62}$')
);
-- hybrid_search_<table> (ADR-20261129190000) also takes query text the Data API embeds.
ALTER TABLE {{schema}}.gregale_embed_targets ADD COLUMN IF NOT EXISTS hybrid_function text CHECK (hybrid_function ~ '^[a-z][a-z0-9_]{0,62}$');
ALTER TABLE {{schema}}.gregale_embed_targets ENABLE ROW LEVEL SECURITY;

-- One queued row per source row: a later change of a queued row bumps its
-- version, so a vector computed from older text is never stored.
CREATE TABLE IF NOT EXISTS {{schema}}.gregale_embed_jobs (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  relation_name text NOT NULL,
  row_key jsonb NOT NULL,
  version integer NOT NULL DEFAULT 1,
  enqueued_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  available_at timestamptz NOT NULL DEFAULT '-infinity',
  attempts integer NOT NULL DEFAULT 0,
  claimed_by text,
  claimed_until timestamptz,
  failed_at timestamptz,
  failure_code text CHECK (octet_length(failure_code) <= 64),
  UNIQUE (relation_name, row_key)
);
ALTER TABLE {{schema}}.gregale_embed_jobs ENABLE ROW LEVEL SECURITY;
CREATE INDEX IF NOT EXISTS gregale_embed_jobs_pending ON {{schema}}.gregale_embed_jobs (available_at, id) WHERE failed_at IS NULL;

-- Only the Data API's embedder reads them: it adds the gateway-owned
-- gregale_access = 'embed' claim, which the gateway never gives a client
-- request. Triggers queue rows as the owner, which RLS skips.
DROP POLICY IF EXISTS gregale_embed_relay ON {{schema}}.gregale_embed_targets;
CREATE POLICY gregale_embed_relay ON {{schema}}.gregale_embed_targets FOR SELECT
  USING (coalesce(nullif(current_setting('request.jwt.claims', true), '')::jsonb ->> 'gregale_access', '') = 'embed');
DROP POLICY IF EXISTS gregale_embed_relay ON {{schema}}.gregale_embed_jobs;
CREATE POLICY gregale_embed_relay ON {{schema}}.gregale_embed_jobs
  USING (coalesce(nullif(current_setting('request.jwt.claims', true), '')::jsonb ->> 'gregale_access', '') = 'embed')
  WITH CHECK (coalesce(nullif(current_setting('request.jwt.claims', true), '')::jsonb ->> 'gregale_access', '') = 'embed');

-- enqueue queues the row by its primary key. Rows of one table share a
-- queue entry, so repeated edits before the embedder runs cost one call.
CREATE OR REPLACE FUNCTION gregale_embed.enqueue() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
  row_key jsonb;
BEGIN
  SELECT jsonb_object_agg(a.attname, to_jsonb(NEW) -> a.attname::text) INTO row_key
    FROM pg_index i CROSS JOIN LATERAL unnest(i.indkey) k(attnum)
    JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum
   WHERE i.indrelid = TG_RELID AND i.indisprimary;
  IF row_key IS NULL THEN
    RAISE EXCEPTION 'embedding % needs a primary key', TG_TABLE_NAME USING ERRCODE = '55000';
  END IF;
  EXECUTE format('INSERT INTO %I.gregale_embed_jobs AS j (relation_name, row_key) VALUES ($1, $2)
    ON CONFLICT (relation_name, row_key) DO UPDATE
    SET version = j.version + 1, available_at = ''-infinity'', attempts = 0, failed_at = NULL, failure_code = NULL', TG_TABLE_SCHEMA)
    USING TG_TABLE_NAME, row_key;
  RETURN NULL;
END
$$;
REVOKE ALL ON FUNCTION gregale_embed.enqueue() FROM PUBLIC;

-- retry_failed queues failed rows again, for the schema owner after fixing
-- the cause (a model the gateway refused, a missing AI integration).
CREATE OR REPLACE FUNCTION gregale_embed.retry_failed() RETURNS bigint
LANGUAGE sql SET search_path = pg_catalog, pg_temp AS $$
  WITH retried AS (
    UPDATE {{schema}}.gregale_embed_jobs SET failed_at = NULL, failure_code = NULL, attempts = 0, available_at = '-infinity'
     WHERE failed_at IS NOT NULL RETURNING 1)
  SELECT count(*) FROM retried
$$;
REVOKE ALL ON FUNCTION gregale_embed.retry_failed() FROM PUBLIC;

-- gregale_embed_key is the WHERE clause that finds a queued row: each
-- primary key column compared with row_key ($1), cast to the column's type.
CREATE OR REPLACE FUNCTION gregale_embed.key_condition(relation regclass) RETURNS text
LANGUAGE sql STABLE SET search_path = pg_catalog, pg_temp AS $$
  SELECT string_agg(format('t.%I = ($1 ->> %L)::%s', a.attname, a.attname, format_type(a.atttypid, a.atttypmod)), ' AND ')
    FROM pg_index i CROSS JOIN LATERAL unnest(i.indkey) k(attnum)
    JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum
   WHERE i.indrelid = relation AND i.indisprimary
$$;
REVOKE ALL ON FUNCTION gregale_embed.key_condition(regclass) FROM PUBLIC;

-- The embedder's claim and settlement run as the Data API login and RLS
-- decides what they touch. They carry no @gregale:rpc marker, so the gateway
-- never routes them, and they refuse callers without the embedder's claim.
CREATE OR REPLACE FUNCTION {{schema}}.gregale_embed_claim(relay text, max_jobs integer, lease_ms integer)
RETURNS SETOF {{schema}}.gregale_embed_jobs
LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
DECLARE
  claimed bigint[];
BEGIN
  IF coalesce(nullif(current_setting('request.jwt.claims', true), '')::jsonb ->> 'gregale_access', '') <> 'embed' THEN
    RAISE EXCEPTION 'embedding jobs are read only by the Data API' USING ERRCODE = '42501';
  END IF;
  IF relay IS NULL OR relay !~ '^[A-Za-z0-9._:-]{1,128}$' OR max_jobs IS NULL OR max_jobs NOT BETWEEN 1 AND 64
     OR lease_ms IS NULL OR lease_ms NOT BETWEEN 1000 AND 300000 THEN
    RAISE EXCEPTION 'invalid claim' USING ERRCODE = '22023';
  END IF;
  SELECT array_agg(id) INTO claimed FROM (
    SELECT id FROM {{schema}}.gregale_embed_jobs
     WHERE failed_at IS NULL AND available_at <= clock_timestamp() AND (claimed_until IS NULL OR claimed_until < clock_timestamp())
     ORDER BY available_at, id LIMIT max_jobs FOR UPDATE SKIP LOCKED
  ) head;
  RETURN QUERY
  UPDATE {{schema}}.gregale_embed_jobs j
     SET claimed_by = relay, claimed_until = clock_timestamp() + lease_ms * interval '1 millisecond', attempts = j.attempts + 1
   WHERE j.id = ANY (coalesce(claimed, '{}'))
  RETURNING j.*;
END
$$;

-- gregale_embed_source returns the text of claimed rows, joined from their
-- source columns. It reads past the table's row-level security (it runs as
-- the owner) and only for the embedder. content is null for a row that is
-- gone or a table that is no longer embedded.
CREATE OR REPLACE FUNCTION {{schema}}.gregale_embed_source(relay text, job_ids bigint[])
RETURNS TABLE (id bigint, version integer, model text, dimensions integer, content text)
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
#variable_conflict use_column
DECLARE
  job record;
  target record;
  relation regclass;
BEGIN
  IF coalesce(nullif(current_setting('request.jwt.claims', true), '')::jsonb ->> 'gregale_access', '') <> 'embed' THEN
    RAISE EXCEPTION 'embedding sources are read only by the Data API' USING ERRCODE = '42501';
  END IF;
  IF relay IS NULL OR cardinality(job_ids) > 64 THEN
    RAISE EXCEPTION 'invalid source request' USING ERRCODE = '22023';
  END IF;
  FOR job IN SELECT j.id, j.version, j.relation_name, j.row_key FROM {{schema}}.gregale_embed_jobs j
              WHERE j.id = ANY (coalesce(job_ids, '{}')) AND j.claimed_by = relay ORDER BY j.id LOOP
    SELECT t.* INTO target FROM {{schema}}.gregale_embed_targets t WHERE t.relation_name = job.relation_name;
    relation := to_regclass(format('%I.%I', '{{schema}}', job.relation_name));
    id := job.id;
    version := job.version;
    model := target.model;
    dimensions := target.dimensions;
    content := NULL;
    IF target.relation_name IS NOT NULL AND relation IS NOT NULL THEN
      EXECUTE format('SELECT concat_ws(E''\n\n'', %s) FROM %s t WHERE %s',
        (SELECT string_agg(format('t.%I::text', c), ', ') FROM unnest(target.source_columns) c),
        relation, gregale_embed.key_condition(relation))
        INTO content USING job.row_key;
    END IF;
    RETURN NEXT;
  END LOOP;
END
$$;

-- gregale_embed_store writes vectors for claimed rows whose text did not
-- change since the claim, and removes their queue entries; a null embedding
-- clears the column (the text became empty). A row changed meanwhile goes
-- back to the queue. It writes past row-level security (it runs as the
-- owner), only for the embedder, and records no change hook event: a
-- vector is derived from the row, not a change to it.
CREATE OR REPLACE FUNCTION {{schema}}.gregale_embed_store(relay text, results jsonb)
RETURNS integer LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
  r record;
  job record;
  target record;
  relation regclass;
  ext text;
  stored integer := 0;
BEGIN
  IF coalesce(nullif(current_setting('request.jwt.claims', true), '')::jsonb ->> 'gregale_access', '') <> 'embed' THEN
    RAISE EXCEPTION 'embeddings are stored only by the Data API' USING ERRCODE = '42501';
  END IF;
  IF relay IS NULL OR jsonb_typeof(coalesce(results, '[]')) <> 'array' OR jsonb_array_length(coalesce(results, '[]')) > 64 THEN
    RAISE EXCEPTION 'invalid results' USING ERRCODE = '22023';
  END IF;
  SELECT n.nspname INTO ext FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace WHERE e.extname = 'vector';
  PERFORM set_config('gregale_hooks.skip', 'on', true);
  FOR r IN SELECT * FROM jsonb_to_recordset(coalesce(results, '[]')) AS x(id bigint, version integer, embedding jsonb) LOOP
    SELECT j.* INTO job FROM {{schema}}.gregale_embed_jobs j WHERE j.id = r.id AND j.claimed_by = relay FOR UPDATE;
    CONTINUE WHEN job.id IS NULL;
    IF job.version IS DISTINCT FROM r.version THEN
      UPDATE {{schema}}.gregale_embed_jobs SET claimed_by = NULL, claimed_until = NULL WHERE id = job.id;
      CONTINUE;
    END IF;
    SELECT t.* INTO target FROM {{schema}}.gregale_embed_targets t WHERE t.relation_name = job.relation_name;
    relation := to_regclass(format('%I.%I', '{{schema}}', job.relation_name));
    IF target.relation_name IS NOT NULL AND relation IS NOT NULL AND ext IS NOT NULL THEN
      IF r.embedding IS NOT NULL AND jsonb_typeof(r.embedding) <> 'null'
         AND (jsonb_typeof(r.embedding) <> 'array' OR jsonb_array_length(r.embedding) <> target.dimensions) THEN
        RAISE EXCEPTION 'embedding for job % has the wrong shape', job.id USING ERRCODE = '22023';
      END IF;
      EXECUTE format('UPDATE %s t SET %I = $2::text::%I.vector(%s) WHERE %s',
        relation, target.embedding_column, ext, target.dimensions, gregale_embed.key_condition(relation))
        USING job.row_key, nullif(r.embedding, 'null'::jsonb);
    END IF;
    DELETE FROM {{schema}}.gregale_embed_jobs WHERE id = job.id;
    stored := stored + 1;
  END LOOP;
  RETURN stored;
END
$$;

-- gregale_embed_settle removes queue entries for rows that are gone, marks
-- permanently refused ones failed, and returns the rest of the claim to wait
-- retry_after_ms. A row is failed after 8 attempts.
CREATE OR REPLACE FUNCTION {{schema}}.gregale_embed_settle(relay text, done bigint[], failed jsonb, retry_after_ms integer)
RETURNS void LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
  IF coalesce(nullif(current_setting('request.jwt.claims', true), '')::jsonb ->> 'gregale_access', '') <> 'embed' THEN
    RAISE EXCEPTION 'embedding jobs are settled only by the Data API' USING ERRCODE = '42501';
  END IF;
  IF relay IS NULL OR relay !~ '^[A-Za-z0-9._:-]{1,128}$' OR retry_after_ms IS NULL OR retry_after_ms NOT BETWEEN 0 AND 3600000
     OR jsonb_typeof(coalesce(failed, '[]')) <> 'array' THEN
    RAISE EXCEPTION 'invalid settlement' USING ERRCODE = '22023';
  END IF;
  DELETE FROM {{schema}}.gregale_embed_jobs WHERE claimed_by = relay AND id = ANY (coalesce(done, '{}'));
  UPDATE {{schema}}.gregale_embed_jobs j
     SET failed_at = clock_timestamp(), failure_code = left(f.code, 64), claimed_by = NULL, claimed_until = NULL
    FROM jsonb_to_recordset(coalesce(failed, '[]')) AS f(id bigint, code text)
   WHERE j.id = f.id AND j.claimed_by = relay;
  UPDATE {{schema}}.gregale_embed_jobs
     SET failed_at = clock_timestamp(), failure_code = 'embedding_attempts_exhausted', claimed_by = NULL, claimed_until = NULL
   WHERE claimed_by = relay AND attempts >= 8;
  UPDATE {{schema}}.gregale_embed_jobs
     SET claimed_by = NULL, claimed_until = NULL,
         available_at = clock_timestamp() + retry_after_ms * interval '1 millisecond'
   WHERE claimed_by = relay;
END
$$;

-- gregale_embed_status counts queued and failed rows for `search status`.
CREATE OR REPLACE FUNCTION {{schema}}.gregale_embed_status()
RETURNS jsonb LANGUAGE plpgsql STABLE SET search_path = pg_catalog, pg_temp AS $$
BEGIN
  IF coalesce(nullif(current_setting('request.jwt.claims', true), '')::jsonb ->> 'gregale_access', '') <> 'embed' THEN
    RAISE EXCEPTION 'embedding status is read only by the Data API' USING ERRCODE = '42501';
  END IF;
  RETURN jsonb_build_object('version', 1, 'tables', coalesce((
    SELECT jsonb_agg(jsonb_build_object('table', t.relation_name, 'model', t.model,
      'pending', (SELECT count(*) FROM {{schema}}.gregale_embed_jobs j WHERE j.relation_name = t.relation_name AND j.failed_at IS NULL),
      'failed', (SELECT count(*) FROM {{schema}}.gregale_embed_jobs j WHERE j.relation_name = t.relation_name AND j.failed_at IS NOT NULL),
      'oldest_pending_at', (SELECT min(j.enqueued_at) FROM {{schema}}.gregale_embed_jobs j WHERE j.relation_name = t.relation_name AND j.failed_at IS NULL),
      'last_failure_code', (SELECT j.failure_code FROM {{schema}}.gregale_embed_jobs j WHERE j.relation_name = t.relation_name AND j.failed_at IS NOT NULL ORDER BY j.failed_at DESC LIMIT 1))
      ORDER BY t.relation_name)
    FROM {{schema}}.gregale_embed_targets t), '[]'::jsonb));
END
$$;

-- The embedder's functions run only as the Data API's own login role. Their
-- claim check reads request.jwt.claims, which any SQL session can set for
-- itself, and source and store read and write past row-level security; so
-- EXECUTE goes to that one role, not PUBLIC. The role is, in order: the one
-- named by gregale.data_api_role (SET LOCAL before this migration), the
-- data_api role paired with this migration binding's marker, or the local
-- development role gregale_data_api.
DO $$
DECLARE
  runtime text := nullif(current_setting('gregale.data_api_role', true), '');
  binding text := substring(coalesce(shobj_description((SELECT oid FROM pg_roles WHERE rolname = session_user), 'pg_authid'), '')
    FROM '^gregale:credential:v1:([0-9a-f]{40}):migration$');
BEGIN
  REVOKE ALL ON FUNCTION {{schema}}.gregale_embed_claim(text, integer, integer) FROM PUBLIC;
  REVOKE ALL ON FUNCTION {{schema}}.gregale_embed_source(text, bigint[]) FROM PUBLIC;
  REVOKE ALL ON FUNCTION {{schema}}.gregale_embed_store(text, jsonb) FROM PUBLIC;
  REVOKE ALL ON FUNCTION {{schema}}.gregale_embed_settle(text, bigint[], jsonb, integer) FROM PUBLIC;
  REVOKE ALL ON FUNCTION {{schema}}.gregale_embed_status() FROM PUBLIC;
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
  EXECUTE format('GRANT EXECUTE ON FUNCTION {{schema}}.gregale_embed_claim(text, integer, integer) TO %I', runtime);
  EXECUTE format('GRANT EXECUTE ON FUNCTION {{schema}}.gregale_embed_source(text, bigint[]) TO %I', runtime);
  EXECUTE format('GRANT EXECUTE ON FUNCTION {{schema}}.gregale_embed_store(text, jsonb) TO %I', runtime);
  EXECUTE format('GRANT EXECUTE ON FUNCTION {{schema}}.gregale_embed_settle(text, bigint[], jsonb, integer) TO %I', runtime);
  EXECUTE format('GRANT EXECUTE ON FUNCTION {{schema}}.gregale_embed_status() TO %I', runtime);
END
$$;

-- gregale_embed_query returns the vector the Data API computed for a search
-- function's query text. The Data API sends it in a header only it can set,
-- bound to the SHA-256 of the model and the text, so a vector never answers a
-- different query.
CREATE OR REPLACE FUNCTION {{schema}}.gregale_embed_query(model text, query text)
RETURNS double precision[] LANGUAGE plpgsql STABLE SET search_path = pg_catalog, pg_temp AS $$
DECLARE
  header text := nullif(current_setting('request.headers', true), '')::jsonb ->> 'x-gregale-query-embedding';
BEGIN
  IF query IS NULL THEN
    RAISE EXCEPTION 'pass query or query_embedding' USING ERRCODE = '22023';
  END IF;
  IF header IS NULL OR split_part(header, ':', 1) <> encode(sha256(convert_to(model || E'\n' || query, 'UTF8')), 'hex') THEN
    RAISE EXCEPTION 'query text is embedded by the Data API; call this function through the Data API (match functions also take query_embedding)' USING ERRCODE = '22023';
  END IF;
  RETURN string_to_array(split_part(header, ':', 2), ',')::double precision[];
END
$$;
GRANT EXECUTE ON FUNCTION {{schema}}.gregale_embed_query(text, text) TO PUBLIC;
