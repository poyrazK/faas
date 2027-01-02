-- Knowledge base "knowledge" (ADR-20270101112429), part 1: tables and who may
-- read them. `gregale knowledge create` writes this, then vector and keyword
-- search over the chunks, then part 2 (knowledge.sql).
SET LOCAL lock_timeout = '5s';

-- Enabled here when this role may do it; the search part says what to do
-- when it may not.
DO $$
BEGIN
  CREATE EXTENSION IF NOT EXISTS vector;
EXCEPTION WHEN insufficient_privilege OR feature_not_supported OR undefined_file THEN NULL;
END
$$;

-- gregale_kb_manager is true only inside the management functions, called by
-- a trusted backend for itself: a server key that names no user and no agent
-- and is not the key of the MCP data tools. Outside those functions a server
-- key reads like anyone else, so a forgotten tenant never returns every
-- customer's documents.
CREATE OR REPLACE FUNCTION api.gregale_kb_manager() RETURNS boolean
LANGUAGE sql STABLE SET search_path = pg_catalog, pg_temp AS $$
  SELECT coalesce(current_setting('gregale_kb.manage', true) = 'on'
    AND c ->> 'gregale_access' = 'server' AND c ->> 'sub' IS NULL AND c ->> 'gregale_agent' IS NULL
    AND c ->> 'gregale_server_key' IS DISTINCT FROM 'm', false)
  FROM (SELECT nullif(current_setting('request.jwt.claims', true), '')::jsonb AS c) claims
$$;
-- Managed databases take EXECUTE away from PUBLIC by default, and a release
-- grants only functions marked as RPCs. The policies and the functions of
-- part 2 call these helpers as the caller, who gains nothing by calling one:
-- none runs as the owner.
GRANT EXECUTE ON FUNCTION api.gregale_kb_manager() TO PUBLIC;

-- The caller's tenant: the gateway-owned claim a server key's
-- X-Gregale-Tenant header becomes, or a signed-in user's org_id claim.
CREATE OR REPLACE FUNCTION api.gregale_kb_knowledge_tenant() RETURNS text
LANGUAGE sql STABLE SET search_path = pg_catalog, pg_temp AS $$
  SELECT nullif(CASE c ->> 'gregale_access' WHEN 'server' THEN c ->> 'gregale_server_tenant' WHEN 'user' THEN c ->> 'org_id' END, '')
  FROM (SELECT nullif(current_setting('request.jwt.claims', true), '')::jsonb AS c) claims
$$;
GRANT EXECUTE ON FUNCTION api.gregale_kb_knowledge_tenant() TO PUBLIC;

CREATE TABLE IF NOT EXISTS api.gregale_kb_knowledge_members (
  tenant text NOT NULL CHECK (tenant <> '' AND octet_length(tenant) <= 255),
  group_name text NOT NULL CHECK (group_name <> '' AND octet_length(group_name) <= 255),
  subject text NOT NULL CHECK (subject <> '' AND octet_length(subject) <= 255),
  PRIMARY KEY (tenant, group_name, subject)
);
CREATE INDEX IF NOT EXISTS gregale_kb_knowledge_members_subject ON api.gregale_kb_knowledge_members (tenant, subject);
ALTER TABLE api.gregale_kb_knowledge_members ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS gregale_kb_manage ON api.gregale_kb_knowledge_members;
CREATE POLICY gregale_kb_manage ON api.gregale_kb_knowledge_members
  USING ((SELECT api.gregale_kb_manager())) WITH CHECK ((SELECT api.gregale_kb_manager()));
DROP POLICY IF EXISTS gregale_kb_own ON api.gregale_kb_knowledge_members;
CREATE POLICY gregale_kb_own ON api.gregale_kb_knowledge_members FOR SELECT
  USING ((SELECT current_setting('gregale_kb.read', true) = 'on') AND tenant = (SELECT api.gregale_kb_knowledge_tenant())
    AND subject = (SELECT nullif(current_setting('request.jwt.claims', true), '')::jsonb ->> 'sub'));

-- What the caller answers to. Null, which matches no document, for anonymous
-- requests and the platform's own internal calls.
CREATE OR REPLACE FUNCTION api.gregale_kb_knowledge_principals() RETURNS text[]
LANGUAGE sql STABLE SET search_path = pg_catalog, pg_temp AS $$
  SELECT CASE WHEN c ->> 'gregale_access' IN ('server', 'user') THEN
    ARRAY['everyone'] || CASE WHEN c ->> 'sub' <> '' THEN ARRAY['user:' || (c ->> 'sub')] ELSE '{}' END
    || ARRAY(SELECT 'group:' || m.group_name FROM api.gregale_kb_knowledge_members m
             WHERE m.tenant = api.gregale_kb_knowledge_tenant() AND m.subject = c ->> 'sub') END
  FROM (SELECT nullif(current_setting('request.jwt.claims', true), '')::jsonb AS c) claims
$$;
GRANT EXECUTE ON FUNCTION api.gregale_kb_knowledge_principals() TO PUBLIC;

-- A document belongs to one tenant or is shared with all of them. readers
-- lists who may read it: everyone (in its tenant), user:<subject> or
-- group:<name>. Empty means nobody. generation is the one search reads; next
-- holds an update until all of its chunks have vectors.
CREATE TABLE IF NOT EXISTS api.gregale_kb_knowledge_documents (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  source text NOT NULL CHECK (source <> '' AND octet_length(source) <= 255),
  external_id text NOT NULL CHECK (external_id <> '' AND octet_length(external_id) <= 1024),
  tenant text CHECK (tenant <> '' AND octet_length(tenant) <= 255),
  shared boolean NOT NULL DEFAULT false,
  readers text[] NOT NULL DEFAULT '{}',
  title text,
  url text,
  source_version text,
  digest text,
  generation integer NOT NULL DEFAULT 0,
  last_generation integer NOT NULL DEFAULT 0,
  next jsonb,
  created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  indexed_at timestamptz,
  CHECK (shared = (tenant IS NULL)),
  -- Subjects and groups mean something only inside a tenant.
  CHECK (NOT shared OR readers <@ ARRAY['everyone'])
);
CREATE UNIQUE INDEX IF NOT EXISTS gregale_kb_knowledge_documents_external
  ON api.gregale_kb_knowledge_documents (coalesce(tenant, ''), source, external_id);
CREATE INDEX IF NOT EXISTS gregale_kb_knowledge_documents_same_id ON api.gregale_kb_knowledge_documents (source, external_id);
CREATE INDEX IF NOT EXISTS gregale_kb_knowledge_documents_tenant ON api.gregale_kb_knowledge_documents (tenant);
CREATE INDEX IF NOT EXISTS gregale_kb_knowledge_documents_shared ON api.gregale_kb_knowledge_documents (id) WHERE shared;
ALTER TABLE api.gregale_kb_knowledge_documents ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS gregale_kb_manage ON api.gregale_kb_knowledge_documents;
CREATE POLICY gregale_kb_manage ON api.gregale_kb_knowledge_documents
  USING ((SELECT api.gregale_kb_manager())) WITH CHECK ((SELECT api.gregale_kb_manager()));
-- Only the search function turns gregale_kb.read on, and no request can. A row
-- names its other readers, so reading the table directly, or through a foreign
-- key of another table, returns nothing.
DROP POLICY IF EXISTS gregale_kb_read ON api.gregale_kb_knowledge_documents;
CREATE POLICY gregale_kb_read ON api.gregale_kb_knowledge_documents FOR SELECT
  USING ((SELECT current_setting('gregale_kb.read', true) = 'on') AND generation > 0 AND readers && (SELECT api.gregale_kb_knowledge_principals())
    AND (shared OR tenant = (SELECT api.gregale_kb_knowledge_tenant())));

-- JavaScript's trim decides what the embedder skips, so text that is blank to
-- it may not be stored: its vector would never come.
CREATE OR REPLACE FUNCTION api.gregale_kb_blank(content text) RETURNS boolean
LANGUAGE sql IMMUTABLE SET search_path = pg_catalog, pg_temp AS $$
  SELECT coalesce(btrim(content, E' \t\n\u000b\f\r\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000\ufeff') = '', true)
$$;
GRANT EXECUTE ON FUNCTION api.gregale_kb_blank(text) TO PUBLIC;

-- A document's distinct passages. One row serves every version that has the
-- passage, so an edit writes no vector that is already stored. document_id has
-- no foreign key: its cascade would wait for an embedder that waits for the
-- document. A trigger of part 2 deletes the passages with their document.
CREATE TABLE IF NOT EXISTS api.gregale_kb_knowledge_chunks (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  document_id uuid NOT NULL,
  heading text NOT NULL DEFAULT '',
  content text NOT NULL CHECK (NOT api.gregale_kb_blank(content)),
  digest text NOT NULL,
  UNIQUE (document_id, digest)
);

-- Where a version of a document has each passage.
CREATE TABLE IF NOT EXISTS api.gregale_kb_knowledge_placements (
  document_id uuid NOT NULL REFERENCES api.gregale_kb_knowledge_documents (id) ON DELETE CASCADE,
  generation integer NOT NULL,
  position integer NOT NULL,
  chunk_id bigint NOT NULL REFERENCES api.gregale_kb_knowledge_chunks (id) ON DELETE CASCADE,
  locator jsonb NOT NULL DEFAULT '{}',
  PRIMARY KEY (document_id, generation, position)
);
CREATE INDEX IF NOT EXISTS gregale_kb_knowledge_placements_chunk ON api.gregale_kb_knowledge_placements (chunk_id);
ALTER TABLE api.gregale_kb_knowledge_placements ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS gregale_kb_manage ON api.gregale_kb_knowledge_placements;
CREATE POLICY gregale_kb_manage ON api.gregale_kb_knowledge_placements
  USING ((SELECT api.gregale_kb_manager())) WITH CHECK ((SELECT api.gregale_kb_manager()));
-- The document's own policy applies inside this subquery, and this one inside
-- the next: a passage is readable only with its document, and only when the
-- current version has it.
DROP POLICY IF EXISTS gregale_kb_read ON api.gregale_kb_knowledge_placements;
CREATE POLICY gregale_kb_read ON api.gregale_kb_knowledge_placements FOR SELECT
  USING (EXISTS (SELECT 1 FROM api.gregale_kb_knowledge_documents d
    WHERE d.id = document_id AND d.generation = gregale_kb_knowledge_placements.generation));

ALTER TABLE api.gregale_kb_knowledge_chunks ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS gregale_kb_manage ON api.gregale_kb_knowledge_chunks;
CREATE POLICY gregale_kb_manage ON api.gregale_kb_knowledge_chunks
  USING ((SELECT api.gregale_kb_manager())) WITH CHECK ((SELECT api.gregale_kb_manager()));
DROP POLICY IF EXISTS gregale_kb_read ON api.gregale_kb_knowledge_chunks;
CREATE POLICY gregale_kb_read ON api.gregale_kb_knowledge_chunks FOR SELECT
  USING (EXISTS (SELECT 1 FROM api.gregale_kb_knowledge_placements p WHERE p.chunk_id = gregale_kb_knowledge_chunks.id));

-- Another model's vectors cannot be compared with these.
DO $$
BEGIN
  IF to_regclass('api.gregale_embed_targets') IS NOT NULL THEN
    IF EXISTS (SELECT 1 FROM api.gregale_embed_targets WHERE relation_name = 'gregale_kb_knowledge_chunks' AND (model, dimensions) IS DISTINCT FROM ('tiny', 3)) THEN
      RAISE EXCEPTION 'knowledge base knowledge already uses another embedding model' USING HINT = 'Create a second knowledge base with the new model and add the documents to it.';
    END IF;
  END IF;
END
$$;

-- Generated by gregale data-api search add api.gregale_kb_knowledge_chunks --embed-with tiny --source heading,content --dimensions 3 --embedding embedding --distance cosine.
SET LOCAL lock_timeout = '5s';

-- Data API embeddings (ADR-20261129170000). `gregale data-api search add
-- --embed-with MODEL` writes this before each table's part, so every
-- statement here can run again. A trigger on each embedded table queues the
-- rows whose source text changed in api.gregale_embed_jobs, inside the
-- writing transaction. The Data API claims queued rows, embeds their text
-- through the AI gateway and stores the vectors.

CREATE SCHEMA IF NOT EXISTS gregale_embed;
REVOKE ALL ON SCHEMA gregale_embed FROM PUBLIC;

-- What each embedded table embeds, written by its migration.
CREATE TABLE IF NOT EXISTS api.gregale_embed_targets (
  relation_name text PRIMARY KEY CHECK (relation_name ~ '^[a-z_][a-z0-9_]{0,62}$'),
  embedding_column text NOT NULL CHECK (embedding_column ~ '^[a-z_][a-z0-9_]{0,62}$'),
  source_columns text[] NOT NULL CHECK (cardinality(source_columns) BETWEEN 1 AND 16),
  model text NOT NULL CHECK (model ~ '^[A-Za-z0-9][A-Za-z0-9._:/@-]{0,127}$'),
  dimensions integer NOT NULL CHECK (dimensions BETWEEN 1 AND 2000),
  match_function text NOT NULL CHECK (match_function ~ '^[a-z][a-z0-9_]{0,62}$')
);
-- hybrid_search_<table> (ADR-20261129190000) also takes query text the Data API embeds.
ALTER TABLE api.gregale_embed_targets ADD COLUMN IF NOT EXISTS hybrid_function text CHECK (hybrid_function ~ '^[a-z][a-z0-9_]{0,62}$');
ALTER TABLE api.gregale_embed_targets ENABLE ROW LEVEL SECURITY;

-- One queued row per source row: a later change of a queued row bumps its
-- version, so a vector computed from older text is never stored.
CREATE TABLE IF NOT EXISTS api.gregale_embed_jobs (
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
ALTER TABLE api.gregale_embed_jobs ENABLE ROW LEVEL SECURITY;
CREATE INDEX IF NOT EXISTS gregale_embed_jobs_pending ON api.gregale_embed_jobs (available_at, id) WHERE failed_at IS NULL;

-- Only the Data API's embedder reads them: it adds the gateway-owned
-- gregale_access = 'embed' claim, which the gateway never gives a client
-- request. Triggers queue rows as the owner, which RLS skips.
DROP POLICY IF EXISTS gregale_embed_relay ON api.gregale_embed_targets;
CREATE POLICY gregale_embed_relay ON api.gregale_embed_targets FOR SELECT
  USING (coalesce(nullif(current_setting('request.jwt.claims', true), '')::jsonb ->> 'gregale_access', '') = 'embed');
DROP POLICY IF EXISTS gregale_embed_relay ON api.gregale_embed_jobs;
CREATE POLICY gregale_embed_relay ON api.gregale_embed_jobs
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
    UPDATE api.gregale_embed_jobs SET failed_at = NULL, failure_code = NULL, attempts = 0, available_at = '-infinity'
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
CREATE OR REPLACE FUNCTION api.gregale_embed_claim(relay text, max_jobs integer, lease_ms integer)
RETURNS SETOF api.gregale_embed_jobs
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
    SELECT id FROM api.gregale_embed_jobs
     WHERE failed_at IS NULL AND available_at <= clock_timestamp() AND (claimed_until IS NULL OR claimed_until < clock_timestamp())
     ORDER BY available_at, id LIMIT max_jobs FOR UPDATE SKIP LOCKED
  ) head;
  RETURN QUERY
  UPDATE api.gregale_embed_jobs j
     SET claimed_by = relay, claimed_until = clock_timestamp() + lease_ms * interval '1 millisecond', attempts = j.attempts + 1
   WHERE j.id = ANY (coalesce(claimed, '{}'))
  RETURNING j.*;
END
$$;

-- gregale_embed_source returns the text of claimed rows, joined from their
-- source columns. It reads past the table's row-level security (it runs as
-- the owner) and only for the embedder. content is null for a row that is
-- gone or a table that is no longer embedded.
CREATE OR REPLACE FUNCTION api.gregale_embed_source(relay text, job_ids bigint[])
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
  FOR job IN SELECT j.id, j.version, j.relation_name, j.row_key FROM api.gregale_embed_jobs j
              WHERE j.id = ANY (coalesce(job_ids, '{}')) AND j.claimed_by = relay ORDER BY j.id LOOP
    SELECT t.* INTO target FROM api.gregale_embed_targets t WHERE t.relation_name = job.relation_name;
    relation := to_regclass(format('%I.%I', 'api', job.relation_name));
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
CREATE OR REPLACE FUNCTION api.gregale_embed_store(relay text, results jsonb)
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
    SELECT j.* INTO job FROM api.gregale_embed_jobs j WHERE j.id = r.id AND j.claimed_by = relay FOR UPDATE;
    CONTINUE WHEN job.id IS NULL;
    IF job.version IS DISTINCT FROM r.version THEN
      UPDATE api.gregale_embed_jobs SET claimed_by = NULL, claimed_until = NULL WHERE id = job.id;
      CONTINUE;
    END IF;
    SELECT t.* INTO target FROM api.gregale_embed_targets t WHERE t.relation_name = job.relation_name;
    relation := to_regclass(format('%I.%I', 'api', job.relation_name));
    IF target.relation_name IS NOT NULL AND relation IS NOT NULL AND ext IS NOT NULL THEN
      IF r.embedding IS NOT NULL AND jsonb_typeof(r.embedding) <> 'null'
         AND (jsonb_typeof(r.embedding) <> 'array' OR jsonb_array_length(r.embedding) <> target.dimensions) THEN
        RAISE EXCEPTION 'embedding for job % has the wrong shape', job.id USING ERRCODE = '22023';
      END IF;
      EXECUTE format('UPDATE %s t SET %I = $2::text::%I.vector(%s) WHERE %s',
        relation, target.embedding_column, ext, target.dimensions, gregale_embed.key_condition(relation))
        USING job.row_key, nullif(r.embedding, 'null'::jsonb);
    END IF;
    DELETE FROM api.gregale_embed_jobs WHERE id = job.id;
    stored := stored + 1;
  END LOOP;
  RETURN stored;
END
$$;

-- gregale_embed_settle removes queue entries for rows that are gone, marks
-- permanently refused ones failed, and returns the rest of the claim to wait
-- retry_after_ms. A row is failed after 8 attempts.
CREATE OR REPLACE FUNCTION api.gregale_embed_settle(relay text, done bigint[], failed jsonb, retry_after_ms integer)
RETURNS void LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
  IF coalesce(nullif(current_setting('request.jwt.claims', true), '')::jsonb ->> 'gregale_access', '') <> 'embed' THEN
    RAISE EXCEPTION 'embedding jobs are settled only by the Data API' USING ERRCODE = '42501';
  END IF;
  IF relay IS NULL OR relay !~ '^[A-Za-z0-9._:-]{1,128}$' OR retry_after_ms IS NULL OR retry_after_ms NOT BETWEEN 0 AND 3600000
     OR jsonb_typeof(coalesce(failed, '[]')) <> 'array' THEN
    RAISE EXCEPTION 'invalid settlement' USING ERRCODE = '22023';
  END IF;
  DELETE FROM api.gregale_embed_jobs WHERE claimed_by = relay AND id = ANY (coalesce(done, '{}'));
  UPDATE api.gregale_embed_jobs j
     SET failed_at = clock_timestamp(), failure_code = left(f.code, 64), claimed_by = NULL, claimed_until = NULL
    FROM jsonb_to_recordset(coalesce(failed, '[]')) AS f(id bigint, code text)
   WHERE j.id = f.id AND j.claimed_by = relay;
  UPDATE api.gregale_embed_jobs
     SET failed_at = clock_timestamp(), failure_code = 'embedding_attempts_exhausted', claimed_by = NULL, claimed_until = NULL
   WHERE claimed_by = relay AND attempts >= 8;
  UPDATE api.gregale_embed_jobs
     SET claimed_by = NULL, claimed_until = NULL,
         available_at = clock_timestamp() + retry_after_ms * interval '1 millisecond'
   WHERE claimed_by = relay;
END
$$;

-- gregale_embed_status counts queued and failed rows for `search status`.
CREATE OR REPLACE FUNCTION api.gregale_embed_status()
RETURNS jsonb LANGUAGE plpgsql STABLE SET search_path = pg_catalog, pg_temp AS $$
BEGIN
  IF coalesce(nullif(current_setting('request.jwt.claims', true), '')::jsonb ->> 'gregale_access', '') <> 'embed' THEN
    RAISE EXCEPTION 'embedding status is read only by the Data API' USING ERRCODE = '42501';
  END IF;
  RETURN jsonb_build_object('version', 1, 'tables', coalesce((
    SELECT jsonb_agg(jsonb_build_object('table', t.relation_name, 'model', t.model,
      'pending', (SELECT count(*) FROM api.gregale_embed_jobs j WHERE j.relation_name = t.relation_name AND j.failed_at IS NULL),
      'failed', (SELECT count(*) FROM api.gregale_embed_jobs j WHERE j.relation_name = t.relation_name AND j.failed_at IS NOT NULL),
      'oldest_pending_at', (SELECT min(j.enqueued_at) FROM api.gregale_embed_jobs j WHERE j.relation_name = t.relation_name AND j.failed_at IS NULL),
      'last_failure_code', (SELECT j.failure_code FROM api.gregale_embed_jobs j WHERE j.relation_name = t.relation_name AND j.failed_at IS NOT NULL ORDER BY j.failed_at DESC LIMIT 1))
      ORDER BY t.relation_name)
    FROM api.gregale_embed_targets t), '[]'::jsonb));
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
  REVOKE ALL ON FUNCTION api.gregale_embed_claim(text, integer, integer) FROM PUBLIC;
  REVOKE ALL ON FUNCTION api.gregale_embed_source(text, bigint[]) FROM PUBLIC;
  REVOKE ALL ON FUNCTION api.gregale_embed_store(text, jsonb) FROM PUBLIC;
  REVOKE ALL ON FUNCTION api.gregale_embed_settle(text, bigint[], jsonb, integer) FROM PUBLIC;
  REVOKE ALL ON FUNCTION api.gregale_embed_status() FROM PUBLIC;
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
  EXECUTE format('GRANT EXECUTE ON FUNCTION api.gregale_embed_claim(text, integer, integer) TO %I', runtime);
  EXECUTE format('GRANT EXECUTE ON FUNCTION api.gregale_embed_source(text, bigint[]) TO %I', runtime);
  EXECUTE format('GRANT EXECUTE ON FUNCTION api.gregale_embed_store(text, jsonb) TO %I', runtime);
  EXECUTE format('GRANT EXECUTE ON FUNCTION api.gregale_embed_settle(text, bigint[], jsonb, integer) TO %I', runtime);
  EXECUTE format('GRANT EXECUTE ON FUNCTION api.gregale_embed_status() TO %I', runtime);
END
$$;

-- gregale_embed_query returns the vector the Data API computed for a search
-- function's query text. The Data API sends it in a header only it can set,
-- bound to the SHA-256 of the model and the text, so a vector never answers a
-- different query.
CREATE OR REPLACE FUNCTION api.gregale_embed_query(model text, query text)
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
GRANT EXECUTE ON FUNCTION api.gregale_embed_query(text, text) TO PUBLIC;

-- "api"."gregale_kb_knowledge_chunks": the Data API embeds heading, content with tiny.
DO $gregale_search$
DECLARE
  ext text;
  keys text;
  rel regclass := '"api"."gregale_kb_knowledge_chunks"'::regclass;
BEGIN
  SELECT n.nspname INTO ext FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace WHERE e.extname = 'vector';
  IF ext IS NULL THEN
    RAISE EXCEPTION 'pgvector is not enabled on this database; run gregale postgres extensions enable DATABASE vector on native PostgreSQL, or put CREATE EXTENSION IF NOT EXISTS vector in an earlier migration';
  END IF;
  SELECT string_agg(format('%L, t.%I', a.attname, a.attname), ', ') INTO keys
    FROM pg_index i CROSS JOIN LATERAL unnest(i.indkey) k(attnum) JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum
   WHERE i.indrelid = rel AND i.indisprimary;
  IF keys IS NULL THEN
    RAISE EXCEPTION 'api.gregale_kb_knowledge_chunks needs a primary key for embeddings';
  END IF;
  EXECUTE format('ALTER TABLE %s ADD COLUMN IF NOT EXISTS %I %I.vector(3)', rel, 'embedding', ext);
  EXECUTE format('CREATE INDEX IF NOT EXISTS %I ON %s USING hnsw (%I %I.vector_cosine_ops)', 'gregale_kb_knowledge_chunks_embedding_hnsw', rel, 'embedding', ext);
  INSERT INTO "api".gregale_embed_targets (relation_name, embedding_column, source_columns, model, dimensions, match_function, hybrid_function)
  VALUES ('gregale_kb_knowledge_chunks', 'embedding', '{heading,content}', 'tiny', 3, 'match_gregale_kb_knowledge_chunks', NULL)
  ON CONFLICT (relation_name) DO UPDATE SET embedding_column = EXCLUDED.embedding_column, source_columns = EXCLUDED.source_columns,
    model = EXCLUDED.model, dimensions = EXCLUDED.dimensions, match_function = EXCLUDED.match_function,
    hybrid_function = coalesce(EXCLUDED.hybrid_function, "api".gregale_embed_targets.hybrid_function);
  EXECUTE format('DROP TRIGGER IF EXISTS gregale_embed_insert ON %s', rel);
  EXECUTE format('CREATE TRIGGER gregale_embed_insert AFTER INSERT ON %s FOR EACH ROW WHEN (NEW."embedding" IS NULL) EXECUTE FUNCTION gregale_embed.enqueue()', rel);
  EXECUTE format('DROP TRIGGER IF EXISTS gregale_embed_update ON %s', rel);
  EXECUTE format('CREATE TRIGGER gregale_embed_update AFTER UPDATE OF "heading", "content" ON %s FOR EACH ROW WHEN (OLD."heading" IS DISTINCT FROM NEW."heading" OR OLD."content" IS DISTINCT FROM NEW."content") EXECUTE FUNCTION gregale_embed.enqueue()', rel);
  EXECUTE format('INSERT INTO "api".gregale_embed_jobs (relation_name, row_key) SELECT %L, jsonb_build_object(%s) FROM %s t WHERE t.%I IS NULL ON CONFLICT (relation_name, row_key) DO NOTHING', 'gregale_kb_knowledge_chunks', keys, rel, 'embedding');
  DROP FUNCTION IF EXISTS "api"."match_gregale_kb_knowledge_chunks"(double precision[], integer);
  EXECUTE format($sql$CREATE OR REPLACE FUNCTION "api"."match_gregale_kb_knowledge_chunks"(query text DEFAULT NULL, query_embedding double precision[] DEFAULT NULL, match_count integer DEFAULT 10)
    RETURNS SETOF "api"."gregale_kb_knowledge_chunks" LANGUAGE sql STABLE SECURITY INVOKER
    SET search_path = pg_catalog SET hnsw.iterative_scan = strict_order AS $body$
      SELECT * FROM "api"."gregale_kb_knowledge_chunks" WHERE "embedding" IS NOT NULL
      ORDER BY "embedding" OPERATOR(%1$I.<=>) coalesce(query_embedding, "api".gregale_embed_query('tiny', query))::%1$I.vector(3)
      LIMIT least(greatest(coalesce(match_count, 10), 1), 100)
    $body$$sql$, ext);
END
$gregale_search$;
REVOKE ALL ON FUNCTION "api"."match_gregale_kb_knowledge_chunks"(text, double precision[], integer) FROM PUBLIC;
COMMENT ON FUNCTION "api"."match_gregale_kb_knowledge_chunks"(text, double precision[], integer) IS '@gregale:rpc';

-- "api"."gregale_kb_knowledge_chunks": full-text search over heading, content (english), ranked by ts_rank_cd.
DO $gregale_text$
DECLARE
  rel regclass := '"api"."gregale_kb_knowledge_chunks"'::regclass;
  generated "char";
BEGIN
  SELECT a.attgenerated INTO generated FROM pg_attribute a WHERE a.attrelid = rel AND a.attname = 'search_text' AND NOT a.attisdropped;
  IF generated = '' THEN
    RAISE EXCEPTION 'api.gregale_kb_knowledge_chunks already has a column search_text that search did not add; pass --text-column NAME';
  ELSIF generated IS NOT NULL THEN
    EXECUTE format('ALTER TABLE %s DROP COLUMN %I', rel, 'search_text');
  END IF;
END
$gregale_text$;
ALTER TABLE "api"."gregale_kb_knowledge_chunks" ADD COLUMN "search_text" tsvector GENERATED ALWAYS AS (
  setweight(to_tsvector('english'::regconfig, coalesce("heading"::text, '')), 'A')
  || setweight(to_tsvector('english'::regconfig, coalesce("content"::text, '')), 'B')) STORED;
CREATE INDEX IF NOT EXISTS "gregale_kb_knowledge_chunks_search_text_gin" ON "api"."gregale_kb_knowledge_chunks" USING gin ("search_text");
CREATE OR REPLACE FUNCTION "api"."search_gregale_kb_knowledge_chunks"(query text, match_count integer DEFAULT 10)
  RETURNS SETOF "api"."gregale_kb_knowledge_chunks" LANGUAGE sql STABLE SECURITY INVOKER SET search_path = pg_catalog AS $body$
    SELECT t.* FROM "api"."gregale_kb_knowledge_chunks" t
    WHERE t."search_text" @@ websearch_to_tsquery('english'::regconfig, query)
    ORDER BY ts_rank_cd(t."search_text", websearch_to_tsquery('english'::regconfig, query)) DESC
    LIMIT least(greatest(coalesce(match_count, 10), 1), 100)
$body$;
REVOKE ALL ON FUNCTION "api"."search_gregale_kb_knowledge_chunks"(text, integer) FROM PUBLIC;
COMMENT ON FUNCTION "api"."search_gregale_kb_knowledge_chunks"(text, integer) IS '@gregale:rpc';

-- Knowledge base "knowledge", part 2: functions that add, change and search
-- documents. All of them run as the caller, so the policies of part 1 decide.

-- knowledge_search asks for the query's vector. The table's own search functions
-- are not served.
UPDATE api.gregale_embed_targets SET hybrid_function = 'knowledge_search' WHERE relation_name = 'gregale_kb_knowledge_chunks';
COMMENT ON FUNCTION api.match_gregale_kb_knowledge_chunks(text, double precision[], integer) IS NULL;
COMMENT ON FUNCTION api.search_gregale_kb_knowledge_chunks(text, integer) IS NULL;

CREATE INDEX IF NOT EXISTS gregale_kb_knowledge_chunks_waiting ON api.gregale_kb_knowledge_chunks (document_id) WHERE embedding IS NULL;

-- Failed chunks are counted for the owner, and queued again when the same
-- text is added again.
DROP POLICY IF EXISTS gregale_kb_manage ON api.gregale_embed_jobs;
CREATE POLICY gregale_kb_manage ON api.gregale_embed_jobs FOR SELECT USING ((SELECT api.gregale_kb_manager()));
DROP POLICY IF EXISTS gregale_kb_retry ON api.gregale_embed_jobs;
CREATE POLICY gregale_kb_retry ON api.gregale_embed_jobs FOR UPDATE
  USING (relation_name LIKE 'gregale\_kb\_%' AND (SELECT api.gregale_kb_manager()))
  WITH CHECK (relation_name LIKE 'gregale\_kb\_%' AND (SELECT api.gregale_kb_manager()));

-- promote makes a waiting update current once every chunk has its vector, and
-- drops chunks that only replaced versions had. The row lock makes two embedders that
-- store the last two vectors at once see each other's work. An embedder locks
-- chunks before the document, so a caller that holds the document must not
-- wait for a chunk: locked ones are skipped, and the embedder that holds them
-- drops them when it commits. No policy shows them meanwhile.
CREATE OR REPLACE FUNCTION api.gregale_kb_knowledge_promote(target uuid) RETURNS boolean
LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
DECLARE
  d api.gregale_kb_knowledge_documents;
  ready boolean;
BEGIN
  SELECT * INTO d FROM api.gregale_kb_knowledge_documents WHERE id = target FOR UPDATE;
  IF d.id IS NULL THEN RETURN false; END IF;
  ready := d.next IS NOT NULL AND NOT EXISTS (SELECT 1 FROM api.gregale_kb_knowledge_chunks c
               JOIN api.gregale_kb_knowledge_placements p ON p.chunk_id = c.id AND p.generation = d.last_generation
             WHERE c.document_id = target AND c.embedding IS NULL);
  IF ready THEN
    UPDATE api.gregale_kb_knowledge_documents SET generation = last_generation, next = NULL, indexed_at = clock_timestamp(),
      title = d.next ->> 'title', url = d.next ->> 'url', source_version = d.next ->> 'source_version', digest = d.next ->> 'digest',
      readers = ARRAY(SELECT jsonb_array_elements_text(d.next -> 'readers'))
     WHERE id = target RETURNING * INTO d;
  END IF;
  DELETE FROM api.gregale_kb_knowledge_placements p WHERE p.document_id = target AND p.generation < d.last_generation AND p.generation <> d.generation;
  IF FOUND THEN
    DELETE FROM api.gregale_kb_knowledge_chunks WHERE id IN (SELECT c.id FROM api.gregale_kb_knowledge_chunks c
      WHERE c.document_id = target AND NOT EXISTS (SELECT 1 FROM api.gregale_kb_knowledge_placements p WHERE p.chunk_id = c.id) FOR UPDATE SKIP LOCKED);
  END IF;
  RETURN ready;
END
$$;
GRANT EXECUTE ON FUNCTION api.gregale_kb_knowledge_promote(uuid) TO PUBLIC;

CREATE SCHEMA IF NOT EXISTS gregale_knowledge;
REVOKE ALL ON SCHEMA gregale_knowledge FROM PUBLIC;
-- Runs as the owner: the embedder that stored the vector cannot see the tables.
CREATE OR REPLACE FUNCTION gregale_knowledge.knowledge_embedded() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
  PERFORM api.gregale_kb_knowledge_promote(NEW.document_id);
  -- A version that no longer exists asked for this vector.
  DELETE FROM api.gregale_kb_knowledge_chunks c WHERE c.id = NEW.id
    AND NOT EXISTS (SELECT 1 FROM api.gregale_kb_knowledge_placements p WHERE p.chunk_id = c.id);
  RETURN NULL;
END
$$;
REVOKE ALL ON FUNCTION gregale_knowledge.knowledge_embedded() FROM PUBLIC;
DROP TRIGGER IF EXISTS gregale_kb_embedded ON api.gregale_kb_knowledge_chunks;
-- Deferred, so the document row is locked only while the vectors commit.
CREATE CONSTRAINT TRIGGER gregale_kb_embedded AFTER UPDATE OF embedding ON api.gregale_kb_knowledge_chunks
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.embedding IS NOT NULL) EXECUTE FUNCTION gregale_knowledge.knowledge_embedded();

-- Passages go with their document. Those an embedder holds are its to drop.
CREATE OR REPLACE FUNCTION gregale_knowledge.knowledge_deleted() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
  DELETE FROM api.gregale_kb_knowledge_chunks WHERE id IN (
    SELECT c.id FROM api.gregale_kb_knowledge_chunks c WHERE c.document_id = OLD.id FOR UPDATE SKIP LOCKED);
  RETURN NULL;
END
$$;
REVOKE ALL ON FUNCTION gregale_knowledge.knowledge_deleted() FROM PUBLIC;
DROP TRIGGER IF EXISTS gregale_kb_deleted ON api.gregale_kb_knowledge_documents;
CREATE TRIGGER gregale_kb_deleted AFTER DELETE ON api.gregale_kb_knowledge_documents
  FOR EACH ROW EXECUTE FUNCTION gregale_knowledge.knowledge_deleted();

CREATE OR REPLACE FUNCTION api.gregale_kb_readers(readers text[], shared boolean) RETURNS text[]
LANGUAGE plpgsql IMMUTABLE SET search_path = pg_catalog, pg_temp AS $$
DECLARE
  clean text[] := ARRAY(SELECT DISTINCT r FROM unnest(coalesce(readers, '{}')) r ORDER BY r);
BEGIN
  IF cardinality(clean) > 200 THEN
    RAISE EXCEPTION 'a document has at most 200 readers; use a group' USING ERRCODE = '22023';
  END IF;
  IF EXISTS (SELECT 1 FROM unnest(clean) r WHERE r IS NULL OR octet_length(r) > 261 OR r !~ '^(everyone|user:.+|group:.+)$') THEN
    RAISE EXCEPTION 'readers are everyone, user:SUBJECT or group:NAME' USING ERRCODE = '22023';
  END IF;
  IF shared AND NOT clean <@ ARRAY['everyone'] THEN
    RAISE EXCEPTION 'a shared document can be read by everyone or nobody; users and groups belong to a tenant' USING ERRCODE = '22023';
  END IF;
  RETURN clean;
END
$$;
GRANT EXECUTE ON FUNCTION api.gregale_kb_readers(text[], boolean) TO PUBLIC;

-- Who may read the current text while an update waits: those who may read
-- both, because a wider list must not open what the update removes.
CREATE OR REPLACE FUNCTION api.gregale_kb_common_readers(current_ text[], wanted text[]) RETURNS text[]
LANGUAGE sql IMMUTABLE SET search_path = pg_catalog, pg_temp AS $$
  SELECT CASE WHEN 'everyone' = ANY (wanted) THEN current_ WHEN 'everyone' = ANY (current_) THEN wanted
    ELSE ARRAY(SELECT r FROM unnest(current_) r WHERE r = ANY (wanted)) END
$$;
GRANT EXECUTE ON FUNCTION api.gregale_kb_common_readers(text[], text[]) TO PUBLIC;

CREATE OR REPLACE FUNCTION api.gregale_kb_require_manager() RETURNS void
LANGUAGE plpgsql STABLE SET search_path = pg_catalog, pg_temp AS $$
BEGIN
  IF NOT api.gregale_kb_manager() THEN
    RAISE EXCEPTION 'documents are managed with a server key that names no user or agent' USING ERRCODE = '42501';
  END IF;
END
$$;
GRANT EXECUTE ON FUNCTION api.gregale_kb_require_manager() TO PUBLIC;

CREATE OR REPLACE FUNCTION api.gregale_kb_digest(chunk jsonb) RETURNS text
LANGUAGE sql IMMUTABLE SET search_path = pg_catalog, pg_temp AS $$
  SELECT encode(sha256(convert_to(coalesce(chunk ->> 'heading', '') || E'\n' || (chunk ->> 'content'), 'UTF8')), 'hex')
$$;
GRANT EXECUTE ON FUNCTION api.gregale_kb_digest(jsonb) TO PUBLIC;

-- put_document adds a document or replaces it. document: external_id, source
-- (default push), tenant or shared: true, readers, title, url,
-- source_version. chunks: [{content, heading, locator}]. An ID is per tenant:
-- same_id_elsewhere names other tenants' documents with this one, because a
-- document added for the wrong tenant stays there.
CREATE OR REPLACE FUNCTION api.knowledge_put_document(document jsonb, chunks jsonb) RETURNS jsonb
LANGUAGE plpgsql SECURITY INVOKER SET search_path = pg_catalog, pg_temp SET gregale_kb.manage = 'on' AS $$
DECLARE
  d api.gregale_kb_knowledge_documents;
  is_shared boolean := coalesce((document ->> 'shared')::boolean, false);
  wanted text[];
  fingerprint text;
  update_ jsonb;
  reused integer;
  ready boolean;
BEGIN
  PERFORM api.gregale_kb_require_manager();
  IF jsonb_typeof(document) IS DISTINCT FROM 'object' OR coalesce(document ->> 'external_id', '') = '' THEN
    RAISE EXCEPTION 'document needs an external_id' USING ERRCODE = '22023';
  END IF;
  IF is_shared = (nullif(document ->> 'tenant', '') IS NOT NULL) THEN
    RAISE EXCEPTION 'document needs either a tenant or shared: true' USING ERRCODE = '22023';
  END IF;
  IF jsonb_typeof(coalesce(document -> 'readers', '[]')) <> 'array' THEN
    RAISE EXCEPTION 'readers must be an array' USING ERRCODE = '22023';
  END IF;
  IF jsonb_typeof(chunks) IS DISTINCT FROM 'array' OR jsonb_array_length(chunks) NOT BETWEEN 1 AND 5000 THEN
    RAISE EXCEPTION 'a document has 1 to 5000 chunks' USING ERRCODE = '22023';
  END IF;
  IF EXISTS (SELECT 1 FROM jsonb_array_elements(chunks) c WHERE jsonb_typeof(c) <> 'object' OR api.gregale_kb_blank(c ->> 'content')
             OR char_length(coalesce(c ->> 'heading', '')) > 500
             -- The model reads both, two line ends apart. A token is at least one byte.
             OR octet_length(c ->> 'content') + octet_length(coalesce(c ->> 'heading', '')) + 2 > 8000) THEN
    RAISE EXCEPTION 'each chunk needs content, a heading of at most 500 characters, and at most 8000 bytes in all' USING ERRCODE = '22023';
  END IF;
  wanted := api.gregale_kb_readers(ARRAY(SELECT jsonb_array_elements_text(coalesce(document -> 'readers', '[]'))), is_shared);
  fingerprint := encode(sha256(convert_to(chunks::text, 'UTF8')), 'hex');
  update_ := jsonb_build_object('title', document ->> 'title', 'url', document ->> 'url', 'source_version', document ->> 'source_version',
    'digest', fingerprint, 'readers', to_jsonb(wanted));

  INSERT INTO api.gregale_kb_knowledge_documents (source, external_id, tenant, shared)
  VALUES (coalesce(nullif(document ->> 'source', ''), 'push'), document ->> 'external_id', nullif(document ->> 'tenant', ''), is_shared)
  ON CONFLICT (coalesce(tenant, ''), source, external_id) DO UPDATE SET updated_at = clock_timestamp()
  RETURNING * INTO d;

  -- The same text as the current or the waiting version needs no new one.
  IF NOT coalesce(d.next IS NULL AND d.generation > 0 AND d.digest = fingerprint OR d.next ->> 'digest' = fingerprint, false) THEN
    UPDATE api.gregale_kb_knowledge_documents SET last_generation = last_generation + 1 WHERE id = d.id RETURNING * INTO d;
    -- A passage the document has keeps its row and its vector.
    -- The document's lock keeps others from adding one. ON CONFLICT would wait
    -- for an embedder that is storing its vector and waits for the document.
    INSERT INTO api.gregale_kb_knowledge_chunks (document_id, heading, content, digest)
    SELECT d.id, i.heading, i.content, i.digest FROM (
      SELECT DISTINCT ON (x.digest) x.* FROM (
        SELECT n, coalesce(c ->> 'heading', '') AS heading, c ->> 'content' AS content, api.gregale_kb_digest(c) AS digest
          FROM jsonb_array_elements(chunks) WITH ORDINALITY e(c, n)) x ORDER BY x.digest, x.n) i
     WHERE NOT EXISTS (SELECT 1 FROM api.gregale_kb_knowledge_chunks k WHERE k.document_id = d.id AND k.digest = i.digest)
     ORDER BY i.n;
    INSERT INTO api.gregale_kb_knowledge_placements (document_id, generation, position, chunk_id, locator)
    SELECT d.id, d.last_generation, e.n - 1, k.id, coalesce(e.c -> 'locator', '{}')
      FROM jsonb_array_elements(chunks) WITH ORDINALITY e(c, n)
      JOIN api.gregale_kb_knowledge_chunks k ON k.document_id = d.id AND k.digest = api.gregale_kb_digest(e.c);
  END IF;
  SELECT count(*) INTO reused FROM api.gregale_kb_knowledge_placements p JOIN api.gregale_kb_knowledge_chunks c ON c.id = p.chunk_id
   WHERE p.document_id = d.id AND p.generation = d.last_generation AND c.embedding IS NOT NULL;
  UPDATE api.gregale_embed_jobs j SET failed_at = NULL, failure_code = NULL, attempts = 0, available_at = '-infinity'
    FROM api.gregale_kb_knowledge_chunks c
   WHERE c.document_id = d.id AND c.embedding IS NULL AND j.failed_at IS NOT NULL
     AND j.relation_name = 'gregale_kb_knowledge_chunks' AND j.row_key = jsonb_build_object('id', c.id);

  UPDATE api.gregale_kb_knowledge_documents SET next = update_, readers = api.gregale_kb_common_readers(readers, wanted) WHERE id = d.id;
  ready := api.gregale_kb_knowledge_promote(d.id);
  RETURN jsonb_build_object('id', d.id, 'state', CASE WHEN ready THEN 'ready' ELSE 'indexing' END,
    'chunks', jsonb_array_length(chunks), 'chunks_reused', reused, 'readers', to_jsonb(wanted),
    'same_id_elsewhere', coalesce((SELECT jsonb_agg(jsonb_build_object('id', o.id, 'tenant', o.tenant, 'shared', o.shared)) FROM (
      SELECT t.* FROM api.gregale_kb_knowledge_documents t WHERE t.source = d.source AND t.external_id = d.external_id AND t.id <> d.id ORDER BY t.id LIMIT 3) o), '[]'));
END
$$;

-- set_readers replaces who may read a document. The next search applies it.
-- While an update waits, new readers wait for its text and removed ones lose
-- the current text at once.
CREATE OR REPLACE FUNCTION api.knowledge_set_readers(document_id uuid, readers text[]) RETURNS jsonb
LANGUAGE plpgsql SECURITY INVOKER SET search_path = pg_catalog, pg_temp SET gregale_kb.manage = 'on' AS $$
#variable_conflict use_column
DECLARE
  d api.gregale_kb_knowledge_documents;
  clean text[];
BEGIN
  PERFORM api.gregale_kb_require_manager();
  SELECT * INTO d FROM api.gregale_kb_knowledge_documents t WHERE t.id = knowledge_set_readers.document_id FOR UPDATE;
  IF d.id IS NULL THEN
    RAISE EXCEPTION 'no such document' USING ERRCODE = 'P0002';
  END IF;
  clean := api.gregale_kb_readers(knowledge_set_readers.readers, d.shared);
  UPDATE api.gregale_kb_knowledge_documents t SET updated_at = clock_timestamp(),
    readers = CASE WHEN t.next IS NULL THEN clean ELSE api.gregale_kb_common_readers(t.readers, clean) END,
    next = CASE WHEN t.next IS NULL THEN NULL ELSE jsonb_set(t.next, '{readers}', to_jsonb(clean)) END
   WHERE t.id = d.id;
  RETURN jsonb_build_object('id', d.id, 'readers', to_jsonb(clean));
END
$$;

CREATE OR REPLACE FUNCTION api.knowledge_delete_document(document_id uuid) RETURNS jsonb
LANGUAGE plpgsql SECURITY INVOKER SET search_path = pg_catalog, pg_temp SET gregale_kb.manage = 'on' AS $$
#variable_conflict use_column
DECLARE
  removed integer;
BEGIN
  PERFORM api.gregale_kb_require_manager();
  DELETE FROM api.gregale_kb_knowledge_documents t WHERE t.id = knowledge_delete_document.document_id;
  GET DIAGNOSTICS removed = ROW_COUNT;
  RETURN jsonb_build_object('deleted', removed = 1);
END
$$;

-- set_group replaces a group's members in one tenant. No members removes it.
CREATE OR REPLACE FUNCTION api.knowledge_set_group(tenant text, group_name text, subjects text[]) RETURNS jsonb
LANGUAGE plpgsql SECURITY INVOKER SET search_path = pg_catalog, pg_temp SET gregale_kb.manage = 'on' AS $$
#variable_conflict use_column
DECLARE
  members integer;
BEGIN
  PERFORM api.gregale_kb_require_manager();
  IF cardinality(coalesce(knowledge_set_group.subjects, '{}')) > 10000 THEN
    RAISE EXCEPTION 'a group has at most 10000 members' USING ERRCODE = '22023';
  END IF;
  -- Two replacements of one group take turns, so neither merges with the other.
  PERFORM pg_advisory_xact_lock(hashtextextended('gregale_kb:knowledge:' || knowledge_set_group.tenant || E'\n' || knowledge_set_group.group_name, 0));
  DELETE FROM api.gregale_kb_knowledge_members m WHERE m.tenant = knowledge_set_group.tenant AND m.group_name = knowledge_set_group.group_name;
  INSERT INTO api.gregale_kb_knowledge_members (tenant, group_name, subject)
  SELECT DISTINCT knowledge_set_group.tenant, knowledge_set_group.group_name, s FROM unnest(knowledge_set_group.subjects) s;
  GET DIAGNOSTICS members = ROW_COUNT;
  RETURN jsonb_build_object('tenant', knowledge_set_group.tenant, 'group', knowledge_set_group.group_name, 'members', members);
END
$$;

-- list_documents is for the owner: every document, who reads it and whether
-- it is indexed. Pass the last id as after for the next page.
CREATE OR REPLACE FUNCTION api.knowledge_list_documents(after uuid DEFAULT NULL, page_size integer DEFAULT 100) RETURNS jsonb
LANGUAGE plpgsql STABLE SECURITY INVOKER SET search_path = pg_catalog, pg_temp SET gregale_kb.manage = 'on' AS $$
BEGIN
  PERFORM api.gregale_kb_require_manager();
  RETURN jsonb_build_object(
    'totals', (SELECT jsonb_build_object('documents', count(*), 'indexing', count(*) FILTER (WHERE next IS NOT NULL),
        'without_readers', count(*) FILTER (WHERE coalesce(next -> 'readers', to_jsonb(readers)) = '[]'::jsonb)) FROM api.gregale_kb_knowledge_documents),
    -- A job outlives the chunk it was for when a document is replaced or deleted.
    'chunks_failed', (SELECT count(*) FROM api.gregale_embed_jobs j JOIN api.gregale_kb_knowledge_chunks c ON c.id = (j.row_key ->> 'id')::bigint
       WHERE j.relation_name = 'gregale_kb_knowledge_chunks' AND j.failed_at IS NOT NULL),
    'documents', coalesce((SELECT jsonb_agg(jsonb_build_object('id', p.id, 'source', p.source, 'external_id', p.external_id, 'tenant', p.tenant, 'shared', p.shared,
        'readers', coalesce(p.next -> 'readers', to_jsonb(p.readers)), 'title', CASE WHEN p.next IS NULL THEN p.title ELSE p.next ->> 'title' END,
        'source_version', CASE WHEN p.next IS NULL THEN p.source_version ELSE p.next ->> 'source_version' END,
        'state', CASE WHEN p.next IS NULL THEN 'ready'
          WHEN EXISTS (SELECT 1 FROM api.gregale_kb_knowledge_chunks c JOIN api.gregale_kb_knowledge_placements s ON s.chunk_id = c.id AND s.generation = p.last_generation JOIN api.gregale_embed_jobs j
              ON j.relation_name = 'gregale_kb_knowledge_chunks' AND j.row_key = jsonb_build_object('id', c.id)
            WHERE c.document_id = p.id AND c.embedding IS NULL AND j.failed_at IS NOT NULL) THEN 'failed'
          ELSE 'indexing' END,
        'searchable', p.generation > 0, 'indexed_at', p.indexed_at) ORDER BY p.id)
      FROM (SELECT * FROM api.gregale_kb_knowledge_documents t WHERE after IS NULL OR t.id > after
            ORDER BY t.id LIMIT least(greatest(coalesce(page_size, 100), 1), 200)) p), '[]'::jsonb));
END
$$;

-- ranked merges the keyword and the vector ranking by reciprocal rank
-- (ADR-20261129190000). Both start from what the caller may read. PostgreSQL
-- applies a policy before the text match, so a keyword search of the whole
-- table would test every tenant's chunks. An index scan over every tenant's
-- vectors finds little for a caller who may read few of them, so up to
-- 5000 readable chunks are compared one by one, and the vector
-- index serves only larger readers.
DO $gregale_kb$
DECLARE
  ext text;
BEGIN
  SELECT n.nspname INTO ext FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace WHERE e.extname = 'vector';
  EXECUTE replace($sql$
CREATE OR REPLACE FUNCTION api.gregale_kb_knowledge_ranked(query text, match_count integer) RETURNS TABLE (chunk_id bigint, score numeric)
LANGUAGE plpgsql STABLE SECURITY INVOKER SET search_path = pg_catalog, pg_temp SET hnsw.iterative_scan = strict_order AS $body$
DECLARE
  v @ext@.vector(3) := api.gregale_embed_query('tiny', query)::@ext@.vector(3);
  tsq tsquery := websearch_to_tsquery('english'::regconfig, query);
  pool integer := 3 * match_count;
  nearest bigint[];
  readable bigint[] := ARRAY(SELECT DISTINCT p.chunk_id FROM api.gregale_kb_knowledge_documents d
    JOIN api.gregale_kb_knowledge_placements p ON p.document_id = d.id AND p.generation = d.generation);
BEGIN
  IF cardinality(readable) <= 5000 THEN
    SELECT array_agg(r.id ORDER BY r.distance, r.id) INTO nearest FROM (
      SELECT c.id, c.embedding OPERATOR(@ext@.<=>) v AS distance FROM unnest(readable) i(id) JOIN api.gregale_kb_knowledge_chunks c ON c.id = i.id
       WHERE c.embedding IS NOT NULL ORDER BY distance, c.id LIMIT pool) r;
  ELSE
    SELECT array_agg(r.id ORDER BY r.distance) INTO nearest FROM (
      SELECT c.id, c.embedding OPERATOR(@ext@.<=>) v AS distance FROM api.gregale_kb_knowledge_chunks c
       WHERE c.embedding IS NOT NULL ORDER BY c.embedding OPERATOR(@ext@.<=>) v LIMIT pool) r;
  END IF;
  RETURN QUERY
  WITH keyword AS (
    SELECT k.id, row_number() OVER (ORDER BY k.rank DESC, k.id) AS r FROM (
      SELECT c.id, ts_rank_cd(c.search_text, tsq) AS rank FROM unnest(readable) i(id) JOIN api.gregale_kb_knowledge_chunks c ON c.id = i.id
       WHERE c.search_text @@ tsq ORDER BY rank DESC, c.id LIMIT pool) k)
  SELECT u.id, sum(1.0 / (60 + u.r)) FROM (
    SELECT k.id, k.r FROM keyword k UNION ALL SELECT n.id, n.r FROM unnest(nearest) WITH ORDINALITY n(id, r)) u
   GROUP BY u.id ORDER BY 2 DESC, 1 LIMIT match_count;
END
$body$$sql$, '@ext@', quote_ident(ext));
END
$gregale_kb$;
GRANT EXECUTE ON FUNCTION api.gregale_kb_knowledge_ranked(text, integer) TO PUBLIC;

-- search returns the best passages the caller may read, each with what a
-- citation needs. updating says that a newer version of a readable document
-- is still being indexed.
CREATE OR REPLACE FUNCTION api.knowledge_search(query text, match_count integer DEFAULT 8) RETURNS jsonb
LANGUAGE sql STABLE SECURITY INVOKER SET search_path = pg_catalog, pg_temp SET gregale_kb.read = 'on' AS $$
  SELECT jsonb_build_object(
    'passages', coalesce((SELECT jsonb_agg(jsonb_build_object('document_id', d.id, 'title', d.title, 'url', d.url,
        'external_id', d.external_id, 'source_version', d.source_version, 'heading', c.heading, 'locator', p.locator, 'content', c.content,
        'position', p.position, 'indexed_at', d.indexed_at) ORDER BY r.score DESC, c.id)
      FROM api.gregale_kb_knowledge_ranked(query, least(greatest(coalesce(match_count, 8), 1), 50)) r
      JOIN api.gregale_kb_knowledge_chunks c ON c.id = r.chunk_id
      CROSS JOIN LATERAL (SELECT * FROM api.gregale_kb_knowledge_placements s WHERE s.chunk_id = c.id ORDER BY s.position LIMIT 1) p
      JOIN api.gregale_kb_knowledge_documents d ON d.id = c.document_id), '[]'::jsonb),
    'updating', EXISTS (SELECT 1 FROM api.gregale_kb_knowledge_documents WHERE next IS NOT NULL))
$$;

REVOKE ALL ON FUNCTION api.knowledge_put_document(jsonb, jsonb) FROM PUBLIC;
COMMENT ON FUNCTION api.knowledge_put_document(jsonb, jsonb) IS '@gregale:rpc';
REVOKE ALL ON FUNCTION api.knowledge_set_readers(uuid, text[]) FROM PUBLIC;
COMMENT ON FUNCTION api.knowledge_set_readers(uuid, text[]) IS '@gregale:rpc';
REVOKE ALL ON FUNCTION api.knowledge_delete_document(uuid) FROM PUBLIC;
COMMENT ON FUNCTION api.knowledge_delete_document(uuid) IS '@gregale:rpc';
REVOKE ALL ON FUNCTION api.knowledge_set_group(text, text, text[]) FROM PUBLIC;
COMMENT ON FUNCTION api.knowledge_set_group(text, text, text[]) IS '@gregale:rpc';
REVOKE ALL ON FUNCTION api.knowledge_list_documents(uuid, integer) FROM PUBLIC;
COMMENT ON FUNCTION api.knowledge_list_documents(uuid, integer) IS '@gregale:rpc';
REVOKE ALL ON FUNCTION api.knowledge_search(text, integer) FROM PUBLIC;
COMMENT ON FUNCTION api.knowledge_search(text, integer) IS '@gregale:rpc';
