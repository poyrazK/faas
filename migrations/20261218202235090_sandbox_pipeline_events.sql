-- filename: 20261218202235090_sandbox_pipeline_events.sql
-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET lock_timeout = '5s';

-- Keep existing subscriptions and the account receiver filter limit.
-- +goose StatementBegin
DO $do$
DECLARE definition text;
DECLARE widened text;
BEGIN
    SELECT pg_get_constraintdef(oid) INTO STRICT definition FROM pg_constraint
    WHERE conrelid='app_webhooks'::regclass AND conname='app_webhooks_scope_chk';
    IF position('sandbox.pipeline.finished' IN definition) = 0 THEN
        widened := replace(definition, '''sandbox.recording.finished''::text',
            '''sandbox.recording.finished''::text, ''sandbox.pipeline.finished''::text, '
            || '''sandbox.pipeline.superseded''::text, ''sandbox.stage.retry_scheduled''::text, '
            || '''sandbox.pipeline.budget_exceeded''::text');
        IF widened = definition THEN
            RAISE EXCEPTION 'app_webhooks_scope_chk has an unexpected shape';
        END IF;
        ALTER TABLE app_webhooks DROP CONSTRAINT app_webhooks_scope_chk;
        EXECUTE 'ALTER TABLE app_webhooks ADD CONSTRAINT app_webhooks_scope_chk ' || widened || ' NOT VALID';
    END IF;
END;
$do$;
-- +goose StatementEnd

-- The retry row is unique per wait and attempt. A rolled back or replayed
-- scheduling decision cannot generate another notification.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_sandbox_pipeline_retry() RETURNS trigger
    LANGUAGE plpgsql AS $$
DECLARE owner_id uuid;
DECLARE application_id uuid;
DECLARE workflow text;
BEGIN
    SELECT p.account_id,p.app_id,p.workflow_name INTO owner_id,application_id,workflow
    FROM sandbox_pipeline_plans p JOIN apps a ON a.id=p.app_id AND a.account_id=p.account_id
    WHERE p.run_id=NEW.run_id;
    IF FOUND THEN
        PERFORM publish_sandbox_event(owner_id,'sandbox.stage.retry_scheduled',jsonb_build_object(
            'app_id',application_id,'workflow_name',workflow,'run_id',NEW.run_id,
            'generation',NEW.generation,'stage',NEW.step_name,'job_id',NEW.job_id,
            'attempt',NEW.attempt,'reason',NEW.reason,'retry_at',NEW.retry_at));
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER sandbox_pipeline_retry_event
AFTER INSERT ON sandbox_pipeline_retries
FOR EACH ROW EXECUTE FUNCTION publish_sandbox_pipeline_retry();

-- Run termination also covers cancellation, timeout and admission failures.
-- Failed preflight has no locked plan. Only inspect the typed sandbox step
-- result in that case. Never publish the workflow input, error or outputs.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_sandbox_pipeline_finished() RETURNS trigger
    LANGUAGE plpgsql AS $$
DECLARE
    owner_id uuid;
    stages jsonb;
    successor uuid;
    failed_stage text;
    category text;
    over_budget boolean;
    compute numeric;
    pending bigint;
    retries bigint;
    avoided numeric;
    payload jsonb;
BEGIN
    IF NEW.platform_tenant_id IS NOT NULL OR
       NEW.definition_snapshot #>> '{steps,0,sandbox,definition}' IS NULL THEN
        RETURN NULL;
    END IF;
    SELECT a.account_id,p.plan #> '{check,stages}',d.superseded_by INTO owner_id,stages,successor
    FROM apps a LEFT JOIN sandbox_pipeline_plans p ON p.run_id=NEW.id
    LEFT JOIN sandbox_pipeline_dispatch d ON d.run_id=p.run_id
    WHERE a.id=NEW.app_id AND (p.run_id IS NULL OR (p.account_id=a.account_id AND p.app_id=a.id));
    IF NOT FOUND THEN RETURN NULL; END IF;

    SELECT s.step_name,s.output #>> '{diagnostic,category}',
           s.output->>'error_code'='sandbox_pipeline_budget_exceeded'
    INTO failed_stage,category,over_budget FROM workflow_steps s
    WHERE s.run_id=NEW.id AND s.status IN ('failed','dead')
    ORDER BY s.finished_at DESC NULLS LAST,s.step_name LIMIT 1;

    SELECT coalesce(sum((u.usage->>'compute_mb_ms')::bigint),0),
           count(*) FILTER (WHERE NOT u.retry AND u.usage IS NULL),
           count(*) FILTER (WHERE u.retry)
    INTO compute,pending,retries FROM (
        SELECT a.usage,false AS retry FROM sandbox_pipeline_attempts a WHERE a.run_id=NEW.id
        UNION ALL
        SELECT y.usage,true FROM sandbox_pipeline_retries y WHERE y.run_id=NEW.id
    ) u;

    -- Match the insights upper bound. A joined stage has no owner charge.
    -- Never count partial work, or count a stage twice on manual resume.
    SELECT coalesce(sum((item->>'ram_mb')::bigint * (item->>'timeout_seconds')::bigint),0)
    INTO avoided FROM jsonb_array_elements(stages) item
    LEFT JOIN workflow_steps ws ON ws.run_id=NEW.id AND ws.step_name=item->>'name'
    WHERE NOT EXISTS (SELECT 1 FROM sandbox_pipeline_attempts a
                       WHERE a.run_id=NEW.id AND a.step_name=item->>'name')
      AND NOT EXISTS (SELECT 1 FROM sandbox_pipeline_retries y
                       WHERE y.run_id=NEW.id AND y.step_name=item->>'name' AND y.usage IS NOT NULL)
      AND (EXISTS (SELECT 1 FROM sandbox_pipeline_reuse x
                   WHERE x.run_id=NEW.id AND x.step_name=item->>'name' AND x.mode IN ('joined','reused')
                   AND (x.delivered OR EXISTS (SELECT 1 FROM workflow_events e
                         WHERE e.run_id=x.run_id AND e.event_name=x.event_name)))
           OR ((ws.status='skipped' OR (successor IS NOT NULL AND coalesce(ws.status,'pending')='pending'
                 AND item #>> '{decision,skip}' IS DISTINCT FROM 'true'))
               AND NOT EXISTS (SELECT 1 FROM sandbox_pipeline_reuse x
                               WHERE x.run_id=NEW.id AND x.step_name=item->>'name')));

    payload := jsonb_build_object(
        'app_id',NEW.app_id,'workflow_name',NEW.workflow_name,'run_id',NEW.id,
        'generation',NEW.resume_count,'status',NEW.status,'finished_at',NEW.finished_at,
        'cancelled',NEW.cancelled_at IS NOT NULL,'superseded_by',successor,
        'failed_stage',failed_stage,'budget_exceeded',coalesce(over_budget,false),
        'diagnostic_category',CASE WHEN category IN ('memory_pressure','timeout','checkout',
             'workspace','artifact_capture','infrastructure','command','missing_dependency',
             'setup','output','quality_gate','unknown') THEN category END,
        'infrastructure_retries',retries,'compute_mb_ms',compute,'pending_attempts',pending,
        'avoided_max_compute_mb_seconds',avoided);
    PERFORM publish_sandbox_event(owner_id,'sandbox.pipeline.finished',payload);
    IF successor IS NOT NULL THEN
        PERFORM publish_sandbox_event(owner_id,'sandbox.pipeline.superseded',payload);
    ELSIF over_budget THEN
        PERFORM publish_sandbox_event(owner_id,'sandbox.pipeline.budget_exceeded',payload);
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER sandbox_pipeline_finished_event
AFTER UPDATE OF status ON workflow_runs
FOR EACH ROW WHEN (OLD.status IN ('pending','running','awaiting_event')
    AND NEW.status IN ('succeeded','failed','dead'))
EXECUTE FUNCTION publish_sandbox_pipeline_finished();
RESET lock_timeout;

-- +goose Down
-- Preserve accepted filters and already queued deliveries across rollback.
SET lock_timeout = '5s';
DROP TRIGGER IF EXISTS sandbox_pipeline_finished_event ON workflow_runs;
DROP TRIGGER IF EXISTS sandbox_pipeline_retry_event ON sandbox_pipeline_retries;
DROP FUNCTION IF EXISTS publish_sandbox_pipeline_finished();
DROP FUNCTION IF EXISTS publish_sandbox_pipeline_retry();
RESET lock_timeout;
