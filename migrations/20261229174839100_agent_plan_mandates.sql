-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- ADR-20261225143614 §2: a person lets one agent key move the account to a
-- higher plan, up to max_plan, without asking. No row means every upgrade
-- asks. apid is the only writer.
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS agent_plan_mandates (
    key_id     uuid PRIMARY KEY REFERENCES api_keys(id) ON DELETE CASCADE,
    max_plan   text NOT NULL CHECK (max_plan IN ('hobby', 'pro', 'scale')),
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    created_by uuid,
    CHECK (expires_at > created_at)
);
-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS agent_plan_mandates;
