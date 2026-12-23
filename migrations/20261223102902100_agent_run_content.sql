-- filename: 20261223102902100_agent_run_content.sql
-- migration-compat: expand

-- +goose Up
-- The new columns lock agent_versions and agent_run_timelines briefly;
-- constant defaults add them without rewriting either table.
SET LOCAL lock_timeout = '5s';

-- ADR-20261222121500 amendment 1: a version opts its runs into recorded
-- content. Off by default.
ALTER TABLE agent_versions ADD COLUMN IF NOT EXISTS record_content boolean NOT NULL DEFAULT false;
ALTER TABLE agent_run_timelines
    ADD COLUMN IF NOT EXISTS content_bytes bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS content_dropped bigint NOT NULL DEFAULT 0;
COMMENT ON COLUMN agent_run_timelines.content_dropped IS
    'ADR-20261222121500 amendment 1: events kept without their content because the run or the account reached its content limit.';

CREATE TABLE IF NOT EXISTS agent_run_event_contents (
    run_id           uuid NOT NULL,
    seq              bigint NOT NULL,
    input            text CHECK (octet_length(input) <= 32768),
    input_truncated  boolean NOT NULL DEFAULT false,
    output           text CHECK (octet_length(output) <= 32768),
    output_truncated boolean NOT NULL DEFAULT false,
    created_at       timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (run_id, seq),
    CONSTRAINT agent_run_event_contents_part_check CHECK (input IS NOT NULL OR output IS NOT NULL),
    CONSTRAINT agent_run_event_contents_event_fkey FOREIGN KEY (run_id, seq)
        REFERENCES agent_run_events (run_id, seq) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_run_event_contents_created_idx ON agent_run_event_contents (created_at);
COMMENT ON TABLE agent_run_event_contents IS
    'ADR-20261222121500 amendment 1: redacted content of a run''s events, only for versions with record_content.';

-- +goose StatementBegin
-- Appends one event as append_agent_run_event does, and keeps its content
-- when the run's version records content and the limits allow it. The version
-- is checked here, so no writer can record a run that did not opt in. p_max
-- bounds the timeline's events, p_run_bytes one run's content, and
-- p_day_bytes what the account's runs of the last day hold before a further
-- run starts recording. The timeline row stays locked, so a run's content
-- cannot pass its limit through concurrent calls.
CREATE OR REPLACE FUNCTION append_agent_run_event_content(p_run uuid, p_account uuid, p_type text, p_data jsonb, p_max bigint,
    p_input text, p_input_truncated boolean, p_output text, p_output_truncated boolean, p_run_bytes bigint, p_day_bytes bigint)
RETURNS bigint LANGUAGE plpgsql AS $$
DECLARE
    v_seq  bigint;
    v_used bigint;
    v_size bigint := coalesce(octet_length(p_input), 0) + coalesce(octet_length(p_output), 0);
BEGIN
    v_seq := append_agent_run_event(p_run, p_account, p_type, p_data, p_max);
    IF v_seq IS NULL OR v_size = 0 OR NOT EXISTS (
        SELECT 1 FROM agent_runs r JOIN agent_versions v ON v.agent_id = r.agent_id AND v.version = r.agent_version
         WHERE r.id = p_run AND r.account_id = p_account AND v.record_content) THEN
        RETURN v_seq;
    END IF;
    SELECT content_bytes INTO v_used FROM agent_run_timelines WHERE run_id = p_run;
    IF v_used + v_size > p_run_bytes OR (v_used = 0 AND p_day_bytes <= (
        SELECT coalesce(sum(t.content_bytes), 0) FROM agent_run_timelines t
         WHERE t.account_id = p_account AND t.created_at > now() - interval '1 day')) THEN
        UPDATE agent_run_timelines SET content_dropped = content_dropped + 1 WHERE run_id = p_run;
        RETURN v_seq;
    END IF;
    INSERT INTO agent_run_event_contents (run_id, seq, input, input_truncated, output, output_truncated)
    VALUES (p_run, v_seq, p_input, coalesce(p_input_truncated, false), p_output, coalesce(p_output_truncated, false));
    UPDATE agent_run_timelines SET content_bytes = content_bytes + v_size WHERE run_id = p_run;
    RETURN v_seq;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $grants$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'faas_runtime') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON agent_run_event_contents TO faas_runtime;
    END IF;
END
$grants$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION IF EXISTS append_agent_run_event_content(uuid, uuid, text, jsonb, bigint, text, boolean, text, boolean, bigint, bigint);
DROP TABLE IF EXISTS agent_run_event_contents;
ALTER TABLE agent_run_timelines DROP COLUMN IF EXISTS content_dropped, DROP COLUMN IF EXISTS content_bytes;
ALTER TABLE agent_versions DROP COLUMN IF EXISTS record_content;
