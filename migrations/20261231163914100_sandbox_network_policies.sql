-- filename: 20261231163914100_sandbox_network_policies.sql
-- migration-compat: expand

-- +goose Up
-- The foreign key locks accounts briefly, and the new columns sandbox_sessions.
SET LOCAL lock_timeout = '5s';
-- ADR-20261230143000: egress policies an account names once and gives to many
-- web sandbox sessions. apid is the only writer. revision rises with every
-- change to the rules; a session records the revision its rules were computed
-- from, and apid brings the ones behind up to date.
CREATE TABLE IF NOT EXISTS sandbox_network_policies (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id  uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    name        text NOT NULL CHECK (name ~ '^[a-z0-9][a-z0-9-]{0,62}$' AND name <> 'none'),
    allow_rules text[] NOT NULL DEFAULT '{}' CHECK (cardinality(allow_rules) <= 100),
    deny_rules  text[] NOT NULL DEFAULT '{}' CHECK (cardinality(deny_rules) <= 60),
    enforcement text NOT NULL DEFAULT 'enforce' CHECK (enforcement IN ('enforce', 'report')),
    revision    bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT sandbox_network_policies_account_name_key UNIQUE (account_id, name)
);
COMMENT ON TABLE sandbox_network_policies IS
    'ADR-20261230143000 named egress policies for web sandbox sessions; apid is the only writer.';
-- No foreign key: a policy a live session uses is never deleted, and an ended
-- session keeps the rules it last ran under.
ALTER TABLE sandbox_sessions
    ADD COLUMN IF NOT EXISTS network_policy_id uuid,
    ADD COLUMN IF NOT EXISTS network_policy_revision bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS own_egress_allow text[],
    ADD COLUMN IF NOT EXISTS own_egress_deny text[],
    ADD COLUMN IF NOT EXISTS own_egress_report boolean NOT NULL DEFAULT false;
COMMENT ON COLUMN sandbox_sessions.network_policy_id IS
    'ADR-20261230143000 the named network policy the session uses; egress_allow and egress_deny are computed from it.';
COMMENT ON COLUMN sandbox_sessions.own_egress_allow IS
    'ADR-20261230143000 the allow rules the session gave itself, kept to compute its policy again when the named one changes.';

-- +goose Down
ALTER TABLE sandbox_sessions
    DROP COLUMN IF EXISTS own_egress_report,
    DROP COLUMN IF EXISTS own_egress_deny,
    DROP COLUMN IF EXISTS own_egress_allow,
    DROP COLUMN IF EXISTS network_policy_revision,
    DROP COLUMN IF EXISTS network_policy_id;
DROP TABLE IF EXISTS sandbox_network_policies;
