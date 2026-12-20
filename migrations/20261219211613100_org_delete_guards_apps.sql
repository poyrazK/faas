-- filename: 20261219211613100_org_delete_guards_apps.sql
-- migration-compat: expand
-- Deleting an organization refuses while it has apps, like buckets, managed
-- databases and queue bindings already refuse in triggers (org review
-- 2026-12-19). apid checked apps only before the soft delete, outside its
-- transaction, so an app created meanwhile was left in a deleted
-- organization. Both sides now serialize on the organization row: an app
-- insert (or a move into the organization, or restoring a deleted app) holds
-- it FOR SHARE and refuses a deleted organization; the soft delete waits for that insert and its guard
-- then sees the committed app. Sandbox templates are left out, as apid's
-- check leaves them out. Only the transition to deleted is guarded, so
-- organizations already deleted with apps left in them keep updating, and an
-- app update that neither moves nor restores the app takes no lock.

-- +goose Up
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

DROP TRIGGER IF EXISTS org_apps_guard ON orgs;
CREATE TRIGGER org_apps_guard
    BEFORE UPDATE OF status, deleted_pending ON orgs
    FOR EACH ROW EXECUTE FUNCTION guard_org_apps();

-- Named to fire after app_quota_owner_insert, which fills a missing org_id.
DROP TRIGGER IF EXISTS app_quota_owner_open_org ON apps;
CREATE TRIGGER app_quota_owner_open_org
    BEFORE INSERT OR UPDATE OF org_id, status ON apps
    FOR EACH ROW EXECUTE FUNCTION refuse_app_in_deleted_org();

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TRIGGER IF EXISTS app_quota_owner_open_org ON apps;
DROP TRIGGER IF EXISTS org_apps_guard ON orgs;
DROP FUNCTION IF EXISTS refuse_app_in_deleted_org();
DROP FUNCTION IF EXISTS guard_org_apps();
