-- filename: 20261201193025200_data_api_embedding_reports.sql
-- migration-compat: expand
-- ADR-20261129170000: the embedding progress a Data API runtime last
-- reported from its embedding queue, so owners see queued and failed rows
-- without waking the API. Table names, models, counts and codes only.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS data_api_embedding_reports (
 app_id      uuid        PRIMARY KEY REFERENCES apps(id) ON DELETE CASCADE,
 reported_at timestamptz NOT NULL CHECK (isfinite(reported_at)),
 -- The API accepts a 16 KiB compact report; jsonb prints a space after
 -- every ':' and ',', so the stored text can be up to twice that.
 report      jsonb       NOT NULL CHECK (jsonb_typeof(report) = 'object' AND octet_length(report::text) <= 32768)
);
COMMENT ON TABLE data_api_embedding_reports IS
    'ADR-20261129170000 embedding progress last reported by each Data API runtime (counts and codes only).';
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='faas_runtime') THEN
  GRANT SELECT, INSERT, UPDATE, DELETE ON data_api_embedding_reports TO faas_runtime;
 END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS data_api_embedding_reports;
