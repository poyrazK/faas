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
  USING (tenant = (SELECT {{schema}}.gregale_kb_{{kb}}_tenant())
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
  chunks integer NOT NULL DEFAULT 0, -- of generation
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
ALTER TABLE {{schema}}.gregale_kb_{{kb}}_documents ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS gregale_kb_manage ON {{schema}}.gregale_kb_{{kb}}_documents;
CREATE POLICY gregale_kb_manage ON {{schema}}.gregale_kb_{{kb}}_documents
  USING ((SELECT {{schema}}.gregale_kb_manager())) WITH CHECK ((SELECT {{schema}}.gregale_kb_manager()));
DROP POLICY IF EXISTS gregale_kb_read ON {{schema}}.gregale_kb_{{kb}}_documents;
CREATE POLICY gregale_kb_read ON {{schema}}.gregale_kb_{{kb}}_documents FOR SELECT
  USING (generation > 0 AND readers && (SELECT {{schema}}.gregale_kb_{{kb}}_principals())
    AND (shared OR tenant = (SELECT {{schema}}.gregale_kb_{{kb}}_tenant())));

CREATE TABLE IF NOT EXISTS {{schema}}.gregale_kb_{{kb}}_chunks (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  document_id uuid NOT NULL REFERENCES {{schema}}.gregale_kb_{{kb}}_documents (id) ON DELETE CASCADE,
  generation integer NOT NULL,
  position integer NOT NULL,
  heading text NOT NULL DEFAULT '',
  locator jsonb NOT NULL DEFAULT '{}',
  content text NOT NULL CHECK (content ~ '\S'),
  digest text NOT NULL,
  UNIQUE (document_id, generation, position)
);
ALTER TABLE {{schema}}.gregale_kb_{{kb}}_chunks ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS gregale_kb_manage ON {{schema}}.gregale_kb_{{kb}}_chunks;
CREATE POLICY gregale_kb_manage ON {{schema}}.gregale_kb_{{kb}}_chunks
  USING ((SELECT {{schema}}.gregale_kb_manager())) WITH CHECK ((SELECT {{schema}}.gregale_kb_manager()));
-- The document's own policy applies inside this subquery, so a chunk is
-- readable only with its document, and only in the current generation.
DROP POLICY IF EXISTS gregale_kb_read ON {{schema}}.gregale_kb_{{kb}}_chunks;
CREATE POLICY gregale_kb_read ON {{schema}}.gregale_kb_{{kb}}_chunks FOR SELECT
  USING (EXISTS (SELECT 1 FROM {{schema}}.gregale_kb_{{kb}}_documents d
    WHERE d.id = document_id AND d.generation = gregale_kb_{{kb}}_chunks.generation));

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

