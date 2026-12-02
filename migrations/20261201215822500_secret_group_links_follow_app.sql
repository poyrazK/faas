-- filename: 20261201215822500_secret_group_links_follow_app.sql

-- ADR-20261130214124 §5: app links leave with the app. Deleting an app is a
-- soft delete (status 'deleted', restorable within its grace period), so its
-- secret group links go when the app turns deleted, and a restored app starts
-- unlinked, as a recreated environment does. A link restored with the app
-- could otherwise give it a key another group now provides, or exceed the
-- group's link limit. The purge's row delete cascades to anything left.
-- Separate from the table's migration to keep each transaction's locks on
-- existing tables within migration-lint's bound.
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION delete_app_secret_group_links()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM secret_group_links WHERE target_kind = 'app' AND app_id = NEW.id;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER secret_group_links_follow_app
    AFTER UPDATE OF status ON apps
    FOR EACH ROW WHEN (NEW.status = 'deleted' AND OLD.status IS DISTINCT FROM 'deleted')
    EXECUTE FUNCTION delete_app_secret_group_links();

-- +goose Down
DROP TRIGGER IF EXISTS secret_group_links_follow_app ON apps;
DROP FUNCTION IF EXISTS delete_app_secret_group_links();
