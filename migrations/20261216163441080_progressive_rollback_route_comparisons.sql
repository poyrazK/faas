-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Keep per-route diagnostics outside the routing decision receipt.
ALTER TABLE deployment_rollback_operations
    ADD COLUMN progressive_route_comparisons jsonb DEFAULT '{}'::jsonb NOT NULL,
    ADD CONSTRAINT deployment_rollback_operations_route_comparisons_check
        CHECK (jsonb_typeof(progressive_route_comparisons) = 'object'
           AND octet_length(progressive_route_comparisons::text) <= 131072) NOT VALID;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE deployment_rollback_operations DROP COLUMN progressive_route_comparisons;
