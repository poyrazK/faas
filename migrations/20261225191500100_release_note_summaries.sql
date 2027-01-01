-- migration-compat: expand
-- One AI summary of a release's commits (ADR-20261225190000). apid inserts a
-- row; outboundd claims it, asks the model and writes the text.

-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS release_note_summaries (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    deployment_id uuid NOT NULL REFERENCES deployments(id) ON DELETE CASCADE,
    baseline_id uuid NOT NULL REFERENCES deployments(id) ON DELETE CASCADE,
    integration_id uuid NOT NULL,
    model text NOT NULL CHECK (octet_length(model) BETWEEN 1 AND 200),
    -- The commit subjects the model reads; emptied once the row is finished.
    facts text NOT NULL CHECK (octet_length(facts) <= 65536),
    status text NOT NULL DEFAULT 'writing' CHECK (status IN ('writing', 'ready', 'failed')),
    summary text NOT NULL DEFAULT '' CHECK (octet_length(summary) <= 8192),
    error_code text NOT NULL DEFAULT '' CHECK (octet_length(error_code) <= 100),
    claimed_until timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    CHECK ((status = 'writing') = (finished_at IS NULL)),
    CHECK ((status = 'ready') = (summary <> '')),
    CHECK ((status = 'failed') = (error_code <> ''))
);

CREATE UNIQUE INDEX IF NOT EXISTS release_note_summaries_writing_idx ON release_note_summaries (deployment_id, baseline_id) WHERE status = 'writing';
CREATE INDEX IF NOT EXISTS release_note_summaries_pair_idx ON release_note_summaries (deployment_id, baseline_id, created_at DESC);
CREATE INDEX IF NOT EXISTS release_note_summaries_baseline_idx ON release_note_summaries (baseline_id);
CREATE INDEX IF NOT EXISTS release_note_summaries_account_idx ON release_note_summaries (account_id, created_at);
CREATE INDEX IF NOT EXISTS release_note_summaries_queue_idx ON release_note_summaries (created_at) WHERE status = 'writing';

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS release_note_summaries;
