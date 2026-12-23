-- filename: 20261221160149071_org_app_guards_follow_schema.sql
-- migration-compat: expand
-- The organization/app guards of 20261220145527100 named public.orgs and
-- public.apps under a search_path pinned to pg_catalog. A schema migrated
-- anywhere but public (each pgtest.Open test schema) then had no public.orgs,
-- and every app insert failed with 42P01. The guards now read the tables in
-- the schema of the table that fired them, as other pinned triggers do
-- (20261208145937480). In production that schema is public: behavior is
-- unchanged.

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_org_apps() RETURNS trigger
LANGUAGE plpgsql
SET search_path TO 'pg_catalog'
AS $$
DECLARE has_apps boolean;
BEGIN
    IF (NEW.deleted_pending OR NEW.status = 'deleted_pending')
       AND NOT (OLD.deleted_pending OR OLD.status = 'deleted_pending') THEN
        EXECUTE format($q$SELECT EXISTS (SELECT 1 FROM %I.apps a
                    WHERE a.org_id = $1 AND a.status <> 'deleted' AND NOT a.sandbox_template)$q$, TG_TABLE_SCHEMA)
          INTO has_apps USING NEW.id;
        IF has_apps THEN
            RAISE EXCEPTION 'organization has apps' USING ERRCODE = '23514', CONSTRAINT = 'org_has_apps';
        END IF;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION refuse_app_in_deleted_org() RETURNS trigger
LANGUAGE plpgsql
SET search_path TO 'pg_catalog'
AS $$
DECLARE closed boolean;
BEGIN
    IF NEW.org_id IS NULL OR NEW.status = 'deleted'
       OR (TG_OP = 'UPDATE' AND NEW.org_id IS NOT DISTINCT FROM OLD.org_id
           AND OLD.status <> 'deleted') THEN
        RETURN NEW;
    END IF;
    EXECUTE format($q$SELECT o.deleted_pending OR o.status = 'deleted_pending'
      FROM %I.orgs o WHERE o.id = $1 FOR SHARE$q$, TG_TABLE_SCHEMA)
      INTO closed USING NEW.org_id;
    IF closed THEN
        RAISE EXCEPTION 'organization is deleted' USING ERRCODE = '23514', CONSTRAINT = 'app_org_deleted';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_org_apps() RETURNS trigger
LANGUAGE plpgsql
SET search_path TO 'pg_catalog'
AS $$
BEGIN
    IF (NEW.deleted_pending OR NEW.status = 'deleted_pending')
       AND NOT (OLD.deleted_pending OR OLD.status = 'deleted_pending')
       AND EXISTS (SELECT 1 FROM public.apps a
                    WHERE a.org_id = NEW.id AND a.status <> 'deleted' AND NOT a.sandbox_template) THEN
        RAISE EXCEPTION 'organization has apps' USING ERRCODE = '23514', CONSTRAINT = 'org_has_apps';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION refuse_app_in_deleted_org() RETURNS trigger
LANGUAGE plpgsql
SET search_path TO 'pg_catalog'
AS $$
DECLARE closed boolean;
BEGIN
    IF NEW.org_id IS NULL OR NEW.status = 'deleted'
       OR (TG_OP = 'UPDATE' AND NEW.org_id IS NOT DISTINCT FROM OLD.org_id
           AND OLD.status <> 'deleted') THEN
        RETURN NEW;
    END IF;
    SELECT o.deleted_pending OR o.status = 'deleted_pending' INTO closed
      FROM public.orgs o WHERE o.id = NEW.org_id FOR SHARE;
    IF closed THEN
        RAISE EXCEPTION 'organization is deleted' USING ERRCODE = '23514', CONSTRAINT = 'app_org_deleted';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
