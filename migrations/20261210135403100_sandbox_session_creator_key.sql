-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- ADR-20261209153953 §1: the API key that created a sandbox session. No
-- foreign key: a key row is soft-revoked, never deleted, and the session
-- keeps the id for audit after the key is gone.
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS created_by_key_id uuid;
COMMENT ON COLUMN sandbox_sessions.created_by_key_id IS
    'ADR-20261209153953 §1: the API key that created the session; NULL for a console or CLI sign-in and agent tool sessions. apid writes it at insert.';

-- ADR-20261209153953 §3: what each agent-key session's measured use has
-- already added to its key's monthly sandbox spend.
CREATE TABLE IF NOT EXISTS sandbox_session_budget_charges (
    sandbox_id         uuid PRIMARY KEY REFERENCES sandbox_sessions(id) ON DELETE CASCADE,
    key_id             uuid NOT NULL REFERENCES api_keys(id) ON DELETE CASCADE,
    charged_millicents bigint NOT NULL DEFAULT 0 CHECK (charged_millicents >= 0),
    updated_at         timestamptz NOT NULL DEFAULT now()
);
COMMENT ON TABLE sandbox_session_budget_charges IS
    'ADR-20261209153953 §3: measured sandbox use already charged to the creating agent key; apid is the only writer.';

-- ADR-20261209153953 §3: an agent key's measured sandbox use per UTC month,
-- counted with its standing cost against its monthly budget.
CREATE TABLE IF NOT EXISTS agent_sandbox_spend (
    key_id           uuid NOT NULL REFERENCES api_keys(id) ON DELETE CASCADE,
    month            date NOT NULL CHECK (month = date_trunc('month', month)::date),
    spent_millicents bigint NOT NULL DEFAULT 0 CHECK (spent_millicents >= 0),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (key_id, month)
);
COMMENT ON TABLE agent_sandbox_spend IS
    'ADR-20261209153953 §3: an agent key''s measured sandbox use per UTC month; apid is the only writer.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_sandbox_spend;
DROP TABLE IF EXISTS sandbox_session_budget_charges;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS created_by_key_id;
