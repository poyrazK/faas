-- Knowledge base "{{kb}}" (ADR-20270101112429), part 1: tables and who may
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
CREATE OR REPLACE FUNCTION {{schema}}.gregale_kb_manager() RETURNS boolean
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
GRANT EXECUTE ON FUNCTION {{schema}}.gregale_kb_manager() TO PUBLIC;

-- The caller's tenant: the gateway-owned claim a server key's
-- X-Gregale-Tenant header becomes, or a signed-in user's {{tenant_claim}} claim.
CREATE OR REPLACE FUNCTION {{schema}}.gregale_kb_{{kb}}_tenant() RETURNS text
LANGUAGE sql STABLE SET search_path = pg_catalog, pg_temp AS $$
  SELECT nullif(CASE c ->> 'gregale_access' WHEN 'server' THEN c ->> 'gregale_server_tenant' WHEN 'user' THEN c ->> '{{tenant_claim}}' END, '')
  FROM (SELECT nullif(current_setting('request.jwt.claims', true), '')::jsonb AS c) claims
$$;
GRANT EXECUTE ON FUNCTION {{schema}}.gregale_kb_{{kb}}_tenant() TO PUBLIC;

CREATE TABLE IF NOT EXISTS {{schema}}.gregale_kb_{{kb}}_members (
  tenant text NOT NULL CHECK (tenant <> '' AND octet_length(tenant) <= 255),
  group_name text NOT NULL CHECK (group_name <> '' AND octet_length(group_name) <= 255),
  subject text NOT NULL CHECK (subject <> '' AND octet_length(subject) <= 255),
  PRIMARY KEY (tenant, group_name, subject)
);
CREATE INDEX IF NOT EXISTS gregale_kb_{{kb}}_members_subject ON {{schema}}.gregale_kb_{{kb}}_members (tenant, subject);
ALTER TABLE {{schema}}.gregale_kb_{{kb}}_members ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS gregale_kb_manage ON {{schema}}.gregale_kb_{{kb}}_members;
CREATE POLICY gregale_kb_manage ON {{schema}}.gregale_kb_{{kb}}_members
  USING ((SELECT {{schema}}.gregale_kb_manager())) WITH CHECK ((SELECT {{schema}}.gregale_kb_manager()));
DROP POLICY IF EXISTS gregale_kb_own ON {{schema}}.gregale_kb_{{kb}}_members;
CREATE POLICY gregale_kb_own ON {{schema}}.gregale_kb_{{kb}}_members FOR SELECT
  USING ((SELECT current_setting('gregale_kb.read', true) = 'on') AND tenant = (SELECT {{schema}}.gregale_kb_{{kb}}_tenant())
    AND subject = (SELECT nullif(current_setting('request.jwt.claims', true), '')::jsonb ->> 'sub'));

-- What the caller answers to. Null, which matches no document, for anonymous
-- requests and the platform's own internal calls.
CREATE OR REPLACE FUNCTION {{schema}}.gregale_kb_{{kb}}_principals() RETURNS text[]
LANGUAGE sql STABLE SET search_path = pg_catalog, pg_temp AS $$
  SELECT CASE WHEN c ->> 'gregale_access' IN ('server', 'user') THEN
    ARRAY['everyone'] || CASE WHEN c ->> 'sub' <> '' THEN ARRAY['user:' || (c ->> 'sub')] ELSE '{}' END
    || ARRAY(SELECT 'group:' || m.group_name FROM {{schema}}.gregale_kb_{{kb}}_members m
             WHERE m.tenant = {{schema}}.gregale_kb_{{kb}}_tenant() AND m.subject = c ->> 'sub') END
  FROM (SELECT nullif(current_setting('request.jwt.claims', true), '')::jsonb AS c) claims
$$;
GRANT EXECUTE ON FUNCTION {{schema}}.gregale_kb_{{kb}}_principals() TO PUBLIC;

-- A document belongs to one tenant or is shared with all of them. readers
-- lists who may read it: everyone (in its tenant), user:<subject> or
-- group:<name>. Empty means nobody. generation is the one search reads; next
-- holds an update until all of its chunks have vectors.
CREATE TABLE IF NOT EXISTS {{schema}}.gregale_kb_{{kb}}_documents (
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
CREATE UNIQUE INDEX IF NOT EXISTS gregale_kb_{{kb}}_documents_external
  ON {{schema}}.gregale_kb_{{kb}}_documents (coalesce(tenant, ''), source, external_id);
CREATE INDEX IF NOT EXISTS gregale_kb_{{kb}}_documents_same_id ON {{schema}}.gregale_kb_{{kb}}_documents (source, external_id);
CREATE INDEX IF NOT EXISTS gregale_kb_{{kb}}_documents_tenant ON {{schema}}.gregale_kb_{{kb}}_documents (tenant);
CREATE INDEX IF NOT EXISTS gregale_kb_{{kb}}_documents_shared ON {{schema}}.gregale_kb_{{kb}}_documents (id) WHERE shared;
ALTER TABLE {{schema}}.gregale_kb_{{kb}}_documents ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS gregale_kb_manage ON {{schema}}.gregale_kb_{{kb}}_documents;
CREATE POLICY gregale_kb_manage ON {{schema}}.gregale_kb_{{kb}}_documents
  USING ((SELECT {{schema}}.gregale_kb_manager())) WITH CHECK ((SELECT {{schema}}.gregale_kb_manager()));
-- Only the search function turns gregale_kb.read on, and no request can. A row
-- names its other readers, so reading the table directly, or through a foreign
-- key of another table, returns nothing.
DROP POLICY IF EXISTS gregale_kb_read ON {{schema}}.gregale_kb_{{kb}}_documents;
CREATE POLICY gregale_kb_read ON {{schema}}.gregale_kb_{{kb}}_documents FOR SELECT
  USING ((SELECT current_setting('gregale_kb.read', true) = 'on') AND generation > 0 AND readers && (SELECT {{schema}}.gregale_kb_{{kb}}_principals())
    AND (shared OR tenant = (SELECT {{schema}}.gregale_kb_{{kb}}_tenant())));

-- JavaScript's trim decides what the embedder skips, so text that is blank to
-- it may not be stored: its vector would never come.
CREATE OR REPLACE FUNCTION {{schema}}.gregale_kb_blank(content text) RETURNS boolean
LANGUAGE sql IMMUTABLE SET search_path = pg_catalog, pg_temp AS $$
  SELECT coalesce(btrim(content, E' \t\n\u000b\f\r\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000\ufeff') = '', true)
$$;
GRANT EXECUTE ON FUNCTION {{schema}}.gregale_kb_blank(text) TO PUBLIC;

-- A document's distinct passages. One row serves every version that has the
-- passage, so an edit writes no vector that is already stored. document_id has
-- no foreign key: its cascade would wait for an embedder that waits for the
-- document. A trigger of part 2 deletes the passages with their document.
CREATE TABLE IF NOT EXISTS {{schema}}.gregale_kb_{{kb}}_chunks (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  document_id uuid NOT NULL,
  heading text NOT NULL DEFAULT '',
  content text NOT NULL CHECK (NOT {{schema}}.gregale_kb_blank(content)),
  digest text NOT NULL,
  UNIQUE (document_id, digest)
);

-- Where a version of a document has each passage.
CREATE TABLE IF NOT EXISTS {{schema}}.gregale_kb_{{kb}}_placements (
  document_id uuid NOT NULL REFERENCES {{schema}}.gregale_kb_{{kb}}_documents (id) ON DELETE CASCADE,
  generation integer NOT NULL,
  position integer NOT NULL,
  chunk_id bigint NOT NULL REFERENCES {{schema}}.gregale_kb_{{kb}}_chunks (id) ON DELETE CASCADE,
  locator jsonb NOT NULL DEFAULT '{}',
  PRIMARY KEY (document_id, generation, position)
);
CREATE INDEX IF NOT EXISTS gregale_kb_{{kb}}_placements_chunk ON {{schema}}.gregale_kb_{{kb}}_placements (chunk_id);
ALTER TABLE {{schema}}.gregale_kb_{{kb}}_placements ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS gregale_kb_manage ON {{schema}}.gregale_kb_{{kb}}_placements;
CREATE POLICY gregale_kb_manage ON {{schema}}.gregale_kb_{{kb}}_placements
  USING ((SELECT {{schema}}.gregale_kb_manager())) WITH CHECK ((SELECT {{schema}}.gregale_kb_manager()));
-- The document's own policy applies inside this subquery, and this one inside
-- the next: a passage is readable only with its document, and only when the
-- current version has it.
DROP POLICY IF EXISTS gregale_kb_read ON {{schema}}.gregale_kb_{{kb}}_placements;
CREATE POLICY gregale_kb_read ON {{schema}}.gregale_kb_{{kb}}_placements FOR SELECT
  USING (EXISTS (SELECT 1 FROM {{schema}}.gregale_kb_{{kb}}_documents d
    WHERE d.id = document_id AND d.generation = gregale_kb_{{kb}}_placements.generation));

ALTER TABLE {{schema}}.gregale_kb_{{kb}}_chunks ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS gregale_kb_manage ON {{schema}}.gregale_kb_{{kb}}_chunks;
CREATE POLICY gregale_kb_manage ON {{schema}}.gregale_kb_{{kb}}_chunks
  USING ((SELECT {{schema}}.gregale_kb_manager())) WITH CHECK ((SELECT {{schema}}.gregale_kb_manager()));
DROP POLICY IF EXISTS gregale_kb_read ON {{schema}}.gregale_kb_{{kb}}_chunks;
CREATE POLICY gregale_kb_read ON {{schema}}.gregale_kb_{{kb}}_chunks FOR SELECT
  USING (EXISTS (SELECT 1 FROM {{schema}}.gregale_kb_{{kb}}_placements p WHERE p.chunk_id = gregale_kb_{{kb}}_chunks.id));

-- Another model's vectors cannot be compared with these.
DO $$
BEGIN
  IF to_regclass('{{schema}}.gregale_embed_targets') IS NOT NULL THEN
    IF EXISTS (SELECT 1 FROM {{schema}}.gregale_embed_targets WHERE relation_name = 'gregale_kb_{{kb}}_chunks' AND (model, dimensions) IS DISTINCT FROM ('{{model}}', {{dimensions}})) THEN
      RAISE EXCEPTION 'knowledge base {{kb}} already uses another embedding model' USING HINT = 'Create a second knowledge base with the new model and add the documents to it.';
    END IF;
  END IF;
END
$$;

