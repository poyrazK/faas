-- filename: 20261219145405130_object_replication_repair_observations.sql
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS object_replication_repair_observations (
    policy_id uuid NOT NULL REFERENCES object_replication_policies(id) ON DELETE CASCADE,
    operation text NOT NULL CHECK (operation IN ('put','multipart')),
    verified_count bigint NOT NULL CHECK (verified_count >= 0),
    verified_seconds double precision NOT NULL CHECK (verified_seconds >= 0),
    latency_buckets bigint[] NOT NULL CHECK (cardinality(latency_buckets) = cardinality(object_replication_latency_bounds())),
    PRIMARY KEY (policy_id, operation)
);

CREATE OR REPLACE FUNCTION observe_object_replication_repair() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    elapsed double precision := greatest(0, extract(epoch FROM NEW.finished_at-NEW.enqueued_at));
BEGIN
    INSERT INTO object_replication_repair_observations AS existing
        (policy_id,operation,verified_count,verified_seconds,latency_buckets)
    VALUES (NEW.policy_id,
        CASE WHEN NEW.multipart_size_bytes IS NULL THEN 'put' ELSE 'multipart' END,
        1,elapsed,
        ARRAY(SELECT (elapsed<=bound)::int::bigint
              FROM unnest(object_replication_latency_bounds()) WITH ORDINALITY b(bound,idx)
              ORDER BY idx))
    ON CONFLICT (policy_id,operation) DO UPDATE
    SET verified_count=existing.verified_count+excluded.verified_count,
        verified_seconds=existing.verified_seconds+excluded.verified_seconds,
        latency_buckets=ARRAY(SELECT a+b
            FROM unnest(existing.latency_buckets,excluded.latency_buckets) WITH ORDINALITY buckets(a,b,idx)
            ORDER BY idx);
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS object_replication_repair_observe ON object_replication_repairs;
CREATE TRIGGER object_replication_repair_observe AFTER UPDATE OF state ON object_replication_repairs
    FOR EACH ROW WHEN (NEW.state='completed' AND NEW.state<>OLD.state AND NEW.finished_at IS NOT NULL)
    EXECUTE FUNCTION observe_object_replication_repair();
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER IF EXISTS object_replication_repair_observe ON object_replication_repairs;
DROP FUNCTION IF EXISTS observe_object_replication_repair();
DROP TABLE IF EXISTS object_replication_repair_observations;
