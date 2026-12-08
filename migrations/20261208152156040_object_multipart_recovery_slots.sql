-- migration-compat: expand
-- Each backend has one expiring multipart recovery slot shared by apid replicas.
-- +goose Up
CREATE TABLE IF NOT EXISTS object_multipart_recovery_slots (
    backend_id text PRIMARY KEY CHECK (backend_id <> ''),
    lease_token text NOT NULL CHECK (octet_length(lease_token) BETWEEN 1 AND 128),
    lease_until timestamptz NOT NULL
);

-- +goose Down
DROP TABLE object_multipart_recovery_slots;
