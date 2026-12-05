-- filename: 20261205135605000_deployment_layer_uploads.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- ADR-20261204195146: a developer deployment's app layer can be handed off
-- before the shared store holds it. A row names the node whose cache holds
-- the only copy while the upload runs (pending), or records that the copy is
-- gone (lost). No row means the shared store holds the layer.
CREATE TABLE IF NOT EXISTS deployment_layer_uploads (
    deployment_id uuid PRIMARY KEY REFERENCES deployments(id) ON DELETE CASCADE,
    -- A node can be removed while its row is pending; the row then reads as
    -- a layer no node can boot, so it is not a foreign key.
    node_id uuid NOT NULL,
    layer_key text NOT NULL CHECK (octet_length(layer_key) BETWEEN 1 AND 1024),
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'lost')),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE INDEX IF NOT EXISTS deployment_layer_uploads_pending_node_idx
    ON deployment_layer_uploads (node_id, created_at)
    WHERE state = 'pending';

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE deployment_layer_uploads;
