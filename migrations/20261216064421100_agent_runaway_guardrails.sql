-- migration-compat: expand
-- ADR-20261213183141: runaway guardrails for agent connections. Settings a
-- person gives one connection, the connection's failure-breaker pause, the
-- outbox that emails its person about a pause, and the keyless CI run token
-- that created a sandbox session.
--
-- New tables, and one new nullable column without a default on
-- sandbox_sessions, so the existing table is locked only briefly. The
-- previous release reads and writes none of it.
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- §2: the keyless CI run token (oidc_exchanged_tokens.id) that created the
-- session. No foreign key: run tokens are swept, and the session keeps the id.
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS created_by_run_token_id uuid;
COMMENT ON COLUMN sandbox_sessions.created_by_run_token_id IS
    'ADR-20261213183141 §2: the keyless CI run token that created the session; NULL otherwise. apid writes it at insert.';

-- §5: a connection's own caps; NULL keeps the plan default.
CREATE TABLE IF NOT EXISTS agent_connection_limits (
    key_id            uuid PRIMARY KEY REFERENCES api_keys(id) ON DELETE CASCADE,
    account_id        uuid NOT NULL,
    sandboxes         integer CHECK (sandboxes IS NULL OR (sandboxes >= 0 AND sandboxes <= 100000)),
    run_sandboxes     integer CHECK (run_sandboxes IS NULL OR (run_sandboxes >= 0 AND run_sandboxes <= 100000)),
    writes_per_minute integer CHECK (writes_per_minute IS NULL OR (writes_per_minute >= 1 AND writes_per_minute <= 100000)),
    updated_at        timestamptz NOT NULL DEFAULT now()
);
COMMENT ON TABLE agent_connection_limits IS
    'ADR-20261213183141 §5: caps a person set for one agent connection; apid is the only writer.';

-- §4: a connection whose writes kept failing; its writes are refused until
-- paused_until.
CREATE TABLE IF NOT EXISTS agent_connection_pauses (
    key_id       uuid PRIMARY KEY REFERENCES api_keys(id) ON DELETE CASCADE,
    account_id   uuid NOT NULL,
    paused_at    timestamptz NOT NULL DEFAULT now(),
    paused_until timestamptz NOT NULL,
    failures     integer NOT NULL CHECK (failures >= 1),
    last_method  text NOT NULL CHECK (last_method IN ('POST', 'PUT', 'PATCH', 'DELETE')),
    last_path    text NOT NULL CHECK (char_length(last_path) BETWEEN 1 AND 512),
    last_status  integer NOT NULL CHECK (last_status BETWEEN 400 AND 599),
    notified_at  timestamptz,
    CHECK (paused_until > paused_at)
);
COMMENT ON TABLE agent_connection_pauses IS
    'ADR-20261213183141 §4: the failure breaker''s pause of one agent connection; apid is the only writer.';

-- §4: one email to the connection's person per pause, at most once per
-- AgentFailureBreakerNotifyCooldown; meterd drains it.
CREATE TABLE IF NOT EXISTS agent_pause_notifications (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    key_id       uuid NOT NULL REFERENCES api_keys(id) ON DELETE CASCADE,
    account_id   uuid NOT NULL,
    agent_name   text NOT NULL CHECK (char_length(agent_name) <= 256),
    paused_until timestamptz NOT NULL,
    failures     integer NOT NULL CHECK (failures >= 1),
    last_method  text NOT NULL CHECK (last_method IN ('POST', 'PUT', 'PATCH', 'DELETE')),
    last_path    text NOT NULL CHECK (char_length(last_path) BETWEEN 1 AND 512),
    last_status  integer NOT NULL CHECK (last_status BETWEEN 400 AND 599),
    state        text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'sent', 'skipped', 'failed')),
    attempts     integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    available_at timestamptz NOT NULL DEFAULT now(),
    lease_until  timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS agent_pause_notifications_due_idx
    ON agent_pause_notifications (available_at) WHERE state = 'pending';
COMMENT ON TABLE agent_pause_notifications IS
    'ADR-20261213183141 §4: emails about agent connection pauses; apid inserts, meterd sends.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_pause_notifications;
DROP TABLE IF EXISTS agent_connection_pauses;
DROP TABLE IF EXISTS agent_connection_limits;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS created_by_run_token_id;
