-- filename: 20261228052600300_agent_run_caller_calls.sql
-- migration-compat: expand

-- +goose Up
-- New tables only; the foreign keys take a brief lock on agent_runs and
-- accounts.
SET LOCAL lock_timeout = '5s';

-- ADR-20261227160000 §2: a run's call of a tool the account's own code runs.
-- outboundd writes the call and takes the answer; apid writes the answer.
CREATE TABLE IF NOT EXISTS agent_run_caller_calls (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    run_id      uuid NOT NULL REFERENCES agent_runs(id) ON DELETE CASCADE,
    account_id  uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    tool        text NOT NULL CHECK (char_length(tool) BETWEEN 1 AND 64),
    arguments   text NOT NULL CHECK (octet_length(arguments) <= 65536),
    tainted     boolean NOT NULL DEFAULT false,
    answered    boolean NOT NULL DEFAULT false,
    created_at  timestamptz NOT NULL DEFAULT now(),
    expires_at  timestamptz NOT NULL,
    closed_at   timestamptz,
    CHECK (expires_at > created_at),
    CHECK (NOT answered OR closed_at IS NOT NULL)
);
CREATE INDEX IF NOT EXISTS agent_run_caller_calls_run_idx ON agent_run_caller_calls (run_id, created_at);
CREATE INDEX IF NOT EXISTS agent_run_caller_calls_waiting_idx ON agent_run_caller_calls (account_id, created_at) WHERE closed_at IS NULL;
COMMENT ON TABLE agent_run_caller_calls IS
    'ADR-20261227160000 §2: calls of tools the account''s own code runs, written by outboundd. arguments is untrusted agent text, kept only while the call waits.';

CREATE TABLE IF NOT EXISTS agent_run_caller_answers (
    call_id      uuid PRIMARY KEY REFERENCES agent_run_caller_calls(id) ON DELETE CASCADE,
    account_id   uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    content      text NOT NULL CHECK (octet_length(content) <= 262144),
    is_error     boolean NOT NULL DEFAULT false,
    answered_at  timestamptz NOT NULL DEFAULT now()
);
COMMENT ON TABLE agent_run_caller_answers IS
    'ADR-20261227160000 §2: the answer to a waiting call, written once by apid and removed when outboundd takes it.';

-- What a call held goes when it closes or is erased, whoever does it: its
-- answer, and the arguments in the webhook's stored payload and in the copy
-- that a dead delivery leaves. Deliveries come first, so one that dies
-- meanwhile has its copy when the second statement looks.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION agent_run_caller_call_forget() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' AND NEW.closed_at IS NULL THEN
        RETURN NULL;
    END IF;
    DELETE FROM agent_run_caller_answers WHERE call_id = OLD.id;
    UPDATE app_webhook_deliveries
       SET payload = (payload - 'arguments') || '{"arguments_omitted": true}'::jsonb
     WHERE source_event_id = OLD.id AND payload ? 'arguments';
    UPDATE dead_letter_events e
       SET event_payload = (e.event_payload - 'arguments') || '{"arguments_omitted": true}'::jsonb
      FROM app_webhook_deliveries d
     WHERE d.source_event_id = OLD.id AND e.source = 'webhook_delivery' AND e.source_id = d.id
       AND e.event_payload ? 'arguments';
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
DROP TRIGGER IF EXISTS agent_run_caller_call_forget ON agent_run_caller_calls;
CREATE TRIGGER agent_run_caller_call_forget AFTER UPDATE OF closed_at OR DELETE ON agent_run_caller_calls
    FOR EACH ROW EXECUTE FUNCTION agent_run_caller_call_forget();

-- +goose Down
DROP TABLE IF EXISTS agent_run_caller_answers;
DROP TABLE IF EXISTS agent_run_caller_calls;
DROP FUNCTION IF EXISTS agent_run_caller_call_forget();
