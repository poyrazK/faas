-- adr: 430
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS commit_receipt_limit_overrides (
 account_id uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
 receipt_limit integer NOT NULL CHECK (receipt_limit BETWEEN 10001 AND 50000)
);

-- +goose Down
DROP TABLE commit_receipt_limit_overrides;
