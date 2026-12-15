-- migration-compat: expand

-- +goose Up
ALTER TABLE pr_preview_fix_tracks
    ADD COLUMN IF NOT EXISTS publication_status text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS publication_next_attempt_at timestamptz;
-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'pr_preview_fix_tracks'::regclass
                   AND conname = 'pr_preview_fix_tracks_publication_status') THEN
        ALTER TABLE pr_preview_fix_tracks ADD CONSTRAINT pr_preview_fix_tracks_publication_status
                CHECK (publication_status IN ('', 'waiting_for_verification', 'recorded', 'verification_unavailable', 'superseded'));
    END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'pr_preview_fix_tracks'::regclass
                   AND conname = 'pr_preview_fix_tracks_publication_pending') THEN
        ALTER TABLE pr_preview_fix_tracks ADD CONSTRAINT pr_preview_fix_tracks_publication_pending
                CHECK ((publication_next_attempt_at IS NOT NULL) = (publication_status = 'waiting_for_verification'));
    END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX IF NOT EXISTS pr_preview_fix_tracks_publication_due
    ON pr_preview_fix_tracks (publication_next_attempt_at)
    WHERE publication_next_attempt_at IS NOT NULL AND fix_deployment_id IS NOT NULL;

-- +goose Down
DROP INDEX pr_preview_fix_tracks_publication_due;
ALTER TABLE pr_preview_fix_tracks
    DROP CONSTRAINT pr_preview_fix_tracks_publication_pending,
    DROP CONSTRAINT pr_preview_fix_tracks_publication_status,
    DROP COLUMN publication_next_attempt_at,
    DROP COLUMN publication_status;
