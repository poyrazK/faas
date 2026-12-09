-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS managed_postgres_rehearsal_pr_lock_risks (
    app_id uuid NOT NULL,
    binding_id uuid NOT NULL,
    pr_number bigint NOT NULL,
    base_sha text NOT NULL,
    head_sha text NOT NULL,
    app_root text NOT NULL,
    lock_risks jsonb NOT NULL CONSTRAINT postgres_rehearsal_pr_lock_risks_limit
        CHECK (CASE WHEN jsonb_typeof(lock_risks) = 'array' THEN jsonb_array_length(lock_risks) <= 50 ELSE false END),
    truncated boolean NOT NULL,
    PRIMARY KEY (app_id, binding_id, pr_number),
    CONSTRAINT postgres_rehearsal_pr_lock_risks_parent_fk
        FOREIGN KEY (app_id, binding_id, pr_number)
        REFERENCES managed_postgres_rehearsal_pull_requests (app_id, binding_id, pr_number) ON DELETE CASCADE
);

-- +goose Down
DROP TABLE IF EXISTS managed_postgres_rehearsal_pr_lock_risks;
