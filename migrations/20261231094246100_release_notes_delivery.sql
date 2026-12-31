-- filename: 20261231094246100_release_notes_delivery.sql
-- migration-compat: expand

-- ADR-20261229180000: send a release's notes to the app's channels and to
-- webhooks that ask for release.notes.ready.

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- An app whose notes are sent. enabled_at: releases that served before it are
-- not announced.
CREATE TABLE IF NOT EXISTS app_release_notes_delivery (
    app_id uuid PRIMARY KEY REFERENCES apps(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    channel_ids uuid[] NOT NULL DEFAULT '{}',
    updated_by text NOT NULL,
    enabled_at timestamp with time zone NOT NULL,
    updated_at timestamp with time zone NOT NULL,
    CONSTRAINT app_release_notes_delivery_channel_ids_check CHECK (cardinality(channel_ids) <= 5),
    CONSTRAINT app_release_notes_delivery_updated_by_check CHECK (length(updated_by) BETWEEN 1 AND 320)
);
CREATE INDEX IF NOT EXISTS app_release_notes_delivery_account_idx ON app_release_notes_delivery (account_id);

-- One row per announced release, so its notes are sent once.
CREATE TABLE IF NOT EXISTS release_notes_sends (
    deployment_id uuid PRIMARY KEY REFERENCES deployments(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    state text NOT NULL DEFAULT 'pending',
    attempts integer NOT NULL DEFAULT 0,
    next_attempt_at timestamp with time zone NOT NULL,
    created_at timestamp with time zone NOT NULL,
    finished_at timestamp with time zone,
    CONSTRAINT release_notes_sends_state_check CHECK (state IN ('pending', 'sent', 'skipped')),
    CONSTRAINT release_notes_sends_attempts_check CHECK (attempts >= 0),
    CONSTRAINT release_notes_sends_finished_check CHECK ((state = 'pending') = (finished_at IS NULL))
);
CREATE INDEX IF NOT EXISTS release_notes_sends_due_idx ON release_notes_sends (next_attempt_at) WHERE state = 'pending';
CREATE INDEX IF NOT EXISTS release_notes_sends_app_idx ON release_notes_sends (app_id, created_at DESC);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS release_notes_sends;
DROP TABLE IF EXISTS app_release_notes_delivery;
