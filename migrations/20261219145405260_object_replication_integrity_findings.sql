-- filename: 20261219145405260_object_replication_integrity_findings.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE object_replication_scrub_findings ADD COLUMN IF NOT EXISTS observed_at timestamptz;
ALTER TABLE object_replication_scrub_findings ALTER COLUMN observed_at SET DEFAULT now();

-- Project durable evidence instead of seeding a second copy of scrub history.
-- A repair and its verified head replacement commit together.
CREATE OR REPLACE VIEW object_replication_integrity_findings AS
WITH evidence AS (
    SELECT s.policy_id,f.object_key,f.target_version_id,
           min(coalesce(f.observed_at,s.started_at)) AS first_detected_at,
           max(coalesce(f.observed_at,s.started_at)) AS last_detected_at
    FROM object_replication_scrub_findings f
    JOIN object_replication_scrubs s ON s.id=f.scrub_id
    WHERE f.code='checksum_mismatch'
    GROUP BY s.policy_id,f.object_key,f.target_version_id
)
SELECT e.policy_id,e.object_key,e.target_version_id,e.first_detected_at,e.last_detected_at,
       CASE
           WHEN h.target_version_id=e.target_version_id AND h.target_etag IS NOT NULL THEN
               CASE r.state WHEN 'pending' THEN 'queued' WHEN 'blocked' THEN 'blocked' ELSE 'awaiting_repair' END
           WHEN r.state='completed' THEN 'repaired'
           ELSE 'superseded'
       END::text AS state,
       r.id AS repair_id,r.target_version_id AS replacement_version_id,
       CASE WHEN r.state='completed' THEN r.finished_at END AS repaired_at
FROM evidence e
LEFT JOIN object_replication_heads h ON h.policy_id=e.policy_id AND h.object_key=e.object_key
LEFT JOIN object_replication_repairs r ON r.policy_id=e.policy_id AND r.object_key=e.object_key
    AND r.missing_target_version_id=e.target_version_id;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP VIEW IF EXISTS object_replication_integrity_findings;
ALTER TABLE object_replication_scrub_findings DROP COLUMN IF EXISTS observed_at;
