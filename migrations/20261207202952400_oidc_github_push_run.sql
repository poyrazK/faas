-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE oidc_exchanged_tokens ADD COLUMN github_push jsonb;
ALTER TABLE oidc_exchanged_tokens ADD CONSTRAINT oidc_exchanged_tokens_github_push_chk
    CHECK (jsonb_typeof(github_push) = 'object') NOT VALID;

-- +goose Down
SELECT 1;
