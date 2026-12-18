-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Retain signed, account-bound reviews across clients. Deployment submission
-- receipts are still the sole authority for whether a build was accepted.
CREATE TABLE IF NOT EXISTS first_git_preview_reviews (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    attempt_id text NOT NULL CHECK (attempt_id ~ '^[0-9a-f]{32}$'),
    operation_id text NOT NULL CHECK (operation_id <> ''),
    expires_at timestamptz NOT NULL,
    -- Set before a deployment is submitted from the review. Submitted reviews
    -- are exempt from the per-account count trim so a staged review stays
    -- discoverable until it expires.
    submitted boolean NOT NULL DEFAULT false,
    PRIMARY KEY (account_id, attempt_id)
);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS first_git_preview_reviews;
