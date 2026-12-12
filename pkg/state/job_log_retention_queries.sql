-- name: ClearExpiredJobRunLogs :one
-- ADR-20261102183152: clears the stored stdout/stderr of finished job runs
-- whose finish is older than their account plan's log retention. Runs, tasks
-- and attempts stay; only log_content is emptied, with log_truncated set so
-- an empty, truncated log reads as "no longer retained" rather than "no
-- output". plans and plan_days pair each plan with its window; an account
-- whose plan is not listed gets floor_days, the shortest window.
--
-- job_runs_log_retention_idx holds only finished runs not yet cleared, oldest
-- first; the floor bound lets the scan stop at runs no plan can have expired.
-- A batch takes whole runs, oldest first, until their declared task count
-- reaches max_tasks, and always at least one. A run that a retry reopens before
-- the update reaches it is left unmarked: its new finish makes it due again.
WITH candidate AS MATERIALIZED (
    SELECT r.id, r.finished_at, r.tasks
      FROM job_runs r
      LEFT JOIN accounts a ON a.id = r.account_id
     WHERE r.finished_at IS NOT NULL
       AND r.logs_cleared_finished_at IS DISTINCT FROM r.finished_at
       AND r.finished_at < now() - sqlc.arg(floor_days)::integer * interval '1 day'
       AND r.finished_at < now() - coalesce(
             (sqlc.arg(plan_days)::integer[])[array_position(sqlc.arg(plans)::text[], a.plan)],
             sqlc.arg(floor_days)::integer) * interval '1 day'
     ORDER BY r.finished_at, r.id
     LIMIT sqlc.arg(max_runs)::integer
), due AS MATERIALIZED (
    SELECT c.id, c.finished_at
      FROM (SELECT id, finished_at,
                   sum(tasks) OVER (ORDER BY finished_at, id) - tasks AS tasks_before
              FROM candidate) c
     WHERE c.tasks_before < sqlc.arg(max_tasks)::bigint
), cleared_tasks AS (
    UPDATE job_tasks t SET log_content = '', log_truncated = true
      FROM due
     WHERE t.run_id = due.id AND t.finished_at IS NOT NULL AND t.log_content <> ''
    RETURNING 1
), cleared_attempts AS (
    UPDATE job_task_attempts x SET log_content = '', log_truncated = true
      FROM due
     WHERE x.run_id = due.id AND x.log_content <> ''
    RETURNING 1
), cleared_runs AS (
    UPDATE job_runs r SET logs_cleared_finished_at = due.finished_at
      FROM due
     WHERE r.id = due.id AND r.finished_at = due.finished_at
    RETURNING 1
)
SELECT (SELECT count(*) FROM cleared_tasks)::bigint AS tasks,
       (SELECT count(*) FROM cleared_attempts)::bigint AS attempts,
       (SELECT count(*) FROM cleared_runs)::bigint AS runs,
       (SELECT count(*) FROM due)::bigint AS due,
       (SELECT count(*) FROM candidate)::bigint AS candidates;

-- name: ClearExpiredExecutionOutput :one
-- ADR-171 amendment 1: clears the result, stdout, stderr and inline artifacts
-- of finished code runs older than their account plan's log archive window,
-- the same window as job logs, and deletes their stdout/stderr replay events.
-- The run, its status, failure, usage and ledger row stay; output_expired_at
-- marks it so an empty output reads as "no longer retained". plans and
-- plan_days pair each plan with its window; an unlisted plan gets floor_days.
-- executions_output_retention_idx holds only finished runs not yet cleared.
WITH due AS MATERIALIZED (
    SELECT e.id
      FROM executions e
      LEFT JOIN accounts a ON a.id = e.account_id
     WHERE e.finished_at IS NOT NULL
       AND e.output_expired_at IS NULL
       AND e.finished_at < now() - sqlc.arg(floor_days)::integer * interval '1 day'
       AND e.finished_at < now() - coalesce(
             (sqlc.arg(plan_days)::integer[])[array_position(sqlc.arg(plans)::text[], a.plan)],
             sqlc.arg(floor_days)::integer) * interval '1 day'
     ORDER BY e.finished_at, e.id
     LIMIT sqlc.arg(max_runs)::integer
), cleared AS (
    UPDATE executions e
       SET result = NULL, result_bytes = 0, stdout = '', stderr = '',
           artifacts = '\x'::bytea, output_expired_at = now()
      FROM due
     WHERE e.id = due.id AND e.output_expired_at IS NULL
    RETURNING e.id
), removed_events AS (
    DELETE FROM execution_events ev
     USING cleared
     WHERE ev.execution_id = cleared.id AND ev.event_type IN ('stdout', 'stderr')
    RETURNING 1
)
SELECT (SELECT count(*) FROM cleared)::bigint AS runs,
       (SELECT count(*) FROM removed_events)::bigint AS events;
