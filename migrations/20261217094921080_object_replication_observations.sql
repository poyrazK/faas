-- filename: 20261217094921080_object_replication_observations.sql
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

-- Existing buckets are part of the persisted histogram shape.
CREATE OR REPLACE FUNCTION object_replication_latency_bounds() RETURNS double precision[]
    LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
SELECT ARRAY[1,5,15,30,60,120,300,600,1800,3600,14400]::double precision[]
$$;

CREATE TABLE IF NOT EXISTS object_replication_observations (
    policy_id uuid NOT NULL REFERENCES object_replication_policies(id) ON DELETE CASCADE,
    operation text NOT NULL CHECK (operation IN ('put','multipart','delete_marker')),
    verified_count bigint NOT NULL CHECK (verified_count >= 0),
    verified_seconds double precision NOT NULL CHECK (verified_seconds >= 0),
    latency_buckets bigint[] NOT NULL CHECK (cardinality(latency_buckets) = cardinality(object_replication_latency_bounds())),
    recovery_attempts bigint NOT NULL CHECK (recovery_attempts >= 0),
    last_verified_at timestamptz,
    last_progress_at timestamptz,
    PRIMARY KEY (policy_id, operation)
);

CREATE OR REPLACE FUNCTION observe_object_replication_work() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    verified boolean := NEW.state='completed' AND NEW.state<>OLD.state;
    finished boolean := NEW.state IN ('completed','superseded') AND NEW.state<>OLD.state;
    recovering boolean := NEW.attempts>OLD.attempts AND NEW.state='pending'
        AND (OLD.upload_id IS NOT NULL OR OLD.multipart_checkpoint IS NOT NULL OR OLD.delete_receipt_id IS NOT NULL);
    elapsed double precision := CASE WHEN verified THEN GREATEST(0, extract(epoch FROM NEW.finished_at-NEW.enqueued_at)) ELSE 0 END;
BEGIN
    INSERT INTO object_replication_observations AS existing
        (policy_id,operation,verified_count,verified_seconds,latency_buckets,recovery_attempts,last_verified_at,last_progress_at)
    VALUES (NEW.policy_id,
        CASE WHEN NEW.source_etag IS NULL THEN 'delete_marker'
             WHEN NEW.multipart_checkpoint IS NOT NULL OR OLD.multipart_checkpoint IS NOT NULL THEN 'multipart'
             ELSE 'put' END,
        verified::int,elapsed,
        ARRAY(SELECT (verified AND elapsed<=bound)::int::bigint
              FROM unnest(object_replication_latency_bounds()) WITH ORDINALITY b(bound,idx)
              ORDER BY idx),
        recovering::int,
        CASE WHEN verified THEN NEW.finished_at END,
        CASE WHEN finished THEN NEW.finished_at END)
    ON CONFLICT (policy_id,operation) DO UPDATE
    SET verified_count=existing.verified_count+excluded.verified_count,
        verified_seconds=existing.verified_seconds+excluded.verified_seconds,
        latency_buckets=ARRAY(SELECT a+b
            FROM unnest(existing.latency_buckets,excluded.latency_buckets) WITH ORDINALITY buckets(a,b,idx)
            ORDER BY idx),
        recovery_attempts=existing.recovery_attempts+excluded.recovery_attempts,
        last_verified_at=greatest(existing.last_verified_at,excluded.last_verified_at),
        last_progress_at=greatest(existing.last_progress_at,excluded.last_progress_at);
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS object_replication_observe ON object_replication_work;
CREATE TRIGGER object_replication_observe AFTER UPDATE OF state,attempts ON object_replication_work
    FOR EACH ROW WHEN (
        (NEW.state IN ('completed','superseded') AND NEW.state<>OLD.state AND NEW.finished_at IS NOT NULL)
        OR (NEW.attempts>OLD.attempts AND NEW.state='pending'
            AND (OLD.upload_id IS NOT NULL OR OLD.multipart_checkpoint IS NOT NULL OR OLD.delete_receipt_id IS NOT NULL))
    )
    EXECUTE FUNCTION observe_object_replication_work();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TRIGGER object_replication_observe ON object_replication_work;
DROP FUNCTION observe_object_replication_work();
DROP TABLE object_replication_observations;
DROP FUNCTION object_replication_latency_bounds();
-- +goose StatementEnd
