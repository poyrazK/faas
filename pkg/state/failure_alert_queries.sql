-- name: CountAppBootFailures :one
-- The boot_failures alert metric: the app's failed VM boots in a window.
-- record_runtime_failed (schedd could not publish runtime state) is a
-- platform cause and mirror-mode boots belong to a candidate deployment, not
-- the live app, so neither counts. events_boot_failed_app_at_idx keys the
-- scan by app so a fleet-wide incident does not widen it.
SELECT count(*)::bigint AS total
  FROM events
 WHERE kind = 'wake.boot_failed'
   AND data->>'app_id' = sqlc.arg(app_id)::text
   AND at >= sqlc.arg(since)::timestamptz
   AND at <= sqlc.arg(until)::timestamptz
   AND data->>'reason' = 'vmm_boot_failed'
   AND NOT (data ? 'mirror');

-- name: CountAccountFailedJobRuns :one
-- The job_failures alert metric: the account's job runs that finished failed
-- or dead-lettered in a window, through job_runs_failed_finished_idx. A
-- job_name narrows it to the account's jobs of that name (ADR-045
-- amendment 1).
SELECT count(*)::bigint AS total
  FROM job_runs r
 WHERE r.account_id = sqlc.arg(account_id)::uuid
   AND r.aggregate_status IN ('failed', 'dead_letter')
   AND r.finished_at >= sqlc.arg(since)::timestamptz
   AND r.finished_at <= sqlc.arg(until)::timestamptz
   AND (sqlc.narg(job_name)::text IS NULL OR r.job_id IN (
        SELECT j.id FROM jobs j WHERE j.account_id = sqlc.arg(account_id)::uuid AND j.name = sqlc.narg(job_name)::text AND j.status <> 'deleted'));

-- name: ListAccountFailedJobRuns :many
-- The newest failed runs a firing job_failures rule counted, for the
-- notification (ADR-045 amendment 1): job name, run, failed task count and
-- the first failed task's error. A job filter matches only the live job of
-- that name; the name is unique only among live jobs.
SELECT r.id, j.name AS job_name, r.aggregate_status, r.tasks, r.tasks_failed, r.dead_letter_count,
       r.finished_at::timestamptz AS finished_at,
       coalesce((SELECT coalesce(t.error_message, t.error_class, '') FROM job_tasks t
                  WHERE t.run_id = r.id AND t.status <> 'succeeded' AND (t.error_message IS NOT NULL OR t.error_class IS NOT NULL)
                  ORDER BY t.task_index LIMIT 1), '')::text AS first_error
  FROM job_runs r
  JOIN jobs j ON j.id = r.job_id
 WHERE r.account_id = sqlc.arg(account_id)::uuid
   AND r.aggregate_status IN ('failed', 'dead_letter')
   AND r.finished_at >= sqlc.arg(since)::timestamptz
   AND r.finished_at <= sqlc.arg(until)::timestamptz
   AND (sqlc.narg(job_name)::text IS NULL OR (j.name = sqlc.narg(job_name)::text AND j.status <> 'deleted'))
 ORDER BY r.finished_at DESC, r.id
 LIMIT sqlc.arg(row_limit)::integer;

-- name: ListAppBootFailures :many
-- The newest failed boots a firing boot_failures rule counted, for the
-- notification (ADR-045 amendment 1).
SELECT at,
       coalesce(data->>'deployment_id', '')::text AS deployment_id,
       coalesce(data->>'node_id', '')::text AS node_id,
       coalesce(data->>'method', '')::text AS method
  FROM events
 WHERE kind = 'wake.boot_failed'
   AND data->>'app_id' = sqlc.arg(app_id)::text
   AND data->>'reason' = 'vmm_boot_failed'
   AND NOT (data ? 'mirror')
   AND at >= sqlc.arg(since)::timestamptz
   AND at <= sqlc.arg(until)::timestamptz
 ORDER BY at DESC, id DESC
 LIMIT sqlc.arg(row_limit)::integer;

-- name: CountFailedCronInvocations :one
-- A failed_invocations rule narrowed to one cron (ADR-045 amendment 1):
-- that cron's failed and dead-lettered invocations in production, or in the
-- rule's stage when environment_id is set. A replay of a cron run keeps
-- its cron_id and counts (ADR-20261026201726 amendment 2026-12-10).
SELECT count(*)::bigint FROM invocations
 WHERE account_id = sqlc.arg(account_id)::uuid AND app_id = sqlc.arg(app_id)::uuid
   AND cron_id = sqlc.arg(cron_id)::uuid AND source IN ('cron', 'replay')
   AND state IN ('failed', 'dead_letter')
   AND environment_id IS NOT DISTINCT FROM sqlc.narg(environment_id)::uuid
   AND coalesce(completed_at, created_at) >= sqlc.arg(since)::timestamptz;

-- name: ListFailedInvocations :many
-- The newest failed invocations a firing failed_invocations rule counted, for
-- the notification (ADR-045 amendment 1), in production or the rule's stage
-- like the count. Without a source it lists the sources the any count sums.
SELECT id, source, path, cron_id, attempts, coalesce(last_error, '')::text AS last_error,
       coalesce(completed_at, created_at)::timestamptz AS failed_at
  FROM invocations
 WHERE account_id = sqlc.arg(account_id)::uuid AND app_id = sqlc.arg(app_id)::uuid
   AND state IN ('failed', 'dead_letter')
   AND environment_id IS NOT DISTINCT FROM sqlc.narg(environment_id)::uuid
   AND (sqlc.narg(source)::text IS NULL AND source IN ('async_invoke', 'queue', 'delayed_task', 'cron', 'inbound_webhook')
        OR source = sqlc.narg(source)::text)
   AND (sqlc.narg(cron_id)::uuid IS NULL OR cron_id = sqlc.narg(cron_id)::uuid)
   AND coalesce(completed_at, created_at) >= sqlc.arg(since)::timestamptz
 ORDER BY coalesce(completed_at, created_at) DESC, id
 LIMIT sqlc.arg(row_limit)::integer;

-- name: ReadDeploymentBootEvidence :one
-- ADR-605 amendment 2: a boot_failures rollback judges a completed release on
-- its own boots in [window_start, window_end]. A failed VM boot (not
-- mirror-mode, not schedd's own runtime-state failure) counts only when the
-- same node completed a boot of another deployment in the window, so a node
-- fault, a fleet-wide incident or an app pinned to a broken node never reads
-- as the release failing. successes counts the release's completed boots and
-- restores. The post-deploy window is at most an hour, which bounds both
-- scans; events_boot_failed_app_at_idx and events_kind_at_idx serve them.
SELECT
  (SELECT count(*)
     FROM events f
    WHERE f.kind = 'wake.boot_failed'
      AND f.data->>'app_id' = sqlc.arg(app_id)::text
      AND f.data->>'deployment_id' = sqlc.arg(deployment_id)::text
      AND f.data->>'reason' = 'vmm_boot_failed'
      AND NOT (f.data ? 'mirror')
      AND f.at >= sqlc.arg(window_start)::timestamptz
      AND f.at <= sqlc.arg(window_end)::timestamptz
      AND EXISTS (
        SELECT 1 FROM events c
         WHERE c.kind = 'wake.boot_completed'
           AND c.at >= sqlc.arg(window_start)::timestamptz
           AND c.at <= sqlc.arg(window_end)::timestamptz
           AND c.data->>'node_id' = f.data->>'node_id'
           AND c.data->>'deployment_id' IS DISTINCT FROM sqlc.arg(deployment_id)::text))::bigint AS failures,
  (SELECT count(*)
     FROM events s
    WHERE s.kind = 'wake.boot_completed'
      AND s.data->>'app_id' = sqlc.arg(app_id)::text
      AND s.data->>'deployment_id' = sqlc.arg(deployment_id)::text
      AND s.at >= sqlc.arg(window_start)::timestamptz
      AND s.at <= sqlc.arg(window_end)::timestamptz)::bigint AS successes;

-- name: ListAppCronLastSuccesses :many
-- The cron_missed_runs alert metric (ADR-045 amendment 2): each cron of the
-- app with the scheduled time of its newest successful run, HTTP
-- (invocations) or command (app_tasks). Each lookup walks the cron's own
-- runs newest first through invocations_cron_idx / app_tasks_cron_runs_idx
-- and stops at the first success.
SELECT c.id::text AS cron_id,
       (SELECT coalesce(i.due_at, i.created_at) FROM invocations i
         WHERE i.cron_id = c.id AND i.source = 'cron' AND i.state = 'completed'
         ORDER BY i.created_at DESC LIMIT 1)::timestamptz AS http_success_at,
       (SELECT coalesce(t.scheduled_for, t.created_at) FROM app_tasks t
         WHERE t.cron_id = c.id AND t.status = 'succeeded'
         ORDER BY t.created_at DESC LIMIT 1)::timestamptz AS task_success_at
  FROM crons c
 WHERE c.app_id = sqlc.arg(app_id)::uuid;

-- name: CountAgentRunFailures :one
-- The agent_run_failures alert metric (ADR-20261225110748): hosted agent runs
-- that failed, timed out or ran out of memory in a window, whatever started
-- them; dev and test runs do not count, nor do the members of a fan-out
-- (ADR-20261224162000), whose own run counts. An app rule counts the agents the
-- app declares and the account's agents that no app declares. The latter are
-- left out of an organization's app, whose rules its members read: they are
-- the creator's own.
SELECT count(*)::bigint AS total
  FROM agents g
  JOIN agent_runs r ON r.agent_id = g.id
 WHERE g.account_id = sqlc.arg(account_id)::uuid AND g.state = 'active'
   AND (g.app_id = sqlc.arg(app_id)::uuid OR (g.app_id IS NULL AND NOT EXISTS (
        SELECT 1 FROM apps a JOIN orgs o ON o.id = a.org_id WHERE a.id = sqlc.arg(app_id)::uuid AND NOT o.personal_org)))
   AND (sqlc.narg(agent_name)::text IS NULL OR g.name = sqlc.narg(agent_name)::text)
   AND r.state IN ('failed', 'timed_out', 'out_of_memory') AND r.trigger NOT IN ('dev', 'test')
   AND NOT EXISTS (SELECT 1 FROM agent_run_fanout_members m WHERE m.run_id = r.id)
   AND r.finished_at >= sqlc.arg(since)::timestamptz AND r.finished_at <= sqlc.arg(until)::timestamptz;

-- name: ListAgentRunFailures :many
-- The newest failed runs a firing agent_run_failures rule counted, for the
-- notification.
SELECT r.id, g.name AS agent_name, r.trigger, r.state, coalesce(r.outcome_code, '')::text AS outcome_code,
       coalesce(r.outcome_message, '')::text AS outcome_message, r.finished_at::timestamptz AS finished_at
  FROM agents g
  JOIN agent_runs r ON r.agent_id = g.id
 WHERE g.account_id = sqlc.arg(account_id)::uuid AND g.state = 'active'
   AND (g.app_id = sqlc.arg(app_id)::uuid OR (g.app_id IS NULL AND NOT EXISTS (
        SELECT 1 FROM apps a JOIN orgs o ON o.id = a.org_id WHERE a.id = sqlc.arg(app_id)::uuid AND NOT o.personal_org)))
   AND (sqlc.narg(agent_name)::text IS NULL OR g.name = sqlc.narg(agent_name)::text)
   AND r.state IN ('failed', 'timed_out', 'out_of_memory') AND r.trigger NOT IN ('dev', 'test')
   AND NOT EXISTS (SELECT 1 FROM agent_run_fanout_members m WHERE m.run_id = r.id)
   AND r.finished_at >= sqlc.arg(since)::timestamptz AND r.finished_at <= sqlc.arg(until)::timestamptz
 ORDER BY r.finished_at DESC, r.id
 LIMIT sqlc.arg(row_limit)::integer;

-- name: CountAgentRunLoops :one
-- The agent_run_loops alert metric (ADR-20261222121500 amendment 5): hosted
-- agent runs first seen repeating the same tool calls in a window. It counts
-- the agents agent_run_failures counts, and no dev or test runs. A member of a
-- fan-out counts too: it is the run that loops.
SELECT count(DISTINCT l.run_id)::bigint AS total
  FROM agent_run_loops l
  JOIN agent_runs r ON r.id = l.run_id
  JOIN agents g ON g.id = r.agent_id
 WHERE g.account_id = sqlc.arg(account_id)::uuid AND g.state = 'active'
   AND (g.app_id = sqlc.arg(app_id)::uuid OR (g.app_id IS NULL AND NOT EXISTS (
        SELECT 1 FROM apps a JOIN orgs o ON o.id = a.org_id WHERE a.id = sqlc.arg(app_id)::uuid AND NOT o.personal_org)))
   AND (sqlc.narg(agent_name)::text IS NULL OR g.name = sqlc.narg(agent_name)::text)
   AND l.account_id = sqlc.arg(account_id)::uuid AND r.trigger NOT IN ('dev', 'test')
   AND l.first_at >= sqlc.arg(since)::timestamptz AND l.first_at <= sqlc.arg(until)::timestamptz;

-- name: ListAgentRunLoops :many
-- The newest loops a firing agent_run_loops rule counted, for the
-- notification.
SELECT r.id, g.name AS agent_name, l.tool, l.repeats, l.calls, (l.stopped_at IS NOT NULL)::boolean AS stopped, l.first_at
  FROM agent_run_loops l
  JOIN agent_runs r ON r.id = l.run_id
  JOIN agents g ON g.id = r.agent_id
 WHERE g.account_id = sqlc.arg(account_id)::uuid AND g.state = 'active'
   AND (g.app_id = sqlc.arg(app_id)::uuid OR (g.app_id IS NULL AND NOT EXISTS (
        SELECT 1 FROM apps a JOIN orgs o ON o.id = a.org_id WHERE a.id = sqlc.arg(app_id)::uuid AND NOT o.personal_org)))
   AND (sqlc.narg(agent_name)::text IS NULL OR g.name = sqlc.narg(agent_name)::text)
   AND l.account_id = sqlc.arg(account_id)::uuid AND r.trigger NOT IN ('dev', 'test')
   AND l.first_at >= sqlc.arg(since)::timestamptz AND l.first_at <= sqlc.arg(until)::timestamptz
 ORDER BY l.first_at DESC, r.id, l.tool
 LIMIT sqlc.arg(row_limit)::integer;

-- name: AgentRunSpend :many
-- The agent_run_spend_usd alert metric (ADR-20261222121500 amendment 5): the
-- model spend of the runs whose spend last changed in a window, the dearest
-- runs first, with the total of all of them on each row. Every run counts,
-- dev and test runs too: they cost the same.
SELECT r.id, g.name AS agent_name, r.trigger, s.spent_millicents, (sum(s.spent_millicents) OVER ())::bigint AS total_millicents
  FROM agents g
  JOIN agent_runs r ON r.agent_id = g.id AND r.account_id = g.account_id
  JOIN agent_run_ai_spend s ON s.run_id = r.id
 WHERE g.account_id = sqlc.arg(account_id)::uuid AND g.state = 'active'
   AND (g.app_id = sqlc.arg(app_id)::uuid OR (g.app_id IS NULL AND NOT EXISTS (
        SELECT 1 FROM apps a JOIN orgs o ON o.id = a.org_id WHERE a.id = sqlc.arg(app_id)::uuid AND NOT o.personal_org)))
   AND (sqlc.narg(agent_name)::text IS NULL OR g.name = sqlc.narg(agent_name)::text)
   AND r.queued_at <= sqlc.arg(until)::timestamptz AND (r.finished_at IS NULL OR r.finished_at >= sqlc.arg(since)::timestamptz)
   AND s.spent_millicents > 0 AND s.updated_at >= sqlc.arg(since)::timestamptz AND s.updated_at <= sqlc.arg(until)::timestamptz
 ORDER BY s.spent_millicents DESC, r.id
 LIMIT sqlc.arg(row_limit)::integer;

-- name: AgentRunScoreAverage :many
-- The agent_run_score_avg alert metric (ADR-20261222121500 amendment 8): the
-- runs scored in a window, the lowest first, with how many there are and their
-- average on each row. A run with several scores counts once, with their
-- average. It reads the agents agent_run_failures reads, and no dev or test
-- runs.
WITH scored AS (
  SELECT r.id, g.name AS agent_name, avg(s.value)::double precision AS value
    FROM agent_run_scores s
    JOIN agent_runs r ON r.id = s.run_id
    JOIN agents g ON g.id = r.agent_id
   WHERE g.account_id = sqlc.arg(account_id)::uuid AND g.state = 'active'
     AND (g.app_id = sqlc.arg(app_id)::uuid OR (g.app_id IS NULL AND NOT EXISTS (
          SELECT 1 FROM apps a JOIN orgs o ON o.id = a.org_id WHERE a.id = sqlc.arg(app_id)::uuid AND NOT o.personal_org)))
     AND (sqlc.narg(agent_name)::text IS NULL OR g.name = sqlc.narg(agent_name)::text)
     AND s.account_id = sqlc.arg(account_id)::uuid AND r.trigger NOT IN ('dev', 'test')
     AND (sqlc.narg(score_name)::text IS NULL OR s.name = sqlc.narg(score_name)::text)
     AND s.updated_at >= sqlc.arg(since)::timestamptz AND s.updated_at <= sqlc.arg(until)::timestamptz
   GROUP BY r.id, g.name)
SELECT id, agent_name, value, (count(*) OVER ())::bigint AS runs, (avg(value) OVER ())::double precision AS average
  FROM scored
 ORDER BY value, id
 LIMIT sqlc.arg(row_limit)::integer;

-- name: AlertAgentTarget :one
-- Whether a rule's agent filter names an active agent the rule can watch, and
-- whether that agent is the app's own: only those have schedules.
SELECT (g.app_id IS NOT NULL)::boolean AS declared
  FROM agents g
 WHERE g.account_id = sqlc.arg(account_id)::uuid AND g.state = 'active' AND g.name = sqlc.arg(agent_name)::text
   AND (g.app_id = sqlc.arg(app_id)::uuid OR (g.app_id IS NULL AND NOT EXISTS (
        SELECT 1 FROM apps a JOIN orgs o ON o.id = a.org_id WHERE a.id = sqlc.arg(app_id)::uuid AND NOT o.personal_org)));

-- name: ListAgentSchedules :many
-- Every schedule of an app's agents, or of all agents, with what tells
-- whether it works: when it took its times, its newest successful run, how
-- its newest finished run ended and its runs still going
-- (ADR-20261225110748). A schedule the live release no longer declares is
-- left out; without a live release every schedule stays, because the app has
-- stopped running it. A run of a workflow someone cancelled is neither a
-- success nor a failure.
SELECT g.id AS agent_id, g.name AS agent_name, g.account_id, a.id AS app_id, a.slug AS app_slug,
       coalesce(a.org_id::text, '')::text AS org_id, c.workflow_name,
       coalesce(c.trigger_snapshot->>'schedule', '')::text AS schedule,
       coalesce(c.trigger_snapshot->>'timezone', '')::text AS timezone,
       c.schedule_since, c.status, c.scheduled_for,
       -- A run may take its timeout, and its required outcome checks as long
       -- as the slowest one is given (ADR-20261225110748).
       (coalesce(v.timeout_sec, 0) + coalesce((SELECT max((o.definition->>'within_sec')::integer)
          FROM jsonb_array_elements(v.outcome_checks) o(definition)
         WHERE NOT coalesce((o.definition->>'advisory')::boolean, false)), 0))::integer AS timeout_sec,
       (d.id IS NOT NULL)::boolean AS released, a.maintenance_mode, ac.plan::text AS plan,
       won.created_at::timestamptz AS succeeded_run_at, won.finished_at::timestamptz AS succeeded_at,
       coalesce(ended.id::text, '')::text AS ended_workflow_run_id,
       coalesce(ended.status <> 'succeeded', false)::boolean AS ended_unsuccessful, ended.finished_at::timestamptz AS ended_at,
       coalesce(failure.id::text, '')::text AS failed_run_id, coalesce(failure.state, '')::text AS failed_run_state,
       coalesce(failure.outcome_code, '')::text AS failed_run_code,
       ARRAY(SELECT w.created_at FROM workflow_runs w
              WHERE w.app_id = a.id AND w.workflow_name = c.workflow_name
                AND w.status IN ('pending', 'running', 'awaiting_event')
              ORDER BY w.created_at DESC LIMIT 100)::timestamptz[] AS active_run_times
  FROM agents g
  JOIN apps a ON a.id = g.app_id AND a.account_id = g.account_id AND a.status <> 'deleted'
   AND coalesce(a.preview_of_slug, '') = '' AND NOT a.platform_tenant_required
  JOIN app_resource_accounts ac ON ac.app_id = a.id
  JOIN workflow_schedule_cursors c ON c.app_id = a.id
   AND starts_with(c.workflow_name, sqlc.arg(agent_prefix)::text || g.name || '.')
  LEFT JOIN deployments d ON d.id = app_released_deployment(a.id, 'default')
  LEFT JOIN deployments fired ON fired.id = c.deployment_id
  LEFT JOIN agent_versions v ON v.agent_id = g.id
   AND v.version = CASE WHEN d.id IS NOT NULL THEN d.agents->>g.name ELSE fired.agents->>g.name END::integer
  LEFT JOIN LATERAL (
      SELECT w.created_at, w.finished_at FROM workflow_runs w
       WHERE w.app_id = a.id AND w.workflow_name = c.workflow_name AND w.status = 'succeeded'
       ORDER BY w.created_at DESC LIMIT 1) won ON true
  LEFT JOIN LATERAL (
      SELECT w.id, w.status, w.created_at, w.finished_at FROM workflow_runs w
       WHERE w.app_id = a.id AND w.workflow_name = c.workflow_name
         AND w.finished_at IS NOT NULL AND w.cancelled_at IS NULL
       ORDER BY w.created_at DESC LIMIT 1) ended ON true
  LEFT JOIN LATERAL (
      SELECT r.id, r.state, r.outcome_code FROM agent_runs r
       WHERE r.agent_id = g.id AND r.state IN ('failed', 'timed_out', 'out_of_memory', 'cancelled')
         AND r.trigger NOT IN ('dev', 'test') AND r.workflow_run_id = ended.id AND r.finished_at >= ended.created_at
       ORDER BY r.finished_at DESC LIMIT 1) failure ON ended.status <> 'succeeded'
 WHERE g.state = 'active' AND g.app_id IS NOT NULL
   AND (sqlc.narg(app_id)::uuid IS NULL OR g.app_id = sqlc.narg(app_id)::uuid)
   AND (sqlc.narg(agent_name)::text IS NULL OR g.name = sqlc.narg(agent_name)::text)
   AND (sqlc.narg(after_agent_id)::uuid IS NULL
        OR (g.id, c.workflow_name) > (sqlc.narg(after_agent_id)::uuid, sqlc.arg(after_workflow_name)::text))
   AND (d.id IS NULL OR EXISTS (
        SELECT 1 FROM jsonb_array_elements(v.triggers) t(definition)
         WHERE t.definition->>'kind' = 'schedule' AND t.definition->'workflow'->>'name' = c.workflow_name))
 ORDER BY g.id, c.workflow_name
 LIMIT sqlc.arg(row_limit)::integer;

-- name: ListAgentScheduleHealth :many
SELECT * FROM agent_schedule_health WHERE agent_id = ANY(sqlc.arg(agent_ids)::uuid[]);

-- name: RecordAgentScheduleState :execrows
-- One change of an agent's schedules between working and stopped, with the
-- email it needs. Recording the state an agent already has changes nothing,
-- so two meterds never send two emails for one change.
INSERT INTO agent_schedule_health (agent_id, account_id, state, workflow_names, changed_at, notice, due_at)
VALUES (sqlc.arg(agent_id)::uuid, sqlc.arg(account_id)::uuid, sqlc.arg(state)::text, sqlc.arg(workflow_names)::text[],
        sqlc.arg(changed_at)::timestamptz, sqlc.arg(notice)::text, sqlc.arg(due_at)::timestamptz)
ON CONFLICT (agent_id) DO UPDATE SET state = EXCLUDED.state, workflow_names = EXCLUDED.workflow_names,
    changed_at = EXCLUDED.changed_at, notice = EXCLUDED.notice, due_at = EXCLUDED.due_at, attempts = 0, lease_until = NULL,
    notice_subject = '', notice_body = ''
WHERE agent_schedule_health.state <> EXCLUDED.state;

-- name: SetStoppedAgentSchedules :exec
-- Which schedules had a problem since the agent stopped.
UPDATE agent_schedule_health SET workflow_names = sqlc.arg(workflow_names)::text[]
WHERE agent_id = sqlc.arg(agent_id)::uuid AND state = 'stopped' AND changed_at = sqlc.arg(changed_at)::timestamptz;

-- name: ClaimAgentScheduleNotice :one
-- The first claim keeps the email's text and later ones return it, so every
-- attempt sends the same content under the same idempotency key.
UPDATE agent_schedule_health SET lease_until = sqlc.arg(lease_until)::timestamptz,
    notice_subject = CASE WHEN notice_body = '' THEN sqlc.arg(notice_subject)::text ELSE notice_subject END,
    notice_body = CASE WHEN notice_body = '' THEN sqlc.arg(notice_body)::text ELSE notice_body END
WHERE agent_id = sqlc.arg(agent_id)::uuid AND state = sqlc.arg(state)::text AND changed_at = sqlc.arg(changed_at)::timestamptz
  AND notice = 'pending' AND due_at <= sqlc.arg(now)::timestamptz
  AND (lease_until IS NULL OR lease_until < sqlc.arg(now)::timestamptz)
RETURNING notice_subject, notice_body;

-- name: FinishAgentScheduleNotice :exec
-- A notice left pending is tried again at due_at with the text it has; one
-- that is done forgets its text.
UPDATE agent_schedule_health
SET notice = sqlc.arg(notice)::text, attempts = attempts + 1, lease_until = NULL, due_at = sqlc.arg(due_at)::timestamptz,
    notice_subject = CASE WHEN sqlc.arg(notice)::text = 'pending' THEN notice_subject ELSE '' END,
    notice_body = CASE WHEN sqlc.arg(notice)::text = 'pending' THEN notice_body ELSE '' END,
    stopped_notice_at = CASE WHEN state = 'stopped' AND sqlc.arg(notice)::text = 'sent' THEN sqlc.arg(now)::timestamptz ELSE stopped_notice_at END
WHERE agent_id = sqlc.arg(agent_id)::uuid AND state = sqlc.arg(state)::text AND changed_at = sqlc.arg(changed_at)::timestamptz;

-- name: AgentTraceAlertAllowed :one
-- Traces of outside agents belong to the account alone. Like the account's
-- agents that no app declares, an app shared through an organization does not
-- show them (ADR-20261228150000 amendment 1).
SELECT NOT EXISTS (SELECT 1 FROM apps a JOIN orgs o ON o.id = a.org_id WHERE a.id = sqlc.arg(app_id)::uuid AND NOT o.personal_org) AS allowed;

-- name: AgentTraceFailures :many
-- The agent_trace_failures alert metric: traces first seen failed in a window,
-- the newest first, with how many there are on each row.
SELECT t.trace_id, (CASE WHEN t.agent <> '' THEN t.agent ELSE t.service END)::text AS agent_name, t.errors, t.failed_at, (count(*) OVER ())::bigint AS total
  FROM agent_traces t
 WHERE t.account_id = sqlc.arg(account_id)::uuid AND t.failed_at >= sqlc.arg(since)::timestamptz AND t.failed_at <= sqlc.arg(until)::timestamptz
   AND (sqlc.narg(agent_name)::text IS NULL OR CASE WHEN t.agent <> '' THEN t.agent ELSE t.service END = sqlc.narg(agent_name)::text)
 ORDER BY t.failed_at DESC, t.trace_id LIMIT sqlc.arg(row_limit)::integer;

-- name: AgentTraceLoops :many
-- The agent_trace_loops alert metric: traces whose loop was first seen in a
-- window.
SELECT t.trace_id, (CASE WHEN t.agent <> '' THEN t.agent ELSE t.service END)::text AS agent_name, coalesce(t.loop_tool, '')::text AS tool,
       coalesce(t.loop_repeats, 0)::integer AS repeats, coalesce(t.loop_calls, 0)::integer AS calls, t.loop_at, (count(*) OVER ())::bigint AS total
  FROM agent_traces t
 WHERE t.account_id = sqlc.arg(account_id)::uuid AND t.loop_at >= sqlc.arg(since)::timestamptz AND t.loop_at <= sqlc.arg(until)::timestamptz
   AND (sqlc.narg(agent_name)::text IS NULL OR CASE WHEN t.agent <> '' THEN t.agent ELSE t.service END = sqlc.narg(agent_name)::text)
 ORDER BY t.loop_at DESC, t.trace_id LIMIT sqlc.arg(row_limit)::integer;

-- name: AgentTraceCosts :many
-- The agent_trace_cost_usd alert metric: the estimated cost of the traces that
-- got steps in a window, the dearest first, with their sum on each row.
SELECT t.trace_id, (CASE WHEN t.agent <> '' THEN t.agent ELSE t.service END)::text AS agent_name, t.cost_micros, (sum(t.cost_micros) OVER ())::bigint AS total_micros
  FROM agent_traces t
 WHERE t.account_id = sqlc.arg(account_id)::uuid AND t.cost_micros > 0
   AND t.updated_at >= sqlc.arg(since)::timestamptz AND t.updated_at <= sqlc.arg(until)::timestamptz
   AND (sqlc.narg(agent_name)::text IS NULL OR CASE WHEN t.agent <> '' THEN t.agent ELSE t.service END = sqlc.narg(agent_name)::text)
 ORDER BY t.cost_micros DESC, t.trace_id LIMIT sqlc.arg(row_limit)::integer;

-- name: AgentTraceScoreAverage :many
-- The agent_trace_score_avg alert metric, as AgentRunScoreAverage.
WITH scored AS (
  SELECT t.trace_id, (CASE WHEN t.agent <> '' THEN t.agent ELSE t.service END)::text AS agent_name, avg(s.value)::double precision AS value
    FROM agent_trace_scores s JOIN agent_traces t ON t.account_id = s.account_id AND t.trace_id = s.trace_id
   WHERE s.account_id = sqlc.arg(account_id)::uuid AND s.updated_at >= sqlc.arg(since)::timestamptz AND s.updated_at <= sqlc.arg(until)::timestamptz
     AND (sqlc.narg(score_name)::text IS NULL OR s.name = sqlc.narg(score_name)::text)
     AND (sqlc.narg(agent_name)::text IS NULL OR CASE WHEN t.agent <> '' THEN t.agent ELSE t.service END = sqlc.narg(agent_name)::text)
   GROUP BY t.account_id, t.trace_id)
SELECT trace_id, agent_name, value, (count(*) OVER ())::bigint AS traces, (avg(value) OVER ())::double precision AS average
  FROM scored ORDER BY value, trace_id LIMIT sqlc.arg(row_limit)::integer;
