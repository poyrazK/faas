-- filename: 20261219150120100_managed_postgres_custom_roles_follow_copies.sql
-- migration-compat: expand
-- Copies keep their source's custom-role declarations (ADR-20261116213000
-- amendment 3). Neon branches and restores already copy the roles
-- themselves; without the declaration a restored, switched, branched,
-- previewed or rehearsed copy lost its logins' grants and default role until
-- the customer declared every role again. A new database row with a restore
-- source receives the source's live declarations as pending rows in the same
-- transaction, and the custom-role sweep adopts the copied roles once the copy
-- is ready. A trigger covers every insert path, including N-1 apid.
-- The copy belongs to the caller's account and the source's organization, so
-- the source is matched by organization: another member's restore of an org
-- database inherits too. Environment clone targets are left out: the clone
-- registry shares this table at the account and the role API does not serve
-- clone databases.

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION managed_postgres_copy_custom_roles() RETURNS trigger
LANGUAGE plpgsql
SET search_path TO 'pg_catalog'
AS $$
BEGIN
    IF NEW.restore_source_database_id IS NULL OR NEW.environment_clone_operation_id IS NOT NULL THEN
        RETURN NULL;
    END IF;
    INSERT INTO public.managed_postgres_custom_roles
        (database_id, account_id, name, bypass_rls, granted_to, member_of, default_for, state, retry_at, created_at, updated_at)
    SELECT NEW.id, NEW.account_id, r.name, r.bypass_rls, r.granted_to, r.member_of, r.default_for, 'pending',
           clock_timestamp(), clock_timestamp(), clock_timestamp()
      FROM public.managed_postgres_custom_roles r
      JOIN public.managed_postgres_databases s ON s.id = r.database_id
     WHERE r.database_id = NEW.restore_source_database_id
       AND s.org_id = NEW.org_id
       AND r.state <> 'deleting'
    ON CONFLICT (database_id, name) DO NOTHING;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

DROP TRIGGER IF EXISTS managed_postgres_copy_custom_roles ON managed_postgres_databases;
CREATE TRIGGER managed_postgres_copy_custom_roles
    AFTER INSERT ON managed_postgres_databases
    FOR EACH ROW EXECUTE FUNCTION managed_postgres_copy_custom_roles();

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TRIGGER IF EXISTS managed_postgres_copy_custom_roles ON managed_postgres_databases;
DROP FUNCTION IF EXISTS managed_postgres_copy_custom_roles();
