-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';

-- One Gregale-supplied integration per account: its live leases are then all
-- the account's reservations against its wallet. A cancelled concurrent build
-- can leave an invalid index before Goose records the version.
DROP INDEX CONCURRENTLY IF EXISTS outbound_integrations_gregale_account_idx;
CREATE UNIQUE INDEX CONCURRENTLY outbound_integrations_gregale_account_idx
    ON outbound_integrations (account_id) WHERE credential_source = 'gregale';

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS outbound_integrations_gregale_account_idx;
RESET lock_timeout;
