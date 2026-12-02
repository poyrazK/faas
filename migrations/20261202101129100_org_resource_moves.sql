-- filename: 20261202101129100_org_resource_moves.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- Moving a project, or a standalone app, into another organization
-- (ADR-20261129140000). A move rewrites org_id on the project, its apps and
-- their core children in one transaction. account_id storage namespaces,
-- usage history and runtime identities keep their values. Moving back is the
-- undo: it is another row here.
CREATE TABLE IF NOT EXISTS org_resource_moves (
    id uuid PRIMARY KEY,
    kind text NOT NULL CHECK (kind IN ('project', 'app')),
    subject_id uuid NOT NULL,
    from_org_id uuid NOT NULL REFERENCES orgs(id) ON DELETE RESTRICT,
    to_org_id uuid NOT NULL REFERENCES orgs(id) ON DELETE RESTRICT,
    actor_account_id uuid NOT NULL,
    app_ids uuid[] NOT NULL DEFAULT '{}',
    database_ids uuid[] NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (from_org_id <> to_org_id)
);
CREATE INDEX IF NOT EXISTS org_resource_moves_subject_idx ON org_resource_moves (subject_id, created_at DESC);
CREATE INDEX IF NOT EXISTS org_resource_moves_from_idx ON org_resource_moves (from_org_id, created_at DESC);
CREATE INDEX IF NOT EXISTS org_resource_moves_to_idx ON org_resource_moves (to_org_id, created_at DESC);

-- A project's organization changes only inside org_resource_move_apply: the
-- transaction must have recorded a move of this project from OLD.org_id to
-- NEW.org_id and named it in gregale.org_resource_move. Setting the variable
-- alone is not enough. The account_id namespace never changes, and a personal
-- organization still holds only its owner's namespace.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.bind_project_resource_owner() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
 IF TG_OP='UPDATE' AND NEW.account_id<>OLD.account_id THEN
  RAISE EXCEPTION 'project ownership is immutable' USING ERRCODE='23514', CONSTRAINT='project_resource_owner';
 END IF;
 IF TG_OP='UPDATE' AND NEW.org_id IS DISTINCT FROM OLD.org_id AND NOT EXISTS (
   SELECT 1 FROM org_resource_moves m
   WHERE m.id::text = current_setting('gregale.org_resource_move', true)
     AND m.kind = 'project' AND m.subject_id = NEW.id
     AND m.from_org_id = OLD.org_id AND m.to_org_id = NEW.org_id
     AND m.created_at = now()) THEN
  RAISE EXCEPTION 'project ownership is immutable' USING ERRCODE='23514', CONSTRAINT='project_resource_owner';
 END IF;
 IF NEW.org_id IS NULL THEN
  SELECT o.id INTO NEW.org_id FROM orgs o WHERE o.personal_org AND o.personal_owner_account_id=NEW.account_id;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM orgs o JOIN resource_namespaces n ON n.id=NEW.account_id
                WHERE o.id=NEW.org_id AND (NOT o.personal_org OR o.personal_owner_account_id=NEW.account_id)) THEN
  RAISE EXCEPTION 'invalid project ownership' USING ERRCODE='23503', CONSTRAINT='project_resource_owner';
 END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd

-- The managed PostgreSQL databases that move with these apps: every
-- database of the source organization bound to one of them that is not
-- deleted (one being deleted moves too, so undoing the delete finds it beside
-- its apps), and the sources those were restored from that are being deleted
-- and kept only for their restore copies: a restored database shares its
-- source's organization while the source exists. One also bound to an app
-- that stays behind is a blocker instead. A database of another organization
-- is never taken (that organization did not agree); bindings keep a database
-- in its app's organization, so one bound across organizations blocks.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.org_resource_move_databases(p_apps uuid[], p_from uuid)
    RETURNS uuid[]
    LANGUAGE sql STABLE
    AS $$
 WITH RECURSIVE moving(id, source) AS (
   SELECT d.id, d.restore_source_database_id
   FROM managed_postgres_bindings b JOIN managed_postgres_databases d ON d.id = b.database_id
   WHERE b.app_id = ANY (p_apps) AND b.deleted_at IS NULL AND d.state <> 'deleted' AND d.org_id = p_from
   UNION
   SELECT s.id, s.restore_source_database_id
   FROM moving m JOIN managed_postgres_databases s ON s.id = m.source
   WHERE s.state = 'deleting' AND s.org_id = p_from)
 SELECT coalesce(array_agg(DISTINCT id ORDER BY id), '{}') FROM moving
$$;
-- +goose StatementEnd

-- A database's organization changes only inside org_resource_move_apply, as
-- a project's does: the transaction recorded a move that names it.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.bind_managed_postgres_resource_owner() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
 IF TG_OP='UPDATE' AND NEW.account_id<>OLD.account_id THEN
  RAISE EXCEPTION 'database ownership is immutable' USING ERRCODE='23514', CONSTRAINT='managed_postgres_resource_owner';
 END IF;
 IF TG_OP='UPDATE' AND NEW.org_id IS DISTINCT FROM OLD.org_id AND NOT EXISTS (
   SELECT 1 FROM org_resource_moves m
   WHERE m.id::text = current_setting('gregale.org_resource_move', true)
     AND NEW.id = ANY (m.database_ids)
     AND m.from_org_id = OLD.org_id AND m.to_org_id = NEW.org_id
     AND m.created_at = now()) THEN
  RAISE EXCEPTION 'database ownership is immutable' USING ERRCODE='23514', CONSTRAINT='managed_postgres_resource_owner';
 END IF;
 IF NEW.org_id IS NULL AND NEW.environment_clone_operation_id IS NOT NULL THEN
  SELECT p.org_id INTO NEW.org_id FROM project_environment_clone_operations c JOIN projects p ON p.id=c.project_id WHERE c.id=NEW.environment_clone_operation_id;
 END IF;
 IF NEW.org_id IS NULL THEN SELECT id INTO NEW.org_id FROM orgs WHERE personal_org AND personal_owner_account_id=NEW.account_id; END IF;
 PERFORM id FROM orgs WHERE id=NEW.org_id AND NOT deleted_pending FOR SHARE;
 IF NOT FOUND THEN RAISE EXCEPTION 'database organization unavailable' USING ERRCODE='23514',CONSTRAINT='managed_postgres_resource_owner'; END IF;
 IF NOT EXISTS(SELECT 1 FROM orgs o JOIN resource_namespaces n ON n.id=NEW.account_id
               WHERE o.id=NEW.org_id AND (NOT o.personal_org OR o.personal_owner_account_id=NEW.account_id))
 OR (NEW.restore_source_database_id IS NOT NULL AND NOT EXISTS(
     SELECT 1 FROM managed_postgres_databases s WHERE s.id=NEW.restore_source_database_id AND s.org_id=NEW.org_id)) THEN
  RAISE EXCEPTION 'invalid database organization' USING ERRCODE='23514', CONSTRAINT='managed_postgres_resource_owner';
 END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd

-- Object buckets and queue bindings follow their app only inside a recorded
-- move of that app from the old organization to the new one.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.bind_object_bucket_organization() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE parent_org uuid; parent_account uuid;
BEGIN
 IF TG_OP='UPDATE' AND (NEW.account_id<>OLD.account_id OR NEW.app_id<>OLD.app_id OR (NEW.org_id IS DISTINCT FROM OLD.org_id AND NOT EXISTS (
   SELECT 1 FROM org_resource_moves m
   WHERE m.id::text = current_setting('gregale.org_resource_move', true)
     AND NEW.app_id = ANY (m.app_ids)
     AND m.from_org_id = OLD.org_id AND m.to_org_id = NEW.org_id
     AND m.created_at = now()))) THEN
  RAISE EXCEPTION 'bucket ownership is immutable' USING ERRCODE='23514',CONSTRAINT='object_bucket_organization';
 END IF;
 SELECT a.org_id,a.account_id INTO parent_org,parent_account FROM apps a WHERE a.id=NEW.app_id;
 IF NEW.org_id IS NULL THEN NEW.org_id=parent_org; END IF;
 IF parent_org IS NULL OR NEW.org_id<>parent_org OR NEW.account_id<>parent_account THEN
  RAISE EXCEPTION 'invalid bucket organization' USING ERRCODE='23514',CONSTRAINT='object_bucket_organization';
 END IF;
 PERFORM id FROM orgs WHERE id=NEW.org_id AND NOT deleted_pending FOR SHARE;
 IF NOT FOUND THEN RAISE EXCEPTION 'bucket organization unavailable' USING ERRCODE='23514',CONSTRAINT='object_bucket_organization'; END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.bind_queue_organization() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE owner_org uuid; namespace uuid;
BEGIN
 SELECT org_id,account_id INTO owner_org,namespace FROM apps WHERE id=NEW.app_id FOR SHARE;
 IF NOT FOUND OR owner_org IS NULL OR namespace IS DISTINCT FROM NEW.account_id
   OR (NEW.org_id IS NOT NULL AND NEW.org_id IS DISTINCT FROM owner_org) THEN
  RAISE EXCEPTION 'queue binding organization does not match its app' USING ERRCODE='23514';
 END IF;
 IF TG_OP='UPDATE' AND ((NEW.account_id,NEW.app_id) IS DISTINCT FROM (OLD.account_id,OLD.app_id)
   OR (NEW.org_id IS DISTINCT FROM OLD.org_id AND NOT EXISTS (
     SELECT 1 FROM org_resource_moves m
     WHERE m.id::text = current_setting('gregale.org_resource_move', true)
       AND NEW.app_id = ANY (m.app_ids)
       AND m.from_org_id = OLD.org_id AND m.to_org_id = NEW.org_id
       AND m.created_at = now()))) THEN
  RAISE EXCEPTION 'queue binding ownership is immutable' USING ERRCODE='23514';
 END IF;
 NEW.org_id:=owner_org;
 RETURN NEW;
END $$;
-- +goose StatementEnd

-- What keeps these apps from moving to p_to, one row per thing. Bound
-- resources move with their apps unless they are shared with an app that
-- stays behind. A project whose configuration is held for an environment
-- clone, and a queue binding an enforcing Git source manages, wait. A
-- personal target holds only its owner's namespace.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.org_resource_move_blockers(p_from uuid, p_to uuid, p_project uuid, p_apps uuid[])
    RETURNS TABLE (kind text, name text)
    LANGUAGE sql STABLE
    AS $$
 WITH dbs AS (SELECT unnest(org_resource_move_databases(p_apps, p_from)) AS id)
 SELECT 'domain_redirect', d.domain FROM custom_domains d
  WHERE d.app_id_redirect IS NOT NULL AND (d.app_id = ANY (p_apps)) <> (d.app_id_redirect = ANY (p_apps))
 UNION ALL
 SELECT 'environment_clone', p.slug FROM projects p
  JOIN project_environment_clone_configuration_guards g ON g.project_id = p.id
  WHERE p.id = p_project AND g.state <> 'open'
 UNION ALL
 SELECT 'gitops_queue', q.name FROM queue_bindings q
  WHERE q.app_id = ANY (p_apps) AND q.environment_id IS NOT NULL AND EXISTS (
   SELECT 1 FROM active_environment_git_sources s WHERE s.environment_id = q.environment_id AND s.mode = 'enforce')
 UNION ALL
 SELECT DISTINCT 'database_org', d.name FROM managed_postgres_bindings b
  JOIN managed_postgres_databases d ON d.id = b.database_id
  WHERE b.app_id = ANY (p_apps) AND b.deleted_at IS NULL AND d.state <> 'deleted' AND d.org_id <> p_from
 UNION ALL
 SELECT DISTINCT 'shared_database', d.name FROM dbs JOIN managed_postgres_databases d ON d.id = dbs.id
  JOIN managed_postgres_bindings b ON b.database_id = d.id AND b.deleted_at IS NULL
  WHERE NOT b.app_id = ANY (p_apps)
 UNION ALL
 SELECT 'database_restore', d.name FROM dbs JOIN managed_postgres_databases d ON d.id = dbs.id
  WHERE d.restore_source_database_id IS NOT NULL
    AND d.restore_source_database_id NOT IN (SELECT id FROM dbs)
 UNION ALL
 SELECT 'database_restore', d.name FROM managed_postgres_databases d
  WHERE d.restore_source_database_id IN (SELECT id FROM dbs) AND d.id NOT IN (SELECT id FROM dbs) AND d.state <> 'deleted'
 UNION ALL
 SELECT DISTINCT 'database_export', d.name FROM native_postgres_exports e JOIN dbs ON dbs.id = e.database_id
  JOIN managed_postgres_databases d ON d.id = e.database_id
  WHERE e.state IN ('queued', 'running')
 UNION ALL
 SELECT DISTINCT 'restore_drill', d.name FROM managed_postgres_restore_drills r
  JOIN managed_postgres_databases d ON d.id = r.source_database_id
  WHERE r.status = 'running' AND (r.source_database_id IN (SELECT id FROM dbs) OR r.target_database_id IN (SELECT id FROM dbs))
 UNION ALL
 SELECT 'backup_bucket', d.name FROM native_postgres_backup_schedules s JOIN dbs ON dbs.id = s.database_id
  JOIN managed_postgres_databases d ON d.id = s.database_id
  WHERE s.bucket_app_id IS NOT NULL AND NOT s.bucket_app_id = ANY (p_apps)
 UNION ALL
 SELECT 'cache_grant', c.slug || ' ' || a.slug FROM managed_valkey_cache_grants g
  JOIN apps c ON c.id = g.cache_app_id JOIN apps a ON a.id = g.app_id
  WHERE (g.cache_app_id = ANY (p_apps)) <> (g.app_id = ANY (p_apps))
 UNION ALL
 SELECT 'static_egress_ip', a.slug FROM apps a WHERE a.id = ANY (p_apps) AND a.static_egress_ip IS NOT NULL
 UNION ALL
 SELECT 'standard', s.standard_id::text FROM application_standard_assignments s
  WHERE s.active AND s.org_id = p_from
    AND ((s.scope = 'project' AND s.scope_id = p_project) OR (s.scope = 'application' AND s.scope_id = ANY (p_apps)))
 UNION ALL
 SELECT 'preview', a.slug FROM apps a
  WHERE a.id = ANY (p_apps) AND a.preview_pr_number > 0 AND a.status IN ('active', 'evicted_cold')
    AND coalesce(a.preview_pr_state, 'open') = 'open'
 UNION ALL
 SELECT 'preview', p.slug FROM apps a JOIN apps p ON p.preview_of_slug = a.slug AND p.account_id = a.account_id
  WHERE a.id = ANY (p_apps) AND p_project IS NULL AND p.project_id IS NULL AND p.status <> 'deleted'
 UNION ALL
 SELECT 'project_slug', p.slug FROM projects p JOIN projects t ON t.slug = p.slug AND t.org_id = p_to AND t.id <> p.id
  WHERE p.id = p_project
 UNION ALL
 SELECT DISTINCT 'namespace', n.account_id::text FROM (
   SELECT account_id FROM apps WHERE id = ANY (p_apps)
   UNION SELECT account_id FROM projects WHERE id = p_project
   UNION SELECT d.account_id FROM managed_postgres_databases d JOIN dbs ON dbs.id = d.id) n
  JOIN orgs o ON o.id = p_to
  WHERE o.personal_org AND o.personal_owner_account_id IS DISTINCT FROM n.account_id
$$;
-- +goose StatementEnd

-- Move a project with all its apps, or one app that is not in a project, from
-- p_from to p_to. The caller has checked who may move it and that the target
-- plan fits, under the target's app quota fence, and has locked both
-- organizations FOR UPDATE in id order. Returns the moved app IDs. A deleted
-- app in the project moves with it, so the project stays whole and a restore
-- finds it there, but nothing bound to it blocks the move.
-- Rows that record what happened (usage, invocations, instances, builds,
-- activity) keep the organization they had.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.org_resource_move_apply(
    p_move_id uuid, p_kind text, p_subject uuid, p_from uuid, p_to uuid, p_actor uuid)
    RETURNS uuid[]
    LANGUAGE plpgsql
    AS $$
DECLARE
    project uuid;
    moving uuid[];
    databases uuid[];
    live uuid[];
    blocked text;
BEGIN
    IF p_from = p_to THEN
        RAISE EXCEPTION 'already in that organization' USING ERRCODE = '23514', CONSTRAINT = 'org_resource_move_same_org';
    END IF;
    PERFORM 1 FROM orgs WHERE id IN (p_from, p_to) ORDER BY id FOR SHARE;
    -- A suspended, past-due or closing organization keeps what it holds:
    -- moving out must not get around the hold.
    IF EXISTS (SELECT 1 FROM orgs o LEFT JOIN accounts a ON o.personal_org AND a.id = o.personal_owner_account_id
               WHERE o.id = p_from AND (o.deleted_pending OR o.status <> 'active'
                     OR (o.personal_org AND a.status IS DISTINCT FROM 'active'))) THEN
        RAISE EXCEPTION 'source organization is not active' USING ERRCODE = '23514', CONSTRAINT = 'org_resource_move_source_unavailable';
    END IF;
    IF p_kind = 'project' THEN
        SELECT id INTO project FROM projects WHERE id = p_subject AND org_id = p_from FOR UPDATE;
        IF NOT FOUND THEN
            RAISE EXCEPTION 'project not found in the source organization' USING ERRCODE = 'P0002', CONSTRAINT = 'org_resource_move_subject';
        END IF;
        SELECT coalesce(array_agg(id ORDER BY id), '{}') INTO moving
        FROM (SELECT id FROM apps WHERE project_id = project ORDER BY id FOR UPDATE) locked;
    ELSIF p_kind = 'app' THEN
        SELECT coalesce(array_agg(id), '{}') INTO moving FROM (
            SELECT id FROM apps
            WHERE id = p_subject AND project_id IS NULL AND status <> 'deleted'
              AND coalesce(org_id, (SELECT o.id FROM orgs o WHERE o.personal_org AND o.personal_owner_account_id = apps.account_id)) = p_from
            FOR UPDATE) locked;
        IF cardinality(moving) = 0 THEN
            RAISE EXCEPTION 'standalone app not found in the source organization' USING ERRCODE = 'P0002', CONSTRAINT = 'org_resource_move_subject';
        END IF;
    ELSE
        RAISE EXCEPTION 'unknown move kind %', p_kind USING ERRCODE = '22023';
    END IF;
    SELECT coalesce(array_agg(id ORDER BY id), '{}') INTO live FROM apps WHERE id = ANY (moving) AND status <> 'deleted';
    -- One blocker per item, kind and name split at the first ':'; items are
    -- joined by the unit separator, which no name holds.
    SELECT string_agg(b.kind || ':' || b.name, chr(31) ORDER BY b.kind, b.name) INTO blocked
    FROM org_resource_move_blockers(p_from, p_to, project, live) b;
    IF blocked IS NOT NULL THEN
        RAISE EXCEPTION 'move blocked' USING ERRCODE = '23514', CONSTRAINT = 'org_resource_move_blocked', DETAIL = blocked;
    END IF;
    SELECT org_resource_move_databases(moving, p_from) INTO databases;
    PERFORM 1 FROM managed_postgres_databases WHERE id = ANY (databases) ORDER BY id FOR UPDATE;
    INSERT INTO org_resource_moves (id, kind, subject_id, from_org_id, to_org_id, actor_account_id, app_ids, database_ids)
    VALUES (p_move_id, p_kind, p_subject, p_from, p_to, p_actor, moving, databases);
    PERFORM set_config('gregale.org_resource_move', p_move_id::text, true);
    IF project IS NOT NULL THEN
        UPDATE projects SET org_id = p_to WHERE id = project;
    END IF;
    UPDATE apps SET org_id = p_to WHERE id = ANY (moving);
    UPDATE release_freezes SET org_id = p_to WHERE app_id = ANY (moving) AND org_id IS NOT NULL;
    UPDATE app_envs SET org_id = p_to WHERE app_id = ANY (moving) AND org_id IS DISTINCT FROM p_to;
    UPDATE app_secrets SET org_id = p_to WHERE app_id = ANY (moving) AND org_id IS DISTINCT FROM p_to;
    UPDATE crons SET org_id = p_to WHERE app_id = ANY (moving) AND org_id IS DISTINCT FROM p_to;
    UPDATE custom_domains SET org_id = p_to WHERE app_id = ANY (moving) AND org_id IS DISTINCT FROM p_to;
    UPDATE alert_rules SET org_id = p_to WHERE app_id = ANY (moving) AND org_id IS DISTINCT FROM p_to;
    UPDATE object_buckets SET org_id = p_to WHERE app_id = ANY (moving) AND org_id IS DISTINCT FROM p_to;
    UPDATE queue_bindings SET org_id = p_to WHERE app_id = ANY (moving) AND org_id IS DISTINCT FROM p_to;
    -- A restored database must share its source's organization, so sources
    -- move first.
    LOOP
        UPDATE managed_postgres_databases d SET org_id = p_to
        WHERE d.id = ANY (databases) AND d.org_id <> p_to
          AND (d.restore_source_database_id IS NULL OR EXISTS (
               SELECT 1 FROM managed_postgres_databases s WHERE s.id = d.restore_source_database_id AND s.org_id = p_to));
        EXIT WHEN NOT FOUND;
    END LOOP;
    UPDATE native_postgres_backup_schedules SET org_id = p_to WHERE database_id = ANY (databases);
    -- Finished exports stay readable from the database's new organization;
    -- one still queued or running blocks the move.
    UPDATE native_postgres_exports SET org_id = p_to::text WHERE database_id = ANY (databases) AND org_id = p_from::text;
    PERFORM set_config('gregale.org_resource_move', '', true);
    RETURN moving;
END $$;
-- +goose StatementEnd

-- +goose Down
SELECT 1;
