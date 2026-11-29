-- filename: 20261129223228200_org_owned_api_keys_backfill.sql
-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET lock_timeout = '5s';

ALTER TABLE api_keys VALIDATE CONSTRAINT api_keys_org_role_check;

-- Live keys of shared organizations become the organization's, with their
-- minter's current role (ADR-20261129100000). Keys already revoked with a
-- departed member, and agents' sign-in keys, stay as they are.
-- +goose StatementBegin
DO $$
DECLARE batch_size integer;
BEGIN
    LOOP
        UPDATE api_keys k
        SET org_role = m.role
        FROM org_memberships m
        WHERE k.id IN (
            SELECT k2.id FROM api_keys k2
            JOIN org_memberships m2 ON m2.org_id = k2.org_id AND m2.account_id = k2.account_id AND m2.removed_at IS NULL
            JOIN orgs o ON o.id = k2.org_id AND o.personal_org IS FALSE
            WHERE k2.org_role IS NULL AND k2.status <> 'revoked'
              AND k2.label IS DISTINCT FROM 'mcp-login'
            ORDER BY k2.id LIMIT 1000)
          AND m.org_id = k.org_id AND m.account_id = k.account_id AND m.removed_at IS NULL;
        GET DIAGNOSTICS batch_size = ROW_COUNT;
        COMMIT;
        EXIT WHEN batch_size = 0;
    END LOOP;
END;
$$;
-- +goose StatementEnd

RESET lock_timeout;

-- +goose Down
-- The previous migration's Down drops the column with its values.
SELECT 1;
