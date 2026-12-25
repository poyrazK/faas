-- filename: 20261225201742311_funnel_deployment_comparison_reviews.sql
-- migration-compat: expand
-- A saved funnel comparison names a release set activation's release or, from
-- ADR-20261225220000 on, the full-traffic interval of an ordinary deploy.
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE funnel_release_comparison_reviews
    ADD COLUMN IF NOT EXISTS change_id uuid,
    ALTER COLUMN release_id DROP NOT NULL;

ALTER TABLE funnel_release_comparison_reviews
    ADD CONSTRAINT funnel_release_comparison_reviews_subject_check
    CHECK (num_nonnulls(release_id, change_id) = 1) NOT VALID;

-- +goose Down
SET LOCAL lock_timeout = '5s';

DELETE FROM funnel_release_comparison_reviews WHERE release_id IS NULL;
ALTER TABLE funnel_release_comparison_reviews
    DROP CONSTRAINT IF EXISTS funnel_release_comparison_reviews_subject_check,
    DROP COLUMN IF EXISTS change_id,
    ALTER COLUMN release_id SET NOT NULL;
