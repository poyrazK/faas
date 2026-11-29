-- filename: 20261129123000000_object_lifecycle_protection_deferrals.sql
-- migration-compat: expand
-- +goose Up
CREATE TABLE object_lifecycle_protection_deferrals (
    deletion_id uuid PRIMARY KEY REFERENCES object_deletions(id) ON DELETE CASCADE,
    reason text NOT NULL,
    observed_at timestamptz NOT NULL,
    retain_until timestamptz,
    CONSTRAINT lifecycle_protection_deferral_evidence CHECK (
        isfinite(observed_at) AND (
            (reason IN ('legal_hold', 'event_hold') AND retain_until IS NULL)
            OR (reason = 'retention' AND retain_until IS NOT NULL AND isfinite(retain_until)
                AND retain_until >= observed_at)
        )
    )
);

-- +goose Down
DROP TABLE object_lifecycle_protection_deferrals;
