-- filename: 20270101122137100_issue_browser_source_maps.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- ADR-20261230093736: source maps of the scripts a deployment serves. Releases
-- share a file when a script did not change.
CREATE TABLE IF NOT EXISTS issue_browser_source_map_files (
 app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
 map_sha256 text NOT NULL CHECK (map_sha256 ~ '^[0-9a-f]{64}$'),
 content bytea NOT NULL,
 size_bytes integer NOT NULL CHECK (size_bytes = octet_length(content)),
 PRIMARY KEY (app_id, map_sha256)
);
CREATE TABLE IF NOT EXISTS issue_browser_source_maps (
 app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
 deployment_id uuid NOT NULL,
 path text NOT NULL CHECK (path LIKE '/%' AND octet_length(path) <= 1024),
 bundle_sha256 text NOT NULL CHECK (bundle_sha256 ~ '^[0-9a-f]{64}$'),
 map_sha256 text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (app_id, deployment_id, path),
 CONSTRAINT issue_browser_source_maps_deployment_owner_fkey FOREIGN KEY (deployment_id, app_id) REFERENCES deployments(id, app_id) ON DELETE CASCADE,
 CONSTRAINT issue_browser_source_maps_file_fkey FOREIGN KEY (app_id, map_sha256) REFERENCES issue_browser_source_map_files(app_id, map_sha256)
);
CREATE INDEX IF NOT EXISTS issue_browser_source_maps_path_idx ON issue_browser_source_maps(app_id, path);
CREATE INDEX IF NOT EXISTS issue_browser_source_maps_file_idx ON issue_browser_source_maps(app_id, map_sha256);
CREATE INDEX IF NOT EXISTS issue_browser_source_maps_deployment_idx ON issue_browser_source_maps(deployment_id, app_id);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS issue_browser_source_maps;
DROP TABLE IF EXISTS issue_browser_source_map_files;
