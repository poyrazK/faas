-- migration-compat: expand

-- +goose Up
ALTER TABLE pr_preview_fix_tracks
    ADD COLUMN publication_status text NOT NULL DEFAULT '',
    ADD COLUMN publication_next_attempt_at timestamptz,
    ADD CONSTRAINT pr_preview_fix_tracks_publication_status
        CHECK (publication_status IN ('', 'waiting_for_verification', 'recorded', 'verification_unavailable', 'superseded')),
    ADD CONSTRAINT pr_preview_fix_tracks_publication_pending
        CHECK ((publication_next_attempt_at IS NOT NULL) = (publication_status = 'waiting_for_verification'));

CREATE INDEX pr_preview_fix_tracks_publication_due
    ON pr_preview_fix_tracks (publication_next_attempt_at)
    WHERE publication_next_attempt_at IS NOT NULL AND fix_deployment_id IS NOT NULL;

-- +goose Down
DROP INDEX pr_preview_fix_tracks_publication_due;
ALTER TABLE pr_preview_fix_tracks
    DROP CONSTRAINT pr_preview_fix_tracks_publication_pending,
    DROP CONSTRAINT pr_preview_fix_tracks_publication_status,
    DROP COLUMN publication_next_attempt_at,
    DROP COLUMN publication_status;
