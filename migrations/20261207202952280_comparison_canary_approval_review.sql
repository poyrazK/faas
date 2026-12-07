-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE agent_approval_requests
    ADD COLUMN IF NOT EXISTS comparison_advance jsonb;
-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_approval_requests'::regclass
                   AND conname = 'agent_approval_requests_comparison_advance_check') THEN
        ALTER TABLE agent_approval_requests ADD CONSTRAINT agent_approval_requests_comparison_advance_check
                CHECK (comparison_advance IS NULL OR (
                    category = 'production' AND method = 'POST' AND body_sha256 IS NOT NULL
                    AND path LIKE '/v1/deployments/%/canary/advance'
                    AND jsonb_typeof(comparison_advance) = 'object'
                    AND octet_length(comparison_advance::text) <= 2048
                )) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_approval_requests DROP COLUMN comparison_advance;
