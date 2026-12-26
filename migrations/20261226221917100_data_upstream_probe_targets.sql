-- filename: 20261226221917100_data_upstream_probe_targets.sql
-- migration-compat: expand
-- ADR-20261226140000: a probe sample names the port it dialled, so one dead
-- port no longer fails every upstream on the same host. Rows written before
-- this have no port and match no upstream. Every reader looks samples up by
-- target and time, and the hourly purge by time. The probe loop now stamps
-- its last success on data_upstreams, so the change notification fires only
-- for the columns that describe the upstream.
-- migration-lint: allow index-build data_upstream_probes: the table is empty; the probe has never been on in production, and a partitioned parent cannot be indexed concurrently

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE data_upstream_probes ADD COLUMN IF NOT EXISTS port integer;
CREATE INDEX IF NOT EXISTS data_upstream_probes_target_idx
    ON data_upstream_probes (host_redacted_hash, port, sampled_at DESC);
CREATE INDEX IF NOT EXISTS data_upstream_probes_sampled_idx
    ON data_upstream_probes (sampled_at);

DROP TRIGGER IF EXISTS data_upstreams_notify_trg ON data_upstreams;
CREATE TRIGGER data_upstreams_notify_trg
    AFTER INSERT OR DELETE OR UPDATE OF scope, deployment_scope, kind, host, port, declared_region ON data_upstreams
    FOR EACH ROW EXECUTE FUNCTION data_upstreams_notify();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER IF EXISTS data_upstreams_notify_trg ON data_upstreams;
CREATE TRIGGER data_upstreams_notify_trg
    AFTER INSERT OR UPDATE OR DELETE ON data_upstreams
    FOR EACH ROW EXECUTE FUNCTION data_upstreams_notify();
DROP INDEX IF EXISTS data_upstream_probes_sampled_idx;
DROP INDEX IF EXISTS data_upstream_probes_target_idx;
ALTER TABLE data_upstream_probes DROP COLUMN IF EXISTS port;
