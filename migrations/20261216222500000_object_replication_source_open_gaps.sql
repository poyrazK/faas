-- filename: 20261216222500000_object_replication_source_open_gaps.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE object_replication_source_audits
    ADD COLUMN IF NOT EXISTS open_gaps bigint NOT NULL DEFAULT 0 CHECK (open_gaps >= 0);

CREATE TABLE IF NOT EXISTS object_replication_source_open_gaps (
    policy_id uuid NOT NULL REFERENCES object_replication_policies(id) ON DELETE CASCADE,
    object_key text COLLATE "C" NOT NULL,
    audit_id uuid NOT NULL,
    source_version_id uuid NOT NULL,
    audit_started_at timestamptz NOT NULL,
    PRIMARY KEY (policy_id,object_key),
    FOREIGN KEY (audit_id,object_key) REFERENCES object_replication_source_audit_findings(audit_id,object_key)
);
CREATE INDEX IF NOT EXISTS object_replication_source_open_gaps_phase_idx
    ON object_replication_source_open_gaps (policy_id,audit_started_at);
CREATE INDEX IF NOT EXISTS object_replication_source_open_gaps_finding_idx
    ON object_replication_source_open_gaps (audit_id,object_key);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_replication_source_gaps(scan object_replication_source_audits)
RETURNS void LANGUAGE plpgsql AS $$
DECLARE
    lower_key text := coalesce(scan.start_after_key, CASE WHEN NOT scan.continued THEN '' END);
    backfill_completed_at timestamptz;
BEGIN
    SELECT b.completed_at INTO backfill_completed_at
    FROM object_replication_backfills b WHERE b.policy_id=scan.policy_id;

    -- Once a post-backfill audit publishes, only observations from that
    -- phase are eligible for the coverage alert.
    IF scan.started_at>=backfill_completed_at THEN
        DELETE FROM object_replication_source_open_gaps g
        WHERE g.policy_id=scan.policy_id AND g.audit_started_at<backfill_completed_at;
    END IF;

    -- A bounded segment can retire a finding only inside its observed
    -- range. Recorded deferred and unverified results leave it open.
    DELETE FROM object_replication_source_open_gaps g
    WHERE g.policy_id=scan.policy_id AND g.object_key>lower_key COLLATE "C"
      AND (scan.key_marker='' AND NOT scan.interrupted OR g.object_key<=scan.last_reviewed_key COLLATE "C")
      AND NOT EXISTS (
          SELECT 1 FROM object_replication_source_audit_findings f
          WHERE f.audit_id=scan.id AND f.object_key=g.object_key
      );

    INSERT INTO object_replication_source_open_gaps
        (policy_id,object_key,audit_id,source_version_id,audit_started_at)
    SELECT scan.policy_id,f.object_key,scan.id,f.source_version_id,scan.started_at
    FROM object_replication_source_audit_findings f
    WHERE f.audit_id=scan.id AND f.code='gap'
    ON CONFLICT (policy_id,object_key) DO UPDATE
    SET audit_id=excluded.audit_id,source_version_id=excluded.source_version_id,audit_started_at=excluded.audit_started_at;

END;
$$;
-- +goose StatementEnd

-- Seed the projection in scan order for policies with saved audit evidence.
-- +goose StatementBegin
DO $$
DECLARE
    scan object_replication_source_audits;
BEGIN
    DELETE FROM object_replication_source_open_gaps;
    FOR scan IN SELECT * FROM object_replication_source_audits
                WHERE completed_at IS NOT NULL ORDER BY policy_id,started_at,id LOOP
        PERFORM publish_replication_source_gaps(scan);
    END LOOP;

    -- Consumers only read the latest completed snapshot for a policy.
    WITH latest AS (
        SELECT DISTINCT ON (policy_id) policy_id,id
        FROM object_replication_source_audits WHERE completed_at IS NOT NULL
        ORDER BY policy_id,started_at DESC,id DESC
    ), totals AS (
        SELECT policy_id,count(*) AS gaps FROM object_replication_source_open_gaps GROUP BY policy_id
    )
    UPDATE object_replication_source_audits a
    SET open_gaps=coalesce(totals.gaps,0)
    FROM latest LEFT JOIN totals USING (policy_id)
    WHERE a.id=latest.id;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION checkpoint_replication_source_gaps() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM publish_replication_source_gaps(NEW);
    SELECT count(*) INTO NEW.open_gaps
    FROM object_replication_source_open_gaps g WHERE g.policy_id=NEW.policy_id;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

DROP TRIGGER IF EXISTS object_replication_source_publish_open_gaps ON object_replication_source_audits;
CREATE TRIGGER object_replication_source_publish_open_gaps
BEFORE UPDATE OF completed_at ON object_replication_source_audits
FOR EACH ROW WHEN (OLD.completed_at IS NULL AND NEW.completed_at IS NOT NULL)
EXECUTE FUNCTION checkpoint_replication_source_gaps();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER IF EXISTS object_replication_source_publish_open_gaps ON object_replication_source_audits;
DROP FUNCTION IF EXISTS checkpoint_replication_source_gaps();
DROP FUNCTION IF EXISTS publish_replication_source_gaps(object_replication_source_audits);
DROP TABLE IF EXISTS object_replication_source_open_gaps;
ALTER TABLE object_replication_source_audits DROP COLUMN IF EXISTS open_gaps;
