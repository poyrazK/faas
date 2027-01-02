
-- Knowledge base "{{kb}}", part 2: functions that add, change and search
-- documents. All of them run as the caller, so the policies of part 1 decide.

-- {{kb}}_search asks for the query's vector. The table's own search functions
-- are not served.
UPDATE {{schema}}.gregale_embed_targets SET hybrid_function = '{{kb}}_search' WHERE relation_name = 'gregale_kb_{{kb}}_chunks';
COMMENT ON FUNCTION {{schema}}.match_gregale_kb_{{kb}}_chunks(text, double precision[], integer) IS NULL;
COMMENT ON FUNCTION {{schema}}.search_gregale_kb_{{kb}}_chunks(text, integer) IS NULL;

CREATE INDEX IF NOT EXISTS gregale_kb_{{kb}}_chunks_waiting ON {{schema}}.gregale_kb_{{kb}}_chunks (document_id) WHERE embedding IS NULL;

-- Failed chunks are counted for the owner, and queued again when the same
-- text is added again.
DROP POLICY IF EXISTS gregale_kb_manage ON {{schema}}.gregale_embed_jobs;
CREATE POLICY gregale_kb_manage ON {{schema}}.gregale_embed_jobs FOR SELECT USING ((SELECT {{schema}}.gregale_kb_manager()));
DROP POLICY IF EXISTS gregale_kb_retry ON {{schema}}.gregale_embed_jobs;
CREATE POLICY gregale_kb_retry ON {{schema}}.gregale_embed_jobs FOR UPDATE
  USING (relation_name LIKE 'gregale\_kb\_%' AND (SELECT {{schema}}.gregale_kb_manager()))
  WITH CHECK (relation_name LIKE 'gregale\_kb\_%' AND (SELECT {{schema}}.gregale_kb_manager()));

-- promote makes a waiting update current once every chunk has its vector, and
-- drops chunks that only replaced versions had. The row lock makes two embedders that
-- store the last two vectors at once see each other's work. An embedder locks
-- chunks before the document, so a caller that holds the document must not
-- wait for a chunk: locked ones are skipped, and the embedder that holds them
-- drops them when it commits. No policy shows them meanwhile.
CREATE OR REPLACE FUNCTION {{schema}}.gregale_kb_{{kb}}_promote(target uuid) RETURNS boolean
LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
DECLARE
  d {{schema}}.gregale_kb_{{kb}}_documents;
  ready boolean;
BEGIN
  SELECT * INTO d FROM {{schema}}.gregale_kb_{{kb}}_documents WHERE id = target FOR UPDATE;
  IF d.id IS NULL THEN RETURN false; END IF;
  ready := d.next IS NOT NULL AND NOT EXISTS (SELECT 1 FROM {{schema}}.gregale_kb_{{kb}}_chunks c
               JOIN {{schema}}.gregale_kb_{{kb}}_placements p ON p.chunk_id = c.id AND p.generation = d.last_generation
             WHERE c.document_id = target AND c.embedding IS NULL);
  IF ready THEN
    UPDATE {{schema}}.gregale_kb_{{kb}}_documents SET generation = last_generation, next = NULL, indexed_at = clock_timestamp(),
      title = d.next ->> 'title', url = d.next ->> 'url', source_version = d.next ->> 'source_version', digest = d.next ->> 'digest',
      readers = ARRAY(SELECT jsonb_array_elements_text(d.next -> 'readers'))
     WHERE id = target RETURNING * INTO d;
  END IF;
  DELETE FROM {{schema}}.gregale_kb_{{kb}}_placements p WHERE p.document_id = target AND p.generation < d.last_generation AND p.generation <> d.generation;
  IF FOUND THEN
    DELETE FROM {{schema}}.gregale_kb_{{kb}}_chunks WHERE id IN (SELECT c.id FROM {{schema}}.gregale_kb_{{kb}}_chunks c
      WHERE c.document_id = target AND NOT EXISTS (SELECT 1 FROM {{schema}}.gregale_kb_{{kb}}_placements p WHERE p.chunk_id = c.id) FOR UPDATE SKIP LOCKED);
  END IF;
  RETURN ready;
END
$$;
GRANT EXECUTE ON FUNCTION {{schema}}.gregale_kb_{{kb}}_promote(uuid) TO PUBLIC;

CREATE SCHEMA IF NOT EXISTS gregale_knowledge;
REVOKE ALL ON SCHEMA gregale_knowledge FROM PUBLIC;
-- Runs as the owner: the embedder that stored the vector cannot see the tables.
CREATE OR REPLACE FUNCTION gregale_knowledge.{{kb}}_embedded() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
  PERFORM {{schema}}.gregale_kb_{{kb}}_promote(NEW.document_id);
  -- A version that no longer exists asked for this vector.
  DELETE FROM {{schema}}.gregale_kb_{{kb}}_chunks c WHERE c.id = NEW.id
    AND NOT EXISTS (SELECT 1 FROM {{schema}}.gregale_kb_{{kb}}_placements p WHERE p.chunk_id = c.id);
  RETURN NULL;
END
$$;
REVOKE ALL ON FUNCTION gregale_knowledge.{{kb}}_embedded() FROM PUBLIC;
DROP TRIGGER IF EXISTS gregale_kb_embedded ON {{schema}}.gregale_kb_{{kb}}_chunks;
-- Deferred, so the document row is locked only while the vectors commit.
CREATE CONSTRAINT TRIGGER gregale_kb_embedded AFTER UPDATE OF embedding ON {{schema}}.gregale_kb_{{kb}}_chunks
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.embedding IS NOT NULL) EXECUTE FUNCTION gregale_knowledge.{{kb}}_embedded();

-- Passages go with their document. Those an embedder holds are its to drop.
CREATE OR REPLACE FUNCTION gregale_knowledge.{{kb}}_deleted() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
  DELETE FROM {{schema}}.gregale_kb_{{kb}}_chunks WHERE id IN (
    SELECT c.id FROM {{schema}}.gregale_kb_{{kb}}_chunks c WHERE c.document_id = OLD.id FOR UPDATE SKIP LOCKED);
  RETURN NULL;
END
$$;
REVOKE ALL ON FUNCTION gregale_knowledge.{{kb}}_deleted() FROM PUBLIC;
DROP TRIGGER IF EXISTS gregale_kb_deleted ON {{schema}}.gregale_kb_{{kb}}_documents;
CREATE TRIGGER gregale_kb_deleted AFTER DELETE ON {{schema}}.gregale_kb_{{kb}}_documents
  FOR EACH ROW EXECUTE FUNCTION gregale_knowledge.{{kb}}_deleted();

CREATE OR REPLACE FUNCTION {{schema}}.gregale_kb_readers(readers text[], shared boolean) RETURNS text[]
LANGUAGE plpgsql IMMUTABLE SET search_path = pg_catalog, pg_temp AS $$
DECLARE
  clean text[] := ARRAY(SELECT DISTINCT r FROM unnest(coalesce(readers, '{}')) r ORDER BY r);
BEGIN
  IF cardinality(clean) > {{max_readers}} THEN
    RAISE EXCEPTION 'a document has at most {{max_readers}} readers; use a group' USING ERRCODE = '22023';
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
GRANT EXECUTE ON FUNCTION {{schema}}.gregale_kb_readers(text[], boolean) TO PUBLIC;

-- Who may read the current text while an update waits: those who may read
-- both, because a wider list must not open what the update removes.
CREATE OR REPLACE FUNCTION {{schema}}.gregale_kb_common_readers(current_ text[], wanted text[]) RETURNS text[]
LANGUAGE sql IMMUTABLE SET search_path = pg_catalog, pg_temp AS $$
  SELECT CASE WHEN 'everyone' = ANY (wanted) THEN current_ WHEN 'everyone' = ANY (current_) THEN wanted
    ELSE ARRAY(SELECT r FROM unnest(current_) r WHERE r = ANY (wanted)) END
$$;
GRANT EXECUTE ON FUNCTION {{schema}}.gregale_kb_common_readers(text[], text[]) TO PUBLIC;

CREATE OR REPLACE FUNCTION {{schema}}.gregale_kb_require_manager() RETURNS void
LANGUAGE plpgsql STABLE SET search_path = pg_catalog, pg_temp AS $$
BEGIN
  IF NOT {{schema}}.gregale_kb_manager() THEN
    RAISE EXCEPTION 'documents are managed with a server key that names no user or agent' USING ERRCODE = '42501';
  END IF;
END
$$;
GRANT EXECUTE ON FUNCTION {{schema}}.gregale_kb_require_manager() TO PUBLIC;

CREATE OR REPLACE FUNCTION {{schema}}.gregale_kb_digest(chunk jsonb) RETURNS text
LANGUAGE sql IMMUTABLE SET search_path = pg_catalog, pg_temp AS $$
  SELECT encode(sha256(convert_to(coalesce(chunk ->> 'heading', '') || E'\n' || (chunk ->> 'content'), 'UTF8')), 'hex')
$$;
GRANT EXECUTE ON FUNCTION {{schema}}.gregale_kb_digest(jsonb) TO PUBLIC;

-- put_document adds a document or replaces it. document: external_id, source
-- (default push), tenant or shared: true, readers, title, url,
-- source_version. chunks: [{content, heading, locator}]. An ID is per tenant:
-- same_id_elsewhere names other tenants' documents with this one, because a
-- document added for the wrong tenant stays there.
CREATE OR REPLACE FUNCTION {{schema}}.{{kb}}_put_document(document jsonb, chunks jsonb) RETURNS jsonb
LANGUAGE plpgsql SECURITY INVOKER SET search_path = pg_catalog, pg_temp SET gregale_kb.manage = 'on' AS $$
DECLARE
  d {{schema}}.gregale_kb_{{kb}}_documents;
  is_shared boolean := coalesce((document ->> 'shared')::boolean, false);
  wanted text[];
  fingerprint text;
  update_ jsonb;
  reused integer;
  ready boolean;
BEGIN
  PERFORM {{schema}}.gregale_kb_require_manager();
  IF jsonb_typeof(document) IS DISTINCT FROM 'object' OR coalesce(document ->> 'external_id', '') = '' THEN
    RAISE EXCEPTION 'document needs an external_id' USING ERRCODE = '22023';
  END IF;
  IF is_shared = (nullif(document ->> 'tenant', '') IS NOT NULL) THEN
    RAISE EXCEPTION 'document needs either a tenant or shared: true' USING ERRCODE = '22023';
  END IF;
  IF jsonb_typeof(coalesce(document -> 'readers', '[]')) <> 'array' THEN
    RAISE EXCEPTION 'readers must be an array' USING ERRCODE = '22023';
  END IF;
  IF jsonb_typeof(chunks) IS DISTINCT FROM 'array' OR jsonb_array_length(chunks) NOT BETWEEN 1 AND {{max_chunks}} THEN
    RAISE EXCEPTION 'a document has 1 to {{max_chunks}} chunks' USING ERRCODE = '22023';
  END IF;
  IF EXISTS (SELECT 1 FROM jsonb_array_elements(chunks) c WHERE jsonb_typeof(c) <> 'object' OR {{schema}}.gregale_kb_blank(c ->> 'content')
             OR char_length(coalesce(c ->> 'heading', '')) > {{max_heading_chars}}
             -- The model reads both, two line ends apart. A token is at least one byte.
             OR octet_length(c ->> 'content') + octet_length(coalesce(c ->> 'heading', '')) + 2 > {{max_chunk_bytes}}) THEN
    RAISE EXCEPTION 'each chunk needs content, a heading of at most {{max_heading_chars}} characters, and at most {{max_chunk_bytes}} bytes in all' USING ERRCODE = '22023';
  END IF;
  wanted := {{schema}}.gregale_kb_readers(ARRAY(SELECT jsonb_array_elements_text(coalesce(document -> 'readers', '[]'))), is_shared);
  fingerprint := encode(sha256(convert_to(chunks::text, 'UTF8')), 'hex');
  update_ := jsonb_build_object('title', document ->> 'title', 'url', document ->> 'url', 'source_version', document ->> 'source_version',
    'digest', fingerprint, 'readers', to_jsonb(wanted));

  INSERT INTO {{schema}}.gregale_kb_{{kb}}_documents (source, external_id, tenant, shared)
  VALUES (coalesce(nullif(document ->> 'source', ''), 'push'), document ->> 'external_id', nullif(document ->> 'tenant', ''), is_shared)
  ON CONFLICT (coalesce(tenant, ''), source, external_id) DO UPDATE SET updated_at = clock_timestamp()
  RETURNING * INTO d;

  -- The same text as the current or the waiting version needs no new one.
  IF NOT coalesce(d.next IS NULL AND d.generation > 0 AND d.digest = fingerprint OR d.next ->> 'digest' = fingerprint, false) THEN
    UPDATE {{schema}}.gregale_kb_{{kb}}_documents SET last_generation = last_generation + 1 WHERE id = d.id RETURNING * INTO d;
    -- A passage the document has keeps its row and its vector.
    -- The document's lock keeps others from adding one. ON CONFLICT would wait
    -- for an embedder that is storing its vector and waits for the document.
    INSERT INTO {{schema}}.gregale_kb_{{kb}}_chunks (document_id, heading, content, digest)
    SELECT d.id, i.heading, i.content, i.digest FROM (
      SELECT DISTINCT ON (x.digest) x.* FROM (
        SELECT n, coalesce(c ->> 'heading', '') AS heading, c ->> 'content' AS content, {{schema}}.gregale_kb_digest(c) AS digest
          FROM jsonb_array_elements(chunks) WITH ORDINALITY e(c, n)) x ORDER BY x.digest, x.n) i
     WHERE NOT EXISTS (SELECT 1 FROM {{schema}}.gregale_kb_{{kb}}_chunks k WHERE k.document_id = d.id AND k.digest = i.digest)
     ORDER BY i.n;
    INSERT INTO {{schema}}.gregale_kb_{{kb}}_placements (document_id, generation, position, chunk_id, locator)
    SELECT d.id, d.last_generation, e.n - 1, k.id, coalesce(e.c -> 'locator', '{}')
      FROM jsonb_array_elements(chunks) WITH ORDINALITY e(c, n)
      JOIN {{schema}}.gregale_kb_{{kb}}_chunks k ON k.document_id = d.id AND k.digest = {{schema}}.gregale_kb_digest(e.c);
  END IF;
  SELECT count(*) INTO reused FROM {{schema}}.gregale_kb_{{kb}}_placements p JOIN {{schema}}.gregale_kb_{{kb}}_chunks c ON c.id = p.chunk_id
   WHERE p.document_id = d.id AND p.generation = d.last_generation AND c.embedding IS NOT NULL;
  UPDATE {{schema}}.gregale_embed_jobs j SET failed_at = NULL, failure_code = NULL, attempts = 0, available_at = '-infinity'
    FROM {{schema}}.gregale_kb_{{kb}}_chunks c
   WHERE c.document_id = d.id AND c.embedding IS NULL AND j.failed_at IS NOT NULL
     AND j.relation_name = 'gregale_kb_{{kb}}_chunks' AND j.row_key = jsonb_build_object('id', c.id);

  UPDATE {{schema}}.gregale_kb_{{kb}}_documents SET next = update_, readers = {{schema}}.gregale_kb_common_readers(readers, wanted) WHERE id = d.id;
  ready := {{schema}}.gregale_kb_{{kb}}_promote(d.id);
  RETURN jsonb_build_object('id', d.id, 'state', CASE WHEN ready THEN 'ready' ELSE 'indexing' END,
    'chunks', jsonb_array_length(chunks), 'chunks_reused', reused, 'readers', to_jsonb(wanted),
    'same_id_elsewhere', coalesce((SELECT jsonb_agg(jsonb_build_object('id', o.id, 'tenant', o.tenant, 'shared', o.shared)) FROM (
      SELECT t.* FROM {{schema}}.gregale_kb_{{kb}}_documents t WHERE t.source = d.source AND t.external_id = d.external_id AND t.id <> d.id ORDER BY t.id LIMIT 3) o), '[]'));
END
$$;

-- set_readers replaces who may read a document. The next search applies it.
-- While an update waits, new readers wait for its text and removed ones lose
-- the current text at once.
CREATE OR REPLACE FUNCTION {{schema}}.{{kb}}_set_readers(document_id uuid, readers text[]) RETURNS jsonb
LANGUAGE plpgsql SECURITY INVOKER SET search_path = pg_catalog, pg_temp SET gregale_kb.manage = 'on' AS $$
#variable_conflict use_column
DECLARE
  d {{schema}}.gregale_kb_{{kb}}_documents;
  clean text[];
BEGIN
  PERFORM {{schema}}.gregale_kb_require_manager();
  SELECT * INTO d FROM {{schema}}.gregale_kb_{{kb}}_documents t WHERE t.id = {{kb}}_set_readers.document_id FOR UPDATE;
  IF d.id IS NULL THEN
    RAISE EXCEPTION 'no such document' USING ERRCODE = 'P0002';
  END IF;
  clean := {{schema}}.gregale_kb_readers({{kb}}_set_readers.readers, d.shared);
  UPDATE {{schema}}.gregale_kb_{{kb}}_documents t SET updated_at = clock_timestamp(),
    readers = CASE WHEN t.next IS NULL THEN clean ELSE {{schema}}.gregale_kb_common_readers(t.readers, clean) END,
    next = CASE WHEN t.next IS NULL THEN NULL ELSE jsonb_set(t.next, '{readers}', to_jsonb(clean)) END
   WHERE t.id = d.id;
  RETURN jsonb_build_object('id', d.id, 'readers', to_jsonb(clean));
END
$$;

CREATE OR REPLACE FUNCTION {{schema}}.{{kb}}_delete_document(document_id uuid) RETURNS jsonb
LANGUAGE plpgsql SECURITY INVOKER SET search_path = pg_catalog, pg_temp SET gregale_kb.manage = 'on' AS $$
#variable_conflict use_column
DECLARE
  removed integer;
BEGIN
  PERFORM {{schema}}.gregale_kb_require_manager();
  DELETE FROM {{schema}}.gregale_kb_{{kb}}_documents t WHERE t.id = {{kb}}_delete_document.document_id;
  GET DIAGNOSTICS removed = ROW_COUNT;
  RETURN jsonb_build_object('deleted', removed = 1);
END
$$;

-- set_group replaces a group's members in one tenant. No members removes it.
CREATE OR REPLACE FUNCTION {{schema}}.{{kb}}_set_group(tenant text, group_name text, subjects text[]) RETURNS jsonb
LANGUAGE plpgsql SECURITY INVOKER SET search_path = pg_catalog, pg_temp SET gregale_kb.manage = 'on' AS $$
#variable_conflict use_column
DECLARE
  members integer;
BEGIN
  PERFORM {{schema}}.gregale_kb_require_manager();
  IF cardinality(coalesce({{kb}}_set_group.subjects, '{}')) > {{max_members}} THEN
    RAISE EXCEPTION 'a group has at most {{max_members}} members' USING ERRCODE = '22023';
  END IF;
  -- Two replacements of one group take turns, so neither merges with the other.
  PERFORM pg_advisory_xact_lock(hashtextextended('gregale_kb:{{kb}}:' || {{kb}}_set_group.tenant || E'\n' || {{kb}}_set_group.group_name, 0));
  DELETE FROM {{schema}}.gregale_kb_{{kb}}_members m WHERE m.tenant = {{kb}}_set_group.tenant AND m.group_name = {{kb}}_set_group.group_name;
  INSERT INTO {{schema}}.gregale_kb_{{kb}}_members (tenant, group_name, subject)
  SELECT DISTINCT {{kb}}_set_group.tenant, {{kb}}_set_group.group_name, s FROM unnest({{kb}}_set_group.subjects) s;
  GET DIAGNOSTICS members = ROW_COUNT;
  RETURN jsonb_build_object('tenant', {{kb}}_set_group.tenant, 'group', {{kb}}_set_group.group_name, 'members', members);
END
$$;

-- list_documents is for the owner: every document, who reads it and whether
-- it is indexed. Pass the last id as after for the next page.
CREATE OR REPLACE FUNCTION {{schema}}.{{kb}}_list_documents(after uuid DEFAULT NULL, page_size integer DEFAULT 100) RETURNS jsonb
LANGUAGE plpgsql STABLE SECURITY INVOKER SET search_path = pg_catalog, pg_temp SET gregale_kb.manage = 'on' AS $$
BEGIN
  PERFORM {{schema}}.gregale_kb_require_manager();
  RETURN jsonb_build_object(
    'totals', (SELECT jsonb_build_object('documents', count(*), 'indexing', count(*) FILTER (WHERE next IS NOT NULL),
        'without_readers', count(*) FILTER (WHERE coalesce(next -> 'readers', to_jsonb(readers)) = '[]'::jsonb)) FROM {{schema}}.gregale_kb_{{kb}}_documents),
    -- A job outlives the chunk it was for when a document is replaced or deleted.
    'chunks_failed', (SELECT count(*) FROM {{schema}}.gregale_embed_jobs j JOIN {{schema}}.gregale_kb_{{kb}}_chunks c ON c.id = (j.row_key ->> 'id')::bigint
       WHERE j.relation_name = 'gregale_kb_{{kb}}_chunks' AND j.failed_at IS NOT NULL),
    'documents', coalesce((SELECT jsonb_agg(jsonb_build_object('id', p.id, 'source', p.source, 'external_id', p.external_id, 'tenant', p.tenant, 'shared', p.shared,
        'readers', coalesce(p.next -> 'readers', to_jsonb(p.readers)), 'title', CASE WHEN p.next IS NULL THEN p.title ELSE p.next ->> 'title' END,
        'source_version', CASE WHEN p.next IS NULL THEN p.source_version ELSE p.next ->> 'source_version' END,
        'state', CASE WHEN p.next IS NULL THEN 'ready'
          WHEN EXISTS (SELECT 1 FROM {{schema}}.gregale_kb_{{kb}}_chunks c JOIN {{schema}}.gregale_kb_{{kb}}_placements s ON s.chunk_id = c.id AND s.generation = p.last_generation JOIN {{schema}}.gregale_embed_jobs j
              ON j.relation_name = 'gregale_kb_{{kb}}_chunks' AND j.row_key = jsonb_build_object('id', c.id)
            WHERE c.document_id = p.id AND c.embedding IS NULL AND j.failed_at IS NOT NULL) THEN 'failed'
          ELSE 'indexing' END,
        'searchable', p.generation > 0, 'indexed_at', p.indexed_at) ORDER BY p.id)
      FROM (SELECT * FROM {{schema}}.gregale_kb_{{kb}}_documents t WHERE after IS NULL OR t.id > after
            ORDER BY t.id LIMIT least(greatest(coalesce(page_size, 100), 1), 200)) p), '[]'::jsonb));
END
$$;

-- ranked merges the keyword and the vector ranking by reciprocal rank
-- (ADR-20261129190000). Both start from what the caller may read. PostgreSQL
-- applies a policy before the text match, so a keyword search of the whole
-- table would test every tenant's chunks. An index scan over every tenant's
-- vectors finds little for a caller who may read few of them, so up to
-- {{exact_chunks}} readable chunks are compared one by one, and the vector
-- index serves only larger readers.
DO $gregale_kb$
DECLARE
  ext text;
BEGIN
  SELECT n.nspname INTO ext FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace WHERE e.extname = 'vector';
  EXECUTE replace($sql$
CREATE OR REPLACE FUNCTION {{schema}}.gregale_kb_{{kb}}_ranked(query text, match_count integer) RETURNS TABLE (chunk_id bigint, score numeric)
LANGUAGE plpgsql STABLE SECURITY INVOKER SET search_path = pg_catalog, pg_temp SET hnsw.iterative_scan = strict_order AS $body$
DECLARE
  v @ext@.vector({{dimensions}}) := {{schema}}.gregale_embed_query('{{model}}', query)::@ext@.vector({{dimensions}});
  tsq tsquery := websearch_to_tsquery('{{language}}'::regconfig, query);
  pool integer := 3 * match_count;
  nearest bigint[];
  readable bigint[] := ARRAY(SELECT DISTINCT p.chunk_id FROM {{schema}}.gregale_kb_{{kb}}_documents d
    JOIN {{schema}}.gregale_kb_{{kb}}_placements p ON p.document_id = d.id AND p.generation = d.generation);
BEGIN
  IF cardinality(readable) <= {{exact_chunks}} THEN
    SELECT array_agg(r.id ORDER BY r.distance, r.id) INTO nearest FROM (
      SELECT c.id, c.embedding OPERATOR(@ext@.<=>) v AS distance FROM unnest(readable) i(id) JOIN {{schema}}.gregale_kb_{{kb}}_chunks c ON c.id = i.id
       WHERE c.embedding IS NOT NULL ORDER BY distance, c.id LIMIT pool) r;
  ELSE
    SELECT array_agg(r.id ORDER BY r.distance) INTO nearest FROM (
      SELECT c.id, c.embedding OPERATOR(@ext@.<=>) v AS distance FROM {{schema}}.gregale_kb_{{kb}}_chunks c
       WHERE c.embedding IS NOT NULL ORDER BY c.embedding OPERATOR(@ext@.<=>) v LIMIT pool) r;
  END IF;
  RETURN QUERY
  WITH keyword AS (
    SELECT k.id, row_number() OVER (ORDER BY k.rank DESC, k.id) AS r FROM (
      SELECT c.id, ts_rank_cd(c.search_text, tsq) AS rank FROM unnest(readable) i(id) JOIN {{schema}}.gregale_kb_{{kb}}_chunks c ON c.id = i.id
       WHERE c.search_text @@ tsq ORDER BY rank DESC, c.id LIMIT pool) k)
  SELECT u.id, sum(1.0 / (60 + u.r)) FROM (
    SELECT k.id, k.r FROM keyword k UNION ALL SELECT n.id, n.r FROM unnest(nearest) WITH ORDINALITY n(id, r)) u
   GROUP BY u.id ORDER BY 2 DESC, 1 LIMIT match_count;
END
$body$$sql$, '@ext@', quote_ident(ext));
END
$gregale_kb$;
GRANT EXECUTE ON FUNCTION {{schema}}.gregale_kb_{{kb}}_ranked(text, integer) TO PUBLIC;

-- search returns the best passages the caller may read, each with what a
-- citation needs. updating says that a newer version of a readable document
-- is still being indexed.
CREATE OR REPLACE FUNCTION {{schema}}.{{kb}}_search(query text, match_count integer DEFAULT 8) RETURNS jsonb
LANGUAGE sql STABLE SECURITY INVOKER SET search_path = pg_catalog, pg_temp SET gregale_kb.read = 'on' AS $$
  SELECT jsonb_build_object(
    'passages', coalesce((SELECT jsonb_agg(jsonb_build_object('document_id', d.id, 'title', d.title, 'url', d.url,
        'external_id', d.external_id, 'source_version', d.source_version, 'heading', c.heading, 'locator', p.locator, 'content', c.content,
        'position', p.position, 'indexed_at', d.indexed_at) ORDER BY r.score DESC, c.id)
      FROM {{schema}}.gregale_kb_{{kb}}_ranked(query, least(greatest(coalesce(match_count, 8), 1), {{max_matches}})) r
      JOIN {{schema}}.gregale_kb_{{kb}}_chunks c ON c.id = r.chunk_id
      CROSS JOIN LATERAL (SELECT * FROM {{schema}}.gregale_kb_{{kb}}_placements s WHERE s.chunk_id = c.id ORDER BY s.position LIMIT 1) p
      JOIN {{schema}}.gregale_kb_{{kb}}_documents d ON d.id = c.document_id), '[]'::jsonb),
    'updating', EXISTS (SELECT 1 FROM {{schema}}.gregale_kb_{{kb}}_documents WHERE next IS NOT NULL))
$$;

REVOKE ALL ON FUNCTION {{schema}}.{{kb}}_put_document(jsonb, jsonb) FROM PUBLIC;
COMMENT ON FUNCTION {{schema}}.{{kb}}_put_document(jsonb, jsonb) IS '@gregale:rpc';
REVOKE ALL ON FUNCTION {{schema}}.{{kb}}_set_readers(uuid, text[]) FROM PUBLIC;
COMMENT ON FUNCTION {{schema}}.{{kb}}_set_readers(uuid, text[]) IS '@gregale:rpc';
REVOKE ALL ON FUNCTION {{schema}}.{{kb}}_delete_document(uuid) FROM PUBLIC;
COMMENT ON FUNCTION {{schema}}.{{kb}}_delete_document(uuid) IS '@gregale:rpc';
REVOKE ALL ON FUNCTION {{schema}}.{{kb}}_set_group(text, text, text[]) FROM PUBLIC;
COMMENT ON FUNCTION {{schema}}.{{kb}}_set_group(text, text, text[]) IS '@gregale:rpc';
REVOKE ALL ON FUNCTION {{schema}}.{{kb}}_list_documents(uuid, integer) FROM PUBLIC;
COMMENT ON FUNCTION {{schema}}.{{kb}}_list_documents(uuid, integer) IS '@gregale:rpc';
REVOKE ALL ON FUNCTION {{schema}}.{{kb}}_search(text, integer) FROM PUBLIC;
COMMENT ON FUNCTION {{schema}}.{{kb}}_search(text, integer) IS '@gregale:rpc';
