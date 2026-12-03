-- filename: 20261203074819200_cache_saved_check_content_version.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE response_cache_saved_checks
ADD COLUMN expected_content_version text NOT NULL DEFAULT '',
ADD CONSTRAINT response_cache_saved_checks_expected_content_version_check
CHECK (
    octet_length(expected_content_version) <= 128
    AND expected_content_version COLLATE "C" !~ '[^!-~]'
    AND strpos(expected_content_version, ',') = 0
);

-- +goose Down
SET LOCAL lock_timeout = '5s';

ALTER TABLE response_cache_saved_checks
DROP COLUMN expected_content_version;
