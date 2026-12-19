-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS saved_account_cohorts (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    environment_id uuid NOT NULL REFERENCES project_environments(id) ON DELETE CASCADE,
    name text NOT NULL CHECK (octet_length(name) BETWEEN 1 AND 128),
    source jsonb NOT NULL CHECK (jsonb_typeof(source) = 'object'),
    captured_at timestamptz NOT NULL,
    accounts integer NOT NULL CHECK (accounts > 0),
    UNIQUE (environment_id, name)
);

CREATE TABLE IF NOT EXISTS saved_account_cohort_members (
    cohort_id uuid NOT NULL REFERENCES saved_account_cohorts(id) ON DELETE CASCADE,
    customer_id uuid NOT NULL REFERENCES platform_tenants(id) ON DELETE CASCADE,
    PRIMARY KEY (cohort_id, customer_id)
);

CREATE INDEX IF NOT EXISTS saved_account_cohort_members_customer_idx ON saved_account_cohort_members (customer_id);

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TABLE IF EXISTS saved_account_cohort_members;
DROP TABLE IF EXISTS saved_account_cohorts;
