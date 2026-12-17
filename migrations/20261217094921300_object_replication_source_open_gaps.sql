-- filename: 20261217094921300_object_replication_source_open_gaps.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- A NULL tally marks completed audits whose policy has not been seeded.
ALTER TABLE public.object_replication_source_audits
    ADD COLUMN IF NOT EXISTS open_gaps bigint,
    ADD COLUMN IF NOT EXISTS alert_gaps bigint;

CREATE TABLE IF NOT EXISTS public.object_replication_source_open_gaps (
    policy_id uuid NOT NULL REFERENCES public.object_replication_policies(id) ON DELETE CASCADE,
    object_key text COLLATE "C" NOT NULL,
    audit_id uuid NOT NULL,
    source_version_id uuid NOT NULL,
    audit_started_at timestamptz NOT NULL,
    PRIMARY KEY (policy_id,object_key),
    FOREIGN KEY (audit_id,object_key) REFERENCES public.object_replication_source_audit_findings(audit_id,object_key)
);
CREATE INDEX IF NOT EXISTS object_replication_source_open_gaps_finding_idx
    ON public.object_replication_source_open_gaps (audit_id,object_key);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.publish_replication_source_gaps(scan public.object_replication_source_audits)
RETURNS void LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    lower_key text := coalesce(scan.start_after_key, CASE WHEN NOT scan.continued THEN '' END);
BEGIN
    -- A bounded segment can retire a finding only inside its observed
    -- range. Recorded deferred and unverified results leave it open.
    DELETE FROM public.object_replication_source_open_gaps g
    WHERE g.policy_id=scan.policy_id AND g.object_key>lower_key COLLATE "C"
      AND (scan.key_marker='' AND NOT scan.interrupted OR g.object_key<=scan.last_reviewed_key COLLATE "C")
      AND NOT EXISTS (
          SELECT 1 FROM public.object_replication_source_audit_findings f
          WHERE f.audit_id=scan.id AND f.object_key=g.object_key COLLATE "default"
      );

    INSERT INTO public.object_replication_source_open_gaps
        (policy_id,object_key,audit_id,source_version_id,audit_started_at)
    SELECT scan.policy_id,f.object_key,scan.id,f.source_version_id,scan.started_at
    FROM public.object_replication_source_audit_findings f
    WHERE f.audit_id=scan.id AND f.code='gap'
    ON CONFLICT (policy_id,object_key) DO UPDATE
    SET audit_id=excluded.audit_id,source_version_id=excluded.source_version_id,audit_started_at=excluded.audit_started_at;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.replication_source_gap_counts(policy uuid)
RETURNS TABLE(open_gaps bigint, alert_gaps bigint)
LANGUAGE sql STABLE SET search_path = pg_catalog, pg_temp AS $$
    SELECT count(*),count(*) FILTER (WHERE g.audit_started_at>=b.completed_at)
    FROM public.object_replication_source_open_gaps g
    LEFT JOIN public.object_replication_backfills b ON b.policy_id=g.policy_id
    WHERE g.policy_id=policy;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.initialize_replication_source_gaps(policy uuid)
RETURNS void LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    latest public.object_replication_source_audits;
    scan public.object_replication_source_audits;
BEGIN
    -- The batch migration and any audit closing during rollout serialize
    -- initialization of this policy. The lock lasts through publication.
    PERFORM pg_advisory_xact_lock(hashtextextended('replication-source-gaps:'||policy::text,0));

    SELECT a.* INTO latest FROM public.object_replication_source_audits a
    WHERE a.policy_id=policy AND a.completed_at IS NOT NULL
    ORDER BY a.started_at DESC,a.id DESC LIMIT 1;
    IF NOT FOUND OR latest.open_gaps IS NOT NULL THEN
        RETURN;
    END IF;

    FOR scan IN SELECT a.* FROM public.object_replication_source_audits a
                WHERE a.policy_id=policy AND a.completed_at IS NOT NULL
                ORDER BY a.started_at,a.id LOOP
        PERFORM public.publish_replication_source_gaps(scan);
    END LOOP;
    UPDATE public.object_replication_source_audits a
    SET open_gaps=counts.open_gaps,alert_gaps=counts.alert_gaps
    FROM public.replication_source_gap_counts(policy) counts
    WHERE a.id=latest.id;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.checkpoint_replication_source_gaps() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    PERFORM public.initialize_replication_source_gaps(NEW.policy_id);
    PERFORM public.publish_replication_source_gaps(NEW);
    SELECT counts.open_gaps,counts.alert_gaps INTO NEW.open_gaps,NEW.alert_gaps
    FROM public.replication_source_gap_counts(NEW.policy_id) counts;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

REVOKE EXECUTE ON FUNCTION public.publish_replication_source_gaps(public.object_replication_source_audits) FROM PUBLIC;
REVOKE EXECUTE ON FUNCTION public.replication_source_gap_counts(uuid) FROM PUBLIC;
REVOKE EXECUTE ON FUNCTION public.initialize_replication_source_gaps(uuid) FROM PUBLIC;
REVOKE EXECUTE ON FUNCTION public.checkpoint_replication_source_gaps() FROM PUBLIC;

DROP TRIGGER IF EXISTS object_replication_source_publish_open_gaps ON public.object_replication_source_audits;
CREATE TRIGGER object_replication_source_publish_open_gaps
BEFORE UPDATE OF completed_at ON public.object_replication_source_audits
FOR EACH ROW WHEN (OLD.completed_at IS NULL AND NEW.completed_at IS NOT NULL)
EXECUTE FUNCTION public.checkpoint_replication_source_gaps();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER IF EXISTS object_replication_source_publish_open_gaps ON public.object_replication_source_audits;
DROP FUNCTION IF EXISTS public.checkpoint_replication_source_gaps();
DROP FUNCTION IF EXISTS public.initialize_replication_source_gaps(uuid);
DROP FUNCTION IF EXISTS public.replication_source_gap_counts(uuid);
DROP FUNCTION IF EXISTS public.publish_replication_source_gaps(public.object_replication_source_audits);
DROP TABLE IF EXISTS public.object_replication_source_open_gaps;
ALTER TABLE public.object_replication_source_audits
    DROP COLUMN IF EXISTS alert_gaps,
    DROP COLUMN IF EXISTS open_gaps;
