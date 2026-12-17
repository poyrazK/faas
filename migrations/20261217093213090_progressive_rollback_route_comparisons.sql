-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Keep per-route diagnostics outside the routing decision receipt.
ALTER TABLE deployment_rollback_operations
    ADD COLUMN IF NOT EXISTS progressive_route_comparisons jsonb DEFAULT '{}'::jsonb NOT NULL;

-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (
        SELECT FROM pg_constraint WHERE conrelid = 'deployment_rollback_operations'::regclass
          AND conname = 'deployment_rollback_operations_route_comparisons_check'
    ) THEN
        ALTER TABLE deployment_rollback_operations
            ADD CONSTRAINT deployment_rollback_operations_route_comparisons_check
        CHECK (jsonb_typeof(progressive_route_comparisons) = 'object'
           AND octet_length(progressive_route_comparisons::text) <= 131072) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE deployment_rollback_operations DROP COLUMN progressive_route_comparisons;
