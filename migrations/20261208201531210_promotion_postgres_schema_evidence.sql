-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS project_environment_promotion_schema_evidence (
    promotion_id uuid PRIMARY KEY REFERENCES project_environment_promotions(id) ON DELETE CASCADE,
    payload jsonb NOT NULL CHECK (jsonb_typeof(payload) = 'object')
);

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TABLE project_environment_promotion_schema_evidence;
