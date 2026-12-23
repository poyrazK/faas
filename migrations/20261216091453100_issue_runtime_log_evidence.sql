-- migration-compat: expand
-- filename: 20261216091453100_issue_runtime_log_evidence.sql

-- ADR-20261215205834 slice 2: the last log lines before a runtime failure.
-- A runtime occurrence is recorded at once; apid then reads the instance's
-- archived lines on a second pass and attaches them here, or records that
-- none were archived. Lines are redacted and capped before they are stored,
-- appear only in occurrence detail, and go with their occurrence (the cascade)
-- under the plan's Issues retention. apid is the only writer.

-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS issue_runtime_log_evidence (
    app_id          uuid NOT NULL,
    deployment_id   uuid NOT NULL,
    event_id        uuid NOT NULL,
    account_id      uuid NOT NULL,
    instance_id     uuid NOT NULL,
    failed_at       timestamptz NOT NULL,
    status          text NOT NULL DEFAULT 'pending',
    lines           jsonb NOT NULL DEFAULT '[]'::jsonb,
    attempts        integer NOT NULL DEFAULT 0,
    next_attempt_at timestamptz NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (app_id, deployment_id, event_id),
    FOREIGN KEY (app_id, deployment_id, event_id)
        REFERENCES issue_events (app_id, deployment_id, event_id) ON DELETE CASCADE,
    CONSTRAINT issue_runtime_log_evidence_status_chk CHECK (status IN ('pending', 'attached', 'none')),
    CONSTRAINT issue_runtime_log_evidence_lines_chk CHECK (
        jsonb_typeof(lines) = 'array' AND jsonb_array_length(lines) <= 20 AND octet_length(lines::text) <= 65536),
    CONSTRAINT issue_runtime_log_evidence_attempts_chk CHECK (attempts >= 0)
);
CREATE INDEX IF NOT EXISTS issue_runtime_log_evidence_due_idx
  ON issue_runtime_log_evidence (next_attempt_at) WHERE status = 'pending';

COMMENT ON TABLE issue_runtime_log_evidence IS
  'Redacted last log lines of the instance behind a runtime failure occurrence (ADR-20261215205834).';

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS issue_runtime_log_evidence;
