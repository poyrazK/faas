-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS managed_postgres_rehearsal_pr_traffic_setup (
    app_id uuid NOT NULL,
    binding_id uuid NOT NULL,
    pr_number bigint NOT NULL,
    base_sha text NOT NULL,
    head_sha text NOT NULL,
    app_root text NOT NULL,
    setup jsonb NOT NULL,
    PRIMARY KEY (app_id, binding_id, pr_number),
    CONSTRAINT postgres_rehearsal_pr_traffic_setup_parent_fk
        FOREIGN KEY (app_id, binding_id, pr_number)
        REFERENCES managed_postgres_rehearsal_pull_requests (app_id, binding_id, pr_number) ON DELETE CASCADE
);

-- +goose Down
DROP TABLE IF EXISTS managed_postgres_rehearsal_pr_traffic_setup;
