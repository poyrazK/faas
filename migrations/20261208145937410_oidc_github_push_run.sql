-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE oidc_exchanged_tokens ADD COLUMN IF NOT EXISTS github_push jsonb;
-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'oidc_exchanged_tokens'::regclass
                   AND conname = 'oidc_exchanged_tokens_github_push_chk') THEN
        ALTER TABLE oidc_exchanged_tokens ADD CONSTRAINT oidc_exchanged_tokens_github_push_chk
            CHECK (jsonb_typeof(github_push) = 'object') NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SELECT 1;
