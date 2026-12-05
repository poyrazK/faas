-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE release_performance_snapshots
    ADD COLUMN IF NOT EXISTS capture_source text NOT NULL DEFAULT 'manual'
        CHECK (capture_source IN ('manual', 'automatic_handoff')),
    ADD COLUMN IF NOT EXISTS evidence_status text NOT NULL DEFAULT 'available'
        CHECK (evidence_status IN ('available', 'insufficient_evidence'));

-- +goose Down
ALTER TABLE release_performance_snapshots DROP COLUMN evidence_status, DROP COLUMN capture_source;
