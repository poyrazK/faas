-- filename: 20270102073539100_sandbox_package_policies.sql
-- migration-compat: expand

-- +goose Up
-- The foreign key locks accounts briefly, and the new column sandbox_sessions;
-- neither rewrites a row.
SET LOCAL lock_timeout = '5s';
-- ADR-20270101150000: an account's rules for the npm and PyPI packages its
-- sandbox sessions install. apid is the only writer. No row is no rules.
CREATE TABLE IF NOT EXISTS sandbox_package_policies (
    account_id uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    policy     jsonb NOT NULL CHECK (jsonb_typeof(policy) = 'object'),
    updated_at timestamptz NOT NULL DEFAULT now()
);
COMMENT ON TABLE sandbox_package_policies IS
    'ADR-20270101150000 account default package rules for sandbox sessions, written by apid.';
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS packages jsonb;
COMMENT ON COLUMN sandbox_sessions.packages IS
    'ADR-20270101150000 the package rules in credentials_sealed, as GET shows them; NULL for none.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS packages;
DROP TABLE IF EXISTS sandbox_package_policies;
