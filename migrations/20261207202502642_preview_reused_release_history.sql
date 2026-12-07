-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS pr_preview_reused_releases (
    deployment_id uuid NOT NULL REFERENCES deployments(id) ON DELETE CASCADE,
    pr_head_sha text NOT NULL,
    PRIMARY KEY (deployment_id, pr_head_sha)
);

-- Preserve watches on the current heads at upgrade time as well as new pins.
INSERT INTO pr_preview_reused_releases (deployment_id, pr_head_sha)
SELECT latest.id, p.commit_sha
FROM pr_preview_sets p
CROSS JOIN LATERAL jsonb_each_text(p.member_pins) pin(app_id, build_sha)
JOIN LATERAL (
    SELECT id, status, deleted_at, scope, pr_number FROM deployments
    WHERE app_id = pin.app_id::uuid AND kind = 'preview' AND commit_sha = pin.build_sha
    ORDER BY created_at DESC, id DESC LIMIT 1
) latest ON latest.status = 'live' AND latest.deleted_at IS NULL
    AND latest.scope = 'default' AND latest.pr_number = p.pr_number
WHERE p.closed_at IS NULL AND p.member_pins_head = p.commit_sha
    AND p.member_app_ids @> ARRAY[pin.app_id]
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE pr_preview_reused_releases;
-- +goose StatementEnd
