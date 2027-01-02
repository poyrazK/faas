-- name: LockStartingRun :one
-- Serializes what a run learns about its setup with its lease.
SELECT id FROM agent_runs
 WHERE id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid
   AND lease_token=sqlc.arg(lease_token)::text AND state='starting' FOR UPDATE;

-- name: RunSetup :one
SELECT l.setup_id, l.waited, l.told_end, l.created_at AS linked_at FROM agent_run_setups l
 WHERE l.run_id=sqlc.arg(run_id)::text::uuid;

-- name: LockSetup :one
-- Waits for a sweep that deletes the setup. Not FOR SHARE: two runs that take
-- it at once both go on to touch it, and would wait for each other.
SELECT id::text AS id, key, scope, state, coalesce(storage_key,'')::text AS storage_key, coalesce(bytes,0)::bigint AS bytes,
  changed_files, coalesce(error_code,'')::text AS error_code, exit_code, log_tail, requested_at, finished_at
 FROM agent_setups WHERE id=sqlc.arg(id)::uuid FOR NO KEY UPDATE;

-- name: TakeReadySetup :one
-- A built setup under a key the caller may not build for, or none.
UPDATE agent_setups SET last_used_at=now()
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND key=sqlc.arg(key)::text AND NOT retired AND state='ready'
 RETURNING id;

-- name: RetireFailedSetup :exec
-- Lets the next run have a setup built again when its last failure is older
-- than keep_failed_seconds or was Gregale's (its code is in faults). The runs
-- that the failure ended keep its row.
UPDATE agent_setups SET retired=true
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND key=sqlc.arg(key)::text AND NOT retired AND state='failed'
   AND (error_code=ANY(sqlc.arg(faults)::text[]) OR finished_at < now()-make_interval(secs=>sqlc.arg(keep_failed_seconds)::double precision));

-- name: AskSetup :one
-- The setup under a key, or the start of its build.
INSERT INTO agent_setups (account_id, key, scope, spec)
 VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(key)::text, sqlc.arg(scope)::text, sqlc.arg(spec)::jsonb)
 ON CONFLICT (account_id, key) WHERE NOT retired DO UPDATE SET last_used_at=now()
 RETURNING id;

-- name: LinkRunSetup :exec
INSERT INTO agent_run_setups (run_id, account_id, setup_id, waited)
 VALUES (sqlc.arg(run_id)::text::uuid, sqlc.arg(account_id)::text::uuid, sqlc.arg(setup_id)::uuid, sqlc.arg(waited)::boolean);

-- name: InheritRunSetup :execrows
-- A continued run has the setup of the run it goes on from, also when that
-- was deleted: it must not get another one under its old files.
INSERT INTO agent_run_setups (run_id, account_id, setup_id)
 SELECT sqlc.arg(run_id)::text::uuid, l.account_id, l.setup_id FROM agent_run_setups l
  WHERE l.run_id=sqlc.arg(from_run_id)::text::uuid AND l.account_id=sqlc.arg(account_id)::text::uuid
 ON CONFLICT (run_id) DO NOTHING;

-- name: TouchSetup :exec
UPDATE agent_setups SET last_used_at=now() WHERE id=sqlc.arg(id)::uuid;

-- name: ToldSetupEnd :exec
UPDATE agent_run_setups SET told_end=true WHERE run_id=sqlc.arg(run_id)::text::uuid;

-- name: TaintRun :exec
-- A setup that a commit outside the default branch built holds content an
-- outsider may have written.
UPDATE agent_runs SET input_untrusted=true WHERE id=sqlc.arg(run_id)::text::uuid AND NOT input_untrusted;

-- name: AppendRunEvent :exec
SELECT append_agent_run_event(sqlc.arg(run_id)::text::uuid, sqlc.arg(account_id)::text::uuid, sqlc.arg(type)::text, sqlc.arg(data)::jsonb, NULL);

-- name: ClaimSetupBuild :one
-- The oldest setup to build of an account with fewer builds than its plan
-- allows. builds_max is by plan, as plans.
UPDATE agent_setups s SET lease_owner=sqlc.arg(owner)::text, attempts=s.attempts+1,
  lease_expires_at=now()+make_interval(secs=>sqlc.arg(lease_seconds)::double precision)
 FROM accounts a WHERE a.id=s.account_id AND s.id=(
  SELECT q.id FROM agent_setups q JOIN accounts c ON c.id=q.account_id
   WHERE q.state='building' AND (q.lease_expires_at IS NULL OR q.lease_expires_at < now())
     AND q.attempts < sqlc.arg(max_attempts)::integer
     AND (SELECT count(*) FROM agent_setups l WHERE l.account_id=q.account_id AND l.state='building' AND l.lease_expires_at >= now())
       < coalesce((sqlc.arg(builds_max)::integer[])[array_position(sqlc.arg(plans)::text[], c.plan)], 0)
   ORDER BY q.requested_at FOR UPDATE OF q SKIP LOCKED LIMIT 1)
 RETURNING s.id::text AS id, s.account_id::text AS account_id, a.plan, s.key, s.spec;

-- name: ExtendSetupBuild :execrows
UPDATE agent_setups SET lease_expires_at=now()+make_interval(secs=>sqlc.arg(lease_seconds)::double precision)
 WHERE id=sqlc.arg(id)::text::uuid AND lease_owner=sqlc.arg(owner)::text AND state='building';

-- name: FinishSetupBuild :execrows
UPDATE agent_setups SET state='ready', storage_key=sqlc.arg(storage_key)::text, bytes=sqlc.arg(bytes)::bigint,
  changed_files=sqlc.arg(changed_files)::jsonb, error_code=NULL, exit_code=NULL, log_tail='',
  finished_at=now(), last_used_at=now(), lease_owner=NULL, lease_expires_at=NULL
 WHERE id=sqlc.arg(id)::text::uuid AND lease_owner=sqlc.arg(owner)::text AND state='building';

-- name: FailSetupBuild :execrows
UPDATE agent_setups SET state='failed', error_code=sqlc.arg(error_code)::text, exit_code=sqlc.narg(exit_code)::integer,
  log_tail=sqlc.arg(log_tail)::text, finished_at=now(), lease_owner=NULL, lease_expires_at=NULL
 WHERE id=sqlc.arg(id)::text::uuid AND lease_owner=sqlc.arg(owner)::text AND state='building';

-- name: FailLostSetupBuilds :execrows
-- Builds whose builders kept dying, and those no builder took in time.
UPDATE agent_setups SET state='failed', error_code=sqlc.arg(error_code)::text, exit_code=NULL, log_tail='',
  finished_at=now(), lease_owner=NULL, lease_expires_at=NULL
 WHERE state='building' AND (lease_expires_at IS NULL OR lease_expires_at < now())
   AND (attempts >= sqlc.arg(max_attempts)::integer
     OR requested_at < now()-make_interval(secs=>sqlc.arg(max_wait_seconds)::double precision));

-- name: NotifyRunQueued :exec
-- The runs that waited can be claimed.
SELECT pg_notify('agent_run_queued', '');

-- name: SweepableSetups :many
-- Setups past the plan's number, the longest unused first, old failures, the
-- setups of deleted accounts, and those whose deletion was cut short. One that
-- an unfinished run, a kept workspace or a checkpoint can still need stays. An
-- expired workspace or checkpoint counts while its row is there: a run that
-- waits to go on from it keeps the row.
SELECT x.id::text AS id, x.last_used_at FROM (
  SELECT s.id, s.state, s.finished_at, s.last_used_at,
    row_number() OVER newest AS place, a.plan
   FROM agent_setups s LEFT JOIN accounts a ON a.id=s.account_id WHERE s.state<>'building'
   WINDOW newest AS (PARTITION BY s.account_id, s.state ORDER BY s.last_used_at DESC, s.id)) x
 WHERE x.state='deleted'
    OR (x.state='failed' AND x.finished_at < now()-interval '1 day'
    OR x.state='ready' AND x.place > coalesce((sqlc.arg(setups_max)::integer[])[array_position(sqlc.arg(plans)::text[], x.plan)], 0))
   AND NOT EXISTS (SELECT 1 FROM agent_run_setups l JOIN agent_runs r ON r.id=l.run_id
     WHERE l.setup_id=x.id AND r.state NOT IN ('succeeded','failed','timed_out','out_of_memory','cancelled'))
   AND NOT EXISTS (SELECT 1 FROM agent_run_setups l JOIN agent_run_workspaces w ON w.run_id=l.run_id
     WHERE l.setup_id=x.id AND w.status='kept')
   AND NOT EXISTS (SELECT 1 FROM agent_run_setups l JOIN agent_run_checkpoints c ON c.run_id=l.run_id
     WHERE l.setup_id=x.id AND c.status='kept')
 ORDER BY x.last_used_at LIMIT sqlc.arg(max_rows)::integer;

-- name: RetireSetup :one
-- Ends the use of a setup before its image is deleted, so no run can start
-- with one whose image is gone. Only one still unused since it was listed: a
-- run that takes a setup moves last_used_at, and this waits for the run's
-- transaction.
UPDATE agent_setups s SET state='deleted', retired=true
 WHERE s.id=sqlc.arg(id)::text::uuid AND s.state<>'building' AND s.last_used_at=sqlc.arg(last_used_at)
 RETURNING s.account_id::text AS account_id, coalesce(s.storage_key,'')::text AS storage_key;

-- name: DeleteSetup :exec
DELETE FROM agent_setups WHERE id=sqlc.arg(id)::text::uuid AND state='deleted';

-- name: RunSetupView :one
SELECT s.state, s.error_code, s.exit_code, s.log_tail, s.changed_files, s.requested_at, s.finished_at, l.waited, (l.setup_id IS NULL OR s.state='deleted')::boolean AS gone
 FROM agent_run_setups l LEFT JOIN agent_setups s ON s.id=l.setup_id
 WHERE l.run_id=sqlc.arg(run_id)::text::uuid AND l.account_id=sqlc.arg(account_id)::text::uuid;
