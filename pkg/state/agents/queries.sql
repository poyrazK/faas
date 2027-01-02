-- name: LockAccountAgents :exec
-- Serializes every agent write and run admission of one account (ADR-20261027090010 §4).
SELECT pg_advisory_xact_lock(hashtextextended('agent-runs:' || sqlc.arg(account_id)::text, 0));

-- name: CountActiveAgents :one
SELECT count(*)::integer FROM agents WHERE account_id=sqlc.arg(account_id)::text::uuid AND state='active';

-- name: InsertAgent :one
INSERT INTO agents (account_id,name,description,app_id)
 VALUES (sqlc.arg(account_id)::text::uuid,sqlc.arg(name)::text,sqlc.arg(description)::text,sqlc.narg(app_id)::text::uuid)
 RETURNING id::text AS id,name,description,state,latest_version,created_at,updated_at,coalesce(app_id::text,'')::text AS app_id;

-- name: GetActiveAgent :one
SELECT id::text AS id,name,description,state,latest_version,created_at,updated_at,coalesce(app_id::text,'')::text AS app_id FROM agents
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND name=sqlc.arg(name)::text AND state='active';

-- name: UpsertDevAgent :one
-- The hidden agent that dev runs of a name belong to (ADR-20261223120000 §7).
INSERT INTO agents (account_id,name,state) VALUES (sqlc.arg(account_id)::text::uuid,sqlc.arg(name)::text,'dev')
 ON CONFLICT (account_id,name) WHERE state='dev' DO UPDATE SET updated_at=now()
 RETURNING id::text AS id,name,description,state,latest_version,created_at,updated_at,coalesce(app_id::text,'')::text AS app_id;

-- name: UseAgentImage :one
-- The image of a build context (ADR-20261223120000 §6) and its newest build.
-- ready is false while it is built, after it failed, and once its files are
-- gone.
UPDATE agent_images i SET last_used_at=now()
 WHERE i.account_id=sqlc.arg(account_id)::text::uuid AND i.digest=sqlc.arg(digest)::text
 RETURNING i.app_id::text AS app_id,
  coalesce((SELECT d.status FROM deployments d WHERE d.id=i.deployment_id),'')::text AS build_status,
  coalesce((SELECT d.error FROM deployments d WHERE d.id=i.deployment_id),'')::text AS build_error,
  EXISTS (SELECT 1 FROM deployments d WHERE d.id=i.deployment_id AND d.status='live' AND d.deleted_at IS NULL AND d.rootfs_key<>''
   AND NOT EXISTS (SELECT 1 FROM layer_artifact_retention r WHERE r.storage_key=d.rootfs_key AND r.state<>'retained'))::boolean AS ready;

-- name: InsertAgentImage :execrows
INSERT INTO agent_images (account_id,digest,app_id) VALUES (sqlc.arg(account_id)::text::uuid,sqlc.arg(digest)::text,sqlc.arg(app_id)::text::uuid)
 ON CONFLICT (account_id,digest) DO NOTHING;

-- name: SetAgentImageBuild :execrows
UPDATE agent_images SET deployment_id=sqlc.arg(deployment_id)::text::uuid, last_used_at=now()
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND digest=sqlc.arg(digest)::text;

-- name: DeploymentAgentImages :many
-- The images the agent versions of a deployment run on.
SELECT DISTINCT ON (g.name) g.name AS agent_name, coalesce(b.status,'')::text AS build_status, coalesce(b.error,'')::text AS build_error,
  coalesce(b.status='live' AND b.deleted_at IS NULL AND b.rootfs_key<>''
   AND NOT EXISTS (SELECT 1 FROM layer_artifact_retention r WHERE r.storage_key=b.rootfs_key AND r.state<>'retained'),false)::boolean AS ready
 FROM deployments d JOIN apps a ON a.id=d.app_id
 CROSS JOIN LATERAL jsonb_each_text(coalesce(d.agents,'{}'::jsonb)) pin
 JOIN agents g ON g.account_id=a.account_id AND g.name=pin.key AND g.state='active'
 JOIN agent_versions v ON v.agent_id=g.id AND v.version=pin.value::integer AND v.harness_image LIKE 'build:sha256:%'
 LEFT JOIN agent_images i ON i.account_id=a.account_id AND v.harness_image='build:sha256:'||i.digest
 LEFT JOIN deployments b ON b.id=i.deployment_id
 WHERE d.id=sqlc.arg(deployment_id)::text::uuid
 ORDER BY g.name;

-- name: IdleAgentImage :one
-- The least recently used image that no unfinished run and no deployment of
-- the account needs: one that serves, is on its way, or can be rolled back to.
-- An agent's old version is needed while its rollout runs or went back, and
-- the version that takes the runs until another one does: the next rollout
-- starts from it.
SELECT i.account_id::text AS account_id,i.digest,i.app_id::text AS app_id FROM agent_images i
 WHERE i.last_used_at<sqlc.arg(unused_since)::timestamptz
 AND NOT EXISTS (SELECT 1 FROM agent_runs r JOIN agent_versions v ON v.agent_id=r.agent_id AND v.version=r.agent_version
  WHERE r.account_id=i.account_id AND r.finished_at IS NULL AND v.harness_image='build:sha256:'||i.digest)
 AND NOT EXISTS (SELECT 1 FROM agent_versions v JOIN agents g ON g.id=v.agent_id AND g.state='active'
  JOIN apps a ON a.account_id=i.account_id AND a.status<>'deleted'
  JOIN deployments d ON d.app_id=a.id AND d.deleted_at IS NULL AND d.agents->>g.name=v.version::text
  WHERE v.account_id=i.account_id AND v.harness_image='build:sha256:'||i.digest
   AND (d.status IN ('pending','building','imaging','snapshot_prepare','snapshotting','live') OR d.status='superseded'
    AND (SELECT count(*) FROM deployments n WHERE n.app_id=d.app_id AND n.deleted_at IS NULL AND n.status IN ('live','superseded')
     AND n.created_at>d.created_at)<sqlc.arg(rollback_generations)::integer))
 AND NOT EXISTS (SELECT 1 FROM agent_versions v JOIN agents g ON g.id=v.agent_id AND g.state='active'
  JOIN agent_rollouts o ON o.agent_id=v.agent_id AND o.from_version=v.version AND o.state IN ('running','reverted')
  WHERE v.account_id=i.account_id AND v.harness_image='build:sha256:'||i.digest
   AND NOT EXISTS (SELECT 1 FROM agent_rollouts n WHERE n.agent_id=o.agent_id AND n.started_at>o.started_at))
 AND NOT EXISTS (SELECT 1 FROM agent_versions v JOIN agents g ON g.id=v.agent_id AND g.state='active'
  JOIN apps a ON a.id=g.app_id AND a.status<>'deleted'
  JOIN agent_rollouts o ON o.agent_id=v.agent_id AND o.to_version=v.version AND o.state='completed'
  WHERE v.account_id=i.account_id AND v.harness_image='build:sha256:'||i.digest
   AND app_released_agents(g.app_id,'default')->>g.name IS NOT NULL
   AND NOT EXISTS (SELECT 1 FROM agent_rollouts n WHERE n.agent_id=o.agent_id AND n.state='completed' AND n.finished_at>o.finished_at))
 ORDER BY i.last_used_at LIMIT 1 FOR UPDATE OF i SKIP LOCKED;

-- name: DeleteAgentImage :exec
DELETE FROM agent_images WHERE account_id=sqlc.arg(account_id)::text::uuid AND digest=sqlc.arg(digest)::text;

-- name: ReserveAgentDevSource :one
-- Records an upload, or the reuse of a stored archive.
INSERT INTO agent_dev_sources (account_id,sha256,bytes) VALUES (sqlc.arg(account_id)::text::uuid,sqlc.arg(sha256)::text,sqlc.arg(bytes)::bigint)
 ON CONFLICT (account_id,sha256) DO UPDATE SET last_used_at=now()
 RETURNING (ready_at IS NOT NULL)::boolean AS ready;

-- name: CompleteAgentDevSource :execrows
UPDATE agent_dev_sources SET ready_at=coalesce(ready_at,now()), last_used_at=now()
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND sha256=sqlc.arg(sha256)::text;

-- name: UseAgentDevSource :one
UPDATE agent_dev_sources SET last_used_at=now()
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND sha256=sqlc.arg(sha256)::text AND ready_at IS NOT NULL
 RETURNING bytes;

-- name: AgentDevSourceBytes :one
SELECT coalesce(sum(bytes),0)::bigint FROM agent_dev_sources WHERE account_id=sqlc.arg(account_id)::text::uuid;

-- name: IdleAgentDevSource :one
-- The least recently used archive that no unfinished run needs. An upload
-- that is still being stored is kept for an hour, whatever the cutoff.
SELECT d.account_id::text AS account_id,d.sha256 FROM agent_dev_sources d
 WHERE (sqlc.narg(account_id)::text::uuid IS NULL OR d.account_id=sqlc.narg(account_id)::text::uuid)
 AND d.last_used_at<sqlc.arg(unused_since)::timestamptz
 AND (d.ready_at IS NOT NULL OR d.last_used_at<now()-interval '1 hour')
 AND NOT EXISTS (SELECT 1 FROM agent_runs r WHERE r.account_id=d.account_id AND r.source_sha256=d.sha256 AND r.finished_at IS NULL)
 ORDER BY d.last_used_at LIMIT 1 FOR UPDATE OF d SKIP LOCKED;

-- name: DeleteAgentDevSource :exec
DELETE FROM agent_dev_sources WHERE account_id=sqlc.arg(account_id)::text::uuid AND sha256=sqlc.arg(sha256)::text;

-- name: ListActiveAgents :many
SELECT id::text AS id,name,description,state,latest_version,created_at,updated_at,coalesce(app_id::text,'')::text AS app_id FROM agents
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND state='active' AND name>sqlc.arg(after)::text
 ORDER BY name LIMIT sqlc.arg(max_rows)::integer;

-- name: BumpAgentVersion :one
UPDATE agents SET latest_version=latest_version+1, updated_at=now()
 WHERE id=sqlc.arg(agent_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND state IN ('active','dev')
 RETURNING latest_version;

-- name: MarkAgentDeleted :execrows
UPDATE agents SET state='deleted', deleted_at=now(), updated_at=now()
 WHERE id=sqlc.arg(agent_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND state='active';

-- name: InsertAgentVersion :one
INSERT INTO agent_versions (agent_id,version,account_id,harness_preset,harness_image,harness_run,harness_models,prompt_template,ram_mb,timeout_sec,
  model_integrations,ai_budget_millicents,deliveries,pause_during_model_calls,capability_policy,record_content,keep_workspace,checkpoints,loop_limit,memory,scoring,spec_digest,triggers,tests,result_schema,rollout,offer,fanout,outcome_checks)
 VALUES (sqlc.arg(agent_id)::text::uuid,sqlc.arg(version)::integer,sqlc.arg(account_id)::text::uuid,
  sqlc.narg(harness_preset)::text,sqlc.narg(harness_image)::text,sqlc.arg(harness_run)::text[],sqlc.arg(harness_models)::jsonb,
  sqlc.arg(prompt_template)::text,sqlc.narg(ram_mb)::integer,sqlc.arg(timeout_sec)::integer,
  sqlc.arg(model_integrations)::jsonb,sqlc.narg(ai_budget_millicents)::bigint,sqlc.arg(deliveries)::jsonb,
  sqlc.arg(pause_during_model_calls)::boolean,sqlc.narg(capability_policy)::jsonb,sqlc.arg(record_content)::boolean,sqlc.arg(keep_workspace)::boolean,sqlc.arg(checkpoints)::boolean,sqlc.narg(loop_limit)::integer,sqlc.narg(memory)::jsonb,sqlc.narg(scoring)::jsonb,
  sqlc.narg(spec_digest)::text,sqlc.arg(triggers)::jsonb,sqlc.arg(tests)::jsonb,sqlc.narg(result_schema)::jsonb,sqlc.narg(rollout)::jsonb,sqlc.narg(offer)::json,sqlc.narg(fanout)::jsonb,sqlc.narg(outcome_checks)::jsonb)
 RETURNING version,harness_preset,harness_image,harness_run,harness_models,prompt_template,ram_mb,timeout_sec,created_at,
  model_integrations,ai_budget_millicents,deliveries,pause_during_model_calls,capability_policy,record_content,keep_workspace,checkpoints,loop_limit,memory,result_schema,fanout,outcome_checks,scoring;

-- name: GetAgentVersion :one
SELECT version,harness_preset,harness_image,harness_run,harness_models,prompt_template,ram_mb,timeout_sec,created_at,
  model_integrations,ai_budget_millicents,deliveries,pause_during_model_calls,capability_policy,record_content,keep_workspace,checkpoints,loop_limit,memory,result_schema,fanout,outcome_checks,scoring FROM agent_versions
 WHERE agent_id=sqlc.arg(agent_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND version=sqlc.arg(version)::integer;

-- name: AgentVersionByDigest :one
SELECT version FROM agent_versions
 WHERE agent_id=sqlc.arg(agent_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND spec_digest=sqlc.arg(spec_digest)::text;

-- name: ClaimAgentForApp :execrows
-- Gives a managed agent to an app and refreshes its description
-- (ADR-20261223120000 §3).
UPDATE agents SET adopted_version=CASE WHEN app_id=sqlc.arg(app_id)::text::uuid THEN adopted_version END,
  adopted_at=CASE WHEN app_id=sqlc.arg(app_id)::text::uuid THEN adopted_at END,
  app_id=sqlc.arg(app_id)::text::uuid, description=sqlc.arg(description)::text, updated_at=now()
 WHERE id=sqlc.arg(agent_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND state='active'
  AND app_id IS NOT NULL;

-- name: AdoptAgent :execrows
-- Hands an agent made through the API to an app (ADR-20261223120000 §7).
UPDATE agents SET app_id=sqlc.arg(app_id)::text::uuid, adopted_version=latest_version, adopted_at=now(), updated_at=now()
 WHERE id=sqlc.arg(agent_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND state='active' AND latest_version>0;

-- name: AdoptedAgentVersion :one
-- The version an adopted agent keeps while the deployment that would name its
-- version, or the app's released one, was made before the adoption.
SELECT coalesce(max(a.adopted_version),0)::integer AS version FROM agents a
 WHERE a.id=sqlc.arg(agent_id)::text::uuid AND NOT EXISTS (SELECT 1 FROM deployments d
  WHERE d.id=coalesce(sqlc.narg(deployment_id)::text::uuid,app_released_deployment(a.app_id,'default')) AND d.created_at>=a.adopted_at);

-- name: QueueDeploymentAgentTests :exec
-- Queues the test cases of the versions a deployment pins
-- (ADR-20261223120000 §5). A case that passed for the same version is not
-- run again, nor is an advisory one that failed.
INSERT INTO deployment_agent_tests (deployment_id,account_id,agent_id,agent_version,agent_name,case_name,advisory)
 SELECT d.id,g.account_id,g.id,v.version,g.name,c.value->>'name',coalesce((c.value->>'advisory')::boolean,false)
 FROM deployments d JOIN apps a ON a.id=d.app_id
 CROSS JOIN LATERAL jsonb_each_text(coalesce(d.agents,'{}'::jsonb)) pin
 JOIN agents g ON g.account_id=a.account_id AND g.name=pin.key AND g.state='active'
 JOIN agent_versions v ON v.agent_id=g.id AND v.version=pin.value::integer
 CROSS JOIN LATERAL jsonb_array_elements(v.tests) c
 WHERE d.id=sqlc.arg(deployment_id)::text::uuid
  AND NOT EXISTS (SELECT 1 FROM deployment_agent_tests p WHERE p.agent_id=g.id AND p.agent_version=v.version
   AND p.case_name=c.value->>'name' AND p.deployment_id<>d.id
   AND (p.state='passed' OR p.state='failed' AND p.advisory))
 ON CONFLICT (deployment_id,agent_id,case_name) DO NOTHING;

-- name: ListDeploymentAgentTests :many
SELECT t.agent_name,t.agent_version,t.case_name,t.advisory,t.state,t.attempt,coalesce(t.run_id::text,'')::text AS run_id,
  coalesce(t.detail,'')::text AS detail,t.created_at,t.finished_at,
  coalesce((SELECT sum(s.spent_millicents) FROM agent_run_ai_spend s WHERE s.run_id=t.run_id),0)::bigint AS spent_millicents
 FROM deployment_agent_tests t WHERE t.deployment_id=sqlc.arg(deployment_id)::text::uuid
 ORDER BY t.agent_name,t.case_name;

-- name: ClaimDueAgentTests :many
-- Takes due cases until next_check_at; a worker that dies leaves them due again.
UPDATE deployment_agent_tests t SET next_check_at=now()+make_interval(secs=>sqlc.arg(lease_seconds)::integer)
 FROM deployments d
 WHERE d.id=t.deployment_id AND t.id IN (SELECT q.id FROM deployment_agent_tests q
  WHERE q.state IN ('pending','running') AND q.next_check_at<=now() ORDER BY q.next_check_at LIMIT sqlc.arg(max_rows)::integer FOR UPDATE SKIP LOCKED)
 RETURNING t.id::text AS id,t.deployment_id::text AS deployment_id,t.account_id::text AS account_id,t.agent_id::text AS agent_id,
  t.agent_version,t.agent_name,t.case_name,t.state,t.attempt,coalesce(t.run_id::text,'')::text AS run_id,t.created_at,
  (d.deleted_at IS NULL AND d.status IN ('pending','building','imaging','snapshot_prepare','snapshotting'))::boolean AS wanted;

-- name: LockPendingAgentTest :one
SELECT attempt FROM deployment_agent_tests WHERE id=sqlc.arg(id)::text::uuid AND state='pending' FOR UPDATE;

-- name: StartAgentTest :exec
UPDATE deployment_agent_tests SET state='running',attempt=attempt+1,run_id=sqlc.arg(run_id)::text::uuid,detail=NULL
 WHERE id=sqlc.arg(id)::text::uuid AND state='pending';

-- name: WaitAgentTest :exec
-- Looks at a running case's run again after a delay.
UPDATE deployment_agent_tests SET next_check_at=now()+make_interval(secs=>sqlc.arg(delay_seconds)::integer)
 WHERE id=sqlc.arg(id)::text::uuid AND state='running';

-- name: RetryAgentTest :exec
UPDATE deployment_agent_tests SET state='pending',detail=sqlc.narg(detail)::text,
  next_check_at=now()+make_interval(secs=>sqlc.arg(delay_seconds)::integer)
 WHERE id=sqlc.arg(id)::text::uuid AND state IN ('pending','running');

-- name: FinishAgentTest :exec
UPDATE deployment_agent_tests SET state=sqlc.arg(state)::text,detail=sqlc.narg(detail)::text,finished_at=now()
 WHERE id=sqlc.arg(id)::text::uuid AND state IN ('pending','running');

-- name: AgentVersionTests :one
SELECT tests FROM agent_versions
 WHERE agent_id=sqlc.arg(agent_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND version=sqlc.arg(version)::integer;

-- name: AgentRunResult :one
SELECT result FROM agent_run_outputs WHERE run_id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid;

-- name: AgentManagingApp :one
-- The app that manages an agent, unless it was deleted.
SELECT slug FROM apps WHERE id=sqlc.arg(app_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND status<>'deleted';

-- name: ReleasedAgentVersion :one
-- The version an app has released to production; 0 when it released none.
SELECT coalesce((app_released_agents(sqlc.arg(app_id)::text::uuid,'default')->>sqlc.arg(name)::text)::integer,0)::integer AS version;

-- name: AgentRolloutPosition :one
-- What decides which version takes the next run of an agent that has
-- to_version released: the version that takes all runs now (0: none yet),
-- whether to_version ever did, whether it went back from there, and what its
-- file asks for. Before the agent's first row here, the version that takes
-- the runs is the one of its newest run (from_history).
SELECT coalesce(c.to_version,h.agent_version,0)::integer AS current_version,
 (c.to_version IS NULL AND h.agent_version IS NOT NULL)::boolean AS from_history,
 EXISTS (SELECT 1 FROM agent_rollouts e WHERE e.agent_id=g.id AND e.state='completed' AND e.to_version=sqlc.arg(version)::integer)::boolean AS settled_before,
 EXISTS (SELECT 1 FROM agent_rollouts b WHERE b.agent_id=g.id AND b.state='reverted' AND b.to_version=sqlc.arg(version)::integer
  AND b.from_version=c.to_version AND b.started_at>=c.started_at)::boolean AS went_back,
 v.rollout
 FROM agents g
 JOIN agent_versions v ON v.agent_id=g.id AND v.account_id=g.account_id AND v.version=sqlc.arg(version)::integer
 LEFT JOIN LATERAL (SELECT o.to_version,o.started_at FROM agent_rollouts o WHERE o.agent_id=g.id AND o.state='completed'
  ORDER BY o.finished_at DESC,o.started_at DESC LIMIT 1) c ON true
 LEFT JOIN LATERAL (SELECT r.agent_version FROM agent_runs r WHERE c.to_version IS NULL AND r.agent_id=g.id AND NOT r.version_fixed
  ORDER BY r.queued_at DESC LIMIT 1) h ON true
 WHERE g.id=sqlc.arg(agent_id)::text::uuid AND g.account_id=sqlc.arg(account_id)::text::uuid;

-- name: SupersedeAgentRollout :exec
-- Ends the running rollout of a version that is no longer released.
UPDATE agent_rollouts SET state='superseded', finished_at=clock_timestamp()
 WHERE agent_id=sqlc.arg(agent_id)::text::uuid AND state='running' AND to_version<>sqlc.arg(released)::integer;

-- name: InsertSettledAgentVersion :exec
-- A version that takes all runs at once.
INSERT INTO agent_rollouts (account_id,agent_id,from_version,to_version,state,started_at,finished_at)
 VALUES (sqlc.arg(account_id)::text::uuid,sqlc.arg(agent_id)::text::uuid,sqlc.narg(from_version)::integer,sqlc.arg(to_version)::integer,
  'completed',clock_timestamp(),clock_timestamp());

-- name: PromoteRevertedAgentRollout :execrows
-- A person gives a version that went back all runs after all.
UPDATE agent_rollouts SET state='completed',reason='person',finished_at=clock_timestamp(),notice_at=NULL
 WHERE id=sqlc.arg(id)::text::uuid AND state='reverted';

-- name: StartAgentRollout :exec
INSERT INTO agent_rollouts (account_id,agent_id,from_version,to_version,state,share_percent,runs_wanted,max_spend_increase,max_score_drop,started_at)
 VALUES (sqlc.arg(account_id)::text::uuid,sqlc.arg(agent_id)::text::uuid,sqlc.arg(from_version)::integer,sqlc.arg(to_version)::integer,
  'running',sqlc.arg(share_percent)::integer,sqlc.arg(runs_wanted)::integer,sqlc.narg(max_spend_increase)::integer,sqlc.narg(max_score_drop)::integer,clock_timestamp())
 ON CONFLICT (agent_id) WHERE state='running' DO NOTHING;

-- name: TakeAgentRolloutRun :one
-- Counts one run and says which version it gets: the new one whenever it has
-- less than its share of the runs so far. other is the version it did not get.
WITH r AS (SELECT id,(runs_new*100<share_percent*(runs_admitted+1))::boolean AS takes_new FROM agent_rollouts
  WHERE agent_id=sqlc.arg(agent_id)::text::uuid AND state='running' FOR UPDATE)
UPDATE agent_rollouts o SET runs_admitted=o.runs_admitted+1,runs_new=o.runs_new+CASE WHEN r.takes_new THEN 1 ELSE 0 END
 FROM r WHERE o.id=r.id
 RETURNING (CASE WHEN r.takes_new THEN o.to_version ELSE o.from_version END)::integer AS version,
  (CASE WHEN r.takes_new THEN o.from_version ELSE o.to_version END)::integer AS other;

-- name: MoveAgentRolloutRun :exec
-- Counts the run just taken for the version that admitted it after all.
UPDATE agent_rollouts SET runs_new=runs_new+CASE WHEN to_version=sqlc.arg(version)::integer THEN 1 ELSE -1 END
 WHERE agent_id=sqlc.arg(agent_id)::text::uuid AND state='running';

-- name: LatestAgentRollout :one
-- The newest rollout that had an old version to compare with.
SELECT id::text AS id,agent_id::text AS agent_id,account_id::text AS account_id,from_version::integer AS from_version,to_version,state,reason,
  coalesce(share_percent,0)::integer AS share_percent,coalesce(runs_wanted,0)::integer AS runs_wanted,
  coalesce(max_spend_increase,0)::integer AS max_spend_increase,coalesce(max_score_drop,0)::integer AS max_score_drop,evidence,started_at,finished_at
 FROM agent_rollouts WHERE agent_id=sqlc.arg(agent_id)::text::uuid AND share_percent IS NOT NULL
 ORDER BY started_at DESC LIMIT 1;

-- name: AgentRolloutScores :many
-- The grades of both sides of a rollout, by version and criterion: only runs
-- that ended since it started and were graded by the new version's scoring,
-- so both sides answer the same rubric.
SELECT r.agent_version AS version, s.name, count(*)::integer AS runs, avg(s.value)::double precision AS average
 FROM agent_run_gradings g JOIN agent_runs r ON r.id=g.run_id
  JOIN agent_run_scores s ON s.run_id=g.run_id AND s.source='auto'
 WHERE g.agent_id=sqlc.arg(agent_id)::text::uuid AND g.rubric_version=sqlc.arg(to_version)::integer AND g.state='done'
  AND g.created_at>=sqlc.arg(since)::timestamptz AND NOT r.version_fixed
  AND r.agent_version IN (sqlc.arg(from_version)::integer,sqlc.arg(to_version)::integer)
 GROUP BY r.agent_version, s.name ORDER BY r.agent_version, s.name;

-- name: SettleAgentRollout :exec
-- Only grades are left to wait for. The first time counts.
UPDATE agent_rollouts SET settling_since=coalesce(settling_since,now()) WHERE id=sqlc.arg(id)::text::uuid;

-- name: CountPendingAgentGradings :one
-- Grades a settling rollout still waits for: those of runs that ended before
-- it settled, for at most max_seconds. Runs keep ending meanwhile, and waiting
-- for theirs would never end.
SELECT count(*)::integer AS n FROM agent_rollouts o JOIN agent_run_gradings g ON g.agent_id=o.agent_id AND g.rubric_version=o.to_version
 WHERE o.id=sqlc.arg(id)::text::uuid AND g.state='pending' AND g.created_at>=o.started_at AND g.created_at<=o.settling_since
  AND o.settling_since>now()-make_interval(secs=>sqlc.arg(max_seconds)::integer);

-- name: ClaimDueAgentRollouts :many
UPDATE agent_rollouts d SET next_check_at=now()+sqlc.arg(wait_seconds)::integer*interval '1 second'
 FROM agents g WHERE g.id=d.agent_id AND d.id IN (SELECT o.id FROM agent_rollouts o WHERE o.state='running' AND o.next_check_at<=now()
  ORDER BY o.next_check_at LIMIT sqlc.arg(max_rows)::integer FOR UPDATE SKIP LOCKED)
 RETURNING d.id::text AS id,d.account_id::text AS account_id,d.agent_id::text AS agent_id,g.name AS agent_name,
  coalesce(g.app_id::text,'')::text AS app_id;

-- name: AgentVersionRunStats :one
-- The latest finished runs of a version. A failed run counts only when it says
-- something about the version (api.AgentRunJudgesAgent, also the rule of
-- release tests), and one that a person cancelled does not. Runs whose caller
-- chose the version are not the traffic a rollout compares.
-- since compares the end of a run: the run that starts a rollout is queued at
-- the start of its transaction, just before the rollout's own start.
-- A fan-out (ADR-20261224162000) is one run that spent what its members did.
-- One without a winner says something about the version when one of its
-- candidates does. One with a winner is judged by its own end: Gregale may
-- have failed to check it (ADR-20261225110748).
SELECT count(*)::integer AS finished, (count(*) FILTER (WHERE r.state<>'succeeded'))::integer AS failed,
  coalesce(sum((SELECT sum(s.spent_millicents) FROM agent_run_ai_spend s WHERE s.run_id=r.id
    OR s.run_id IN (SELECT m.run_id FROM agent_run_fanout_members m WHERE m.fanout_run_id=r.id))),0)::bigint AS spent_millicents
 FROM (SELECT id,state FROM agent_runs v
  WHERE agent_id=sqlc.arg(agent_id)::text::uuid AND agent_version=sqlc.arg(version)::integer AND finished_at IS NOT NULL
   AND state IN ('succeeded','failed','timed_out','out_of_memory')
   AND NOT EXISTS (SELECT 1 FROM agent_run_fanout_members m WHERE m.run_id=v.id)
   AND (state<>'failed' OR exit_code IS NOT NULL AND coalesce(outcome_code,'')=ANY(sqlc.arg(judging_outcomes)::text[])
    OR EXISTS (SELECT 1 FROM agent_run_fanout_members m JOIN agent_runs c ON c.id=m.run_id
     WHERE m.fanout_run_id=v.id AND NOT EXISTS (SELECT 1 FROM agent_run_fanouts f WHERE f.run_id=v.id AND f.winner_run_id IS NOT NULL)
      AND m.role='candidate' AND c.state IN ('succeeded','failed','timed_out','out_of_memory')
      AND (c.state<>'failed' OR c.exit_code IS NOT NULL AND coalesce(c.outcome_code,'')=ANY(sqlc.arg(judging_outcomes)::text[]))))
   AND NOT version_fixed
   AND (sqlc.narg(since)::timestamptz IS NULL OR finished_at>=sqlc.narg(since)::timestamptz)
  ORDER BY finished_at DESC LIMIT sqlc.arg(max_rows)::integer) r;

-- name: FinishAgentRollout :execrows
UPDATE agent_rollouts SET state=sqlc.arg(state)::text,reason=sqlc.narg(reason)::text,evidence=sqlc.narg(evidence)::jsonb,
  finished_at=clock_timestamp(),notice_at=CASE WHEN sqlc.arg(notify)::boolean THEN now() END
 WHERE id=sqlc.arg(id)::text::uuid AND state='running';

-- name: ClaimAgentRolloutNotices :many
UPDATE agent_rollouts o SET notice_at=now()+sqlc.arg(lease_seconds)::integer*interval '1 second',notice_attempts=o.notice_attempts+1
 FROM agents g LEFT JOIN apps a ON a.id=g.app_id
 WHERE g.id=o.agent_id AND o.id IN (SELECT n.id FROM agent_rollouts n WHERE n.notice_at<=now()
  ORDER BY n.notice_at LIMIT sqlc.arg(max_rows)::integer FOR UPDATE SKIP LOCKED)
 RETURNING o.id::text AS id,o.account_id::text AS account_id,g.name AS agent_name,coalesce(a.slug,'')::text AS app_slug,
  o.from_version::integer AS from_version,o.to_version,o.reason,coalesce(o.max_spend_increase,0)::integer AS max_spend_increase,
  coalesce(o.max_score_drop,0)::integer AS max_score_drop,
  o.evidence,o.notice_attempts;

-- name: FinishAgentRolloutNotice :exec
UPDATE agent_rollouts SET notice_at=NULL WHERE id=sqlc.arg(id)::text::uuid;

-- name: DeploymentAgentVersion :one
-- The version one deployment of the app pins, 0 when it pins none, and
-- whether the deployment is one of production.
SELECT coalesce((agents->>sqlc.arg(name)::text)::integer,0)::integer AS version,(scope='default')::boolean AS production FROM deployments
 WHERE id=sqlc.arg(deployment_id)::text::uuid AND app_id=sqlc.arg(app_id)::text::uuid;

-- name: AgentModelIntegrationsNamed :many
-- At most two rows, enough to tell a missing name from an ambiguous one.
SELECT id::text AS id FROM outbound_integrations
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND name=sqlc.arg(name)::text AND ai_provider=sqlc.arg(ai_provider)::text
  AND enabled AND owner_kind='customer' ORDER BY id LIMIT 2;

-- name: AgentOutboundIntegrationsNamed :many
-- An integration that is not a model provider, for a connection or for web
-- search. At most two rows, as above.
SELECT id::text AS id FROM outbound_integrations
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND name=sqlc.arg(name)::text AND ai_provider IS NULL
  AND enabled AND owner_kind='customer' ORDER BY id LIMIT 2;

-- name: AgentRunInputUntrusted :one
-- Whether a run started tainted: with text an outsider may have written, or
-- with a pull request or issue (RunTainted).
SELECT (input_untrusted OR github_repository IS NOT NULL)::boolean AS untrusted FROM agent_runs
 WHERE id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid;

-- name: AgentInboundEndpointNamed :one
-- An app's inbound endpoint, and the workflow a person bound to it, if any.
SELECT e.id::text AS id, e.provider::text AS provider, coalesce(b.workflow_name,'')::text AS bound_workflow
 FROM inbound_webhook_endpoints e LEFT JOIN workflow_webhook_bindings b ON b.endpoint_id=e.id
 WHERE e.account_id=sqlc.arg(account_id)::text::uuid AND e.app_id=sqlc.arg(app_id)::text::uuid AND e.name=sqlc.arg(name)::text;

-- name: AgentBucketNamed :one
SELECT id::text AS id FROM object_buckets
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND app_id=sqlc.arg(app_id)::text::uuid AND scope=sqlc.arg(scope)::text
  AND name=sqlc.arg(name)::text AND state='ready';

-- name: ListAgentModelIntegrations :many
-- The account's enabled customer AI integrations among ids (ADR-20261027090010 §7).
SELECT id::text AS id, ai_provider::text AS ai_provider FROM outbound_integrations
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND id::text=ANY(sqlc.arg(ids)::text[]) AND enabled AND owner_kind='customer'
  AND ai_provider IS NOT NULL;

-- name: AgentSearchIntegration :one
-- A search grant never accepts an AI integration or exposes sealed data.
SELECT i.name, i.origin, i.allowed_methods, i.allowed_path_prefixes,
 i.updated_at AS policy_updated_at, c.updated_at AS credential_updated_at
 FROM outbound_integrations i
 JOIN accounts a ON a.id=i.account_id AND a.status NOT IN ('suspended','deleted_pending')
 LEFT JOIN outbound_integration_credentials c ON c.integration_id=i.id AND c.account_id=i.account_id
 WHERE i.id=sqlc.arg(id)::text::uuid AND i.account_id=sqlc.arg(account_id)::text::uuid
 AND i.enabled AND i.owner_kind='customer' AND i.ai_provider IS NULL
 AND i.provider_auth_mode='managed' AND i.credential_source='customer_sealed'
 AND i.daily_request_limit>0;

-- name: AgentConnectionIntegration :one
-- An integration that can serve a version's connection to the seller's own
-- MCP server (ADR-20261027090017 amendment 1), or a sandbox session's
-- (ADR-20261231093237): enabled, the account's own,
-- not an AI one, and with a sealed credential.
SELECT i.allowed_methods, i.allowed_path_prefixes
 FROM outbound_integrations i
 JOIN accounts a ON a.id=i.account_id AND a.status NOT IN ('suspended','deleted_pending')
 JOIN outbound_integration_credentials c ON c.integration_id=i.id AND c.account_id=i.account_id
 WHERE i.id=sqlc.arg(id)::text::uuid AND i.account_id=sqlc.arg(account_id)::text::uuid
 AND i.enabled AND i.owner_kind='customer' AND i.ai_provider IS NULL
 AND i.provider_auth_mode='managed' AND i.credential_source='customer_sealed';

-- name: CountLiveAgentRuns :one
SELECT count(*)::integer FROM agent_runs
 WHERE agent_id=sqlc.arg(agent_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid
 AND state IN ('queued','starting','running','verifying','delivering');

-- name: GetTenantStatus :one
SELECT status FROM platform_tenants WHERE id=sqlc.arg(tenant_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid;

-- name: FindDedupedRun :one
SELECT id::text AS id FROM agent_runs
 WHERE agent_id=sqlc.arg(agent_id)::text::uuid AND tenant_id IS NOT DISTINCT FROM sqlc.narg(tenant_id)::text::uuid
 AND dedupe_key=sqlc.arg(dedupe_key)::text;

-- name: CountAgentRunsToday :one
-- Runs admitted since the start of the database's current UTC day. A run
-- that fans out has no VM; its members count.
SELECT count(*)::integer FROM agent_runs
 WHERE account_id=sqlc.arg(account_id)::text::uuid
 AND queued_at>=(date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC')
 AND NOT EXISTS (SELECT 1 FROM agent_run_fanouts f WHERE f.run_id=agent_runs.id);

-- name: CountQueuedAgentRuns :one
SELECT count(*)::integer FROM agent_runs WHERE account_id=sqlc.arg(account_id)::text::uuid AND state='queued';

-- name: InsertAgentRun :one
INSERT INTO agent_runs (account_id,agent_id,agent_version,tenant_id,trigger,dedupe_key,prompt,inputs,ram_mb,timeout_sec,
  checkout_repository,checkout_commit,checkout_installation_id,github_repository,github_number,github_installation_id,
  workflow_run_id,workflow_step,workflow_event,workflow_wait_until,input_untrusted,offer_revision,customer_started,source_sha256,source_bytes,requested_ai_budget_millicents,version_fixed,outcome_checks_skip)
 VALUES (sqlc.arg(account_id)::text::uuid,sqlc.arg(agent_id)::text::uuid,sqlc.arg(agent_version)::integer,sqlc.narg(tenant_id)::text::uuid,
  sqlc.arg(trigger)::text,sqlc.narg(dedupe_key)::text,sqlc.narg(prompt)::text,sqlc.arg(inputs)::jsonb,sqlc.narg(ram_mb)::integer,sqlc.arg(timeout_sec)::integer,
  sqlc.narg(checkout_repository)::text,sqlc.narg(checkout_commit)::text,sqlc.narg(checkout_installation_id)::bigint,
  sqlc.narg(github_repository)::text,sqlc.narg(github_number)::bigint,sqlc.narg(github_installation_id)::bigint,
  sqlc.narg(workflow_run_id)::text::uuid,sqlc.narg(workflow_step)::text,sqlc.narg(workflow_event)::text,
  now()+make_interval(secs=>sqlc.narg(workflow_wait_seconds)::double precision),
  sqlc.arg(input_untrusted)::boolean,sqlc.narg(offer_revision)::integer,sqlc.arg(customer_started)::boolean,
  sqlc.narg(source_sha256)::text,sqlc.narg(source_bytes)::bigint,
  sqlc.narg(requested_ai_budget_millicents)::bigint,sqlc.arg(version_fixed)::boolean,sqlc.narg(outcome_checks_skip)::text)
 RETURNING id::text AS id;

-- name: ResolveGitHubInstallation :one
-- The account's named installation, or its most recent one (ADR-20261027090010 §3).
SELECT installation_id FROM github_installations
 WHERE account_id=sqlc.arg(account_id)::text::uuid
  AND (sqlc.narg(installation_id)::bigint IS NULL OR installation_id=sqlc.narg(installation_id)::bigint)
 ORDER BY sealed_at DESC LIMIT 1;

-- name: InsertAgentRunContext :execrows
-- ADR-20261027090019 §3: the run names one of the account's live contexts.
-- No row inserted: the account has no such context.
INSERT INTO agent_run_contexts (run_id, account_id, context_id, requested_version)
SELECT sqlc.arg(run_id)::text::uuid, c.account_id, c.id, sqlc.narg(requested_version)::integer
 FROM agent_contexts c
 WHERE c.account_id=sqlc.arg(account_id)::text::uuid AND c.name=sqlc.arg(name)::text AND c.deleted_at IS NULL;

-- name: AgentRunContextName :one
-- The context a run names and the version it asked for (0: the newest ready).
SELECT c.name, coalesce(rc.requested_version, 0)::integer AS requested_version
 FROM agent_run_contexts rc JOIN agent_contexts c ON c.id=rc.context_id
 WHERE rc.run_id=sqlc.arg(run_id)::text::uuid;

-- name: InsertAgentRunCaller :exec
INSERT INTO agent_run_callers (run_id, account_id, trace_id, span_id)
VALUES (sqlc.arg(run_id)::text::uuid, sqlc.arg(account_id)::text::uuid, sqlc.arg(trace_id), sqlc.arg(span_id));

-- name: ListAgentRunsOfTrace :many
-- The run whose own trace it is, and the runs a request of the trace started.
SELECT r.id::text AS id, a.name AS agent_name, r.agent_version, r.state, r.queued_at, r.finished_at, own.started::boolean AS started
 FROM (SELECT sqlc.arg(trace_id)::text::uuid AS run_id, false AS started
       UNION ALL
       SELECT c.run_id, true FROM agent_run_callers c
        WHERE c.account_id=sqlc.arg(account_id)::text::uuid AND c.trace_id=sqlc.arg(trace_id)::text) own
 JOIN agent_runs r ON r.id=own.run_id AND r.account_id=sqlc.arg(account_id)::text::uuid
 JOIN agents a ON a.id=r.agent_id
 ORDER BY r.queued_at, r.id LIMIT sqlc.arg(max_rows)::integer;

-- name: GetAgentRun :one
SELECT r.id::text AS id,a.name AS agent_name,r.agent_id::text AS agent_id,r.agent_version,coalesce(r.tenant_id::text, '')::text AS tenant_id,r.trigger,r.dedupe_key,
  r.prompt,r.inputs,r.state,r.ram_mb,r.timeout_sec,r.attempt,r.cancel_requested_at,r.outcome_code,r.outcome_message,
  r.queued_at,r.started_at,r.running_at,r.finished_at,r.updated_at,
  r.checkout_repository,r.checkout_commit,r.checkout_installation_id,
  r.exit_code,r.github_repository,r.github_number,r.github_installation_id,
  coalesce(cont.from_run_id::text, '')::text AS continued_from,cont.from_step AS continued_from_step,
  w.status AS workspace_status,w.reason AS workspace_reason,w.size_bytes AS workspace_bytes,w.has_session AS workspace_session,
  w.expires_at AS workspace_expires_at,coalesce(checks.status, '')::text AS outcome_check_status,
  coalesce(caller.trace_id, '')::text AS caller_trace_id,coalesce(caller.span_id, '')::text AS caller_span_id,
  -- A conversation turn answers with its reply, and an erased issue's run lost its result later.
  (r.state='succeeded'
    AND EXISTS (SELECT 1 FROM agent_run_outputs o WHERE o.run_id=r.id AND o.result IS NULL AND o.files='[]'::jsonb)
    AND NOT EXISTS (SELECT 1 FROM agent_run_issues l WHERE l.run_id=r.id AND l.issue_id IS NULL)
    AND NOT EXISTS (SELECT 1 FROM agent_conversation_messages m WHERE m.run_id=r.id))::boolean AS no_result
 FROM agent_runs r JOIN agents a ON a.id=r.agent_id
 LEFT JOIN agent_run_continuations cont ON cont.run_id=r.id
 LEFT JOIN agent_run_callers caller ON caller.run_id=r.id
 LEFT JOIN agent_run_workspaces w ON w.run_id=r.id AND w.status IN ('kept','not_kept')
 LEFT JOIN LATERAL (SELECT CASE WHEN bool_or(c.state='failed') THEN 'failed' WHEN bool_or(c.state='unavailable') THEN 'unavailable'
    WHEN bool_or(c.state='pending') THEN 'pending' WHEN bool_or(c.state='cancelled') THEN 'cancelled' ELSE max(c.state) END AS status
   FROM agent_run_outcome_checks c WHERE c.run_id=r.id AND NOT c.advisory) checks ON true
 WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.account_id=sqlc.arg(account_id)::text::uuid;

-- name: ListAgentRuns :many
-- Newest first, keyset-paged on (queued_at, id). The members of a fan-out are
-- left out, unless one of them waits for an approval.
SELECT r.id::text AS id,a.name AS agent_name,r.agent_id::text AS agent_id,r.agent_version,coalesce(r.tenant_id::text, '')::text AS tenant_id,r.trigger,r.dedupe_key,
  r.prompt,r.inputs,r.state,r.ram_mb,r.timeout_sec,r.attempt,r.cancel_requested_at,r.outcome_code,r.outcome_message,
  r.queued_at,r.started_at,r.running_at,r.finished_at,r.updated_at,
  r.checkout_repository,r.checkout_commit,r.checkout_installation_id,
  r.exit_code,r.github_repository,r.github_number,r.github_installation_id,
  coalesce(cont.from_run_id::text, '')::text AS continued_from,cont.from_step AS continued_from_step,
  w.status AS workspace_status,w.reason AS workspace_reason,w.size_bytes AS workspace_bytes,w.has_session AS workspace_session,
  w.expires_at AS workspace_expires_at,coalesce(checks.status, '')::text AS outcome_check_status,
  coalesce(caller.trace_id, '')::text AS caller_trace_id,coalesce(caller.span_id, '')::text AS caller_span_id,
  -- A conversation turn answers with its reply, and an erased issue's run lost its result later.
  (r.state='succeeded'
    AND EXISTS (SELECT 1 FROM agent_run_outputs o WHERE o.run_id=r.id AND o.result IS NULL AND o.files='[]'::jsonb)
    AND NOT EXISTS (SELECT 1 FROM agent_run_issues l WHERE l.run_id=r.id AND l.issue_id IS NULL)
    AND NOT EXISTS (SELECT 1 FROM agent_conversation_messages m WHERE m.run_id=r.id))::boolean AS no_result
 FROM agent_runs r JOIN agents a ON a.id=r.agent_id
 LEFT JOIN agent_run_continuations cont ON cont.run_id=r.id
 LEFT JOIN agent_run_callers caller ON caller.run_id=r.id
 LEFT JOIN agent_run_workspaces w ON w.run_id=r.id AND w.status IN ('kept','not_kept')
 LEFT JOIN LATERAL (SELECT CASE WHEN bool_or(c.state='failed') THEN 'failed' WHEN bool_or(c.state='unavailable') THEN 'unavailable'
    WHEN bool_or(c.state='pending') THEN 'pending' WHEN bool_or(c.state='cancelled') THEN 'cancelled' ELSE max(c.state) END AS status
   FROM agent_run_outcome_checks c WHERE c.run_id=r.id AND NOT c.advisory) checks ON true
 WHERE r.account_id=sqlc.arg(account_id)::text::uuid
 AND (sqlc.narg(agent_id)::text::uuid IS NULL OR r.agent_id=sqlc.narg(agent_id)::text::uuid)
 AND (sqlc.narg(state)::text IS NULL OR r.state=sqlc.narg(state)::text)
 AND (sqlc.narg(tenant_id)::text::uuid IS NULL OR r.tenant_id=sqlc.narg(tenant_id)::text::uuid)
 AND (NOT sqlc.arg(awaiting_approval)::boolean OR (
      r.state='running' AND r.cancel_requested_at IS NULL AND EXISTS (
        SELECT 1 FROM agent_run_approvals p
         WHERE p.run_id=r.id AND p.account_id=r.account_id AND p.released_at IS NULL
           AND p.expires_at > now()
           AND NOT EXISTS (SELECT 1 FROM agent_run_approval_decisions d WHERE d.approval_id=p.id)
      )))
 AND (sqlc.narg(score_below)::double precision IS NULL OR EXISTS (
      SELECT 1 FROM agent_run_scores c WHERE c.run_id=r.id AND c.value<sqlc.narg(score_below)::double precision
         AND (sqlc.narg(score_name)::text IS NULL OR c.name=sqlc.narg(score_name)::text)))
 -- The filters of a search (ADR-20261222121500 amendment 9). What the members of a fan-out did, the run did.
 AND (sqlc.narg(version)::integer IS NULL OR r.agent_version=sqlc.narg(version)::integer)
 AND (sqlc.narg(since)::timestamptz IS NULL OR r.queued_at>=sqlc.narg(since)::timestamptz)
 AND (sqlc.narg(until)::timestamptz IS NULL OR r.queued_at<sqlc.narg(until)::timestamptz)
 AND (sqlc.arg(min_duration_ms)::bigint=0 OR coalesce(r.finished_at,now())-r.started_at>=sqlc.arg(min_duration_ms)::bigint*interval '1 millisecond')
 AND (sqlc.arg(min_cost_millicents)::bigint=0 OR (SELECT sum(x.spent_millicents) FROM agent_run_ai_spend x WHERE x.run_id IN (SELECT r.id UNION ALL SELECT m.run_id FROM agent_run_fanout_members m WHERE m.fanout_run_id=r.id))>=sqlc.arg(min_cost_millicents)::bigint)
 AND (sqlc.narg(looped)::boolean IS NULL OR sqlc.narg(looped)::boolean=EXISTS (SELECT 1 FROM agent_run_loops l WHERE l.run_id IN (SELECT r.id UNION ALL SELECT m.run_id FROM agent_run_fanout_members m WHERE m.fanout_run_id=r.id)))
 AND (sqlc.arg(model)::text='' OR EXISTS (SELECT 1 FROM agent_run_events e WHERE e.run_id IN (SELECT r.id UNION ALL SELECT m.run_id FROM agent_run_fanout_members m WHERE m.fanout_run_id=r.id)
      AND e.type='model_call' AND e.data->>'model'=sqlc.arg(model)::text))
 AND (sqlc.arg(tool)::text='' OR EXISTS (SELECT 1 FROM agent_run_events e WHERE e.run_id IN (SELECT r.id UNION ALL SELECT m.run_id FROM agent_run_fanout_members m WHERE m.fanout_run_id=r.id)
      AND (e.type='tool_finished' AND e.data->>'tool'=sqlc.arg(tool)::text
       OR e.type='model_call' AND e.data->'tool_calls' @> jsonb_build_array(jsonb_build_object('name', sqlc.arg(tool)::text)))))
 -- text_pattern is an escaped LIKE pattern.
 AND (sqlc.arg(text_pattern)::text='' OR r.prompt ILIKE sqlc.arg(text_pattern)::text OR r.inputs::text ILIKE sqlc.arg(text_pattern)::text
      OR EXISTS (SELECT 1 FROM agent_run_outputs o WHERE o.run_id=r.id AND o.result::text ILIKE sqlc.arg(text_pattern)::text)
      OR EXISTS (SELECT 1 FROM agent_run_event_contents c WHERE c.run_id IN (SELECT r.id UNION ALL SELECT m.run_id FROM agent_run_fanout_members m WHERE m.fanout_run_id=r.id)
         AND (c.input ILIKE sqlc.arg(text_pattern)::text OR c.output ILIKE sqlc.arg(text_pattern)::text)))
 AND (sqlc.arg(awaiting_approval)::boolean OR NOT EXISTS (SELECT 1 FROM agent_run_fanout_members m WHERE m.run_id=r.id))
 AND (sqlc.narg(before_queued_at)::timestamptz IS NULL
      OR (r.queued_at,r.id)<(sqlc.narg(before_queued_at)::timestamptz,sqlc.narg(before_id)::text::uuid))
 ORDER BY r.queued_at DESC, r.id DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: CancelQueuedAgentRun :execrows
UPDATE agent_runs SET state='cancelled', cancel_requested_at=now(), finished_at=now(), outcome_code='cancelled', updated_at=now()
 WHERE id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND state='queued';

-- name: RequestAgentRunCancel :execrows
-- agentd stops a started run after a short grace period (ADR-20261027090010 §4).
UPDATE agent_runs SET cancel_requested_at=coalesce(cancel_requested_at,now()), updated_at=now()
 WHERE id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid
 AND state IN ('starting','running','verifying','delivering');

-- agentd (ADR-20261027090014 §1) owns every transition after queued.

-- name: ListClaimableAgentRunAccounts :many
-- The accounts with a run to start: the fewest started runs first, then the
-- longest wait. One row per account, so one account's backlog neither fills
-- the claim window nor takes a slot before an account with fewer runs.
-- An account's runs keep their order. When its oldest run went back to the
-- queue (which moves updated_at), the account waits retry_delay_seconds, so
-- a run no node can place does not take every turn. A queued run asked to
-- cancel, as when its issue is erased, does not wait: claiming it ends it.
-- No other run of an account that is suspended, held for abuse or waiting
-- for deletion is claimed (ADR-20261224160500, as SandboxAccountBlocked).
-- Two kinds of run are left out before the oldest is picked, so they never
-- hold back the runs behind them (ADR-20261222164500): a suspended tenant's
-- (§2), and those customers started past their share of the account's
-- concurrency (§7).
-- A restarted run that still waits for its machine to come back is left out
-- too (ADR-20261224110000).
-- The list locks nothing: ClaimRun takes the account's lock and reads its
-- oldest run again with ReadClaimableAgentRunHead.
WITH heads AS (
 SELECT DISTINCT ON (r.account_id) r.id, r.account_id, r.queued_at, r.updated_at, r.cancel_requested_at FROM agent_runs r
  WHERE r.state='queued' AND NOT EXISTS (SELECT 1 FROM platform_tenants t
    WHERE t.id=r.tenant_id AND t.account_id=r.account_id AND t.status<>'active')
   AND (NOT r.customer_started OR (SELECT count(*) FROM agent_runs l
          WHERE l.account_id=r.account_id AND l.customer_started AND l.state IN ('starting','running','verifying','delivering'))
        < coalesce((SELECT (sqlc.arg(customer_max)::integer[])[array_position(sqlc.arg(plans)::text[], a.plan)] FROM accounts a WHERE a.id=r.account_id), 0))
    AND (r.attempt=1 OR r.cancel_requested_at IS NOT NULL
         OR r.updated_at <= now()-make_interval(secs=>sqlc.arg(restart_delay_seconds)::double precision))
  ORDER BY r.account_id, r.queued_at, r.id
)
SELECT h.account_id::text AS account_id FROM heads h
 CROSS JOIN LATERAL (SELECT count(*) AS started FROM agent_runs l
  WHERE l.account_id=h.account_id AND l.state IN ('starting','running','verifying','delivering')
   AND NOT EXISTS (SELECT 1 FROM agent_run_fanouts f WHERE f.run_id=l.id)) live
 WHERE h.cancel_requested_at IS NOT NULL OR (
  (h.updated_at <= h.queued_at OR h.updated_at <= now()-make_interval(secs=>sqlc.arg(retry_delay_seconds)::double precision))
  AND NOT (EXISTS (SELECT 1 FROM accounts a WHERE a.id=h.account_id
    AND (a.status IN ('suspended','deleted_pending') OR a.abuse_hold_at IS NOT NULL))
  OR EXISTS (SELECT 1 FROM orgs o WHERE o.id=h.account_id AND NOT o.personal_org
    AND (o.status IN ('suspended','deleted_pending') OR o.deleted_pending OR o.abuse_hold_at IS NOT NULL))))
 ORDER BY live.started, h.queued_at, h.id LIMIT sqlc.arg(max_rows)::integer;

-- name: ReadClaimableAgentRunHead :one
-- The account's oldest queued run ListClaimableAgentRunAccounts would pick,
-- unless it waits for its next try or the account is blocked. customer_room
-- says whether a run a customer started may still start. Read under the
-- account's lock, so it sees every claim committed before it.
SELECT h.id::text AS id, coalesce(h.ram_mb, 0)::integer AS ram_mb, coalesce(h.harness_preset, '')::text AS preset
 FROM (SELECT r.id, r.account_id, r.queued_at, r.updated_at, r.cancel_requested_at, r.ram_mb, v.harness_preset
   FROM agent_runs r JOIN agent_versions v ON v.agent_id=r.agent_id AND v.version=r.agent_version
  WHERE r.account_id=sqlc.arg(account_id)::text::uuid AND r.state='queued'
   AND NOT EXISTS (SELECT 1 FROM platform_tenants t WHERE t.id=r.tenant_id AND t.account_id=r.account_id AND t.status<>'active')
   AND (sqlc.arg(customer_room)::boolean OR NOT r.customer_started)
    AND (r.attempt=1 OR r.cancel_requested_at IS NOT NULL
         OR r.updated_at <= now()-make_interval(secs=>sqlc.arg(restart_delay_seconds)::double precision))
  ORDER BY r.queued_at, r.id LIMIT 1) h
 WHERE h.cancel_requested_at IS NOT NULL OR (
  (h.updated_at <= h.queued_at OR h.updated_at <= now()-make_interval(secs=>sqlc.arg(retry_delay_seconds)::double precision))
  AND NOT (EXISTS (SELECT 1 FROM accounts a WHERE a.id=h.account_id
    AND (a.status IN ('suspended','deleted_pending') OR a.abuse_hold_at IS NOT NULL))
  OR EXISTS (SELECT 1 FROM orgs o WHERE o.id=h.account_id AND NOT o.personal_org
    AND (o.status IN ('suspended','deleted_pending') OR o.deleted_pending OR o.abuse_hold_at IS NOT NULL))));

-- name: AgentRunQueueStats :one
-- Every account's queued runs and how long the oldest has waited, for
-- agentd's queue gauges. agent_runs_queue_idx covers it.
SELECT count(*)::integer AS queued,
  coalesce(extract(epoch FROM now()-min(queued_at)), 0)::float8 AS oldest_seconds
 FROM agent_runs WHERE state='queued';

-- name: TryLockAccountAgents :one
-- The same per-account key apid admits under; agentd never waits for it, so
-- an apid transaction that holds it and wants a run row cannot deadlock.
SELECT pg_try_advisory_xact_lock(hashtextextended('agent-runs:' || sqlc.arg(account_id)::text, 0))::boolean;

-- name: AccountAgentLoad :one
-- Live sandbox sessions share the account's concurrency with live runs
-- (ADR-20261027090013 §7). started_runs counts the runs alone, customer_live
-- those customers started. A run that fans out has no VM; its members count.
-- A session being paused still has its VM and one being resumed is getting
-- one, so both are live: a claim checks this load before it moves a paused session to resuming, never after.
SELECT a.plan, runs.started::integer AS started_runs, runs.customer::integer AS customer_live,
  (runs.started + (SELECT count(*) FROM sandbox_sessions sb WHERE sb.account_id=a.id
     AND sb.state IN ('starting','ready','frozen','pausing','resuming')))::integer AS live
 FROM accounts a CROSS JOIN LATERAL
  (SELECT count(*) AS started, count(*) FILTER (WHERE r.customer_started) AS customer
    FROM agent_runs r WHERE r.account_id=a.id AND r.state IN ('starting','running','verifying','delivering')
     AND NOT EXISTS (SELECT 1 FROM agent_run_fanouts f WHERE f.run_id=r.id)) runs
 WHERE a.id=sqlc.arg(account_id)::text::uuid;

-- name: AccountAgentMemory :many
-- The plan RAM the account's live runs and sessions hold, by size
-- (ADR-20261226180000). ram_mb is 0 for a run sized by its preset's default,
-- which RunRAMMB resolves. A session that is pausing or resuming holds its
-- VM's memory too. A run that fans out has no VM, nor has one whose outcome
-- is checked.
SELECT coalesce(r.ram_mb, 0)::integer AS ram_mb, coalesce(v.harness_preset, '')::text AS preset, true AS is_run, count(*)::integer AS vms
 FROM agent_runs r JOIN agent_versions v ON v.agent_id=r.agent_id AND v.version=r.agent_version
 WHERE r.account_id=sqlc.arg(account_id)::text::uuid AND r.state IN ('starting','running','delivering')
  AND NOT EXISTS (SELECT 1 FROM agent_run_fanouts f WHERE f.run_id=r.id)
 GROUP BY 1,2
UNION ALL
SELECT sb.ram_mb, ''::text, false, count(*)::integer FROM sandbox_sessions sb
 WHERE sb.account_id=sqlc.arg(account_id)::text::uuid AND sb.state IN ('starting','ready','frozen','pausing','resuming')
 GROUP BY 1;

-- name: StartAgentRun :execrows
UPDATE agent_runs SET state='starting', lease_token=sqlc.arg(lease_token)::text, lease_owner=sqlc.arg(lease_owner)::text,
  lease_expires_at=now()+make_interval(secs=>sqlc.arg(ttl_seconds)::double precision), started_at=now(), updated_at=now()
 WHERE id=sqlc.arg(run_id)::text::uuid AND state='queued';

-- name: GetAgentRunClaim :one
SELECT r.id::text AS id, r.account_id::text AS account_id, a.plan, r.agent_id::text AS agent_id, ag.name AS agent_name,
  r.agent_version, coalesce(r.tenant_id::text, '')::text AS tenant_id, r.prompt, r.inputs, r.ram_mb, r.timeout_sec, r.attempt,
  v.harness_preset, v.harness_image, v.harness_run, v.harness_models, v.prompt_template, v.model_integrations, v.ai_budget_millicents,
  coalesce((SELECT c.run_budget_millicents FROM agent_mission_task_claims c WHERE c.run_id=r.id),0)::bigint AS mission_budget_millicents,
  -- What the conversation has left for this turn; at least 1, as 0 is no limit.
  coalesce((SELECT greatest(c.ai_budget_millicents-coalesce((SELECT sum(s.spent_millicents) FROM agent_conversation_messages q
     JOIN agent_run_ai_spend s ON s.run_id=q.run_id WHERE q.conversation_id=c.id AND q.role='user' AND q.run_id<>r.id),0),1)
    FROM agent_conversations c WHERE c.id=conv.conversation_id AND c.ai_budget_millicents IS NOT NULL),0)::bigint AS conversation_budget_millicents,
  r.checkout_repository, r.checkout_commit, r.checkout_installation_id, r.source_sha256, r.source_bytes, r.queued_at, v.pause_during_model_calls,
  (CASE WHEN r.attempt > 1 THEN coalesce(r.node_id, '') ELSE '' END)::text AS lost_node_id,
  r.github_repository, r.github_number, r.github_installation_id, r.trigger, v.capability_policy, v.record_content, (v.memory IS NOT NULL)::boolean AS has_memory,
  (v.keep_workspace OR conv.conversation_id IS NOT NULL)::boolean AS keep_workspace, coalesce(conv.conversation_id::text, '')::text AS conversation_id,
  -- A conversation's turns take no checkpoints: deleting it deletes all it kept.
  (v.checkpoints AND conv.conversation_id IS NULL)::boolean AS checkpoints,
  -- A team delivers its own result (ADR-20261229103500 §7).
  -- The run of its result task prepares what those deliveries carry.
  v.result_schema, coalesce((SELECT CASE WHEN tc.number=t.result_task THEN coalesce(tv.definition->'deliver', '[]') ELSE '[]' END
    FROM agent_mission_task_claims tc JOIN agent_mission_teams t ON t.mission_id=tc.mission_id
    LEFT JOIN agent_team_versions tv ON tv.app_id=t.app_id AND tv.name=t.name AND tv.version=t.version
    WHERE tc.run_id=r.id), v.deliveries)::jsonb AS deliveries, r.requested_ai_budget_millicents, (r.cancel_requested_at IS NOT NULL)::boolean AS cancel_requested,
  EXISTS (SELECT 1 FROM agent_run_issues l WHERE l.run_id=r.id AND l.kind='fix')::boolean AS fixes_issue,
  coalesce((SELECT d.rootfs_key FROM agent_images i JOIN deployments d ON d.id=i.deployment_id
    WHERE i.account_id=r.account_id AND v.harness_image='build:sha256:'||i.digest AND d.status='live' AND d.deleted_at IS NULL
     AND NOT EXISTS (SELECT 1 FROM layer_artifact_retention l WHERE l.storage_key=d.rootfs_key AND l.state<>'retained')),'')::text AS image_key,
  f.files AS customer_files
 FROM agent_runs r JOIN accounts a ON a.id=r.account_id JOIN agents ag ON ag.id=r.agent_id
  JOIN agent_versions v ON v.agent_id=r.agent_id AND v.version=r.agent_version
  LEFT JOIN agent_conversation_messages conv ON conv.run_id=r.id AND conv.role='user'
  LEFT JOIN agent_customer_files f ON f.account_id=r.account_id AND f.tenant_id=r.tenant_id AND f.sha256=r.source_sha256
 WHERE r.id=sqlc.arg(run_id)::text::uuid;

-- name: DropAgentRunIssueSource :one
-- ADR-20261223090000: the failing commit cannot be fetched, so the run
-- explains its issue from the evidence alone. Only before the VM boots, and
-- not for a run whose issue was erased or one that fixes it.
UPDATE agent_runs r SET checkout_repository=NULL, checkout_commit=NULL, checkout_installation_id=NULL, updated_at=now(),
  inputs=jsonb_set(r.inputs - 'source_commit', '{omitted}', coalesce(r.inputs->'omitted', '[]'::jsonb) || '["source"]'::jsonb)
 WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.lease_token=sqlc.arg(lease_token)::text AND r.state='starting'
   AND EXISTS (SELECT 1 FROM agent_run_issues l WHERE l.run_id=r.id AND l.issue_id IS NOT NULL AND l.kind='explanation')
RETURNING r.inputs;

-- name: MarkAgentRunRunning :execrows
-- The at-most-once fence (ADR-20261027090010 §4): from here a lost lease fails
-- the run, or restarts one that has not acted outside (ADR-20261224110000).
UPDATE agent_runs SET state='running', running_at=now(), node_id=sqlc.arg(node_id)::text, instance_id=sqlc.arg(instance_id)::text,
  ai_budget_millicents=sqlc.arg(ai_budget_millicents)::bigint,
  deadline_credit_max_sec=sqlc.arg(deadline_credit_max_sec)::integer, updated_at=now()
 WHERE id=sqlc.arg(run_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text AND state='starting';

-- name: ListAgentRunApprovalWaits :many
-- ADR-20261027090016 amendment 3: each approval waits from its request
-- until its decision, its expiry or outboundd's release, whichever is
-- first; one still held waits until now. Fenced by the run's lease.
SELECT p.created_at,
       least(coalesce(p.released_at, now()), p.expires_at, coalesce(d.decided_at, 'infinity'::timestamptz))::timestamptz AS ended_at
  FROM agent_run_approvals p
  JOIN agent_runs r ON r.id = p.run_id
  LEFT JOIN agent_run_approval_decisions d ON d.approval_id = p.id
 WHERE p.run_id = sqlc.arg(run_id)::text::uuid AND r.lease_token = sqlc.arg(lease_token)::text
   AND p.created_at >= r.running_at -- not those of an attempt that was lost
 ORDER BY p.created_at
 LIMIT sqlc.arg(max_rows)::integer;

-- name: RecordAgentRunBoot :execrows
UPDATE agent_runs SET boot_ms=sqlc.arg(boot_ms)::integer, updated_at=now()
 WHERE id=sqlc.arg(run_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text AND state='running';

-- name: RecordAgentRunUsage :execrows
-- ADR-20261027090011: vmmd's measured memory of the run VM. Only the first
-- record of a run is kept.
INSERT INTO agent_run_usage (run_id, account_id, method, samples, expected_samples, measured_ms, paused_ms,
    private_mb_ms, unpaused_private_mb_ms, billable_mb_ms, peak_private_mb, cold_boot)
SELECT r.id, r.account_id, sqlc.arg(method)::smallint, sqlc.arg(samples)::integer, sqlc.arg(expected_samples)::integer,
       sqlc.arg(measured_ms)::bigint, sqlc.arg(paused_ms)::bigint, sqlc.arg(private_mb_ms)::bigint,
       sqlc.arg(unpaused_private_mb_ms)::bigint, sqlc.arg(billable_mb_ms)::bigint, sqlc.arg(peak_private_mb)::bigint,
       sqlc.arg(cold_boot)::boolean
  FROM agent_runs r
 WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.lease_token=sqlc.arg(lease_token)::text AND r.state='running'
ON CONFLICT (run_id) DO NOTHING;

-- name: GetAgentRunUsage :one
SELECT method, samples, expected_samples, measured_ms, paused_ms, private_mb_ms, unpaused_private_mb_ms,
       billable_mb_ms, peak_private_mb, cold_boot
  FROM agent_run_usage WHERE run_id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid;

-- name: AgentVersionPrivatePeak :one
-- ADR-20261027090015 §3: the p95 private peak of a version's recent measured
-- runs of one input class, leaving out runs with too many missing samples.
SELECT count(*)::integer AS runs,
       coalesce(percentile_disc(0.95) WITHIN GROUP (ORDER BY h.peak_private_mb), 0)::bigint AS peak_mb
  FROM (SELECT u.peak_private_mb
          FROM agent_run_usage u JOIN agent_runs r ON r.id = u.run_id
         WHERE u.account_id = sqlc.arg(account_id)::text::uuid AND r.agent_id = sqlc.arg(agent_id)::text::uuid
           AND r.agent_version = sqlc.arg(agent_version)::integer
           AND (r.checkout_repository IS NOT NULL OR r.source_sha256 IS NOT NULL) = sqlc.arg(checkout)::boolean
           AND NOT EXISTS (SELECT 1 FROM agent_run_overrides o WHERE o.run_id = r.id
             AND (o.harness_preset IS NOT NULL OR o.test_command IS NOT NULL))
           AND u.samples::bigint * 100 >= u.expected_samples::bigint * (100 - sqlc.arg(max_gap_percent)::integer)
         ORDER BY u.recorded_at DESC
         LIMIT sqlc.arg(window_runs)::integer) h;

-- name: RenewAgentRunLease :one
UPDATE agent_runs SET lease_expires_at=now()+make_interval(secs=>sqlc.arg(ttl_seconds)::double precision), updated_at=now()
 WHERE id=sqlc.arg(run_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text AND state IN ('starting','running','delivering')
 RETURNING (cancel_requested_at IS NOT NULL)::boolean AS cancel_requested;

-- name: HandOverAgentRun :execrows
-- ADR-20261225190100: a running run without an owner waits for the next
-- agentd. Its lease token stays, because its model calls are fenced on it.
UPDATE agent_runs SET lease_owner=NULL, lease_expires_at=now()+make_interval(secs=>sqlc.arg(ttl_seconds)::double precision), updated_at=now()
 WHERE id=sqlc.arg(run_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text AND state='running';

-- name: AdoptAgentRun :one
UPDATE agent_runs SET lease_owner=sqlc.arg(lease_owner)::text,
  lease_expires_at=now()+make_interval(secs=>sqlc.arg(ttl_seconds)::double precision), updated_at=now()
 WHERE id=(SELECT r.id FROM agent_runs r
   WHERE r.lease_token IS NOT NULL AND r.lease_owner IS NULL AND r.state='running' AND r.lease_expires_at>now()
   ORDER BY r.lease_expires_at LIMIT 1 FOR UPDATE SKIP LOCKED)
 RETURNING id::text AS id, account_id::text AS account_id, lease_token::text AS lease_token;

-- name: RequeueAgentRun :execrows
-- Only a starting run, which reached no VM, goes back to the queue.
UPDATE agent_runs SET state='queued', lease_token=NULL, lease_expires_at=NULL, lease_owner=NULL, started_at=NULL, updated_at=now()
 WHERE id=sqlc.arg(run_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text AND state='starting';

-- name: AgentRunBudgetStop :one
-- ADR-20261224190100: what a run spent, when its latest model call was
-- refused by its cap, or by a mission (ADR-20261225073835 amendment 4). A
-- member of a fan-out also has the budget it shares: 0 when there is none.
SELECT s.spent_millicents, coalesce(r.ai_budget_millicents, 0)::bigint AS budget_millicents,
  coalesce(f.ai_budget_millicents, 0)::bigint AS shared_budget_millicents,
  (CASE WHEN f.ai_budget_millicents IS NOT NULL THEN coalesce((SELECT sum(ms.spent_millicents) FROM agent_run_fanout_members mm
     JOIN agent_run_ai_spend ms ON ms.run_id=mm.run_id WHERE mm.fanout_run_id=f.run_id), 0) ELSE 0 END)::bigint AS shared_spent_millicents,
  coalesce(s.mission_refusal, '')::text AS mission_refusal
  FROM agent_run_ai_spend s JOIN agent_runs r ON r.id=s.run_id
  LEFT JOIN agent_run_fanout_members m ON m.run_id=r.id
  LEFT JOIN agent_run_fanouts f ON f.run_id=m.fanout_run_id
 WHERE s.run_id=sqlc.arg(run_id)::text::uuid AND s.refused_at IS NOT NULL;

-- name: AgentRunLoopStop :one
-- ADR-20261222121500 amendment 5: the loop that stopped a run.
SELECT tool, repeats FROM agent_run_loops
 WHERE run_id=sqlc.arg(run_id)::text::uuid AND stopped_at IS NOT NULL ORDER BY stopped_at LIMIT 1;

-- name: FinishAgentRun :execrows
UPDATE agent_runs SET state=sqlc.arg(state)::text, outcome_code=sqlc.narg(outcome_code)::text,
  outcome_message=sqlc.narg(outcome_message)::text, exit_code=sqlc.narg(exit_code)::integer, signal=sqlc.narg(signal)::integer,
  finished_at=now(), lease_token=NULL, lease_expires_at=NULL, updated_at=now()
 WHERE id=sqlc.arg(run_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text AND state IN ('starting','running','delivering');

-- name: InsertAgentRunOutputs :exec
INSERT INTO agent_run_outputs (run_id, account_id, result, files, log_tail, log_truncated)
 VALUES (sqlc.arg(run_id)::text::uuid, sqlc.arg(account_id)::text::uuid, sqlc.narg(result)::jsonb, sqlc.arg(files)::jsonb,
  sqlc.arg(log_tail)::text, sqlc.arg(log_truncated)::boolean)
 ON CONFLICT (run_id) DO NOTHING;

-- name: RequeueExpiredStartingAgentRuns :execrows
UPDATE agent_runs SET state='queued', lease_token=NULL, lease_expires_at=NULL, lease_owner=NULL, started_at=NULL, updated_at=now()
 WHERE state='starting' AND lease_expires_at < now();

-- name: LockExpiredRunningAgentRuns :many
SELECT id::text AS id, account_id::text AS account_id FROM agent_runs
 WHERE state IN ('running','delivering') AND lease_expires_at < now()
 ORDER BY id FOR UPDATE SKIP LOCKED;

-- name: FailExpiredAgentRun :execrows
-- The caller holds the row's lock.
UPDATE agent_runs SET state='failed', outcome_code='lease_lost',
  outcome_message='Gregale lost contact with the run while it was running',
  finished_at=now(), lease_token=NULL, lease_expires_at=NULL, updated_at=now()
 WHERE id=sqlc.arg(run_id)::text::uuid;

-- name: LockLeasedAgentRun :one
SELECT account_id::text AS account_id FROM agent_runs
 WHERE id=sqlc.arg(run_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text AND state='running' FOR UPDATE;

-- name: RestartAgentRun :one
-- ADR-20261224110000: a run whose machine was lost starts again as its next
-- attempt, unless it may have acted outside its VM. The caller locked the row
-- in an earlier statement, so this one sees every call counted before the
-- lock, and outboundd refuses to count any after it. node_id stays: the next
-- attempt avoids that node. An attempt that used its whole time hung rather
-- than lost its machine: vmmd reports both the same way. A workflow step's
-- run needs room for a whole attempt before the step stops waiting.
UPDATE agent_runs r SET state='queued', attempt=r.attempt+1, lease_token=NULL, lease_expires_at=NULL, lease_owner=NULL,
  started_at=NULL, running_at=NULL, instance_id=NULL, boot_ms=NULL, deadline_credit_max_sec=0, updated_at=now()
 WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.state='running' AND r.attempt < sqlc.arg(max_attempts)::integer
   AND r.cancel_requested_at IS NULL
   AND r.running_at + make_interval(secs=>r.timeout_sec + r.deadline_credit_max_sec) > now()
   AND (r.workflow_run_id IS NULL OR
     r.workflow_wait_until > now() + make_interval(secs=>r.timeout_sec + sqlc.arg(restart_delay_seconds)::double precision))
   AND NOT EXISTS (SELECT 1 FROM agent_run_capability_summaries s
     WHERE s.run_id=r.id AND (s.tool_calls > s.safe_tool_calls OR s.acted_at IS NOT NULL))
RETURNING r.attempt;

-- name: AppendAgentRunRestartEvent :exec
SELECT append_agent_run_event(sqlc.arg(run_id)::text::uuid, sqlc.arg(account_id)::text::uuid, 'state',
  jsonb_build_object('state', 'queued', 'attempt', sqlc.arg(attempt)::integer, 'reason', sqlc.arg(reason)::text), NULL);

-- name: ReleaseAgentRunApprovals :exec
-- Closes the approvals a lost attempt still waited for.
UPDATE agent_run_approvals p SET released_at=now()
 WHERE p.run_id=sqlc.arg(run_id)::text::uuid AND p.released_at IS NULL;

-- name: DropAgentRunUsage :exec
-- The lost attempt's memory is Gregale's loss; the next attempt records its own.
DELETE FROM agent_run_usage WHERE run_id=sqlc.arg(run_id)::text::uuid;

-- name: CancelSuspendedTenantAgentRuns :many
-- A suspended tenant's queued runs end here; a running one is refused at its
-- next model call (ADR-20261222164500 §2).
UPDATE agent_runs r SET state='cancelled', cancel_requested_at=now(), finished_at=now(), outcome_code='tenant_suspended',
  outcome_message='the customer this run was queued for is suspended', updated_at=now()
 FROM platform_tenants t
 WHERE r.state='queued' AND t.id=r.tenant_id AND t.account_id=r.account_id AND t.status<>'active'
 RETURNING r.id::text AS id, r.account_id::text AS account_id;

-- name: GetAgentRunOutputs :one
SELECT result, files, log_tail, log_truncated FROM agent_run_outputs
 WHERE run_id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid;

-- name: InsertAgentRunFinishedDeliveries :execrows
-- ADR-20261027090010 §8, ADR-224: one pending delivery per enabled account receiver
-- subscribed to agent_run.finished. The ADR-076 dispatcher signs, sends and
-- retries it; the run's finish fence makes this run exactly once.
INSERT INTO app_webhook_deliveries (webhook_id, app_id, account_id, event, payload, source_event_id)
SELECT w.id, NULL, w.account_id, 'agent_run.finished', sqlc.arg(payload)::jsonb, sqlc.arg(run_id)::text::uuid
  FROM app_webhooks w
 WHERE w.account_id=sqlc.arg(account_id)::text::uuid AND w.scope='account' AND w.enabled
  AND 'agent_run.finished'=ANY(w.event_filter);

-- Deliveries (ADR-20261027090010 §8). FinishRun writes a succeeded run's deliveries;
-- agentd's delivery worker (ADR-20261027090014) owns every later delivery transition.

-- name: GetAgentRunDeliveryPlan :one
-- The winner did the work of a run that fanned out, so checks look for its
-- run ID and start (ADR-20261225110748 §4). A team delivers its own result, so
-- its members' runs deliver nothing (ADR-20261229103500 §7).
SELECT CASE WHEN EXISTS (SELECT 1 FROM agent_mission_task_claims c JOIN agent_mission_teams t ON t.mission_id=c.mission_id
    WHERE c.run_id=r.id) THEN '[]'::jsonb ELSE v.deliveries END::jsonb AS deliveries,
  v.outcome_checks,r.outcome_checks_skip,r.inputs,coalesce(w.started_at, r.started_at)::timestamptz AS started_at,
  coalesce(w.id, r.id)::text AS checked_run_id,
  coalesce((SELECT a.app_id::text FROM agents a WHERE a.id=r.agent_id), '')::text AS app_id,coalesce(r.tenant_id::text, '')::text AS tenant_id,r.agent_id::text AS agent_id,
  r.github_repository,r.github_number,r.github_installation_id,
  r.checkout_repository,r.checkout_commit,r.checkout_installation_id
 FROM agent_runs r JOIN agent_versions v ON v.agent_id=r.agent_id AND v.version=r.agent_version
 LEFT JOIN agent_run_fanouts f ON f.run_id=r.id
 LEFT JOIN agent_runs w ON w.id=f.winner_run_id
 WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.account_id=sqlc.arg(account_id)::text::uuid;

-- name: EnterAgentRunDelivering :execrows
-- The VM is gone; deliveries hold no lease on the run.
UPDATE agent_runs SET state='delivering', exit_code=sqlc.narg(exit_code)::integer, signal=sqlc.narg(signal)::integer,
  lease_token=NULL, lease_expires_at=NULL, updated_at=now()
 WHERE id=sqlc.arg(run_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text AND state IN ('starting','running');

-- Outcome checks (ADR-20261225110748). agentd inserts a finished run's checks
-- and moves the run; apid runs the due ones and writes only their verdict.

-- name: AgentVersionReleased :one
-- Whether a live production release of the app pins the agent's version (a
-- traffic split has two), or that version still takes runs beside or instead
-- of the released one, which rolls out gradually or went back.
SELECT (EXISTS (SELECT 1 FROM deployments d WHERE d.app_id=sqlc.arg(app_id)::text::uuid AND d.scope IN ('default','production')
  AND d.status='live' AND d.traffic_percent>0 AND d.deleted_at IS NULL
  AND (d.agents->>sqlc.arg(name)::text)::integer=sqlc.arg(version)::integer)
 OR EXISTS (SELECT 1 FROM agents g JOIN agent_rollouts o ON o.agent_id=g.id
  WHERE g.app_id=sqlc.arg(app_id)::text::uuid AND g.name=sqlc.arg(name)::text AND g.state='active'
   AND o.state IN ('running','reverted') AND o.from_version=sqlc.arg(version)::integer
   AND o.to_version=(app_released_agents(g.app_id,'default')->>g.name)::integer))::boolean AS released;

-- name: DeploymentIsProduction :one
SELECT (scope IN ('default','production'))::boolean AS production FROM deployments
 WHERE id=sqlc.arg(deployment_id)::text::uuid AND app_id=sqlc.arg(app_id)::text::uuid;

-- name: AgentRunCheckSkip :one
SELECT coalesce(outcome_checks_skip, '')::text AS reason FROM agent_runs
 WHERE id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid;

-- name: EnterAgentRunVerifying :execrows
-- The VM is gone; checks hold no lease on the run.
UPDATE agent_runs SET state='verifying', exit_code=sqlc.narg(exit_code)::integer, signal=sqlc.narg(signal)::integer,
  lease_token=NULL, lease_expires_at=NULL, updated_at=now()
 WHERE id=sqlc.arg(run_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text AND state IN ('starting','running');

-- name: InsertAgentRunOutcomeCheck :exec
INSERT INTO agent_run_outcome_checks (account_id,run_id,ordinal,name,kind,advisory,app_id,target,params,state,deadline_at,give_up_at,code,message,finished_at)
 VALUES (sqlc.arg(account_id)::text::uuid,sqlc.arg(run_id)::text::uuid,sqlc.arg(ordinal)::smallint,sqlc.arg(name)::text,sqlc.arg(kind)::text,
  sqlc.arg(advisory)::boolean,sqlc.narg(app_id)::text::uuid,sqlc.arg(target)::text,sqlc.narg(params)::jsonb,sqlc.arg(state)::text,
  now()+make_interval(secs => sqlc.arg(within_seconds)::float8),
  now()+make_interval(secs => sqlc.arg(within_seconds)::float8+sqlc.arg(unavailable_seconds)::float8),
  sqlc.narg(code)::text,sqlc.narg(message)::text,CASE WHEN sqlc.arg(state)::text='pending' THEN NULL ELSE now() END);

-- name: ListAgentRunOutcomeChecks :many
SELECT name,advisory,state,attempts,code,message,finished_at FROM agent_run_outcome_checks
 WHERE run_id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid ORDER BY ordinal;

-- name: TryLockAgentOutcomeCheckClaims :one
-- One apid claims at a time, so two cannot both take an account's last slot.
SELECT pg_try_advisory_xact_lock(hashtextextended('agent-outcome-check-claims', 0))::boolean;

-- name: ClaimAgentRunOutcomeChecks :many
-- Due checks of the kinds this apid can run, longest waiting first: at most
-- per_account of one account at once, and one per database, which runs one
-- query at a time. Checks due together run in their declared order, the ones
-- a run waits for first.
WITH held AS (
 SELECT c.account_id, c.app_id, c.kind, c.target FROM agent_run_outcome_checks c WHERE c.state='pending' AND c.lease_expires_at>now()
), due AS (
 SELECT c.id, c.account_id, c.kind, c.next_attempt_at, c.advisory, c.ordinal,
   row_number() OVER (PARTITION BY c.account_id, c.app_id, c.kind, c.target ORDER BY c.next_attempt_at, c.advisory, c.ordinal, c.id) AS target_rank
  FROM agent_run_outcome_checks c
  WHERE c.state='pending' AND c.kind=ANY(sqlc.arg(kinds)::text[]) AND c.next_attempt_at<=now() AND c.give_up_at>now() AND (c.lease_expires_at IS NULL OR c.lease_expires_at<=now())
   AND NOT EXISTS (SELECT 1 FROM held h WHERE c.kind='sql' AND h.kind='sql' AND h.account_id=c.account_id
     AND h.app_id IS NOT DISTINCT FROM c.app_id AND h.target=c.target)
), ranked AS (
 SELECT d.id, d.next_attempt_at, d.advisory, d.ordinal, row_number() OVER (PARTITION BY d.account_id ORDER BY d.next_attempt_at, d.advisory, d.ordinal, d.id)
   + (SELECT count(*) FROM held h WHERE h.account_id=d.account_id) AS account_rank
  FROM due d WHERE d.target_rank=1 OR d.kind<>'sql'
)
UPDATE agent_run_outcome_checks c SET lease_token=sqlc.arg(lease_token)::text, attempts=c.attempts+1, updated_at=now(),
  lease_expires_at=now()+make_interval(secs => sqlc.arg(ttl_seconds)::float8)
 FROM agent_runs r, agent_versions v
 WHERE c.id IN (SELECT k.id FROM ranked k WHERE k.account_rank<=sqlc.arg(per_account)::integer
    ORDER BY k.next_attempt_at, k.advisory, k.ordinal, k.id LIMIT sqlc.arg(max_rows)::integer)
  AND r.id=c.run_id AND v.agent_id=r.agent_id AND v.version=r.agent_version
 RETURNING c.id::text AS id,c.account_id::text AS account_id,c.run_id::text AS run_id,coalesce(c.app_id::text, '')::text AS app_id,c.kind,c.name,
  c.attempts,(v.outcome_checks->c.ordinal::integer)::jsonb AS definition,coalesce(c.params, '[]')::jsonb AS params,
  (now()>=c.deadline_at)::boolean AS last_try,extract(epoch FROM now()-c.created_at)::float8 AS open_seconds;

-- name: EndAgentRunOutcomeCheckTry :one
-- Fenced on the try's lease: a worker that lost it changes nothing. A check
-- that stays pending is tried again after retry_seconds, and once more at
-- its deadline if that comes first.
UPDATE agent_run_outcome_checks SET state=sqlc.arg(state)::text, code=sqlc.narg(code)::text, message=sqlc.narg(message)::text,
  next_attempt_at=CASE WHEN now()<deadline_at THEN least(now()+make_interval(secs => sqlc.arg(retry_seconds)::float8), deadline_at)
    ELSE now()+make_interval(secs => sqlc.arg(retry_seconds)::float8) END,
  params=CASE WHEN sqlc.arg(state)::text='pending' THEN params END,
  finished_at=CASE WHEN sqlc.arg(state)::text='pending' THEN NULL ELSE now() END,
  lease_token=NULL, lease_expires_at=NULL, updated_at=now()
 WHERE id=sqlc.arg(check_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text AND state='pending'
 RETURNING run_id::text AS run_id;

-- name: GiveUpAgentRunOutcomeChecks :execrows
-- Checks nobody could run in time, also when no apid is left to say so. A
-- try that is still running may finish.
UPDATE agent_run_outcome_checks SET state='unavailable', code='check_unavailable',
  message=CASE WHEN code='check_unavailable' AND message IS NOT NULL THEN message ELSE 'Gregale could not run the check in time' END,
  params=NULL, finished_at=now(),
  lease_token=NULL, lease_expires_at=NULL, updated_at=now()
 WHERE state='pending' AND give_up_at<=now() AND (lease_expires_at IS NULL OR lease_expires_at<=now());

-- name: ListSettleableVerifyingAgentRuns :many
SELECT r.id::text AS id FROM agent_runs r WHERE r.state='verifying' AND (r.cancel_requested_at IS NOT NULL
  OR NOT EXISTS (SELECT 1 FROM agent_run_outcome_checks c WHERE c.run_id=r.id AND c.state='pending' AND NOT c.advisory))
 ORDER BY r.updated_at, r.id LIMIT sqlc.arg(max_rows)::integer;

-- name: LockVerifyingAgentRun :one
SELECT account_id::text AS account_id,(cancel_requested_at IS NOT NULL)::boolean AS cancel_requested FROM agent_runs
 WHERE id=sqlc.arg(run_id)::text::uuid AND state='verifying' FOR UPDATE;

-- name: CancelAgentRunOutcomeChecks :exec
UPDATE agent_run_outcome_checks SET state='cancelled', code='cancelled', message=NULL, params=NULL, finished_at=now(),
  lease_token=NULL, lease_expires_at=NULL, updated_at=now()
 WHERE run_id=sqlc.arg(run_id)::text::uuid AND state='pending';

-- name: SummarizeAgentRunOutcomeChecks :one
-- What the required checks say. The first one that failed, or could not
-- run, names itself in the run's outcome.
SELECT count(*) FILTER (WHERE state='pending')::integer AS open,
  count(*) FILTER (WHERE state='failed')::integer AS failed,
  count(*) FILTER (WHERE state='unavailable')::integer AS unavailable,
  coalesce((array_agg(name || ': ' || coalesce(message, code, state) ORDER BY ordinal) FILTER (WHERE state='failed'))[1], '')::text AS failure,
  coalesce((array_agg(name || ': ' || coalesce(message, code, state) ORDER BY ordinal) FILTER (WHERE state='unavailable'))[1], '')::text AS fault
 FROM agent_run_outcome_checks WHERE run_id=sqlc.arg(run_id)::text::uuid AND NOT advisory;

-- name: LeaveVerifyingAgentRun :execrows
-- To delivering, or to the run's end.
UPDATE agent_runs SET state=sqlc.arg(state)::text, outcome_code=sqlc.narg(outcome_code)::text, outcome_message=sqlc.narg(outcome_message)::text,
  finished_at=CASE WHEN sqlc.arg(state)::text='delivering' THEN NULL ELSE now() END, updated_at=now()
 WHERE id=sqlc.arg(run_id)::text::uuid AND state='verifying';

-- name: InsertAgentDelivery :exec
INSERT INTO agent_deliveries (account_id,run_id,ordinal,destination,idempotency_key,installation_id,repository,number,
  bucket_id,bucket_app_id,object_prefix,body,body_truncated,state,deadline_at,outcome_code,outcome_message,finished_at)
 VALUES (sqlc.arg(account_id)::text::uuid,sqlc.arg(run_id)::text::uuid,sqlc.arg(ordinal)::smallint,sqlc.arg(destination)::text,
  sqlc.arg(idempotency_key)::text,sqlc.narg(installation_id)::bigint,sqlc.narg(repository)::text,sqlc.narg(number)::bigint,
  sqlc.narg(bucket_id)::text::uuid,sqlc.narg(bucket_app_id)::text::uuid,sqlc.narg(object_prefix)::text,
  sqlc.arg(body)::text,sqlc.arg(body_truncated)::boolean,sqlc.arg(state)::text,now()+make_interval(secs => sqlc.arg(window_seconds)::float8),
  sqlc.narg(outcome_code)::text,sqlc.narg(outcome_message)::text,
  CASE WHEN sqlc.arg(state)::text='pending' THEN NULL ELSE now() END);

-- name: LockDeliveringAgentRun :one
-- Settling locks the run first, so the last two deliveries of a run to end
-- cannot both miss each other.
SELECT account_id::text AS account_id,(cancel_requested_at IS NOT NULL)::boolean AS cancel_requested FROM agent_runs
 WHERE id=sqlc.arg(run_id)::text::uuid AND state='delivering' FOR UPDATE;

-- name: SummarizeAgentRunDeliveries :one
SELECT count(*) FILTER (WHERE state IN ('pending','sending','reconciling'))::integer AS open,
  count(*) FILTER (WHERE state='failed')::integer AS failed,
  count(*) FILTER (WHERE state='outcome_unknown')::integer AS unknown,
  count(*) FILTER (WHERE state='cancelled')::integer AS cancelled,
  coalesce(min(outcome_message) FILTER (WHERE state IN ('failed','outcome_unknown')), '')::text AS message
 FROM agent_deliveries WHERE run_id=sqlc.arg(run_id)::text::uuid;

-- name: FinishDeliveringAgentRun :execrows
UPDATE agent_runs SET state=sqlc.arg(state)::text, outcome_code=sqlc.narg(outcome_code)::text,
  outcome_message=sqlc.narg(outcome_message)::text, finished_at=now(), updated_at=now()
 WHERE id=sqlc.arg(run_id)::text::uuid AND state='delivering';

-- name: SupersedeReplacedFanoutDeliveries :exec
-- What still waits of the candidates that are not the winner any more.
UPDATE agent_deliveries d SET state='superseded', outcome_code='superseded', outcome_message='another winner was chosen', finished_at=now(), updated_at=now()
 FROM agent_run_fanout_members m
 WHERE m.fanout_run_id=sqlc.arg(fanout_run_id)::text::uuid AND m.role='candidate' AND m.run_id<>sqlc.arg(chosen_run_id)::text::uuid
  AND d.run_id=m.run_id AND d.state IN ('pending','reconciling');

-- name: ReplacedFanoutDeliverySending :one
SELECT EXISTS (SELECT 1 FROM agent_run_fanout_members m JOIN agent_deliveries d ON d.run_id=m.run_id
 WHERE m.fanout_run_id=sqlc.arg(fanout_run_id)::text::uuid AND m.role='candidate' AND m.run_id<>sqlc.arg(chosen_run_id)::text::uuid
  AND d.state='sending')::boolean;

-- name: ClearAgentRunCancel :exec
-- A candidate may succeed although its fan-out asked it to stop. Deliveries
-- never start for a run with a cancel request.
UPDATE agent_runs SET cancel_requested_at=NULL, updated_at=now() WHERE id=sqlc.arg(run_id)::text::uuid AND state='succeeded';

-- name: DeleteAgentRunDeliveries :exec
DELETE FROM agent_deliveries WHERE run_id=sqlc.arg(run_id)::text::uuid;

-- name: ListAgentRunDeliveries :many
SELECT destination,state,attempts,external_url,outcome_code,outcome_message,body_truncated,finished_at FROM agent_deliveries
 WHERE run_id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid ORDER BY ordinal;

-- name: SupersedeAgentDeliveries :many
-- A waiting delivery gives way to a newer one for the same destination
-- object that is still open or already delivered: the newer content wins.
UPDATE agent_deliveries d SET state='superseded', outcome_code='superseded',
  outcome_message='a later run''s delivery to the same destination replaced this one', finished_at=now(), updated_at=now()
 WHERE d.state IN ('pending','reconciling') AND EXISTS (SELECT 1 FROM agent_deliveries n
   WHERE n.idempotency_key=d.idempotency_key AND n.state IN ('pending','sending','reconciling','delivered')
   AND (n.created_at,n.id)>(d.created_at,d.id))
 RETURNING d.run_id::text AS run_id,d.destination,d.state;

-- name: CancelAgentDeliveries :many
-- Deliveries never start for a cancelled run (ADR-20261027090010 §4).
UPDATE agent_deliveries d SET state='cancelled', outcome_code='cancelled', outcome_message=NULL, finished_at=now(), updated_at=now()
 FROM agent_runs r WHERE r.id=d.run_id AND r.cancel_requested_at IS NOT NULL AND d.state IN ('pending','reconciling')
 RETURNING d.run_id::text AS run_id,d.destination,d.state;

-- name: ExpireAgentDeliveries :many
-- A send whose worker vanished may have written: it is reconciled, or ends
-- outcome_unknown once the window has closed. A delivery still waiting when
-- the window closes fails.
UPDATE agent_deliveries SET
  state=CASE WHEN deadline_at>now() THEN 'reconciling' WHEN state='pending' THEN 'failed' ELSE 'outcome_unknown' END,
  outcome_code=CASE WHEN deadline_at>now() THEN outcome_code WHEN state='pending' THEN 'delivery_timed_out' ELSE 'outcome_unknown' END,
  outcome_message=CASE WHEN deadline_at>now() THEN outcome_message WHEN state='pending'
    THEN 'the delivery window closed before the delivery succeeded'
    ELSE 'the delivery window closed before the destination confirmed the write' END,
  finished_at=CASE WHEN deadline_at>now() THEN NULL ELSE now() END,
  lease_token=NULL, lease_expires_at=NULL, updated_at=now()
 WHERE (state='sending' AND lease_expires_at<now()) OR (state IN ('pending','reconciling') AND deadline_at<=now())
 RETURNING run_id::text AS run_id,destination,state;

-- name: ClaimAgentDeliveries :many
-- Due deliveries, never two sends for one destination object at once. Rows
-- another replica holds are skipped, not waited on.
UPDATE agent_deliveries SET state='sending', lease_token=sqlc.arg(lease_token)::text,
  lease_expires_at=now()+make_interval(secs => sqlc.arg(ttl_seconds)::float8), attempts=attempts+1, updated_at=now()
 WHERE id IN (SELECT d.id FROM agent_deliveries d
   WHERE d.state IN ('pending','reconciling') AND d.next_attempt_at<=now() AND d.deadline_at>now() AND d.destination<>'email'
   AND NOT EXISTS (SELECT 1 FROM agent_deliveries o WHERE o.idempotency_key=d.idempotency_key AND o.state='sending')
   ORDER BY d.next_attempt_at, d.id LIMIT sqlc.arg(max_rows)::integer FOR UPDATE SKIP LOCKED)
 RETURNING id::text AS id,account_id::text AS account_id,run_id::text AS run_id,destination,idempotency_key,
  installation_id,repository,number,body,attempts,deadline_at,
  coalesce(bucket_id::text, '')::text AS bucket_id,coalesce(bucket_app_id::text, '')::text AS bucket_app_id,
  coalesce(object_prefix, '')::text AS object_prefix,
  coalesce((SELECT o.files FROM agent_run_outputs o WHERE o.run_id=agent_deliveries.run_id), '[]')::jsonb AS files,
  coalesce((SELECT ag.name FROM agent_runs r JOIN agents ag ON ag.id=r.agent_id WHERE r.id=agent_deliveries.run_id), '')::text AS agent_name,
  coalesce((SELECT r.checkout_commit FROM agent_runs r WHERE r.id=agent_deliveries.run_id
    AND lower(r.checkout_repository)=lower(agent_deliveries.repository)), '')::text AS commit_sha,
  coalesce((SELECT t.name FROM agent_mission_task_claims c JOIN agent_mission_teams t ON t.mission_id=c.mission_id
    WHERE c.run_id=agent_deliveries.run_id), '')::text AS team_name;

-- name: EndAgentDeliveryAttempt :one
-- Fenced on the attempt's lease: a worker that lost it changes nothing.
UPDATE agent_deliveries SET state=sqlc.arg(state)::text,
  next_attempt_at=now()+make_interval(secs => sqlc.arg(retry_seconds)::float8),
  outcome_code=sqlc.narg(outcome_code)::text, outcome_message=sqlc.narg(outcome_message)::text,
  external_id=coalesce(sqlc.narg(external_id)::text, external_id), external_url=coalesce(sqlc.narg(external_url)::text, external_url),
  finished_at=CASE WHEN sqlc.arg(state)::text IN ('pending','reconciling') THEN NULL ELSE now() END,
  lease_token=NULL, lease_expires_at=NULL, updated_at=now()
 WHERE id=sqlc.arg(delivery_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text AND state='sending'
 RETURNING run_id::text AS run_id;

-- name: ListSettleableAgentRuns :many
-- A delivering run with no open delivery left; normally settled by the
-- delivery that ended last, this catches any run that was missed.
SELECT r.id::text AS id FROM agent_runs r WHERE r.state='delivering'
 AND NOT EXISTS (SELECT 1 FROM agent_deliveries d WHERE d.run_id=r.id AND d.state IN ('pending','sending','reconciling'))
 ORDER BY r.updated_at LIMIT sqlc.arg(max_rows)::integer;

-- name: ResolveAgentDeliveryBucket :one
-- The app that owns one of the account's buckets, fixed when a version
-- declares a bucket delivery.
SELECT app_id::text AS app_id FROM object_buckets
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND id=sqlc.arg(bucket_id)::text::uuid AND state<>'deleted';

-- name: SettleCapturedEmailDeliveries :many
-- An email delivery ends with apid's mail outbox receipt: queued is
-- delivered, any other disposition fails. agentd only reads the receipt.
UPDATE agent_deliveries d SET state=CASE WHEN o.disposition='queued' THEN 'delivered' ELSE 'failed' END,
  outcome_code=CASE WHEN o.disposition='queued' THEN NULL ELSE 'mail_'||o.disposition END,
  outcome_message=CASE WHEN o.disposition='queued' THEN NULL WHEN o.disposition='unavailable'
    THEN 'the account has no address that receives mail' ELSE 'the mail outbox did not queue the summary' END,
  finished_at=now(), updated_at=now()
 FROM platform_mail_agent_run_observations o
 WHERE o.delivery_id=d.id AND d.destination='email' AND d.state='pending'
 RETURNING d.run_id::text AS run_id,d.destination,d.state;

-- name: WorkflowAgentRunFansOut :one
-- An event names one attempt of one step of one workflow run.
SELECT EXISTS (SELECT 1 FROM agent_run_fanouts f WHERE f.workflow_event=sqlc.arg(workflow_event)::text)::boolean;

-- name: ListUndeliveredWorkflowAgentRuns :many
-- ADR-20261027090010 §9: finished runs an automation's agent step admitted whose end
-- schedd has not delivered to the still-active workflow run. The workflow
-- event itself is the delivery receipt.
SELECT r.id::text AS id,r.account_id::text AS account_id,r.workflow_run_id::text AS workflow_run_id,
  r.workflow_step::text AS workflow_step,r.workflow_event::text AS workflow_event,r.state,r.outcome_code,r.outcome_message,o.result
 FROM agent_runs r LEFT JOIN agent_run_outputs o ON o.run_id=r.id
 WHERE r.workflow_run_id IS NOT NULL AND r.finished_at IS NOT NULL AND r.finished_at>now()-interval '7 days'
 AND EXISTS (SELECT 1 FROM workflow_runs w WHERE w.id=r.workflow_run_id AND w.status IN ('pending','running','awaiting_event'))
 AND NOT EXISTS (SELECT 1 FROM workflow_events e WHERE e.run_id=r.workflow_run_id AND e.event_name=r.workflow_event)
 ORDER BY r.finished_at,r.id LIMIT sqlc.arg(max_rows)::integer;

-- name: RevokeAgentCallbacks :one
-- ADR-20261030125501 §3: revoke every callback URL of a thread issued until now.
INSERT INTO agent_callback_revocations (endpoint_id, thread_id, account_id, revoked_at)
VALUES (sqlc.arg(endpoint_id)::text::uuid, sqlc.arg(thread_id)::text, sqlc.arg(account_id)::text::uuid, clock_timestamp())
ON CONFLICT (endpoint_id, thread_id) DO UPDATE SET revoked_at = clock_timestamp(), account_id = excluded.account_id
RETURNING revoked_at;

-- name: AgentCallbacksRevokedAt :one
SELECT revoked_at FROM agent_callback_revocations
 WHERE endpoint_id = sqlc.arg(endpoint_id)::text::uuid AND thread_id = sqlc.arg(thread_id)::text;

-- name: InsertAgentRunCallback :exec
-- ADR-20261030125501 §4: the thread and tool call a gregale_run run answers.
-- A retried invocation that found its run keeps the first link.
INSERT INTO agent_run_callbacks (run_id, account_id, endpoint_id, thread_id, tool_call_id, provider_call_id, issued_at)
VALUES (sqlc.arg(run_id)::text::uuid, sqlc.arg(account_id)::text::uuid, sqlc.arg(endpoint_id)::text::uuid,
  sqlc.arg(thread_id)::text, sqlc.arg(tool_call_id)::text, sqlc.narg(provider_call_id)::text, sqlc.arg(issued_at)::timestamptz)
ON CONFLICT (run_id) DO NOTHING;

-- name: ListUndeliveredAgentRunCallbacks :many
-- Finished gregale_run runs whose end apid has not yet published into their
-- thread. The mark is written after the publish, which is idempotent, so an
-- interrupted delivery is retried and lands once.
SELECT c.run_id::text AS run_id, c.account_id::text AS account_id, c.endpoint_id::text AS endpoint_id, c.thread_id,
  c.tool_call_id, c.provider_call_id, c.issued_at, r.state, r.outcome_code, r.outcome_message, o.result
 FROM agent_run_callbacks c JOIN agent_runs r ON r.id=c.run_id LEFT JOIN agent_run_outputs o ON o.run_id=c.run_id
 WHERE c.delivered_at IS NULL AND r.finished_at IS NOT NULL
 ORDER BY r.finished_at, c.run_id LIMIT sqlc.arg(max_rows)::integer;

-- name: MarkAgentRunCallbackDelivered :exec
UPDATE agent_run_callbacks SET delivered_at = now() WHERE run_id = sqlc.arg(run_id)::text::uuid AND delivered_at IS NULL;

-- name: ListCustomerModelIntegrations :many
-- ADR-20261223090000: the integrations an issue explanation may use.
SELECT id::text AS id, name, ai_provider::text AS ai_provider FROM outbound_integrations
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND enabled AND owner_kind='customer' AND ai_provider IN ('openai','anthropic')
 ORDER BY name, id LIMIT sqlc.arg(max_rows)::integer;

-- name: ActiveIssueRun :one
SELECT r.id::text AS id FROM agent_run_issues l JOIN agent_runs r ON r.id=l.run_id
 WHERE l.account_id=sqlc.arg(account_id)::text::uuid AND l.issue_id=sqlc.arg(issue_id)::text::uuid AND l.kind=sqlc.arg(kind)::text AND r.finished_at IS NULL
 ORDER BY l.created_at DESC LIMIT 1;

-- name: CountIssueRunsToday :one
SELECT count(*)::integer FROM agent_run_issues
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND kind=sqlc.arg(kind)::text AND created_at >= date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC';

-- name: InsertAgentRunIssue :exec
INSERT INTO agent_run_issues (run_id, account_id, app_id, issue_id, deployment_id, kind, explanation_run_id)
VALUES (sqlc.arg(run_id)::text::uuid, sqlc.arg(account_id)::text::uuid, sqlc.arg(app_id)::text::uuid,
  sqlc.arg(issue_id)::text::uuid, sqlc.narg(deployment_id)::text::uuid, sqlc.arg(kind)::text, sqlc.narg(explanation_run_id)::text::uuid);

-- name: ListIssueRuns :many
-- The newest explanations or fixes of an issue and of the issues merged into it.
SELECT l.run_id::text AS run_id, l.issue_id::text AS issue_id, coalesce(l.deployment_id::text,'')::text AS deployment_id, r.state, r.inputs,
  r.outcome_code, r.outcome_message, r.checkout_commit, r.checkout_repository, r.checkout_installation_id, r.queued_at, r.running_at, r.finished_at,
  o.result, o.files, coalesce(l.explanation_run_id::text,'')::text AS explanation_run_id, l.pull_request_number, l.pull_request_url,
  coalesce((SELECT sum(s.spent_millicents) FROM agent_run_ai_spend s WHERE s.run_id=l.run_id),0)::bigint AS spend_millicents,
  coalesce((SELECT bool_and(e.data->>'outcome'='error') FROM agent_run_events e WHERE e.run_id=l.run_id AND e.type='model_call'),false)::boolean AS model_failed
 FROM agent_run_issues l JOIN agent_runs r ON r.id=l.run_id LEFT JOIN agent_run_outputs o ON o.run_id=l.run_id
 WHERE l.account_id=sqlc.arg(account_id)::text::uuid AND l.app_id=sqlc.arg(app_id)::text::uuid
  AND l.issue_id::text=ANY(sqlc.arg(issue_ids)::text[]) AND l.kind=sqlc.arg(kind)::text
  AND (sqlc.narg(run_id)::text IS NULL OR l.run_id::text=sqlc.narg(run_id)::text)
 ORDER BY l.created_at DESC, l.run_id DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: SetIssueFixPullRequest :execrows
-- ADR-20261226173000: the draft pull request that holds a fix. The first one
-- recorded stays; an erased issue's fix records none.
UPDATE agent_run_issues SET pull_request_number=sqlc.arg(number)::bigint, pull_request_url=sqlc.arg(url)::text
 WHERE run_id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND kind='fix'
  AND issue_id IS NOT NULL AND (pull_request_number IS NULL OR pull_request_number=sqlc.arg(number)::bigint);

-- name: LockAgentGitHubSubscriptionEndpoint :exec
-- ADR-20261030125501 §4: serializes gregale_github_subscribe calls of one
-- endpoint, so its live subscriptions stay within the plan's limit.
SELECT pg_advisory_xact_lock(hashtextextended('agent-github-subscriptions:' || sqlc.arg(endpoint_id)::text, 0));

-- name: AgentGitHubSubscriptionByCall :one
SELECT id::text AS id, repository, event_types, expires_at FROM agent_github_subscriptions
 WHERE endpoint_id = sqlc.arg(endpoint_id)::text::uuid AND thread_id = sqlc.arg(thread_id)::text
   AND tool_call_id = sqlc.arg(tool_call_id)::text;

-- name: CountLiveAgentGitHubSubscriptions :one
SELECT count(*)::integer FROM agent_github_subscriptions
 WHERE endpoint_id = sqlc.arg(endpoint_id)::text::uuid AND expires_at > sqlc.arg(now)::timestamptz;

-- name: InsertAgentGitHubSubscription :one
INSERT INTO agent_github_subscriptions (account_id, endpoint_id, thread_id, tool_call_id, repository, event_types, issued_at, expires_at)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(endpoint_id)::text::uuid, sqlc.arg(thread_id)::text, sqlc.arg(tool_call_id)::text,
  sqlc.arg(repository)::text, sqlc.arg(event_types)::text[], sqlc.arg(issued_at)::timestamptz, sqlc.arg(expires_at)::timestamptz)
RETURNING id::text AS id;

-- name: ListLiveAgentGitHubSubscriptions :many
-- The live subscriptions of one account to one repository's event type.
SELECT id::text AS id, endpoint_id::text AS endpoint_id, thread_id, tool_call_id, issued_at
 FROM agent_github_subscriptions
 WHERE account_id = sqlc.arg(account_id)::text::uuid AND repository = sqlc.arg(repository)::text
   AND sqlc.arg(event_type)::text = ANY (event_types) AND expires_at > sqlc.arg(now)::timestamptz
 ORDER BY created_at, id LIMIT sqlc.arg(max_rows)::integer;

-- name: DeleteExpiredAgentGitHubSubscriptions :execrows
DELETE FROM agent_github_subscriptions WHERE id IN (
  SELECT id FROM agent_github_subscriptions WHERE expires_at < sqlc.arg(before)::timestamptz
   ORDER BY expires_at LIMIT sqlc.arg(max_rows)::integer);

-- name: AgentCallbackClock :one
-- ADR-20261030125501 §3: the clock RevokeAgentCallbacks records, read when a
-- callback URL is issued so issue and revocation compare on one clock.
SELECT clock_timestamp()::timestamptz AS now;

-- name: CountQueuedSandboxSessions :one
-- ADR-20261027090013 §7: queued sessions share AgentRunQueuedPerAccount with queued runs.
SELECT count(*)::integer FROM sandbox_sessions WHERE account_id=sqlc.arg(account_id)::text::uuid AND state='queued';

-- name: CountOpenSandboxSessionsByKey :one
-- ADR-20261213183141 §1: the sessions an agent connection created that have
-- not ended. Locks nothing; the caller holds the account's admission lock.
SELECT count(*)::integer FROM sandbox_sessions
 WHERE created_by_key_id=sqlc.arg(key_id)::text::uuid AND closed_at IS NULL;

-- name: CountOpenSandboxSessionsByRunTokens :one
-- ADR-20261213183141 §2: the open sessions one keyless CI run's tokens
-- created.
SELECT count(*)::integer FROM sandbox_sessions
 WHERE created_by_key_id=sqlc.arg(key_id)::text::uuid AND closed_at IS NULL
   AND created_by_run_token_id = ANY(sqlc.arg(token_ids)::uuid[]);

-- name: LockReadySandboxRegistryImage :one
-- Keep the job revision stable until admission publishes its independent pin.
SELECT image_storage_key::text AS storage_key FROM jobs
 WHERE id=sqlc.arg(job_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid
   AND status <> 'deleted' AND image_ref=sqlc.arg(image_ref)::text
   AND image_materialization_status='ready' AND image_storage_key <> ''
 FOR SHARE;

-- name: InsertSandboxSession :one
INSERT INTO sandbox_sessions (account_id,tenant_id,kind,preset,ram_mb,network_mode,idle_timeout_sec,expires_at,labels,workspace_snapshot_id,
  image_ref,image_job_id,template_id,browser,task_kind,task_url,task_max_chars,egress_allow,egress_deny,egress_report_allow,egress_report_deny,network_policy_id,network_policy_revision,own_egress_allow,own_egress_deny,own_egress_report,vcpu,volume_gb,desktop_resolution,egress_proxy_id,static_egress,
  max_actions,locale,timezone,geo_latitude,geo_longitude,geo_accuracy_m,device,viewport_width,viewport_height,viewport_scale,viewport_mobile,user_agent,
  browser_capture_bodies,browser_payment_frames,browser_signed_requests,browser_dialogs,browser_request_rules,browser_request_rules_revision,browser_request_rules_applied,docker,requires_app_read,pinned_template_rootfs_key,pinned_template_start_cmd,pinned_template_ready_cmd,pinned_template_ready_timeout_s,pinned_registry_rootfs_key,
  template_build_id,template_start_cmd,template_ready_cmd,template_ready_timeout_s,
  credentials_sealed,credentials_set,credentials,created_by_key_id,created_by_run_token_id,lifetime_sec,name,identity_name,paused_retention_sec)
VALUES (sqlc.arg(account_id)::text::uuid,sqlc.narg(tenant_id)::text::uuid,sqlc.arg(kind)::text,sqlc.arg(preset)::text,
  sqlc.arg(ram_mb)::integer,sqlc.arg(network_mode)::text,sqlc.arg(idle_timeout_sec)::integer,sqlc.arg(expires_at)::timestamptz,
  sqlc.arg(labels)::jsonb,sqlc.narg(workspace_snapshot_id)::text::uuid,sqlc.narg(image_ref)::text,sqlc.narg(image_job_id)::text::uuid,
  sqlc.narg(template_id)::text::uuid,sqlc.arg(browser)::boolean,sqlc.narg(task_kind)::text,sqlc.narg(task_url)::text,
  sqlc.narg(task_max_chars)::integer,sqlc.narg(egress_allow)::text[],sqlc.narg(egress_deny)::text[],
  sqlc.narg(egress_report_allow)::text[],sqlc.narg(egress_report_deny)::text[],
  sqlc.narg(network_policy_id)::text::uuid,sqlc.arg(network_policy_revision)::bigint,sqlc.narg(own_egress_allow)::text[],sqlc.narg(own_egress_deny)::text[],sqlc.arg(own_egress_report)::boolean,
  sqlc.narg(vcpu)::smallint,sqlc.narg(volume_gb)::integer,sqlc.narg(desktop_resolution)::text,sqlc.narg(egress_proxy_id)::text::uuid,sqlc.narg(static_egress)::text,
  sqlc.narg(max_actions)::integer,sqlc.narg(locale)::text,sqlc.narg(timezone)::text,sqlc.narg(geo_latitude)::double precision,
  sqlc.narg(geo_longitude)::double precision,sqlc.narg(geo_accuracy_m)::integer,sqlc.narg(device)::text,
  sqlc.narg(viewport_width)::integer,sqlc.narg(viewport_height)::integer,sqlc.narg(viewport_scale)::double precision,
  sqlc.narg(viewport_mobile)::boolean,sqlc.narg(user_agent)::text,sqlc.arg(browser_capture_bodies)::boolean,sqlc.arg(browser_payment_frames)::boolean,sqlc.arg(browser_signed_requests)::boolean,sqlc.narg(browser_dialogs)::text,sqlc.narg(browser_request_rules)::jsonb,
  -- Create-time rules are revision 1, and the guest runs them from its
  -- first page (ADR-20261214102716 §3).
  (CASE WHEN sqlc.narg(browser_request_rules)::jsonb IS NULL THEN 0 ELSE 1 END)::bigint,
  (CASE WHEN sqlc.narg(browser_request_rules)::jsonb IS NULL THEN 0 ELSE 1 END)::bigint,sqlc.arg(docker)::boolean,sqlc.arg(requires_app_read)::boolean,
  sqlc.narg(pinned_template_rootfs_key)::text,sqlc.narg(pinned_template_start_cmd)::text,
  sqlc.narg(pinned_template_ready_cmd)::text,sqlc.narg(pinned_template_ready_timeout_s)::integer,sqlc.narg(pinned_registry_rootfs_key)::text,
  sqlc.narg(template_build_id)::text::uuid,sqlc.narg(template_start_cmd)::text,
  sqlc.narg(template_ready_cmd)::text,sqlc.narg(template_ready_timeout_s)::integer,
  sqlc.narg(credentials_sealed)::bytea,sqlc.narg(credentials_set)::text::uuid,sqlc.narg(credentials)::jsonb,
  sqlc.narg(created_by_key_id)::text::uuid,sqlc.narg(created_by_run_token_id)::text::uuid,sqlc.narg(lifetime_sec)::integer,sqlc.narg(name)::text,sqlc.narg(identity_name)::text,sqlc.narg(paused_retention_sec)::bigint)
RETURNING id::text AS id;

-- name: CountPersistentSandboxSessions :one
-- An account's persistent sessions that have not ended, paused or not
-- (SandboxPersistentMax, ADR-20261122132055 §6).
SELECT count(*)::bigint FROM sandbox_sessions
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND kind='persistent'
 AND state IN ('queued','starting','ready','frozen','pausing','paused','resuming');

-- name: GetSandboxSession :one
SELECT id::text AS id,coalesce(name, '')::text AS name,account_id::text AS account_id,coalesce(tenant_id::text, '')::text AS tenant_id,kind,preset,ram_mb,network_mode,state,
  idle_timeout_sec,coalesce(lifetime_sec, 0)::integer AS lifetime_sec,coalesce(paused_retention_sec, 0)::bigint AS paused_retention_sec,expires_at,labels,outcome_code,outcome_message,close_requested_at,last_activity_at,created_at,updated_at,closed_at,
  coalesce(node_id, '')::text AS node_id,coalesce(instance_id, '')::text AS instance_id,
  coalesce(workspace_snapshot_id::text, '')::text AS workspace_snapshot_id, coalesce(image_ref, '')::text AS image_ref, browser,
  coalesce(desktop_resolution, '')::text AS desktop_resolution,
  coalesce(egress_allow, '{}')::text[] AS egress_allow, coalesce(egress_deny, '{}')::text[] AS egress_deny,
  coalesce(egress_report_allow, '{}')::text[] AS egress_report_allow, coalesce(egress_report_deny, '{}')::text[] AS egress_report_deny,
  coalesce(vcpu, 0)::integer AS vcpu, coalesce(volume_gb, 0)::integer AS volume_gb, pause_requested_at, resume_requested_at,
  paused_at, coalesce(durability, '')::text AS durability, resumed_cold, coalesce(forked_from::text, '')::text AS forked_from, coalesce(checkpoint_id::text, '')::text AS checkpoint_id,
  coalesce(locale, '')::text AS locale, coalesce(timezone, '')::text AS timezone, geo_latitude, geo_longitude, geo_accuracy_m,
  coalesce(device, '')::text AS device, viewport_width, viewport_height, viewport_scale, viewport_mobile,
  coalesce(user_agent, '')::text AS user_agent, browser_capture_bodies, browser_payment_frames, browser_signed_requests, coalesce(browser_dialogs, '')::text AS browser_dialogs, docker,
  coalesce(browser_request_rules, '{}'::jsonb)::jsonb AS browser_request_rules, browser_request_rules_revision, browser_request_rules_applied,
  requires_app_read, coalesce(credentials, '[]'::jsonb)::jsonb AS credentials,
  coalesce(created_by_key_id::text, '')::text AS created_by_key_id, coalesce(static_egress, '')::text AS static_egress,
  record, coalesce(max_actions, 0)::integer AS max_actions, coalesce(identity_name, '')::text AS identity_name,
  coalesce((SELECT ep.name FROM sandbox_egress_proxies ep WHERE ep.id=sandbox_sessions.egress_proxy_id), '')::text AS egress_proxy,
  coalesce((SELECT np.name FROM sandbox_network_policies np WHERE np.id=sandbox_sessions.network_policy_id), '')::text AS network_policy,
  coalesce(own_egress_allow, '{}')::text[] AS own_egress_allow, coalesce(own_egress_deny, '{}')::text[] AS own_egress_deny, own_egress_report,
  -- ADR-20261122132055 §8: what the session keeps stored (4194304 is
  -- volbackup.ChunkBytes).
  (coalesce((SELECT c.mem_bytes + c.vmstate_bytes FROM sandbox_session_captures c
    WHERE c.session_id=sandbox_sessions.id AND c.state='live' AND c.purpose='pause'), 0)::bigint
  + coalesce((SELECT b.data_chunks::bigint * 4194304 FROM sandbox_volumes v JOIN sandbox_volume_backups b ON b.id=v.latest_backup_id
    WHERE v.session_id=sandbox_sessions.id AND b.state <> 'deleted'), 0)::bigint)::bigint AS stored_bytes,
  -- ADR-20261224185300: what the session's pause capture holds, '' without one.
  coalesce((SELECT CASE WHEN c.disk_only THEN 'filesystem' ELSE 'full' END FROM sandbox_session_captures c
    WHERE c.session_id=sandbox_sessions.id AND c.state='live' AND c.purpose='pause'), '')::text AS pause_mode
 FROM sandbox_sessions WHERE id=sqlc.arg(session_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid;

-- name: ListSandboxSessions :many
-- Newest first; a page continues before the (created_at, id) of the last row.
SELECT id::text AS id,coalesce(name, '')::text AS name,account_id::text AS account_id,coalesce(tenant_id::text, '')::text AS tenant_id,kind,preset,ram_mb,network_mode,state,
  idle_timeout_sec,coalesce(lifetime_sec, 0)::integer AS lifetime_sec,coalesce(paused_retention_sec, 0)::bigint AS paused_retention_sec,expires_at,labels,outcome_code,outcome_message,close_requested_at,last_activity_at,created_at,updated_at,closed_at,
  coalesce(node_id, '')::text AS node_id,coalesce(instance_id, '')::text AS instance_id,
  coalesce(workspace_snapshot_id::text, '')::text AS workspace_snapshot_id, coalesce(image_ref, '')::text AS image_ref, browser,
  coalesce(desktop_resolution, '')::text AS desktop_resolution,
  coalesce(egress_allow, '{}')::text[] AS egress_allow, coalesce(egress_deny, '{}')::text[] AS egress_deny,
  coalesce(egress_report_allow, '{}')::text[] AS egress_report_allow, coalesce(egress_report_deny, '{}')::text[] AS egress_report_deny,
  coalesce(vcpu, 0)::integer AS vcpu, coalesce(volume_gb, 0)::integer AS volume_gb, pause_requested_at, resume_requested_at,
  paused_at, coalesce(durability, '')::text AS durability, resumed_cold, coalesce(forked_from::text, '')::text AS forked_from, coalesce(checkpoint_id::text, '')::text AS checkpoint_id,
  coalesce(locale, '')::text AS locale, coalesce(timezone, '')::text AS timezone, geo_latitude, geo_longitude, geo_accuracy_m,
  coalesce(device, '')::text AS device, viewport_width, viewport_height, viewport_scale, viewport_mobile,
  coalesce(user_agent, '')::text AS user_agent, browser_capture_bodies, browser_payment_frames, browser_signed_requests, coalesce(browser_dialogs, '')::text AS browser_dialogs, docker,
  coalesce(browser_request_rules, '{}'::jsonb)::jsonb AS browser_request_rules, browser_request_rules_revision, browser_request_rules_applied,
  requires_app_read, coalesce(credentials, '[]'::jsonb)::jsonb AS credentials,
  coalesce(created_by_key_id::text, '')::text AS created_by_key_id, coalesce(static_egress, '')::text AS static_egress,
  record, coalesce(max_actions, 0)::integer AS max_actions, coalesce(identity_name, '')::text AS identity_name,
  coalesce((SELECT ep.name FROM sandbox_egress_proxies ep WHERE ep.id=sandbox_sessions.egress_proxy_id), '')::text AS egress_proxy,
  coalesce((SELECT np.name FROM sandbox_network_policies np WHERE np.id=sandbox_sessions.network_policy_id), '')::text AS network_policy,
  coalesce(own_egress_allow, '{}')::text[] AS own_egress_allow, coalesce(own_egress_deny, '{}')::text[] AS own_egress_deny, own_egress_report,
  -- ADR-20261122132055 §8: what the session keeps stored (4194304 is
  -- volbackup.ChunkBytes).
  (coalesce((SELECT c.mem_bytes + c.vmstate_bytes FROM sandbox_session_captures c
    WHERE c.session_id=sandbox_sessions.id AND c.state='live' AND c.purpose='pause'), 0)::bigint
  + coalesce((SELECT b.data_chunks::bigint * 4194304 FROM sandbox_volumes v JOIN sandbox_volume_backups b ON b.id=v.latest_backup_id
    WHERE v.session_id=sandbox_sessions.id AND b.state <> 'deleted'), 0)::bigint)::bigint AS stored_bytes,
  -- ADR-20261224185300: what the session's pause capture holds, '' without one.
  coalesce((SELECT CASE WHEN c.disk_only THEN 'filesystem' ELSE 'full' END FROM sandbox_session_captures c
    WHERE c.session_id=sandbox_sessions.id AND c.state='live' AND c.purpose='pause'), '')::text AS pause_mode
 FROM sandbox_sessions
 WHERE account_id=sqlc.arg(account_id)::text::uuid
 AND (sqlc.narg(state)::text IS NULL OR state=sqlc.narg(state)::text)
 AND (sqlc.narg(created_by_key_id)::text IS NULL OR created_by_key_id=sqlc.narg(created_by_key_id)::text::uuid)
 AND (sqlc.narg(before_created_at)::timestamptz IS NULL OR (created_at, id) < (sqlc.narg(before_created_at)::timestamptz, sqlc.narg(before_id)::text::uuid))
 ORDER BY created_at DESC, id DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: OpenSandboxSessionNamed :one
-- The account's open session of a name (ADR-20261224200000 §1): the
-- predicate of sandbox_sessions_account_name_open_idx.
SELECT id::text AS id FROM sandbox_sessions
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND name=sqlc.arg(name)::text
 AND close_requested_at IS NULL AND state NOT IN ('closed','expired','failed');

-- name: WarnSandboxSessionExpiring :execrows
-- Records the end a held session is warned about; the trigger publishes
-- sandbox.expiring once per end (ADR-20261224200000 §2).
UPDATE sandbox_sessions SET expiring_at=sqlc.arg(expiring_at)::timestamptz, expiring_reason=sqlc.arg(reason)::text
 WHERE id=sqlc.arg(session_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text
 AND close_requested_at IS NULL AND state IN ('ready','frozen')
 AND expiring_at IS DISTINCT FROM sqlc.arg(expiring_at)::timestamptz;

-- name: UpdateSandboxSessionTimeouts :execrows
-- A live session's idle timeout and end; a terminal one is unchanged. A new
-- lifetime moves the end by its difference from the stored one, so a claim
-- that re-based the end meanwhile is kept; a row without a stored lifetime
-- takes the end the caller computed from its creation.
UPDATE sandbox_sessions SET idle_timeout_sec=sqlc.arg(idle_timeout_sec)::integer,
  expires_at=CASE WHEN lifetime_sec IS NULL THEN sqlc.arg(expires_at)::timestamptz
    WHEN sqlc.narg(lifetime_sec)::integer IS NULL THEN expires_at
    ELSE expires_at+make_interval(secs=>(sqlc.narg(lifetime_sec)::integer-lifetime_sec)::double precision) END,
  lifetime_sec=CASE WHEN lifetime_sec IS NULL THEN NULL ELSE coalesce(sqlc.narg(lifetime_sec)::integer, lifetime_sec) END,
  updated_at=now()
 WHERE id=sqlc.arg(session_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid
 AND state IN ('queued','starting','ready','frozen');

-- name: SetSandboxPausedRetention :execrows
-- How long a persistent session is kept while paused (ADR-20261227171500);
-- NULL is the plan's. A paused session's clock starts again from now, and so
-- does a resuming one's, which goes back to paused if its resume fails. A
-- running one's expires_at is its next pause and stays.
UPDATE sandbox_sessions SET paused_retention_sec=sqlc.narg(paused_retention_sec)::bigint,
  expires_at=CASE WHEN state IN ('paused','resuming')
    THEN now()+make_interval(secs=>coalesce(sqlc.narg(paused_retention_sec)::bigint, sqlc.arg(plan_retention_sec)::bigint)::double precision)
    ELSE expires_at END,
  updated_at=now()
 WHERE id=sqlc.arg(session_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid
 AND kind='persistent' AND close_requested_at IS NULL AND state NOT IN ('closed','expired','failed');

-- name: CloseQueuedSandboxSession :execrows
-- No VM exists yet, so apid closes a queued session itself.
UPDATE sandbox_sessions SET state='closed', outcome_code='closed', closed_at=now(), updated_at=now()
 WHERE id=sqlc.arg(session_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND state='queued';

-- name: RequestSandboxSessionClose :execrows
-- A claimed session is agentd's: apid records the request, and agentd tears
-- the VM down and closes it.
UPDATE sandbox_sessions SET close_requested_at=coalesce(close_requested_at, now()), updated_at=now()
 WHERE id=sqlc.arg(session_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid
 AND state IN ('starting','ready','frozen','pausing','paused','resuming');

-- name: CloseQueuedSandboxSessionsByKey :many
-- ADR-20261209153953 §2: a revoked or over-budget key's queued sessions have
-- no VM yet, so apid closes them itself with the reason.
UPDATE sandbox_sessions SET state='closed', outcome_code=sqlc.arg(outcome_code)::text,
  outcome_message=sqlc.arg(outcome_message)::text, closed_at=now(), updated_at=now()
 WHERE created_by_key_id=sqlc.arg(key_id)::text::uuid AND state='queued'
RETURNING id::text AS id, account_id::text AS account_id;

-- name: CloseQueuedSandboxSessionsByAccount :many
-- An operator closes every session of an account (the sandbox beta runbook):
-- queued sessions have no VM yet, so apid closes them itself.
UPDATE sandbox_sessions SET state='closed', outcome_code=sqlc.arg(outcome_code)::text,
  outcome_message=sqlc.arg(outcome_message)::text, closed_at=now(), updated_at=now()
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND state='queued'
RETURNING id::text AS id, account_id::text AS account_id;

-- name: RequestSandboxSessionsCloseByAccount :many
-- The account's claimed sessions, paused ones included, are agentd's: apid
-- asks for their close with the operator's reason; a session already asked is
-- not returned again.
UPDATE sandbox_sessions SET close_requested_at=now(), close_reason_code=NULLIF(sqlc.arg(outcome_code)::text, ''),
  close_reason_message=NULLIF(sqlc.arg(outcome_message)::text, ''), updated_at=now()
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND close_requested_at IS NULL
 AND state IN ('starting','ready','frozen','pausing','paused','resuming')
RETURNING id::text AS id, account_id::text AS account_id;

-- name: ListFreeQuotaSuspendedAccountsWithRunningSandboxSessions :many
-- ADR-20261214155209 amendment 1, decision 2: accounts (or organizations)
-- meterd suspended for a used-up Free allowance that still have a session
-- StopAccountSandboxesForAllowance would act on.
SELECT DISTINCT sb.account_id::text AS account_id FROM sandbox_sessions sb
 WHERE sb.closed_at IS NULL AND sb.close_requested_at IS NULL
 AND (sb.state='queued'
   OR (sb.kind<>'persistent' AND sb.state IN ('starting','ready','frozen','resuming'))
   OR (sb.kind='persistent' AND sb.state IN ('ready','frozen') AND sb.pause_requested_at IS NULL))
 AND (EXISTS (SELECT 1 FROM accounts a WHERE a.id=sb.account_id AND a.status='suspended' AND a.suspended_reason='free_quota')
   OR EXISTS (SELECT 1 FROM orgs o WHERE o.id=sb.account_id AND NOT o.personal_org AND o.status='suspended' AND o.suspended_reason='free_quota'))
 LIMIT sqlc.arg(max_rows)::integer;

-- name: ListBlockedAccountsWithRunningSandboxSessions :many
-- ADR-20261224160500: accounts (or organizations) under an abuse hold,
-- waiting for deletion or suspended for another reason than a used-up Free
-- allowance, that still have a session StopAccountSandboxes would act on.
-- The reason is the outcome_code of the sessions it closes.
SELECT DISTINCT sb.account_id::text AS account_id, b.reason::text AS reason
 FROM sandbox_sessions sb JOIN (
  SELECT a.id, CASE WHEN a.abuse_hold_at IS NOT NULL THEN 'account_abuse_hold'
    WHEN a.status='deleted_pending' THEN 'account_deleted' ELSE 'account_suspended' END AS reason
   FROM accounts a WHERE a.abuse_hold_at IS NOT NULL OR a.status='deleted_pending'
    OR (a.status='suspended' AND a.suspended_reason IS DISTINCT FROM 'free_quota')
  UNION ALL
  SELECT o.id, CASE WHEN o.abuse_hold_at IS NOT NULL THEN 'account_abuse_hold'
    WHEN o.deleted_pending OR o.status='deleted_pending' THEN 'account_deleted' ELSE 'account_suspended' END
   FROM orgs o WHERE NOT o.personal_org AND (o.abuse_hold_at IS NOT NULL OR o.deleted_pending OR o.status='deleted_pending'
    OR (o.status='suspended' AND o.suspended_reason IS DISTINCT FROM 'free_quota'))
 ) b ON b.id=sb.account_id
 WHERE sb.closed_at IS NULL AND sb.close_requested_at IS NULL
 AND (sb.state='queued'
   OR (sb.kind<>'persistent' AND sb.state IN ('starting','ready','frozen','resuming'))
   OR (sb.kind='persistent' AND sb.state IN ('ready','frozen') AND sb.pause_requested_at IS NULL))
 LIMIT sqlc.arg(max_rows)::integer;

-- name: ListSpendCapHeldAccountsWithRunningSandboxSessions :many
-- ADR-20261214155209 amendment 4: accounts (or organizations) with a spend
-- cap hold for the current UTC month that still have a session
-- StopAccountSandboxes would act on. The caller checks the hold against the
-- account's cap in effect: stored_cap_cents is -1 when the account stores none
-- and its plan's default applies.
SELECT DISTINCT sb.account_id::text AS account_id, h.cap_cents, h.observed_cents,
  coalesce(a.overage_cap_cents, o.overage_cap_cents, -1)::bigint AS stored_cap_cents,
  coalesce(a.plan, o.plan, '')::text AS plan
 FROM sandbox_sessions sb
 JOIN account_spend_cap_holds h ON h.account_id=sb.account_id
  AND h.month=date_trunc('month', timezone('UTC', now()))::date
 LEFT JOIN accounts a ON a.id=h.account_id
 LEFT JOIN orgs o ON o.id=h.account_id AND NOT o.personal_org
 WHERE sb.closed_at IS NULL AND sb.close_requested_at IS NULL
 AND (sb.state='queued'
   OR (sb.kind<>'persistent' AND sb.state IN ('starting','ready','frozen','resuming'))
   OR (sb.kind='persistent' AND sb.state IN ('ready','frozen') AND sb.pause_requested_at IS NULL))
 LIMIT sqlc.arg(max_rows)::integer;

-- name: GetAccountSpendCapHold :one
-- The account's (or organization's) spend cap hold for the current UTC
-- month, as meterd wrote it, with the cap the account stores (-1: none, its
-- plan's default applies) and its plan.
SELECT h.cap_cents, h.observed_cents,
  coalesce(a.overage_cap_cents, o.overage_cap_cents, -1)::bigint AS stored_cap_cents,
  coalesce(a.plan, o.plan, '')::text AS plan
 FROM account_spend_cap_holds h
 LEFT JOIN accounts a ON a.id=h.account_id
 LEFT JOIN orgs o ON o.id=h.account_id AND NOT o.personal_org
 WHERE h.account_id=sqlc.arg(account_id)::text::uuid
  AND h.month=date_trunc('month', timezone('UTC', now()))::date;

-- name: SandboxAccountBlocked :one
-- ADR-20261224160500: whether the account (or organization) is suspended,
-- held for abuse or waiting for deletion. agentd starts none of its sessions.
SELECT (EXISTS (SELECT 1 FROM accounts a WHERE a.id=sqlc.arg(account_id)::text::uuid
    AND (a.status IN ('suspended','deleted_pending') OR a.abuse_hold_at IS NOT NULL))
  OR EXISTS (SELECT 1 FROM orgs o WHERE o.id=sqlc.arg(account_id)::text::uuid AND NOT o.personal_org
    AND (o.status IN ('suspended','deleted_pending') OR o.deleted_pending OR o.abuse_hold_at IS NOT NULL)))::boolean AS blocked;

-- name: StopSandboxSessionForAbuse :one
-- ADR-20261112121456 amendment 2: schedd stops the one session whose VM
-- reached an egress abuse ceiling. A session that keeps nothing is asked to
-- close with the reason; a persistent one is asked to pause. No row means
-- the session is not running or was asked within repeat_seconds, so two
-- schedds that see one signal count it once.
UPDATE sandbox_sessions SET
  close_requested_at=CASE WHEN kind='persistent' THEN close_requested_at ELSE now() END,
  close_reason_code=CASE WHEN kind='persistent' THEN close_reason_code ELSE sqlc.arg(outcome_code)::text END,
  close_reason_message=CASE WHEN kind='persistent' THEN close_reason_message ELSE sqlc.arg(outcome_message)::text END,
  pause_requested_at=CASE WHEN kind='persistent' THEN now() ELSE pause_requested_at END,
  resume_requested_at=CASE WHEN kind='persistent' THEN NULL ELSE resume_requested_at END,
  updated_at=now()
 WHERE id=sqlc.arg(session_id)::text::uuid AND close_requested_at IS NULL
 AND ((kind<>'persistent' AND state IN ('starting','ready','frozen','resuming'))
   OR (kind='persistent' AND state IN ('ready','frozen')
     AND (pause_requested_at IS NULL OR pause_requested_at <= now()-make_interval(secs=>sqlc.arg(repeat_seconds)::double precision))))
RETURNING account_id::text AS account_id;

-- name: RecordSandboxAbuseStrike :exec
-- The stop's strike (ADR-20261113133500), in the stop's transaction.
INSERT INTO account_abuse_strikes (account_id, reason, struck_at)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(reason)::text, now());

-- name: HoldStruckAccount :one
-- Places the ADR-361 account abuse hold on an account (or organization) with
-- hold_strikes strikes within the window, unless it is held. It runs in the
-- stop's transaction and once more after it, so of two strikes committed at
-- once the later call sees both.
WITH struck AS (
  SELECT count(*) AS strikes FROM account_abuse_strikes s
   WHERE s.account_id=sqlc.arg(account_id)::text::uuid AND s.struck_at > now()-make_interval(secs=>sqlc.arg(window_seconds)::double precision)
), held_account AS (
  UPDATE accounts a SET abuse_hold_at=now(), abuse_hold_reason=sqlc.arg(reason)::text FROM struck
   WHERE a.id=sqlc.arg(account_id)::text::uuid AND a.abuse_hold_at IS NULL AND struck.strikes >= sqlc.arg(hold_strikes)::integer RETURNING a.id
), held_org AS (
  UPDATE orgs o SET abuse_hold_at=now(), abuse_hold_reason=sqlc.arg(reason)::text, updated_at=now() FROM struck
   WHERE o.id=sqlc.arg(account_id)::text::uuid AND NOT o.personal_org AND o.abuse_hold_at IS NULL
   AND struck.strikes >= sqlc.arg(hold_strikes)::integer RETURNING o.id
)
SELECT (EXISTS (SELECT 1 FROM held_account) OR EXISTS (SELECT 1 FROM held_org))::boolean AS held;

-- name: PruneAbuseStrikes :exec
-- As abusestrikes' PruneStrikes: strikes past the window never count again.
DELETE FROM account_abuse_strikes WHERE struck_at <= now()-make_interval(secs=>sqlc.arg(window_seconds)::double precision);

-- name: RequestRunningSandboxSessionsCloseByAccount :many
-- The account's running sessions that keep nothing (not persistent) are
-- asked to close with the reason; a session already asked is not returned
-- again. Persistent sessions are paused instead
-- (RequestPersistentSandboxSessionsPauseByAccount).
UPDATE sandbox_sessions SET close_requested_at=now(), close_reason_code=NULLIF(sqlc.arg(outcome_code)::text, ''),
  close_reason_message=NULLIF(sqlc.arg(outcome_message)::text, ''), updated_at=now()
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND close_requested_at IS NULL
 AND kind<>'persistent' AND state IN ('starting','ready','frozen','resuming')
RETURNING id::text AS id, account_id::text AS account_id;

-- name: RequestPersistentSandboxSessionsPauseByAccount :many
-- The account's running persistent sessions are asked to pause, as
-- RequestSandboxSessionPause: their disk and memory are kept.
UPDATE sandbox_sessions SET pause_requested_at=now(), resume_requested_at=NULL, updated_at=now()
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND kind='persistent' AND state IN ('ready','frozen')
 AND pause_requested_at IS NULL AND close_requested_at IS NULL
RETURNING id::text AS id, account_id::text AS account_id;

-- name: RequestSandboxSessionsCloseByKey :many
-- ADR-20261209153953 §2: the key's claimed sessions are agentd's, so apid
-- asks for their close with the reason their end records (amendment 1); a
-- session already asked is not returned again.
UPDATE sandbox_sessions SET close_requested_at=now(), close_reason_code=NULLIF(sqlc.arg(outcome_code)::text, ''),
  close_reason_message=NULLIF(sqlc.arg(outcome_message)::text, ''), updated_at=now()
 WHERE created_by_key_id=sqlc.arg(key_id)::text::uuid AND close_requested_at IS NULL
 AND state IN ('starting','ready','frozen','pausing','paused','resuming')
RETURNING id::text AS id, account_id::text AS account_id;

-- name: ListDeadKeysWithOpenSandboxSessions :many
-- ADR-20261209153953 §2: keys revoked or past their expiry that still have a
-- session open and not yet asked to close (a rotation's old key, a lapsed
-- expiry, a revocation another apid answered).
SELECT DISTINCT sb.created_by_key_id::text AS key_id
 FROM sandbox_sessions sb JOIN api_keys k ON k.id=sb.created_by_key_id
 WHERE sb.created_by_key_id IS NOT NULL AND sb.closed_at IS NULL AND sb.close_requested_at IS NULL
 AND (k.status='revoked' OR (k.expires_at IS NOT NULL AND k.expires_at <= now()))
 LIMIT sqlc.arg(max_rows)::integer;

-- name: TryLockSandboxBudgetCharging :one
-- ADR-20261209153953 §3: one apid charges at a time, for the transaction.
SELECT pg_try_advisory_xact_lock(hashtext('sandbox_session_budget_charges'))::boolean AS locked;

-- name: TryLockSandboxVolumeChunks :one
-- ADR-20261227150000 §3: one agentd collects an account's volume chunks at a
-- time, for the transaction, which idles meanwhile.
SELECT pg_try_advisory_xact_lock(hashtextextended('sandbox-volume-chunks:' || sqlc.arg(account_id)::text, 0))::boolean AS locked,
 set_config('idle_in_transaction_session_timeout', '0', true)::text AS idle_timeout;

-- name: ChargeSandboxSessionBudgets :many
-- ADR-20261209153953 §3: adds each agent-key session's measured use not yet
-- charged to its key's spend for the current UTC month, and returns the keys
-- charged. Use is priced at rate_millicents per GB-hour of billable private
-- memory (3686400000 MB-ms per GB-hour). Sessions closed more than a day ago
-- were charged before.
WITH totals AS (
  SELECT sb.id AS sandbox_id, sb.created_by_key_id AS key_id, k.account_id,
    (u.billable_mb_ms * sqlc.arg(rate_millicents)::bigint / 3686400000)::bigint AS total,
    (u.billable_mb_ms * sqlc.arg(rate_millicents)::bigint / 3686400000)::bigint - coalesce(c.charged_millicents, 0) AS delta
  FROM sandbox_session_usage u
  JOIN sandbox_sessions sb ON sb.id=u.sandbox_id
  JOIN api_keys k ON k.id=sb.created_by_key_id
  LEFT JOIN sandbox_session_budget_charges c ON c.sandbox_id=sb.id
  WHERE sb.created_by_key_id IS NOT NULL
  AND (sqlc.arg(agent_scope)::text = ANY(k.scopes) OR k.label=sqlc.arg(login_label)::text)
  AND (sb.closed_at IS NULL OR sb.closed_at > now() - interval '1 day')
), charged AS (
  INSERT INTO sandbox_session_budget_charges (sandbox_id, key_id, charged_millicents, updated_at)
  SELECT sandbox_id, key_id, total, now() FROM totals WHERE delta > 0
  ON CONFLICT (sandbox_id) DO UPDATE SET charged_millicents=EXCLUDED.charged_millicents, updated_at=now()
  RETURNING sandbox_id
), spend AS (
  INSERT INTO agent_sandbox_spend (key_id, month, spent_millicents, updated_at)
  SELECT key_id, date_trunc('month', now() AT TIME ZONE 'UTC')::date, sum(delta)::bigint, now()
  FROM totals WHERE delta > 0 GROUP BY key_id
  ON CONFLICT (key_id, month) DO UPDATE
  SET spent_millicents=agent_sandbox_spend.spent_millicents + EXCLUDED.spent_millicents, updated_at=now()
  RETURNING key_id
)
SELECT DISTINCT t.key_id::text AS key_id, t.account_id::text AS account_id FROM totals t WHERE t.delta > 0;

-- name: RequestSandboxSessionPause :execrows
-- A running persistent session's pause is agentd's: apid records the
-- request (ADR-20261122132055 §1), and whether it keeps the disk alone
-- (ADR-20261224185300; the last request before the pause begins decides). A
-- pause cancels a pending resume.
UPDATE sandbox_sessions SET pause_requested_at=coalesce(pause_requested_at, now()), pause_disk_only=sqlc.arg(disk_only)::boolean, resume_requested_at=NULL, updated_at=now()
 WHERE id=sqlc.arg(session_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid
 AND kind='persistent' AND state IN ('ready','frozen') AND close_requested_at IS NULL;

-- name: RequestSandboxSessionResume :execrows
-- A paused (or pausing) persistent session's resume is agentd's too.
UPDATE sandbox_sessions SET resume_requested_at=coalesce(resume_requested_at, now()), updated_at=now()
 WHERE id=sqlc.arg(session_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid
 AND kind='persistent' AND state IN ('pausing','paused') AND close_requested_at IS NULL;

-- name: ListClaimableSandboxSessions :many
-- One eligible head per account prevents a single backlog from filling
-- the claim window. The cost follows the number of accounts with work: the
-- walk inside one account passes only that account's sessions that are not
-- claimable yet (held by a job group, waiting on an image or template),
-- which AgentRunQueuedPerAccount caps at 1000. Rotate accounts, retaining FIFO within each account.
-- The list locks nothing, so a replica claiming one account never hides
-- the other accounts' heads from another replica. ClaimSandbox takes the
-- account's advisory lock, which serializes its claims, then reads the
-- account's head again with ReadClaimableSandboxHead: that read sees every
-- claim and refusal committed before the lock, so it applies the full
-- eligibility below to current rows.
-- A session from a seller image waits until the image-run runner job has
-- its image ready, and one from a template until it has a finished build
-- (ADR-20261027090013).
-- A paused persistent session asked to resume is claimable too
-- (ADR-20261122132055 §1). A fork is claimable once its capture exists: it
-- starts on the capture's node until that node refuses it, then waits for
-- the shared store to hold the capture (§3, same-node forks).
WITH RECURSIVE accounts AS (
 -- Step through the accounts with queued or resuming sessions on
 -- sandbox_sessions_claim_idx: one index probe per account.
 (SELECT q.account_id FROM sandbox_sessions q
  WHERE (q.state='queued' OR (q.state='paused' AND q.resume_requested_at IS NOT NULL))
  ORDER BY q.account_id LIMIT 1)
 UNION ALL
 SELECT (SELECT q.account_id FROM sandbox_sessions q
  WHERE (q.state='queued' OR (q.state='paused' AND q.resume_requested_at IS NOT NULL))
  AND q.account_id > a.account_id
  ORDER BY q.account_id LIMIT 1)
 FROM accounts a WHERE a.account_id IS NOT NULL
), heads AS (
SELECT h.id,h.account_id,h.created_at FROM accounts a
CROSS JOIN LATERAL (SELECT sb.id,sb.account_id,sb.created_at FROM sandbox_sessions sb
 WHERE sb.account_id=a.account_id
 AND (sb.state='queued' OR (sb.state='paused' AND sb.resume_requested_at IS NOT NULL))
 AND ((sb.state='queued' AND sb.expires_at > now()
 AND NOT EXISTS (SELECT 1 FROM sandbox_job_waiters w WHERE w.sandbox_id=sb.id)
 AND (sb.image_ref IS NULL OR sb.pinned_template_rootfs_key IS NOT NULL OR sb.pinned_registry_rootfs_key IS NOT NULL
   OR EXISTS (SELECT 1 FROM jobs j WHERE j.id=sb.image_job_id AND j.account_id=sb.account_id
   AND NOT sb.requires_app_read AND j.status <> 'deleted' AND j.image_materialization_status='ready' AND j.image_storage_key IS NOT NULL)
   OR EXISTS (SELECT 1 FROM sandbox_templates t JOIN deployments d ON d.app_id=t.app_id
   WHERE t.id=sb.template_id AND t.account_id=sb.account_id AND NOT sb.requires_app_read AND d.deleted_at IS NULL AND d.rootfs_key <> ''
   AND NOT EXISTS (SELECT 1 FROM layer_artifact_retention r WHERE r.storage_key=d.rootfs_key AND r.state<>'retained')
   AND (
     (sb.template_build_id IS NULL AND d.status='live') OR
     (d.id=sb.template_build_id AND d.status IN ('live','superseded')))))
 AND ((sb.forked_from IS NULL AND sb.fork_local_refused_at IS NULL) OR EXISTS (SELECT 1 FROM sandbox_session_captures c
   WHERE c.id=sb.fork_capture_id AND (c.uploaded_at IS NOT NULL OR sb.fork_local_refused_at IS NULL)))
 -- A fork's private copies of the volumes its source writes come first.
 AND (sb.forked_from IS NULL OR NOT EXISTS (SELECT 1 FROM sandbox_named_volumes p
   WHERE p.private_session_id=sb.id AND p.latest_version_id IS NULL AND p.deleted_at IS NULL)))
 OR (sb.state='paused' AND sb.resume_requested_at IS NOT NULL AND sb.close_requested_at IS NULL AND sb.expires_at > now()
   AND (sb.resume_not_before IS NULL OR sb.resume_not_before <= now())))
 ORDER BY sb.created_at,sb.id LIMIT 1) h
)
SELECT h.id::text AS id,h.account_id::text AS account_id FROM heads h
LEFT JOIN sandbox_dispatch_turns t ON t.account_id=h.account_id
ORDER BY t.session_at NULLS FIRST,h.created_at,h.id
LIMIT sqlc.arg(max_rows)::integer;

-- name: ReadClaimableSandboxHead :one
-- An account's oldest claimable session, read under the account's advisory
-- lock (ListClaimableSandboxSessions). Its own statement keeps a plain
-- account_id index condition in a cached generic plan. The eligibility
-- must match ListClaimableSandboxSessions: TestClaimEligibilityMatches.
SELECT sb.id::text AS id,sb.account_id::text AS account_id,sb.ram_mb FROM sandbox_sessions sb
 WHERE sb.account_id=sqlc.arg(account_id)::text::uuid
 AND (sb.state='queued' OR (sb.state='paused' AND sb.resume_requested_at IS NOT NULL))
 AND ((sb.state='queued' AND sb.expires_at > now()
 AND NOT EXISTS (SELECT 1 FROM sandbox_job_waiters w WHERE w.sandbox_id=sb.id)
 AND (sb.image_ref IS NULL OR sb.pinned_template_rootfs_key IS NOT NULL OR sb.pinned_registry_rootfs_key IS NOT NULL
   OR EXISTS (SELECT 1 FROM jobs j WHERE j.id=sb.image_job_id AND j.account_id=sb.account_id
   AND NOT sb.requires_app_read AND j.status <> 'deleted' AND j.image_materialization_status='ready' AND j.image_storage_key IS NOT NULL)
   OR EXISTS (SELECT 1 FROM sandbox_templates t JOIN deployments d ON d.app_id=t.app_id
   WHERE t.id=sb.template_id AND t.account_id=sb.account_id AND NOT sb.requires_app_read AND d.deleted_at IS NULL AND d.rootfs_key <> ''
   AND NOT EXISTS (SELECT 1 FROM layer_artifact_retention r WHERE r.storage_key=d.rootfs_key AND r.state<>'retained')
   AND (
     (sb.template_build_id IS NULL AND d.status='live') OR
     (d.id=sb.template_build_id AND d.status IN ('live','superseded')))))
 AND ((sb.forked_from IS NULL AND sb.fork_local_refused_at IS NULL) OR EXISTS (SELECT 1 FROM sandbox_session_captures c
   WHERE c.id=sb.fork_capture_id AND (c.uploaded_at IS NOT NULL OR sb.fork_local_refused_at IS NULL)))
 -- A fork's private copies of the volumes its source writes come first.
 AND (sb.forked_from IS NULL OR NOT EXISTS (SELECT 1 FROM sandbox_named_volumes p
   WHERE p.private_session_id=sb.id AND p.latest_version_id IS NULL AND p.deleted_at IS NULL)))
 OR (sb.state='paused' AND sb.resume_requested_at IS NOT NULL AND sb.close_requested_at IS NULL AND sb.expires_at > now()
   AND (sb.resume_not_before IS NULL OR sb.resume_not_before <= now())))
 ORDER BY sb.created_at,sb.id LIMIT 1;

-- name: StartSandboxSession :execrows
-- A queued session starts; a paused one asked to resume resumes. The new VM
-- has not said whether its node applies live network updates or brokers
-- credentials, so a change waits for its boot (ADR-20261210094342 §2).
-- A queued session's lifetime counts from this claim, not from its creation
-- (ADR-20261027090013 amendment 2026-12-24): time in the queue is not run
-- time. A session requeued from starting is re-based again, never past
-- twice its lifetime after its creation, so one that cannot boot still ends.
UPDATE sandbox_sessions SET state=CASE WHEN state='paused' THEN 'resuming' ELSE 'starting' END,
  expires_at=CASE WHEN state='queued' AND lifetime_sec IS NOT NULL
    THEN GREATEST(expires_at, LEAST(now()+make_interval(secs=>lifetime_sec::double precision),
      created_at+make_interval(secs=>2*lifetime_sec::double precision)))
    ELSE expires_at END,
  resume_requested_at=CASE WHEN state='paused' THEN NULL ELSE resume_requested_at END, resume_not_before=NULL,
  placed_node_id=NULL, placed_instance_id=NULL, network_live_update=false, network_credentials_update=false, network_ipv6=false,
  lease_token=sqlc.arg(lease_token)::text, lease_owner=sqlc.arg(lease_owner)::text,
  lease_expires_at=now()+make_interval(secs=>sqlc.arg(ttl_seconds)::double precision), updated_at=now()
 WHERE id=sqlc.arg(session_id)::text::uuid
 AND NOT EXISTS (SELECT 1 FROM sandbox_job_waiters w WHERE w.sandbox_id=sandbox_sessions.id)
 AND (state='queued' OR (state='paused' AND resume_requested_at IS NOT NULL AND close_requested_at IS NULL AND expires_at > now()
   AND (resume_not_before IS NULL OR resume_not_before <= now())));

-- name: GetSandboxSessionClaim :one
-- A session that starts from a persisted workspace carries its archive's
-- key; workspace_missing marks one whose snapshot is expired or unavailable.
SELECT sb.id::text AS id, sb.account_id::text AS account_id, a.plan, sb.ram_mb, sb.network_mode, sb.idle_timeout_sec, sb.expires_at, sb.created_at,
  (sb.close_requested_at IS NOT NULL)::boolean AS close_requested,
  coalesce(ws.storage_key, '')::text AS workspace_key,
  (sb.workspace_snapshot_id IS NOT NULL AND (ws.id IS NULL OR ws.state <> 'ready' OR ws.delete_requested_at IS NOT NULL OR ws.expires_at <= now()))::boolean AS workspace_missing,
  coalesce(sb.checkpoint_id::text, '')::text AS checkpoint_id, sb.checkpoint_disk_only,
  coalesce(sb.pinned_template_rootfs_key, sb.pinned_registry_rootfs_key,
    CASE WHEN NOT sb.requires_app_read AND j.status <> 'deleted' AND j.image_materialization_status='ready' THEN j.image_storage_key END,
    tpl.rootfs_key, '')::text AS image_key,
  (sb.image_ref IS NOT NULL)::boolean AS from_image,
  coalesce(sb.template_build_id::text, '')::text AS template_build_id,
  coalesce(CASE WHEN sb.template_build_id IS NOT NULL THEN sb.template_start_cmd END, sb.pinned_template_start_cmd, CASE WHEN sb.template_build_id IS NULL THEN st.start_cmd END, '')::text AS start_cmd,
  coalesce(CASE WHEN sb.template_build_id IS NOT NULL THEN sb.template_ready_cmd END, sb.pinned_template_ready_cmd, CASE WHEN sb.template_build_id IS NULL THEN st.ready_cmd END, '')::text AS ready_cmd,
  coalesce(CASE WHEN sb.template_build_id IS NOT NULL THEN sb.template_ready_timeout_s END, sb.pinned_template_ready_timeout_s, CASE WHEN sb.template_build_id IS NULL THEN st.ready_timeout_s END, 0)::integer AS ready_timeout_s, sb.browser, sb.record,
  -- ADR-20261207200000 §2: the kind of the session's first action, which
  -- says the tool that opened it; empty when none did.
  coalesce((SELECT fa.kind FROM sandbox_actions fa WHERE fa.session_id = sb.id AND fa.seq = 1), '')::text AS first_action_kind,
  coalesce(sb.desktop_resolution, '')::text AS desktop_resolution,
  coalesce(sb.task_kind, '')::text AS task_kind, coalesce(sb.task_url, '')::text AS task_url,
  coalesce(sb.task_max_chars, 0)::integer AS task_max_chars,
  coalesce(sb.egress_allow, '{}')::text[] AS egress_allow, coalesce(sb.egress_deny, '{}')::text[] AS egress_deny,
  sb.state, sb.kind, coalesce(sb.vcpu, 0)::integer AS vcpu, sb.preset,
  coalesce(cap.id::text, '')::text AS capture_id, coalesce(cap.storage_key, '')::text AS capture_storage_key,
  coalesce(cap.vmstate_storage_key, '')::text AS capture_vmstate_storage_key, coalesce(cap.fc_version, '')::text AS capture_fc_version,
  coalesce(cap.mem_bytes, 0)::bigint AS capture_mem_bytes, coalesce(cap.node_id, '')::text AS capture_node_id,
  coalesce(sb.durability, '')::text AS durability,
  coalesce(sb.volume_gb, 0)::integer AS volume_gb, coalesce(vol.latest_backup_id::text, '')::text AS volume_backup_id,
  coalesce(vol.node_id, '')::text AS volume_node_id,
  coalesce((SELECT b.id::text FROM sandbox_volume_backups b WHERE b.session_id=sb.id AND b.state='stored'
    ORDER BY b.created_at DESC, b.id DESC LIMIT 1), '')::text AS volume_stored_backup_id,
  coalesce(sb.fork_capture_id::text, '')::text AS fork_capture_id,
  coalesce(cap.volume_backup_id::text, '')::text AS capture_volume_backup_id,
  coalesce(cap.session_id::text, '')::text AS capture_session_id,
  (cap.uploaded_at IS NOT NULL)::boolean AS capture_uploaded,
  coalesce(cap.delta_depth, 0)::integer AS capture_delta_depth, coalesce(cap.disk_only, false)::boolean AS capture_disk_only,
  coalesce(sb.egress_proxy_id::text, '')::text AS egress_proxy_id,
  coalesce(sb.static_egress, '')::text AS static_egress,
  coalesce(ep.sealed_url, ''::bytea)::bytea AS egress_proxy_sealed,
  coalesce(sb.credentials_sealed, ''::bytea)::bytea AS credentials_sealed,
  coalesce(sb.credentials_set::text, '')::text AS credentials_set,
  coalesce(sb.locale, '')::text AS locale, coalesce(sb.timezone, '')::text AS timezone, sb.geo_latitude, sb.geo_longitude, sb.geo_accuracy_m,
  coalesce(sb.device, '')::text AS device, sb.viewport_width, sb.viewport_height, sb.viewport_scale, sb.viewport_mobile,
  coalesce(sb.user_agent, '')::text AS user_agent, sb.browser_capture_bodies, sb.browser_payment_frames, sb.browser_signed_requests,
  coalesce(sb.browser_dialogs, '')::text AS browser_dialogs, sb.docker,
  sb.network_revision, sb.network_applied_revision,
  coalesce(sb.browser_request_rules, '{}'::jsonb)::jsonb AS browser_request_rules, sb.browser_request_rules_revision
 FROM sandbox_sessions sb JOIN accounts a ON a.id=sb.account_id
 LEFT JOIN sandbox_egress_proxies ep ON ep.id=sb.egress_proxy_id AND ep.account_id=sb.account_id
 LEFT JOIN sandbox_session_captures cap ON (sb.fork_capture_id IS NOT NULL AND cap.id=sb.fork_capture_id)
   OR (sb.fork_capture_id IS NULL AND cap.session_id=sb.id AND cap.state='live' AND cap.purpose='pause')
 LEFT JOIN sandbox_volumes vol ON vol.session_id=sb.id
 LEFT JOIN sandbox_templates st ON st.id=sb.template_id AND st.account_id=sb.account_id AND NOT sb.requires_app_read
 LEFT JOIN sandbox_workspace_snapshots ws ON ws.id=sb.workspace_snapshot_id AND ws.account_id=sb.account_id
 LEFT JOIN jobs j ON j.id=sb.image_job_id AND j.account_id=sb.account_id
 LEFT JOIN LATERAL (SELECT d.rootfs_key FROM sandbox_templates t JOIN deployments d ON d.app_id=t.app_id
   WHERE t.id=sb.template_id AND t.account_id=sb.account_id AND NOT sb.requires_app_read AND d.deleted_at IS NULL AND d.rootfs_key <> ''
   AND NOT EXISTS (SELECT 1 FROM layer_artifact_retention r WHERE r.storage_key=d.rootfs_key AND r.state<>'retained')
   AND (
     (sb.template_build_id IS NULL AND d.status='live') OR
     (d.id=sb.template_build_id AND d.status IN ('live','superseded')))
   ORDER BY d.created_at DESC, d.id DESC LIMIT 1) tpl ON true
 WHERE sb.id=sqlc.arg(session_id)::text::uuid;

-- name: MarkSandboxSessionPlaced :execrows
-- schedd placed the session (ADR-20261117190000): record the node before it
-- boots the VM, so secretd grants that node the session's image and
-- snapshot. node_id stays unset until the VM is up.
UPDATE sandbox_sessions SET placed_node_id=sqlc.arg(node_id)::text,
  placed_instance_id=sqlc.arg(instance_id)::text, updated_at=now()
 WHERE id=sqlc.arg(session_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text AND state IN ('starting','resuming');

-- name: MarkSandboxSessionReady :one
-- The VM is up: record where it runs, so a read mints a token that reaches it.
-- A browser that started fresh did so with the session's request rules
-- (ADR-20261214102716 §3), which change only once it is ready, so their
-- revision is applied. One restored from a fork's or checkpoint's capture
-- holds the rules of the capture's time instead: none is applied until the
-- resync action the store queues has run (restored says which). This
-- agentd checked a disk-only start before it got here, so it records the
-- disk-only boot; an older one never does (ADR-20261218142233 §5).
-- network_recorded: also write what SetSandboxSessionNetworkLive and
-- MarkSandboxSessionNetworkApplied do, so a start commits once
-- (ADR-20261210094342 §3).
UPDATE sandbox_sessions sb SET state='ready', node_id=sqlc.arg(node_id)::text, instance_id=sqlc.arg(instance_id)::text,
  fork_capture_id=NULL, last_activity_at=now(), checkpoint_disk_only_booted=sb.checkpoint_disk_only,
  browser_request_rules_applied=CASE WHEN old.restored THEN 0 ELSE sb.browser_request_rules_revision END,
  network_live_update=CASE WHEN sqlc.arg(network_recorded)::boolean THEN sqlc.arg(network_live)::boolean ELSE sb.network_live_update END,
  network_credentials_update=CASE WHEN sqlc.arg(network_recorded)::boolean THEN sqlc.arg(network_credentials)::boolean ELSE sb.network_credentials_update END,
  network_ipv6=CASE WHEN sqlc.arg(network_recorded)::boolean THEN sqlc.arg(network_ipv6)::boolean ELSE sb.network_ipv6 END,
  network_live_lease=CASE WHEN sqlc.arg(network_recorded)::boolean THEN sb.lease_token ELSE sb.network_live_lease END,
  network_applied_revision=CASE WHEN sqlc.arg(network_recorded)::boolean
    THEN greatest(sb.network_applied_revision, least(sqlc.arg(network_revision)::bigint, sb.network_revision))
    ELSE sb.network_applied_revision END, updated_at=now()
 FROM (SELECT o.id, (o.fork_capture_id IS NOT NULL) AS restored FROM sandbox_sessions o
        WHERE o.id=sqlc.arg(session_id)::text::uuid FOR UPDATE) old
 WHERE sb.id=old.id AND sb.lease_token=sqlc.arg(lease_token)::text AND sb.state='starting'
 RETURNING old.restored::boolean AS restored, sb.account_id::text AS account_id, (sb.browser AND sb.desktop_resolution IS NULL)::boolean AS browser,
  coalesce(sb.browser_request_rules, '{}'::jsonb)::jsonb AS browser_request_rules, sb.browser_request_rules_revision;

-- name: RenewSandboxSessionLease :one
-- Renewing also records the last call agentd has seen, so last_activity_at
-- costs no write per call. It returns what apid may have changed, and
-- whether a requested pause ends the calls in flight: it does for an account
-- ListBlockedAccountsWithRunningSandboxSessions names (ADR-20261224160500).
UPDATE sandbox_sessions SET lease_expires_at=now()+make_interval(secs=>sqlc.arg(ttl_seconds)::double precision),
  last_activity_at=greatest(last_activity_at, sqlc.arg(last_activity_at)::timestamptz), updated_at=now()
 WHERE id=sqlc.arg(session_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text
 AND state IN ('starting','ready','frozen','pausing','resuming')
 RETURNING (close_requested_at IS NOT NULL)::boolean AS close_requested, idle_timeout_sec, expires_at,
  (pause_requested_at IS NOT NULL)::boolean AS pause_requested, pause_disk_only,
  (pause_requested_at IS NOT NULL AND (EXISTS (SELECT 1 FROM accounts a WHERE a.id=sandbox_sessions.account_id
    AND (a.abuse_hold_at IS NOT NULL OR a.status='deleted_pending' OR (a.status='suspended' AND a.suspended_reason IS DISTINCT FROM 'free_quota')))
   OR EXISTS (SELECT 1 FROM orgs o WHERE o.id=sandbox_sessions.account_id AND NOT o.personal_org
    AND (o.abuse_hold_at IS NOT NULL OR o.deleted_pending OR o.status='deleted_pending'
     OR (o.status='suspended' AND o.suspended_reason IS DISTINCT FROM 'free_quota')))))::boolean AS pause_cuts_calls,
  (fork_requested_at IS NOT NULL)::boolean AS fork_requested,
  (checkpoint_requested_at IS NOT NULL)::boolean AS checkpoint_requested,
  EXISTS (SELECT 1 FROM sandbox_named_volumes v WHERE v.writer_session_id=sandbox_sessions.id
           AND v.version_requested_at IS NOT NULL AND v.deleted_at IS NULL)::boolean AS volume_version_requested,
  coalesce(close_reason_code, '')::text AS close_reason_code, coalesce(close_reason_message, '')::text AS close_reason_message,
  now()::timestamptz AS renewed_at,
  network_revision;

-- name: MarkSandboxSessionResumed :execrows
-- A resumed session is ready again (ADR-20261122132055 §2): its capture is
-- used (a capture restores once), the next automatic pause is run_seconds
-- away, and resumed_cold says whether the capture could not be restored.
WITH session AS (
  SELECT id FROM sandbox_sessions
   WHERE id=sqlc.arg(session_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text AND state='resuming'
), used AS (
  UPDATE sandbox_session_captures SET state='consumed', consumed_at=now()
   WHERE session_id IN (SELECT id FROM session) AND state='live' AND purpose <> 'checkpoint'
)
UPDATE sandbox_sessions sb SET state='ready', node_id=sqlc.arg(node_id)::text, instance_id=sqlc.arg(instance_id)::text,
  last_activity_at=now(), paused_at=NULL, durability=NULL, resumed_cold=sqlc.arg(resumed_cold)::boolean,
  outcome_code=NULL, outcome_message=NULL,
  -- A cold resume started the browser with the stored request rules; a
  -- restored one kept those it had (ADR-20261214102716 §3).
  browser_request_rules_applied=CASE WHEN sqlc.arg(resumed_cold)::boolean THEN sb.browser_request_rules_revision
    ELSE sb.browser_request_rules_applied END,
  expires_at=now()+make_interval(secs=>sqlc.arg(run_seconds)::double precision), updated_at=now()
 WHERE sb.id IN (SELECT id FROM session);

-- name: BeginSandboxSessionPause :execrows
-- agentd pauses a running persistent session (ADR-20261122132055 §1). A
-- resume asked for before this pause began belongs to an earlier one.
UPDATE sandbox_sessions SET state='pausing', resume_requested_at=NULL, updated_at=now()
 WHERE id=sqlc.arg(session_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text
 AND kind='persistent' AND state IN ('ready','frozen');

-- name: CancelSandboxSessionPause :execrows
-- vmmd refused the pause and the VM runs on, frozen if it still is; a
-- resume asked for meanwhile is answered by the running VM.
UPDATE sandbox_sessions SET state=CASE WHEN sqlc.arg(frozen)::boolean THEN 'frozen' ELSE 'ready' END,
  resume_requested_at=NULL, updated_at=now()
 WHERE id=sqlc.arg(session_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text AND state='pausing';

-- name: ReturnSandboxSessionResume :execrows
-- A resume that never booted goes back to paused with its capture. retry
-- keeps the request, so a claim tries again after retry_seconds; a refused
-- resume drops it until apid asks again. outcome_code and outcome_message
-- say why a refused resume did not start (ADR-20261207161113 §1: Docker did
-- not start), or are cleared; the session stays paused with its workspace.
UPDATE sandbox_sessions SET state='paused',
  resume_requested_at=CASE WHEN sqlc.arg(retry)::boolean THEN coalesce(resume_requested_at, now()) ELSE NULL END,
  resume_not_before=CASE WHEN sqlc.arg(retry)::boolean THEN now()+make_interval(secs=>sqlc.arg(retry_seconds)::double precision) END,
  outcome_code=sqlc.narg(outcome_code)::text, outcome_message=sqlc.narg(outcome_message)::text,
  lease_token=NULL, lease_owner=NULL, lease_expires_at=NULL, updated_at=now()
 WHERE id=sqlc.arg(session_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text AND state='resuming';

-- name: MarkSandboxSessionPaused :execrows
-- The VM is captured and gone: the session keeps its capture, holds no lease
-- and no VM, and expires retention_seconds from now unless it resumes.
-- delta_base is the session's capture its memory went up
-- as a delta against (ADR-20261122132055 memory delta amendment), '' for a
-- whole image; the capture sits one deeper in the chain.
WITH session AS (
  SELECT id, account_id FROM sandbox_sessions
   WHERE id=sqlc.arg(session_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text AND state='pausing'
), base AS (
  SELECT b.id, b.delta_depth FROM sandbox_session_captures b JOIN session ON b.session_id=session.id
   WHERE b.id=NULLIF(sqlc.arg(delta_base)::text, '')::uuid
), capture AS (
  INSERT INTO sandbox_session_captures (id, session_id, account_id, node_id, storage_key, vmstate_storage_key, fc_version,
    mem_bytes, vmstate_bytes, has_backing, volume_backup_id, delta_base, delta_depth, disk_only)
  SELECT sqlc.arg(capture_id)::text::uuid, session.id, session.account_id, sqlc.arg(node_id)::text, sqlc.arg(storage_key)::text,
    sqlc.arg(vmstate_storage_key)::text, sqlc.arg(fc_version)::text, sqlc.arg(mem_bytes)::bigint, sqlc.arg(vmstate_bytes)::bigint,
    sqlc.arg(has_backing)::boolean, NULLIF(sqlc.arg(volume_backup_id)::text, '')::uuid,
    base.id, coalesce(base.delta_depth + 1, 0)::smallint, sqlc.arg(disk_only)::boolean
  FROM session LEFT JOIN base ON true
  RETURNING session_id
), forks AS (
  UPDATE sandbox_sessions f SET fork_capture_id=sqlc.arg(capture_id)::text::uuid, updated_at=now()
   WHERE f.forked_from IN (SELECT session_id FROM capture) AND f.fork_capture_id IS NULL AND f.state='queued'
)
UPDATE sandbox_sessions sb SET state='paused', paused_at=now(), pause_requested_at=NULL, fork_requested_at=NULL, durability='node',
  resume_requested_at=CASE WHEN sqlc.arg(resume_after)::boolean AND sb.close_requested_at IS NULL THEN now() ELSE sb.resume_requested_at END,
  node_id=NULL, instance_id=NULL, lease_token=NULL, lease_owner=NULL, lease_expires_at=NULL,
  -- The session's own retention over its plan's (ADR-20261227171500).
  expires_at=now()+make_interval(secs=>coalesce(sb.paused_retention_sec::double precision, sqlc.arg(retention_seconds)::double precision)), updated_at=now()
 WHERE sb.id IN (SELECT session_id FROM capture);

-- name: SetSandboxSessionFrozen :execrows
-- A pause thaws a frozen VM before it captures it; the session stays
-- pausing (ADR-20261122132055 §2).
UPDATE sandbox_sessions SET state=CASE WHEN state='pausing' THEN 'pausing'
    WHEN sqlc.arg(frozen)::boolean THEN 'frozen' ELSE 'ready' END, updated_at=now()
 WHERE id=sqlc.arg(session_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text AND state IN ('ready','frozen','pausing');

-- name: RecordSandboxSessionUsage :execrows
-- ADR-20261027090013 step 11: vmmd's cumulative usage of the session VM,
-- while the lease is held and the session has a VM. A record never replaces
-- a later one of the same VM run (a reordered or replayed frame), nor a final
-- one of it. A persistent session's resume runs a new VM under a new lease
-- whose counters start at zero: its first record keeps the totals so far as
-- the base, and every record of the run adds the base, so usage sums across
-- pauses (ADR-20261122132055). A reattach takes a new lease on the VM that
-- is still running, whose counters carry on: its records keep the run's
-- base, or the time before the reattach would count twice. A reattached VM
-- whose counters did start again (they read below the run's own total) is
-- a new run.
WITH prev AS (
  SELECT p.samples, p.expected_samples, p.measured_ms, p.paused_ms, p.frozen_ms, p.private_mb_ms, p.unpaused_private_mb_ms,
         p.billable_mb_ms, p.peak_private_mb, p.base_samples, p.base_expected_samples, p.base_measured_ms, p.base_paused_ms,
         p.base_frozen_ms, p.base_private_mb_ms, p.base_unpaused_private_mb_ms, p.base_billable_mb_ms,
         (p.lease_token IS DISTINCT FROM sqlc.arg(lease_token)::text AND (p.final OR p.lease_token IS NOT NULL)
          AND NOT (sqlc.arg(reattached)::boolean AND NOT p.final
                   AND sqlc.arg(measured_ms)::bigint >= p.measured_ms - p.base_measured_ms)) AS new_run
    FROM sandbox_session_usage p WHERE p.sandbox_id=sqlc.arg(session_id)::text::uuid
), base AS (
  SELECT CASE WHEN new_run THEN samples ELSE base_samples END AS samples,
         CASE WHEN new_run THEN expected_samples ELSE base_expected_samples END AS expected_samples,
         CASE WHEN new_run THEN measured_ms ELSE base_measured_ms END AS measured_ms,
         CASE WHEN new_run THEN paused_ms ELSE base_paused_ms END AS paused_ms,
         CASE WHEN new_run THEN frozen_ms ELSE base_frozen_ms END AS frozen_ms,
         CASE WHEN new_run THEN private_mb_ms ELSE base_private_mb_ms END AS private_mb_ms,
         CASE WHEN new_run THEN unpaused_private_mb_ms ELSE base_unpaused_private_mb_ms END AS unpaused_private_mb_ms,
         CASE WHEN new_run THEN billable_mb_ms ELSE base_billable_mb_ms END AS billable_mb_ms,
         peak_private_mb
    FROM prev
)
INSERT INTO sandbox_session_usage AS u (sandbox_id, account_id, method, samples, expected_samples, measured_ms, paused_ms,
    frozen_ms, private_mb_ms, unpaused_private_mb_ms, billable_mb_ms, peak_private_mb, cold_boot, final, lease_token,
    base_samples, base_expected_samples, base_measured_ms, base_paused_ms, base_frozen_ms, base_private_mb_ms,
    base_unpaused_private_mb_ms, base_billable_mb_ms)
SELECT s.id, s.account_id, sqlc.arg(method)::smallint,
       coalesce(b.samples, 0)+sqlc.arg(samples)::integer, coalesce(b.expected_samples, 0)+sqlc.arg(expected_samples)::integer,
       coalesce(b.measured_ms, 0)+sqlc.arg(measured_ms)::bigint, coalesce(b.paused_ms, 0)+sqlc.arg(paused_ms)::bigint,
       coalesce(b.frozen_ms, 0)+sqlc.arg(frozen_ms)::bigint, coalesce(b.private_mb_ms, 0)+sqlc.arg(private_mb_ms)::bigint,
       coalesce(b.unpaused_private_mb_ms, 0)+sqlc.arg(unpaused_private_mb_ms)::bigint,
       coalesce(b.billable_mb_ms, 0)+sqlc.arg(billable_mb_ms)::bigint,
       greatest(coalesce(b.peak_private_mb, 0), sqlc.arg(peak_private_mb)::bigint),
       sqlc.arg(cold_boot)::boolean, sqlc.arg(final)::boolean, s.lease_token,
       coalesce(b.samples, 0), coalesce(b.expected_samples, 0), coalesce(b.measured_ms, 0), coalesce(b.paused_ms, 0),
       coalesce(b.frozen_ms, 0), coalesce(b.private_mb_ms, 0), coalesce(b.unpaused_private_mb_ms, 0), coalesce(b.billable_mb_ms, 0)
  FROM sandbox_sessions s LEFT JOIN base b ON true
 WHERE s.id=sqlc.arg(session_id)::text::uuid AND s.lease_token=sqlc.arg(lease_token)::text AND s.state IN ('ready','frozen','pausing')
ON CONFLICT (sandbox_id) DO UPDATE SET method=excluded.method, samples=excluded.samples, expected_samples=excluded.expected_samples,
       measured_ms=excluded.measured_ms, paused_ms=excluded.paused_ms, frozen_ms=excluded.frozen_ms,
       private_mb_ms=excluded.private_mb_ms, unpaused_private_mb_ms=excluded.unpaused_private_mb_ms,
       billable_mb_ms=excluded.billable_mb_ms, peak_private_mb=excluded.peak_private_mb, cold_boot=excluded.cold_boot,
       final=excluded.final, lease_token=excluded.lease_token, base_samples=excluded.base_samples,
       base_expected_samples=excluded.base_expected_samples, base_measured_ms=excluded.base_measured_ms,
       base_paused_ms=excluded.base_paused_ms, base_frozen_ms=excluded.base_frozen_ms,
       base_private_mb_ms=excluded.base_private_mb_ms, base_unpaused_private_mb_ms=excluded.base_unpaused_private_mb_ms,
       base_billable_mb_ms=excluded.base_billable_mb_ms, updated_at=now()
 WHERE (u.lease_token IS DISTINCT FROM excluded.lease_token AND (u.final OR u.lease_token IS NOT NULL))
    OR (NOT u.final AND (u.lease_token IS NULL OR u.lease_token=excluded.lease_token) AND excluded.measured_ms >= u.measured_ms);

-- name: GetSandboxSessionUsage :one
SELECT method, samples, expected_samples, measured_ms, paused_ms, frozen_ms, private_mb_ms, unpaused_private_mb_ms,
       billable_mb_ms, peak_private_mb, cold_boot, final, updated_at
  FROM sandbox_session_usage WHERE sandbox_id=sqlc.arg(session_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid;

-- name: RequeueSandboxSession :one
-- Only a starting session, which has no VM, goes back to the queue. One
-- asked to close meanwhile closes here: in the queue it would start again.
WITH moved AS (
  UPDATE sandbox_sessions SET state=CASE WHEN close_requested_at IS NOT NULL THEN 'closed' ELSE 'queued' END,
    outcome_code=CASE WHEN close_requested_at IS NOT NULL THEN coalesce(close_reason_code, 'closed') ELSE outcome_code END,
    outcome_message=CASE WHEN close_requested_at IS NOT NULL THEN close_reason_message ELSE outcome_message END,
    closed_at=CASE WHEN close_requested_at IS NOT NULL THEN now() ELSE closed_at END,
    lease_token=NULL, lease_expires_at=NULL, lease_owner=NULL, updated_at=now()
   WHERE id=sqlc.arg(session_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text AND state='starting'
  RETURNING id, state
), used AS (
  UPDATE sandbox_session_captures c SET state='consumed', consumed_at=now() FROM moved m
   WHERE c.session_id=m.id AND m.state='closed' AND c.state='live' AND c.purpose <> 'checkpoint'
)
SELECT count(*)::bigint FROM moved;

-- name: RequeueSandboxForkElsewhere :execrows
-- A fork, or a session from a checkpoint (ADR-20261209094558 §1.4), its
-- capture's node refused goes back to the queue to wait for the shared
-- store to hold the capture, then starts on any node.
UPDATE sandbox_sessions SET state='queued', lease_token=NULL, lease_expires_at=NULL, lease_owner=NULL,
  fork_local_refused_at=coalesce(fork_local_refused_at, now()), updated_at=now()
 WHERE id=sqlc.arg(session_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text AND state='starting'
 AND fork_capture_id IS NOT NULL;

-- name: FinishSandboxSession :execrows
-- A session that ends, from resuming too, never restores its capture: it
-- is used, so the sweep deletes it.
WITH used AS (
  UPDATE sandbox_session_captures SET state='consumed', consumed_at=now()
   WHERE session_id=sqlc.arg(session_id)::text::uuid AND state='live' AND purpose <> 'checkpoint'
   AND sqlc.arg(state)::text IN ('closed','expired','failed')
   AND EXISTS (SELECT 1 FROM sandbox_sessions WHERE id=sqlc.arg(session_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text
     AND state IN ('starting','ready','frozen','pausing','resuming'))
)
UPDATE sandbox_sessions SET state=sqlc.arg(state)::text, outcome_code=sqlc.arg(outcome_code)::text,
  outcome_message=sqlc.narg(outcome_message)::text, lease_token=NULL, lease_expires_at=NULL, closed_at=now(), updated_at=now()
 WHERE id=sqlc.arg(session_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text
 AND state IN ('starting','ready','frozen','pausing','resuming')
 AND sqlc.arg(state)::text IN ('closed','expired','failed');

-- name: RequeueExpiredStartingSandboxSessions :one
-- As RequeueSandboxSession: a session asked to close closes.
WITH moved AS (
  UPDATE sandbox_sessions SET state=CASE WHEN close_requested_at IS NOT NULL THEN 'closed' ELSE 'queued' END,
    outcome_code=CASE WHEN close_requested_at IS NOT NULL THEN coalesce(close_reason_code, 'closed') ELSE outcome_code END,
    outcome_message=CASE WHEN close_requested_at IS NOT NULL THEN close_reason_message ELSE outcome_message END,
    closed_at=CASE WHEN close_requested_at IS NOT NULL THEN now() ELSE closed_at END,
    lease_token=NULL, lease_expires_at=NULL, lease_owner=NULL, updated_at=now()
   WHERE state='starting' AND lease_expires_at < now()
  RETURNING id, state
), used AS (
  UPDATE sandbox_session_captures c SET state='consumed', consumed_at=now() FROM moved m
   WHERE c.session_id=m.id AND m.state='closed' AND c.state='live' AND c.purpose <> 'checkpoint'
)
SELECT count(*)::bigint FROM moved;

-- name: PauseExpiredPersistentSandboxSessions :execrows
-- A persistent session with a volume whose replica stopped renewing lost
-- its VM, not its files: it goes back to paused without a capture and
-- resumes cold from its volume (ADR-20261122132055 §4), kept for its own
-- or its plan's paused retention. A running one's VM waits on its node for a reattach
-- until grace_seconds past its lease (§7), as in FailExpiredLiveSandboxSessions.
-- Run before FailExpiredLiveSandboxSessions.
UPDATE sandbox_sessions sb SET state='paused', paused_at=now(), pause_requested_at=NULL, resume_requested_at=NULL,
  durability=NULL, node_id=NULL, instance_id=NULL, lease_token=NULL, lease_owner=NULL, lease_expires_at=NULL,
  expires_at=now()+CASE WHEN sb.paused_retention_sec IS NOT NULL THEN make_interval(secs=>sb.paused_retention_sec::double precision)
    ELSE make_interval(days=>(sqlc.arg(retention_days)::integer[])[array_position(sqlc.arg(plans)::text[], a.plan)]) END,
  updated_at=now()
  FROM accounts a
 WHERE a.id=sb.account_id
   AND coalesce((sqlc.arg(retention_days)::integer[])[array_position(sqlc.arg(plans)::text[], a.plan)], 0) > 0
   AND sb.kind='persistent' AND sb.state IN ('ready','frozen','pausing') AND sb.lease_expires_at < now()
   AND NOT (sb.state IN ('ready','frozen') AND sb.node_id IS NOT NULL
     AND sb.lease_expires_at > now()-make_interval(secs=>sqlc.arg(grace_seconds)::double precision))
   AND EXISTS (SELECT 1 FROM sandbox_volumes v WHERE v.session_id=sb.id);

-- name: PauseLostSandboxSession :execrows
-- A held persistent session with a volume whose VM ended unexpectedly goes
-- back to paused without a capture; it resumes cold from its volume
-- (ADR-20261122132055 §4).
UPDATE sandbox_sessions sb SET state='paused', paused_at=now(), pause_requested_at=NULL, resume_requested_at=NULL,
  durability=NULL, node_id=NULL, instance_id=NULL, lease_token=NULL, lease_owner=NULL, lease_expires_at=NULL,
  -- The session's own retention over its plan's (ADR-20261227171500).
  expires_at=now()+make_interval(secs=>coalesce(sb.paused_retention_sec::double precision, sqlc.arg(retention_seconds)::double precision)), updated_at=now()
 WHERE sb.id=sqlc.arg(session_id)::text::uuid AND sb.lease_token=sqlc.arg(lease_token)::text
   AND sb.kind='persistent' AND sb.state IN ('ready','frozen','pausing')
   AND EXISTS (SELECT 1 FROM sandbox_volumes v WHERE v.session_id=sb.id);

-- name: FailExpiredLiveSandboxSessions :execrows
-- A live session whose replica stopped renewing has lost its VM with the
-- replica's stream; it is never booted again. A running persistent
-- session's VM waits on its node for a reattach until grace_seconds past
-- its lease (ADR-20261122132055 §7), and so does an ephemeral one without a
-- task when ephemeral_detach is on (amendment "adoption across a vmmd
-- restart", step 3).
UPDATE sandbox_sessions SET state='failed', outcome_code='lease_lost',
  outcome_message='agentd lost the session; its VM ended with it', lease_token=NULL, lease_expires_at=NULL, closed_at=now(), updated_at=now()
 WHERE state IN ('ready','frozen','pausing') AND lease_expires_at < now()
   AND NOT ((kind='persistent' OR sqlc.arg(ephemeral_detach)::boolean AND coalesce(task_kind, '')='')
     AND state IN ('ready','frozen') AND node_id IS NOT NULL
     AND lease_expires_at > now()-make_interval(secs=>sqlc.arg(grace_seconds)::double precision));

-- name: ClaimDetachedSandboxSession :one
-- A running persistent session whose replica stopped renewing, within the
-- reattach grace: a replica takes it over and reattaches to its VM. With
-- ephemeral_detach, an ephemeral one without a task too.
UPDATE sandbox_sessions SET lease_token=sqlc.arg(lease_token)::text, lease_owner=sqlc.arg(lease_owner)::text,
  lease_expires_at=now()+make_interval(secs=>sqlc.arg(ttl_seconds)::double precision), updated_at=now()
 WHERE id=(SELECT d.id FROM sandbox_sessions d
   WHERE (d.kind='persistent' OR sqlc.arg(ephemeral_detach)::boolean AND coalesce(d.task_kind, '')='') AND d.state IN ('ready','frozen') AND d.node_id IS NOT NULL AND d.instance_id IS NOT NULL
     AND d.lease_expires_at < now() AND d.lease_expires_at > now()-make_interval(secs=>sqlc.arg(grace_seconds)::double precision)
   ORDER BY d.lease_expires_at LIMIT 1 FOR UPDATE SKIP LOCKED)
RETURNING id::text AS id, state, coalesce(node_id, '')::text AS node_id, coalesce(instance_id, '')::text AS instance_id;

-- name: ReturnExpiredResumingSandboxSessions :execrows
-- A resume whose replica stopped renewing ended with its stream before the
-- capture was used: the session is paused again and resumes on the next
-- claim (ADR-20261122132055 §2).
UPDATE sandbox_sessions SET state='paused', resume_requested_at=coalesce(resume_requested_at, now()),
  lease_token=NULL, lease_owner=NULL, lease_expires_at=NULL, updated_at=now()
 WHERE state='resuming' AND lease_expires_at < now();

-- name: CapUnpaidPausedSandboxSessions :execrows
-- ADR-20261227171500 §4: an account whose plan has no persistent sessions,
-- or that is blocked as in SandboxAccountBlocked (its organization too),
-- pays for no storage, so its paused sessions end at most cap_seconds from
-- when the sweep first sees it. A session already due
-- sooner keeps its end, and one capped is not moved again.
UPDATE sandbox_sessions sb SET expires_at=now()+make_interval(secs=>sqlc.arg(cap_seconds)::double precision), updated_at=now()
  FROM accounts a
 WHERE a.id=sb.account_id AND sb.state='paused'
   AND (a.plan=ANY(sqlc.arg(plans)::text[]) OR a.status IN ('suspended','deleted_pending') OR a.abuse_hold_at IS NOT NULL
     OR EXISTS (SELECT 1 FROM orgs o WHERE o.id=sb.account_id AND NOT o.personal_org
       AND (o.status IN ('suspended','deleted_pending') OR o.deleted_pending OR o.abuse_hold_at IS NOT NULL)))
   AND sb.expires_at > now()+make_interval(secs=>sqlc.arg(cap_seconds)::double precision);

-- name: PinPersistentSandboxImages :execrows
-- ADR-20261227171500 §6: a persistent session keeps the prepared layer of its
-- image. A paused one does not hold its runner job against eviction, or paused
-- sessions could fill the account's image cache for years; the pin keeps the
-- layer alone. A running session does hold its job, so it is pinned before it
-- can pause. A job's own unversioned layer can be overwritten: not pinned.
UPDATE sandbox_sessions sb SET pinned_registry_rootfs_key=j.image_storage_key
  FROM jobs j
 WHERE sb.kind='persistent' AND sb.state IN ('ready','frozen','pausing','paused') AND sb.image_job_id IS NOT NULL
   AND sb.pinned_registry_rootfs_key IS NULL AND sb.pinned_template_rootfs_key IS NULL AND NOT sb.requires_app_read
   AND j.id=sb.image_job_id AND j.account_id=sb.account_id AND j.image_ref=sb.image_ref AND j.status <> 'deleted'
   AND j.image_materialization_status='ready' AND j.image_storage_key <> '' AND j.image_storage_key <> 'jobs/' || j.id::text || '.ext4'
   AND NOT EXISTS (SELECT 1 FROM layer_artifact_retention r WHERE r.storage_key=j.image_storage_key AND r.state <> 'retained');

-- name: EndPausedSandboxSessions :many
-- A paused session ends without a VM: closed when apid asked, expired past
-- its retention (ADR-20261122132055 §1). Its live capture is left for the
-- capture sweep.
WITH ended AS (
  UPDATE sandbox_sessions SET state=CASE WHEN close_requested_at IS NOT NULL THEN 'closed' ELSE 'expired' END,
    outcome_code=CASE WHEN close_requested_at IS NOT NULL THEN coalesce(close_reason_code, 'closed') ELSE 'retention' END,
    outcome_message=CASE WHEN close_requested_at IS NOT NULL THEN close_reason_message ELSE 'the session stayed paused past its retention' END,
    closed_at=now(), updated_at=now()
   WHERE state='paused' AND (close_requested_at IS NOT NULL OR expires_at <= now())
  RETURNING id
), used AS (
  UPDATE sandbox_session_captures SET state='consumed', consumed_at=now()
   WHERE session_id IN (SELECT id FROM ended) AND state='live' AND purpose <> 'checkpoint'
)
SELECT id::text AS id FROM ended;

-- name: ListConsumedSandboxSessionCaptures :many
-- Captures a resume used or a session's end left: the sweep deletes their
-- objects once their node's upload is over, then the row. Oldest capture
-- first: those are past any upload. A fork capture waits for the forks that
-- still restore it. A capture another names as its delta base stays, and
-- so does a running session's newest capture: the VM was restored from it,
-- so its next pause may upload as a delta against it (ADR-20261122132055
-- memory delta amendment).
SELECT cap.id::text AS id, cap.storage_key, cap.vmstate_storage_key, cap.has_backing, cap.disk_only, cap.created_at FROM sandbox_session_captures cap
 WHERE cap.state='consumed' AND NOT EXISTS (SELECT 1 FROM sandbox_sessions f
   WHERE f.fork_capture_id=cap.id AND f.state IN ('queued','starting'))
 AND NOT EXISTS (SELECT 1 FROM sandbox_session_captures d WHERE d.delta_base=cap.id)
 AND NOT EXISTS (SELECT 1 FROM sandbox_sessions sb WHERE sb.id=cap.session_id AND sb.state IN ('ready','frozen','pausing')
   AND cap.purpose='pause' AND cap.fc_version <> ''
   AND NOT EXISTS (SELECT 1 FROM sandbox_session_captures n WHERE n.session_id=cap.session_id AND n.purpose='pause' AND n.fc_version <> ''
     AND (n.created_at, n.id) > (cap.created_at, cap.id)))
 ORDER BY cap.checked_at NULLS FIRST, cap.created_at, cap.id LIMIT sqlc.arg(max_rows)::integer;

-- name: TouchSandboxSessionCaptures :exec
-- A sweep found these captures not yet uploaded: the next sweeps take
-- others first.
UPDATE sandbox_session_captures SET checked_at=now() WHERE id = ANY(sqlc.arg(ids)::uuid[]);

-- name: RecordAbandonedSandboxSessionCapture :exec
-- A pause agentd never saw answered: vmmd may have written a capture under
-- its key, so a consumed row lets the sweep delete it.
INSERT INTO sandbox_session_captures (id, session_id, account_id, node_id, storage_key, vmstate_storage_key, fc_version,
  mem_bytes, has_backing, state, consumed_at)
SELECT sqlc.arg(capture_id)::text::uuid, sb.id, sb.account_id, sqlc.arg(node_id)::text, sqlc.arg(storage_key)::text,
  sqlc.arg(vmstate_storage_key)::text, '', 0, true, 'consumed', now()
  FROM sandbox_sessions sb WHERE sb.id=sqlc.arg(session_id)::text::uuid
ON CONFLICT (id) DO NOTHING;

-- name: ListNodeOnlySandboxCaptures :many
-- Live captures of paused sessions the shared store may not hold yet
-- (durability node): agentd checks each and marks it remote once it does
-- (ADR-20261122132055 §2).
WITH RECURSIVE picked AS (
  SELECT cap.id, cap.delta_base, cap.checked_at, cap.created_at FROM sandbox_session_captures cap JOIN sandbox_sessions sb ON sb.id=cap.session_id
   WHERE cap.state='live' AND cap.purpose='pause' AND sb.state='paused' AND sb.durability='node'
   ORDER BY cap.checked_at NULLS FIRST, cap.created_at, cap.id LIMIT sqlc.arg(max_rows)::integer
), chain(capture_id, id, storage_key, delta_base, depth) AS (
  -- The bases a delta capture rebuilds from (memory delta amendment).
  SELECT p.id, b.id, b.storage_key, b.delta_base, 1 FROM picked p JOIN sandbox_session_captures b ON b.id=p.delta_base
  UNION ALL
  SELECT chain.capture_id, b.id, b.storage_key, b.delta_base, chain.depth + 1
    FROM chain JOIN sandbox_session_captures b ON b.id=chain.delta_base WHERE chain.depth < 9
)
SELECT cap.id::text AS id, cap.session_id::text AS session_id, cap.account_id::text AS account_id, cap.storage_key,
  cap.vmstate_storage_key, cap.has_backing, cap.disk_only, coalesce(cap.volume_backup_id::text, '')::text AS volume_backup_id,
  (vol.session_id IS NOT NULL)::boolean AS has_volume,
  coalesce((SELECT array_agg(chain.storage_key ORDER BY chain.depth) FROM chain WHERE chain.capture_id=cap.id), '{}')::text[] AS delta_chain_keys
  FROM picked JOIN sandbox_session_captures cap ON cap.id=picked.id
  LEFT JOIN sandbox_volumes vol ON vol.session_id=cap.session_id
 ORDER BY cap.checked_at NULLS FIRST, cap.created_at, cap.id;

-- name: MarkSandboxCaptureRemote :execrows
WITH uploaded AS (
  UPDATE sandbox_session_captures SET uploaded_at=coalesce(uploaded_at, now())
   WHERE id=sqlc.arg(capture_id)::text::uuid AND session_id=sqlc.arg(session_id)::text::uuid AND state='live'
  RETURNING id
)
UPDATE sandbox_sessions sb SET durability='remote', updated_at=now()
 WHERE sb.id=sqlc.arg(session_id)::text::uuid AND sb.state='paused' AND sb.durability='node'
 AND EXISTS (SELECT 1 FROM uploaded);

-- name: MarkSandboxSessionVolumeNode :one
-- ADR-20261122132055 §4: the session's VM booted on node_id with its volume
-- at size_gb, so that node holds the newest copy; it returns the node that
-- held it before, whose copy is now stale.
WITH prev AS (
  SELECT node_id FROM sandbox_volumes WHERE session_id=sqlc.arg(session_id)::text::uuid
)
INSERT INTO sandbox_volumes AS v (session_id, account_id, node_id, size_gb)
SELECT sb.id, sb.account_id, sqlc.arg(node_id)::text, sqlc.arg(size_gb)::integer FROM sandbox_sessions sb
 WHERE sb.id=sqlc.arg(session_id)::text::uuid AND sb.lease_token=sqlc.arg(lease_token)::text
ON CONFLICT (session_id) DO UPDATE SET node_id=excluded.node_id, size_gb=excluded.size_gb, updated_at=now()
RETURNING coalesce((SELECT node_id FROM prev), '')::text AS previous_node_id;

-- name: RecordSandboxVolumeBackup :one
-- One backup vmmd reported for a session agentd holds; it becomes the
-- session's newest, unless it is an abandoned capture's (newest false),
-- which the sweep deletes as superseded. A replayed report changes nothing.
WITH backup AS (
  INSERT INTO sandbox_volume_backups (id, session_id, account_id, node_id, reason, state, size_bytes, data_chunks, uploaded_bytes)
  SELECT sqlc.arg(backup_id)::text::uuid, sb.id, sb.account_id, sqlc.arg(node_id)::text, sqlc.arg(reason)::text,
    sqlc.arg(state)::text, sqlc.arg(size_bytes)::bigint, sqlc.arg(data_chunks)::integer, sqlc.arg(uploaded_bytes)::bigint
  FROM sandbox_sessions sb WHERE sb.id=sqlc.arg(session_id)::text::uuid AND sb.lease_token=sqlc.arg(lease_token)::text
  ON CONFLICT (id) DO NOTHING
  RETURNING session_id, id
), latest AS (
  UPDATE sandbox_volumes v SET latest_backup_id=b.id, updated_at=now() FROM backup b
   WHERE v.session_id=b.session_id AND sqlc.arg(newest)::boolean
  RETURNING v.session_id
)
SELECT count(*)::bigint AS recorded FROM backup;

-- name: MarkSandboxVolumeBackupStored :execrows
UPDATE sandbox_volume_backups SET state='stored' WHERE id=sqlc.arg(backup_id)::text::uuid AND state='uploading';

-- name: ListSupersededSandboxVolumeBackups :many
-- Backups other than their session's newest that no live capture names
-- (older ones, and abandoned captures' recorded after it): the
-- sweep deletes their manifests. A pause's upload still running is left
-- until vmmd would have given it up (upload_window_seconds, from
-- api.SandboxCaptureUploadSec).
SELECT b.id::text AS id, b.session_id::text AS session_id, b.account_id::text AS account_id
  FROM sandbox_volume_backups b
  JOIN sandbox_volumes v ON v.session_id=b.session_id
  JOIN sandbox_volume_backups l ON l.id=v.latest_backup_id
 WHERE b.state <> 'deleted' AND b.id <> l.id
   AND (b.state='stored' OR b.created_at < now() - make_interval(secs=>sqlc.arg(upload_window_seconds)::double precision))
   AND NOT EXISTS (SELECT 1 FROM sandbox_session_captures c WHERE c.volume_backup_id=b.id
     AND (c.state='live' OR EXISTS (SELECT 1 FROM sandbox_sessions f WHERE f.fork_capture_id=c.id AND f.state IN ('queued','starting'))))
 ORDER BY b.created_at, b.id LIMIT sqlc.arg(max_rows)::integer;

-- name: ListEndedSandboxVolumes :many
-- Volumes of sessions that ended: the sweep deletes the node's copy and
-- every backup, then the row. A backup a live capture (a checkpoint's, or
-- one a fork still starts from) names stays, and with it the row (held);
-- the node copy goes once that backup is stored, since starts restore it
-- from the shared store. A held volume with its copy gone and no other
-- backup left is not listed again.
SELECT v.session_id::text AS session_id, v.account_id::text AS account_id, v.node_id,
  EXISTS (SELECT 1 FROM sandbox_volume_backups b WHERE b.session_id=v.session_id AND b.state <> 'deleted' AND EXISTS (SELECT 1 FROM sandbox_session_captures c WHERE c.volume_backup_id=b.id
       AND (c.state='live' OR EXISTS (SELECT 1 FROM sandbox_sessions f WHERE f.fork_capture_id=c.id AND f.state IN ('queued','starting')))))::boolean AS held
  FROM sandbox_volumes v JOIN sandbox_sessions sb ON sb.id=v.session_id
 WHERE sb.state IN ('closed','expired','failed')
   AND NOT EXISTS (SELECT 1 FROM sandbox_volume_backups b WHERE b.session_id=v.session_id AND b.state <> 'stored' AND b.state <> 'deleted'
     AND EXISTS (SELECT 1 FROM sandbox_session_captures c WHERE c.volume_backup_id=b.id
       AND (c.state='live' OR EXISTS (SELECT 1 FROM sandbox_sessions f WHERE f.fork_capture_id=c.id AND f.state IN ('queued','starting')))))
   AND (v.node_copy_deleted_at IS NULL
     OR EXISTS (SELECT 1 FROM sandbox_volume_backups b WHERE b.session_id=v.session_id AND b.state <> 'deleted'
       AND NOT EXISTS (SELECT 1 FROM sandbox_session_captures c WHERE c.volume_backup_id=b.id
       AND (c.state='live' OR EXISTS (SELECT 1 FROM sandbox_sessions f WHERE f.fork_capture_id=c.id AND f.state IN ('queued','starting'))))))
 ORDER BY v.updated_at, v.session_id LIMIT sqlc.arg(max_rows)::integer;

-- name: MarkSandboxVolumeNodeCopyDeleted :exec
-- A held ended volume's node copy is gone; the row stays for its backup.
UPDATE sandbox_volumes SET node_copy_deleted_at=coalesce(node_copy_deleted_at, now()), updated_at=now()
 WHERE session_id=sqlc.arg(session_id)::text::uuid;

-- name: ListSandboxVolumeBackupIDs :many
-- A session's backups not deleted that no live capture holds.
SELECT b.id::text AS id FROM sandbox_volume_backups b
 WHERE b.session_id=sqlc.arg(session_id)::text::uuid AND b.state <> 'deleted'
   AND NOT EXISTS (SELECT 1 FROM sandbox_session_captures c WHERE c.volume_backup_id=b.id
       AND (c.state='live' OR EXISTS (SELECT 1 FROM sandbox_sessions f WHERE f.fork_capture_id=c.id AND f.state IN ('queued','starting'))))
 ORDER BY b.created_at, b.id;

-- name: MarkSandboxVolumeBackupDeleted :execrows
UPDATE sandbox_volume_backups SET state='deleted', deleted_at=now()
 WHERE id=sqlc.arg(backup_id)::text::uuid AND state <> 'deleted';

-- name: DeleteSandboxVolume :execrows
DELETE FROM sandbox_volumes v USING sandbox_sessions sb
 WHERE v.session_id=sqlc.arg(session_id)::text::uuid AND sb.id=v.session_id AND sb.state IN ('closed','expired','failed')
   AND NOT EXISTS (SELECT 1 FROM sandbox_volume_backups b WHERE b.session_id=v.session_id AND b.state <> 'deleted');

-- name: RecordSandboxStorageHour :execrows
-- ADR-20261122132055 §8: each account's paused sessions and the bytes they
-- keep stored in the given UTC hour. §8 amendment 1: every sweep of the
-- hour records, and a row keeps each column's peak, so a session paused
-- after the hour's first sweep counts. A capture
-- counts its memory and vmstate bytes, a volume the data chunks of its
-- newest backup (4194304 is volbackup.ChunkBytes). ADR-20261128180713 §2:
-- an account's saved browser profiles count too, with or without paused
-- sessions, and ADR-20261201081510 §4 its stored browser recordings.
-- Organization profiles (ADR-20261203195815 §1) are not an account's and
-- are left out: this table keys accounts. ADR-20261209094558 §1.6: a
-- checkpoint's capture adds to capture bytes and its volume backup's data
-- chunks to volume bytes, for as long as the checkpoint is not deleted;
-- §2.6: a named volume's stored versions add their data chunks to volume
-- bytes until the sweep deletes them. §1.6/§2.6: agentd passes each
-- account's volume bytes with shared chunks counted once (dedup_*), read
-- from the manifests MeteredSandboxVolumeManifests lists; an account it
-- does not pass is summed per backup as before.
WITH dedup AS (
  -- Two arrays of one length, zipped.
  SELECT unnest(sqlc.arg(dedup_account_ids)::text[])::uuid AS account_id,
    unnest(sqlc.arg(dedup_volume_bytes)::bigint[])::bigint AS volume_bytes
), paused AS (
  SELECT sb.account_id, count(*)::integer AS sessions,
    coalesce(sum(cap.bytes), 0)::bigint AS capture_bytes, coalesce(sum(vol.bytes), 0)::bigint AS volume_bytes
    FROM sandbox_sessions sb
    LEFT JOIN LATERAL (SELECT c.mem_bytes + c.vmstate_bytes AS bytes FROM sandbox_session_captures c
      WHERE c.session_id=sb.id AND c.state='live' AND c.purpose='pause') cap ON true
    LEFT JOIN LATERAL (SELECT b.data_chunks::bigint * 4194304 AS bytes FROM sandbox_volumes v
      JOIN sandbox_volume_backups b ON b.id=v.latest_backup_id WHERE v.session_id=sb.id AND b.state <> 'deleted') vol ON true
   WHERE sb.state='paused'
   GROUP BY sb.account_id
), checkpoints AS (
  SELECT k.account_id, coalesce(sum(c.mem_bytes + c.vmstate_bytes), 0)::bigint AS capture_bytes,
    coalesce(sum(b.data_chunks::bigint * 4194304), 0)::bigint AS volume_bytes
    FROM sandbox_checkpoints k
    JOIN sandbox_session_captures c ON c.id=k.capture_id AND c.state='live'
    LEFT JOIN sandbox_volume_backups b ON b.id=c.volume_backup_id AND b.state <> 'deleted'
   WHERE k.deleted_at IS NULL
   GROUP BY k.account_id
), named AS (
  SELECT x.account_id, sum(x.data_chunks::bigint * 4194304)::bigint AS volume_bytes
    FROM sandbox_named_volume_versions x
   WHERE x.state='stored'
   GROUP BY x.account_id
), profiles AS (
  SELECT p.account_id, sum(p.bytes)::bigint AS bytes FROM sandbox_browser_profiles p
   JOIN accounts a ON a.id = p.account_id
   WHERE p.storage_key IS NOT NULL
   GROUP BY p.account_id
), recordings AS (
  SELECT g.account_id, sum(g.bytes)::bigint AS bytes FROM sandbox_browser_recording_segments g
    JOIN sandbox_browser_recordings r ON r.id = g.recording_id
   WHERE g.state='stored' AND r.delete_requested_at IS NULL
   GROUP BY g.account_id
), accounts_metered AS (
  SELECT account_id FROM paused UNION SELECT account_id FROM profiles UNION SELECT account_id FROM recordings
  UNION SELECT account_id FROM checkpoints UNION SELECT account_id FROM named
)
INSERT INTO sandbox_storage_hours (account_id, hour, paused_sessions, capture_bytes, volume_bytes, browser_profile_bytes,
  browser_recording_bytes)
SELECT m.account_id, sqlc.arg(hour)::timestamptz,
  coalesce(pa.sessions, 0), coalesce(pa.capture_bytes, 0) + coalesce(ck.capture_bytes, 0),
  coalesce(dd.volume_bytes, coalesce(pa.volume_bytes, 0) + coalesce(ck.volume_bytes, 0) + coalesce(nv.volume_bytes, 0)), coalesce(pr.bytes, 0),
  coalesce(rc.bytes, 0)
  FROM accounts_metered m
  LEFT JOIN paused pa ON pa.account_id=m.account_id
  LEFT JOIN profiles pr ON pr.account_id=m.account_id
  LEFT JOIN recordings rc ON rc.account_id=m.account_id
  LEFT JOIN checkpoints ck ON ck.account_id=m.account_id
  LEFT JOIN named nv ON nv.account_id=m.account_id
  LEFT JOIN dedup dd ON dd.account_id=m.account_id
ON CONFLICT (account_id, hour) DO UPDATE SET
  paused_sessions = GREATEST(sandbox_storage_hours.paused_sessions, excluded.paused_sessions),
  capture_bytes = GREATEST(sandbox_storage_hours.capture_bytes, excluded.capture_bytes),
  volume_bytes = GREATEST(sandbox_storage_hours.volume_bytes, excluded.volume_bytes),
  browser_profile_bytes = GREATEST(sandbox_storage_hours.browser_profile_bytes, excluded.browser_profile_bytes),
  browser_recording_bytes = GREATEST(sandbox_storage_hours.browser_recording_bytes, excluded.browser_recording_bytes)
WHERE excluded.paused_sessions > sandbox_storage_hours.paused_sessions
   OR excluded.capture_bytes > sandbox_storage_hours.capture_bytes
   OR excluded.volume_bytes > sandbox_storage_hours.volume_bytes
   OR excluded.browser_profile_bytes > sandbox_storage_hours.browser_profile_bytes
   OR excluded.browser_recording_bytes > sandbox_storage_hours.browser_recording_bytes;

-- name: LastSandboxStorageSweep :one
-- ADR-20261122132055 §8 amendment 1: the newest UTC hour a storage sweep
-- recorded; NULL before the first.
SELECT max(hour)::timestamptz AS hour FROM sandbox_storage_sweeps;

-- name: RecordSandboxStorageSweep :exec
-- The UTC hour a storage sweep metered, once every account's row for it is
-- written.
INSERT INTO sandbox_storage_sweeps (hour) VALUES (sqlc.arg(hour)::timestamptz)
ON CONFLICT (hour) DO NOTHING;

-- name: MeteredSandboxVolumeManifests :many
-- The volume manifests RecordSandboxStorageHour meters: paused sessions'
-- newest backups, live checkpoints' backups and named volumes' stored
-- versions. owner_id is the manifest's volume in its key. Every sweep reads
-- them all: a row keeps the hour's peak (§8 amendment 1).
SELECT m.account_id::text AS account_id, m.owner_id, m.manifest_id, m.data_chunks FROM (
SELECT sb.account_id, b.session_id::text AS owner_id, b.id::text AS manifest_id, b.data_chunks
  FROM sandbox_sessions sb
  JOIN sandbox_volumes v ON v.session_id=sb.id
  JOIN sandbox_volume_backups b ON b.id=v.latest_backup_id AND b.state <> 'deleted'
 WHERE sb.state='paused'
UNION ALL
SELECT k.account_id, b.session_id::text, b.id::text, b.data_chunks
  FROM sandbox_checkpoints k
  JOIN sandbox_session_captures c ON c.id=k.capture_id AND c.state='live'
  JOIN sandbox_volume_backups b ON b.id=c.volume_backup_id AND b.state <> 'deleted'
 WHERE k.deleted_at IS NULL
UNION ALL
SELECT x.account_id, x.volume_id::text, x.id::text, x.data_chunks
  FROM sandbox_named_volume_versions x
 WHERE x.state='stored'
) m;

-- name: ListSandboxStorageHours :many
-- An account's metered hours from from_hour (inclusive) to to_hour
-- (exclusive), oldest first.
SELECT hour, paused_sessions, capture_bytes, volume_bytes, browser_profile_bytes, browser_recording_bytes FROM sandbox_storage_hours
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND hour >= sqlc.arg(from_hour)::timestamptz AND hour < sqlc.arg(to_hour)::timestamptz
 ORDER BY hour;

-- name: GetSandboxForkSource :one
-- ADR-20261122132055 §3: the session a fork request names, locked so its
-- forks see one state.
SELECT state, (task_kind IS NOT NULL)::boolean AS is_task,
  coalesce((SELECT c.id::text FROM sandbox_session_captures c
    WHERE c.session_id=sb.id AND c.state='live' AND c.purpose='pause'), '')::text AS pause_capture_id,
  (close_requested_at IS NOT NULL)::boolean AS close_requested
 FROM sandbox_sessions sb WHERE sb.id=sqlc.arg(session_id)::text::uuid AND sb.account_id=sqlc.arg(account_id)::text::uuid
 FOR UPDATE OF sb;

-- name: InsertSandboxFork :one
-- A fork is a new session with its source's machine, network, image and
-- volume size, action cap (ADR-20261203195815 §4), locale, timezone and
-- location (ADR-20261204171327 §1), device (ADR-20261205144118 §1) and
-- body capture (ADR-20261206083500 §3), dialog policy
-- (ADR-20261206152828 §2), request rules (ADR-20261214102716 §3; the
-- capture's guest already runs them) and brokered credentials (ADR-20261208174206
-- §6), queued until its capture is uploaded.
INSERT INTO sandbox_sessions (account_id,tenant_id,kind,preset,ram_mb,network_mode,idle_timeout_sec,expires_at,labels,
  image_ref,image_job_id,template_id,browser,desktop_resolution,egress_allow,egress_deny,egress_report_allow,egress_report_deny,network_policy_id,network_policy_revision,own_egress_allow,own_egress_deny,own_egress_report,vcpu,volume_gb,forked_from,fork_capture_id,egress_proxy_id,static_egress,max_actions,
  locale,timezone,geo_latitude,geo_longitude,geo_accuracy_m,device,viewport_width,viewport_height,viewport_scale,viewport_mobile,user_agent,
  browser_capture_bodies,browser_payment_frames,browser_signed_requests,browser_dialogs,browser_request_rules,browser_request_rules_revision,browser_request_rules_applied,docker,requires_app_read,pinned_template_rootfs_key,pinned_template_start_cmd,pinned_template_ready_cmd,pinned_template_ready_timeout_s,pinned_registry_rootfs_key,
  credentials_sealed,credentials_set,credentials,created_by_key_id,created_by_run_token_id,paused_retention_sec,name)
SELECT src.account_id, src.tenant_id, sqlc.arg(kind)::text, src.preset, src.ram_mb, src.network_mode, src.idle_timeout_sec,
  sqlc.arg(expires_at)::timestamptz, sqlc.arg(labels)::jsonb, src.image_ref, src.image_job_id, src.template_id, src.browser, src.desktop_resolution,
  src.egress_allow, src.egress_deny, src.egress_report_allow, src.egress_report_deny, src.network_policy_id, src.network_policy_revision, src.own_egress_allow, src.own_egress_deny, src.own_egress_report, src.vcpu, src.volume_gb, src.id, NULLIF(sqlc.arg(fork_capture_id)::text, '')::uuid,
  src.egress_proxy_id, src.static_egress, src.max_actions, src.locale, src.timezone, src.geo_latitude, src.geo_longitude, src.geo_accuracy_m,
  src.device, src.viewport_width, src.viewport_height, src.viewport_scale, src.viewport_mobile, src.user_agent,
  src.browser_capture_bodies,src.browser_payment_frames,src.browser_signed_requests,src.browser_dialogs,src.browser_request_rules,src.browser_request_rules_revision,src.browser_request_rules_applied,src.docker,src.requires_app_read,src.pinned_template_rootfs_key,src.pinned_template_start_cmd,
  src.pinned_template_ready_cmd,src.pinned_template_ready_timeout_s,src.pinned_registry_rootfs_key,
  -- ADR-20261208174206 §6: the fork restores its source's memory, so it
  -- trusts the same CA and holds the same placeholders.
  src.credentials_sealed,src.credentials_set,src.credentials,
  sqlc.narg(created_by_key_id)::text::uuid, sqlc.narg(created_by_run_token_id)::text::uuid,
  -- A persistent fork keeps its source's paused retention (ADR-20261227171500 §3).
  CASE WHEN sqlc.arg(kind)::text='persistent' THEN src.paused_retention_sec END, sqlc.narg(name)::text
 FROM sandbox_sessions src WHERE src.id=sqlc.arg(source_id)::text::uuid AND src.account_id=sqlc.arg(account_id)::text::uuid
RETURNING id::text AS id;

-- name: RequestSandboxSessionFork :execrows
-- A running source's fork capture is agentd's: apid records the request.
UPDATE sandbox_sessions SET fork_requested_at=coalesce(fork_requested_at, now()), updated_at=now()
 WHERE id=sqlc.arg(session_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid
 AND state IN ('starting','ready','frozen','pausing');

-- name: NotifySandboxActionCreated :exec
-- ADR-20261124075005 amendment 20: wakes the agentd replica holding the
-- session to send its new action now, instead of at its next poll.
SELECT pg_notify('sandbox_action_created', sqlc.arg(session_id)::text);

-- name: NotifySandboxActionEnded :exec
-- Amendment 20: wakes apid to deliver an ended action's result now.
SELECT pg_notify('sandbox_action_ended', sqlc.arg(session_id)::text);

-- name: NotifySandboxSessionRequest :exec
-- Wakes the agentd replica holding a session to renew its lease now and see
-- a pause, close or fork request, instead of at its next renewal. The row is
-- the request; this is only a nudge (sent at commit inside a transaction).
SELECT pg_notify('sandbox_session_request', sqlc.arg(session_id)::text);

-- name: RecordSandboxSessionFork :one
-- vmmd captured the running source: the capture serves the forks waiting
-- for one, and the request is answered.
WITH source AS (
  SELECT id, account_id FROM sandbox_sessions
   WHERE id=sqlc.arg(session_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text
), capture AS (
  INSERT INTO sandbox_session_captures (id, session_id, account_id, node_id, storage_key, vmstate_storage_key, fc_version,
    mem_bytes, vmstate_bytes, has_backing, volume_backup_id, purpose)
  SELECT sqlc.arg(capture_id)::text::uuid, id, account_id, sqlc.arg(node_id)::text, sqlc.arg(storage_key)::text,
    sqlc.arg(vmstate_storage_key)::text, sqlc.arg(fc_version)::text, sqlc.arg(mem_bytes)::bigint, sqlc.arg(vmstate_bytes)::bigint,
    sqlc.arg(has_backing)::boolean, NULLIF(sqlc.arg(volume_backup_id)::text, '')::uuid, 'fork'
  FROM source
  RETURNING id, session_id
), forks AS (
  UPDATE sandbox_sessions f SET fork_capture_id=c.id, updated_at=now() FROM capture c
   WHERE f.forked_from=c.session_id AND f.fork_capture_id IS NULL AND f.state='queued'
  RETURNING f.id
), answered AS (
  UPDATE sandbox_sessions sb SET fork_requested_at=NULL, updated_at=now() FROM capture c WHERE sb.id=c.session_id
)
SELECT count(*)::bigint AS forks FROM forks;

-- name: ListUnuploadedSandboxForkCaptures :many
-- Captures forks wait for that the shared store may not hold yet: a live
-- fork capture, or a pause capture a queued fork names (its session may have
-- resumed before the upload). agentd checks each and marks it uploaded once
-- the store holds it, and its forks become claimable. A live checkpoint
-- capture too (ADR-20261209094558 §1.3): its checkpoint is ready once
-- uploaded.
WITH RECURSIVE picked AS (
  SELECT cap.id, cap.delta_base FROM sandbox_session_captures cap WHERE cap.uploaded_at IS NULL
   AND ((cap.purpose IN ('fork','checkpoint') AND cap.state='live')
     OR EXISTS (SELECT 1 FROM sandbox_sessions f WHERE f.fork_capture_id=cap.id AND f.state='queued'))
   ORDER BY cap.created_at, cap.id LIMIT sqlc.arg(max_rows)::integer
), chain(capture_id, id, storage_key, delta_base, depth) AS (
  -- The bases a delta capture rebuilds from (memory delta amendment).
  SELECT p.id, b.id, b.storage_key, b.delta_base, 1 FROM picked p JOIN sandbox_session_captures b ON b.id=p.delta_base
  UNION ALL
  SELECT chain.capture_id, b.id, b.storage_key, b.delta_base, chain.depth + 1
    FROM chain JOIN sandbox_session_captures b ON b.id=chain.delta_base WHERE chain.depth < 9
)
SELECT cap.id::text AS id, cap.session_id::text AS session_id, cap.account_id::text AS account_id, cap.node_id, cap.storage_key,
  cap.vmstate_storage_key, cap.has_backing, cap.disk_only, coalesce(cap.volume_backup_id::text, '')::text AS volume_backup_id,
  coalesce((SELECT array_agg(chain.storage_key ORDER BY chain.depth) FROM chain WHERE chain.capture_id=cap.id), '{}')::text[] AS delta_chain_keys
  FROM picked JOIN sandbox_session_captures cap ON cap.id=picked.id
 ORDER BY cap.created_at, cap.id;

-- name: MarkSandboxForkCaptureUploaded :execrows
UPDATE sandbox_session_captures SET uploaded_at=now()
 WHERE id=sqlc.arg(capture_id)::text::uuid AND uploaded_at IS NULL;

-- name: ConsumeSpentSandboxForkCaptures :execrows
-- A fork capture no fork waits for any more is used; the capture sweep
-- deletes its objects.
UPDATE sandbox_session_captures cap SET state='consumed', consumed_at=now()
 WHERE cap.purpose='fork' AND cap.state='live' AND cap.created_at < now() - interval '1 minute'
 AND NOT EXISTS (SELECT 1 FROM sandbox_sessions f WHERE f.fork_capture_id=cap.id AND f.state IN ('queued','starting'));

-- name: FailOrphanedSandboxForks :execrows
-- A fork whose source ended before it was captured never starts.
UPDATE sandbox_sessions f SET state='failed', outcome_code='fork_source_ended',
  outcome_message='the session it forked ended before the fork was taken', closed_at=now(), updated_at=now()
 FROM sandbox_sessions src
 WHERE f.forked_from=src.id AND f.state='queued' AND f.fork_capture_id IS NULL
 AND src.state IN ('closed','expired','failed');

-- name: GrowPausedSandboxVolume :one
-- PATCH {volume_gb} on a paused persistent session (ADR-20261122132055 §4):
-- the volume grows when the session resumes, never shrinks. The capture's
-- memory holds the filesystem at its old size, so a grow uses the capture
-- up: the session resumes cold onto the grown volume, its files kept and
-- its processes started again. A filesystem pause's capture holds no memory
-- (ADR-20261224185300) and stays. A session with a checkpoint still saving
-- is not grown (ADR-20261209094558 §1.4): that capture is taken at the
-- size the checkpoint recorded.
WITH old AS (
  SELECT id, coalesce(volume_gb, 0) AS volume_gb FROM sandbox_sessions
   WHERE id=sqlc.arg(session_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid
     AND kind='persistent' AND state='paused' AND coalesce(volume_gb, 0) <= sqlc.arg(volume_gb)::integer
     AND checkpoint_requested_at IS NULL
   FOR UPDATE
), grown AS (
  UPDATE sandbox_sessions sb SET volume_gb=sqlc.arg(volume_gb)::integer, updated_at=now()
    FROM old WHERE sb.id=old.id
  RETURNING sb.id, old.volume_gb < sqlc.arg(volume_gb)::integer AS larger
), used AS (
  UPDATE sandbox_session_captures SET state='consumed', consumed_at=now()
   WHERE session_id IN (SELECT id FROM grown WHERE larger) AND state='live' AND purpose <> 'checkpoint' AND NOT disk_only
)
SELECT id::text AS id FROM grown;

-- name: DeleteSandboxSessionCapture :execrows
DELETE FROM sandbox_session_captures cap WHERE cap.id=sqlc.arg(capture_id)::text::uuid AND cap.state='consumed'
 AND NOT EXISTS (SELECT 1 FROM sandbox_sessions f WHERE f.fork_capture_id=cap.id AND f.state IN ('queued','starting'))
 AND NOT EXISTS (SELECT 1 FROM sandbox_session_captures d WHERE d.delta_base=cap.id)
 AND NOT EXISTS (SELECT 1 FROM sandbox_sessions sb WHERE sb.id=cap.session_id AND sb.state IN ('ready','frozen','pausing')
   AND cap.purpose='pause' AND cap.fc_version <> ''
   AND NOT EXISTS (SELECT 1 FROM sandbox_session_captures n WHERE n.session_id=cap.session_id AND n.purpose='pause' AND n.fc_version <> ''
     AND (n.created_at, n.id) > (cap.created_at, cap.id)));

-- name: ExpireQueuedSandboxSessions :execrows
-- A session still queued at its end never starts.
UPDATE sandbox_sessions SET state='expired', outcome_code='lifetime', outcome_message='the session ended before it started',
  closed_at=now(), updated_at=now()
 WHERE state='queued' AND expires_at <= now();

-- name: FailImageUnavailableSandboxSessions :execrows
-- A queued session whose image cannot be had never starts: its runner job
-- was evicted or deleted, its image failed to pull, or its template was
-- deleted.
UPDATE sandbox_sessions sb SET state='failed',
  outcome_code=CASE WHEN sb.template_build_id IS NULL THEN 'image_unavailable' ELSE 'sandbox_template_build_unavailable' END,
  outcome_message=left(CASE WHEN sb.template_build_id IS NOT NULL
    THEN 'build ' || sb.template_build_id::text || ' of template ' || substr(sb.image_ref, 10) ||
      ' is no longer available. Start a new job to use the latest build'
    WHEN sb.image_ref LIKE 'template:%'
    THEN 'the template ' || substr(sb.image_ref, 10) || ' was deleted before the session started'
    ELSE 'the image ' || sb.image_ref || ' could not be prepared' ||
      coalesce(': ' || (SELECT j.image_materialization_error FROM jobs j WHERE j.id=sb.image_job_id), '') END, 2048),
  closed_at=now(), updated_at=now()
 WHERE sb.state='queued' AND sb.image_ref IS NOT NULL
 AND sb.pinned_template_rootfs_key IS NULL AND sb.pinned_registry_rootfs_key IS NULL
 AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.id=sb.image_job_id AND j.account_id=sb.account_id AND j.status <> 'deleted'
   AND NOT sb.requires_app_read AND j.image_materialization_status <> 'failed')
 AND NOT EXISTS (SELECT 1 FROM sandbox_templates t JOIN deployments d ON d.app_id=t.app_id
   WHERE t.id=sb.template_id AND t.account_id=sb.account_id AND NOT sb.requires_app_read AND d.deleted_at IS NULL AND d.rootfs_key <> ''
   AND NOT EXISTS (SELECT 1 FROM layer_artifact_retention r WHERE r.storage_key=d.rootfs_key AND r.state<>'retained')
   AND (
     (sb.template_build_id IS NULL AND d.status='live') OR
     (d.id=sb.template_build_id AND d.status IN ('live','superseded'))));

-- name: SandboxSnapshotBytesUsed :one
-- ADR-20261027090013 step 7: an account's persisted workspaces count their
-- size once ready and their reservation while pending, until agentd deletes
-- them.
SELECT coalesce(sum(coalesce(bytes, reserved_bytes)), 0)::bigint FROM sandbox_workspace_snapshots
 WHERE account_id=sqlc.arg(account_id)::text::uuid;

-- name: InsertSandboxSnapshot :exec
-- A protected snapshot of a platform tenant's session is for that tenant too.
INSERT INTO sandbox_workspace_snapshots (id,account_id,sandbox_id,storage_key,reserved_bytes,expires_at,sha256,requires_app_read,app_read_tenant_id)
VALUES (sqlc.arg(snapshot_id)::text::uuid,sqlc.arg(account_id)::text::uuid,sqlc.arg(sandbox_id)::text::uuid,sqlc.arg(storage_key)::text,
  sqlc.arg(reserved_bytes)::bigint,sqlc.arg(expires_at)::timestamptz,sqlc.narg(source_sha256)::text,coalesce((
    SELECT sb.requires_app_read FROM sandbox_sessions sb
    WHERE sb.id=sqlc.arg(sandbox_id)::text::uuid AND sb.account_id=sqlc.arg(account_id)::text::uuid
  ), false),(
    SELECT sb.tenant_id FROM sandbox_sessions sb
    WHERE sb.id=sqlc.arg(sandbox_id)::text::uuid AND sb.account_id=sqlc.arg(account_id)::text::uuid AND sb.requires_app_read
  ));

-- name: RetainLiveSandboxJobSource :one
-- A job may queue until its sandbox expires. Keep the source live for that
-- interval, and require that it was still available when admission locked it.
UPDATE sandbox_workspace_snapshots
 SET expires_at = greatest(expires_at, sqlc.arg(sandbox_expires_at)::timestamptz)
 WHERE id=sqlc.arg(snapshot_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid
   AND state='ready' AND delete_requested_at IS NULL AND expires_at > clock_timestamp()
 RETURNING expires_at;

-- name: FindSandboxSourceSnapshot :one
-- The nil origin identifies direct uploads, whose digest is recorded at reservation.
SELECT id::text AS id,account_id::text AS account_id,sandbox_id::text AS sandbox_id,state,storage_key,reserved_bytes,
  coalesce(bytes, 0)::bigint AS bytes,coalesce(sha256, '')::text AS sha256,expires_at,delete_requested_at,created_at,ready_at,requires_app_read,unpacked_bytes,
  coalesce(app_read_tenant_id::text, '')::text AS app_read_tenant_id
 FROM sandbox_workspace_snapshots
 WHERE account_id=sqlc.arg(account_id)::text::uuid
 AND sandbox_id='00000000-0000-0000-0000-000000000000'::uuid AND sha256=sqlc.arg(sha256)::text
 AND NOT requires_app_read AND expires_at > now() AND delete_requested_at IS NULL
 ORDER BY created_at DESC, id DESC LIMIT 1;

-- name: CompleteSandboxSnapshot :execrows
UPDATE sandbox_workspace_snapshots SET state='ready', bytes=sqlc.arg(bytes)::bigint, sha256=sqlc.arg(sha256)::text,
  unpacked_bytes=sqlc.narg(unpacked_bytes)::bigint, ready_at=now()
 WHERE id=sqlc.arg(snapshot_id)::text::uuid AND state='pending' AND delete_requested_at IS NULL
 AND (sqlc.arg(storage_key)::text = '' OR storage_key=sqlc.arg(storage_key)::text)
 AND (sha256 IS NULL OR sha256=sqlc.arg(sha256)::text) AND sqlc.arg(bytes)::bigint <= reserved_bytes
 AND (sandbox_id<>'00000000-0000-0000-0000-000000000000'::uuid OR
      (expires_at>now() AND created_at>=now()-make_interval(secs=>sqlc.arg(source_pending_ttl_seconds)::double precision)));

-- name: RequestPendingSandboxSourceDelete :execrows
UPDATE sandbox_workspace_snapshots SET delete_requested_at=now()
 WHERE id=sqlc.arg(snapshot_id)::text::uuid AND sandbox_id='00000000-0000-0000-0000-000000000000'::uuid
 AND state='pending' AND delete_requested_at IS NULL;

-- name: ExpireRejectedSandboxSnapshot :exec
-- The node finished the upload, so the sweeper can delete the fenced object.
UPDATE sandbox_workspace_snapshots SET expires_at = LEAST(expires_at, now())
 WHERE id=sqlc.arg(snapshot_id)::text::uuid AND storage_key=sqlc.arg(storage_key)::text
   AND state='pending' AND delete_requested_at IS NOT NULL;

-- name: DeleteSandboxSnapshot :execrows
DELETE FROM sandbox_workspace_snapshots WHERE id=sqlc.arg(snapshot_id)::text::uuid;

-- name: DeleteReservedSandboxSnapshot :exec
DELETE FROM sandbox_workspace_snapshots
 WHERE id=sqlc.arg(snapshot_id)::text::uuid AND storage_key=sqlc.arg(storage_key)::text;

-- name: GetSandboxSnapshot :one
SELECT id::text AS id,account_id::text AS account_id,sandbox_id::text AS sandbox_id,state,storage_key,reserved_bytes,
  coalesce(bytes, 0)::bigint AS bytes,coalesce(sha256, '')::text AS sha256,expires_at,delete_requested_at,created_at,ready_at,requires_app_read,unpacked_bytes,
  coalesce(app_read_tenant_id::text, '')::text AS app_read_tenant_id
 FROM sandbox_workspace_snapshots WHERE id=sqlc.arg(snapshot_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid;

-- name: ListSandboxSnapshots :many
-- Newest first, without the ones apid asked to delete; a page continues
-- before the (created_at, id) of the last row.
SELECT id::text AS id,account_id::text AS account_id,sandbox_id::text AS sandbox_id,state,storage_key,reserved_bytes,
  coalesce(bytes, 0)::bigint AS bytes,coalesce(sha256, '')::text AS sha256,expires_at,delete_requested_at,created_at,ready_at,requires_app_read,unpacked_bytes,
  coalesce(app_read_tenant_id::text, '')::text AS app_read_tenant_id
 FROM sandbox_workspace_snapshots
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND delete_requested_at IS NULL
 AND (sqlc.narg(before_created_at)::timestamptz IS NULL OR (created_at, id) < (sqlc.narg(before_created_at)::timestamptz, sqlc.narg(before_id)::text::uuid))
 ORDER BY created_at DESC, id DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: RequestSandboxSnapshotDelete :execrows
-- apid's delete is a request; agentd's sweep deletes the archive and the row.
UPDATE sandbox_workspace_snapshots SET delete_requested_at=coalesce(delete_requested_at, now())
 WHERE id=sqlc.arg(snapshot_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid;

-- name: PutSandboxWorkspaceCancellation :exec
INSERT INTO idempotency_keys (key, account_id, response_status, response_body)
VALUES (sqlc.arg(cancellation_key)::text, sqlc.arg(account_id)::text::uuid, 204, ''::bytea)
ON CONFLICT (account_id, key) DO UPDATE SET created_at = now();

-- name: SandboxWorkspaceCanceled :one
SELECT EXISTS (
    SELECT FROM idempotency_keys
     WHERE key = sqlc.arg(cancellation_key)::text AND account_id = sqlc.arg(account_id)::text::uuid
       AND created_at > now() - interval '24 hours'
);

-- name: RequestPendingSandboxWorkspaceCaptureDelete :execrows
-- A capture can only discard the exact pending reservation it inspected.
UPDATE sandbox_workspace_snapshots SET delete_requested_at=now()
 WHERE id=sqlc.arg(snapshot_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid
   AND sandbox_id=sqlc.arg(sandbox_id)::text::uuid AND created_at=sqlc.arg(created_at)::timestamptz
   AND state='pending' AND delete_requested_at IS NULL;

-- name: ListSweepableSandboxSnapshots :many
-- What agentd's sweep deletes: archives past their retention, ones apid
-- asked to delete, and reservations never completed within pending_ttl.
SELECT s.id::text AS id, s.storage_key FROM sandbox_workspace_snapshots s
 WHERE s.expires_at <= now()
  OR (s.delete_requested_at IS NOT NULL AND NOT (s.state='pending' AND EXISTS (
     -- A canceled job can still have an upload in flight. Keep its
     -- fenced reservation until the uploader cleans up or the lease ages out.
     SELECT 1 FROM sandbox_jobs j
     WHERE j.account_id = s.account_id AND j.sandbox_id = s.sandbox_id AND j.cancel_requested
       AND j.progress->>'archive_attempt_snapshot_id' = s.id::text
  )))
  OR (s.state='pending' AND s.created_at < now()-make_interval(secs=>sqlc.arg(pending_ttl_seconds)::double precision))
  -- The worker can lose the reply or release its lease before the node
  -- records the archive. Sweep only the checkpointed, unclaimed result.
  -- A finishing job closes its session with its last save still the
  -- attempt. One it already recorded is claimed: a succeeding job's cache
  -- entry (the terminal checkpoint publishes it), or an artifact of any
  -- job that was not cancelled (failed jobs keep on_failure artifacts, and
  -- a failed job's attempt stays set after its terminal checkpoint).
  OR (state='ready' AND (id, account_id, sandbox_id) IN (
     SELECT (j.progress->>'archive_attempt_snapshot_id')::uuid, j.account_id, j.sandbox_id
     FROM sandbox_jobs j
     WHERE (j.cancel_requested OR j.state IN ('closing', 'failed', 'cancelled'))
       AND j.progress->>'archive_attempt_snapshot_id' IS NOT NULL
       AND j.progress->'archive'->>'snapshot_id' IS DISTINCT FROM j.progress->>'archive_attempt_snapshot_id'
       AND NOT (NOT j.cancel_requested AND (
         (j.state = 'closing' AND j.progress->>'finish_state' = 'succeeded'
          AND coalesce(j.progress->'cache', '[]') @> jsonb_build_array(jsonb_build_object('snapshot_id', j.progress->>'archive_attempt_snapshot_id')))
         OR (j.state IN ('closing', 'failed') AND j.progress->>'finish_state' IS DISTINCT FROM 'cancelled'
          AND coalesce(j.progress->'artifacts', '[]') @> jsonb_build_array(jsonb_build_object('archive',
              jsonb_build_object('snapshot_id', j.progress->>'archive_attempt_snapshot_id'))))))
  ))
 ORDER BY created_at LIMIT sqlc.arg(max_rows)::integer FOR UPDATE OF s SKIP LOCKED;

-- name: CountSandboxPorts :one
-- ADR-20261027090013 §11: a session's other exposed ports, against SandboxExposedPortsMax.
-- The browser's live view port (ADR-20261128180713 §1) takes none of them.
SELECT count(*)::integer FROM sandbox_ports WHERE sandbox_id=sqlc.arg(sandbox_id)::text::uuid AND port <> sqlc.arg(port)::integer
  AND port <> sqlc.arg(live_port)::integer;

-- name: LockLiveSandboxSession :one
-- Holds a live session's row while its ports change, so a port is never
-- added to a session as it ends.
SELECT state FROM sandbox_sessions WHERE id=sqlc.arg(session_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid
 AND state IN ('queued','starting','ready','frozen') AND close_requested_at IS NULL FOR UPDATE;

-- name: UpsertSandboxPort :one
-- Exposing an exposed port again changes its visibility; it keeps its
-- public TCP port when keep_tcp, and gives it up otherwise
-- (ADR-20261027090013 item 17). A NULL allowed_ips keeps the port's list
-- (ADR-20261224140700 §2).
INSERT INTO sandbox_ports (sandbox_id, account_id, port, visibility, allowed_ips)
VALUES (sqlc.arg(sandbox_id)::text::uuid, sqlc.arg(account_id)::text::uuid, sqlc.arg(port)::integer, sqlc.arg(visibility)::text,
  coalesce(sqlc.narg(allowed_ips)::text[], '{}'))
ON CONFLICT (sandbox_id, port) DO UPDATE SET visibility=EXCLUDED.visibility,
  tcp_public_port=CASE WHEN sqlc.arg(keep_tcp)::boolean THEN sandbox_ports.tcp_public_port END,
  allowed_ips=coalesce(sqlc.narg(allowed_ips)::text[], sandbox_ports.allowed_ips)
RETURNING port, visibility, created_at, coalesce(tcp_public_port, 0)::integer AS tcp_public_port, allowed_ips;

-- name: ListSandboxPorts :many
SELECT p.port, CASE WHEN controls.private THEN 'private' ELSE p.visibility END::text AS visibility,
 p.created_at, coalesce(CASE WHEN NOT controls.private THEN p.tcp_public_port END, 0)::integer AS tcp_public_port, p.allowed_ips,
 coalesce((SELECT n.label || '.' || d.domain FROM sandbox_preview_names n JOIN sandbox_preview_domains d ON d.id=n.domain_id
   WHERE n.sandbox_id=p.sandbox_id AND n.port=p.port), '')::text AS hostname
 FROM sandbox_ports p JOIN sandbox_sessions sb ON sb.id=p.sandbox_id
 CROSS JOIN LATERAL (SELECT ((sb.desktop_resolution IS NOT NULL AND p.port=ANY(sqlc.arg(desktop_ports)::integer[]))
      OR (sb.browser AND p.port=ANY(sqlc.arg(browser_ports)::integer[]))) AS private) controls
 WHERE p.sandbox_id=sqlc.arg(sandbox_id)::text::uuid AND p.account_id=sqlc.arg(account_id)::text::uuid ORDER BY p.port;

-- name: LockSandboxTCPPublicPorts :exec
-- ADR-20261027090013 item 17: serializes public TCP port allocation.
SELECT pg_advisory_xact_lock(hashtext('sandbox_tcp_public_ports')::bigint);

-- name: ReclaimSandboxTCPPublicPorts :execrows
-- Ended sessions and private control ports give up their public TCP allocations.
UPDATE sandbox_ports p SET tcp_public_port=NULL FROM sandbox_sessions sb
 WHERE p.sandbox_id=sb.id AND p.tcp_public_port IS NOT NULL
   AND (sb.state IN ('closed','expired','failed') OR ((sb.desktop_resolution IS NOT NULL AND p.port=ANY(sqlc.arg(desktop_ports)::integer[]))
      OR (sb.browser AND p.port=ANY(sqlc.arg(browser_ports)::integer[]))));

-- name: CountAccountSandboxTCPPublicPorts :one
-- An account's other public TCP ports, against SandboxTCPPublicPortsMax.
SELECT count(*)::integer FROM sandbox_ports p JOIN sandbox_sessions sb ON sb.id=p.sandbox_id
 WHERE p.account_id=sqlc.arg(account_id)::text::uuid AND p.tcp_public_port IS NOT NULL
  AND sb.state NOT IN ('closed','expired','failed')
  AND NOT (p.sandbox_id=sqlc.arg(sandbox_id)::text::uuid AND p.port=sqlc.arg(port)::integer);

-- name: PickSandboxTCPPublicPort :one
-- A free public TCP port, chosen at random so a port an ended session held
-- is unlikely to be handed out again soon.
SELECT g.port::integer FROM generate_series(50000, 59999) AS g(port)
 WHERE NOT EXISTS (SELECT 1 FROM sandbox_ports s WHERE s.tcp_public_port=g.port)
 ORDER BY random() LIMIT 1;

-- name: SetSandboxTCPPublicPort :one
UPDATE sandbox_ports SET tcp_public_port=sqlc.arg(tcp_public_port)::integer
 WHERE sandbox_id=sqlc.arg(sandbox_id)::text::uuid AND port=sqlc.arg(port)::integer
RETURNING port, visibility, created_at, coalesce(tcp_public_port, 0)::integer AS tcp_public_port;

-- name: ListSandboxTCPListeners :many
-- What gatewayd-public's sandbox tcpd binds: public TCP ports of active sessions.
SELECT p.sandbox_id::text AS sandbox_id, p.account_id::text AS account_id, p.port, p.tcp_public_port::integer AS tcp_public_port
 FROM sandbox_ports p JOIN sandbox_sessions sb ON sb.id=p.sandbox_id
 WHERE p.tcp_public_port IS NOT NULL AND sb.state NOT IN ('closed','expired','failed')
   AND NOT ((sb.desktop_resolution IS NOT NULL AND p.port=ANY(sqlc.arg(desktop_ports)::integer[]))
      OR (sb.browser AND p.port=ANY(sqlc.arg(browser_ports)::integer[])))
 ORDER BY p.tcp_public_port;

-- name: DeleteSandboxPort :execrows
DELETE FROM sandbox_ports WHERE sandbox_id=sqlc.arg(sandbox_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid
 AND port=sqlc.arg(port)::integer;

-- name: GetSandboxPreviewRoute :one
-- What gatewayd-internal caches to route a preview host: the session's
-- placement, its plan, and its exposed ports as port:visibility pairs.
-- tcp_ports pairs each port that holds a public TCP port with it, so
-- gatewayd-public admits a connection only while the port still owns it.
-- port_allowed_ips lists each restricted port as port=range range…
-- (ADR-20261224140700); account_allowed_ips is the account's own list, which
-- holds on every port besides the port's.
SELECT sb.account_id::text AS account_id, a.plan, sb.state, coalesce(sb.node_id, '')::text AS node_id,
  coalesce(sb.instance_id, '')::text AS instance_id,
  coalesce(route.ports, '')::text AS ports, coalesce(route.tcp_ports, '')::text AS tcp_ports,
  coalesce(route.port_allowed_ips, '')::text AS port_allowed_ips,
  coalesce(pol.allowed_ips, '{}')::text[] AS account_allowed_ips,
  ARRAY(SELECT d.domain FROM sandbox_preview_domains d
    WHERE d.account_id=sb.account_id AND d.verified_at IS NOT NULL ORDER BY d.domain)::text[] AS preview_domains
 FROM sandbox_sessions sb JOIN accounts a ON a.id=sb.account_id
 LEFT JOIN sandbox_preview_policies pol ON pol.account_id=sb.account_id
 CROSS JOIN LATERAL (
   SELECT string_agg(p.port::text || ':' || CASE WHEN controls.private THEN 'private' ELSE p.visibility END,
     ',' ORDER BY p.port) AS ports,
     string_agg(p.port::text || ':' || p.tcp_public_port::text, ',' ORDER BY p.port)
       FILTER (WHERE NOT controls.private) AS tcp_ports,
     string_agg(p.port::text || '=' || array_to_string(p.allowed_ips, ' '), ',' ORDER BY p.port)
       FILTER (WHERE cardinality(p.allowed_ips) > 0) AS port_allowed_ips
   FROM sandbox_ports p
   CROSS JOIN LATERAL (SELECT ((sb.desktop_resolution IS NOT NULL AND p.port=ANY(sqlc.arg(desktop_ports)::integer[]))
      OR (sb.browser AND p.port=ANY(sqlc.arg(browser_ports)::integer[]))) AS private) controls
   WHERE p.sandbox_id=sb.id
 ) route
 WHERE sb.id=sqlc.arg(session_id)::text::uuid;

-- name: InsertSandboxTemplate :one
-- ADR-20261027090013 templates: apid creates the build app first, then the
-- template that owns it.
INSERT INTO sandbox_templates (account_id, name, app_id, start_cmd, ready_cmd, ready_timeout_s)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(name)::text, sqlc.arg(app_id)::text::uuid,
  sqlc.narg(start_cmd)::text, sqlc.narg(ready_cmd)::text, sqlc.arg(ready_timeout_s)::integer)
ON CONFLICT (account_id, name) DO NOTHING
RETURNING id::text AS id;

-- name: UpdateSandboxTemplateCommands :execrows
UPDATE sandbox_templates SET start_cmd=sqlc.narg(start_cmd)::text, ready_cmd=sqlc.narg(ready_cmd)::text,
  ready_timeout_s=sqlc.arg(ready_timeout_s)::integer, updated_at=now()
WHERE account_id=sqlc.arg(account_id)::text::uuid AND name=sqlc.arg(name)::text;

-- name: DeleteSandboxTemplate :one
DELETE FROM sandbox_templates WHERE account_id=sqlc.arg(account_id)::text::uuid AND name=sqlc.arg(name)::text
RETURNING app_id::text AS app_id;

-- name: ListSandboxTemplates :many
-- A template with its build app and that app's newest deployment (the build
-- in progress or last finished) and newest live one (what sessions boot).
SELECT t.id::text AS id, t.name, t.app_id::text AS app_id, a.slug AS app_slug,
  coalesce(t.start_cmd,'')::text AS start_cmd, coalesce(t.ready_cmd,'')::text AS ready_cmd, t.ready_timeout_s,
  t.created_at, t.updated_at,
  coalesce(latest.id::text,'')::text AS build_id, coalesce(latest.status,'')::text AS build_status,
  coalesce(latest.error,'')::text AS build_error,
  coalesce(live.id::text,'')::text AS live_deployment_id, coalesce(live.rootfs_key,'')::text AS live_rootfs_key,
  live.created_at AS live_built_at
FROM sandbox_templates t
JOIN apps a ON a.id = t.app_id
LEFT JOIN LATERAL (SELECT d.id, d.status, d.error FROM deployments d WHERE d.app_id = t.app_id
  ORDER BY d.created_at DESC, d.id DESC LIMIT 1) latest ON true
LEFT JOIN LATERAL (SELECT d.id, d.rootfs_key, d.created_at FROM deployments d WHERE d.app_id = t.app_id
  AND d.status = 'live' AND d.deleted_at IS NULL AND d.rootfs_key <> ''
  AND NOT EXISTS (SELECT 1 FROM layer_artifact_retention r WHERE r.storage_key=d.rootfs_key AND r.state<>'retained')
  ORDER BY d.created_at DESC, d.id DESC LIMIT 1) live ON true
WHERE t.account_id = sqlc.arg(account_id)::text::uuid
  AND (sqlc.arg(name)::text = '' OR t.name = sqlc.arg(name)::text)
ORDER BY t.name;

-- name: SandboxTemplateBuildAvailable :one
-- A previously selected build remains usable after a newer one goes live.
SELECT EXISTS (
  SELECT 1 FROM sandbox_templates t JOIN deployments d ON d.app_id=t.app_id
   WHERE t.id=sqlc.arg(template_id)::text::uuid AND t.account_id=sqlc.arg(account_id)::text::uuid
   AND d.id=sqlc.arg(build_id)::text::uuid AND d.status IN ('live','superseded')
   AND d.deleted_at IS NULL AND d.rootfs_key <> ''
   AND NOT EXISTS (SELECT 1 FROM layer_artifact_retention r WHERE r.storage_key=d.rootfs_key AND r.state<>'retained')
)::boolean AS available;

-- name: RecordSandboxTaskResult :execrows
-- ADR-20261116182615 §3: agentd records a sandbox task's end under its lease,
-- once.
UPDATE sandbox_sessions SET task_exit_code=sqlc.arg(exit_code)::integer, task_output=sqlc.arg(output)::bytea, updated_at=now()
 WHERE id=sqlc.arg(session_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text
 AND task_kind IS NOT NULL AND task_exit_code IS NULL;

-- name: SandboxTaskCallByCall :one
-- The task a gregale_browse call admitted, if it admitted one.
SELECT sandbox_id::text AS sandbox_id FROM agent_sandbox_task_calls
 WHERE endpoint_id=sqlc.arg(endpoint_id)::text::uuid AND thread_id=sqlc.arg(thread_id)::text
 AND tool_call_id=sqlc.arg(tool_call_id)::text;

-- name: InsertSandboxTaskCall :exec
INSERT INTO agent_sandbox_task_calls (sandbox_id, account_id, endpoint_id, thread_id, tool_call_id, issued_at)
VALUES (sqlc.arg(sandbox_id)::text::uuid, sqlc.arg(account_id)::text::uuid, sqlc.arg(endpoint_id)::text::uuid,
  sqlc.arg(thread_id)::text, sqlc.arg(tool_call_id)::text, sqlc.arg(issued_at)::timestamptz);

-- name: RunCapabilityPolicy :one
-- The capability policy of a run that is running under the caller's lease
-- (ADR-20261027090016 amendment 4): the check outboundd makes for every
-- gateway call, made again by apid before it admits a tool's session.
SELECT v.capability_policy
  FROM agent_runs r JOIN agent_versions v ON v.agent_id=r.agent_id AND v.version=r.agent_version
 WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.account_id=sqlc.arg(account_id)::text::uuid
 AND r.lease_token=sqlc.arg(lease_token)::text AND r.agent_id=sqlc.arg(agent_id)::text::uuid
 AND r.agent_version=sqlc.arg(agent_version)::integer AND coalesce(r.tenant_id::text, '')=sqlc.arg(tenant_id)::text
 AND NOT EXISTS (SELECT 1 FROM agent_run_overrides o WHERE o.run_id=r.id AND (o.models_only OR o.test_command IS NOT NULL))
 AND r.state='running' AND r.lease_expires_at > clock_timestamp() AND r.cancel_requested_at IS NULL;

-- name: RunTainted :one
-- Whether the run has read content an outsider may have written
-- (ADR-20261027090016 amendment 5): the rule outboundd applies to each
-- gateway call, read again by apid before it admits one.
SELECT (r.input_untrusted OR r.github_repository IS NOT NULL OR s.taint_source IS NOT NULL)::boolean AS tainted
  FROM agent_runs r LEFT JOIN agent_run_capability_summaries s ON s.run_id=r.id
 WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.account_id=sqlc.arg(account_id)::text::uuid;

-- name: RunSandboxTaskCallByCall :one
-- The task a run's gateway call admitted, if it admitted one.
SELECT sandbox_id::text AS sandbox_id FROM agent_run_sandbox_task_calls
 WHERE run_id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND call_id=sqlc.arg(call_id)::text;

-- name: InsertRunSandboxTaskCall :execrows
-- Links a task to a run's gateway call while the run is still running under
-- the caller's lease; no row means the run ended since it was checked.
INSERT INTO agent_run_sandbox_task_calls (sandbox_id, account_id, run_id, call_id, tool)
SELECT sqlc.arg(sandbox_id)::text::uuid, r.account_id, r.id, sqlc.arg(call_id)::text, sqlc.arg(tool)::text
  FROM agent_runs r
 WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.account_id=sqlc.arg(account_id)::text::uuid
 AND r.lease_token=sqlc.arg(lease_token)::text AND r.state='running' AND r.lease_expires_at > clock_timestamp()
 AND r.cancel_requested_at IS NULL;

-- name: GetRunSandboxTaskResult :one
-- A task a run's gateway call admitted, read by that run only: the link is
-- the proof, so no ID a run sends can name another run's task.
SELECT sb.state, coalesce(sb.outcome_code, '')::text AS outcome_code, coalesce(sb.outcome_message, '')::text AS outcome_message,
  coalesce(sb.task_kind, '')::text AS task_kind, coalesce(sb.task_url, '')::text AS task_url, sb.task_exit_code, sb.task_output
 FROM agent_run_sandbox_task_calls c JOIN sandbox_sessions sb ON sb.id=c.sandbox_id
 WHERE c.sandbox_id=sqlc.arg(sandbox_id)::text::uuid AND c.run_id=sqlc.arg(run_id)::text::uuid
 AND c.account_id=sqlc.arg(account_id)::text::uuid;

-- name: RunSandboxSessionByCall :one
-- The session a run's opening call admitted, if it admitted one
-- (ADR-20261027090016 amendment 4, rollout step 5).
SELECT sandbox_id::text AS sandbox_id FROM agent_run_sandbox_sessions
 WHERE run_id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND call_id=sqlc.arg(call_id)::text;

-- name: RunToolCallApproved :one
-- Whether the seller approved this call of a run: an approval of the run
-- and tool, for these arguments, with an approve decision. apid checks it
-- before admitting a call to a tool its version sets to approve
-- (ADR-20261027090016 amendments 2 and 4), so the hold at the gateway is
-- not the only guard.
SELECT EXISTS (
  SELECT 1 FROM agent_run_approvals a
   JOIN agent_run_approval_decisions d ON d.approval_id=a.id AND d.account_id=a.account_id
  WHERE a.id=sqlc.arg(approval_id)::text::uuid AND a.run_id=sqlc.arg(run_id)::text::uuid
    AND a.account_id=sqlc.arg(account_id)::text::uuid AND a.tool=sqlc.arg(tool)::text
    AND a.arguments_sha256 = ANY(sqlc.arg(arguments_sha256)::text[]) AND d.decision='approve'
)::boolean AS approved;

-- name: CountOpenRunSandboxSessions :one
-- The sessions a run holds open through the gateway's tools, against
-- AgentRunToolSessionsMax. The caller holds the account's admission lock.
-- A session asked to close no longer counts: closing a claimed one only
-- records the request, and closed_at is written once its agentd has torn
-- the VM down, so counting it would refuse the run's next open meanwhile.
SELECT count(*)::integer FROM agent_run_sandbox_sessions l JOIN sandbox_sessions sb ON sb.id=l.sandbox_id
  JOIN agent_runs r ON r.id=l.run_id
 WHERE l.run_id=sqlc.arg(run_id)::text::uuid AND (r.running_at IS NULL OR l.created_at >= r.running_at) AND sb.closed_at IS NULL AND sb.close_requested_at IS NULL;

-- name: InsertRunSandboxSession :execrows
-- Links a session to the run that opened it while the run is still running
-- under the caller's lease; no row means the run ended since it was checked.
INSERT INTO agent_run_sandbox_sessions (sandbox_id, account_id, run_id, call_id, tool)
SELECT sqlc.arg(sandbox_id)::text::uuid, r.account_id, r.id, sqlc.arg(call_id)::text, sqlc.arg(tool)::text
  FROM agent_runs r
 WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.account_id=sqlc.arg(account_id)::text::uuid
 AND r.lease_token=sqlc.arg(lease_token)::text AND r.state='running' AND r.lease_expires_at > clock_timestamp()
 AND r.cancel_requested_at IS NULL;

-- name: LockRunUnderLease :one
-- Holds a run that is running under the caller's lease until the caller's
-- transaction ends, so the run cannot end while an action of a session it
-- opened is recorded (ADR-20261027090016 amendment 4). No row means the run
-- is not running under that lease.
SELECT r.id::text AS id FROM agent_runs r
 WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.account_id=sqlc.arg(account_id)::text::uuid
 AND r.lease_token=sqlc.arg(lease_token)::text AND r.state='running' AND r.lease_expires_at > clock_timestamp()
 AND r.cancel_requested_at IS NULL
 FOR SHARE;

-- name: GetRunSandboxSession :one
-- The tool that opened a run's session. The link is the proof of whose the
-- session is: a session another run opened, or no run did, has no row.
SELECT tool FROM agent_run_sandbox_sessions
 WHERE sandbox_id=sqlc.arg(sandbox_id)::text::uuid AND run_id=sqlc.arg(run_id)::text::uuid
 AND account_id=sqlc.arg(account_id)::text::uuid;

-- name: GetRunSandboxAction :one
-- One action of a session a run opened, read by that run only.
SELECT a.id::text AS id, a.kind, a.args, a.state, a.exit_code, a.output, sb.state AS session_state,
  coalesce(sb.outcome_code, '')::text AS outcome_code, coalesce(sb.record, false)::boolean AS record,
  coalesce(a.screenshot_bytes, 0)::bigint AS screenshot_bytes
 FROM agent_run_sandbox_sessions l JOIN sandbox_actions a ON a.session_id=l.sandbox_id
  JOIN sandbox_sessions sb ON sb.id=l.sandbox_id
 WHERE l.sandbox_id=sqlc.arg(sandbox_id)::text::uuid AND l.run_id=sqlc.arg(run_id)::text::uuid
 AND l.account_id=sqlc.arg(account_id)::text::uuid AND a.seq=sqlc.arg(seq)::integer;

-- name: CloseQueuedSandboxSessionsOfEndedRuns :execrows
-- ADR-20261027090016 amendment 4: a session a run opened through the
-- gateway ends with the run, or with the run's attempt when that was lost
-- (ADR-20261224110000). A queued one has no VM, so it closes here.
-- The pass starts from the live sessions (sandbox_sessions_live_idx) and
-- looks each one's link up by its key, so it costs what is live, not every
-- link a run ever wrote: the links are kept with their sessions.
UPDATE sandbox_sessions sb SET state='closed', outcome_code='run_ended',
  outcome_message='the agent run that opened this session ended', closed_at=now(), updated_at=now()
 WHERE sb.state='queued' AND (
   EXISTS (SELECT 1 FROM agent_run_sandbox_task_calls c JOIN agent_runs r ON r.id=c.run_id
            WHERE c.sandbox_id=sb.id AND (r.state <> 'running' OR r.cancel_requested_at IS NOT NULL OR c.created_at < r.running_at))
   OR EXISTS (SELECT 1 FROM agent_run_sandbox_sessions l JOIN agent_runs r ON r.id=l.run_id
            WHERE l.sandbox_id=sb.id AND (r.state <> 'running' OR r.cancel_requested_at IS NOT NULL OR l.created_at < r.running_at)));

-- name: RequestSandboxSessionsCloseOfEndedRuns :many
-- A claimed session is its agentd's: this asks for the close, with the
-- reason its end records, and the holder tears the VM down. A session a run
-- opens is ephemeral and never pauses, so the live states are all it can be
-- in; they are also what sandbox_sessions_live_idx covers, which keeps this
-- pass off the ended sessions and off the links of runs long gone.
UPDATE sandbox_sessions sb SET close_requested_at=now(), close_reason_code='run_ended',
  close_reason_message='the agent run that opened this session ended', updated_at=now()
 WHERE sb.close_requested_at IS NULL AND sb.state IN ('starting','ready','frozen') AND (
   EXISTS (SELECT 1 FROM agent_run_sandbox_task_calls c JOIN agent_runs r ON r.id=c.run_id
            WHERE c.sandbox_id=sb.id AND (r.state <> 'running' OR r.cancel_requested_at IS NOT NULL OR c.created_at < r.running_at))
   OR EXISTS (SELECT 1 FROM agent_run_sandbox_sessions l JOIN agent_runs r ON r.id=l.run_id
            WHERE l.sandbox_id=sb.id AND (r.state <> 'running' OR r.cancel_requested_at IS NOT NULL OR l.created_at < r.running_at)))
RETURNING sb.id::text AS id;

-- name: ListUndeliveredSandboxTaskCalls :many
-- Ended gregale_browse tasks whose result apid has not yet published into
-- their thread. The mark is written after the publish, which is
-- idempotent, so an interrupted delivery is retried and lands once.
SELECT c.sandbox_id::text AS sandbox_id, c.account_id::text AS account_id, c.endpoint_id::text AS endpoint_id, c.thread_id,
  c.tool_call_id, c.issued_at, sb.state, coalesce(sb.outcome_code, '')::text AS outcome_code,
  coalesce(sb.outcome_message, '')::text AS outcome_message, coalesce(sb.task_kind, '')::text AS task_kind,
  coalesce(sb.task_url, '')::text AS task_url, sb.task_exit_code, sb.task_output
 FROM agent_sandbox_task_calls c JOIN sandbox_sessions sb ON sb.id=c.sandbox_id
 WHERE c.delivered_at IS NULL AND sb.state IN ('closed', 'expired', 'failed')
 ORDER BY sb.closed_at, c.sandbox_id LIMIT sqlc.arg(max_rows)::integer;

-- name: MarkSandboxTaskCallDelivered :exec
UPDATE agent_sandbox_task_calls SET delivered_at = now() WHERE sandbox_id = sqlc.arg(sandbox_id)::text::uuid AND delivered_at IS NULL;

-- name: GetSandboxTaskResult :one
-- GET /v1/sandboxes/{id}/task: a task session's arguments and, once it
-- ended, its exit code and output.
SELECT state, coalesce(task_kind, '')::text AS task_kind, coalesce(task_url, '')::text AS task_url, task_exit_code, task_output,
  coalesce(outcome_code, '')::text AS outcome_code, coalesce(outcome_message, '')::text AS outcome_message
 FROM sandbox_sessions WHERE id=sqlc.arg(session_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid;

-- name: InsertSandboxAction :one
-- ADR-20261117065818 §2: apid records a gregale_browser action on a live
-- session as the session's next, once per tool call.
INSERT INTO sandbox_actions (id, session_id, account_id, seq, kind, args, endpoint_id, thread_id, tool_call_id, issued_at)
SELECT coalesce(sqlc.narg(action_id)::text::uuid, gen_random_uuid()), sqlc.arg(session_id)::text::uuid, sqlc.arg(account_id)::text::uuid,
  coalesce((SELECT max(a.seq) FROM sandbox_actions a WHERE a.session_id = sqlc.arg(session_id)::text::uuid), 0) + 1,
  sqlc.arg(kind)::text, sqlc.arg(args)::jsonb, sqlc.arg(endpoint_id)::text::uuid, sqlc.arg(thread_id)::text,
  sqlc.arg(tool_call_id)::text, sqlc.arg(issued_at)::timestamptz
ON CONFLICT (endpoint_id, thread_id, tool_call_id) DO NOTHING
RETURNING id::text AS id, seq;

-- name: AgentWorkspaceCheckpoints :many
-- The queued action binds its deterministic archive ID to the calling
-- thread. Other persists from the very same session are not checkpoints.
WITH visible AS (
 SELECT w.id, w.sandbox_id, w.created_at, w.expires_at, coalesce(w.bytes,0)::bigint AS bytes,
        coalesce(w.sha256,'')::text AS sha256, sb.preset, sb.ram_mb, sb.network_mode,
        coalesce(sb.image_ref,'')::text AS image, coalesce(t.name,'')::text AS template
 FROM sandbox_actions a
 JOIN sandbox_workspace_snapshots w ON w.sandbox_id=a.session_id AND w.account_id=a.account_id
      AND w.id::text=a.args->>'checkpoint_id'
 JOIN sandbox_sessions sb ON sb.id=a.session_id AND sb.account_id=a.account_id
 LEFT JOIN sandbox_templates t ON t.id=sb.template_id AND t.account_id=sb.account_id
 WHERE a.account_id=sqlc.arg(account_id)::text::uuid AND a.endpoint_id=sqlc.arg(endpoint_id)::text::uuid
   AND a.thread_id=sqlc.arg(thread_id)::text AND a.kind='workspace_checkpoint'
   AND a.state='done' AND a.exit_code=0 AND w.state='ready' AND w.delete_requested_at IS NULL
   AND w.expires_at > now() AND NOT w.requires_app_read AND NOT sb.requires_app_read
   -- The runtime retires callback URLs between user messages. Authorize
   -- with this call's grant, even after the saving turn has ended.
   AND NOT EXISTS (SELECT 1 FROM agent_callback_revocations r WHERE r.endpoint_id=a.endpoint_id
                   AND r.thread_id=a.thread_id AND r.revoked_at >= sqlc.arg(caller_issued_at)::timestamptz)
)
SELECT v.id::text AS id, v.sandbox_id::text AS session_id, v.created_at, v.expires_at, v.bytes, v.sha256,
       v.preset, v.ram_mb, v.network_mode, v.image, v.template
FROM visible v
WHERE (sqlc.arg(checkpoint_id)::text='' OR v.id::text=sqlc.arg(checkpoint_id)::text)
  AND (sqlc.arg(before_id)::text='' OR (v.created_at,v.id) <
    (SELECT b.created_at,b.id FROM visible b WHERE b.id::text=sqlc.arg(before_id)::text))
ORDER BY v.created_at DESC, v.id DESC LIMIT sqlc.arg(page_size)::int;

-- name: SandboxActionByCall :one
SELECT id::text AS id, session_id::text AS session_id, seq FROM sandbox_actions
 WHERE endpoint_id=sqlc.arg(endpoint_id)::text::uuid AND thread_id=sqlc.arg(thread_id)::text
 AND tool_call_id=sqlc.arg(tool_call_id)::text;

-- name: NextSandboxActions :many
-- Each listed session's next pending action, for the sessions that run none:
-- agentd sends a session one action at a time.
SELECT DISTINCT ON (a.session_id) a.id::text AS id, a.session_id::text AS session_id, a.seq, a.kind, a.args
 FROM sandbox_actions a
 WHERE a.session_id = ANY(sqlc.arg(session_ids)::text[]::uuid[]) AND a.state = 'pending'
 AND NOT EXISTS (SELECT 1 FROM sandbox_actions r WHERE r.session_id = a.session_id AND r.state = 'running')
 ORDER BY a.session_id, a.seq;

-- name: StartSandboxAction :execrows
-- agentd starts a pending action under its session's lease.
UPDATE sandbox_actions a SET state='running', started_at=now()
 FROM sandbox_sessions sb
 WHERE a.id=sqlc.arg(id)::text::uuid AND a.state='pending' AND sb.id=a.session_id
 AND sb.lease_token=sqlc.arg(lease_token)::text;

-- name: FinishSandboxAction :one
-- agentd records a running action's end under its session's lease. A nil
-- exit code is an action that never ran to its end.
-- An exec action's env values leave the row as it ends (ADR-20261207200000
-- §2): they are kept only while the action waits or runs.
UPDATE sandbox_actions a SET state='done', exit_code=sqlc.narg(exit_code)::integer, output=sqlc.narg(output)::bytea, finished_at=now(),
  args=a.args #- '{exec,env}',
  screenshot_key=sqlc.narg(screenshot_key)::text, screenshot_bytes=sqlc.narg(screenshot_bytes)::bigint,
  pdf_key=sqlc.narg(pdf_key)::text, pdf_bytes=sqlc.narg(pdf_bytes)::bigint,
  -- An HTTP API action (ADR-20261128180713 §3) answers no thread: its
  -- caller reads it, so it is settled as it ends.
  delivered_at=CASE WHEN a.endpoint_id IS NULL THEN now() ELSE a.delivered_at END
 FROM sandbox_sessions sb
 WHERE a.id=sqlc.arg(id)::text::uuid AND a.state='running' AND sb.id=a.session_id
 AND sb.lease_token=sqlc.arg(lease_token)::text
 RETURNING a.session_id::text AS session_id, (a.endpoint_id IS NOT NULL)::boolean AS deliver, a.kind,
  coalesce((a.args->'request_rules'->>'revision')::bigint, 0)::bigint AS request_rules_revision;

-- name: EndOpenSandboxActions :one
-- Ends a session's actions that will not run to their end: on a fresh
-- claim (a running action's VM is gone) and as the session ends, with any
-- extraction waiting on them. It counts
-- the ended actions apid delivers into a thread (ADR-20261124075005
-- amendment 20): an HTTP API action is settled as it ends.
WITH ended AS (
  UPDATE sandbox_actions a SET state='done', finished_at=now(), args=a.args #- '{exec,env}',
    delivered_at=CASE WHEN a.endpoint_id IS NULL THEN now() ELSE a.delivered_at END
   FROM sandbox_sessions sb
   WHERE a.session_id=sqlc.arg(session_id)::text::uuid AND a.state = ANY(sqlc.arg(states)::text[]) AND sb.id=a.session_id
   AND sb.lease_token=sqlc.arg(lease_token)::text
   RETURNING a.id, a.endpoint_id
),
-- An ended extract's page text goes with it (ADR-20261210083758 §3).
gone AS (DELETE FROM sandbox_extractions e USING ended WHERE e.action_id = ended.id)
SELECT count(*) FILTER (WHERE endpoint_id IS NOT NULL)::integer AS to_deliver FROM ended;

-- name: EndActionsOfEndedSandboxSessions :many
-- Ends the actions a session left open when it ended without its agentd: a
-- queued one whose image cannot be had, that expired or was closed, and one
-- whose VM was lost. Nothing else ends them, and an action still open is
-- never delivered, so the agent's call would wait for good. It answers the
-- sessions with an action apid delivers into a thread.
WITH ended AS (
  UPDATE sandbox_actions a SET state='done', finished_at=now(), args=a.args #- '{exec,env}',
    delivered_at=CASE WHEN a.endpoint_id IS NULL THEN now() ELSE a.delivered_at END
   FROM sandbox_sessions sb
   WHERE a.state <> 'done' AND sb.id=a.session_id AND sb.state IN ('closed','expired','failed')
   RETURNING a.id, a.session_id, a.endpoint_id
),
gone AS (DELETE FROM sandbox_extractions e USING ended WHERE e.action_id = ended.id)
SELECT DISTINCT session_id::text AS session_id FROM ended WHERE endpoint_id IS NOT NULL;

-- name: SandboxActionThread :one
-- ADR-20261117065818 §3: the thread a gregale_browser session answers (its
-- first action's), its state, and how many actions it has had. A session
-- the HTTP API drives answers no thread: its endpoint and thread are ''.
-- Capture reads are counted apart (ADR-20261206083500 amendment 1).
SELECT sb.state, coalesce(a.endpoint_id::text, '')::text AS endpoint_id, coalesce(a.thread_id, '')::text AS thread_id,
  (SELECT count(*) FROM sandbox_actions c WHERE c.session_id = sb.id AND c.kind <> ALL(sqlc.arg(capture_kinds)::text[]))::integer AS actions,
  (SELECT count(*) FROM sandbox_actions c WHERE c.session_id = sb.id AND c.kind = ANY(sqlc.arg(capture_kinds)::text[]))::integer AS capture_reads,
  -- ADR-20261208072512 §3: pdf actions have their own cap.
  (SELECT count(*) FROM sandbox_actions c WHERE c.session_id = sb.id AND c.kind = 'pdf')::integer AS pdfs,
  -- ADR-20261210083758 §5: so do extract actions.
  (SELECT count(*) FROM sandbox_actions c WHERE c.session_id = sb.id AND c.kind = 'extract')::integer AS extracts,
  sb.record,
  (coalesce(sb.desktop_resolution, '') <> '')::boolean AS desktop, coalesce(sb.max_actions, 0)::integer AS max_actions,
  coalesce(sb.desktop_resolution, '')::text AS desktop_resolution,
  -- ADR-20261124075005 amendment 17: whether the session's last action that
  -- kept a screenshot asked for one, and the screen it was scaled from.
  EXISTS (SELECT 1 FROM sandbox_actions s WHERE s.session_id = sb.id AND s.args @> '{"screenshot": true}')::boolean AS last_shot,
  coalesce((SELECT s.args->>'scale_from' FROM sandbox_actions s WHERE s.session_id = sb.id AND s.args @> '{"screenshot": true}'
    ORDER BY s.seq DESC LIMIT 1), '')::text AS last_shot_scale_from,
  -- Amendment 19: the session's last action that kept a screenshot, which a
  -- zoom crops, and the screen its points were scaled from.
  coalesce((SELECT k.seq FROM sandbox_actions k WHERE k.session_id = sb.id AND k.screenshot_key IS NOT NULL
    AND k.screenshot_bytes > 0 ORDER BY k.seq DESC LIMIT 1), 0)::integer AS kept_shot_seq,
  coalesce((SELECT k.args->>'scale_from' FROM sandbox_actions k WHERE k.session_id = sb.id AND k.screenshot_key IS NOT NULL
    AND k.screenshot_bytes > 0 ORDER BY k.seq DESC LIMIT 1), '')::text AS kept_shot_scale_from,
  coalesce((SELECT s.seq FROM sandbox_actions s WHERE s.session_id = sb.id AND s.args @> '{"screenshot": true}'
    ORDER BY s.seq DESC LIMIT 1), 0)::integer AS last_shot_seq,
  -- ADR-20261207200000 §2: whether the session runs a browser, and the kind
  -- of its first action, which says the tool that opened it.
  sb.browser, a.kind AS first_kind,
  -- ADR-20261027090016 amendment 4: an agent run opened the session through
  -- the capability gateway, so only that run acts on it.
  EXISTS (SELECT 1 FROM agent_run_sandbox_sessions l WHERE l.sandbox_id = sb.id)::boolean AS run_opened
 FROM sandbox_sessions sb JOIN sandbox_actions a ON a.session_id = sb.id AND a.seq = 1
 WHERE sb.id = sqlc.arg(session_id)::text::uuid AND sb.account_id = sqlc.arg(account_id)::text::uuid;

-- name: ListUndeliveredSandboxActions :many
-- Ended gregale_browser actions whose result apid has not yet published
-- into their thread. The mark is written after the publish, which is
-- idempotent, so an interrupted delivery is retried and lands once.
SELECT a.id::text AS id, a.session_id::text AS session_id, a.account_id::text AS account_id, a.seq, a.kind, a.args,
  coalesce(a.endpoint_id::text, '')::text AS endpoint_id, coalesce(a.thread_id, '')::text AS thread_id,
  coalesce(a.tool_call_id, '')::text AS tool_call_id, coalesce(a.issued_at, a.created_at)::timestamptz AS issued_at, a.exit_code, a.output,
  sb.state AS session_state, coalesce(sb.outcome_code, '')::text AS outcome_code,
  coalesce(a.screenshot_bytes, 0)::bigint AS screenshot_bytes, coalesce(a.pdf_bytes, 0)::bigint AS pdf_bytes
 FROM sandbox_actions a JOIN sandbox_sessions sb ON sb.id = a.session_id
 WHERE a.state = 'done' AND a.delivered_at IS NULL AND a.endpoint_id IS NOT NULL
 ORDER BY a.finished_at, a.id LIMIT sqlc.arg(max_rows)::integer;

-- name: MarkSandboxActionDelivered :exec
UPDATE sandbox_actions SET delivered_at = now() WHERE id = sqlc.arg(id)::text::uuid AND delivered_at IS NULL;

-- name: InsertSandboxAPIAction :one
-- ADR-20261128180713 §3: the HTTP API records an action as the session's
-- next, once per Idempotency-Key, while the session is live and has fewer
-- than max_actions of its kind. A capture read counts only capture reads,
-- against max_actions alone; any other action counts the others, against
-- the session's own max_actions too (ADR-20261206083500 amendment 1). A
-- pdf action also needs fewer than max_pdfs before it (ADR-20261208072512
-- §3), an extract fewer than max_extracts (ADR-20261210083758 §5). A
-- desktop_help_status or browser_help_status, which a waiting run polls,
-- counts against nothing (ADR-20261215080439 §5, ADR-20261223230500 §4), and
-- neither does a run's desktop_run_files (amendment 8). The count is checked in the same statement that takes the seq: two actions
-- racing for the last one read the same max(seq), so one of them fails on
-- (session_id, seq) and retries against the new count. A session that
-- ended or is full inserts nothing (no row, like a repeat).
INSERT INTO sandbox_actions (session_id, account_id, seq, kind, args, idempotency_key)
SELECT sb.id, sb.account_id, n.next_seq,
  sqlc.arg(kind)::text, sqlc.arg(args)::jsonb, sqlc.arg(idempotency_key)::text
 FROM sandbox_sessions sb
 CROSS JOIN LATERAL (SELECT coalesce(max(a.seq), 0) + 1 AS next_seq,
   count(*) FILTER (WHERE a.kind = ANY(sqlc.arg(capture_kinds)::text[])) AS capture_reads,
   count(*) FILTER (WHERE a.kind <> ALL(sqlc.arg(capture_kinds)::text[]) AND a.kind NOT IN ('desktop_help_status', 'browser_help_status', 'desktop_run_files')) AS actions,
   count(*) FILTER (WHERE a.kind = 'pdf') AS pdfs,
   count(*) FILTER (WHERE a.kind = 'extract') AS extracts
   FROM sandbox_actions a WHERE a.session_id = sb.id) n
 WHERE sb.id = sqlc.arg(session_id)::text::uuid AND sb.account_id = sqlc.arg(account_id)::text::uuid
 AND sb.state NOT IN ('closed', 'expired', 'failed')
 AND CASE WHEN sqlc.arg(kind)::text IN ('desktop_help_status', 'browser_help_status', 'desktop_run_files') THEN true
   WHEN sqlc.arg(kind)::text = ANY(sqlc.arg(capture_kinds)::text[])
   THEN n.capture_reads < sqlc.arg(max_actions)::integer
   ELSE n.actions < least(sqlc.arg(max_actions)::integer, coalesce(sb.max_actions, sqlc.arg(max_actions)::integer)) END
 AND (sqlc.arg(kind)::text <> 'pdf' OR n.pdfs < sqlc.arg(max_pdfs)::integer)
 AND (sqlc.arg(kind)::text <> 'extract' OR n.extracts < sqlc.arg(max_extracts)::integer)
ON CONFLICT (session_id, idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING
RETURNING id::text AS id, seq;

-- name: InsertSandboxRequestRulesResync :execrows
-- ADR-20261214102716 §3: a browser session restored from a capture gets its
-- stored rules again as its next action; it is the session's own, outside
-- the API's budgets, and queued once.
INSERT INTO sandbox_actions (session_id, account_id, seq, kind, args, idempotency_key)
SELECT sqlc.arg(session_id)::text::uuid, sqlc.arg(account_id)::text::uuid,
  coalesce((SELECT max(a.seq) FROM sandbox_actions a WHERE a.session_id = sqlc.arg(session_id)::text::uuid), 0) + 1,
  'request_rules', sqlc.arg(args)::jsonb, sqlc.arg(idempotency_key)::text
ON CONFLICT (session_id, idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING;

-- name: SandboxActionByIdempotencyKey :one
SELECT id::text AS id, seq, kind, args FROM sandbox_actions
 WHERE session_id = sqlc.arg(session_id)::text::uuid AND account_id = sqlc.arg(account_id)::text::uuid
 AND idempotency_key = sqlc.arg(idempotency_key)::text;

-- name: ListSandboxActions :many
-- ADR-20261128180713 §3: a session's actions, newest first, for GET
-- /v1/sandboxes/{id}/actions.
SELECT a.seq, a.kind, a.args, a.state, a.exit_code, a.created_at, a.finished_at,
  coalesce(a.screenshot_bytes, 0)::bigint AS screenshot_bytes, a.id::text AS id, coalesce(a.pdf_bytes, 0)::bigint AS pdf_bytes
 FROM sandbox_actions a
 WHERE a.session_id = sqlc.arg(session_id)::text::uuid AND a.account_id = sqlc.arg(account_id)::text::uuid
 AND a.seq < sqlc.arg(before_seq)::integer
 ORDER BY a.seq DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: GetSandboxAction :one
-- One action of the account's session, for GET /v1/sandboxes/{id}/actions/{seq}.
SELECT a.kind, a.args, a.state, a.exit_code, a.output, coalesce(a.screenshot_key, '')::text AS screenshot_key,
  coalesce(a.screenshot_bytes, 0)::bigint AS screenshot_bytes, coalesce(a.pdf_key, '')::text AS pdf_key,
  coalesce(a.pdf_bytes, 0)::bigint AS pdf_bytes
 FROM sandbox_actions a
 WHERE a.session_id = sqlc.arg(session_id)::text::uuid AND a.account_id = sqlc.arg(account_id)::text::uuid
 AND a.seq = sqlc.arg(seq)::integer;

-- name: ExpiredSandboxScreenshots :many
-- ADR-20261117065818 §5: screenshots of sessions that ended at least
-- retention_s ago, for agentd's sweep to delete.
SELECT a.id::text AS id, a.screenshot_key::text AS screenshot_key
 FROM sandbox_actions a JOIN sandbox_sessions sb ON sb.id = a.session_id
 WHERE a.screenshot_key IS NOT NULL AND sb.closed_at IS NOT NULL
 AND sb.closed_at < now() - make_interval(secs => sqlc.arg(retention_s)::integer)
 ORDER BY sb.closed_at LIMIT sqlc.arg(max_rows)::integer;

-- name: ClearSandboxScreenshot :exec
UPDATE sandbox_actions SET screenshot_key = NULL WHERE id = sqlc.arg(id)::text::uuid;

-- name: ExpiredSandboxPDFs :many
-- ADR-20261208072512 §3: pdf actions' kept PDFs of sessions that ended at
-- least retention_s ago, for agentd's sweep to delete.
SELECT a.id::text AS id, a.pdf_key::text AS pdf_key
 FROM sandbox_actions a JOIN sandbox_sessions sb ON sb.id = a.session_id
 WHERE a.pdf_key IS NOT NULL AND sb.closed_at IS NOT NULL
 AND sb.closed_at < now() - make_interval(secs => sqlc.arg(retention_s)::integer)
 ORDER BY sb.closed_at LIMIT sqlc.arg(max_rows)::integer;

-- name: ClearSandboxPDF :exec
UPDATE sandbox_actions SET pdf_key = NULL WHERE id = sqlc.arg(id)::text::uuid;
-- name: GetSandboxEgressPolicy :one
-- ADR-20261117091026 §2: the account's default web-mode domain policy.
SELECT allow_rules, deny_rules, updated_at FROM sandbox_egress_policies WHERE account_id = sqlc.arg(account_id)::text::uuid;

-- name: CountSandboxPreviewDomains :one
SELECT count(*)::bigint FROM sandbox_preview_domains WHERE account_id = sqlc.arg(account_id)::text::uuid;
-- name: InsertSandboxPreviewDomain :exec
INSERT INTO sandbox_preview_domains (account_id, domain, challenge_token)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(domain)::text, sqlc.arg(challenge_token)::text);
-- name: ListSandboxPreviewDomains :many
-- An account's preview domains with their certificates' state, one of them
-- when domain is not empty. Neither the chain nor the key leaves the table.
SELECT d.id::text AS id, d.account_id::text AS account_id, d.domain, d.challenge_token, d.verified_at, d.missing_since,
  d.routing_ok, d.delegation_ok, d.checked_at, d.created_at,
  coalesce(c.last_error, '')::text AS cert_error, c.not_after AS cert_not_after, c.next_attempt_at AS cert_next_attempt_at
 FROM sandbox_preview_domains d LEFT JOIN sandbox_preview_certificates c ON c.domain_id = d.id
 WHERE d.account_id = sqlc.arg(account_id)::text::uuid
   AND (sqlc.arg(domain)::text = '' OR d.domain = sqlc.arg(domain)::text)
 ORDER BY d.domain;
-- name: ListSandboxPreviewDomainsDue :many
-- Domains whose records apid should read again: verified ones a day after
-- the last check, unfinished ones every few minutes in their first week.
SELECT d.id::text AS id, d.account_id::text AS account_id, d.domain, d.challenge_token
 FROM sandbox_preview_domains d
 WHERE d.checked_at IS NULL OR d.checked_at < sqlc.arg(verified_before)::timestamptz
    OR (NOT (d.verified_at IS NOT NULL AND d.routing_ok AND d.delegation_ok)
        AND d.created_at > sqlc.arg(created_after)::timestamptz AND d.checked_at < sqlc.arg(pending_before)::timestamptz)
 ORDER BY d.checked_at NULLS FIRST LIMIT sqlc.arg(max)::integer;
-- name: RecordSandboxPreviewDomainCheck :execrows
-- txt_ok verifies a domain and clears missing_since. Without it a verified
-- domain keeps its hold until the record has been missing since lapse_before.
-- txt_unknown, a resolver failure, changes neither.
UPDATE sandbox_preview_domains SET
  verified_at = CASE WHEN sqlc.arg(txt_unknown)::boolean THEN verified_at WHEN sqlc.arg(txt_ok)::boolean THEN coalesce(verified_at, now())
    WHEN missing_since < sqlc.arg(lapse_before)::timestamptz THEN NULL ELSE verified_at END,
  missing_since = CASE WHEN sqlc.arg(txt_unknown)::boolean THEN missing_since WHEN sqlc.arg(txt_ok)::boolean OR verified_at IS NULL OR missing_since < sqlc.arg(lapse_before)::timestamptz THEN NULL
    ELSE coalesce(missing_since, now()) END,
  routing_ok = sqlc.arg(routing_ok)::boolean, delegation_ok = sqlc.arg(delegation_ok)::boolean, checked_at = now()
 WHERE id = sqlc.arg(id)::text::uuid;
-- name: DeleteSandboxPreviewDomain :one
DELETE FROM sandbox_preview_domains
 WHERE account_id = sqlc.arg(account_id)::text::uuid AND domain = sqlc.arg(domain)::text
RETURNING id::text AS id;
-- name: NotifySandboxPreviewDomains :exec
-- Tells edgednsd and the public edge that a preview domain changed.
SELECT pg_notify('sandbox_preview_domains', sqlc.arg(id)::text);
-- name: ReleaseSandboxPreviewName :exec
DELETE FROM sandbox_preview_names WHERE sandbox_id = sqlc.arg(sandbox_id)::text::uuid AND port = sqlc.arg(port)::integer;
-- name: ClaimSandboxPreviewName :execrows
-- Gives a port a name on one of the account's verified domains. Nothing
-- changes while a session that has not ended holds the name.
INSERT INTO sandbox_preview_names (domain_id, label, account_id, sandbox_id, port)
SELECT d.id, sqlc.arg(label)::text, d.account_id, sqlc.arg(sandbox_id)::text::uuid, sqlc.arg(port)::integer
 FROM sandbox_preview_domains d
 WHERE d.account_id = sqlc.arg(account_id)::text::uuid AND d.domain = sqlc.arg(domain)::text AND d.verified_at IS NOT NULL
ON CONFLICT (domain_id, label) DO UPDATE SET sandbox_id = EXCLUDED.sandbox_id, port = EXCLUDED.port, created_at = now()
 WHERE EXISTS (SELECT 1 FROM sandbox_sessions sb WHERE sb.id = sandbox_preview_names.sandbox_id AND sb.state IN ('closed','expired','failed'));
-- name: GetSandboxPortPreviewName :one
SELECT (n.label || '.' || d.domain)::text AS hostname FROM sandbox_preview_names n JOIN sandbox_preview_domains d ON d.id = n.domain_id
 WHERE n.sandbox_id = sqlc.arg(sandbox_id)::text::uuid AND n.port = sqlc.arg(port)::integer;
-- name: GetSandboxPreviewNameHolder :one
-- Which session holds a name on a verified domain of the account.
SELECT n.sandbox_id::text AS sandbox_id, n.port FROM sandbox_preview_names n JOIN sandbox_preview_domains d ON d.id = n.domain_id
 WHERE d.account_id = sqlc.arg(account_id)::text::uuid AND d.domain = sqlc.arg(domain)::text AND n.label = sqlc.arg(label)::text
 AND d.verified_at IS NOT NULL;
-- name: ListSandboxPreviewNameDomains :many
-- The verified domains with chosen names: a gateway looks up only names under these.
SELECT d.domain FROM sandbox_preview_domains d WHERE d.verified_at IS NOT NULL
 AND EXISTS (SELECT 1 FROM sandbox_preview_names n WHERE n.domain_id = d.id) ORDER BY d.domain;
-- name: GetSandboxPreviewName :one
SELECT n.sandbox_id::text AS sandbox_id, n.port FROM sandbox_preview_names n JOIN sandbox_preview_domains d ON d.id = n.domain_id
 WHERE d.domain = sqlc.arg(domain)::text AND n.label = sqlc.arg(label)::text AND d.verified_at IS NOT NULL;
-- name: GetSandboxPreviewPolicy :one
-- The account's default IP allowlist of sandbox ports (ADR-20261224140700).
SELECT allowed_ips, updated_at FROM sandbox_preview_policies WHERE account_id = sqlc.arg(account_id)::text::uuid;

-- name: PutSandboxPreviewPolicy :one
INSERT INTO sandbox_preview_policies (account_id, allowed_ips)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(allowed_ips)::text[])
ON CONFLICT (account_id) DO UPDATE SET allowed_ips = EXCLUDED.allowed_ips, updated_at = now()
RETURNING allowed_ips, updated_at;

-- name: PutSandboxEgressPolicy :one
INSERT INTO sandbox_egress_policies (account_id, allow_rules, deny_rules)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(allow_rules)::text[], sqlc.arg(deny_rules)::text[])
ON CONFLICT (account_id) DO UPDATE SET allow_rules = EXCLUDED.allow_rules, deny_rules = EXCLUDED.deny_rules, updated_at = now()
RETURNING allow_rules, deny_rules, updated_at;

-- name: CountSandboxSessionDomains :one
-- How many grants and refusals a session's domain log holds
-- (ADR-20261117091026 §4).
SELECT count(*) FILTER (WHERE refused = '')::integer AS granted,
       count(*) FILTER (WHERE refused <> '')::integer AS refused
  FROM sandbox_session_domains WHERE sandbox_id=sqlc.arg(session_id)::text::uuid;

-- name: RecordSandboxSessionDomains :execrows
-- Adds entries to a session's domain log while the lease is held and the
-- session has a VM; an entry already there keeps its first sighting.
INSERT INTO sandbox_session_domains (sandbox_id, domain, refused, first_seen)
SELECT s.id, x.domain, x.refused, x.first_seen
  FROM sandbox_sessions s,
       (SELECT unnest(sqlc.arg(domains)::text[]) AS domain, unnest(sqlc.arg(refused)::text[]) AS refused,
               unnest(sqlc.arg(first_seen)::timestamptz[]) AS first_seen) x
 WHERE s.id=sqlc.arg(session_id)::text::uuid AND s.lease_token=sqlc.arg(lease_token)::text AND s.state IN ('ready','frozen')
ON CONFLICT DO NOTHING;

-- name: ListSandboxSessionDomains :many
-- A session's domain log, for its account (ADR-20261117091026 §4).
SELECT d.domain, d.refused, d.first_seen
  FROM sandbox_session_domains d JOIN sandbox_sessions s ON s.id = d.sandbox_id
 WHERE d.sandbox_id=sqlc.arg(session_id)::text::uuid AND s.account_id=sqlc.arg(account_id)::text::uuid
 ORDER BY d.first_seen, d.refused, d.domain;

-- name: AddSandboxTraffic :execrows
-- Adds groups to a session's traffic (ADR-20261228185458 §4) while the lease
-- is held; a group already there is added to. The session may be ending.
INSERT INTO sandbox_traffic (sandbox_id, minute, host, port, protocol, result, connections, bytes_up, bytes_down, addresses, expires_at)
SELECT s.id, x.minute, x.host, x.port, x.protocol, x.result, x.connections, x.bytes_up, x.bytes_down, string_to_array(x.addresses, ','),
       x.minute + make_interval(days => sqlc.arg(retention_days)::integer)
  FROM sandbox_sessions s,
       (SELECT unnest(sqlc.arg(minutes)::timestamptz[]) AS minute, unnest(sqlc.arg(hosts)::text[]) AS host,
               unnest(sqlc.arg(ports)::integer[]) AS port, unnest(sqlc.arg(protocols)::text[]) AS protocol,
               unnest(sqlc.arg(results)::text[]) AS result, unnest(sqlc.arg(connections)::bigint[]) AS connections,
               unnest(sqlc.arg(bytes_up)::bigint[]) AS bytes_up, unnest(sqlc.arg(bytes_down)::bigint[]) AS bytes_down,
               unnest(sqlc.arg(addresses)::text[]) AS addresses) x
 WHERE s.id=sqlc.arg(session_id)::text::uuid AND s.lease_token=sqlc.arg(lease_token)::text
ON CONFLICT (sandbox_id, minute, host, port, protocol, result) DO UPDATE
   SET connections = sandbox_traffic.connections + EXCLUDED.connections, bytes_up = sandbox_traffic.bytes_up + EXCLUDED.bytes_up,
       bytes_down = sandbox_traffic.bytes_down + EXCLUDED.bytes_down,
       addresses = ARRAY(SELECT DISTINCT a FROM unnest(sandbox_traffic.addresses || EXCLUDED.addresses) AS a
                          ORDER BY a LIMIT sqlc.arg(max_addresses)::integer);

-- name: SandboxTrafficKeys :many
-- The named groups a session already has in minutes, which count toward
-- each minute's cap.
SELECT minute, host, port, protocol, result FROM sandbox_traffic
 WHERE sandbox_id=sqlc.arg(session_id)::text::uuid AND minute = ANY (sqlc.arg(minutes)::timestamptz[]) AND host <> '';

-- name: AddSandboxTrafficRefusals :execrows
-- Adds refusals to a session's log while the lease is held.
INSERT INTO sandbox_traffic_refusals (sandbox_id, refused_at, host, port, protocol, reason, expires_at)
SELECT s.id, x.refused_at, x.host, x.port, x.protocol, x.reason, x.refused_at + make_interval(days => sqlc.arg(retention_days)::integer)
  FROM sandbox_sessions s,
       (SELECT unnest(sqlc.arg(refused_at)::timestamptz[]) AS refused_at, unnest(sqlc.arg(hosts)::text[]) AS host,
               unnest(sqlc.arg(ports)::integer[]) AS port, unnest(sqlc.arg(protocols)::text[]) AS protocol,
               unnest(sqlc.arg(reasons)::text[]) AS reason) x
 WHERE s.id=sqlc.arg(session_id)::text::uuid AND s.lease_token=sqlc.arg(lease_token)::text
 ORDER BY x.refused_at;

-- name: CountSandboxTrafficRefusals :one
SELECT count(*)::integer FROM sandbox_traffic_refusals WHERE sandbox_id=sqlc.arg(session_id)::text::uuid;

-- name: ListSandboxTraffic :many
-- A page of a session's traffic for its account, newest minute first. The
-- cursor is the last row's minute and its place among that minute's rows.
SELECT t.minute, t.host, t.port, t.protocol, t.result, t.connections, t.bytes_up, t.bytes_down, t.addresses
  FROM sandbox_traffic t JOIN sandbox_sessions s ON s.id = t.sandbox_id
 WHERE t.sandbox_id=sqlc.arg(session_id)::text::uuid AND s.account_id=sqlc.arg(account_id)::text::uuid AND t.expires_at > now()
   AND (sqlc.narg(before_minute)::timestamptz IS NULL OR t.minute < sqlc.narg(before_minute)::timestamptz
        OR (t.minute = sqlc.narg(before_minute)::timestamptz
            AND (t.host, t.port, t.protocol, t.result) > (sqlc.arg(after_host)::text, sqlc.arg(after_port)::integer,
                 sqlc.arg(after_protocol)::text, sqlc.arg(after_result)::text)))
 ORDER BY t.minute DESC, t.host, t.port, t.protocol, t.result LIMIT sqlc.arg(max_rows)::integer;

-- name: ListSandboxDestinations :many
-- What a session reached, busiest first, for its account.
WITH reached AS (
  SELECT t.host, t.port, t.protocol, t.connections, t.bytes_up, t.bytes_down, t.addresses
    FROM sandbox_traffic t JOIN sandbox_sessions s ON s.id = t.sandbox_id
   WHERE t.sandbox_id=sqlc.arg(session_id)::text::uuid AND s.account_id=sqlc.arg(account_id)::text::uuid AND t.expires_at > now()
     AND t.result = 'allowed' AND t.host <> ''
), behind AS (
  SELECT r.host, r.port, r.protocol, (array_agg(DISTINCT a.address ORDER BY a.address))[1:sqlc.arg(max_addresses)::integer] AS addresses
    FROM reached r CROSS JOIN LATERAL unnest(r.addresses) AS a(address)
   GROUP BY r.host, r.port, r.protocol
), totals AS (
  SELECT host, port, protocol, sum(connections)::bigint AS connections, sum(bytes_up)::bigint AS bytes_up, sum(bytes_down)::bigint AS bytes_down
    FROM reached GROUP BY host, port, protocol
)
SELECT t.host, t.port, t.protocol, t.connections, t.bytes_up, t.bytes_down, COALESCE(b.addresses, '{}')::text[] AS addresses
  FROM totals t LEFT JOIN behind b ON b.host = t.host AND b.port = t.port AND b.protocol = t.protocol
 ORDER BY t.connections DESC, t.host, t.port, t.protocol LIMIT sqlc.arg(max_rows)::integer;

-- name: ListSandboxTrafficRefusals :many
-- A page of a session's refusals for its account, newest first.
SELECT r.id, r.refused_at, r.host, r.port, r.protocol, r.reason
  FROM sandbox_traffic_refusals r JOIN sandbox_sessions s ON s.id = r.sandbox_id
 WHERE r.sandbox_id=sqlc.arg(session_id)::text::uuid AND s.account_id=sqlc.arg(account_id)::text::uuid AND r.expires_at > now()
   AND (sqlc.arg(before_id)::bigint = 0 OR r.id < sqlc.arg(before_id)::bigint)
 ORDER BY r.id DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: AddSandboxPrivateCalls :execrows
-- Adds groups of private calls to their sessions' histories
-- (ADR-20270101075000 §3); a group already there is added to. Rows go in
-- key order, so two gateways that add to the same ones cannot deadlock.
INSERT INTO sandbox_private_calls (sandbox_id, minute, direction, kind, peer_id, peer, environment, port, result, calls,
       responses_2xx, responses_3xx, responses_4xx, responses_5xx, bytes_up, bytes_down, expires_at)
SELECT s.id, x.minute, x.direction, x.kind, x.peer_id, x.peer, x.environment, x.port, x.result, x.calls,
       x.r2, x.r3, x.r4, x.r5, x.bytes_up, x.bytes_down, x.minute + make_interval(days => r.days)
  FROM (SELECT unnest(sqlc.arg(sandbox_ids)::text[])::uuid AS sandbox_id, unnest(sqlc.arg(minutes)::timestamptz[]) AS minute,
               unnest(sqlc.arg(directions)::text[]) AS direction, unnest(sqlc.arg(kinds)::text[]) AS kind,
               unnest(sqlc.arg(peer_ids)::text[]) AS peer_id, unnest(sqlc.arg(peers)::text[]) AS peer,
               unnest(sqlc.arg(environments)::text[]) AS environment, unnest(sqlc.arg(ports)::integer[]) AS port,
               unnest(sqlc.arg(results)::text[]) AS result, unnest(sqlc.arg(calls)::bigint[]) AS calls,
               unnest(sqlc.arg(responses_2xx)::bigint[]) AS r2, unnest(sqlc.arg(responses_3xx)::bigint[]) AS r3,
               unnest(sqlc.arg(responses_4xx)::bigint[]) AS r4, unnest(sqlc.arg(responses_5xx)::bigint[]) AS r5,
               unnest(sqlc.arg(bytes_up)::bigint[]) AS bytes_up, unnest(sqlc.arg(bytes_down)::bigint[]) AS bytes_down) x
  JOIN sandbox_sessions s ON s.id = x.sandbox_id
  JOIN accounts a ON a.id = s.account_id
  JOIN (SELECT unnest(sqlc.arg(plans)::text[]) AS plan, unnest(sqlc.arg(retention_days)::integer[]) AS days) r ON r.plan = a.plan
 ORDER BY s.id, x.minute, x.direction, x.kind, x.peer_id, x.peer, x.environment, x.port, x.result
ON CONFLICT ON CONSTRAINT sandbox_private_calls_group_key DO UPDATE
   SET calls = sandbox_private_calls.calls + EXCLUDED.calls,
       responses_2xx = sandbox_private_calls.responses_2xx + EXCLUDED.responses_2xx,
       responses_3xx = sandbox_private_calls.responses_3xx + EXCLUDED.responses_3xx,
       responses_4xx = sandbox_private_calls.responses_4xx + EXCLUDED.responses_4xx,
       responses_5xx = sandbox_private_calls.responses_5xx + EXCLUDED.responses_5xx,
       bytes_up = sandbox_private_calls.bytes_up + EXCLUDED.bytes_up,
       bytes_down = sandbox_private_calls.bytes_down + EXCLUDED.bytes_down;

-- name: TrimSandboxPrivateRefusals :many
-- Deletes all but each session's newest refusals and returns the deleted ones.
DELETE FROM sandbox_private_refusals d
 USING (SELECT id, row_number() OVER (PARTITION BY sandbox_id ORDER BY id DESC) AS place FROM sandbox_private_refusals
         WHERE sandbox_id = ANY (sqlc.arg(sandbox_ids)::text[]::uuid[])) o
 WHERE d.id = o.id AND o.place > sqlc.arg(kept)::integer
RETURNING d.sandbox_id::text AS sandbox_id, d.refused_at, d.direction, d.kind, d.peer_id, d.peer, d.environment, d.attempts;

-- name: AddSandboxPrivateRefusals :execrows
INSERT INTO sandbox_private_refusals (sandbox_id, refused_at, direction, kind, peer_id, peer, environment, port, reason, attempts, expires_at)
SELECT s.id, x.refused_at, x.direction, x.kind, x.peer_id, x.peer, x.environment, x.port, x.reason, x.attempts, x.refused_at + make_interval(days => r.days)
  FROM (SELECT unnest(sqlc.arg(sandbox_ids)::text[])::uuid AS sandbox_id, unnest(sqlc.arg(refused_at)::timestamptz[]) AS refused_at,
               unnest(sqlc.arg(directions)::text[]) AS direction, unnest(sqlc.arg(kinds)::text[]) AS kind,
               unnest(sqlc.arg(peer_ids)::text[]) AS peer_id, unnest(sqlc.arg(peers)::text[]) AS peer,
               unnest(sqlc.arg(environments)::text[]) AS environment, unnest(sqlc.arg(ports)::integer[]) AS port,
               unnest(sqlc.arg(reasons)::text[]) AS reason, unnest(sqlc.arg(attempts)::bigint[]) AS attempts) x
  JOIN sandbox_sessions s ON s.id = x.sandbox_id
  JOIN accounts a ON a.id = s.account_id
  JOIN (SELECT unnest(sqlc.arg(plans)::text[]) AS plan, unnest(sqlc.arg(retention_days)::integer[]) AS days) r ON r.plan = a.plan
 ORDER BY x.refused_at, s.id;

-- name: ListSandboxPrivateCalls :many
-- A page of a session's private calls for its account, newest minute first.
-- Another session of its group is named by the name it has there.
SELECT c.id, c.sandbox_id::text AS sandbox_id, c.minute, c.direction, c.kind, c.peer_id, c.peer, coalesce(m.name, '')::text AS member, c.environment, c.port,
       c.result, c.calls, c.responses_2xx, c.responses_3xx, c.responses_4xx, c.responses_5xx, c.bytes_up, c.bytes_down
  FROM sandbox_private_calls c JOIN sandbox_sessions s ON s.id = c.sandbox_id
  LEFT JOIN sandbox_private_members m ON c.kind = 'sandbox' AND c.peer = '' AND m.sandbox_id::text = c.peer_id AND m.account_id = s.account_id
 WHERE c.sandbox_id=sqlc.arg(session_id)::text::uuid AND s.account_id=sqlc.arg(account_id)::text::uuid AND c.expires_at > now()
   AND (sqlc.narg(before_minute)::timestamptz IS NULL OR (c.minute, c.id) < (sqlc.narg(before_minute)::timestamptz, sqlc.arg(before_id)::bigint))
 ORDER BY c.minute DESC, c.id DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: ListAppSandboxCalls :many
-- A page of the private calls between an app and sandbox sessions, newest
-- minute first. The caller has checked who may read the app.
SELECT c.id, c.sandbox_id::text AS sandbox_id, c.minute, c.direction, c.kind, c.peer_id, c.peer, ''::text AS member, c.environment, c.port,
       c.result, c.calls, c.responses_2xx, c.responses_3xx, c.responses_4xx, c.responses_5xx, c.bytes_up, c.bytes_down
  FROM sandbox_private_calls c
 WHERE c.kind = 'app' AND c.peer_id=sqlc.arg(app_id)::text AND c.expires_at > now()
   AND (sqlc.narg(before_minute)::timestamptz IS NULL OR (c.minute, c.id) < (sqlc.narg(before_minute)::timestamptz, sqlc.arg(before_id)::bigint))
 ORDER BY c.minute DESC, c.id DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: ListSandboxPrivateRefusals :many
-- A page of a session's refused private calls for its account, newest first.
SELECT r.id, r.sandbox_id::text AS sandbox_id, r.refused_at, r.direction, r.kind, r.peer_id, r.peer, coalesce(m.name, '')::text AS member, r.environment, r.port, r.reason, r.attempts
  FROM sandbox_private_refusals r JOIN sandbox_sessions s ON s.id = r.sandbox_id
  LEFT JOIN sandbox_private_members m ON r.kind = 'sandbox' AND r.peer = '' AND m.sandbox_id::text = r.peer_id AND m.account_id = s.account_id
 WHERE r.sandbox_id=sqlc.arg(session_id)::text::uuid AND s.account_id=sqlc.arg(account_id)::text::uuid AND r.expires_at > now()
   AND (sqlc.arg(before_id)::bigint = 0 OR r.id < sqlc.arg(before_id)::bigint)
 ORDER BY r.id DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: ListAppSandboxRefusals :many
-- A page of the refused private calls between an app and sandbox sessions.
SELECT r.id, r.sandbox_id::text AS sandbox_id, r.refused_at, r.direction, r.kind, r.peer_id, r.peer, ''::text AS member, r.environment, r.port, r.reason, r.attempts
  FROM sandbox_private_refusals r
 WHERE r.kind = 'app' AND r.peer_id=sqlc.arg(app_id)::text AND r.expires_at > now()
   AND (sqlc.arg(before_id)::bigint = 0 OR r.id < sqlc.arg(before_id)::bigint)
 ORDER BY r.id DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: PruneSandboxPrivateCalls :execrows
DELETE FROM sandbox_private_calls WHERE id IN (
  SELECT id FROM sandbox_private_calls WHERE expires_at <= now() ORDER BY expires_at LIMIT sqlc.arg(max_rows)::integer FOR UPDATE SKIP LOCKED);

-- name: PruneSandboxPrivateRefusals :execrows
DELETE FROM sandbox_private_refusals WHERE id IN (
  SELECT id FROM sandbox_private_refusals WHERE expires_at <= now() ORDER BY expires_at LIMIT sqlc.arg(max_rows)::integer FOR UPDATE SKIP LOCKED);

-- name: PruneSandboxTraffic :execrows
DELETE FROM sandbox_traffic WHERE ctid = ANY (ARRAY(
  SELECT ctid FROM sandbox_traffic WHERE expires_at <= now() LIMIT sqlc.arg(max_rows)::integer FOR UPDATE SKIP LOCKED));

-- name: PruneSandboxTrafficRefusals :execrows
DELETE FROM sandbox_traffic_refusals WHERE id IN (
  SELECT id FROM sandbox_traffic_refusals WHERE expires_at <= now() ORDER BY expires_at LIMIT sqlc.arg(max_rows)::integer FOR UPDATE SKIP LOCKED);

-- name: ListAgentRunApprovals :many
-- ADR-20261027090016 amendment 2: a run's approvals with their decisions, oldest first.
SELECT a.id::text AS id, a.run_id::text AS run_id, a.tool, a.arguments_sha256, a.arguments_summary, a.reason, a.detail, a.created_at, a.expires_at,
  coalesce(d.decision, '')::text AS decision, coalesce(d.note, '')::text AS note, d.decided_at,
  (a.released_at IS NOT NULL OR r.state <> 'running' OR r.cancel_requested_at IS NOT NULL)::boolean AS closed,
  coalesce((SELECT t.value->>'approver' FROM agent_versions v, jsonb_array_elements(v.capability_policy->'tools') t
    WHERE v.agent_id=r.agent_id AND v.version=r.agent_version AND t.value->>'name'=a.tool LIMIT 1), 'seller')::text AS approver
 FROM agent_run_approvals a JOIN agent_runs r ON r.id=a.run_id AND r.account_id=a.account_id
 LEFT JOIN agent_run_approval_decisions d ON d.approval_id=a.id
 WHERE a.run_id=sqlc.arg(run_id)::text::uuid AND a.account_id=sqlc.arg(account_id)::text::uuid
 ORDER BY a.created_at, a.id LIMIT sqlc.arg(max_rows)::integer;

-- name: GetAgentRunApproval :one
SELECT a.id::text AS id, a.run_id::text AS run_id, a.tool, a.arguments_sha256, a.arguments_summary, a.reason, a.detail, a.created_at, a.expires_at,
  coalesce(d.decision, '')::text AS decision, coalesce(d.note, '')::text AS note, d.decided_at,
  (a.released_at IS NOT NULL OR r.state <> 'running' OR r.cancel_requested_at IS NOT NULL)::boolean AS closed,
  coalesce((SELECT t.value->>'approver' FROM agent_versions v, jsonb_array_elements(v.capability_policy->'tools') t
    WHERE v.agent_id=r.agent_id AND v.version=r.agent_version AND t.value->>'name'=a.tool LIMIT 1), 'seller')::text AS approver
 FROM agent_run_approvals a JOIN agent_runs r ON r.id=a.run_id AND r.account_id=a.account_id
 LEFT JOIN agent_run_approval_decisions d ON d.approval_id=a.id
 WHERE a.id=sqlc.arg(approval_id)::text::uuid AND a.run_id=sqlc.arg(run_id)::text::uuid AND a.account_id=sqlc.arg(account_id)::text::uuid;

-- name: InsertAgentRunApprovalDecision :execrows
-- Serialize with cancellation and release. Recheck the deadline after
-- acquiring the locks, even when the reviewer opened an older page.
WITH held AS (
 SELECT a.id, a.account_id, a.expires_at
 FROM agent_run_approvals a JOIN agent_runs r ON r.id=a.run_id AND r.account_id=a.account_id
 WHERE a.id=sqlc.arg(approval_id)::text::uuid AND a.run_id=sqlc.arg(run_id)::text::uuid
   AND a.account_id=sqlc.arg(account_id)::text::uuid AND a.released_at IS NULL
   AND r.state='running' AND r.cancel_requested_at IS NULL
 FOR UPDATE OF r, a
)
INSERT INTO agent_run_approval_decisions (approval_id, account_id, decision, note, decided_by)
SELECT h.id, h.account_id, sqlc.arg(decision)::text, sqlc.arg(note)::text, sqlc.arg(decided_by)::text
 FROM held h WHERE h.expires_at > clock_timestamp()
ON CONFLICT (approval_id) DO NOTHING;

-- name: ListAgentRunCallerCalls :many
-- ADR-20261227160000 §2: a run's calls of caller tools, oldest first.
SELECT c.id::text AS id, c.run_id::text AS run_id, r.agent_id::text AS agent_id, coalesce(r.tenant_id::text, '')::text AS tenant_id,
  c.tool, c.arguments, c.tainted, c.created_at, c.expires_at,
  (c.answered OR EXISTS (SELECT 1 FROM agent_run_caller_answers d WHERE d.call_id=c.id))::boolean AS answered,
  (c.closed_at IS NOT NULL OR r.state <> 'running' OR r.cancel_requested_at IS NOT NULL)::boolean AS closed
 FROM agent_run_caller_calls c JOIN agent_runs r ON r.id=c.run_id AND r.account_id=c.account_id
 WHERE c.run_id=sqlc.arg(run_id)::text::uuid AND c.account_id=sqlc.arg(account_id)::text::uuid
 ORDER BY c.created_at, c.id LIMIT sqlc.arg(max_rows)::integer;

-- name: ListWaitingAgentCallerCalls :many
-- The account's calls that still wait for an answer, oldest first.
SELECT c.id::text AS id, c.run_id::text AS run_id, r.agent_id::text AS agent_id, coalesce(r.tenant_id::text, '')::text AS tenant_id,
  c.tool, c.arguments, c.tainted, c.created_at, c.expires_at,
  (c.answered OR EXISTS (SELECT 1 FROM agent_run_caller_answers d WHERE d.call_id=c.id))::boolean AS answered,
  (c.closed_at IS NOT NULL OR r.state <> 'running' OR r.cancel_requested_at IS NOT NULL)::boolean AS closed
 FROM agent_run_caller_calls c JOIN agent_runs r ON r.id=c.run_id AND r.account_id=c.account_id
 WHERE c.account_id=sqlc.arg(account_id)::text::uuid AND c.closed_at IS NULL AND c.expires_at > now()
   AND r.state='running' AND r.cancel_requested_at IS NULL
   AND NOT EXISTS (SELECT 1 FROM agent_run_caller_answers d WHERE d.call_id=c.id)
 ORDER BY c.created_at, c.id LIMIT sqlc.arg(max_rows)::integer;

-- name: GetAgentRunCallerCall :one
SELECT c.id::text AS id, c.run_id::text AS run_id, r.agent_id::text AS agent_id, coalesce(r.tenant_id::text, '')::text AS tenant_id,
  c.tool, c.arguments, c.tainted, c.created_at, c.expires_at,
  (c.answered OR EXISTS (SELECT 1 FROM agent_run_caller_answers d WHERE d.call_id=c.id))::boolean AS answered,
  (c.closed_at IS NOT NULL OR r.state <> 'running' OR r.cancel_requested_at IS NOT NULL)::boolean AS closed
 FROM agent_run_caller_calls c JOIN agent_runs r ON r.id=c.run_id AND r.account_id=c.account_id
 WHERE c.id=sqlc.arg(call_id)::text::uuid AND c.run_id=sqlc.arg(run_id)::text::uuid AND c.account_id=sqlc.arg(account_id)::text::uuid;

-- name: InsertAgentRunCallerAnswer :execrows
-- Serializes with cancellation and with outboundd's end of the wait, and
-- checks the expiry again after it has the locks.
WITH held AS (
 SELECT c.id, c.account_id, c.expires_at
 FROM agent_run_caller_calls c JOIN agent_runs r ON r.id=c.run_id AND r.account_id=c.account_id
 WHERE c.id=sqlc.arg(call_id)::text::uuid AND c.run_id=sqlc.arg(run_id)::text::uuid
   AND c.account_id=sqlc.arg(account_id)::text::uuid AND c.closed_at IS NULL
   AND r.state='running' AND r.cancel_requested_at IS NULL
 FOR UPDATE OF r, c
)
INSERT INTO agent_run_caller_answers (call_id, account_id, content, is_error)
SELECT h.id, h.account_id, sqlc.arg(content)::text, sqlc.arg(is_error)::boolean
 FROM held h WHERE h.expires_at > clock_timestamp()
ON CONFLICT (call_id) DO NOTHING;

-- name: CloseAgentRunCallerCalls :exec
-- Ends the calls a lost attempt still waited for. A trigger removes their
-- answers and the webhooks' copy of the arguments.
UPDATE agent_run_caller_calls SET closed_at=now(), arguments=''
 WHERE run_id=sqlc.arg(run_id)::text::uuid AND closed_at IS NULL;

-- name: CloseStaleAgentRunCallerCalls :exec
-- Ends the calls whose outboundd did not: it was killed, or could not write.
-- One that still waits gives up before grace_seconds passed.
UPDATE agent_run_caller_calls SET closed_at=now(), arguments='' WHERE id IN (
 SELECT c.id FROM agent_run_caller_calls c JOIN agent_runs r ON r.id=c.run_id
  WHERE c.closed_at IS NULL AND (r.state <> 'running' OR c.expires_at < now()-make_interval(secs=>sqlc.arg(grace_seconds)::integer))
  LIMIT sqlc.arg(max_rows)::integer FOR UPDATE OF c SKIP LOCKED);

-- name: EraseAgentConversationCallerCalls :exec
DELETE FROM agent_run_caller_calls c USING agent_conversation_messages m
 WHERE m.conversation_id=sqlc.arg(conversation_id)::text::uuid AND m.role='user' AND c.run_id=m.run_id;

-- name: CountSandboxBrowserProfiles :one
-- ADR-20261128180713 §2: an account's profiles of one kind, against
-- SandboxBrowserProfilesMax or SandboxDesktopProfilesMax (ADR-20261124075005
-- amendment 10).
SELECT count(*)::integer FROM sandbox_browser_profiles
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND kind=sqlc.arg(kind)::text AND delete_requested_at IS NULL;

-- name: LockSandboxBrowserProfile :one
-- A profile by name, held for the transaction.
SELECT id::text AS id, (delete_requested_at IS NOT NULL)::boolean AS deleting, kind, requires_app_read,
  coalesce(app_read_tenant_id::text, '')::text AS app_read_tenant_id FROM sandbox_browser_profiles
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND name=sqlc.arg(name)::text FOR UPDATE;

-- name: InsertSandboxBrowserProfile :one
INSERT INTO sandbox_browser_profiles (account_id, name, kind)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(name)::text, sqlc.arg(kind)::text)
RETURNING id::text AS id;

-- name: SandboxBrowserProfileHolders :many
-- The live sessions holding a profile and how.
SELECT id::text AS session_id, coalesce(browser_profile_mode, '')::text AS mode FROM sandbox_sessions
 WHERE browser_profile_id=sqlc.arg(profile_id)::text::uuid AND state NOT IN ('closed', 'expired', 'failed')
 ORDER BY created_at, id;

-- name: HoldSandboxBrowserProfile :exec
-- A session takes a profile: read_write makes it the writer.
UPDATE sandbox_browser_profiles SET last_used_at=now(), updated_at=now(),
  writer_session_id=CASE WHEN sqlc.arg(mode)::text='read_write' THEN sqlc.arg(session_id)::text::uuid ELSE writer_session_id END
 WHERE id=sqlc.arg(profile_id)::text::uuid;

-- name: SetSandboxSessionBrowserProfile :exec
UPDATE sandbox_sessions SET browser_profile_id=sqlc.arg(profile_id)::text::uuid, browser_profile_mode=sqlc.arg(mode)::text,
  requires_app_read=requires_app_read OR sqlc.arg(profile_requires_app_read)::boolean
 WHERE id=sqlc.arg(session_id)::text::uuid;

-- name: ListSandboxBrowserProfiles :many
-- An account's profiles of one kind by name, with the live session writing each.
SELECT p.id::text AS id, p.name, p.bytes, p.generation, p.created_at, p.updated_at, p.last_used_at,
  coalesce((SELECT s.id::text FROM sandbox_sessions s WHERE s.id=p.writer_session_id
    AND s.state NOT IN ('closed', 'expired', 'failed')), '')::text AS in_use_by,
  p.expiry_notice_at, EXISTS (SELECT 1 FROM sandbox_sessions s WHERE s.browser_profile_id=p.id AND s.state NOT IN ('closed', 'expired', 'failed'))::boolean AS held,
  coalesce((SELECT a.plan FROM accounts a WHERE a.id=p.account_id), (SELECT o.plan FROM orgs o WHERE o.id=p.account_id), 'free')::text AS owner_plan
 FROM sandbox_browser_profiles p
 WHERE p.account_id=sqlc.arg(account_id)::text::uuid AND p.kind=sqlc.arg(kind)::text AND p.delete_requested_at IS NULL
 ORDER BY p.name LIMIT sqlc.arg(max_rows)::integer;

-- name: RequestSandboxBrowserProfileDelete :execrows
-- apid's delete is a request; agentd's sweep deletes the archives and the row.
UPDATE sandbox_browser_profiles SET delete_requested_at=coalesce(delete_requested_at, now()), updated_at=now()
 WHERE id=sqlc.arg(profile_id)::text::uuid;

-- name: SandboxSessionBrowserProfile :one
-- What agentd boots a session's profile from.
-- Its owner is the session's account or an organization, whose plan bounds
-- its saves (ADR-20261203195815 §1).
SELECT p.id::text AS profile_id, coalesce(sb.browser_profile_mode, '')::text AS mode, p.kind, p.generation,
  coalesce(CASE WHEN NOT access.denied THEN p.storage_key END, '')::text AS storage_key,
  (CASE WHEN NOT access.denied THEN p.sealed_key END)::bytea AS sealed_key, p.bytes, p.account_id::text AS owner_id,
  coalesce((SELECT a.plan FROM accounts a WHERE a.id=p.account_id), (SELECT o.plan FROM orgs o WHERE o.id=p.account_id),
    'free')::text AS owner_plan, access.denied::boolean AS restore_denied
 FROM sandbox_sessions sb JOIN sandbox_browser_profiles p ON p.id=sb.browser_profile_id
 CROSS JOIN LATERAL (SELECT p.requires_app_read AND
    (NOT sb.requires_app_read OR sb.account_id <> p.account_id
      OR sb.tenant_id IS NOT NULL AND sb.tenant_id IS DISTINCT FROM p.app_read_tenant_id) AS denied) access
 WHERE sb.id=sqlc.arg(session_id)::text::uuid;

-- name: SandboxBrowserProfileBytesUsed :one
-- Profiles count toward SandboxSnapshotBytesPerAccount with workspaces:
-- their current generation and every save not yet deleted.
SELECT (coalesce((SELECT sum(bytes) FROM sandbox_browser_profiles WHERE account_id=sqlc.arg(account_id)::text::uuid), 0)
  + coalesce((SELECT sum(reserved_bytes) FROM sandbox_browser_profile_saves WHERE account_id=sqlc.arg(account_id)::text::uuid), 0))::bigint;

-- name: InsertSandboxBrowserProfileSave :exec
INSERT INTO sandbox_browser_profile_saves (id, profile_id, account_id, sandbox_id, storage_key, reserved_bytes)
VALUES (sqlc.arg(save_id)::text::uuid, sqlc.arg(profile_id)::text::uuid, sqlc.arg(account_id)::text::uuid,
  sqlc.arg(sandbox_id)::text::uuid, sqlc.arg(storage_key)::text, sqlc.arg(reserved_bytes)::bigint);

-- name: LockPendingSandboxBrowserProfileSave :one
SELECT sv.profile_id::text AS profile_id, sv.storage_key, sv.reserved_bytes,
  coalesce(sb.requires_app_read, true)::boolean AS requires_app_read, coalesce(sb.tenant_id::text, '')::text AS tenant_id
 FROM sandbox_browser_profile_saves sv LEFT JOIN sandbox_sessions sb ON sb.id=sv.sandbox_id
 WHERE sv.id=sqlc.arg(save_id)::text::uuid AND sv.sandbox_id=sqlc.arg(sandbox_id)::text::uuid
   AND sv.state='pending' FOR UPDATE OF sv;

-- name: RetireSandboxBrowserProfileGeneration :exec
-- The generation a save replaces becomes an old save the sweep deletes.
INSERT INTO sandbox_browser_profile_saves (id, profile_id, account_id, sandbox_id, state, storage_key, reserved_bytes)
SELECT gen_random_uuid(), p.id, p.account_id, sqlc.arg(sandbox_id)::text::uuid, 'old', p.storage_key, greatest(p.bytes, 1)
 FROM sandbox_browser_profiles p WHERE p.id=sqlc.arg(profile_id)::text::uuid AND p.storage_key IS NOT NULL;

-- name: SetSandboxBrowserProfileGeneration :execrows
-- A protected profile stays usable by a platform tenant only while every
-- protected save in it came from that tenant's sessions.
UPDATE sandbox_browser_profiles SET generation=generation+1, storage_key=sqlc.arg(storage_key)::text,
  sealed_key=sqlc.arg(sealed_key)::bytea, bytes=sqlc.arg(bytes)::bigint, sha256=sqlc.arg(sha256)::text,
  requires_app_read=requires_app_read OR sqlc.arg(requires_app_read)::boolean,
  app_read_tenant_id=CASE WHEN NOT sqlc.arg(requires_app_read)::boolean THEN app_read_tenant_id
    WHEN NOT requires_app_read OR app_read_tenant_id::text=sqlc.arg(tenant_id)::text THEN nullif(sqlc.arg(tenant_id)::text, '')::uuid END,
  updated_at=now(), last_used_at=now()
 WHERE id=sqlc.arg(profile_id)::text::uuid AND delete_requested_at IS NULL;

-- name: DeleteSandboxBrowserProfileSave :execrows
DELETE FROM sandbox_browser_profile_saves WHERE id=sqlc.arg(save_id)::text::uuid;

-- name: ListSweepableSandboxBrowserProfileSaves :many
-- Reservations never completed within pending_ttl, and generations a save
-- replaced pending_ttl ago: a session that started on one may still be
-- reading it.
SELECT id::text AS id, storage_key FROM sandbox_browser_profile_saves
 WHERE created_at < now()-make_interval(secs=>sqlc.arg(pending_ttl_seconds)::double precision)
 ORDER BY created_at LIMIT sqlc.arg(max_rows)::integer;

-- name: WarnIdleSandboxBrowserProfiles :execrows
-- Starts the notice period of profiles that reach their plan's
-- SandboxBrowserProfileIdleDays within notice_days (ADR-20261128180713 §2
-- amendment 1). A notice from before the profile was last used, or from
-- before a longer plan's own notice period, no longer counts. A profile
-- never saved holds nothing to warn about, so it is not emailed.
-- An organization's profiles take the organization's plan
-- (ADR-20261203195815 §1).
UPDATE sandbox_browser_profiles p SET expiry_notice_at=now(), expiry_mail_after=CASE WHEN p.generation > 0 THEN now() END
 WHERE p.delete_requested_at IS NULL
 AND p.last_used_at < now() - make_interval(days=>(CASE coalesce((SELECT a.plan FROM accounts a WHERE a.id=p.account_id),
   (SELECT o.plan FROM orgs o WHERE o.id=p.account_id), 'free')
   WHEN 'hobby' THEN sqlc.arg(idle_days_hobby)::integer WHEN 'pro' THEN sqlc.arg(idle_days_pro)::integer
   WHEN 'scale' THEN sqlc.arg(idle_days_scale)::integer ELSE sqlc.arg(idle_days_free)::integer END) - sqlc.arg(notice_days)::integer)
 AND (p.expiry_notice_at IS NULL OR p.expiry_notice_at < p.last_used_at + make_interval(days=>(CASE coalesce((SELECT a.plan FROM accounts a WHERE a.id=p.account_id),
   (SELECT o.plan FROM orgs o WHERE o.id=p.account_id), 'free')
   WHEN 'hobby' THEN sqlc.arg(idle_days_hobby)::integer WHEN 'pro' THEN sqlc.arg(idle_days_pro)::integer
   WHEN 'scale' THEN sqlc.arg(idle_days_scale)::integer ELSE sqlc.arg(idle_days_free)::integer END) - sqlc.arg(notice_days)::integer))
 AND NOT EXISTS (SELECT 1 FROM sandbox_sessions s WHERE s.browser_profile_id=p.id AND s.state NOT IN ('closed', 'expired', 'failed'));

-- name: MarkIdleSandboxBrowserProfiles :execrows
-- Profiles unused past their plan's SandboxBrowserProfileIdleDays whose
-- current notice is at least notice_days old are deleted like ones apid was
-- asked to delete.
UPDATE sandbox_browser_profiles p SET delete_requested_at=now(), updated_at=now()
 WHERE p.delete_requested_at IS NULL
 AND p.last_used_at < now() - make_interval(days=>(CASE coalesce((SELECT a.plan FROM accounts a WHERE a.id=p.account_id),
   (SELECT o.plan FROM orgs o WHERE o.id=p.account_id), 'free')
   WHEN 'hobby' THEN sqlc.arg(idle_days_hobby)::integer WHEN 'pro' THEN sqlc.arg(idle_days_pro)::integer
   WHEN 'scale' THEN sqlc.arg(idle_days_scale)::integer ELSE sqlc.arg(idle_days_free)::integer END))
 AND p.expiry_notice_at >= p.last_used_at + make_interval(days=>(CASE coalesce((SELECT a.plan FROM accounts a WHERE a.id=p.account_id),
   (SELECT o.plan FROM orgs o WHERE o.id=p.account_id), 'free')
   WHEN 'hobby' THEN sqlc.arg(idle_days_hobby)::integer WHEN 'pro' THEN sqlc.arg(idle_days_pro)::integer
   WHEN 'scale' THEN sqlc.arg(idle_days_scale)::integer ELSE sqlc.arg(idle_days_free)::integer END) - sqlc.arg(notice_days)::integer)
 AND p.expiry_notice_at <= now() - make_interval(days=>sqlc.arg(notice_days)::integer)
 AND NOT EXISTS (SELECT 1 FROM sandbox_sessions s WHERE s.browser_profile_id=p.id AND s.state NOT IN ('closed', 'expired', 'failed'));

-- name: ClaimSandboxProfileExpiryNotices :many
-- Every notice due an email of at most max_owners owners, so each owner gets
-- one email that lists them all, and no second one within digest_seconds.
-- A claim that is never finished is due again after lease_seconds.
-- current is false for a profile used, held or deleted since its notice.
UPDATE sandbox_browser_profiles p SET expiry_mail_after=now() + make_interval(secs=>sqlc.arg(lease_seconds)::double precision)
 WHERE p.expiry_mail_after <= now() AND p.account_id IN (
  SELECT d.account_id FROM sandbox_browser_profiles d WHERE d.expiry_mail_after <= now()
   AND NOT EXISTS (SELECT 1 FROM sandbox_browser_profiles m WHERE m.account_id=d.account_id
    AND m.expiry_mailed_at > now() - make_interval(secs=>sqlc.arg(digest_seconds)::double precision))
   GROUP BY d.account_id ORDER BY min(d.expiry_mail_after), d.account_id LIMIT sqlc.arg(max_owners)::integer)
RETURNING p.id::text AS id, p.account_id::text AS owner_id, p.name, p.kind, p.bytes, p.last_used_at, p.expiry_notice_at,
  coalesce((SELECT a.plan FROM accounts a WHERE a.id=p.account_id), (SELECT o.plan FROM orgs o WHERE o.id=p.account_id), 'free')::text AS owner_plan,
  (NOT EXISTS (SELECT 1 FROM accounts a WHERE a.id=p.account_id))::boolean AS org_owned,
  (p.delete_requested_at IS NULL AND p.expiry_notice_at > p.last_used_at AND NOT EXISTS (SELECT 1 FROM sandbox_sessions s WHERE s.browser_profile_id=p.id AND s.state NOT IN ('closed', 'expired', 'failed')))::boolean AS current;

-- name: FinishSandboxProfileExpiryNotices :exec
-- Ends the claimed notices; sent also records the email.
UPDATE sandbox_browser_profiles SET expiry_mail_after=NULL,
  expiry_mailed_at=CASE WHEN sqlc.arg(sent)::boolean THEN now() ELSE expiry_mailed_at END
 WHERE id=ANY(sqlc.arg(profile_ids)::text[]::uuid[]);

-- name: ListSweepableSandboxBrowserProfiles :many
-- Profiles asked to be deleted that no live session holds.
SELECT p.id::text AS id, coalesce(p.storage_key, '')::text AS storage_key FROM sandbox_browser_profiles p
 WHERE p.delete_requested_at IS NOT NULL
 AND NOT EXISTS (SELECT 1 FROM sandbox_sessions s WHERE s.browser_profile_id=p.id AND s.state NOT IN ('closed', 'expired', 'failed'))
 ORDER BY p.delete_requested_at LIMIT sqlc.arg(max_rows)::integer;

-- name: DeleteSandboxBrowserProfile :execrows
DELETE FROM sandbox_browser_profiles p WHERE p.id=sqlc.arg(profile_id)::text::uuid AND p.delete_requested_at IS NOT NULL
 AND NOT EXISTS (SELECT 1 FROM sandbox_sessions s WHERE s.browser_profile_id=p.id AND s.state NOT IN ('closed', 'expired', 'failed'));

-- name: SandboxBrowserProfileStoredBytes :many
-- ADR-20261128180713 §2 metering: each account's stored profile bytes.
SELECT account_id::text AS account_id, sum(bytes)::bigint AS bytes FROM sandbox_browser_profiles
 WHERE bytes > 0 GROUP BY account_id ORDER BY account_id;

-- ADR-20261201081510: browser session recordings.

-- name: SetSandboxSessionRecord :exec
-- key_sealed and recipient are the session's recording key
-- (ADR-20261201081510 amendment 1), NULL when recordings are not encrypted.
UPDATE sandbox_sessions SET record=true, record_recipient=sqlc.narg(recipient)::text, record_key_sealed=sqlc.narg(key_sealed)::bytea
 WHERE id=sqlc.arg(session_id)::text::uuid;

-- name: EnsureSandboxBrowserRecording :one
-- A recording session's recording, made when agentd first starts it; a
-- restored session keeps the one it has.
INSERT INTO sandbox_browser_recordings (account_id, sandbox_id, max_bytes, retention_days, truncated)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(sandbox_id)::text::uuid, sqlc.arg(max_bytes)::bigint,
  sqlc.arg(retention_days)::integer, sqlc.arg(max_bytes)::bigint = 0)
ON CONFLICT (sandbox_id) DO UPDATE SET sandbox_id=EXCLUDED.sandbox_id
RETURNING id::text AS id, state, max_bytes, bytes, truncated, duration_ms,
  (SELECT coalesce(max(g.n), 0) + 1 FROM sandbox_browser_recording_segments g WHERE g.recording_id = sandbox_browser_recordings.id)::integer AS next_segment;

-- name: SandboxBrowserRecordingBytesUsed :one
-- An account's recordings: stored segments and pending reservations,
-- less recordings asked to be deleted.
SELECT (coalesce(sum(CASE WHEN g.state='stored' THEN g.bytes ELSE g.reserved_bytes END), 0))::bigint
  FROM sandbox_browser_recording_segments g
  JOIN sandbox_browser_recordings r ON r.id = g.recording_id
 WHERE g.account_id=sqlc.arg(account_id)::text::uuid AND r.delete_requested_at IS NULL;

-- name: LockSandboxBrowserRecording :one
SELECT r.id::text AS id, r.account_id::text AS account_id, r.state, r.max_bytes, r.bytes,
  (r.delete_requested_at IS NOT NULL)::boolean AS delete_requested,
  coalesce((SELECT sb.record_recipient FROM sandbox_sessions sb WHERE sb.id = r.sandbox_id), '')::text AS recipient
  FROM sandbox_browser_recordings r WHERE r.sandbox_id=sqlc.arg(sandbox_id)::text::uuid FOR UPDATE OF r;

-- name: GetSandboxBrowserRecordingSegment :one
SELECT state, storage_key, reserved_bytes FROM sandbox_browser_recording_segments
 WHERE recording_id=sqlc.arg(recording_id)::text::uuid AND n=sqlc.arg(n)::integer;

-- name: InsertSandboxBrowserRecordingSegment :exec
INSERT INTO sandbox_browser_recording_segments (recording_id, n, account_id, storage_key, reserved_bytes, start_ms, end_ms, frames)
VALUES (sqlc.arg(recording_id)::text::uuid, sqlc.arg(n)::integer, sqlc.arg(account_id)::text::uuid, sqlc.arg(storage_key)::text,
  sqlc.arg(reserved_bytes)::bigint, sqlc.arg(start_ms)::bigint, sqlc.arg(end_ms)::bigint, sqlc.arg(frames)::integer);

-- name: CompleteSandboxBrowserRecordingSegment :one
-- A written segment becomes stored and counts toward its recording.
WITH seg AS (
  UPDATE sandbox_browser_recording_segments g SET state='stored', bytes=sqlc.arg(bytes)::bigint, sha256=sqlc.arg(sha256)::text,
    sealed=sqlc.arg(sealed)::boolean
   WHERE g.recording_id=sqlc.arg(recording_id)::text::uuid AND g.n=sqlc.arg(n)::integer AND g.state='pending'
     AND g.reserved_bytes >= sqlc.arg(bytes)::bigint
     AND g.created_at >= now()-make_interval(secs=>sqlc.arg(pending_ttl_seconds)::double precision)
  RETURNING g.recording_id, g.end_ms, g.frames
)
UPDATE sandbox_browser_recordings r SET bytes=r.bytes+sqlc.arg(bytes)::bigint, frames=r.frames+seg.frames,
  duration_ms=greatest(r.duration_ms, seg.end_ms), truncated=r.truncated OR sqlc.arg(truncated)::boolean
  FROM seg WHERE r.id=seg.recording_id
RETURNING r.id::text AS id;

-- name: MarkSandboxBrowserRecordingTruncated :exec
-- A recording that lost frames at its cap or the account's quota.
UPDATE sandbox_browser_recordings SET truncated=true WHERE id=sqlc.arg(id)::text::uuid;

-- name: DeleteSandboxBrowserRecordingSegment :execrows
DELETE FROM sandbox_browser_recording_segments
 WHERE recording_id=sqlc.arg(recording_id)::text::uuid AND n=sqlc.arg(n)::integer AND state='pending';

-- name: FinishEndedSandboxBrowserRecordings :execrows
-- Recordings of sessions that ended start their retention.
UPDATE sandbox_browser_recordings r SET state='finished', ended_at=coalesce(sb.closed_at, now()),
  expires_at=coalesce(sb.closed_at, now()) + make_interval(days=>r.retention_days)
  FROM sandbox_sessions sb
 WHERE sb.id=r.sandbox_id AND r.state='recording' AND sb.state IN ('closed', 'expired', 'failed');

-- name: ListSweepableSandboxBrowserRecordingSegments :many
-- Segment reservations never completed within pending_ttl.
SELECT recording_id::text AS recording_id, n, storage_key FROM sandbox_browser_recording_segments
 WHERE state='pending' AND created_at < now()-make_interval(secs=>sqlc.arg(pending_ttl_seconds)::double precision)
 ORDER BY created_at LIMIT sqlc.arg(max_rows)::integer;

-- name: ListSweepableSandboxBrowserRecordings :many
-- Recordings past their retention, and ones apid was asked to delete
-- whose session ended.
SELECT r.id::text AS id FROM sandbox_browser_recordings r
 WHERE (r.expires_at IS NOT NULL AND r.expires_at < now()) OR (r.delete_requested_at IS NOT NULL AND r.state='finished')
 ORDER BY coalesce(r.delete_requested_at, r.expires_at) LIMIT sqlc.arg(max_rows)::integer;

-- name: ListSandboxBrowserRecordingSegmentKeys :many
SELECT n, storage_key FROM sandbox_browser_recording_segments WHERE recording_id=sqlc.arg(recording_id)::text::uuid ORDER BY n;

-- name: DeleteSandboxBrowserRecording :execrows
DELETE FROM sandbox_browser_recordings WHERE id=sqlc.arg(recording_id)::text::uuid;

-- name: GetSandboxBrowserRecording :one
SELECT r.id::text AS id, r.sandbox_id::text AS sandbox_id, r.state, r.max_bytes, r.bytes, r.frames, r.duration_ms, r.truncated,
  r.started_at, r.ended_at, r.expires_at, (r.delete_requested_at IS NOT NULL)::boolean AS delete_requested,
  sb.record_recipient, sb.record_key_sealed
  FROM sandbox_browser_recordings r LEFT JOIN sandbox_sessions sb ON sb.id=r.sandbox_id
 WHERE r.sandbox_id=sqlc.arg(sandbox_id)::text::uuid AND r.account_id=sqlc.arg(account_id)::text::uuid;

-- name: ListSandboxBrowserRecordingSegments :many
SELECT n, bytes, start_ms, end_ms, frames, storage_key, sealed FROM sandbox_browser_recording_segments
 WHERE recording_id=sqlc.arg(recording_id)::text::uuid AND state='stored' ORDER BY n;

-- name: ListSandboxBrowserRecordings :many
-- An account's recordings, newest first; (before, before_id) pages back
-- by (started_at, id), so recordings that started together are not lost
-- between pages ('' before_id: everything that started before).
SELECT r.id::text AS id, r.sandbox_id::text AS sandbox_id, r.state, r.bytes, r.frames, r.duration_ms, r.truncated,
  r.started_at, r.ended_at, r.expires_at
  FROM sandbox_browser_recordings r
 WHERE r.account_id=sqlc.arg(account_id)::text::uuid AND r.delete_requested_at IS NULL
   AND (r.started_at, r.id::text) < (sqlc.arg(before)::timestamptz, sqlc.arg(before_id)::text)
 ORDER BY r.started_at DESC, r.id::text DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: RequestSandboxBrowserRecordingDelete :execrows
UPDATE sandbox_browser_recordings SET delete_requested_at=now()
 WHERE sandbox_id=sqlc.arg(sandbox_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND delete_requested_at IS NULL;

-- name: RecordSandboxBrowserChallenge :execrows
-- agentd asks a person to solve a CAPTCHA a session's action reached
-- (ADR-20261202083459 §3), under the session's lease and at most once per
-- interval per session. A help request for a CAPTCHA already asked; one for
-- anything else did not (amendment 1).
INSERT INTO sandbox_browser_challenges (account_id, sandbox_id, provider, page_origin)
SELECT sb.account_id, sb.id, sqlc.arg(provider)::text, sqlc.arg(page_origin)::text
  FROM sandbox_sessions sb
 WHERE sb.id=sqlc.arg(sandbox_id)::text::uuid AND sb.lease_token=sqlc.arg(lease_token)::text
   AND NOT EXISTS (SELECT 1 FROM sandbox_browser_challenges c
                    WHERE c.sandbox_id=sb.id AND (c.kind='captcha' OR c.reason='captcha')
                      AND c.created_at > now() - make_interval(secs => sqlc.arg(interval_sec)::integer));

-- name: RecordSandboxBrowserHelp :execrows
-- agentd asks a person to help a browser session's agent (ADR-20261202083459
-- amendment 1), under the session's lease and at most once per interval per
-- session. A CAPTCHA alert already asked for reason captcha. A hosted run
-- (ADR-20261223230500 §3) asks each time: it waits for a hand-back, so a
-- new request follows one a person answered; only the alert of the CAPTCHA
-- it asks about, seconds old, already did.
INSERT INTO sandbox_browser_challenges (account_id, sandbox_id, provider, page_origin, kind, reason)
SELECT sb.account_id, sb.id, 'browser', sqlc.arg(page_origin)::text, 'browser_help', sqlc.arg(reason)::text
  FROM sandbox_sessions sb
 WHERE sb.id=sqlc.arg(sandbox_id)::text::uuid AND sb.lease_token=sqlc.arg(lease_token)::text
   AND NOT EXISTS (SELECT 1 FROM sandbox_browser_challenges c
                    CROSS JOIN LATERAL (SELECT EXISTS (SELECT 1 FROM sandbox_desktop_runs r
                                         WHERE r.session_id=sb.id AND r.state='acting') AS acting) run
                    WHERE c.sandbox_id=sb.id
                      AND ((c.kind='browser_help' AND NOT run.acting) OR (c.kind='captcha' AND sqlc.arg(reason)::text='captcha'))
                      AND c.created_at > now() - make_interval(secs => CASE WHEN run.acting
                            THEN sqlc.arg(run_alert_sec)::integer ELSE sqlc.arg(interval_sec)::integer END));

-- name: RecordSandboxDesktopHelp :execrows
-- agentd asks a person to help a desktop session's agent (ADR-20261124075005
-- amendment 27 §1), under the session's lease and at most once per interval
-- per session. A hosted run (ADR-20261215080439 §5) asks each time: it waits
-- for a hand-back, so a new request follows one a person answered.
INSERT INTO sandbox_browser_challenges (account_id, sandbox_id, provider, page_origin, kind, reason)
SELECT sb.account_id, sb.id, 'desktop', sqlc.arg(page_origin)::text, 'desktop_help', sqlc.arg(reason)::text
  FROM sandbox_sessions sb
 WHERE sb.id=sqlc.arg(sandbox_id)::text::uuid AND sb.lease_token=sqlc.arg(lease_token)::text
   AND (EXISTS (SELECT 1 FROM sandbox_desktop_runs r WHERE r.session_id=sb.id AND r.state='acting')
     OR NOT EXISTS (SELECT 1 FROM sandbox_browser_challenges c
                     WHERE c.sandbox_id=sb.id AND c.kind='desktop_help'
                       AND c.created_at > now() - make_interval(secs => sqlc.arg(interval_sec)::integer)));

-- name: ClaimSandboxBrowserChallenges :many
-- meterd leases due challenge notifications.
UPDATE sandbox_browser_challenges c SET lease_until=now() + make_interval(secs => sqlc.arg(lease_sec)::integer)
 WHERE c.id IN (SELECT d.id FROM sandbox_browser_challenges d
                 WHERE d.state='pending' AND d.available_at <= now() AND (d.lease_until IS NULL OR d.lease_until < now())
                 ORDER BY d.available_at LIMIT sqlc.arg(max_rows)::integer FOR UPDATE SKIP LOCKED)
RETURNING c.id::text AS id, c.account_id::text AS account_id, c.sandbox_id::text AS sandbox_id, c.provider, c.page_origin, c.attempts, c.created_at,
  (c.channels_notified_at IS NOT NULL)::boolean AS channels_notified, c.channels_delivered, c.kind, COALESCE(c.reason, '')::text AS reason;

-- name: MarkSandboxBrowserChallengeChannelsNotified :exec
-- meterd sent the challenge to its channels; a retried email does not again.
UPDATE sandbox_browser_challenges SET channels_notified_at=now(), channels_delivered=sqlc.arg(delivered)::boolean
 WHERE id=sqlc.arg(id)::text::uuid AND channels_notified_at IS NULL;

-- name: SandboxBrowserChallengeChannelIDs :many
-- The channels an account binds to its CAPTCHA alerts (ADR-20261202083459 §3).
SELECT channel_id::text AS channel_id FROM sandbox_browser_challenge_channels
 WHERE account_id=sqlc.arg(account_id)::text::uuid ORDER BY created_at, channel_id;

-- name: ClearSandboxBrowserChallengeChannels :exec
DELETE FROM sandbox_browser_challenge_channels WHERE account_id=sqlc.arg(account_id)::text::uuid;

-- name: AddSandboxBrowserChallengeChannel :exec
-- apid binds a channel of the account's own; the foreign key refuses a
-- deleted one.
INSERT INTO sandbox_browser_challenge_channels (account_id, channel_id)
SELECT sqlc.arg(account_id)::text::uuid, nc.id FROM notification_channels nc
 WHERE nc.id=sqlc.arg(channel_id)::text::uuid AND nc.account_id=sqlc.arg(account_id)::text::uuid
ON CONFLICT DO NOTHING;

-- name: FinishSandboxBrowserChallenge :execrows
UPDATE sandbox_browser_challenges SET state=sqlc.arg(state)::text, finished_at=now(), lease_until=NULL,
  last_error=sqlc.narg(last_error)::text
 WHERE id=sqlc.arg(id)::text::uuid AND state='pending';

-- name: RetrySandboxBrowserChallenge :execrows
-- A failed delivery waits and is tried again, until max_attempts fail.
UPDATE sandbox_browser_challenges SET attempts=attempts + 1, lease_until=NULL, last_error=sqlc.arg(last_error)::text,
  available_at=now() + make_interval(secs => sqlc.arg(delay_sec)::integer),
  state=CASE WHEN attempts + 1 >= sqlc.arg(max_attempts)::integer THEN 'failed' ELSE 'pending' END,
  finished_at=CASE WHEN attempts + 1 >= sqlc.arg(max_attempts)::integer THEN now() ELSE NULL END
 WHERE id=sqlc.arg(id)::text::uuid AND state='pending';

-- name: CreateSandboxEgressProxy :one
-- apid registers an account's egress proxy (ADR-20261202083459 §1), within
-- the plan's count, in one statement under the account's lock.
INSERT INTO sandbox_egress_proxies (id, account_id, name, host, port, scheme, sealed_url, aup_accepted_by, aup_accepted_at, country)
VALUES (sqlc.arg(id)::text::uuid, sqlc.arg(account_id)::text::uuid, sqlc.arg(name)::text, sqlc.arg(host)::text,
  sqlc.arg(port)::integer, sqlc.arg(scheme)::text, sqlc.arg(sealed_url)::bytea, sqlc.arg(aup_accepted_by)::text::uuid, now(),
  sqlc.narg(country)::text)
RETURNING id::text AS id, name, host, port, scheme, aup_accepted_by::text AS aup_accepted_by, aup_accepted_at, created_at,
  coalesce(country, '')::text AS country;

-- name: CountSandboxEgressProxies :one
SELECT count(*)::bigint FROM sandbox_egress_proxies WHERE account_id=sqlc.arg(account_id)::text::uuid;

-- name: ListSandboxEgressProxies :many
SELECT id::text AS id, name, host, port, scheme, aup_accepted_by::text AS aup_accepted_by, aup_accepted_at, created_at,
  coalesce(country, '')::text AS country
  FROM sandbox_egress_proxies WHERE account_id=sqlc.arg(account_id)::text::uuid ORDER BY name;

-- name: SandboxEgressProxyIDByName :one
-- The proxy's id and the country it exits in (ADR-20261204171327 §2).
SELECT id::text AS id, coalesce(country, '')::text AS country FROM sandbox_egress_proxies
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND name=sqlc.arg(name)::text;

-- name: SandboxEgressProxyExists :one
-- Admission re-reads the proxy under the account's lock, which delete also
-- takes, so a session never names a proxy deleted after apid resolved it.
SELECT EXISTS (SELECT 1 FROM sandbox_egress_proxies
  WHERE id=sqlc.arg(id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid)::boolean AS present;

-- name: DeleteSandboxEgressProxy :execrows
-- A proxy that a session not yet ended names stays: deleting it would end
-- that session's egress at its next start.
DELETE FROM sandbox_egress_proxies ep
 WHERE ep.account_id=sqlc.arg(account_id)::text::uuid AND ep.name=sqlc.arg(name)::text
   AND NOT EXISTS (SELECT 1 FROM sandbox_sessions sb WHERE sb.egress_proxy_id=ep.id
                    AND sb.state NOT IN ('closed','failed','expired'));

-- name: SandboxEgressProxyInUse :one
SELECT EXISTS (SELECT 1 FROM sandbox_egress_proxies ep JOIN sandbox_sessions sb ON sb.egress_proxy_id=ep.id
  WHERE ep.account_id=sqlc.arg(account_id)::text::uuid AND ep.name=sqlc.arg(name)::text
    AND sb.state NOT IN ('closed','failed','expired'))::boolean AS in_use;

-- name: ReadSandboxPipelineContext :one
-- Only the owner of a live handoff can prepare a plan. Never accept a
-- submitted workflow snapshot as the execution authority.
SELECT r.definition_snapshot, COALESCE(p.plan,'null'::jsonb)::jsonb AS plan
FROM sandbox_workflow_stages s
JOIN workflow_runs r ON r.id=s.run_id AND r.app_id=s.app_id AND r.resume_count=s.generation
JOIN apps a ON a.id=s.app_id AND a.account_id=s.account_id
LEFT JOIN sandbox_pipeline_plans p ON p.run_id=r.id AND p.account_id=s.account_id AND p.app_id=s.app_id
WHERE s.event_name=sqlc.arg(event_name) AND s.account_id=sqlc.arg(account_id)::text::uuid
  AND r.platform_tenant_id IS NULL AND r.status IN ('pending','running','awaiting_event');

-- name: LockSandboxPipelinePlan :exec
-- First successful preparation wins for the lifetime of the run. In
-- particular, never update an existing plan when resuming a failed stage.
INSERT INTO sandbox_pipeline_plans (run_id,account_id,app_id,workflow_name,plan)
SELECT r.id,s.account_id,s.app_id,r.workflow_name,sqlc.arg(plan)::jsonb
FROM sandbox_workflow_stages s
JOIN workflow_runs r ON r.id=s.run_id AND r.app_id=s.app_id AND r.resume_count=s.generation
JOIN apps a ON a.id=s.app_id AND a.account_id=s.account_id
WHERE s.event_name=sqlc.arg(event_name) AND s.account_id=sqlc.arg(account_id)::text::uuid
  AND r.platform_tenant_id IS NULL AND r.status IN ('pending','running','awaiting_event')
ON CONFLICT (run_id) DO NOTHING;

-- name: LastSuccessfulSandboxPipelinePlan :one
-- A run with a skipped stage is not a baseline. Otherwise a sequence of
-- filtered updates could hide changes that never actually ran. A pull request's
-- run is not one either: its changes may never reach the branch.
SELECT p.plan FROM sandbox_pipeline_plans p
JOIN workflow_runs r ON r.id=p.run_id AND r.app_id=p.app_id
WHERE p.account_id=sqlc.arg(account_id)::text::uuid AND p.app_id=sqlc.arg(app_id)::text::uuid
  AND p.workflow_name=sqlc.arg(workflow_name) AND r.status='succeeded' AND COALESCE((p.plan #>> '{source,number}')::bigint,0)=0
  AND EXISTS (SELECT 1 FROM workflow_steps ws WHERE ws.run_id=r.id)
  AND NOT EXISTS (SELECT 1 FROM workflow_steps ws WHERE ws.run_id=r.id AND ws.status<>'succeeded')
ORDER BY r.finished_at DESC NULLS LAST,p.run_id DESC LIMIT 1;

-- name: RegisterSandboxPipelineDispatch :execrows
-- The fanout receipt proves event origin. Caller input, trigger declarations
-- and wall clock ordering cannot grant the ability to supersede another run.
INSERT INTO sandbox_pipeline_dispatch (run_id,branch_key,event_order,cancel_in_progress,ready_at)
SELECT r.id,sqlc.arg(branch_key)::text,e.outbox_id,sqlc.arg(cancel_in_progress)::boolean,
 clock_timestamp()+make_interval(secs=>sqlc.arg(debounce_seconds)::int)
FROM sandbox_pipeline_plans p JOIN workflow_runs r ON r.id=p.run_id AND r.app_id=p.app_id
JOIN workflow_event_receipts e ON e.run_id=r.id
WHERE p.run_id=sqlc.arg(run_id)::text::uuid AND p.account_id=sqlc.arg(account_id)::text::uuid
 AND r.resume_count=0 AND r.platform_tenant_id IS NULL AND r.operation_id IS NULL
 AND r.status IN ('pending','running','awaiting_event')
ORDER BY e.outbox_id DESC LIMIT 1
ON CONFLICT (run_id) DO NOTHING;

-- name: SupersedeSandboxPipelines :many
-- Branch keys include account, app, workflow, installation and canonical branch.
-- The largest event order wins even if workers prepare plans out of order.
WITH winner AS (
 SELECT d.run_id,d.event_order,d.branch_key,d.cancel_in_progress
 FROM sandbox_pipeline_dispatch d
 WHERE d.branch_key=sqlc.arg(branch_key)::text AND d.superseded_by IS NULL
 ORDER BY d.event_order DESC LIMIT 1
), losers AS (
 SELECT r.id,w.run_id AS successor
 FROM winner w JOIN sandbox_pipeline_dispatch d ON d.branch_key=w.branch_key AND d.event_order<w.event_order
 JOIN workflow_runs r ON r.id=d.run_id
 WHERE d.superseded_by IS NULL AND r.status IN ('pending','running','awaiting_event')
 AND r.resume_count=0 AND r.operation_id IS NULL AND r.platform_tenant_id IS NULL
 AND ((w.cancel_in_progress AND d.cancel_in_progress) OR (
    NOT EXISTS (SELECT 1 FROM sandbox_pipeline_attempts a WHERE a.run_id=r.id
     AND NOT EXISTS (SELECT 1 FROM sandbox_job_waiters q WHERE q.job_id=a.job_id))
    AND NOT EXISTS (SELECT 1 FROM sandbox_pipeline_reuse x WHERE x.run_id=r.id AND x.mode<>'executed')
    AND NOT EXISTS (SELECT 1 FROM sandbox_pipeline_retries y WHERE y.run_id=r.id)
 ))
 ORDER BY r.id FOR UPDATE OF r
), stopped AS (
 UPDATE workflow_runs r SET status='failed',cancelled_at=now(),finished_at=now(),updated_at=now(),
 last_error='sandbox pipeline superseded by '||l.successor::text
 FROM losers l WHERE r.id=l.id RETURNING r.id,l.successor,r.last_error
), marked AS (
 UPDATE sandbox_pipeline_dispatch d SET superseded_by=t.successor FROM stopped t WHERE d.run_id=t.id
), skipped AS (
 UPDATE workflow_steps ws SET status='skipped',error=t.last_error,finished_at=now(),next_retry_at=NULL
 FROM stopped t WHERE ws.run_id=t.id AND ws.status IN ('pending','running','awaiting_event')
), woken AS (
 UPDATE sandbox_workflow_stages s SET next_at=now() FROM stopped t WHERE s.run_id=t.id
 RETURNING s.run_id,s.step_name,s.generation
)
SELECT a.job_id::text AS job_id FROM woken w JOIN sandbox_pipeline_attempts a
 ON a.run_id=w.run_id AND a.step_name=w.step_name AND a.generation=w.generation
JOIN sandbox_jobs j ON j.id=a.job_id
WHERE a.usage IS NULL AND j.state NOT IN ('succeeded','failed','cancelled')
ORDER BY a.job_id;

-- name: HoldSandboxPipelineDispatch :execrows
UPDATE sandbox_workflow_stages s SET next_at=d.ready_at
FROM sandbox_pipeline_dispatch d
WHERE s.event_name=sqlc.arg(event_name)::text AND s.run_id=d.run_id AND s.generation=0
 AND d.ready_at>clock_timestamp() AND d.superseded_by IS NULL;

-- name: ScheduleSandboxInfrastructureRetry :execrows
-- Move a settled attempt into immutable history, free the active slot
-- and set the next wake in a single statement. Subscribers have no charge.
WITH target AS (
 SELECT s.* FROM sandbox_workflow_stages s
 WHERE s.event_name=sqlc.arg(event_name)::text AND s.account_id=sqlc.arg(account_id)::text::uuid
 AND NOT EXISTS (SELECT 1 FROM workflow_events e WHERE e.run_id=s.run_id AND e.event_name=s.event_name)
), prior AS (
 DELETE FROM sandbox_pipeline_attempts a USING target t
 WHERE a.run_id=t.run_id AND a.step_name=t.step_name AND a.generation=t.generation
 AND a.job_id=sqlc.arg(job_id)::text::uuid AND a.usage IS NOT NULL
 RETURNING a.usage
), receipt AS (
 DELETE FROM sandbox_pipeline_reuse x USING target t
 WHERE x.event_name=t.event_name AND x.job_id=sqlc.arg(job_id)::text::uuid
 RETURNING x.mode
), scheduled AS (
 INSERT INTO sandbox_pipeline_retries(event_name,attempt,run_id,generation,step_name,job_id,reason,retry_at,usage)
 SELECT t.event_name,sqlc.arg(attempt)::int,t.run_id,t.generation,t.step_name,sqlc.arg(job_id)::text::uuid,
  sqlc.arg(reason)::text,clock_timestamp()+make_interval(secs=>sqlc.arg(delay_seconds)::int),(SELECT usage FROM prior)
 FROM target t WHERE EXISTS (SELECT 1 FROM prior) OR EXISTS (SELECT 1 FROM receipt WHERE mode='joined')
 RETURNING event_name,retry_at
)
UPDATE sandbox_workflow_stages s SET next_at=w.retry_at FROM scheduled w WHERE s.event_name=w.event_name;

-- name: FindSandboxPipelineProducer :one
-- The account admission lock serializes selection with insertion and
-- cancellation. Only real executions can supply a result or extend a wait.
SELECT j.* FROM sandbox_pipeline_reuse x
JOIN sandbox_pipeline_plans p ON p.account_id=x.account_id AND p.app_id=x.app_id
JOIN sandbox_jobs j ON j.id=x.job_id AND j.account_id=x.account_id
WHERE p.run_id=sqlc.arg(run_id)::text::uuid AND x.account_id=sqlc.arg(account_id)::text::uuid
 AND x.fingerprint=sqlc.arg(fingerprint)::text AND x.mode='executed'
 AND j.expires_at>clock_timestamp() AND NOT j.cancel_requested
 AND (j.state NOT IN ('succeeded','failed','cancelled') OR
     (j.state='succeeded' AND j.updated_at>clock_timestamp()-make_interval(secs=>least(x.ttl_seconds,sqlc.arg(ttl_seconds)::int))))
ORDER BY x.created_at DESC LIMIT 1 FOR SHARE OF j;

-- name: RecordSandboxPipelineReceipt :execrows
INSERT INTO sandbox_pipeline_reuse
 (event_name,run_id,account_id,app_id,step_name,generation,job_id,mode,fingerprint,ttl_seconds,decision)
SELECT s.event_name,s.run_id,s.account_id,s.app_id,s.step_name,s.generation,sqlc.arg(job_id)::text::uuid,
 sqlc.arg(mode)::text,sqlc.arg(fingerprint)::text,sqlc.arg(ttl_seconds)::int,sqlc.arg(decision)::jsonb
FROM sandbox_workflow_stages s
WHERE s.event_name=sqlc.arg(event_name)::text AND s.account_id=sqlc.arg(account_id)::text::uuid;

-- name: SandboxPipelineReceiptJob :one
SELECT x.job_id::text AS job_id FROM sandbox_pipeline_reuse x
WHERE x.account_id=sqlc.arg(account_id)::text::uuid AND x.event_name=sqlc.arg(event_name)::text;

-- name: SandboxPipelineHasFollowers :one
SELECT EXISTS (
 SELECT 1 FROM sandbox_pipeline_reuse x
 JOIN sandbox_workflow_stages s ON s.event_name=x.event_name
 JOIN workflow_runs r ON r.id=s.run_id AND r.app_id=s.app_id AND r.resume_count=s.generation
 WHERE x.account_id=sqlc.arg(account_id)::text::uuid AND x.job_id=sqlc.arg(job_id)::text::uuid
  AND x.mode='joined' AND NOT x.delivered AND r.status IN ('pending','running','awaiting_event')
)::boolean AS waiting;

-- name: SandboxPipelineSharedInput :one
-- An earlier generation can supply a completed predecessor on resume,
-- but no other run can nominate a job as its predecessor.
SELECT EXISTS (
 SELECT 1 FROM sandbox_pipeline_reuse x
 JOIN sandbox_workflow_stages s ON s.run_id=x.run_id AND s.account_id=x.account_id
   AND s.app_id=x.app_id AND s.previous_job_id=x.job_id AND s.generation>=x.generation
 WHERE s.account_id=sqlc.arg(account_id)::text::uuid AND s.event_name=sqlc.arg(event_name)::text
  AND x.step_name=sqlc.arg(step_name)::text AND x.job_id=sqlc.arg(job_id)::text::uuid
  AND x.mode IN ('joined','reused') AND (x.delivered OR EXISTS
   (SELECT 1 FROM workflow_events e WHERE e.run_id=x.run_id AND e.event_name=x.event_name))
)::boolean AS allowed;

-- name: SandboxPipelineDailyUsage :one
-- One snapshot for both scopes. Use the database clock after acquiring
-- the admission lock, even if the transaction waited across midnight.
WITH today AS (SELECT (statement_timestamp() AT TIME ZONE 'UTC')::date AS day)
SELECT today.day::date AS usage_day, COALESCE(p.policy,'null'::jsonb)::jsonb AS app_policy,
 EXISTS (SELECT 1 FROM sandbox_pipeline_plans x WHERE x.run_id=NULLIF(sqlc.arg(run_id)::text,'')::uuid
   AND x.account_id=a.account_id AND x.app_id=a.id AND x.last_admitted_on=today.day)::boolean AS counted,
 u.app_runs,u.app_used,u.app_reserved,u.workflow_runs,u.workflow_used,u.workflow_reserved
FROM apps a CROSS JOIN today
LEFT JOIN sandbox_pipeline_app_policies p ON p.account_id=a.account_id AND p.app_id=a.id
CROSS JOIN LATERAL (
 SELECT COALESCE(sum(d.runs),0)::bigint AS app_runs,
   COALESCE(sum(d.used_mb_ms),0)::bigint AS app_used,
   COALESCE(sum(d.reserved_mb_ms),0)::bigint AS app_reserved,
   COALESCE(sum(d.runs) FILTER (WHERE d.workflow_name=sqlc.arg(workflow_name)::text),0)::bigint AS workflow_runs,
   COALESCE(sum(d.used_mb_ms) FILTER (WHERE d.workflow_name=sqlc.arg(workflow_name)::text),0)::bigint AS workflow_used,
   COALESCE(sum(d.reserved_mb_ms) FILTER (WHERE d.workflow_name=sqlc.arg(workflow_name)::text),0)::bigint AS workflow_reserved
 FROM sandbox_pipeline_daily_usage d WHERE d.account_id=a.account_id AND d.app_id=a.id AND d.usage_day=today.day
) u
WHERE a.account_id=sqlc.arg(account_id)::text::uuid AND a.id=sqlc.arg(app_id)::text::uuid AND a.status<>'deleted';

-- name: PutSandboxPipelineAppPolicy :execrows
INSERT INTO sandbox_pipeline_app_policies(account_id,app_id,policy)
SELECT a.account_id,a.id,sqlc.arg(policy)::jsonb FROM apps a
WHERE a.account_id=sqlc.arg(account_id)::text::uuid AND a.id=sqlc.arg(app_id)::text::uuid AND a.status<>'deleted'
ON CONFLICT (account_id,app_id) DO UPDATE SET policy=excluded.policy;

-- name: DeleteSandboxPipelineAppPolicy :exec
DELETE FROM sandbox_pipeline_app_policies
WHERE account_id=sqlc.arg(account_id)::text::uuid AND app_id=sqlc.arg(app_id)::text::uuid;

-- name: PruneSandboxPipelineDailyUsage :exec
DELETE FROM sandbox_pipeline_daily_usage WHERE ctid IN (
 SELECT ctid FROM sandbox_pipeline_daily_usage
 WHERE usage_day < (statement_timestamp() AT TIME ZONE 'UTC')::date
 ORDER BY usage_day LIMIT 500 FOR UPDATE SKIP LOCKED
);

-- name: StartSandboxPipelineAttempt :execrows
-- All admissions (including unconfigured workflows) contribute to the
-- app's totals, so changing a limit mid-day cannot reset usage.
WITH marked AS (
 UPDATE sandbox_pipeline_plans SET last_admitted_on=sqlc.arg(admitted_on)::date
 WHERE run_id=sqlc.arg(run_id)::text::uuid AND last_admitted_on IS DISTINCT FROM sqlc.arg(admitted_on)::date
 RETURNING run_id
), attempt AS (
 INSERT INTO sandbox_pipeline_attempts (run_id,generation,step_name,job_id,admitted_on,reserved_mb_ms)
 VALUES (sqlc.arg(run_id)::text::uuid,sqlc.arg(generation)::int,sqlc.arg(step_name)::text,sqlc.arg(job_id)::text::uuid,
    sqlc.arg(admitted_on)::date,sqlc.arg(reservation)::bigint)
 RETURNING run_id,admitted_on,reserved_mb_ms
)
INSERT INTO sandbox_pipeline_daily_usage AS d(account_id,app_id,usage_day,workflow_name,runs,reserved_mb_ms)
SELECT p.account_id,p.app_id,a.admitted_on,p.workflow_name,(SELECT count(*) FROM marked),a.reserved_mb_ms
FROM attempt a JOIN sandbox_pipeline_plans p ON p.run_id=a.run_id
WHERE p.account_id=sqlc.arg(account_id)::text::uuid
ON CONFLICT (account_id,app_id,usage_day,workflow_name)
DO UPDATE SET runs=d.runs+excluded.runs,reserved_mb_ms=d.reserved_mb_ms+excluded.reserved_mb_ms;

-- name: SettleSandboxPipelineAttempt :exec
-- Terminal delivery can repeat after a lost acknowledgement. Never replace
-- a charge, including when a workflow is resumed and its step name repeats.
WITH settled AS (
UPDATE sandbox_pipeline_attempts a SET usage=sqlc.arg(usage)::jsonb
FROM sandbox_pipeline_plans p
WHERE p.account_id=sqlc.arg(account_id)::text::uuid AND a.run_id=p.run_id
 AND a.run_id=sqlc.arg(run_id)::text::uuid AND a.job_id=sqlc.arg(job_id)::text::uuid
 AND a.usage IS NULL
RETURNING p.account_id,p.app_id,p.workflow_name,a.admitted_on,a.reserved_mb_ms
)
UPDATE sandbox_pipeline_daily_usage d SET reserved_mb_ms=d.reserved_mb_ms-s.reserved_mb_ms,
 used_mb_ms=d.used_mb_ms+CASE WHEN sqlc.arg(missing)::boolean THEN s.reserved_mb_ms
   ELSE least(s.reserved_mb_ms,greatest(0,sqlc.arg(compute)::bigint)) END
FROM settled s WHERE d.account_id=s.account_id AND d.app_id=s.app_id AND d.usage_day=s.admitted_on
 AND d.workflow_name=s.workflow_name;

-- name: SandboxPipelineReports :many
-- Zero history for locked admission. Read only compact measurements and
-- the public check, never job logs, outputs, or private template settings.
WITH target AS (
 SELECT p.* FROM sandbox_pipeline_plans p
 JOIN apps app ON app.id=p.app_id AND app.account_id=p.account_id
 WHERE p.account_id=sqlc.arg(account_id)::text::uuid AND p.run_id=sqlc.arg(run_id)::text::uuid
), reports AS (
 SELECT p.run_id,p.app_id,p.workflow_name,r.status,p.plan,p.created_at,r.finished_at,(p.run_id=t.run_id) AS is_target
 FROM target t JOIN sandbox_pipeline_plans p
 ON p.account_id=t.account_id AND p.app_id=t.app_id AND p.workflow_name=t.workflow_name
 JOIN workflow_runs r ON r.id=p.run_id AND r.app_id=p.app_id AND r.platform_tenant_id IS NULL
 WHERE p.run_id=t.run_id OR p.run_id=NULLIF(sqlc.arg(baseline_id)::text,'')::uuid
  OR (sqlc.arg(baseline_id)::text='' AND sqlc.arg(history_limit)::int > 0 AND p.created_at<t.created_at
  AND r.status='succeeded' AND r.finished_at<=t.created_at AND COALESCE((p.plan #>> '{source,number}')::bigint,0)=0)
 ORDER BY is_target DESC, r.finished_at DESC,p.created_at DESC,p.run_id DESC LIMIT (1+sqlc.arg(history_limit)::int)
)
SELECT b.run_id::text AS run_id,b.app_id::text AS app_id,b.workflow_name,b.status,
 COALESCE((SELECT w.output->'regression_gate' FROM workflow_steps w WHERE w.run_id=b.run_id
   AND b.plan->'check' ? 'regression_gate' AND w.output->'regression_gate' IS NOT NULL
   AND (w.status='skipped' OR (w.status IN ('succeeded','failed') AND w.step_name=b.plan #>> '{check,stages,-1,name}'))
   LIMIT 1),'null'::jsonb)::jsonb AS gate_result,
 COALESCE((SELECT jsonb_build_object('stage',w.step_name,'since',w.capacity_since,'rechecks',w.capacity_rechecks,
   'reason',w.capacity_reason,'next_check_at',w.next_at)
   FROM sandbox_workflow_stages w JOIN workflow_runs r ON r.id=w.run_id AND r.resume_count=w.generation
   WHERE w.run_id=b.run_id AND w.capacity_since IS NOT NULL AND r.status IN ('pending','running','awaiting_event')
   ORDER BY w.capacity_since LIMIT 1),'null'::jsonb)::jsonb AS capacity_wait,
 COALESCE(d.superseded_by::text,'')::text AS superseded_by,d.ready_at AS debounce_until,
 COALESCE((SELECT jsonb_agg(jsonb_build_object('name',y.step_name,'attempt',y.attempt,'reason',y.reason,
  'job_id',y.job_id,'retry_at',y.retry_at,'usage',y.usage) ORDER BY y.generation,y.attempt)
  FROM sandbox_pipeline_retries y WHERE y.run_id=b.run_id),'[]')::jsonb AS retries,
 (b.plan->'check')::jsonb AS estimate,COALESCE(b.plan->>'signature','')::text AS signature,
 COALESCE((SELECT jsonb_object_agg(w.step_name,w.status) FROM workflow_steps w WHERE w.run_id=b.run_id),'{}')::jsonb AS statuses,
 COALESCE((SELECT jsonb_agg(jsonb_build_object('name',x.step_name,'id',x.receipt_id,'mode',x.mode,
  'source_job_id',x.job_id,'delivered',x.delivered) ORDER BY x.generation,x.step_name)
  FROM sandbox_pipeline_reuse x WHERE x.run_id=b.run_id),'[]')::jsonb AS receipts,
 COALESCE((SELECT jsonb_agg(jsonb_build_object('name',a.step_name,'job_id',a.job_id,'usage',a.usage)
  ORDER BY a.generation,a.step_name) FROM sandbox_pipeline_attempts a WHERE a.run_id=b.run_id),'[]')::jsonb AS attempts
FROM reports b LEFT JOIN sandbox_pipeline_dispatch d ON d.run_id=b.run_id
ORDER BY b.is_target DESC,b.finished_at DESC,b.created_at DESC,b.run_id DESC;

-- name: SandboxPipelineGateHistory :many
-- Choose terminal targets by plan time. A baseline may be older than the
-- requested window. A recorded verdict pins its baseline even after expiry.
WITH anchor AS (
 SELECT p.account_id,p.app_id,p.workflow_name,p.run_id,p.created_at
 FROM sandbox_pipeline_plans p JOIN apps a ON a.id=p.app_id AND a.account_id=p.account_id
 JOIN workflow_runs r ON r.id=p.run_id AND r.app_id=p.app_id AND r.platform_tenant_id IS NULL
 WHERE p.account_id=sqlc.arg(account_id)::text::uuid AND p.run_id=sqlc.arg(run_id)::text::uuid
), targets AS (
 SELECT p.account_id,p.app_id,p.workflow_name,p.run_id,p.created_at,
   (SELECT w.output->'regression_gate' FROM workflow_steps w WHERE w.run_id=p.run_id
    AND p.plan->'check' ? 'regression_gate' AND w.step_name=p.plan #>> '{check,stages,-1,name}'
    AND w.status IN ('succeeded','failed') LIMIT 1) AS gate
 FROM anchor a JOIN sandbox_pipeline_plans p
 ON p.account_id=a.account_id AND p.app_id=a.app_id AND p.workflow_name=a.workflow_name
 JOIN workflow_runs r ON r.id=p.run_id AND r.app_id=p.app_id AND r.platform_tenant_id IS NULL
 WHERE (p.created_at,p.run_id)<=(a.created_at,a.run_id) AND r.status IN ('succeeded','failed','dead')
 ORDER BY p.created_at DESC,p.run_id DESC LIMIT sqlc.arg(page_size)::int
), pairs AS (
 SELECT t.run_id,t.gate,(
   SELECT p.run_id FROM sandbox_pipeline_plans p
   JOIN workflow_runs r ON r.id=p.run_id AND r.app_id=p.app_id AND r.platform_tenant_id IS NULL
   WHERE p.account_id=t.account_id AND p.app_id=t.app_id AND p.workflow_name=t.workflow_name
   AND p.created_at<t.created_at AND r.status='succeeded' AND r.finished_at<=t.created_at AND COALESCE((p.plan #>> '{source,number}')::bigint,0)=0
   AND coalesce(t.gate->>'reason','')<>'no_baseline'
   AND (t.gate->>'baseline_run_id' IS NULL OR p.run_id::text=t.gate->>'baseline_run_id')
   ORDER BY r.finished_at DESC,p.created_at DESC,p.run_id DESC LIMIT 1
 ) AS baseline_id FROM targets t
), ids AS (
 -- Include the anchor so an empty history is distinct from an unknown run.
 SELECT run_id FROM anchor UNION SELECT run_id FROM pairs UNION SELECT baseline_id FROM pairs
)
SELECT p.run_id::text AS run_id,p.workflow_name,r.status,(r.cancelled_at IS NOT NULL)::boolean AS cancelled,
 (t.run_id IS NOT NULL)::boolean AS sampled,coalesce(t.baseline_id::text,'')::text AS baseline_id,
 coalesce(t.gate,'null'::jsonb)::jsonb AS gate_result,coalesce(p.plan->>'signature','')::text AS signature,
 coalesce(p.plan #> '{check,stages}','[]')::jsonb AS stages,
 coalesce((SELECT jsonb_object_agg(w.step_name,w.status) FROM workflow_steps w WHERE w.run_id=p.run_id),'{}')::jsonb AS statuses,
 coalesce((SELECT jsonb_agg(jsonb_build_object('name',x.step_name,'mode',x.mode))
   FROM sandbox_pipeline_reuse x WHERE x.run_id=p.run_id),'[]')::jsonb AS receipts,
 coalesce((SELECT jsonb_agg(jsonb_build_object('name',y.step_name))
   FROM sandbox_pipeline_retries y WHERE y.run_id=p.run_id),'[]')::jsonb AS retries,
 coalesce((SELECT jsonb_agg(jsonb_build_object('name',j.step_name,'usage',j.usage))
   FROM sandbox_pipeline_attempts j WHERE j.run_id=p.run_id),'[]')::jsonb AS attempts
FROM ids i JOIN sandbox_pipeline_plans p ON p.run_id=i.run_id
JOIN workflow_runs r ON r.id=p.run_id LEFT JOIN pairs t ON t.run_id=p.run_id
ORDER BY p.created_at DESC,p.run_id DESC;

-- name: SandboxPipelineArchiveAllowance :one
-- Job archives have deterministic snapshot IDs. Only the active report
-- checkpoint consumes this allowance. Dependency caches have their own cap.
SELECT (j.request->>'pipeline_artifact_bytes')::bigint AS allowance,
 COALESCE((SELECT sum((a->'archive'->>'bytes')::bigint)
           FROM jsonb_array_elements(j.progress->'artifacts') a),0)::bigint AS consumed
FROM sandbox_jobs j
WHERE j.account_id=sqlc.arg(account_id)::text::uuid AND j.sandbox_id=sqlc.arg(sandbox_id)::text::uuid
 AND j.request ? 'pipeline_artifact_bytes' AND NOT (j.progress ? 'cache_attempt')
 AND j.progress->>'archive_attempt_snapshot_id'=sqlc.arg(snapshot_id)::text;

-- name: EnqueueSandboxWorkflowStage :execrows
-- Admission is distinct from parking. Redelivery before the step parks
-- must not resurrect a handoff whose result is already in the journal.
INSERT INTO sandbox_workflow_stages
 (event_name,run_id,account_id,app_id,step_name,generation,definition,revision,previous_job_id)
SELECT sqlc.arg(event_name)::text,r.id,a.account_id,a.id,sqlc.arg(step_name)::text,r.resume_count,
       sqlc.arg(definition)::text,sqlc.arg(revision)::int, NULLIF(sqlc.arg(previous_job_id)::text,'')::uuid
FROM workflow_runs r JOIN apps a ON a.id=r.app_id
WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.app_id=sqlc.arg(app_id)::text::uuid
  AND r.resume_count=sqlc.arg(generation)::int AND r.platform_tenant_id IS NULL
  AND r.status IN ('pending','running','awaiting_event')
  AND NOT EXISTS (SELECT 1 FROM workflow_events e WHERE e.run_id=r.id AND e.event_name=sqlc.arg(event_name)::text)
ON CONFLICT (event_name) DO NOTHING;

-- name: SandboxPipelineQueueLoad :one
SELECT ((SELECT count(*) FROM agent_runs r WHERE r.account_id=sqlc.arg(account_id)::text::uuid AND r.state='queued')
       +(SELECT count(*) FROM sandbox_sessions sb WHERE sb.account_id=sqlc.arg(account_id)::text::uuid AND sb.state='queued'))::int AS queued,
       (SELECT count(*) FROM sandbox_job_waiters w WHERE w.account_id=sqlc.arg(account_id)::text::uuid)::int AS held;

-- name: SandboxPipelineQueueHistory :one
-- Only for explicit capacity reads. Bound the history scan even when
-- a new account has no closed sessions. Do not sample unplaced sessions.
WITH recent AS (
 SELECT closed_at,created_at,node_id,kind FROM sandbox_sessions
 WHERE account_id=sqlc.arg(account_id)::text::uuid
 ORDER BY created_at DESC,id DESC LIMIT sqlc.arg(sample_size)::int
)
SELECT count(*)::int AS samples,
       coalesce(ceil(percentile_disc(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM closed_at-created_at))),0)::bigint AS median_seconds,
       (SELECT count(*) FROM sandbox_workflow_stages s JOIN workflow_runs r ON r.id=s.run_id AND r.resume_count=s.generation
        WHERE s.account_id=sqlc.arg(account_id)::text::uuid AND s.capacity_since IS NOT NULL
        AND r.status IN ('pending','running','awaiting_event'))::int AS waiting
FROM recent WHERE kind='ephemeral' AND node_id IS NOT NULL AND closed_at>created_at;

-- name: SetSandboxPipelineCapacityWait :execrows
-- A wait owns only the existing workflow handoff. It consumes no job,
-- retry, session, or budget reservation and never resets the workflow timeout.
UPDATE sandbox_workflow_stages SET
 capacity_since=CASE WHEN sqlc.arg(reason)::text<>'' THEN coalesce(capacity_since,clock_timestamp()) END,
 capacity_rechecks=CASE WHEN sqlc.arg(reason)::text<>'' THEN capacity_rechecks+1 ELSE 0 END,
 capacity_reason=nullif(sqlc.arg(reason)::text,''),
 next_at=CASE WHEN sqlc.arg(reason)::text='' THEN now() ELSE clock_timestamp()+make_interval(secs=>
   least(sqlc.arg(max_seconds)::int,sqlc.arg(base_seconds)::int*(1 << least(capacity_rechecks,10)))) END
WHERE event_name=sqlc.arg(event_name)::text AND account_id=sqlc.arg(account_id)::text::uuid;

-- name: RecordSandboxSessionTurn :exec
INSERT INTO sandbox_dispatch_turns(account_id,session_at) VALUES (sqlc.arg(account_id)::text::uuid,clock_timestamp())
ON CONFLICT (account_id) DO UPDATE SET session_at=excluded.session_at;

-- name: ClaimSandboxWorkflowStage :one
-- Only wake apid for admission, terminal delivery, or cancellation. A
-- resumed run must wait for the old generation's job to finish teardown.
WITH candidate AS (
 SELECT s.event_name,s.account_id,(r.id IS NULL OR a.id IS NULL OR e.id IS NOT NULL)::boolean AS stopped,
        COALESCE(x.job_id::text,j.id::text,'')::text AS job_id,
        COALESCE(x.mode,'')::text AS receipt_mode, COALESCE(x.receipt_id::text,'')::text AS receipt_id,
        COALESCE(x.decision,'null'::jsonb)::jsonb AS decision,
        COALESCE(y.attempt,0)::int AS infrastructure_retry,
        EXISTS (SELECT 1 FROM sandbox_pipeline_plans p WHERE p.run_id=s.run_id AND p.account_id=s.account_id
             AND p.plan->'check' ? 'regression_gate' AND p.plan #>> '{check,stages,-1,name}'=s.step_name)::boolean AS evaluate_gate
 FROM sandbox_workflow_stages s
 LEFT JOIN sandbox_dispatch_turns turns ON turns.account_id=s.account_id
 LEFT JOIN workflow_runs r ON r.id=s.run_id AND r.app_id=s.app_id AND r.resume_count=s.generation
    AND r.status IN ('pending','running','awaiting_event') AND r.platform_tenant_id IS NULL
 LEFT JOIN apps a ON a.id=s.app_id AND a.account_id=s.account_id
 -- The event may have committed before apid lost its acknowledgement.
 -- A rejected admission has no job, so do not try it again in that case.
 LEFT JOIN workflow_events e ON e.run_id=s.run_id AND e.event_name=s.event_name
 LEFT JOIN sandbox_pipeline_reuse x ON x.event_name=s.event_name AND x.account_id=s.account_id
 LEFT JOIN sandbox_jobs source ON source.id=x.job_id AND source.account_id=s.account_id
 LEFT JOIN LATERAL (SELECT z.attempt FROM sandbox_pipeline_retries z WHERE z.event_name=s.event_name ORDER BY z.attempt DESC LIMIT 1) y ON true
 LEFT JOIN sandbox_jobs j ON j.account_id=s.account_id AND j.idempotency_key=('workflow sandbox '||s.event_name||COALESCE(' retry '||y.attempt::text,''))
 WHERE s.next_at<=now() AND (
    r.id IS NULL OR a.id IS NULL OR COALESCE(source.state,j.state) IN ('succeeded','failed','cancelled') OR
    (j.id IS NULL AND source.id IS NULL AND NOT EXISTS (SELECT 1 FROM sandbox_workflow_stages old
       WHERE old.run_id=s.run_id AND old.generation<s.generation)))
 ORDER BY (r.id IS NULL OR a.id IS NULL OR e.id IS NOT NULL OR source.id IS NOT NULL OR j.id IS NOT NULL) DESC,
          turns.stage_at NULLS FIRST,s.next_at,s.event_name LIMIT 1 FOR UPDATE OF s SKIP LOCKED
), rotated AS (
 INSERT INTO sandbox_dispatch_turns(account_id,stage_at) SELECT account_id,clock_timestamp() FROM candidate
 ON CONFLICT (account_id) DO UPDATE SET stage_at=excluded.stage_at
)
UPDATE sandbox_workflow_stages s SET next_at=clock_timestamp()+make_interval(secs=>sqlc.arg(lease_seconds)::int)
FROM candidate c WHERE s.event_name=c.event_name
RETURNING s.*,c.job_id,c.stopped,c.receipt_mode,c.receipt_id,c.decision,c.infrastructure_retry,c.evaluate_gate;

-- name: CheckSandboxWorkflowStage :one
-- Fence a stale claim against cancellation, resume and account changes
-- in the transaction which creates the session and job.
-- Reset the handoff deadline in this transaction too. The claim query
-- ignores a running job but can deliver a short job as soon as it closes.
UPDATE sandbox_workflow_stages s SET next_at=now()
WHERE s.event_name=sqlc.arg(event_name) AND s.account_id=sqlc.arg(account_id)::text::uuid
 AND NOT EXISTS (SELECT 1 FROM sandbox_pipeline_dispatch d WHERE d.run_id=s.run_id AND s.generation=0
   AND (d.superseded_by IS NOT NULL OR d.ready_at>clock_timestamp()))
 AND sqlc.arg(infrastructure_retry)::int=COALESCE((SELECT max(z.attempt) FROM sandbox_pipeline_retries z WHERE z.event_name=s.event_name),0)
 AND NOT EXISTS (SELECT 1 FROM sandbox_pipeline_retries z WHERE z.event_name=s.event_name AND z.retry_at>clock_timestamp())
 AND EXISTS (
  SELECT 1 FROM workflow_runs r JOIN apps a ON a.id=r.app_id
  WHERE r.id=s.run_id AND r.app_id=s.app_id AND r.resume_count=s.generation
   AND a.account_id=s.account_id AND r.platform_tenant_id IS NULL
   AND r.status IN ('pending','running','awaiting_event')
  FOR SHARE OF r,a
 )
RETURNING (s.capacity_since IS NOT NULL)::boolean AS was_waiting;

-- name: FinishSandboxWorkflowStage :exec
WITH closed AS (
 DELETE FROM sandbox_workflow_stages s WHERE s.event_name=sqlc.arg(event_name) AND s.account_id=sqlc.arg(account_id)::text::uuid
 RETURNING s.event_name,s.run_id
)
UPDATE sandbox_pipeline_reuse x SET delivered=true
FROM closed c WHERE x.event_name=c.event_name
 AND EXISTS (SELECT 1 FROM workflow_events e WHERE e.run_id=c.run_id AND e.event_name=c.event_name);

-- name: GetSandboxJobDefinition :one
-- Let Postgres push the selector into each index scan. Metadata lookups
-- only need revision numbers, not a copy of every saved plan.
WITH revisions AS NOT MATERIALIZED (
 SELECT d.name, d.revision, d.spec, d.created_at, false AS draft
 FROM sandbox_job_definitions d
 WHERE d.account_id = sqlc.arg(account_id)::text::uuid AND d.name = sqlc.arg(name)
 UNION ALL
 SELECT s.name, s.revision, s.spec, s.created_at, true AS draft
 FROM sandbox_job_definition_drafts s
 WHERE s.account_id = sqlc.arg(account_id)::text::uuid AND s.name = sqlc.arg(name)
)
SELECT r.name, r.revision, r.spec, r.created_at, r.draft,
       (SELECT max(v.revision) FROM revisions v)::int AS latest_revision,
       COALESCE((SELECT max(v.revision) FROM revisions v WHERE NOT v.draft AND v.revision < r.revision),0)::int AS previous_active_revision
FROM revisions r
WHERE (sqlc.arg(revision)::int = 0 AND NOT r.draft) OR r.revision = sqlc.arg(revision)
ORDER BY r.revision DESC LIMIT 1;

-- name: ListSandboxJobDefinitions :many
WITH active AS (
 SELECT d.name, max(d.revision)::int AS revision FROM sandbox_job_definitions d
 WHERE d.account_id = sqlc.arg(account_id)::text::uuid GROUP BY d.name
)
SELECT a.name, a.revision, false AS draft FROM active a
UNION ALL
SELECT s.name, s.revision, true AS draft FROM sandbox_job_definition_drafts s
JOIN active a ON a.name=s.name AND s.revision>a.revision
WHERE s.account_id=sqlc.arg(account_id)::text::uuid
ORDER BY name,revision;

-- name: CountSandboxJobDefinitionNames :one
SELECT count(DISTINCT name)::int AS names FROM sandbox_job_definitions
WHERE account_id=sqlc.arg(account_id)::text::uuid;

-- name: RecordSandboxJobPublication :exec
INSERT INTO sandbox_job_definition_publications
    (account_id, name, revision, method, published_by, protection, gate)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(name), sqlc.arg(revision),
        sqlc.arg(method), sqlc.arg(published_by), sqlc.arg(protection), sqlc.narg(gate));

-- name: SandboxJobDefinitionHistory :many
-- Published revisions are append-only. Lag over all older publications
-- preserves the correct predecessor across pages and skipped drafts.
SELECT d.revision,
       COALESCE(lag(d.revision) OVER (ORDER BY d.revision), 0)::int AS previous_active_revision,
       COALESCE((d.spec->>'_restored_from_revision')::int, 0)::int AS restored_from_revision,
       COALESCE(p.method, 'legacy')::text AS method,
       p.published_at, COALESCE(p.published_by, '')::text AS published_by,
       p.protection, p.gate
FROM sandbox_job_definitions d
LEFT JOIN sandbox_job_definition_publications p
    ON p.account_id = d.account_id AND p.name = d.name AND p.revision = d.revision
WHERE d.account_id = sqlc.arg(account_id)::text::uuid AND d.name = sqlc.arg(name)
  AND (sqlc.arg(before_revision)::int = 0 OR d.revision < sqlc.arg(before_revision)::int)
ORDER BY d.revision DESC
LIMIT sqlc.arg(max_rows)::int;

-- name: GetSandboxJobDefinitionProtection :one
SELECT COALESCE(p.version::text,'')::text AS version, COALESCE(p.policy,'{}'::jsonb)::jsonb AS policy
FROM sandbox_job_definitions d
LEFT JOIN sandbox_job_definition_protections p ON p.account_id=d.account_id AND p.name=d.name
WHERE d.account_id=sqlc.arg(account_id)::text::uuid AND d.name=sqlc.arg(name)
LIMIT 1;

-- name: SandboxJobDefinitionInUse :one
-- A definition is in use while an unfinished job runs it, a pull request
-- trigger names it, or a stored workflow of the account (draft or published,
-- at any depth) names it.
SELECT (EXISTS (
    SELECT 1 FROM sandbox_jobs j
    WHERE j.account_id=sqlc.arg(account_id)::text::uuid AND j.request->'definition'->>'name'=sqlc.arg(name)::text
      AND j.state NOT IN ('succeeded','failed','cancelled')
) OR EXISTS (
    SELECT 1 FROM sandbox_job_pull_request_triggers t
    WHERE t.account_id=sqlc.arg(account_id)::text::uuid AND t.name=sqlc.arg(name)::text
) OR EXISTS (
    SELECT 1 FROM stored_workflows w JOIN apps a ON a.id=w.app_id
    WHERE a.account_id=sqlc.arg(account_id)::text::uuid
      AND (jsonb_path_exists(w.draft, '$.**.sandbox.definition ? (@ == $name)', jsonb_build_object('name', sqlc.arg(name)::text))
        OR jsonb_path_exists(COALESCE(w.published,'{}'::jsonb), '$.**.sandbox.definition ? (@ == $name)', jsonb_build_object('name', sqlc.arg(name)::text)))
))::boolean AS in_use;

-- name: DeleteSandboxJobDefinition :execrows
-- Publications cascade from their revisions; drafts are separate rows.
WITH drafts AS (
    DELETE FROM sandbox_job_definition_drafts
    WHERE account_id=sqlc.arg(account_id)::text::uuid AND name=sqlc.arg(name)::text
)
DELETE FROM sandbox_job_definitions
WHERE account_id=sqlc.arg(account_id)::text::uuid AND name=sqlc.arg(name)::text;

-- name: PutSandboxJobDefinitionProtection :exec
INSERT INTO sandbox_job_definition_protections (account_id,name,policy)
VALUES (sqlc.arg(account_id)::text::uuid,sqlc.arg(name),sqlc.arg(policy))
ON CONFLICT (account_id,name) DO UPDATE SET policy=excluded.policy, version=gen_random_uuid()
WHERE sandbox_job_definition_protections.policy IS DISTINCT FROM excluded.policy;

-- name: DeleteSandboxJobDefinitionProtection :exec
DELETE FROM sandbox_job_definition_protections
WHERE account_id=sqlc.arg(account_id)::text::uuid AND name=sqlc.arg(name);

-- name: GetSandboxJobTrigger :one
-- No row means no such definition. An empty repository means no trigger.
SELECT COALESCE(t.repository,'')::text AS repository, COALESCE(t.installation_id,0)::bigint AS installation_id,
       COALESCE(t.repository_id,0)::bigint AS repository_id, COALESCE(t.base_branches,'{}')::text[] AS base_branches,
       COALESCE(t.push_branches,'{}')::text[] AS push_branches, COALESCE(t.skip_pull_requests,false)::boolean AS skip_pull_requests,
       COALESCE(t.schedule_cron,'')::text AS schedule_cron, COALESCE(t.schedule_timezone,'')::text AS schedule_timezone,
       COALESCE(t.schedule_branch,'')::text AS schedule_branch, t.schedule_next_at, COALESCE(t.schedule_error,'')::text AS schedule_error,
       COALESCE(t.matrix,'{}'::jsonb)::jsonb AS matrix, COALESCE(t.workflow,'')::text AS workflow, COALESCE(t.changes,'{}'::jsonb)::jsonb AS changes,
       COALESCE(t.merge_result,false)::boolean AS merge_result, COALESCE(t.skip_failure_email,false)::boolean AS skip_failure_email,
       COALESCE(t.allow_secrets,false)::boolean AS allow_secrets
FROM sandbox_job_definitions d
LEFT JOIN sandbox_job_pull_request_triggers t ON t.account_id=d.account_id AND t.name=d.name
WHERE d.account_id=sqlc.arg(account_id)::text::uuid AND d.name=sqlc.arg(name)
LIMIT 1;

-- name: CountSandboxJobTriggers :one
SELECT count(*)::int AS triggers FROM sandbox_job_pull_request_triggers
WHERE account_id=sqlc.arg(account_id)::text::uuid;

-- name: PutSandboxJobTrigger :exec
INSERT INTO sandbox_job_pull_request_triggers (account_id,name,repository,repository_id,installation_id,base_branches,push_branches,skip_pull_requests,
    schedule_cron,schedule_timezone,schedule_branch,schedule_next_at,schedule_try_at,matrix,workflow,changes,merge_result,skip_failure_email,allow_secrets)
VALUES (sqlc.arg(account_id)::text::uuid,sqlc.arg(name),sqlc.arg(repository),sqlc.arg(repository_id),sqlc.arg(installation_id),sqlc.arg(base_branches)::text[],
        sqlc.arg(push_branches)::text[],sqlc.arg(skip_pull_requests),
        sqlc.arg(schedule_cron),sqlc.arg(schedule_timezone),sqlc.arg(schedule_branch),sqlc.narg(schedule_next_at)::timestamptz,sqlc.narg(schedule_next_at)::timestamptz,
        sqlc.arg(matrix)::jsonb,sqlc.arg(workflow),sqlc.arg(changes)::jsonb,sqlc.arg(merge_result),sqlc.arg(skip_failure_email),sqlc.arg(allow_secrets))
ON CONFLICT (account_id,name) DO UPDATE SET repository=excluded.repository, repository_id=excluded.repository_id,
    installation_id=excluded.installation_id, base_branches=excluded.base_branches,
    push_branches=excluded.push_branches, skip_pull_requests=excluded.skip_pull_requests,
    schedule_cron=excluded.schedule_cron, schedule_timezone=excluded.schedule_timezone, schedule_branch=excluded.schedule_branch,
    schedule_next_at=excluded.schedule_next_at, schedule_try_at=excluded.schedule_try_at, schedule_error='',
    matrix=excluded.matrix, workflow=excluded.workflow, changes=excluded.changes,
    merge_result=excluded.merge_result, skip_failure_email=excluded.skip_failure_email, allow_secrets=excluded.allow_secrets, updated_at=now();

-- name: DeleteSandboxJobTrigger :execrows
DELETE FROM sandbox_job_pull_request_triggers
WHERE account_id=sqlc.arg(account_id)::text::uuid AND name=sqlc.arg(name);

-- name: ClaimSandboxJobSchedule :one
-- Leases the slot that has waited longest. The slot itself moves only when its
-- run is recorded or skipped, so a worker that dies loses nothing.
WITH due AS (
 SELECT account_id, name FROM sandbox_job_pull_request_triggers
 WHERE schedule_try_at<=now() ORDER BY schedule_try_at LIMIT 1 FOR UPDATE SKIP LOCKED
)
UPDATE sandbox_job_pull_request_triggers t SET schedule_try_at=now()+make_interval(secs=>sqlc.arg(claim_seconds)::int)
FROM due WHERE t.account_id=due.account_id AND t.name=due.name
RETURNING t.account_id::text AS account_id, t.name, t.repository, t.repository_id, t.installation_id, t.schedule_cron, t.schedule_timezone,
    t.schedule_branch, t.schedule_next_at, t.schedule_error, EXTRACT(EPOCH FROM now()-t.schedule_next_at)::bigint AS late_seconds;

-- name: AdvanceSandboxJobSchedule :execrows
-- Matching the slot and its source keeps a second worker, or one that read a
-- trigger before it was replaced, from starting it again.
UPDATE sandbox_job_pull_request_triggers
SET schedule_next_at=sqlc.arg(next_at)::timestamptz, schedule_try_at=sqlc.arg(next_at)::timestamptz, schedule_error=sqlc.arg(error)
WHERE account_id=sqlc.arg(account_id)::text::uuid AND name=sqlc.arg(name) AND schedule_next_at=sqlc.arg(due_at)::timestamptz
  AND schedule_branch=sqlc.arg(branch)::text AND repository_id=sqlc.arg(repository_id);

-- name: DelaySandboxJobSchedule :exec
UPDATE sandbox_job_pull_request_triggers
SET schedule_try_at=now()+make_interval(secs=>sqlc.arg(delay_seconds)::int), schedule_error=sqlc.arg(error)
WHERE account_id=sqlc.arg(account_id)::text::uuid AND name=sqlc.arg(name) AND schedule_next_at=sqlc.arg(due_at)::timestamptz;

-- name: RecheckSandboxJobPullRequestRuns :exec
-- Every event of a pull request makes its live runs read it again. A push only
-- matters to a run of the same commit that is being stopped: it starts over.
UPDATE sandbox_job_pull_request_runs SET recheck=true, next_at=now(), updated_at=now()
WHERE account_id=sqlc.arg(account_id)::text::uuid AND repository_id=sqlc.arg(repository_id)
  AND pull_number=sqlc.arg(pull_number) AND branch=sqlc.arg(branch)::text AND state<>'done'
  AND (branch='' OR (event='push' AND head_sha=sqlc.arg(head_sha)::text AND stop_reason<>''));

-- name: MatchSandboxJobPullRequestTriggers :many
SELECT name, matrix, workflow FROM sandbox_job_pull_request_triggers
WHERE account_id=sqlc.arg(account_id)::text::uuid AND repository_id=sqlc.arg(repository_id)
  AND NOT skip_pull_requests AND (cardinality(base_branches)=0 OR sqlc.arg(base_branch)::text=ANY(base_branches))
ORDER BY name;

-- name: MatchSandboxJobPushTriggers :many
SELECT name, matrix, workflow FROM sandbox_job_pull_request_triggers
WHERE account_id=sqlc.arg(account_id)::text::uuid AND repository_id=sqlc.arg(repository_id)
  AND sqlc.arg(branch)::text=ANY(push_branches)
ORDER BY name;

-- name: CountWaitingSandboxJobPullRequestRuns :one
SELECT count(*)::int AS waiting FROM sandbox_job_pull_request_runs
WHERE account_id=sqlc.arg(account_id)::text::uuid AND state='waiting';

-- name: RecordSandboxJobPullRequestRun :exec
-- A redelivered event changes nothing. A commit whose run stopped before it
-- could give a verdict starts over under a new generation, so reopening the
-- pull request or pushing the commit again tests it. A schedule tests its
-- branch again whatever the last result was, unless that run is still going.
INSERT INTO sandbox_job_pull_request_runs AS r (account_id,name,repository,repository_id,installation_id,event,pull_number,branch,head_sha,matrix,workflow,recheck,state,result,reason)
VALUES (sqlc.arg(account_id)::text::uuid,sqlc.arg(name),sqlc.arg(repository),sqlc.arg(repository_id),sqlc.arg(installation_id),
        sqlc.arg(event),sqlc.arg(pull_number),sqlc.arg(branch),sqlc.arg(head_sha),sqlc.arg(matrix),sqlc.arg(workflow),
        sqlc.arg(event)='pull_request',CASE WHEN sqlc.arg(result)::text='' THEN 'waiting' ELSE 'done' END,
        NULLIF(sqlc.arg(result)::text,''),sqlc.arg(reason))
ON CONFLICT (account_id,name,repository_id,event,pull_number,branch,head_sha,matrix) DO UPDATE SET
    repository=excluded.repository, installation_id=excluded.installation_id, state='waiting', result=NULL, reason='',
    stop_reason='', recheck=excluded.recheck, generation=r.generation+1, infrastructure_retry=0, attempts=0, revision=NULL, job_id=NULL,
    workflow=excluded.workflow, workflow_run_id=NULL, forced=false,
    claim=NULL, next_at=now(), recorded_at=now(), updated_at=now()
WHERE r.state='done' AND excluded.state='waiting' AND (excluded.event='schedule' OR r.reason=ANY(sqlc.arg(repeatable)::text[]));

-- name: ListRerunnableSandboxJobPullRequestRuns :many
-- Ended runs of a commit: all of them, or the one a Check belongs to. A Check
-- number that is no longer the run's latest names an earlier attempt.
SELECT r.id::text AS id FROM sandbox_job_pull_request_runs r
WHERE r.account_id=sqlc.arg(account_id)::text::uuid AND r.repository_id=sqlc.arg(repository_id) AND r.head_sha=sqlc.arg(head_sha)
  AND r.state='done' AND (sqlc.arg(run_id)::text='' OR (r.id::text=sqlc.arg(run_id)::text AND EXISTS (
    SELECT 1 FROM sandbox_job_pull_request_checks c WHERE c.run_id=r.id AND c.number=sqlc.arg(check_number)::int)))
ORDER BY r.name, r.event, r.pull_number, r.branch, r.matrix FOR UPDATE OF r;

-- name: RerunSandboxJobPullRequestRun :exec
-- Starts an ended run over, or ends the new attempt at once with a result. A
-- person asked for this run, so the trigger's paths do not apply to it.
UPDATE sandbox_job_pull_request_runs SET
    repository=sqlc.arg(repository), installation_id=sqlc.arg(installation_id),
    state=CASE WHEN sqlc.arg(result)::text='' THEN 'waiting' ELSE 'done' END, result=NULLIF(sqlc.arg(result)::text,''), reason=sqlc.arg(reason),
    stop_reason='', recheck=event='pull_request', generation=generation+1, infrastructure_retry=0, attempts=0, revision=NULL, job_id=NULL,
    workflow_run_id=NULL, forced=true,
    claim=NULL, next_at=now(), recorded_at=now(), updated_at=now()
WHERE id=sqlc.arg(id)::text::uuid AND state='done';

-- name: ClaimSandboxJobPullRequestRun :one
-- A waiting run is due when its delay ends. A running one is due only when
-- its job ended, it must stop, or its pull request changed. A pipeline has
-- ended when its last stage's sandbox is gone too; ten minutes bound that wait.
WITH candidate AS (
 SELECT r.id, r.recheck FROM sandbox_job_pull_request_runs r
 LEFT JOIN sandbox_jobs j ON j.id=r.job_id AND j.account_id=r.account_id
 LEFT JOIN workflow_runs w ON w.id=r.workflow_run_id
 WHERE r.state<>'done' AND r.next_at<=now() AND (r.state='waiting' OR r.recheck OR r.stop_reason<>''
    OR CASE WHEN r.workflow_run_id IS NULL THEN j.id IS NULL OR j.state IN ('succeeded','failed','cancelled')
       ELSE w.id IS NULL OR w.status IN ('succeeded','failed','dead') AND (w.finished_at<now()-interval '10 minutes'
         OR NOT EXISTS (SELECT 1 FROM sandbox_workflow_stages s WHERE s.run_id=w.id)) END)
 ORDER BY r.next_at, r.id LIMIT 1 FOR UPDATE OF r SKIP LOCKED
)
UPDATE sandbox_job_pull_request_runs r
-- An event that arrives while the run stops is kept for its finish.
SET claim=gen_random_uuid(), next_at=now()+make_interval(secs=>sqlc.arg(claim_seconds)::int), recheck=r.recheck AND r.stop_reason<>''
FROM candidate WHERE r.id=candidate.id
RETURNING r.id::text AS id, r.account_id::text AS account_id, r.name, r.repository, r.repository_id, r.installation_id,
    r.event, r.pull_number, r.branch, r.head_sha, r.matrix, r.workflow, COALESCE(r.workflow_run_id::text,'')::text AS workflow_run_id,
    r.state, r.reason, r.stop_reason, candidate.recheck, r.forced, r.generation, r.infrastructure_retry,
    r.attempts, COALESCE(r.job_id::text,'')::text AS job_id, r.claim::text AS claim,
    EXTRACT(EPOCH FROM now()-r.recorded_at)::bigint AS age_seconds;

-- name: GetSandboxJobPushBaseline :one
-- The branch's newest commit that passed this run's job, with the definition as
-- it is now. A skipped commit ran no job and is no baseline, so changes since
-- then add up until one matters.
SELECT o.head_sha FROM sandbox_job_pull_request_runs r
JOIN sandbox_job_pull_request_runs o ON o.account_id=r.account_id AND o.name=r.name AND o.repository_id=r.repository_id
  AND o.event=r.event AND o.pull_number=r.pull_number AND o.branch=r.branch AND o.matrix=r.matrix
WHERE r.id=sqlc.arg(id)::text::uuid AND r.event='push' AND o.id<>r.id
  AND o.state='done' AND o.result='success' AND o.job_id IS NOT NULL AND o.revision=sqlc.arg(revision)::int
ORDER BY o.recorded_at DESC, o.id LIMIT 1;

-- name: DelaySandboxJobPullRequestRun :execrows
-- An event or a stop that arrived after the claim is handled soon.
UPDATE sandbox_job_pull_request_runs
SET next_at=CASE WHEN recheck AND stop_reason='' THEN now() WHEN stop_reason<>'' THEN now()+make_interval(secs=>LEAST(2,sqlc.arg(delay_seconds)::int))
        ELSE now()+make_interval(secs=>sqlc.arg(delay_seconds)::int) END,
    recheck=recheck OR sqlc.arg(recheck)::boolean, claim=NULL, reason=COALESCE(NULLIF(sqlc.arg(reason)::text,''),reason),
    attempts=attempts+sqlc.arg(attempt)::int, updated_at=now()
WHERE id=sqlc.arg(id)::text::uuid AND claim=sqlc.arg(claim)::text::uuid AND state<>'done';

-- name: StartSandboxJobPullRequestRun :execrows
UPDATE sandbox_job_pull_request_runs
SET state='running', job_id=sqlc.arg(job_id)::text::uuid, revision=sqlc.arg(revision), reason='', claim=NULL, next_at=now(), updated_at=now()
WHERE id=sqlc.arg(id)::text::uuid AND claim=sqlc.arg(claim)::text::uuid AND state='waiting';

-- name: StartSandboxJobPullRequestWorkflow :execrows
UPDATE sandbox_job_pull_request_runs
SET state='running', workflow_run_id=sqlc.arg(workflow_run_id)::text::uuid, reason='', claim=NULL, next_at=now(), updated_at=now()
WHERE id=sqlc.arg(id)::text::uuid AND claim=sqlc.arg(claim)::text::uuid AND state='waiting';

-- name: FindSandboxJobPullRequestWorkflow :one
-- The workflow run a pull request run started before it recorded it.
SELECT w.id::text AS id FROM apps a JOIN workflow_runs w ON w.app_id=a.id
WHERE a.account_id=sqlc.arg(account_id)::text::uuid AND w.workflow_name=sqlc.arg(workflow)
  AND w.platform_tenant_id IS NULL AND w.create_idempotency_key=sqlc.arg(key)::text
LIMIT 1;

-- name: SandboxPipelineStages :one
-- A run's own state and its stages in order, with their recorded results.
SELECT w.status, (w.cancelled_at IS NOT NULL)::boolean AS cancelled, w.definition_snapshot,
  (COALESCE(w.finished_at,now())>now()-interval '10 minutes'
    AND EXISTS (SELECT 1 FROM sandbox_workflow_stages o WHERE o.run_id=w.id))::boolean AS open,
  COALESCE((SELECT jsonb_object_agg(s.step_name,jsonb_build_object('status',s.status,'result',s.output,
     'seconds',EXTRACT(EPOCH FROM s.finished_at-s.started_at))) FROM workflow_steps s WHERE s.run_id=w.id),'{}')::jsonb AS steps
FROM workflow_runs w JOIN apps a ON a.id=w.app_id
WHERE w.id=sqlc.arg(run_id)::text::uuid AND a.account_id=sqlc.arg(account_id)::text::uuid;

-- name: SandboxPipelineSource :one
-- The GitHub run a pipeline was started for. A run whose key has the form of
-- one but matches no current record must not fall back to a branch's code.
SELECT (r.create_idempotency_key LIKE 'pull request sandbox %')::boolean AS linked, COALESCE(p.id::text,'')::text AS id,
  COALESCE(p.event,'')::text AS event, COALESCE(p.pull_number,0)::bigint AS pull_number, COALESCE(p.branch,'')::text AS branch,
  COALESCE(p.head_sha,'')::text AS head_sha, COALESCE(p.generation,0)::int AS generation, COALESCE(p.repository,'')::text AS repository,
  COALESCE(p.installation_id,0)::bigint AS installation_id, COALESCE(p.name,'')::text AS definition, COALESCE(p.repository_id,0)::bigint AS repository_id
FROM workflow_runs r JOIN apps a ON a.id=r.app_id
LEFT JOIN sandbox_job_pull_request_runs p ON p.account_id=a.account_id AND p.state<>'done' AND p.workflow=r.workflow_name
  AND r.create_idempotency_key='pull request sandbox '||p.id::text||' '||p.generation::text
WHERE r.id=sqlc.arg(run_id)::text::uuid AND a.account_id=sqlc.arg(account_id)::text::uuid;

-- name: StopSandboxJobPullRequestRun :execrows
UPDATE sandbox_job_pull_request_runs SET stop_reason=sqlc.arg(stop_reason), claim=NULL, next_at=now(), updated_at=now()
WHERE id=sqlc.arg(id)::text::uuid AND claim=sqlc.arg(claim)::text::uuid AND state<>'done';

-- name: ReplaceSandboxJobPullRequestRuns :one
-- The caller has just seen its own commit at the head of the pull request, so
-- every other live run of this trigger tests an old one. It waits for them. A
-- push or a schedule lets a running job finish: a busy branch would otherwise
-- never get a result. Runs of the same commit, one per matrix combination, do
-- not replace each other. That wait does not count against the time a run may wait.
WITH other AS (
 SELECT o.id, o.stop_reason, o.event='pull_request' OR o.state='waiting' AS replaced FROM sandbox_job_pull_request_runs r
 JOIN sandbox_job_pull_request_runs o ON o.account_id=r.account_id AND o.name=r.name AND o.repository_id=r.repository_id
   AND o.event=r.event AND o.pull_number=r.pull_number AND o.branch=r.branch AND o.head_sha<>r.head_sha AND o.state<>'done'
 WHERE r.id=sqlc.arg(id)::text::uuid AND r.claim=sqlc.arg(claim)::text::uuid
), stopped AS (
 UPDATE sandbox_job_pull_request_runs o SET stop_reason='superseded', next_at=now(), updated_at=now()
 FROM other WHERE o.id=other.id AND other.stop_reason='' AND other.replaced
), held AS (
 UPDATE sandbox_job_pull_request_runs r SET recorded_at=now()
 WHERE r.id=sqlc.arg(id)::text::uuid AND EXISTS (SELECT 1 FROM other WHERE NOT other.replaced)
)
SELECT count(*)::int AS live FROM other;

-- name: RetrySandboxJobPullRequestRun :execrows
UPDATE sandbox_job_pull_request_runs
SET state='waiting', job_id=NULL, revision=NULL, infrastructure_retry=infrastructure_retry+1, claim=NULL,
    next_at=now()+make_interval(secs=>sqlc.arg(delay_seconds)::int), updated_at=now()
WHERE id=sqlc.arg(id)::text::uuid AND claim=sqlc.arg(claim)::text::uuid AND state='running';

-- name: FinishSandboxJobPullRequestRun :execrows
-- A stopped run whose pull request changed again starts over: the commit may
-- be the head once more. The worker checks that before it starts anything.
UPDATE sandbox_job_pull_request_runs SET
    state=CASE WHEN recheck AND stop_reason<>'' THEN 'waiting' ELSE 'done' END,
    result=CASE WHEN recheck AND stop_reason<>'' THEN NULL ELSE sqlc.arg(result)::text END,
    reason=CASE WHEN recheck AND stop_reason<>'' THEN '' ELSE sqlc.arg(reason)::text END,
    generation=CASE WHEN recheck AND stop_reason<>'' THEN generation+1 ELSE generation END,
    job_id=CASE WHEN recheck AND stop_reason<>'' THEN NULL ELSE job_id END,
    workflow_run_id=CASE WHEN recheck AND stop_reason<>'' THEN NULL ELSE workflow_run_id END,
    revision=CASE WHEN recheck AND stop_reason<>'' THEN NULL ELSE revision END,
    attempts=CASE WHEN recheck AND stop_reason<>'' THEN 0 ELSE attempts END,
    infrastructure_retry=CASE WHEN recheck AND stop_reason<>'' THEN 0 ELSE infrastructure_retry END,
    recorded_at=CASE WHEN recheck AND stop_reason<>'' THEN now() ELSE recorded_at END,
    stop_reason='', claim=NULL, next_at=now(), updated_at=now()
WHERE id=sqlc.arg(id)::text::uuid AND claim=sqlc.arg(claim)::text::uuid AND state<>'done';

-- name: RecordSandboxJobBranchHealth :execrows
-- Compares each push branch and schedule that had a run in the last day with its
-- newest commit whose runs have all ended, and records a change with the email it
-- is due. One failed combination fails the commit. A commit that was replaced,
-- cancelled or changed none of the paths says nothing. A schedule whose last slot
-- could not start is failing too. The first pass needs no row. An email that was
-- already tried may have arrived, so its change stands until it settles.
WITH branches AS (
 SELECT DISTINCT account_id, name, repository_id, event, branch FROM sandbox_job_pull_request_runs
 WHERE state='done' AND updated_at>now()-interval '1 day' AND branch<>''
), commits AS (
 SELECT r.account_id, r.name, r.repository_id, r.event, r.branch, r.head_sha, max(r.recorded_at) AS recorded_at, max(r.updated_at) AS ended_at,
   bool_or(r.result IN ('failure','timed_out','action_required')) AS failed
 FROM branches b JOIN sandbox_job_pull_request_runs r ON r.account_id=b.account_id AND r.name=b.name AND r.repository_id=b.repository_id
   AND r.event=b.event AND r.pull_number=0 AND r.branch=b.branch
 GROUP BY r.account_id, r.name, r.repository_id, r.event, r.branch, r.head_sha
 HAVING bool_and(r.state='done') AND (bool_or(r.result IN ('failure','timed_out','action_required'))
   OR bool_and(r.result='success') AND bool_or(r.reason<>'paths_unchanged'))
), latest AS (
 SELECT DISTINCT ON (account_id, name, repository_id, event, branch) * FROM commits
 ORDER BY account_id, name, repository_id, event, branch, recorded_at DESC, head_sha
), verdicts AS (
 SELECT l.account_id, l.name, l.repository_id, l.event, l.branch, l.head_sha, l.ended_at, l.failed
 FROM latest l JOIN sandbox_job_pull_request_triggers t ON t.account_id=l.account_id AND t.name=l.name AND t.repository_id=l.repository_id
 WHERE NOT t.skip_failure_email AND CASE WHEN l.event='push' THEN l.branch=ANY(t.push_branches)
   ELSE l.branch=t.schedule_branch AND NOT (t.schedule_error<>'' AND t.schedule_try_at=t.schedule_next_at) END
 UNION ALL
 SELECT t.account_id, t.name, t.repository_id, 'schedule', t.schedule_branch, '', now(), true
 FROM sandbox_job_pull_request_triggers t
 WHERE NOT t.skip_failure_email AND t.schedule_cron<>'' AND t.schedule_error NOT IN ('','account_inactive') AND t.schedule_try_at=t.schedule_next_at
)
INSERT INTO sandbox_job_branch_health AS h (account_id,name,repository_id,event,branch,head_sha,state,notice)
SELECT v.account_id, v.name, v.repository_id, v.event, v.branch, v.head_sha, CASE WHEN v.failed THEN 'failing' ELSE 'passing' END, 'pending'
FROM verdicts v LEFT JOIN sandbox_job_branch_health o ON o.account_id=v.account_id AND o.name=v.name AND o.repository_id=v.repository_id
  AND o.event=v.event AND o.branch=v.branch
WHERE CASE WHEN v.failed THEN o.state IS DISTINCT FROM 'failing' ELSE o.state='failing' AND v.ended_at>o.changed_at END
ON CONFLICT (account_id,name,repository_id,event,branch) DO UPDATE SET state=excluded.state, head_sha=excluded.head_sha, changed_at=now(),
  notice=CASE WHEN excluded.state='failing' OR h.notice='sent' THEN 'pending' ELSE 'none' END,
  due_at=CASE WHEN excluded.state='failing' THEN GREATEST(now(),h.failing_notice_at+make_interval(secs=>sqlc.arg(spacing_seconds)::int)) ELSE now() END,
  attempts=0, subject='', body=''
WHERE h.state<>excluded.state AND NOT (h.notice='pending' AND h.attempts>0);

-- name: ClaimSandboxJobBranchNotice :one
WITH due AS (
 SELECT account_id, name, repository_id, event, branch FROM sandbox_job_branch_health
 WHERE notice='pending' AND due_at<=now() ORDER BY due_at LIMIT 1 FOR UPDATE SKIP LOCKED
)
UPDATE sandbox_job_branch_health h SET attempts=h.attempts+1, due_at=now()+make_interval(secs=>sqlc.arg(claim_seconds)::int)
FROM due d JOIN sandbox_job_pull_request_triggers t ON t.account_id=d.account_id AND t.name=d.name
WHERE h.account_id=d.account_id AND h.name=d.name AND h.repository_id=d.repository_id AND h.event=d.event AND h.branch=d.branch
RETURNING h.account_id::text AS account_id, h.name, h.repository_id, t.repository, h.event, h.branch, h.head_sha, h.state, h.changed_at, h.attempts, h.subject, h.body,
  t.schedule_error, (t.skip_failure_email OR t.repository_id<>h.repository_id)::boolean AS skip;

-- name: ListSandboxJobBranchFailures :many
SELECT r.matrix, r.workflow, r.result::text AS result, r.reason, COALESCE(r.job_id::text,'')::text AS job_id, COALESCE(r.workflow_run_id::text,'')::text AS workflow_run_id
FROM sandbox_job_pull_request_runs r
WHERE r.account_id=sqlc.arg(account_id)::text::uuid AND r.name=sqlc.arg(name) AND r.repository_id=sqlc.arg(repository_id) AND r.event=sqlc.arg(event)
  AND r.pull_number=0 AND r.branch=sqlc.arg(branch) AND r.head_sha=sqlc.arg(head_sha) AND r.result IN ('failure','timed_out','action_required')
ORDER BY r.matrix;

-- name: SaveSandboxJobBranchNotice :execrows
UPDATE sandbox_job_branch_health SET subject=sqlc.arg(subject), body=sqlc.arg(body)
WHERE account_id=sqlc.arg(account_id)::text::uuid AND name=sqlc.arg(name) AND repository_id=sqlc.arg(repository_id) AND event=sqlc.arg(event)
  AND branch=sqlc.arg(branch) AND changed_at=sqlc.arg(changed_at)::timestamptz AND attempts=sqlc.arg(attempts)::int AND notice='pending';

-- name: FinishSandboxJobBranchNotice :execrows
-- A pending result is another try after the delay.
UPDATE sandbox_job_branch_health SET notice=sqlc.arg(notice), due_at=now()+make_interval(secs=>sqlc.arg(delay_seconds)::int),
  failing_notice_at=CASE WHEN sqlc.arg(notice)::text='sent' AND state='failing' THEN now() ELSE failing_notice_at END
WHERE account_id=sqlc.arg(account_id)::text::uuid AND name=sqlc.arg(name) AND repository_id=sqlc.arg(repository_id) AND event=sqlc.arg(event)
  AND branch=sqlc.arg(branch) AND changed_at=sqlc.arg(changed_at)::timestamptz AND attempts=sqlc.arg(attempts)::int AND notice='pending';

-- name: PruneSandboxJobPullRequestRuns :exec
-- A record outlives its job, and GitHub's redeliveries when it had no job.
DELETE FROM sandbox_job_pull_request_runs WHERE id IN (
    SELECT r.id FROM sandbox_job_pull_request_runs r
    WHERE r.state='done' AND r.updated_at<=now()-make_interval(days=>sqlc.arg(keep_days)::int)
      AND NOT EXISTS (SELECT 1 FROM sandbox_jobs j WHERE j.id=r.job_id)
    ORDER BY r.updated_at LIMIT 100
);

-- name: ClaimSandboxJobPullRequestCheck :one
-- Leases the Check of one run that changed since githubd last looked. A run
-- that ended within the discovery window can still get its first Check, and an
-- unsettled Check stays due however old its run is.
WITH open_run AS (
 SELECT id FROM sandbox_job_pull_request_runs WHERE state<>'done'
 UNION SELECT id FROM sandbox_job_pull_request_runs
  WHERE state='done' AND updated_at>now()-make_interval(hours=>sqlc.arg(discover_hours)::int)
 UNION SELECT run_id FROM sandbox_job_pull_request_checks WHERE NOT settled
), run AS (
 -- An ended run's record is final, and its job may be pruned before it.
 SELECT r.id, r.recorded_at, concat_ws('/',r.generation,r.infrastructure_retry,r.state,r.result,r.reason,r.job_id,
   CASE WHEN r.state<>'done' THEN extract(epoch FROM j.updated_at) END, r.workflow_run_id,
   CASE WHEN r.state<>'done' AND r.workflow_run_id IS NOT NULL THEN (SELECT string_agg(s.status,',' ORDER BY s.step_name)
     FROM workflow_steps s WHERE s.run_id=r.workflow_run_id) END)::text AS version
 FROM open_run o JOIN sandbox_job_pull_request_runs r ON r.id=o.id
 LEFT JOIN sandbox_jobs j ON j.id=r.job_id AND j.account_id=r.account_id
), due AS (
 SELECT run.id, run.version FROM run LEFT JOIN sandbox_job_pull_request_checks c ON c.run_id=run.id
 WHERE CASE WHEN c.run_id IS NULL THEN sqlc.arg(start)::boolean ELSE c.next_at<=now() AND c.seen<>run.version END
 ORDER BY COALESCE(c.next_at,run.recorded_at), run.id LIMIT 1
), claimed AS (
 INSERT INTO sandbox_job_pull_request_checks AS c (run_id,claim,next_at)
 SELECT due.id, gen_random_uuid(), now()+make_interval(secs=>sqlc.arg(claim_seconds)::int) FROM due
 ON CONFLICT (run_id) DO UPDATE SET claim=excluded.claim, next_at=excluded.next_at WHERE c.next_at<=now()
 RETURNING c.*
)
SELECT r.id::text AS id, r.account_id::text AS account_id, r.name, r.repository, r.installation_id, r.event, r.head_sha, r.matrix, r.workflow,
    COALESCE(r.workflow_run_id::text,'')::text AS workflow_run_id, r.state,
    COALESCE(r.result,'')::text AS result, r.reason, COALESCE(r.revision,0)::int AS revision, COALESCE(r.job_id::text,'')::text AS job_id,
    -- The version GitHub last saw starts with the run's generation then.
    (c.completed AND split_part(c.seen,'/',1)<>r.generation::text)::boolean AS restarted,
    due.version, COALESCE(c.check_id,0)::bigint AS check_id, c.number, c.completed, c.delivered, c.attempts, c.claim::text AS claim
FROM claimed c JOIN due ON due.id=c.run_id JOIN sandbox_job_pull_request_runs r ON r.id=c.run_id;

-- name: RenewSandboxJobPullRequestCheck :execrows
-- The next number names a new Check, so a completed one is never reopened. It
-- is stored first: a create whose answer is lost is found again by its number.
UPDATE sandbox_job_pull_request_checks SET number=number+1, check_id=NULL, completed=false, delivered=''
WHERE run_id=sqlc.arg(id)::text::uuid AND claim=sqlc.arg(claim)::text::uuid;

-- name: SaveSandboxJobPullRequestCheck :execrows
UPDATE sandbox_job_pull_request_checks
SET seen=sqlc.arg(version), check_id=NULLIF(sqlc.arg(check_id)::bigint,0), completed=sqlc.arg(completed), delivered=sqlc.arg(delivered),
    settled=sqlc.arg(settled), attempts=0, claim=NULL, next_at=now()+make_interval(secs=>sqlc.arg(delay_seconds)::int)
WHERE run_id=sqlc.arg(id)::text::uuid AND claim=sqlc.arg(claim)::text::uuid;

-- name: DelaySandboxJobPullRequestCheck :execrows
UPDATE sandbox_job_pull_request_checks
SET attempts=attempts+1, claim=NULL, next_at=now()+make_interval(secs=>sqlc.arg(delay_seconds)::int)
WHERE run_id=sqlc.arg(id)::text::uuid AND claim=sqlc.arg(claim)::text::uuid;

-- name: AddSandboxJobDefinition :exec
INSERT INTO sandbox_job_definitions (account_id,name,revision,spec,protection_version)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(name), sqlc.arg(revision), sqlc.arg(spec),NULLIF(sqlc.arg(protection_version)::text,'')::uuid);

-- name: AddSandboxJobDefinitionDraft :exec
INSERT INTO sandbox_job_definition_drafts (account_id,name,revision,spec)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(name), sqlc.arg(revision), sqlc.arg(spec));

-- name: PromoteSandboxJobDefinition :execrows
WITH promoted AS (
 DELETE FROM sandbox_job_definition_drafts d
 WHERE d.account_id=sqlc.arg(account_id)::text::uuid AND d.name=sqlc.arg(name) AND d.revision=sqlc.arg(revision)
 RETURNING d.account_id, d.name, d.revision, d.spec, d.created_at
)
INSERT INTO sandbox_job_definitions (account_id,name,revision,spec,created_at,protection_version)
SELECT p.account_id,p.name,p.revision,p.spec,p.created_at,NULLIF(sqlc.arg(protection_version)::text,'')::uuid FROM promoted p;

-- name: ActiveSandboxJobGroup :one
-- The account admission lock serializes the lookup with new jobs. Closing
-- jobs still own their group until the sandbox has actually been torn down.
SELECT id::text AS id, state, cancel_requested FROM sandbox_jobs
WHERE account_id = sqlc.arg(account_id)::text::uuid
  AND state NOT IN ('succeeded','failed','cancelled')
  AND request->'concurrency'->>'group' = sqlc.arg(group_name)::text
  AND NOT EXISTS (SELECT 1 FROM sandbox_job_waiters w WHERE w.job_id=sandbox_jobs.id)
ORDER BY created_at DESC LIMIT 1 FOR UPDATE;

-- name: EnqueueSandboxJob :one
INSERT INTO sandbox_job_waiters (account_id, job_id, sandbox_id, group_name, deadline)
VALUES (sqlc.arg(account_id)::text::uuid,sqlc.arg(job_id)::text::uuid,sqlc.arg(sandbox_id)::text::uuid,
        sqlc.arg(group_name),clock_timestamp()+make_interval(secs=>sqlc.arg(timeout_sec)::int))
RETURNING deadline;

-- name: SandboxJobWaitPositions :many
SELECT job_id::text AS job_id, deadline,
       row_number() OVER (PARTITION BY group_name ORDER BY ticket)::int AS queue_position
FROM sandbox_job_waiters WHERE account_id=sqlc.arg(account_id)::text::uuid;

-- name: PendingSandboxJobGroup :one
SELECT w.job_id::text AS job_id, (j.request->'concurrency'->>'policy')::text AS policy
FROM sandbox_job_waiters w JOIN sandbox_jobs j ON j.id=w.job_id
WHERE w.account_id=sqlc.arg(account_id)::text::uuid AND w.group_name=sqlc.arg(group_name)
ORDER BY w.ticket LIMIT 1;

-- name: DueSandboxJobWaiters :many
-- Only the cleanup worker polls for waiting jobs. It handles every due waiter
-- in one tick, up to a cap, so one account's timeouts cannot delay another's
-- release. Recheck each under the account lock before releasing a session.
SELECT w.job_id::text AS job_id, w.account_id::text AS account_id, w.group_name
FROM sandbox_job_waiters w JOIN sandbox_sessions sb ON sb.id=w.sandbox_id
WHERE w.deadline<=now() OR sb.state<>'queued' OR (
  NOT EXISTS (SELECT 1 FROM sandbox_job_waiters earlier
      WHERE earlier.account_id=w.account_id AND earlier.group_name=w.group_name AND earlier.ticket<w.ticket)
  AND NOT EXISTS (
    SELECT 1 FROM sandbox_jobs j WHERE j.account_id=w.account_id
      AND j.state NOT IN ('succeeded','failed','cancelled')
      AND j.request->'concurrency'->>'group'=w.group_name
      AND NOT EXISTS (SELECT 1 FROM sandbox_job_waiters held WHERE held.job_id=j.id)
  )
)
ORDER BY w.ticket LIMIT sqlc.arg(max_waiters)::int;

-- name: LockSandboxJobWaiter :one
SELECT w.job_id::text AS job_id, w.sandbox_id::text AS sandbox_id, w.deadline, sb.state,
       clock_timestamp()::timestamptz AS observed_at
FROM sandbox_job_waiters w JOIN sandbox_sessions sb ON sb.id=w.sandbox_id
WHERE w.account_id=sqlc.arg(account_id)::text::uuid AND w.job_id=sqlc.arg(job_id)::text::uuid
FOR UPDATE OF w,sb;

-- name: ReleaseWaitingSandboxSession :execrows
-- Remove the unused wait allowance. The admitted execution lifetime starts now.
UPDATE sandbox_sessions sb SET expires_at=sb.expires_at-GREATEST(w.deadline-clock_timestamp(),interval '0'),updated_at=now()
FROM sandbox_job_waiters w
WHERE w.job_id=sqlc.arg(job_id)::text::uuid AND sb.id=w.sandbox_id AND sb.state='queued'
  AND w.deadline>clock_timestamp();

-- name: FinishSandboxJobWait :one
WITH removed AS (
 DELETE FROM sandbox_job_waiters
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND job_id=sqlc.arg(job_id)::text::uuid RETURNING job_id
)
UPDATE sandbox_jobs j SET state=sqlc.arg(new_state), progress=sqlc.arg(new_progress),
  cancel_requested=sqlc.arg(cancelled), next_at=now(), updated_at=clock_timestamp()
FROM removed WHERE j.id=removed.job_id AND j.state='queued'
RETURNING j.*;

-- name: TouchSandboxJobCache :one
UPDATE sandbox_job_cache_entries c SET last_used_at = clock_timestamp(),
  restore_until = clock_timestamp() + make_interval(secs => sqlc.arg(restore_seconds)::int)
FROM sandbox_workspace_snapshots s
WHERE c.account_id = sqlc.arg(account_id)::text::uuid AND c.cache_key = sqlc.arg(cache_key)
  AND s.account_id = c.account_id AND s.id = c.snapshot_id AND s.state = 'ready'
  AND s.delete_requested_at IS NULL AND NOT s.requires_app_read AND s.expires_at > now()
RETURNING c.snapshot_id::text AS snapshot_id;

-- name: PutSandboxJobCache :execrows
INSERT INTO sandbox_job_cache_entries (account_id, cache_key, snapshot_id)
SELECT s.account_id, sqlc.arg(cache_key)::text, s.id FROM sandbox_workspace_snapshots s
WHERE s.account_id = sqlc.arg(account_id)::text::uuid AND s.id = sqlc.arg(snapshot_id)::text::uuid
  AND s.sandbox_id = sqlc.arg(sandbox_id)::text::uuid AND s.state = 'ready'
  AND s.delete_requested_at IS NULL AND NOT s.requires_app_read AND s.expires_at > now()
ON CONFLICT (account_id, cache_key) DO NOTHING;

-- name: PruneSandboxJobCache :exec
-- A deleted or expired entry must not prevent refilling the same key.
DELETE FROM sandbox_job_cache_entries c USING sandbox_workspace_snapshots s
WHERE c.account_id = sqlc.arg(account_id)::text::uuid AND s.id = c.snapshot_id
  AND (s.delete_requested_at IS NOT NULL OR s.expires_at <= now());

-- name: SandboxStorageBreakdown :one
-- Classify each reservation exactly once. An artifact's first archive
-- also appears in the legacy archive field. No archive or log is fetched.
WITH classified AS (
 SELECT coalesce(s.bytes,s.reserved_bytes) AS size_bytes,
 CASE WHEN s.delete_requested_at IS NOT NULL OR s.expires_at<=now() THEN 'deleting'
      WHEN s.state='pending' THEN 'pending'
      WHEN s.sandbox_id='00000000-0000-0000-0000-000000000000'::uuid THEN 'source'
      WHEN c.snapshot_id IS NOT NULL THEN 'cache'
      WHEN j.progress #>> '{archive,snapshot_id}'=s.id::text
        OR j.progress->'artifacts' @> jsonb_build_array(jsonb_build_object('archive',jsonb_build_object('snapshot_id',s.id::text)))
        THEN 'artifact'
      ELSE 'workspace' END AS kind
 FROM sandbox_workspace_snapshots s
 LEFT JOIN sandbox_job_cache_entries c ON c.account_id=s.account_id AND c.snapshot_id=s.id
 LEFT JOIN sandbox_jobs j ON j.account_id=s.account_id AND j.sandbox_id=s.sandbox_id
 WHERE s.account_id=sqlc.arg(account_id)::text::uuid
)
SELECT coalesce(sum(size_bytes) FILTER (WHERE kind='deleting'),0)::bigint AS deleting,
       coalesce(sum(size_bytes) FILTER (WHERE kind='pending'),0)::bigint AS pending,
       coalesce(sum(size_bytes) FILTER (WHERE kind='source'),0)::bigint AS sources,
       coalesce(sum(size_bytes) FILTER (WHERE kind='cache'),0)::bigint AS caches,
       coalesce(sum(size_bytes) FILTER (WHERE kind='artifact'),0)::bigint AS artifacts,
       coalesce(sum(size_bytes) FILTER (WHERE kind='workspace'),0)::bigint AS workspaces
FROM classified;

-- name: SandboxCacheSettings :one
SELECT coalesce((SELECT policy FROM sandbox_cache_policies WHERE account_id=sqlc.arg(account_id)::text::uuid),'null')::jsonb AS policy,
       count(*)::int AS entries,coalesce(sum(s.bytes),0)::bigint AS total_bytes,
       coalesce(floor(extract(epoch FROM now()-min(c.last_used_at))/86400),0)::int AS oldest_days
FROM sandbox_job_cache_entries c JOIN sandbox_workspace_snapshots s ON s.id=c.snapshot_id AND s.account_id=c.account_id
WHERE c.account_id=sqlc.arg(account_id)::text::uuid;

-- name: PutSandboxCachePolicy :exec
INSERT INTO sandbox_cache_policies (account_id,policy) VALUES (sqlc.arg(account_id)::text::uuid,sqlc.arg(policy)::jsonb)
ON CONFLICT (account_id) DO UPDATE SET policy=excluded.policy,next_check_at=now();

-- name: DeleteSandboxCachePolicy :exec
DELETE FROM sandbox_cache_policies WHERE account_id=sqlc.arg(account_id)::text::uuid;

-- name: DueSandboxCachePolicies :many
SELECT account_id::text AS account_id FROM sandbox_cache_policies WHERE next_check_at<=now()
ORDER BY next_check_at,account_id LIMIT sqlc.arg(batch_size)::int;

-- name: ClaimSandboxCachePolicy :execrows
UPDATE sandbox_cache_policies SET next_check_at=now()+interval '1 hour'
WHERE account_id=sqlc.arg(account_id)::text::uuid AND next_check_at<=now();

-- name: LockSandboxCacheEntries :exec
-- Serialize actual evictions with cache hits. Previews take no row locks.
SELECT snapshot_id FROM sandbox_job_cache_entries WHERE account_id=sqlc.arg(account_id)::text::uuid
ORDER BY snapshot_id FOR UPDATE;

-- name: SandboxCacheInventory :many
-- Only indexed cache snapshots are candidates. A retained definition or
-- locked plan can pin a snapshot long after the original job has ended.
WITH pins AS (
 SELECT x.workspace_snapshot_id::text AS id FROM sandbox_sessions x
 WHERE x.account_id=sqlc.arg(account_id)::text::uuid AND x.closed_at IS NULL AND x.workspace_snapshot_id IS NOT NULL
 UNION ALL
 SELECT lower(d.spec #>> '{workflow,snapshot_id}') FROM sandbox_job_definitions d
 WHERE d.account_id=sqlc.arg(account_id)::text::uuid
 UNION ALL
 SELECT lower(d.spec #>> '{workflow,snapshot_id}') FROM sandbox_job_definition_drafts d
 WHERE d.account_id=sqlc.arg(account_id)::text::uuid
 UNION ALL
 SELECT lower(jsonb_path_query(p.plan,'$.check.stages[*].snapshot_id') #>> '{}') FROM sandbox_pipeline_plans p
 WHERE p.account_id=sqlc.arg(account_id)::text::uuid
 UNION ALL
 SELECT lower(jsonb_path_query(p.plan,'$.pins.*.snapshot.id') #>> '{}') FROM sandbox_pipeline_plans p
 WHERE p.account_id=sqlc.arg(account_id)::text::uuid
 UNION ALL
 SELECT lower(unnest(ARRAY[j.request->>'snapshot_id',j.request->>'workspace_start_snapshot_id',j.request #>> '{source_snapshot,id}']))
 FROM sandbox_jobs j WHERE j.account_id=sqlc.arg(account_id)::text::uuid
 AND j.state NOT IN ('succeeded','failed','cancelled')
)
SELECT c.snapshot_id::text AS snapshot_id,s.bytes::bigint AS size_bytes,
 floor(extract(epoch FROM now()-c.last_used_at)/86400)::int AS idle_days,
 coalesce(s.requires_app_read OR s.sandbox_id='00000000-0000-0000-0000-000000000000'::uuid
   OR coalesce(c.restore_until>now(),false) OR s.id::text IN (SELECT p.id FROM pins p WHERE p.id IS NOT NULL)
   OR EXISTS (SELECT 1 FROM sandbox_jobs j WHERE j.account_id=s.account_id AND j.sandbox_id=s.sandbox_id
    AND (j.progress #>> '{archive,snapshot_id}'=s.id::text OR
     j.progress->'artifacts' @> jsonb_build_array(jsonb_build_object('archive',jsonb_build_object('snapshot_id',s.id::text))))),false)::boolean AS protected
FROM sandbox_job_cache_entries c JOIN sandbox_workspace_snapshots s ON s.id=c.snapshot_id AND s.account_id=c.account_id
WHERE c.account_id=sqlc.arg(account_id)::text::uuid AND s.state='ready' AND s.bytes IS NOT NULL
 AND s.delete_requested_at IS NULL AND s.expires_at>now()
ORDER BY c.last_used_at,c.snapshot_id;

-- name: EvictSandboxJobCache :execrows
WITH evicted AS (
  DELETE FROM sandbox_job_cache_entries c WHERE c.account_id = sqlc.arg(account_id)::text::uuid
    AND c.snapshot_id::text=ANY(sqlc.arg(snapshot_ids)::text[])
    AND (c.restore_until IS NULL OR c.restore_until<=now())
    RETURNING c.account_id, c.snapshot_id
)
UPDATE sandbox_workspace_snapshots s SET delete_requested_at = now() FROM evicted
WHERE s.account_id = evicted.account_id AND s.id = evicted.snapshot_id
 AND s.state='ready' AND NOT s.requires_app_read AND s.delete_requested_at IS NULL;

-- name: ReadSandboxJobByKey :one
SELECT * FROM sandbox_jobs WHERE account_id = sqlc.arg(account_id)::text::uuid AND idempotency_key = sqlc.arg(idempotency_key);

-- name: ReadSandboxJob :one
SELECT * FROM sandbox_jobs WHERE account_id = sqlc.arg(account_id)::text::uuid AND id = sqlc.arg(id)::text::uuid;

-- name: InsertSandboxJob :one
INSERT INTO sandbox_jobs (account_id, sandbox_id, idempotency_key, request, expires_at)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(sandbox_id)::text::uuid, sqlc.arg(idempotency_key), sqlc.arg(request), sqlc.arg(expires_at))
RETURNING *;

-- name: LockSandboxJobWorkflow :one
-- Serialize admission and completion with park/cancel. An account sandbox key
-- cannot bind another account's run, a tenant run or a declarative workflow.
SELECT w.id::text AS id FROM workflow_runs w JOIN apps a ON a.id = w.app_id
WHERE w.id = sqlc.arg(run_id)::text::uuid AND a.account_id = sqlc.arg(account_id)::text::uuid
  AND w.platform_tenant_id IS NULL AND jsonb_typeof(w.definition_snapshot->'code') = 'object'
  AND w.status IN ('pending', 'running', 'awaiting_event') AND w.cancelled_at IS NULL
FOR UPDATE OF w;

-- name: SignalSandboxJobWorkflow :exec
-- The caller holds the active parent and has just fenced a terminal job save.
-- Store only the job ID. The workflow reads the authoritative job separately.
WITH signal AS (
    INSERT INTO workflow_events (run_id, event_name, payload, received_at)
    VALUES (sqlc.arg(run_id)::text::uuid, 'sandbox.job.' || sqlc.arg(job_id)::text,
            jsonb_build_object('job_id', sqlc.arg(job_id)::text), clock_timestamp())
    RETURNING run_id
)
UPDATE workflow_runs w SET status = 'pending', scheduled_for = now(), updated_at = now()
FROM signal WHERE w.id = signal.run_id AND w.status = 'awaiting_event';

-- name: ClaimSandboxJob :one
UPDATE sandbox_jobs AS j
SET lease_token = sqlc.arg(token)::text, lease_until = now() + make_interval(secs => sqlc.arg(lease_seconds)::int)
FROM (
    SELECT id FROM sandbox_jobs
    WHERE state NOT IN ('succeeded', 'failed', 'cancelled') AND next_at <= now()
      AND NOT EXISTS (SELECT 1 FROM sandbox_job_waiters w WHERE w.job_id=sandbox_jobs.id)
      AND (lease_until IS NULL OR lease_until <= now())
      AND (NOT sqlc.arg(skip_archiving)::boolean OR state <> 'archiving' OR cancel_requested)
    ORDER BY next_at, id
    LIMIT 1 FOR UPDATE SKIP LOCKED
) AS work
WHERE j.id = work.id
RETURNING j.*;

-- name: RenewSandboxJobLease :execrows
UPDATE sandbox_jobs
SET lease_until = now() + make_interval(secs => sqlc.arg(lease_seconds)::int)
WHERE id = sqlc.arg(job_id)::text::uuid AND lease_token = sqlc.arg(token)::text AND lease_until > now()
  AND state = 'saving_archive' AND NOT cancel_requested
  AND (NOT (request ? 'workflow_run_id') OR EXISTS (
      SELECT 1 FROM workflow_runs w
      WHERE w.id = (sandbox_jobs.request->>'workflow_run_id')::uuid
        AND w.status IN ('pending', 'running', 'awaiting_event') AND w.cancelled_at IS NULL
  ));

-- name: SaveSandboxJob :execrows
UPDATE sandbox_jobs
SET state = sqlc.arg(new_state), progress = sqlc.arg(new_progress),
    next_at = CASE WHEN cancel_requested AND sqlc.arg(new_state) <> 'closing' THEN now()
                   ELSE now() + make_interval(secs => sqlc.arg(delay_seconds)::int) END,
    lease_token = CASE WHEN sqlc.arg(release)::boolean THEN NULL ELSE lease_token END,
    lease_until = CASE WHEN sqlc.arg(release)::boolean THEN NULL ELSE lease_until END,
    updated_at = now()
WHERE id = sqlc.arg(job_id)::text::uuid AND lease_token = sqlc.arg(token)::text AND lease_until > now()
  AND cancel_requested = sqlc.arg(cancel_requested);

-- name: ReleaseSandboxJob :one
WITH released AS (
    UPDATE sandbox_jobs
    SET lease_token = NULL, lease_until = NULL, next_at = now()
    WHERE id = sqlc.arg(job_id)::text::uuid AND lease_token = sqlc.arg(token)::text AND lease_until > now()
    RETURNING account_id, sandbox_id, state, cancel_requested
), discard AS (
    UPDATE sandbox_workspace_snapshots AS s
    SET delete_requested_at = now()
    FROM released AS j
    WHERE j.cancel_requested AND j.state = 'saving_archive'
      AND s.id = NULLIF(sqlc.arg(archive_id)::text, '')::uuid AND s.sandbox_id = j.sandbox_id
      AND s.account_id = j.account_id AND s.state = 'ready' AND s.delete_requested_at IS NULL
)
SELECT cancel_requested FROM released;

-- name: CancelSandboxJob :one
UPDATE sandbox_jobs
SET cancel_requested = true, next_at = now(), updated_at = now()
WHERE account_id = sqlc.arg(account_id)::text::uuid AND id = sqlc.arg(id)::text::uuid AND state NOT IN ('closing', 'succeeded', 'failed', 'cancelled')
RETURNING *;

-- name: PruneSandboxJobs :exec
DELETE FROM sandbox_jobs WHERE id IN (
    SELECT j.id FROM sandbox_jobs j
    WHERE j.expires_at <= now() AND j.state IN ('succeeded', 'failed', 'cancelled')
      AND (NOT (j.request ? 'workflow_stage') OR NOT EXISTS (
        SELECT 1 FROM sandbox_workflow_stages stage
        LEFT JOIN sandbox_pipeline_reuse x ON x.event_name=stage.event_name
        WHERE stage.account_id=j.account_id AND (
          x.job_id=j.id OR stage.previous_job_id=j.id OR
          j.idempotency_key=('workflow sandbox '||stage.event_name||
            COALESCE(' retry '||(j.request->'workflow_stage'->>'infrastructure_retry'),''))
        )
      ))
      AND (NOT (j.request ? 'secret_bindings') OR NOT EXISTS (
        SELECT 1 FROM sandbox_workspace_snapshots s
        WHERE s.account_id = j.account_id AND s.sandbox_id = j.sandbox_id AND s.expires_at > now()
      ))
    ORDER BY j.expires_at LIMIT 100
);

-- name: PruneSandboxCheckoutReceipts :exec
-- Match idempotency_keys_sandbox_checkout_expiry_idx.
WITH expired AS (
    SELECT account_id, key FROM idempotency_keys
     WHERE starts_with(key, 'sandbox checkout root' || chr(10))
       AND created_at <= now() - interval '24 hours'
     ORDER BY created_at LIMIT 100 FOR UPDATE SKIP LOCKED
)
DELETE FROM idempotency_keys AS receipt USING expired
 WHERE receipt.account_id = expired.account_id AND receipt.key = expired.key;

-- name: PruneSandboxCaptureReceipts :exec
-- Match idempotency_keys_sandbox_capture_expiry_idx.
WITH expired AS (
    SELECT account_id, key FROM idempotency_keys
     WHERE (starts_with(key, 'sandbox workspace capture' || chr(10))
         OR starts_with(key, 'sandbox workspace dispatch' || chr(10))
         OR starts_with(key, 'sandbox workspace completed' || chr(10))
         OR starts_with(key, 'sandbox workspace cancellation' || chr(10)))
       AND created_at <= now() - interval '24 hours'
     ORDER BY created_at LIMIT 100 FOR UPDATE SKIP LOCKED
)
DELETE FROM idempotency_keys AS receipt USING expired
 WHERE receipt.account_id = expired.account_id AND receipt.key = expired.key;

-- name: SandboxJobReliabilityHistory :many
-- Only terminal receipts for one immutable definition revision. Keep logs,
-- commands, private inputs and user outputs out of the aggregation.
SELECT j.id::text AS job_id, j.state,
 COALESCE(j.request->>'repository','')::text AS repository,
 COALESCE(j.request #>> '{source_snapshot,sha256}','')::text AS snapshot_sha,
 COALESCE(j.request #>> '{template_build,build_id}','')::text AS build_id,
 COALESCE(j.request->>'admitted_ram_mb','0')::int AS ram_mb,
 COALESCE((j.request->'effective_network')::text,'')::text AS network,
 COALESCE(j.request->>'matrix','')::text AS matrix,
 (j.request ? 'previous_outputs' OR j.request ? 'workspace_source')::boolean AS extra_inputs,
 COALESCE((j.request #>> '{workflow_stage,infrastructure_retry}')::int,0)::int AS infrastructure_retry,
 jsonb_build_object('checkout',j.progress->'checkout','steps',j.progress->'steps',
    'timeline',j.progress->'timeline','outcome',j.progress->'outcome',
    'quality',j.progress->'quality','junit',j.progress->'junit',
    'timeout_seconds',j.progress->'timeout_seconds',
    'failure',CASE WHEN jsonb_typeof(j.progress->'failure')='object' THEN
        jsonb_build_object('phase',j.progress #>> '{failure,phase}','code',j.progress #>> '{failure,code}') END,
    'failed_attempt_ms',j.progress->'failed_attempt_ms',
    'exit_code',j.progress->'exit_code','signal',j.progress->'signal')::jsonb AS progress
FROM sandbox_jobs j
WHERE j.account_id=sqlc.arg(account_id)::text::uuid
 AND j.request->'definition'->>'name'=sqlc.arg(definition)::text
 AND j.request->'definition'->>'revision'=sqlc.arg(revision)::int::text
 AND j.state IN ('succeeded','failed','cancelled') AND j.expires_at>statement_timestamp()
 AND (sqlc.arg(include_cancelled)::boolean OR j.state <> 'cancelled')
ORDER BY j.created_at DESC,j.id DESC LIMIT sqlc.arg(page_size)::int;

-- name: ListSandboxJobHistory :many
SELECT j.id, j.sandbox_id, j.state, j.cancel_requested, j.created_at, j.updated_at, j.expires_at,
       (j.request - 'command')::jsonb AS request,
       ((j.progress - 'logs' - 'outputs' - 'junit') || jsonb_build_object('logs', jsonb_build_object('truncated',
         COALESCE(j.progress #> '{logs,truncated}', 'false'::jsonb))))::jsonb AS progress
FROM sandbox_jobs j
WHERE j.account_id = sqlc.arg(account_id)::text::uuid
  AND (sqlc.arg(repository)::text = '' OR lower(j.request->>'repository') = lower(sqlc.arg(repository)::text))
  AND (sqlc.arg(definition)::text = '' OR j.request->'definition'->>'name' = sqlc.arg(definition)::text)
  AND (sqlc.arg(revision)::int = 0 OR j.request->'definition'->>'revision' = sqlc.arg(revision)::int::text)
  AND (sqlc.arg(state)::text = '' OR j.state = sqlc.arg(state)::text)
  AND (sqlc.arg(before_id)::text = '' OR (j.created_at, j.id) < (
    SELECT b.created_at, b.id FROM sandbox_jobs b
    WHERE b.account_id = j.account_id AND b.id = NULLIF(sqlc.arg(before_id)::text, '')::uuid
  ))
ORDER BY j.created_at DESC, j.id DESC
LIMIT sqlc.arg(page_size)::int;

-- name: CountSandboxJobSecrets :one
SELECT count(*)::integer FROM sandbox_job_secrets s JOIN project_environments e ON e.id=s.environment_id
 WHERE e.account_id=sqlc.arg(account_id)::text::uuid AND e.id=sqlc.arg(environment_id)::text::uuid;

-- name: FindSandboxJobSecret :one
SELECT s.id::text FROM sandbox_job_secrets s JOIN project_environments e ON e.id=s.environment_id
 WHERE e.account_id=sqlc.arg(account_id)::text::uuid AND e.id=sqlc.arg(environment_id)::text::uuid
 AND e.slug NOT IN ('production','default') AND s.key=sqlc.arg(secret_key)::text;

-- name: PutSandboxJobSecret :one
INSERT INTO sandbox_job_secrets (environment_id,key,ciphertext)
SELECT e.id, sqlc.arg(secret_key)::text, sqlc.arg(ciphertext)::bytea
 FROM project_environments e WHERE e.account_id=sqlc.arg(account_id)::text::uuid
 AND e.id=sqlc.arg(environment_id)::text::uuid AND e.slug NOT IN ('production','default')
ON CONFLICT (environment_id,key) DO UPDATE
 SET ciphertext=excluded.ciphertext, version=sandbox_job_secrets.version+1
RETURNING id::text, version;

-- name: ReadSandboxJobSecret :one
SELECT s.environment_id::text AS environment_id, s.key, s.ciphertext, s.version
 FROM sandbox_job_secrets s JOIN project_environments e ON e.id=s.environment_id
 WHERE e.account_id=sqlc.arg(account_id)::text::uuid AND s.id=sqlc.arg(binding_id)::text::uuid
 AND e.slug NOT IN ('production','default');

-- name: RevokeSandboxJobSecret :execrows
DELETE FROM sandbox_job_secrets s USING project_environments e
 WHERE s.environment_id=e.id AND e.account_id=sqlc.arg(account_id)::text::uuid
 AND e.id=sqlc.arg(environment_id)::text::uuid AND e.slug NOT IN ('production','default') AND s.key=sqlc.arg(secret_key)::text;
-- name: SandboxJobUsesSecrets :one
SELECT EXISTS (
    SELECT 1 FROM sandbox_jobs
    WHERE account_id = sqlc.arg(account_id)::text::uuid AND sandbox_id = sqlc.arg(sandbox_id)::text::uuid
      AND request ? 'secret_bindings'
)::boolean AS uses_secrets;

-- name: InsertSandboxCLIApp :execrows
INSERT INTO sandbox_cli_apps (sandbox_id, app_id, issuer_key_id, issued_by_account_session)
SELECT sqlc.arg(session_id)::text::uuid, a.id, nullif(sqlc.arg(issuer_key_id)::text, '')::uuid,
       sqlc.arg(issued_by_account_session)::boolean
  FROM apps a LEFT JOIN orgs o ON o.id = a.org_id
 WHERE a.slug=sqlc.arg(slug)::text AND a.account_id=sqlc.arg(account_id)::text::uuid
   AND a.status <> 'deleted' AND NOT a.sandbox_template
   AND (a.org_id IS NULL OR (o.personal_org AND o.personal_owner_account_id=a.account_id AND NOT o.deleted_pending));

-- name: ResolveSandboxCLI :one
-- Identity comes from a live, physically bound instance on the serving node.
-- An inactive owner retains the sandbox identity but loses delegated app reads.
-- Keep the account predicate in sync with state.Account.Active.
SELECT coalesce(a.id::text, '')::text AS app_id, coalesce(a.slug, '')::text AS slug,
       coalesce(a.status, '')::text AS app_status
  FROM sandbox_sessions sb
  JOIN accounts owner ON owner.id=sb.account_id
  LEFT JOIN sandbox_cli_apps g ON g.sandbox_id=sb.id
  LEFT JOIN apps a ON a.id=g.app_id AND a.account_id=sb.account_id AND a.status <> 'deleted'
   AND owner.status IN ('active', 'past_due') AND owner.abuse_hold_at IS NULL
   AND sb.tenant_id IS NULL AND sb.requires_app_read AND NOT a.sandbox_template
   AND (sb.image_ref IS NULL OR sb.pinned_template_rootfs_key IS NOT NULL OR sb.pinned_registry_rootfs_key IS NOT NULL)
   AND EXISTS (
       SELECT 1 FROM runtime_config_entries
       WHERE config_key='sandbox_cli_app_grants_enabled' AND scope='global' AND scope_id='' AND effective_value='true'::jsonb
   )
   AND (g.issued_by_account_session OR EXISTS (
       SELECT 1 FROM api_keys k JOIN orgs ko ON ko.id=k.org_id
        WHERE k.id=g.issuer_key_id AND k.account_id=sb.account_id
          AND k.status IN ('active', 'grace') AND (k.expires_at IS NULL OR k.expires_at>now())
          AND k.scopes && ARRAY['admin', 'apps:read']::text[]
          AND ko.personal_org AND ko.personal_owner_account_id=sb.account_id AND NOT ko.deleted_pending
   ))
   AND (a.org_id IS NULL OR EXISTS (
       SELECT 1 FROM orgs o WHERE o.id=a.org_id AND o.personal_org
         AND o.personal_owner_account_id=sb.account_id AND NOT o.deleted_pending
   ))
 WHERE sb.id=sqlc.arg(session_id)::text::uuid AND sb.account_id=sqlc.arg(account_id)::text::uuid
   AND (
       (sb.state IN ('ready', 'frozen') AND sb.node_id=sqlc.arg(node_id)::text
          AND sb.instance_id=sqlc.arg(instance_id)::text)
       OR (sb.state IN ('starting', 'resuming') AND sb.placed_node_id=sqlc.arg(node_id)::text
          AND sb.placed_instance_id=sqlc.arg(instance_id)::text)
   )
   AND sb.close_requested_at IS NULL
   -- For persistent sessions expires_at schedules a pause attempt. A VM
   -- that remains ready after a refused pause is still serving the session.
   AND (sb.kind='persistent' OR sb.expires_at>now()) AND sb.lease_expires_at>now();

-- name: ResolveSandboxIdentity :one
-- ADR-20261223213000: the identity a live session may mint tokens for, while
-- the platform allows it and the owner is in good standing. The placement
-- predicate is ResolveSandboxCLI's; only ephemeral sessions have an identity.
SELECT sb.identity_name::text AS identity_name
  FROM sandbox_sessions sb JOIN accounts owner ON owner.id=sb.account_id
 WHERE sb.id=sqlc.arg(session_id)::text::uuid AND sb.account_id=sqlc.arg(account_id)::text::uuid
   AND sb.identity_name IS NOT NULL
   AND ((sb.state IN ('ready', 'frozen') AND sb.node_id=sqlc.arg(node_id)::text AND sb.instance_id=sqlc.arg(instance_id)::text)
     OR (sb.state='starting' AND sb.placed_node_id=sqlc.arg(node_id)::text AND sb.placed_instance_id=sqlc.arg(instance_id)::text))
   AND sb.close_requested_at IS NULL AND sb.expires_at>now() AND sb.lease_expires_at>now()
   AND owner.status IN ('active', 'past_due') AND owner.abuse_hold_at IS NULL
   AND EXISTS (
       SELECT 1 FROM runtime_config_entries
       WHERE config_key='sandbox_identity_enabled' AND scope='global' AND scope_id='' AND effective_value='true'::jsonb
   );

-- name: ResolveSandboxSigning :one
-- ADR-20261226130000: whether a live browser session may have its requests signed,
-- while its owner is in good standing. The placement predicate is
-- ResolveSandboxCLI's.
SELECT EXISTS (
    SELECT 1 FROM sandbox_sessions sb JOIN accounts owner ON owner.id=sb.account_id
     WHERE sb.id=sqlc.arg(session_id)::text::uuid AND sb.account_id=sqlc.arg(account_id)::text::uuid
       AND sb.browser AND sb.browser_signed_requests
       AND ((sb.state IN ('ready', 'frozen') AND sb.node_id=sqlc.arg(node_id)::text AND sb.instance_id=sqlc.arg(instance_id)::text)
         OR (sb.state IN ('starting', 'resuming') AND sb.placed_node_id=sqlc.arg(node_id)::text AND sb.placed_instance_id=sqlc.arg(instance_id)::text))
       AND sb.close_requested_at IS NULL
       AND (sb.kind='persistent' OR sb.expires_at>now()) AND sb.lease_expires_at>now()
       AND owner.status IN ('active', 'past_due') AND owner.abuse_hold_at IS NULL
)::boolean AS allowed;

-- name: SandboxIdentityEnabled :one
SELECT EXISTS (
    SELECT 1 FROM runtime_config_entries
    WHERE config_key='sandbox_identity_enabled' AND scope='global' AND scope_id='' AND effective_value='true'::jsonb
) AS enabled;

-- name: InsertSandboxPrivateApp :execrows
-- ADR-20261223130000 §1: an internal app the session may call, in one
-- environment. The app must be one cli_app could link, or an organization's
-- app that apid checked the caller may read (ADR-20261225075804 §3).
INSERT INTO sandbox_private_apps (sandbox_id, app_id, environment, issuer_key_id, issued_by_account_session)
SELECT sqlc.arg(session_id)::text::uuid, a.id, sqlc.arg(environment)::text, nullif(sqlc.arg(issuer_key_id)::text, '')::uuid,
       sqlc.arg(issued_by_account_session)::boolean
  FROM apps a LEFT JOIN orgs o ON o.id = a.org_id
 WHERE a.slug=sqlc.arg(slug)::text AND a.status <> 'deleted' AND NOT a.sandbox_template
   AND ((a.account_id=sqlc.arg(account_id)::text::uuid
         AND (a.org_id IS NULL OR (o.personal_org AND o.personal_owner_account_id=a.account_id AND NOT o.deleted_pending)))
     OR (a.id::text=ANY(sqlc.arg(readable_org_apps)::text[]) AND NOT o.personal_org AND NOT o.deleted_pending));

-- name: LockSandboxCallerApp :one
-- ADR-20261225075804 §1: an app the session lets in, chosen as
-- InsertSandboxPrivateApp chooses one. The cursor's row lock orders sessions
-- that name the app at once.
WITH app AS (
    SELECT a.id FROM apps a LEFT JOIN orgs o ON o.id = a.org_id
     WHERE a.slug=sqlc.arg(slug)::text AND a.status <> 'deleted' AND NOT a.sandbox_template
       AND ((a.account_id=sqlc.arg(account_id)::text::uuid
             AND (a.org_id IS NULL OR (o.personal_org AND o.personal_owner_account_id=a.account_id AND NOT o.deleted_pending)))
         OR (a.id::text=ANY(sqlc.arg(readable_org_apps)::text[]) AND NOT o.personal_org AND NOT o.deleted_pending))
)
INSERT INTO sandbox_private_caller_cursors AS c (app_id, last_index)
SELECT app.id, sqlc.arg(max_index)::integer FROM app
ON CONFLICT (app_id) DO UPDATE SET last_index = c.last_index
RETURNING c.app_id::text AS app_id;

-- name: TakeSandboxCallerAddress :one
-- Moves the locked cursor to the next address after it, around the range,
-- that neither a session that has not ended nor an app of the account holds.
-- Apps hold one from before the address block was split; a deleted one gives
-- it up after a day, as in allocate_app_service_address_index.
UPDATE sandbox_private_caller_cursors c SET last_index=free.address_index
  FROM (
    SELECT i.address_index
      FROM sandbox_private_caller_cursors cur JOIN apps a ON a.id=cur.app_id
     CROSS JOIN LATERAL (
        SELECT sqlc.arg(min_index)::integer + (cur.last_index - sqlc.arg(min_index)::integer + step)
                 % (sqlc.arg(max_index)::integer - sqlc.arg(min_index)::integer + 1) AS address_index, step
          FROM generate_series(1, sqlc.arg(max_index)::integer - sqlc.arg(min_index)::integer + 1) AS step
     ) i
     WHERE cur.app_id=sqlc.arg(app_id)::text::uuid
       AND NOT EXISTS (
           SELECT 1 FROM sandbox_private_callers p JOIN sandbox_sessions sb ON sb.id=p.sandbox_id
            WHERE p.app_id=cur.app_id AND p.address_index=i.address_index AND sb.state NOT IN ('closed', 'expired', 'failed'))
       AND NOT EXISTS (
           SELECT 1 FROM apps held WHERE held.account_id=a.account_id AND held.service_address_index=i.address_index
              AND NOT (held.status='deleted' AND coalesce(held.deleted_at, '-infinity'::timestamptz) < now() - interval '24 hours'))
     ORDER BY i.step LIMIT 1
  ) free
 WHERE c.app_id=sqlc.arg(app_id)::text::uuid
RETURNING c.last_index;

-- name: FreeSandboxCallerAddress :execrows
-- Gives up the address an ended session held at the app.
DELETE FROM sandbox_private_callers p USING sandbox_sessions sb
 WHERE p.app_id=sqlc.arg(app_id)::text::uuid AND p.address_index=sqlc.arg(address_index)::integer
   AND sb.id=p.sandbox_id AND sb.state IN ('closed', 'expired', 'failed');

-- name: InsertSandboxPrivateCaller :exec
INSERT INTO sandbox_private_callers (sandbox_id, app_id, environment, address_index, issuer_key_id, issued_by_account_session)
VALUES (sqlc.arg(session_id)::text::uuid, sqlc.arg(app_id)::text::uuid, sqlc.arg(environment)::text, sqlc.arg(address_index)::integer,
        nullif(sqlc.arg(issuer_key_id)::text, '')::uuid, sqlc.arg(issued_by_account_session)::boolean);

-- name: SandboxPrivateCallers :many
SELECT a.slug, p.environment
  FROM sandbox_private_callers p JOIN apps a ON a.id=p.app_id
 WHERE p.sandbox_id=sqlc.arg(session_id)::text::uuid AND a.status <> 'deleted'
 ORDER BY a.slug, p.environment;

-- name: ResolveSandboxCaller :one
-- ADR-20261225075804 §1: the live session an app's environment may
-- connect to, by the address it dialled or by the session's id. Keep the owner
-- and issuer predicates in sync with ResolveSandboxPrivate. The caller of this
-- query still checks the app's own setting and an organization membership.
-- A placement whose lease has lapsed is not returned: its VM may be gone or
-- another session's.
SELECT sb.id::text AS sandbox_id, sb.account_id::text AS account_id, p.address_index, sb.state,
       coalesce(CASE WHEN sb.lease_expires_at>now() THEN sb.node_id END, '')::text AS node_id,
       coalesce(CASE WHEN sb.lease_expires_at>now() THEN sb.instance_id END, '')::text AS instance_id
  FROM sandbox_private_callers p
  JOIN sandbox_sessions sb ON sb.id=p.sandbox_id
  JOIN accounts owner ON owner.id=sb.account_id
  JOIN apps a ON a.id=p.app_id
  LEFT JOIN orgs o ON o.id=a.org_id
 WHERE p.app_id=sqlc.arg(app_id)::text::uuid AND p.environment=sqlc.arg(environment)::text
   AND (p.address_index=sqlc.arg(address_index)::integer OR p.sandbox_id=nullif(sqlc.arg(session_id)::text, '')::uuid)
   AND a.status <> 'deleted' AND NOT a.sandbox_template
   AND owner.status IN ('active', 'past_due') AND owner.abuse_hold_at IS NULL
   AND sb.requires_app_read AND sb.close_requested_at IS NULL AND sb.state NOT IN ('closed', 'expired', 'failed')
   AND (sb.kind='persistent' OR sb.expires_at>now())
   AND (sb.tenant_id IS NULL OR EXISTS (
       SELECT 1 FROM platform_tenants t WHERE t.id=sb.tenant_id AND t.account_id=sb.account_id AND t.status='active'))
   AND (p.issued_by_account_session OR EXISTS (
       SELECT 1 FROM api_keys k JOIN orgs ko ON ko.id=k.org_id
        WHERE k.id=p.issuer_key_id AND k.account_id=sb.account_id
          AND k.status IN ('active', 'grace') AND (k.expires_at IS NULL OR k.expires_at>now())
          AND k.scopes && ARRAY['admin', 'apps:read']::text[]
          AND ko.personal_org AND ko.personal_owner_account_id=sb.account_id AND NOT ko.deleted_pending
          AND (a.org_id IS NULL OR o.personal_org OR k.label=ANY(sqlc.arg(person_key_labels)::text[]))
   ))
   AND CASE WHEN a.org_id IS NULL THEN a.account_id=sb.account_id
            WHEN o.personal_org THEN a.account_id=sb.account_id AND o.personal_owner_account_id=sb.account_id AND NOT o.deleted_pending
            ELSE sb.tenant_id IS NULL AND NOT o.deleted_pending END;

-- name: SandboxPrivateGroupUse :one
-- The group's sessions that have not ended, and whether one holds the name.
-- The account's lock is held, so the answer stands until the insert. A
-- platform tenant's groups are its own.
SELECT count(*)::integer AS members, coalesce(bool_or(m.name=sqlc.arg(name)::text), false)::boolean AS name_taken
  FROM sandbox_private_members m JOIN sandbox_sessions sb ON sb.id=m.sandbox_id
 WHERE m.account_id=sqlc.arg(account_id)::text::uuid AND m.group_name=sqlc.arg(group_name)::text
   AND sb.tenant_id IS NOT DISTINCT FROM nullif(sqlc.arg(tenant_id)::text, '')::uuid
   AND sb.state NOT IN ('closed', 'expired', 'failed');

-- name: InsertSandboxPrivateMember :exec
INSERT INTO sandbox_private_members (sandbox_id, account_id, group_name, name)
VALUES (sqlc.arg(session_id)::text::uuid, sqlc.arg(account_id)::text::uuid, sqlc.arg(group_name)::text, sqlc.arg(name)::text);

-- name: SandboxPrivateApps :many
SELECT a.slug, p.environment
  FROM sandbox_private_apps p JOIN apps a ON a.id=p.app_id
 WHERE p.sandbox_id=sqlc.arg(session_id)::text::uuid AND a.status <> 'deleted'
 ORDER BY a.slug, p.environment;

-- name: SandboxPrivateMember :one
SELECT group_name, name FROM sandbox_private_members WHERE sandbox_id=sqlc.arg(session_id)::text::uuid;

-- name: ResolveSandboxPrivate :one
-- ADR-20261223130000 §3: what a live session's private dial may reach. No
-- row means the instance on the node is not the session's. An empty app_id
-- or peer_id means it was not given that app or has no such peer. Keep the
-- placement, owner and issuer predicates in sync with ResolveSandboxCLI. An
-- organization's app also needs the owner's membership, and a tenant's session
-- the app's tenant setting; the gateway checks both (ADR-20261225075804
-- §2 and §3).
SELECT coalesce(a.id::text, '')::text AS app_id, coalesce(peer.id::text, '')::text AS peer_id,
       coalesce(peer.state, '')::text AS peer_state, coalesce(peer.node_id, '')::text AS peer_node_id,
       coalesce(peer.instance_id, '')::text AS peer_instance_id, coalesce(sb.tenant_id::text, '')::text AS tenant_id
  FROM sandbox_sessions sb
  JOIN accounts owner ON owner.id=sb.account_id
  LEFT JOIN apps a ON a.slug=sqlc.arg(app_slug)::text AND a.status <> 'deleted'
   AND NOT a.sandbox_template
   AND owner.status IN ('active', 'past_due') AND owner.abuse_hold_at IS NULL
   AND sb.requires_app_read
   AND (sb.tenant_id IS NULL OR EXISTS (
       SELECT 1 FROM platform_tenants t WHERE t.id=sb.tenant_id AND t.account_id=sb.account_id AND t.status='active'))
   AND EXISTS (
       SELECT 1 FROM sandbox_private_apps g
        WHERE g.sandbox_id=sb.id AND g.app_id=a.id AND g.environment=sqlc.arg(environment)::text
          AND (g.issued_by_account_session OR EXISTS (
              SELECT 1 FROM api_keys k JOIN orgs ko ON ko.id=k.org_id
               WHERE k.id=g.issuer_key_id AND k.account_id=sb.account_id
                 AND k.status IN ('active', 'grace') AND (k.expires_at IS NULL OR k.expires_at>now())
                 AND k.scopes && ARRAY['admin', 'apps:read']::text[]
                 AND ko.personal_org AND ko.personal_owner_account_id=sb.account_id AND NOT ko.deleted_pending
                 AND (k.label=ANY(sqlc.arg(person_key_labels)::text[]) OR a.org_id IS NULL OR EXISTS (
                     SELECT 1 FROM orgs po WHERE po.id=a.org_id AND po.personal_org))
          ))
   )
   AND CASE WHEN a.org_id IS NULL THEN a.account_id=sb.account_id
            ELSE EXISTS (
       SELECT 1 FROM orgs o WHERE o.id=a.org_id AND NOT o.deleted_pending
         AND (NOT o.personal_org AND sb.tenant_id IS NULL
           OR o.personal_org AND o.personal_owner_account_id=sb.account_id AND a.account_id=sb.account_id)
   ) END
  LEFT JOIN sandbox_private_members me ON me.sandbox_id=sb.id
  LEFT JOIN LATERAL (
      SELECT t.id, t.state, t.node_id, t.instance_id
        FROM sandbox_private_members m JOIN sandbox_sessions t ON t.id=m.sandbox_id
       WHERE m.account_id=sb.account_id AND m.group_name=me.group_name AND m.name=sqlc.arg(peer_name)::text
         AND t.account_id=sb.account_id AND t.tenant_id IS NOT DISTINCT FROM sb.tenant_id
         -- A session holding app data opens itself only to its like.
         AND (sb.requires_app_read OR NOT t.requires_app_read)
         -- One holding a connector's services opens itself only to sessions
         -- that hold them too (ADR-20261226073706 §4).
         AND NOT EXISTS (
             SELECT 1 FROM sandbox_private_services ts
              WHERE ts.sandbox_id=t.id AND NOT EXISTS (
                  SELECT 1 FROM sandbox_private_services ms
                   WHERE ms.sandbox_id=sb.id AND ms.connector_id=ts.connector_id AND ms.service=ts.service))
         AND t.close_requested_at IS NULL AND t.state NOT IN ('closed', 'expired', 'failed')
         AND owner.status IN ('active', 'past_due') AND owner.abuse_hold_at IS NULL
       LIMIT 1
  ) peer ON true
 WHERE sb.id=sqlc.arg(session_id)::text::uuid AND sb.account_id=sqlc.arg(account_id)::text::uuid
   AND (
       (sb.state IN ('ready', 'frozen') AND sb.node_id=sqlc.arg(node_id)::text
          AND sb.instance_id=sqlc.arg(instance_id)::text)
       OR (sb.state IN ('starting', 'resuming') AND sb.placed_node_id=sqlc.arg(node_id)::text
          AND sb.placed_instance_id=sqlc.arg(instance_id)::text)
   )
   AND sb.close_requested_at IS NULL
   AND (sb.kind='persistent' OR sb.expires_at>now()) AND sb.lease_expires_at>now();

-- name: CreateSandboxConnector :one
-- ADR-20261226073706 §1: apid registers a connector under the account's lock.
INSERT INTO sandbox_connectors (account_id, name, token_sha256)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(name)::text, sqlc.arg(token_sha256)::bytea)
RETURNING id::text AS id, name, created_at;

-- name: CountSandboxConnectors :one
SELECT count(*)::integer FROM sandbox_connectors WHERE account_id=sqlc.arg(account_id)::text::uuid;

-- name: ListSandboxConnectors :many
SELECT id::text AS id, name, created_at FROM sandbox_connectors
 WHERE account_id=sqlc.arg(account_id)::text::uuid ORDER BY name;

-- name: DeleteSandboxConnector :execrows
-- Sessions that hold its services keep running without them.
DELETE FROM sandbox_connectors WHERE account_id=sqlc.arg(account_id)::text::uuid AND name=sqlc.arg(name)::text;

-- name: SandboxConnectorByToken :one
-- The relay's check of a connector's token, on connect and while connected.
SELECT c.id::text AS id, c.account_id::text AS account_id
  FROM sandbox_connectors c JOIN accounts a ON a.id=c.account_id
 WHERE c.token_sha256=sqlc.arg(token_sha256)::bytea
   AND a.status IN ('active', 'past_due') AND a.abuse_hold_at IS NULL;

-- name: InsertSandboxPrivateService :execrows
INSERT INTO sandbox_private_services (sandbox_id, connector_id, service, issuer_key_id, issued_by_account_session)
SELECT sqlc.arg(session_id)::text::uuid, c.id, sqlc.arg(service)::text, nullif(sqlc.arg(issuer_key_id)::text, '')::uuid,
       sqlc.arg(issued_by_account_session)::boolean
  FROM sandbox_connectors c
 WHERE c.account_id=sqlc.arg(account_id)::text::uuid AND c.name=sqlc.arg(connector)::text;

-- name: SandboxPrivateServices :many
SELECT c.name AS connector, p.service
  FROM sandbox_private_services p JOIN sandbox_connectors c ON c.id=p.connector_id
 WHERE p.sandbox_id=sqlc.arg(session_id)::text::uuid
 ORDER BY c.name, p.service;

-- name: AuthorizeSandboxConnectorDial :execrows
-- ADR-20261226073706 §3: gatewayd-internal writes a ticket for one connection
-- of a live session to a service it was given. No row means it may not. Keep
-- the placement, owner and issuer predicates in sync with
-- ResolveSandboxPrivate.
INSERT INTO sandbox_connector_dials (ticket_sha256, connector_id, sandbox_id, service, expires_at)
SELECT sqlc.arg(ticket_sha256)::bytea, c.id, sb.id, g.service, now() + make_interval(secs => sqlc.arg(ttl_sec)::integer)
  FROM sandbox_sessions sb
  JOIN accounts owner ON owner.id=sb.account_id
  JOIN sandbox_connectors c ON c.account_id=sb.account_id AND c.name=sqlc.arg(connector)::text
  JOIN sandbox_private_services g ON g.sandbox_id=sb.id AND g.connector_id=c.id AND g.service=sqlc.arg(service)::text
 WHERE sb.id=sqlc.arg(session_id)::text::uuid AND sb.account_id=sqlc.arg(account_id)::text::uuid
   AND owner.status IN ('active', 'past_due') AND owner.abuse_hold_at IS NULL
   AND sb.tenant_id IS NULL AND sb.requires_app_read
   AND (g.issued_by_account_session OR EXISTS (
       SELECT 1 FROM api_keys k JOIN orgs ko ON ko.id=k.org_id
        WHERE k.id=g.issuer_key_id AND k.account_id=sb.account_id
          AND k.status IN ('active', 'grace') AND (k.expires_at IS NULL OR k.expires_at>now())
          AND k.scopes && ARRAY['admin', 'apps:read']::text[]
          AND ko.personal_org AND ko.personal_owner_account_id=sb.account_id AND NOT ko.deleted_pending))
   AND (
       (sb.state IN ('ready', 'frozen') AND sb.node_id=sqlc.arg(node_id)::text
          AND sb.instance_id=sqlc.arg(instance_id)::text)
       OR (sb.state IN ('starting', 'resuming') AND sb.placed_node_id=sqlc.arg(node_id)::text
          AND sb.placed_instance_id=sqlc.arg(instance_id)::text)
   )
   AND sb.close_requested_at IS NULL
   AND (sb.kind='persistent' OR sb.expires_at>now()) AND sb.lease_expires_at>now();

-- name: InsertSandboxMCPGrant :exec
INSERT INTO sandbox_mcp_grants (sandbox_id, servers, calls_per_day, issuer_key_id, issued_by_account_session, calls_day)
VALUES (sqlc.arg(session_id)::text::uuid, sqlc.arg(servers)::jsonb, sqlc.arg(calls_per_day)::integer,
        nullif(sqlc.arg(issuer_key_id)::text, '')::uuid, sqlc.arg(issued_by_account_session)::boolean,
        (now() AT TIME ZONE 'UTC')::date);

-- name: SandboxMCPGrant :one
SELECT servers, calls_per_day FROM sandbox_mcp_grants WHERE sandbox_id=sqlc.arg(session_id)::text::uuid;

-- name: LiveSandboxMCPGrant :one
-- What the session on this instance may call now. No row means nothing. The
-- key that allowed it must still be able to: its scopes are those of creating
-- an agent that uses the same servers. Keep the placement, owner and issuer
-- predicates in sync with AuthorizeSandboxConnectorDial.
SELECT g.servers, g.calls_per_day, owner.plan, coalesce(sb.tenant_id::text, '')::text AS tenant_id
  FROM sandbox_sessions sb
  JOIN accounts owner ON owner.id=sb.account_id
  JOIN sandbox_mcp_grants g ON g.sandbox_id=sb.id
 WHERE sb.id=sqlc.arg(session_id)::text::uuid AND sb.account_id=sqlc.arg(account_id)::text::uuid
   AND owner.status IN ('active', 'past_due') AND owner.abuse_hold_at IS NULL
   AND sb.requires_app_read
   AND (sb.tenant_id IS NULL OR EXISTS (
       SELECT 1 FROM platform_tenants t WHERE t.id=sb.tenant_id AND t.account_id=sb.account_id AND t.status='active'))
   AND (g.issued_by_account_session OR EXISTS (
       SELECT 1 FROM api_keys k JOIN orgs ko ON ko.id=k.org_id
        WHERE k.id=g.issuer_key_id AND k.account_id=sb.account_id
          AND k.status IN ('active', 'grace') AND (k.expires_at IS NULL OR k.expires_at>now())
          AND k.scopes && ARRAY['admin', 'deploy:write']::text[]
          AND ko.personal_org AND ko.personal_owner_account_id=sb.account_id AND NOT ko.deleted_pending))
   AND (
       (sb.state IN ('ready', 'frozen') AND sb.instance_id=sqlc.arg(instance_id)::text)
       OR (sb.state IN ('starting', 'resuming') AND sb.placed_instance_id=sqlc.arg(instance_id)::text)
   )
   AND sb.close_requested_at IS NULL
   AND (sb.kind='persistent' OR sb.expires_at>now()) AND sb.lease_expires_at>now();

-- name: ReserveSandboxMCPCall :execrows
-- Counts one call in the UTC day; no row means the day's calls are used.
UPDATE sandbox_mcp_grants
   SET calls_count=CASE WHEN calls_day=(now() AT TIME ZONE 'UTC')::date THEN calls_count+1 ELSE 1 END,
       calls_day=(now() AT TIME ZONE 'UTC')::date
 WHERE sandbox_id=sqlc.arg(session_id)::text::uuid
   AND (calls_day<>(now() AT TIME ZONE 'UTC')::date OR calls_count<sqlc.arg(budget)::integer);

-- name: CountRefusedSandboxMCPCall :exec
UPDATE sandbox_mcp_grants SET refused_calls=refused_calls+1 WHERE sandbox_id=sqlc.arg(session_id)::text::uuid;

-- name: PruneSandboxConnectorDials :exec
-- Tickets are single use and seconds long; a minute covers clock skew.
DELETE FROM sandbox_connector_dials WHERE expires_at < now() - interval '1 minute';

-- name: SandboxConnectorDialByTicket :one
SELECT d.connector_id::text AS connector_id, c.account_id::text AS account_id, coalesce(d.sandbox_id::text, '')::text AS sandbox_id,
  coalesce(d.agent_run_id::text, '')::text AS agent_run_id, d.service, d.expires_at
  FROM sandbox_connector_dials d JOIN sandbox_connectors c ON c.id=d.connector_id
 WHERE d.ticket_sha256=sqlc.arg(ticket_sha256)::bytea AND d.expires_at>now();

-- name: AgentRunPrivateAccess :one
-- ADR-20261230130000 §3: what the live run in the node's instance may reach
-- privately, and what it has done so far. No row means the instance is not
-- the run's, or the run may reach nothing: a run for a platform tenant and a
-- fan-out's judge and test have no private access. An empty app_id means the
-- account has no such app; the app's own setting is the gateway's to check.
SELECT ag.name AS agent_name, coalesce(v.capability_policy->'private', '{}'::jsonb)::jsonb AS private,
  (CASE WHEN r.input_untrusted THEN sqlc.arg(taint_input)::text WHEN r.github_repository IS NOT NULL THEN sqlc.arg(taint_github)::text
        ELSE coalesce(s.taint_source, '') END)::text AS taint_source,
  (s.acted_at IS NOT NULL)::boolean AS acted, coalesce(a.id::text, '')::text AS app_id
 FROM agent_runs r JOIN accounts owner ON owner.id=r.account_id JOIN agents ag ON ag.id=r.agent_id
  JOIN agent_versions v ON v.agent_id=r.agent_id AND v.version=r.agent_version
  LEFT JOIN agent_run_capability_summaries s ON s.run_id=r.id
  LEFT JOIN (apps a LEFT JOIN orgs o ON o.id=a.org_id) ON a.slug=sqlc.arg(app_slug)::text AND a.account_id=r.account_id
   AND a.status <> 'deleted' AND NOT a.sandbox_template
   AND (a.org_id IS NULL OR (o.personal_org AND o.personal_owner_account_id=a.account_id AND NOT o.deleted_pending))
 WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.account_id=sqlc.arg(account_id)::text::uuid
  AND r.node_id=sqlc.arg(node_id)::text AND r.instance_id=sqlc.arg(instance_id)::text AND r.tenant_id IS NULL
  AND r.state='running' AND r.lease_expires_at > clock_timestamp() AND r.cancel_requested_at IS NULL
  AND owner.status IN ('active', 'past_due') AND owner.abuse_hold_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM agent_run_overrides ov WHERE ov.run_id=r.id AND (ov.models_only OR ov.test_command IS NOT NULL));

-- name: MarkAgentRunPrivateAccess :one
-- Records, before the call is made, that the run may change something or is
-- about to read what an outsider may have written. The run's row lock orders
-- this with a restart, as a tool call's count does (ADR-20261224110000): no
-- row means the run no longer runs there. first_taint says this call is what
-- brought the outside content.
WITH live AS (
  SELECT r.id, r.account_id FROM agent_runs r
   WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.account_id=sqlc.arg(account_id)::text::uuid
    AND r.node_id=sqlc.arg(node_id)::text AND r.instance_id=sqlc.arg(instance_id)::text
    AND r.state='running' AND r.lease_expires_at > clock_timestamp() AND r.cancel_requested_at IS NULL
   FOR UPDATE
), prior AS (
  SELECT s.taint_source FROM agent_run_capability_summaries s JOIN live ON live.id=s.run_id
), marked AS (
  INSERT INTO agent_run_capability_summaries AS s (run_id, account_id, tainted_at, taint_source, acted_at)
  SELECT id, account_id, CASE WHEN sqlc.arg(taint_source)::text <> '' THEN now() END, nullif(sqlc.arg(taint_source)::text, ''),
    CASE WHEN sqlc.arg(acts)::boolean THEN now() END FROM live
  ON CONFLICT (run_id) DO UPDATE SET acted_at=coalesce(s.acted_at, excluded.acted_at),
    tainted_at=CASE WHEN s.taint_source IS NULL THEN excluded.tainted_at ELSE s.tainted_at END,
    taint_source=coalesce(s.taint_source, excluded.taint_source)
  RETURNING 1
)
SELECT (sqlc.arg(taint_source)::text <> '' AND NOT EXISTS (SELECT 1 FROM prior WHERE taint_source IS NOT NULL))::boolean AS first_taint
  FROM marked;

-- name: AppendAgentRunTaintEvent :exec
SELECT append_agent_run_event(sqlc.arg(run_id)::text::uuid, sqlc.arg(account_id)::text::uuid, 'tainted',
  jsonb_build_object('tool', sqlc.arg(source)::text), sqlc.arg(max_events)::bigint);

-- name: InsertAgentRunConnectorDial :execrows
-- A gateway's ticket for one connection of a run, after AgentRunPrivateAccess
-- allowed it.
INSERT INTO sandbox_connector_dials (ticket_sha256, connector_id, agent_run_id, service, expires_at)
SELECT sqlc.arg(ticket_sha256)::bytea, c.id, sqlc.arg(run_id)::text::uuid, sqlc.arg(service)::text,
  now() + make_interval(secs => sqlc.arg(ttl_sec)::integer)
  FROM sandbox_connectors c WHERE c.account_id=sqlc.arg(account_id)::text::uuid AND c.name=sqlc.arg(connector)::text;

-- name: SandboxCLIAppGrantsEnabled :one
SELECT EXISTS (
    SELECT 1 FROM runtime_config_entries
    WHERE config_key='sandbox_cli_app_grants_enabled' AND scope='global' AND scope_id='' AND effective_value='true'::jsonb
) AS enabled;

-- ADR-20261210083758 §3: an extract action's model call. agentd inserts
-- the row when the guest has read the page, outboundd's worker claims it and
-- writes the answer, and agentd ends the action and deletes the row.

-- name: InsertSandboxExtraction :execrows
-- agentd hands a running extract action's page to outboundd, under its
-- session's lease. A repeat (agentd retrying) inserts nothing.
INSERT INTO sandbox_extractions (action_id, session_id, account_id, integration_id, model, schema, instruction,
  page_url, page_title, page_text, page_truncated)
SELECT a.id, a.session_id, a.account_id, sqlc.arg(integration_id)::text::uuid, sqlc.arg(model)::text, sqlc.arg(schema)::jsonb,
  sqlc.arg(instruction)::text, sqlc.arg(page_url)::text, sqlc.arg(page_title)::text, sqlc.arg(page_text)::text,
  sqlc.arg(page_truncated)::boolean
 FROM sandbox_actions a JOIN sandbox_sessions sb ON sb.id = a.session_id
 WHERE a.id = sqlc.arg(action_id)::text::uuid AND a.state = 'running' AND a.kind = 'extract'
 AND sb.lease_token = sqlc.arg(lease_token)::text
ON CONFLICT (action_id) DO NOTHING;

-- name: NotifySandboxExtractionCreated :exec
SELECT pg_notify('sandbox_extraction_created', sqlc.arg(action_id)::text);

-- name: ClaimSandboxExtraction :one
-- outboundd's worker claims the oldest pending extraction.
UPDATE sandbox_extractions e SET state = 'running', claimed_at = now()
 WHERE e.action_id = (SELECT p.action_id FROM sandbox_extractions p WHERE p.state = 'pending'
   ORDER BY p.created_at LIMIT 1 FOR UPDATE SKIP LOCKED)
RETURNING e.action_id::text AS action_id, e.session_id::text AS session_id, e.account_id::text AS account_id,
  e.integration_id::text AS integration_id, e.model, e.schema, e.instruction, e.page_url, e.page_title, e.page_text,
  e.page_truncated, e.created_at;

-- name: CompleteSandboxExtraction :one
-- outboundd's worker writes a claimed extraction's data or error and usage.
UPDATE sandbox_extractions SET state = 'done', finished_at = now(), data = sqlc.narg(data)::jsonb,
  error_code = sqlc.narg(error_code)::text, error_detail = sqlc.narg(error_detail)::text,
  ai_request_id = sqlc.narg(ai_request_id)::text, input_tokens = sqlc.arg(input_tokens)::bigint,
  output_tokens = sqlc.arg(output_tokens)::bigint, calls = sqlc.arg(calls)::integer
 WHERE action_id = sqlc.arg(action_id)::text::uuid AND state = 'running'
RETURNING session_id::text AS session_id;

-- name: NotifySandboxExtractionDone :exec
SELECT pg_notify('sandbox_extraction_done', sqlc.arg(session_id)::text);

-- name: SandboxExtractionsToEnd :many
-- agentd's extractions to end for its sessions: done ones, and ones older
-- than the timeout, which end as timed out (§3).
SELECT e.action_id::text AS action_id, e.session_id::text AS session_id, e.state, e.data, coalesce(e.error_code, '')::text AS error_code,
  coalesce(e.error_detail, '')::text AS error_detail, coalesce(e.ai_request_id, '')::text AS ai_request_id,
  e.integration_id::text AS integration_id, e.model, e.page_url, e.page_title, e.page_truncated,
  e.input_tokens, e.output_tokens, e.calls
 FROM sandbox_extractions e
 WHERE e.session_id = ANY(sqlc.arg(session_ids)::text[]::uuid[])
 AND (e.state = 'done' OR e.created_at < now() - make_interval(secs => sqlc.arg(timeout_sec)::integer))
 ORDER BY e.created_at;

-- name: DeleteSandboxExtraction :exec
DELETE FROM sandbox_extractions WHERE action_id = sqlc.arg(action_id)::text::uuid;

-- name: SandboxExtractionExists :one
SELECT EXISTS (SELECT 1 FROM sandbox_extractions WHERE action_id = sqlc.arg(action_id)::text::uuid)::boolean;

-- name: SweepOrphanSandboxExtractions :execrows
-- Deletes extractions whose action ended without agentd deleting them (its
-- session ended another way), and any older than an hour: page text never
-- outlives its action (ADR-20261210083758 §3).
DELETE FROM sandbox_extractions e USING sandbox_actions a
 WHERE a.id = e.action_id AND (a.state = 'done' OR e.created_at < now() - interval '1 hour');

-- name: UpdateSandboxSessionNetwork :one
-- ADR-20261210094342 §1–§3: apid replaces a live session's domain policy
-- and, when replace_credentials, its brokered credentials, and bumps
-- network_revision for agentd. A session whose VM is booting or running on
-- a node that does not apply live updates is left alone (no row), and so is
-- one whose revision moved since apid read it: the change was built from an
-- older policy and would undo the newer one. A change that gives a booting or
-- running VM credentials also needs a VM that can take a broker. The VM's
-- flags hold only under the lease that recorded them (network_live_lease).
-- A pausing VM may still run on if its pause is refused, so it counts as
-- running.
UPDATE sandbox_sessions SET egress_allow=sqlc.narg(egress_allow)::text[], egress_deny=sqlc.narg(egress_deny)::text[],
  egress_report_allow=sqlc.narg(egress_report_allow)::text[], egress_report_deny=sqlc.narg(egress_report_deny)::text[],
  network_policy_id=sqlc.narg(network_policy_id)::text::uuid, network_policy_revision=sqlc.arg(network_policy_revision)::bigint,
  own_egress_allow=sqlc.narg(own_egress_allow)::text[], own_egress_deny=sqlc.narg(own_egress_deny)::text[],
  own_egress_report=sqlc.arg(own_egress_report)::boolean,
  credentials_sealed=CASE WHEN sqlc.arg(replace_credentials)::boolean THEN sqlc.narg(credentials_sealed)::bytea ELSE credentials_sealed END,
  credentials_set=CASE WHEN sqlc.arg(replace_credentials)::boolean THEN sqlc.narg(credentials_set)::text::uuid ELSE credentials_set END,
  credentials=CASE WHEN sqlc.arg(replace_credentials)::boolean THEN sqlc.narg(credentials)::jsonb ELSE credentials END,
  network_revision=network_revision+1, updated_at=now()
 WHERE id=sqlc.arg(session_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid
 AND state IN ('queued','starting','ready','frozen','pausing','paused','resuming')
 AND (state NOT IN ('starting','resuming','ready','frozen','pausing') OR (network_live_update AND network_live_lease = lease_token))
 AND network_revision=sqlc.arg(expected_revision)::bigint
 AND (NOT sqlc.arg(adds_credentials)::boolean OR state NOT IN ('starting','resuming','ready','frozen','pausing')
   OR (network_credentials_update AND network_live_lease = lease_token))
RETURNING network_revision, state;

-- name: GetSandboxSessionNetworkState :one
-- ADR-20261210094342 §2: what apid waits on after a change. The VM's flags
-- hold only under the lease that recorded them.
SELECT state, network_revision, network_applied_revision,
  coalesce(network_live_update AND network_live_lease = lease_token, false)::boolean AS network_live_update,
  coalesce(network_credentials_update AND network_live_lease = lease_token, false)::boolean AS network_credentials_update,
  coalesce(network_ipv6 AND network_live_lease = lease_token, false)::boolean AS network_ipv6,
  (egress_proxy_id IS NOT NULL)::boolean AS egress_proxied
 FROM sandbox_sessions WHERE id=sqlc.arg(session_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid;

-- name: GetSandboxSessionNetworkPolicy :one
-- ADR-20261210094342 §3: the policy agentd sends a running session's VM.
SELECT network_revision, coalesce(egress_allow, '{}')::text[] AS egress_allow, coalesce(egress_deny, '{}')::text[] AS egress_deny,
  coalesce(credentials_sealed, ''::bytea)::bytea AS credentials_sealed, coalesce(credentials_set::text, '')::text AS credentials_set
 FROM sandbox_sessions WHERE id=sqlc.arg(session_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text;

-- name: MarkSandboxSessionNetworkApplied :execrows
-- ADR-20261210094342 §3: the revision the session's VM runs; it only rises.
UPDATE sandbox_sessions SET network_applied_revision=greatest(network_applied_revision, least(sqlc.arg(revision)::bigint, network_revision)),
  updated_at=now()
 WHERE id=sqlc.arg(session_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text;

-- name: SetSandboxSessionNetworkLive :execrows
-- ADR-20261210094342 §3: whether the VM's node applies live network updates.
-- network_credentials_update: whether it can also take brokered credentials.
-- network_ipv6: whether it has IPv6 egress (ADR-20261213134629).
UPDATE sandbox_sessions SET network_live_update=sqlc.arg(live)::boolean,
  network_credentials_update=sqlc.arg(credentials)::boolean, network_ipv6=sqlc.arg(ipv6)::boolean,
  network_live_lease=lease_token, updated_at=now()
 WHERE id=sqlc.arg(session_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text;

-- name: UpdateSandboxSessionRequestRules :one
-- ADR-20261214102716 §3: apid replaces a running browser session's request
-- rules and bumps their revision; the request_rules action it queues
-- carries that revision to the guest. Only a VM that is up takes a change
-- (frozen is woken by the action); no row otherwise.
UPDATE sandbox_sessions SET browser_request_rules=sqlc.narg(rules)::jsonb,
  browser_request_rules_revision=browser_request_rules_revision+1, updated_at=now()
 WHERE id=sqlc.arg(session_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid
 AND browser AND desktop_resolution IS NULL AND state IN ('ready','frozen')
RETURNING browser_request_rules_revision;

-- name: MarkSandboxSessionRequestRulesApplied :execrows
-- ADR-20261214102716 §3: the revision the session's guest runs; it only
-- rises, and never past the stored one.
UPDATE sandbox_sessions SET browser_request_rules_applied=greatest(browser_request_rules_applied,
  least(sqlc.arg(revision)::bigint, browser_request_rules_revision)), updated_at=now()
 WHERE id=sqlc.arg(session_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text;

-- name: GetSandboxCheckpointSource :one
-- ADR-20261209094558 §1.1: the session a checkpoint names, locked so the
-- checkpoint sees one state.
SELECT sb.state, (sb.task_kind IS NOT NULL)::boolean AS is_task,
  (sb.close_requested_at IS NOT NULL)::boolean AS close_requested
 FROM sandbox_sessions sb WHERE sb.id=sqlc.arg(session_id)::text::uuid AND sb.account_id=sqlc.arg(account_id)::text::uuid
 FOR UPDATE OF sb;

-- name: CountSandboxCheckpoints :one
-- An account's checkpoints (SandboxCheckpointsMax), failed ones too: each
-- keeps its name until deleted. A tool version's own are not the account's
-- (ADR-20261218142233 §10).
SELECT count(*)::bigint FROM sandbox_checkpoints WHERE account_id=sqlc.arg(account_id)::text::uuid AND deleted_at IS NULL
 AND tool_version_id IS NULL;

-- name: InsertSandboxCheckpoint :one
-- A checkpoint takes its source session's shape and waits, saving, for the
-- capture agentd records.
INSERT INTO sandbox_checkpoints (account_id, name, source_session_id, labels, kind, preset, ram_mb, vcpu, network_mode,
  volume_gb, browser, docker, image_ref, tool_version_id)
SELECT src.account_id, sqlc.arg(name)::text, src.id, sqlc.arg(labels)::jsonb, src.kind, src.preset, src.ram_mb, src.vcpu,
  src.network_mode, src.volume_gb, src.browser, src.docker, src.image_ref, NULLIF(sqlc.arg(tool_version_id)::text, '')::uuid
 FROM sandbox_sessions src WHERE src.id=sqlc.arg(source_id)::text::uuid AND src.account_id=sqlc.arg(account_id)::text::uuid
ON CONFLICT (account_id, name) WHERE deleted_at IS NULL DO NOTHING
RETURNING id::text AS id;

-- name: RequestSandboxCheckpoint :execrows
-- A running source's checkpoint capture is agentd's: apid records the
-- request.
UPDATE sandbox_sessions SET checkpoint_requested_at=coalesce(checkpoint_requested_at, now()), updated_at=now()
 WHERE id=sqlc.arg(session_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid
 AND state IN ('ready','frozen');

-- name: RecordSandboxCheckpointCapture :one
-- vmmd captured the running source for its saving checkpoints: the capture,
-- with the volume backup taken at the same point, is theirs and the request
-- is answered. Only checkpoints made before agentd asked (asked_at) take
-- it: a later one may follow writes the capture missed, so its request
-- stays for the next capture. A checkpoint deleted meanwhile leaves the
-- capture to the orphan sweep.
WITH source AS (
  SELECT id, account_id FROM sandbox_sessions
   WHERE id=sqlc.arg(session_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text
), capture AS (
  INSERT INTO sandbox_session_captures (id, session_id, account_id, node_id, storage_key, vmstate_storage_key, fc_version,
    mem_bytes, vmstate_bytes, has_backing, volume_backup_id, purpose)
  SELECT sqlc.arg(capture_id)::text::uuid, id, account_id, sqlc.arg(node_id)::text, sqlc.arg(storage_key)::text,
    sqlc.arg(vmstate_storage_key)::text, sqlc.arg(fc_version)::text, sqlc.arg(mem_bytes)::bigint, sqlc.arg(vmstate_bytes)::bigint,
    sqlc.arg(has_backing)::boolean, NULLIF(sqlc.arg(volume_backup_id)::text, '')::uuid, 'checkpoint'
  FROM source
  RETURNING id, session_id
), saved AS (
  UPDATE sandbox_checkpoints k SET capture_id=c.id, updated_at=now() FROM capture c
   WHERE k.source_session_id=c.session_id AND k.state='saving' AND k.capture_id IS NULL AND k.deleted_at IS NULL
     AND k.created_at <= sqlc.arg(asked_at)::timestamptz
  RETURNING k.id
), answered AS (
  UPDATE sandbox_sessions sb SET checkpoint_requested_at=NULL, updated_at=now() FROM capture c WHERE sb.id=c.session_id
   AND NOT EXISTS (SELECT 1 FROM sandbox_checkpoints o WHERE o.source_session_id=sb.id AND o.state='saving'
     AND o.capture_id IS NULL AND o.deleted_at IS NULL AND o.created_at > sqlc.arg(asked_at)::timestamptz)
)
SELECT count(*)::bigint AS checkpoints FROM saved;

-- name: FailSandboxCheckpoints :execrows
-- vmmd refused the capture: the source's saving checkpoints made before
-- agentd asked (asked_at) fail, and the request is answered unless a later
-- one still waits for a capture.
WITH source AS (
  SELECT id FROM sandbox_sessions WHERE id=sqlc.arg(session_id)::text::uuid AND lease_token=sqlc.arg(lease_token)::text
), answered AS (
  UPDATE sandbox_sessions sb SET checkpoint_requested_at=NULL, updated_at=now() FROM source s WHERE sb.id=s.id
   AND NOT EXISTS (SELECT 1 FROM sandbox_checkpoints o WHERE o.source_session_id=sb.id AND o.state='saving'
     AND o.capture_id IS NULL AND o.deleted_at IS NULL AND o.created_at > sqlc.arg(asked_at)::timestamptz)
)
UPDATE sandbox_checkpoints k SET state='failed', outcome_code=sqlc.arg(outcome_code)::text,
  outcome_message=sqlc.narg(outcome_message)::text, updated_at=now()
  FROM source s WHERE k.source_session_id=s.id AND k.state='saving' AND k.capture_id IS NULL
   AND k.created_at <= sqlc.arg(asked_at)::timestamptz;

-- name: MarkSandboxCheckpointsReady :execrows
-- A saving checkpoint whose capture (and volume backup) the shared store
-- holds is ready.
UPDATE sandbox_checkpoints k SET state='ready', ready_at=now(), updated_at=now()
  FROM sandbox_session_captures c
 WHERE c.id=k.capture_id AND k.state='saving' AND c.state='live' AND c.uploaded_at IS NOT NULL;

-- name: FailOrphanedSandboxCheckpoints :one
-- A checkpoint never captured, whose source ended or which waited past
-- capture_seconds, or never uploaded within upload_seconds, fails. A source
-- left with no checkpoint waiting for a capture has its request cleared,
-- so agentd takes no capture nobody holds.
WITH failed AS (
UPDATE sandbox_checkpoints k SET state='failed',
  outcome_code=CASE WHEN k.capture_id IS NOT NULL THEN 'upload_timeout'
    WHEN src.state IN ('closed','expired','failed') THEN 'source_ended' ELSE 'capture_timeout' END,
  outcome_message=CASE WHEN k.capture_id IS NOT NULL THEN 'the checkpoint capture never reached the shared store'
    WHEN src.state IN ('closed','expired','failed') THEN 'the session ended before the checkpoint was captured'
    ELSE 'the session was not captured in time' END,
  updated_at=now()
  FROM sandbox_sessions src
 WHERE src.id=k.source_session_id AND k.state='saving'
   AND ((k.capture_id IS NULL AND (src.state IN ('closed','expired','failed')
       OR k.created_at < now()-make_interval(secs=>sqlc.arg(capture_seconds)::double precision)))
     -- The upload window runs from the capture, however long it took.
     OR (k.capture_id IS NOT NULL AND coalesce((SELECT c.created_at FROM sandbox_session_captures c WHERE c.id=k.capture_id), k.created_at)
         < now()-make_interval(secs=>sqlc.arg(upload_seconds)::double precision)))
RETURNING k.id, k.source_session_id
), cleared AS (
  UPDATE sandbox_sessions sb SET checkpoint_requested_at=NULL, updated_at=now()
   WHERE sb.id IN (SELECT source_session_id FROM failed) AND sb.checkpoint_requested_at IS NOT NULL
     AND NOT EXISTS (SELECT 1 FROM sandbox_checkpoints o WHERE o.source_session_id=sb.id AND o.state='saving'
       AND o.capture_id IS NULL AND o.id NOT IN (SELECT id FROM failed))
)
SELECT count(*)::bigint FROM failed;

-- name: ConsumeOrphanedSandboxCheckpointCaptures :execrows
-- A checkpoint capture no live checkpoint holds is used; the capture sweep
-- deletes its objects once no session restoring it is still starting.
UPDATE sandbox_session_captures cap SET state='consumed', consumed_at=now()
 WHERE cap.purpose='checkpoint' AND cap.state='live' AND cap.created_at < now() - interval '1 minute'
 AND NOT EXISTS (SELECT 1 FROM sandbox_checkpoints k WHERE k.capture_id=cap.id AND k.deleted_at IS NULL
   AND k.state IN ('saving','ready'));

-- name: ListSandboxCheckpoints :many
-- An account's checkpoints, newest first; ref narrows to one by id or name.
-- tool_version_id '' lists the account's own, a version's id that
-- version's (ADR-20261218142233 §4). startable: ready, or captured but not
-- uploaded yet, when the capture's node alone can start a session from it;
-- one with a volume waits for the volume's upload.
SELECT k.id::text AS id, k.account_id::text AS account_id, k.name, k.state,
  coalesce(k.outcome_code, '')::text AS outcome_code, coalesce(k.outcome_message, '')::text AS outcome_message,
  k.source_session_id::text AS source_session_id, coalesce(k.capture_id::text, '')::text AS capture_id, k.labels,
  k.kind, k.preset, k.ram_mb, coalesce(k.vcpu, 0)::integer AS vcpu, k.network_mode, coalesce(k.volume_gb, 0)::integer AS volume_gb,
  k.browser, k.docker, coalesce(k.image_ref, '')::text AS image_ref, k.created_at, k.ready_at,
  coalesce(c.mem_bytes + c.vmstate_bytes, 0)::bigint AS capture_bytes,
  coalesce(b.data_chunks::bigint * 4194304, 0)::bigint AS volume_bytes,
  coalesce(src.requires_app_read, false)::boolean AS requires_app_read, coalesce(src.tenant_id::text, '')::text AS tenant_id,
  (k.state='ready' OR (k.state='saving' AND k.volume_gb IS NULL AND c.id IS NOT NULL AND c.volume_backup_id IS NULL
    AND NOT EXISTS (SELECT 1 FROM sandbox_checkpoint_volumes v WHERE v.checkpoint_id=k.id)))::boolean AS startable
 FROM sandbox_checkpoints k
 LEFT JOIN sandbox_sessions src ON src.id=k.source_session_id
 LEFT JOIN sandbox_session_captures c ON c.id=k.capture_id AND c.state='live'
 LEFT JOIN sandbox_volume_backups b ON b.id=c.volume_backup_id AND b.state <> 'deleted'
 WHERE k.account_id=sqlc.arg(account_id)::text::uuid AND k.deleted_at IS NULL
   AND (sqlc.arg(ref)::text = '' OR k.name=sqlc.arg(ref)::text OR k.id::text=sqlc.arg(ref)::text)
   AND k.tool_version_id IS NOT DISTINCT FROM NULLIF(sqlc.arg(tool_version_id)::text, '')::uuid
 ORDER BY k.created_at DESC, k.id DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: DeleteSandboxCheckpoint :one
-- A deleted checkpoint frees its name; its capture is consumed by the
-- orphan sweep and deleted once no session restoring it is starting.
UPDATE sandbox_checkpoints k SET deleted_at=now(), updated_at=now()
 WHERE k.account_id=sqlc.arg(account_id)::text::uuid AND k.deleted_at IS NULL
   AND (k.name=sqlc.arg(ref)::text OR k.id::text=sqlc.arg(ref)::text)
   AND k.tool_version_id IS NOT DISTINCT FROM NULLIF(sqlc.arg(tool_version_id)::text, '')::uuid
RETURNING k.id::text AS id;

-- name: GetUsableSandboxCheckpoint :one
-- The capture sessions from a checkpoint restore, locked against a delete
-- until they are inserted. startable is ListSandboxCheckpoints'.
SELECT k.id::text AS id, k.state, coalesce(k.capture_id::text, '')::text AS capture_id, k.source_session_id::text AS source_session_id,
  (k.state='ready' OR (k.state='saving' AND k.volume_gb IS NULL
    AND EXISTS (SELECT 1 FROM sandbox_session_captures c WHERE c.id=k.capture_id AND c.state='live' AND c.volume_backup_id IS NULL)
    AND NOT EXISTS (SELECT 1 FROM sandbox_checkpoint_volumes v WHERE v.checkpoint_id=k.id)))::boolean AS startable
 FROM sandbox_checkpoints k
 WHERE k.account_id=sqlc.arg(account_id)::text::uuid AND k.deleted_at IS NULL
   AND (k.name=sqlc.arg(ref)::text OR k.id::text=sqlc.arg(ref)::text)
   AND k.tool_version_id IS NOT DISTINCT FROM NULLIF(sqlc.arg(tool_version_id)::text, '')::uuid
 FOR SHARE OF k;

-- name: InsertSandboxFromCheckpoint :one
-- ADR-20261209094558 §1.4: a session from a checkpoint is a new session
-- with the checkpoint's source's network, image and browser, desktop and
-- Docker settings, as a fork has its source's, and the checkpoint's own
-- shape (RAM, vCPUs, volume size): the source may have grown its volume
-- since, and the capture's memory holds the filesystem at the checkpoint's
-- size. It restores the checkpoint's capture, so it is claimable at once.
-- Like a fork it keeps the source's brokered credentials (ADR-20261208174206
-- §6): the capture's guest trusts that CA and holds those placeholders. A
-- tool version's checkpoint keeps none (ADR-20261218142233 §1). A session_id
-- is the id the caller reserved for it.
INSERT INTO sandbox_sessions (id,account_id,tenant_id,kind,preset,ram_mb,network_mode,idle_timeout_sec,expires_at,labels,
  image_ref,image_job_id,template_id,browser,desktop_resolution,egress_allow,egress_deny,egress_report_allow,egress_report_deny,network_policy_id,network_policy_revision,own_egress_allow,own_egress_deny,own_egress_report,vcpu,volume_gb,checkpoint_id,fork_capture_id,egress_proxy_id,static_egress,max_actions,
  locale,timezone,geo_latitude,geo_longitude,geo_accuracy_m,device,viewport_width,viewport_height,viewport_scale,viewport_mobile,user_agent,
  browser_capture_bodies,browser_payment_frames,browser_signed_requests,browser_dialogs,browser_request_rules,browser_request_rules_revision,browser_request_rules_applied,docker,requires_app_read,pinned_template_rootfs_key,pinned_template_start_cmd,pinned_template_ready_cmd,pinned_template_ready_timeout_s,pinned_registry_rootfs_key,
  credentials_sealed,credentials_set,credentials,created_by_key_id,created_by_run_token_id,checkpoint_disk_only,paused_retention_sec,name)
SELECT coalesce(NULLIF(sqlc.arg(session_id)::text, '')::uuid, gen_random_uuid()), src.account_id, src.tenant_id, sqlc.arg(kind)::text, src.preset, k.ram_mb, src.network_mode,
  coalesce(sqlc.narg(idle_timeout_sec)::integer, src.idle_timeout_sec),
  sqlc.arg(expires_at)::timestamptz, sqlc.arg(labels)::jsonb, src.image_ref, src.image_job_id, src.template_id, src.browser, src.desktop_resolution,
  src.egress_allow, src.egress_deny, src.egress_report_allow, src.egress_report_deny, src.network_policy_id, src.network_policy_revision, src.own_egress_allow, src.own_egress_deny, src.own_egress_report, k.vcpu, k.volume_gb, sqlc.arg(checkpoint_id)::text::uuid, sqlc.arg(capture_id)::text::uuid,
  src.egress_proxy_id, src.static_egress, src.max_actions, src.locale, src.timezone, src.geo_latitude, src.geo_longitude, src.geo_accuracy_m,
  src.device, src.viewport_width, src.viewport_height, src.viewport_scale, src.viewport_mobile, src.user_agent,
  src.browser_capture_bodies,src.browser_payment_frames,src.browser_signed_requests,src.browser_dialogs,src.browser_request_rules,src.browser_request_rules_revision,src.browser_request_rules_applied,src.docker,src.requires_app_read,src.pinned_template_rootfs_key,src.pinned_template_start_cmd,
  src.pinned_template_ready_cmd,src.pinned_template_ready_timeout_s,src.pinned_registry_rootfs_key,
  -- A tool version's checkpoint never passes credentials on (ADR-20261218142233 §1):
  -- calls, a grantee's too, must not run with the publisher's, even ones added
  -- to the source after the publish was checked.
  CASE WHEN k.tool_version_id IS NULL THEN src.credentials_sealed END,
  CASE WHEN k.tool_version_id IS NULL THEN src.credentials_set END,
  CASE WHEN k.tool_version_id IS NULL THEN src.credentials END,sqlc.narg(created_by_key_id)::text::uuid,
  sqlc.narg(created_by_run_token_id)::text::uuid, sqlc.arg(disk_only)::boolean,
  CASE WHEN sqlc.arg(kind)::text='persistent' THEN src.paused_retention_sec END, sqlc.narg(name)::text
 FROM sandbox_sessions src JOIN sandbox_checkpoints k ON k.id=sqlc.arg(checkpoint_id)::text::uuid AND k.source_session_id=src.id
 WHERE src.id=sqlc.arg(source_id)::text::uuid AND src.account_id=sqlc.arg(account_id)::text::uuid
RETURNING id::text AS id;

-- name: CountSandboxNamedVolumes :one
-- An account's named volumes (SandboxNamedVolumesMax, ADR-20261209094558 §2.6).
-- A fork's private copies are its own, not the account's (ADR-20261227150000 §4).
SELECT count(*)::bigint FROM sandbox_named_volumes WHERE account_id=sqlc.arg(account_id)::text::uuid AND deleted_at IS NULL
  AND private_session_id IS NULL;

-- name: InsertSandboxNamedVolume :one
-- A new named volume, empty or a copy of copy_from_version_id to come; a
-- live volume's name refuses it (no row).
INSERT INTO sandbox_named_volumes (account_id, name, size_gb, labels, copy_from_version_id)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(name)::text, sqlc.arg(size_gb)::integer, sqlc.arg(labels)::jsonb,
  NULLIF(sqlc.arg(copy_from_version_id)::text, '')::uuid)
ON CONFLICT (account_id, name) WHERE deleted_at IS NULL DO NOTHING
RETURNING id::text AS id;

-- name: ListSandboxNamedVolumes :many
-- An account's named volumes, newest first; ref narrows to one by id or
-- name, and only a ref finds a fork's private copy (ADR-20261227150000 §4).
-- stored_bytes is the data of the versions kept (§2.6).
SELECT v.id::text AS id, v.account_id::text AS account_id, v.name, v.size_gb, coalesce(v.node_id, '')::text AS node_id,
  coalesce(v.writer_session_id::text, '')::text AS writer_session_id, coalesce(v.writer_job_run_id::text, '')::text AS writer_job_run_id,
  v.version_requested_at, v.labels, v.created_at, v.updated_at,
  coalesce(v.copy_from_version_id::text, '')::text AS copy_from_version_id,
  (SELECT count(*) FROM sandbox_volume_uploads u WHERE u.volume_id=v.id AND u.state='pending')::bigint AS pending_uploads,
  coalesce(lv.id::text, '')::text AS latest_version_id, lv.stored_at AS latest_version_at,
  coalesce(lv.size_bytes, 0)::bigint AS latest_version_bytes,
  (coalesce((SELECT sum(x.data_chunks)::bigint FROM sandbox_named_volume_versions x
             WHERE x.volume_id=v.id AND x.state='stored'), 0) * 4194304)::bigint AS stored_bytes
 FROM sandbox_named_volumes v
 LEFT JOIN sandbox_named_volume_versions lv ON lv.id=v.latest_version_id AND lv.state='stored'
 WHERE v.account_id=sqlc.arg(account_id)::text::uuid AND v.deleted_at IS NULL
   AND (sqlc.arg(ref)::text = '' AND v.private_session_id IS NULL OR v.name=sqlc.arg(ref)::text OR v.id::text=sqlc.arg(ref)::text)
 ORDER BY v.created_at DESC, v.id DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: ListSandboxNamedVolumeVersions :many
-- A named volume's versions, newest first.
SELECT x.id::text AS id, x.volume_id::text AS volume_id, coalesce(x.session_id::text, '')::text AS session_id,
  coalesce(x.job_run_id::text, '')::text AS job_run_id, x.reason, x.state, x.size_bytes, x.data_chunks, x.created_at, x.stored_at
 FROM sandbox_named_volume_versions x JOIN sandbox_named_volumes v ON v.id=x.volume_id
 WHERE v.account_id=sqlc.arg(account_id)::text::uuid AND v.id=sqlc.arg(volume_id)::text::uuid AND x.state <> 'deleted'
 ORDER BY x.created_at DESC, x.id DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: LockSandboxNamedVolume :one
-- A live named volume locked for an attach, a grow or a delete.
SELECT v.id::text AS id, v.size_gb, coalesce(v.writer_session_id::text, '')::text AS writer_session_id,
  coalesce(v.writer_job_run_id::text, '')::text AS writer_job_run_id,
  coalesce(v.latest_version_id::text, '')::text AS latest_version_id,
  coalesce(v.copy_from_version_id::text, '')::text AS copy_from_version_id,
  v.unsaved_writes, (v.private_session_id IS NOT NULL)::boolean AS private
 FROM sandbox_named_volumes v
 WHERE v.account_id=sqlc.arg(account_id)::text::uuid AND v.deleted_at IS NULL
   AND (v.name=sqlc.arg(ref)::text OR v.id::text=sqlc.arg(ref)::text)
 FOR UPDATE;

-- name: SandboxNamedVolumeUploading :one
-- Whether files wait to be written into the volume. Asked once its row is
-- locked, by a statement of its own: the one that waited for the lock still
-- sees the uploads as they were before it.
SELECT EXISTS (SELECT 1 FROM sandbox_volume_uploads WHERE volume_id=sqlc.arg(volume_id)::text::uuid AND state='pending')::boolean;

-- name: RollbackSandboxNamedVolume :exec
-- Rolls a volume no session writes back to one of its stored versions
-- (ADR-20261228053000 §1): agentd stores that version again as the newest, as
-- it fills a new volume's copy, and no session attaches the volume until then.
UPDATE sandbox_named_volumes SET copy_from_version_id=sqlc.arg(version_id)::text::uuid, updated_at=now()
 WHERE id=sqlc.arg(volume_id)::text::uuid;

-- name: NotifySandboxVolumeWork :exec
-- A volume has a copy, a rollback or uploads for agentd: the claimable
-- channel wakes the loop that does them.
SELECT pg_notify('sandbox_session_claimable', '');

-- name: CountSandboxVolumeUploads :one
-- A volume's uploads not yet in a version.
SELECT count(*)::bigint FROM sandbox_volume_uploads
 WHERE volume_id=sqlc.arg(volume_id)::text::uuid AND state IN ('receiving', 'pending');

-- name: InsertSandboxVolumeUpload :one
INSERT INTO sandbox_volume_uploads (account_id, volume_id, path, mode)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(volume_id)::text::uuid, sqlc.arg(path)::text, sqlc.arg(mode)::integer)
RETURNING id::text AS id;

-- name: InsertSandboxVolumeEdit :one
-- A change without bytes, agentd's at once. sha256 is that of no bytes: a
-- pending row names one.
INSERT INTO sandbox_volume_uploads (account_id, volume_id, path, mode, operation, to_path, recursive, state, sha256)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(volume_id)::text::uuid, sqlc.arg(path)::text, sqlc.arg(mode)::integer,
  sqlc.arg(operation)::text, sqlc.arg(to_path)::text, sqlc.arg(recursive)::boolean, 'pending', encode(sha256(''::bytea), 'hex'))
RETURNING id::text AS id;

-- name: PlaceSandboxVolumeUploads :execrows
-- The nodes that may write the claim (ADR-20261117190000 amendment 3), while
-- it is still version_id's.
UPDATE sandbox_volume_uploads u SET writer_node_ids=sqlc.arg(node_ids)::text[], updated_at=now()
 WHERE u.id=ANY(sqlc.arg(ids)::text[]::uuid[]) AND u.state='pending' AND u.claimed_until > now()
   AND u.tried_version_ids[cardinality(u.tried_version_ids)]=sqlc.arg(version_id)::text::uuid;

-- name: ReceivedSandboxVolumeUpload :execrows
-- apid stored the upload's bytes.
UPDATE sandbox_volume_uploads SET state='pending', size_bytes=sqlc.arg(size_bytes)::bigint, sha256=sqlc.arg(sha256)::text, updated_at=now()
 WHERE id=sqlc.arg(id)::text::uuid AND state='receiving';

-- name: AbandonSandboxVolumeUpload :one
-- An upload still receiving fails, so its bytes may go. received: agentd has
-- it. A row lock orders it with the transaction that receives it.
WITH ended AS (
  UPDATE sandbox_volume_uploads SET state='failed', error='the upload did not finish', updated_at=now()
   WHERE id=sqlc.arg(id)::text::uuid AND state='receiving'
  RETURNING id
)
SELECT (NOT EXISTS (SELECT 1 FROM ended))::boolean AS received
 FROM sandbox_volume_uploads u WHERE u.id=sqlc.arg(id)::text::uuid;

-- name: DeleteSandboxVolumeUpload :execrows
DELETE FROM sandbox_volume_uploads WHERE id=sqlc.arg(id)::text::uuid AND state <> 'pending';

-- name: GetSandboxVolumeUpload :one
SELECT u.id::text AS id, u.volume_id::text AS volume_id, u.operation, u.path, u.to_path, u.recursive, u.mode, u.size_bytes, u.sha256, u.state,
  coalesce(u.version_id::text, '')::text AS version_id, u.error, u.created_at, u.updated_at
 FROM sandbox_volume_uploads u
 WHERE u.id=sqlc.arg(id)::text::uuid AND u.volume_id=sqlc.arg(volume_id)::text::uuid AND u.account_id=sqlc.arg(account_id)::text::uuid;

-- name: LockSandboxVolumeUploadClaims :exec
-- Claims take turns, so each sees what the one before it holds.
SELECT pg_advisory_xact_lock(hashtext('sandbox_volume_upload_claims')::bigint);

-- name: ClaimSandboxVolumeForUploads :one
-- The volume that waited longest for its uploads to be written, unless a
-- replica holds them, or they wait after a try, or its account has
-- account_writers volumes written now. The caller claims its uploads next.
SELECT v.id::text AS volume_id, v.account_id::text AS account_id, v.size_gb, coalesce(v.node_id, '')::text AS node_id,
  coalesce(v.latest_version_id::text, '')::text AS latest_version_id
 FROM sandbox_named_volumes v
 WHERE v.deleted_at IS NULL AND v.writer_session_id IS NULL AND v.writer_job_run_id IS NULL AND v.copy_from_version_id IS NULL
   AND EXISTS (SELECT 1 FROM sandbox_volume_uploads u WHERE u.volume_id=v.id AND u.state='pending')
   AND NOT EXISTS (SELECT 1 FROM sandbox_volume_uploads u WHERE u.volume_id=v.id AND u.state='pending'
     AND (u.claimed_until > now() OR u.retry_at > now()))
   AND (SELECT count(DISTINCT held.volume_id) FROM sandbox_volume_uploads held
     WHERE held.account_id=v.account_id AND held.state='pending' AND held.claimed_until > now()) < sqlc.arg(account_writers)::integer
 ORDER BY (SELECT min(u.seq) FROM sandbox_volume_uploads u WHERE u.volume_id=v.id AND u.state='pending')
 LIMIT 1 FOR UPDATE OF v SKIP LOCKED;

-- name: ClaimSandboxVolumeUploads :many
-- The volume's oldest pending uploads that fit one version, or the oldest
-- alone once it was tried batch_tries times.
WITH next AS (
  SELECT u.id, sum(u.size_bytes) OVER (ORDER BY u.seq) AS bytes FROM sandbox_volume_uploads u
   WHERE u.volume_id=sqlc.arg(volume_id)::text::uuid AND u.state='pending'
   ORDER BY u.seq LIMIT (SELECT CASE WHEN o.attempts >= sqlc.arg(batch_tries)::integer THEN 1 ELSE sqlc.arg(max_files)::integer END
     FROM sandbox_volume_uploads o WHERE o.volume_id=sqlc.arg(volume_id)::text::uuid AND o.state='pending' ORDER BY o.seq LIMIT 1)
)
UPDATE sandbox_volume_uploads u SET claimed_until=now() + make_interval(secs => sqlc.arg(lease_seconds)::double precision), retry_at=NULL,
  attempts=u.attempts + 1, tried_version_ids=array_append(u.tried_version_ids, sqlc.arg(version_id)::text::uuid), writer_node_ids='{}', updated_at=now()
 FROM next WHERE u.id=next.id AND next.bytes <= sqlc.arg(max_bytes)::bigint
RETURNING u.id::text AS id, u.operation, u.path, u.to_path, u.recursive, u.mode, u.size_bytes, u.sha256, u.attempts, u.seq;

-- name: RecordSandboxVolumeUploadVersion :execrows
-- The version the uploads were written into, taken from base, is the
-- volume's newest. No row: the volume moved on meanwhile.
WITH held AS (
  SELECT v.id, v.account_id FROM sandbox_named_volumes v
   WHERE v.id=sqlc.arg(volume_id)::text::uuid AND v.deleted_at IS NULL AND v.writer_session_id IS NULL
     AND v.writer_job_run_id IS NULL AND v.copy_from_version_id IS NULL AND coalesce(v.latest_version_id::text, '')=sqlc.arg(base_version_id)::text
), version AS (
  INSERT INTO sandbox_named_volume_versions (id, volume_id, account_id, node_id, reason, state, size_bytes, data_chunks,
    uploaded_bytes, stored_at)
  SELECT sqlc.arg(version_id)::text::uuid, h.id, h.account_id, sqlc.arg(node_id)::text, 'upload', 'stored',
    sqlc.arg(size_bytes)::bigint, sqlc.arg(data_chunks)::integer, sqlc.arg(uploaded_bytes)::bigint, now()
   FROM held h
  RETURNING id, volume_id
)
UPDATE sandbox_named_volumes v SET latest_version_id=x.id, updated_at=now() FROM version x WHERE v.id=x.volume_id;

-- name: ApplySandboxVolumeUploads :execrows
UPDATE sandbox_volume_uploads SET state='applied', version_id=sqlc.arg(version_id)::text::uuid, claimed_until=NULL, updated_at=now()
 WHERE id=ANY(sqlc.arg(ids)::text[]::uuid[]) AND state='pending';

-- name: FailSandboxVolumeUpload :execrows
UPDATE sandbox_volume_uploads SET state='failed', error=sqlc.arg(error)::text, claimed_until=NULL, updated_at=now()
 WHERE id=sqlc.arg(id)::text::uuid AND state='pending';

-- name: RetrySandboxVolumeUploads :exec
-- The node could not write them now: they wait retry_seconds, and fail
-- after max_attempts. Not those another replica claimed since. The volume's
-- uploads begun give_up_seconds ago fail too, unless they are held: its
-- owner waits for them to write the volume.
WITH ended AS (
  SELECT u.id, u.attempts >= sqlc.arg(max_attempts)::integer
      OR u.created_at < now() - make_interval(secs => sqlc.arg(give_up_seconds)::double precision) AS final
   FROM sandbox_volume_uploads u
  WHERE u.volume_id=sqlc.arg(volume_id)::text::uuid AND u.state='pending'
    AND (u.id=ANY(sqlc.arg(ids)::text[]::uuid[]) AND u.tried_version_ids[cardinality(u.tried_version_ids)]=sqlc.arg(version_id)::text::uuid
      OR u.created_at < now() - make_interval(secs => sqlc.arg(give_up_seconds)::double precision)
        AND (u.claimed_until IS NULL OR u.claimed_until < now()))
)
UPDATE sandbox_volume_uploads u SET
  state=CASE WHEN e.final THEN 'failed' ELSE u.state END,
  error=CASE WHEN e.final THEN sqlc.arg(error)::text ELSE '' END,
  claimed_until=NULL,
  retry_at=CASE WHEN e.final THEN NULL ELSE now() + make_interval(secs => sqlc.arg(retry_seconds)::double precision) END,
  updated_at=now()
 FROM ended e WHERE u.id=e.id AND u.state='pending';

-- name: ExpiredSandboxVolumeUploads :many
-- Uploads whose bytes and row go: final for keep_hours, never finished
-- within the hour, or of a deleted volume no node may still be writing.
-- unrecorded_version_ids are versions they were tried in and that were never
-- the volume's.
SELECT u.id::text AS id, u.account_id::text AS account_id, u.volume_id::text AS volume_id,
  ARRAY(SELECT t.id::text FROM unnest(u.tried_version_ids) AS t(id)
    WHERE NOT EXISTS (SELECT 1 FROM sandbox_named_volume_versions x WHERE x.id=t.id))::text[] AS unrecorded_version_ids
 FROM sandbox_volume_uploads u JOIN sandbox_named_volumes v ON v.id=u.volume_id
 WHERE u.state IN ('applied', 'failed') AND u.updated_at < now() - make_interval(hours => sqlc.arg(keep_hours)::integer)
    OR u.state='receiving' AND u.updated_at < now() - interval '1 hour'
    OR v.deleted_at IS NOT NULL AND (u.claimed_until IS NULL OR u.claimed_until < now())
 ORDER BY u.updated_at LIMIT sqlc.arg(max_rows)::integer;

-- name: PurgeSandboxVolumeUpload :exec
DELETE FROM sandbox_volume_uploads WHERE id=sqlc.arg(id)::text::uuid;

-- name: SandboxNamedVolumeVersionSource :one
-- A stored version of a live volume of the account, which a new volume
-- copies (from_version, ADR-20261209094558 §2.4).
SELECT v.id::text AS volume_id, v.size_gb
 FROM sandbox_named_volume_versions x JOIN sandbox_named_volumes v ON v.id=x.volume_id
 WHERE x.id=sqlc.arg(version_id)::text::uuid AND x.state='stored'
   AND v.account_id=sqlc.arg(account_id)::text::uuid AND v.deleted_at IS NULL
 FOR SHARE OF x;

-- name: PendingSandboxNamedVolumeCopies :many
-- Live volumes whose copy of another volume's version is not yet stored.
SELECT v.id::text AS volume_id, v.account_id::text AS account_id, x.id::text AS source_version_id,
  x.volume_id::text AS source_volume_id, x.node_id AS source_node_id, x.size_bytes, x.data_chunks,
  coalesce(v.latest_version_id::text, '')::text AS latest_version_id,
  coalesce(l.stored_at, v.created_at)::timestamptz AS latest_stored_at
 FROM sandbox_named_volumes v JOIN sandbox_named_volume_versions x ON x.id=v.copy_from_version_id
  LEFT JOIN sandbox_named_volume_versions l ON l.id=v.latest_version_id
 WHERE v.deleted_at IS NULL AND x.state='stored'
 ORDER BY v.created_at LIMIT sqlc.arg(max_rows)::integer;

-- name: CancelSandboxNamedVolumeRollback :execrows
-- The version a volume was to be rolled back to cannot be read: the volume
-- keeps its newest.
UPDATE sandbox_named_volumes SET copy_from_version_id=NULL, updated_at=now()
 WHERE id=sqlc.arg(volume_id)::text::uuid AND copy_from_version_id=sqlc.arg(source_version_id)::text::uuid
   AND latest_version_id IS NOT NULL AND deleted_at IS NULL;

-- name: FinishSandboxNamedVolumeCopy :one
-- agentd stored the copied manifest as the volume's newest version: its
-- first, or a rollback to one of its own (ADR-20261228053000 §1).
WITH pending AS (
  SELECT v.id, v.account_id, v.latest_version_id FROM sandbox_named_volumes v
   WHERE v.id=sqlc.arg(volume_id)::text::uuid AND v.copy_from_version_id=sqlc.arg(source_version_id)::text::uuid
     AND v.deleted_at IS NULL
), version AS (
  INSERT INTO sandbox_named_volume_versions (id, volume_id, account_id, node_id, reason, state, size_bytes, data_chunks, stored_at)
  SELECT sqlc.arg(version_id)::text::uuid, p.id, p.account_id, sqlc.arg(node_id)::text,
    CASE WHEN p.latest_version_id IS NULL THEN 'copy' ELSE 'rollback' END, 'stored',
    sqlc.arg(size_bytes)::bigint, sqlc.arg(data_chunks)::integer, now()
  FROM pending p
  ON CONFLICT (id) DO NOTHING
  RETURNING volume_id
)
UPDATE sandbox_named_volumes v SET latest_version_id=sqlc.arg(version_id)::text::uuid, copy_from_version_id=NULL,
  unsaved_writes=false, updated_at=now()
 FROM version x WHERE v.id=x.volume_id
RETURNING v.id::text AS id;

-- name: StoredSandboxNamedVolumeVersion :one
-- Whether version is a stored version of the volume. The row stays locked
-- until the attachment commits, so the sweep sees the attachment before it
-- deletes the version.
SELECT EXISTS (SELECT 1 FROM sandbox_named_volume_versions
 WHERE id=sqlc.arg(version_id)::text::uuid AND volume_id=sqlc.arg(volume_id)::text::uuid AND state='stored'
 FOR SHARE)::boolean;

-- name: TakeSandboxNamedVolumeWriter :execrows
-- The writer lease: a volume with no writer takes the session.
UPDATE sandbox_named_volumes SET writer_session_id=sqlc.arg(session_id)::text::uuid, updated_at=now()
 WHERE id=sqlc.arg(volume_id)::text::uuid AND writer_session_id IS NULL AND writer_job_run_id IS NULL;

-- name: InsertSandboxSessionVolumeAttachment :exec
INSERT INTO sandbox_session_volume_attachments (session_id, volume_id, account_id, mode, version_id, mount_path, position)
VALUES (sqlc.arg(session_id)::text::uuid, sqlc.arg(volume_id)::text::uuid, sqlc.arg(account_id)::text::uuid,
  sqlc.arg(mode)::text, NULLIF(sqlc.arg(version_id)::text, '')::uuid, sqlc.arg(mount_path)::text, sqlc.arg(position)::smallint);

-- name: ListSandboxSessionVolumeAttachments :many
-- A session's named volumes in drive order, with what vmmd needs to
-- prepare them: the size, and the newest version a writer starts from.
SELECT a.volume_id::text AS volume_id, v.name, a.mode, coalesce(a.version_id::text, '')::text AS version_id, a.mount_path,
  a.position, v.size_gb, coalesce(v.latest_version_id::text, '')::text AS latest_version_id, a.pause_version_missing_at,
  a.older_version_accepted_at
 FROM sandbox_session_volume_attachments a JOIN sandbox_named_volumes v ON v.id=a.volume_id
 WHERE a.session_id=sqlc.arg(session_id)::text::uuid
 ORDER BY a.position;

-- name: CountSandboxSessionsVolumeBehind :one
-- Paused writers whose resume waits for the owner to accept an older named
-- volume version (ADR-20261209094558 amendment 1): the sessions
-- SandboxResumeVolumeBehind answers true for, counted for agentd's gauge.
SELECT count(DISTINCT a.session_id)::bigint AS sessions
  FROM sandbox_session_volume_attachments a
  JOIN sandbox_sessions s ON s.id = a.session_id
 WHERE s.state = 'paused' AND a.mode = 'rw'
   AND a.pause_version_missing_at <= now() - make_interval(secs => sqlc.arg(wait_seconds)::double precision)
   AND (a.older_version_accepted_at IS NULL OR a.older_version_accepted_at < a.pause_version_missing_at);

-- name: SandboxResumeVolumeBehind :one
-- Whether a paused writer's resume would boot without its capture from an
-- older version than the pause's node holds: a written volume's pauses
-- stored no version for longer than wait_seconds, and its owner has not
-- accepted that since (ADR-20261209094558 amendment 1).
SELECT EXISTS (
  SELECT 1 FROM sandbox_session_volume_attachments
   WHERE session_id=sqlc.arg(session_id)::text::uuid AND mode='rw'
     AND pause_version_missing_at <= now() - make_interval(secs => sqlc.arg(wait_seconds)::double precision)
     AND (older_version_accepted_at IS NULL OR older_version_accepted_at < pause_version_missing_at)
)::boolean AS behind;

-- name: AcceptSandboxOlderVolumeVersions :execrows
-- The owner accepts that a writer whose node copy is out of reach resumes
-- from its newest stored version, without the pause's capture.
UPDATE sandbox_session_volume_attachments a SET older_version_accepted_at=now()
  FROM sandbox_sessions s
 WHERE a.session_id=s.id AND s.id=sqlc.arg(session_id)::text::uuid AND s.account_id=sqlc.arg(account_id)::text::uuid
   AND a.mode='rw' AND a.pause_version_missing_at IS NOT NULL;

-- name: ClearSandboxVolumePins :exec
-- A writer resumed from its newest stored version without the capture: its
-- copy is current again, so neither the pin nor the acceptance carries over
-- to a later pause.
UPDATE sandbox_session_volume_attachments SET pause_version_missing_at=NULL, older_version_accepted_at=NULL
 WHERE session_id=sqlc.arg(session_id)::text::uuid AND mode='rw';

-- name: MarkSandboxResumeVolumeBehind :exec
-- A paused session whose resume apid refused for an older volume version
-- shows why until it resumes (ADR-20261207161113 §1).
UPDATE sandbox_sessions SET outcome_code=sqlc.arg(outcome_code)::text, outcome_message=sqlc.arg(outcome_message)::text, updated_at=now()
 WHERE id=sqlc.arg(session_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND state='paused';

-- name: MarkSandboxPauseVersions :execrows
-- A pause stored a version of each volume in recorded and none of the
-- session's other written volumes: their copies stay on the pause's node,
-- and the resume runs there (ADR-20261209094558 §2.5). A paused writer
-- answers no request: the pause's version, or the one before it, is its
-- newest.
WITH att AS (
  UPDATE sandbox_session_volume_attachments
     SET pause_version_missing_at = CASE WHEN volume_id::text = ANY(sqlc.arg(recorded)::text[]) THEN NULL
       ELSE coalesce(pause_version_missing_at, now()) END
   WHERE session_id=sqlc.arg(session_id)::text::uuid AND mode='rw'
  RETURNING volume_id
)
UPDATE sandbox_named_volumes v SET version_requested_at=NULL, updated_at=now()
  FROM att WHERE v.id=att.volume_id AND v.version_requested_at IS NOT NULL;

-- name: GrowSandboxNamedVolume :execrows
-- A volume grows only while no session or job run writes it, and never shrinks.
UPDATE sandbox_named_volumes SET size_gb=sqlc.arg(size_gb)::integer, updated_at=now()
 WHERE id=sqlc.arg(volume_id)::text::uuid AND writer_session_id IS NULL AND writer_job_run_id IS NULL AND size_gb <= sqlc.arg(size_gb)::integer;

-- name: CountLiveSandboxNamedVolumeAttachments :one
-- Live sessions that attach the volume, either way.
SELECT count(*)::bigint FROM sandbox_session_volume_attachments a JOIN sandbox_sessions s ON s.id=a.session_id
 WHERE a.volume_id=sqlc.arg(volume_id)::text::uuid AND s.closed_at IS NULL;

-- name: CountAppsOfSandboxNamedVolume :one
-- Apps that attach the volume, or have a deployment that may still boot and
-- reads a version of it (ADR-20261228093500 §2). A deleted app counts while it
-- can be restored.
SELECT count(*)::bigint FROM (
 SELECT a.app_id FROM app_volume_attachments a JOIN apps p ON p.id=a.app_id
  WHERE a.volume_id=sqlc.arg(volume_id)::text::uuid AND (p.deleted_at IS NULL OR p.delete_grace_until > now())
 UNION
 SELECT d.app_id FROM deployment_volume_attachments da
   JOIN deployments d ON d.id=da.deployment_id JOIN apps p ON p.id=d.app_id
  WHERE da.volume_id=sqlc.arg(volume_id)::text::uuid AND d.deleted_at IS NULL AND (p.deleted_at IS NULL OR p.delete_grace_until > now())
    AND (d.status NOT IN ('superseded', 'failed', 'cancelled')
      OR d.status='superseded' AND (SELECT count(*) FROM deployments n
           WHERE n.app_id=d.app_id AND n.scope=d.scope AND n.status='superseded' AND n.deleted_at IS NULL
             AND (coalesce(n.serving_ended_at, n.created_at), n.id) > (coalesce(d.serving_ended_at, d.created_at), d.id))
         < sqlc.arg(rollback_deployments)::integer)
) x;

-- name: DeleteSandboxNamedVolume :exec
-- A deleted volume frees its name; its versions' manifests are deleted by
-- the sweep.
UPDATE sandbox_named_volumes SET deleted_at=now(), updated_at=now() WHERE id=sqlc.arg(volume_id)::text::uuid;

-- name: SandboxSessionVolumeCarry :one
-- What a fork or checkpoint of the session would carry (ADR-20261209094558
-- §2.5): its attachments, those it cannot (a reader of a volume that had no
-- version), the volumes it writes, and those of them whose newest state no
-- version holds, which matters once the session is paused.
SELECT count(*)::bigint AS attached,
  count(*) FILTER (WHERE a.mode='ro' AND a.version_id IS NULL)::bigint AS uncarried,
  count(*) FILTER (WHERE a.mode='rw')::bigint AS written,
  count(*) FILTER (WHERE a.mode='rw' AND (a.pause_version_missing_at IS NOT NULL OR v.latest_version_id IS NULL))::bigint AS written_unstored
 FROM sandbox_session_volume_attachments a JOIN sandbox_named_volumes v ON v.id=a.volume_id
 WHERE a.session_id=sqlc.arg(session_id)::text::uuid;

-- name: ForkSandboxSessionWrittenVolumes :execrows
-- A fork of a session that writes named volumes gets a private copy of each
-- (ADR-20261227150000 §4), written at the same drive. A paused source's copies
-- start from its pause's versions; a running one's wait for the versions its
-- fork capture takes (RecordSandboxForkVolumeVersion).
WITH src AS MATERIALIZED (
  SELECT gen_random_uuid() AS id, a.account_id, a.volume_id, a.mount_path, a.position, v.size_gb,
    CASE WHEN sqlc.arg(paused)::boolean THEN v.latest_version_id END AS version_id
   FROM sandbox_session_volume_attachments a JOIN sandbox_named_volumes v ON v.id=a.volume_id
   WHERE a.session_id=sqlc.arg(from_session_id)::text::uuid AND a.mode='rw'
), vol AS (
  INSERT INTO sandbox_named_volumes (id, account_id, name, size_gb, writer_session_id, private_session_id, fork_of_volume_id,
    copy_from_version_id)
  SELECT s.id, s.account_id, 'fork-' || s.id::text, s.size_gb, sqlc.arg(to_session_id)::text::uuid,
    sqlc.arg(to_session_id)::text::uuid, s.volume_id, s.version_id
   FROM src s
  RETURNING id
)
INSERT INTO sandbox_session_volume_attachments (session_id, volume_id, account_id, mode, version_id, mount_path, position)
SELECT sqlc.arg(to_session_id)::text::uuid, s.id, s.account_id, 'rw', NULL, s.mount_path, s.position
 FROM src s JOIN vol ON vol.id=s.id;

-- name: RecordSandboxForkVolumeVersion :execrows
-- A fork capture cloned a volume its session writes: the clone becomes a
-- version, still uploading, which the private copies of the capture's forks
-- are made from.
WITH holder AS (
  SELECT v.id, v.account_id FROM sandbox_named_volumes v JOIN sandbox_sessions s ON s.id=v.writer_session_id
   WHERE v.id=sqlc.arg(volume_id)::text::uuid AND s.id=sqlc.arg(session_id)::text::uuid
     AND s.lease_token=sqlc.arg(lease_token)::text AND v.deleted_at IS NULL
), version AS (
  INSERT INTO sandbox_named_volume_versions (id, volume_id, account_id, session_id, node_id, reason, state)
  SELECT sqlc.arg(version_id)::text::uuid, h.id, h.account_id, sqlc.arg(session_id)::text::uuid, sqlc.arg(node_id)::text,
    'requested', 'uploading'
   FROM holder h
  ON CONFLICT (id) DO NOTHING
  RETURNING id, volume_id
)
UPDATE sandbox_named_volumes p SET copy_from_version_id=x.id, updated_at=now()
  FROM version x, sandbox_sessions f
 WHERE p.fork_of_volume_id=x.volume_id AND p.deleted_at IS NULL AND p.latest_version_id IS NULL
   AND p.copy_from_version_id IS NULL AND f.id=p.private_session_id
   AND f.forked_from=sqlc.arg(session_id)::text::uuid AND f.fork_capture_id=sqlc.arg(capture_id)::text::uuid;

-- name: ListUploadingSandboxNamedVolumeVersions :many
-- Versions whose upload agentd has not seen end.
SELECT id::text AS version_id, volume_id::text AS volume_id, account_id::text AS account_id, created_at
 FROM sandbox_named_volume_versions WHERE state='uploading'
 ORDER BY created_at LIMIT sqlc.arg(max_rows)::integer;

-- name: StoreSandboxNamedVolumeVersion :execrows
UPDATE sandbox_named_volume_versions SET state='stored', stored_at=now(), size_bytes=sqlc.arg(size_bytes)::bigint,
  data_chunks=sqlc.arg(data_chunks)::integer
 WHERE id=sqlc.arg(version_id)::text::uuid AND state='uploading';

-- name: AbandonSandboxNamedVolumeVersion :execrows
-- An upload that never ended. The forks waiting for it fail
-- (FailSandboxForksWithoutVolumes).
UPDATE sandbox_named_volume_versions SET state='deleted', deleted_at=now()
 WHERE id=sqlc.arg(version_id)::text::uuid AND state='uploading';

-- name: FailSandboxForksWithoutVolumes :execrows
-- A fork whose private copy of a written volume never came does not start:
-- its memory expects that data. No version to copy means the capture's node
-- cloned none (a vmmd from before these forks); an hour is longer than an
-- upload may take.
UPDATE sandbox_sessions f SET state='failed', outcome_code='fork_volume_unavailable',
  outcome_message='a named volume of the forked session could not be copied', closed_at=now(), updated_at=now()
 WHERE f.state='queued' AND f.fork_capture_id IS NOT NULL
   AND EXISTS (SELECT 1 FROM sandbox_named_volumes p LEFT JOIN sandbox_named_volume_versions x ON x.id=p.copy_from_version_id
                WHERE p.private_session_id=f.id AND p.latest_version_id IS NULL AND p.deleted_at IS NULL
                  AND (p.copy_from_version_id IS NULL OR x.state='deleted' OR p.created_at < now() - interval '1 hour'));

-- name: DeleteEndedSandboxForkVolumes :execrows
-- A fork's private copies go with it; the volume sweeps then delete their
-- versions and node copies. One a live session or checkpoint still reads,
-- or a new volume is being copied from, waits.
UPDATE sandbox_named_volumes p SET deleted_at=now(), updated_at=now(), writer_session_id=NULL
 WHERE p.private_session_id IS NOT NULL AND p.deleted_at IS NULL
   AND NOT EXISTS (SELECT 1 FROM sandbox_sessions f WHERE f.id=p.private_session_id
                    AND (f.closed_at IS NULL OR f.closed_at > now() - interval '1 minute'))
   AND NOT EXISTS (SELECT 1 FROM sandbox_session_volume_attachments a JOIN sandbox_sessions s ON s.id=a.session_id
                    WHERE a.volume_id=p.id AND s.closed_at IS NULL)
   AND NOT EXISTS (SELECT 1 FROM sandbox_checkpoint_volumes c JOIN sandbox_checkpoints k ON k.id=c.checkpoint_id
                    WHERE c.volume_id=p.id AND k.deleted_at IS NULL)
   AND NOT EXISTS (SELECT 1 FROM sandbox_named_volume_versions x JOIN sandbox_named_volumes c ON c.copy_from_version_id=x.id
                    WHERE x.volume_id=p.id AND c.deleted_at IS NULL);

-- name: ListSandboxVolumeAccounts :many
-- Accounts that ever stored a volume's backup: chunk collection visits each
-- (ADR-20261227150000 §3).
SELECT a.account_id::text AS account_id FROM (
  SELECT DISTINCT account_id FROM sandbox_volume_backups
  UNION SELECT DISTINCT account_id FROM sandbox_named_volume_versions) a
 ORDER BY 1;

-- name: ListStoredSandboxVolumeManifests :many
-- The backups and versions of an account the shared store must hold.
SELECT b.session_id::text AS volume_id, b.id::text AS backup_id FROM sandbox_volume_backups b
 WHERE b.account_id=sqlc.arg(account_id)::text::uuid AND b.state='stored'
UNION ALL
SELECT x.volume_id::text AS volume_id, x.id::text AS backup_id FROM sandbox_named_volume_versions x
 WHERE x.account_id=sqlc.arg(account_id)::text::uuid AND x.state='stored';

-- name: CopySandboxSessionVolumeAttachments :execrows
-- A fork attaches its source's read-only versions, in the same drives.
INSERT INTO sandbox_session_volume_attachments (session_id, volume_id, account_id, mode, version_id, mount_path, position)
SELECT sqlc.arg(to_session_id)::text::uuid, a.volume_id, a.account_id, 'ro', a.version_id, a.mount_path, a.position
 FROM sandbox_session_volume_attachments a
 WHERE a.session_id=sqlc.arg(from_session_id)::text::uuid AND a.mode='ro' AND a.version_id IS NOT NULL;

-- name: InsertSandboxCheckpointVolumes :execrows
-- A checkpoint keeps its source's read-only versions.
INSERT INTO sandbox_checkpoint_volumes (checkpoint_id, volume_id, account_id, version_id, mount_path, position)
SELECT sqlc.arg(checkpoint_id)::text::uuid, a.volume_id, a.account_id, a.version_id, a.mount_path, a.position
 FROM sandbox_session_volume_attachments a
 WHERE a.session_id=sqlc.arg(session_id)::text::uuid AND a.mode='ro' AND a.version_id IS NOT NULL;

-- name: CountSandboxCheckpointVolumes :one
SELECT count(*)::bigint FROM sandbox_checkpoint_volumes WHERE checkpoint_id=sqlc.arg(checkpoint_id)::text::uuid;

-- name: AttachSandboxCheckpointVolumes :execrows
-- A session started from a checkpoint attaches its versions, of volumes
-- still live.
INSERT INTO sandbox_session_volume_attachments (session_id, volume_id, account_id, mode, version_id, mount_path, position)
SELECT sqlc.arg(session_id)::text::uuid, c.volume_id, c.account_id, 'ro', c.version_id, c.mount_path, c.position
 FROM sandbox_checkpoint_volumes c JOIN sandbox_named_volumes v ON v.id=c.volume_id AND v.deleted_at IS NULL
 WHERE c.checkpoint_id=sqlc.arg(checkpoint_id)::text::uuid;

-- name: CountLiveSandboxCheckpointsOfVolume :one
-- Live checkpoints whose sessions attach the volume.
SELECT count(*)::bigint FROM sandbox_checkpoint_volumes c JOIN sandbox_checkpoints k ON k.id=c.checkpoint_id
 WHERE c.volume_id=sqlc.arg(volume_id)::text::uuid AND k.deleted_at IS NULL;

-- name: RecordSandboxNamedVolumeVersion :one
-- The writer's vmmd stored a version of its named volume: it is the
-- newest, on the writer's node. Only the session holding the writer lease,
-- under its lease token, records one; the final one, taken as the session
-- ended, releases the lease (ADR-20261209094558 §2.4). It returns the node
-- that held the writer's copy before, when another: that copy is stale.
WITH holder AS (
  SELECT v.id, v.account_id, coalesce(v.node_id, '') AS prev_node FROM sandbox_named_volumes v JOIN sandbox_sessions s ON s.id=v.writer_session_id
   WHERE v.id=sqlc.arg(volume_id)::text::uuid AND s.id=sqlc.arg(session_id)::text::uuid
     AND s.lease_token=sqlc.arg(lease_token)::text AND v.deleted_at IS NULL
), version AS (
  INSERT INTO sandbox_named_volume_versions (id, volume_id, account_id, session_id, node_id, reason, state, size_bytes,
    data_chunks, uploaded_bytes, stored_at)
  SELECT sqlc.arg(version_id)::text::uuid, h.id, h.account_id, sqlc.arg(session_id)::text::uuid, sqlc.arg(node_id)::text,
    sqlc.arg(reason)::text, 'stored', sqlc.arg(size_bytes)::bigint, sqlc.arg(data_chunks)::integer,
    sqlc.arg(uploaded_bytes)::bigint, now()
  FROM holder h
  ON CONFLICT (id) DO NOTHING
  RETURNING volume_id
)
UPDATE sandbox_named_volumes v SET latest_version_id=sqlc.arg(version_id)::text::uuid, node_id=sqlc.arg(node_id)::text,
  writer_session_id=CASE WHEN sqlc.arg(final)::boolean THEN NULL ELSE v.writer_session_id END,
  -- A requested version answers every request made before agentd asked for
  -- it; a final one ends the writer, and with it any request.
  version_requested_at=CASE WHEN sqlc.arg(final)::boolean THEN NULL
    WHEN v.version_requested_at <= sqlc.arg(requested_before)::timestamptz THEN NULL ELSE v.version_requested_at END,
  unsaved_writes=false, updated_at=now()
 FROM version x WHERE v.id=x.volume_id
RETURNING v.id::text AS id, (SELECT h.prev_node FROM holder h)::text AS previous_node_id;

-- name: RequestSandboxNamedVolumeVersion :one
-- apid asks the volume's writer for a version now (ADR-20261209094558 §2.3):
-- the writer's lease renewal reports it to agentd. No row: no writer that
-- runs or will, so no renewal would report it; a paused writer's newest
-- version is its pause's.
UPDATE sandbox_named_volumes v SET version_requested_at=coalesce(v.version_requested_at, now()), updated_at=now()
  FROM sandbox_sessions s
 WHERE v.id=sqlc.arg(volume_id)::text::uuid AND v.account_id=sqlc.arg(account_id)::text::uuid
   AND v.deleted_at IS NULL AND s.id=v.writer_session_id
   AND s.state IN ('queued','starting','ready','frozen','resuming')
RETURNING v.version_requested_at;

-- name: ReleaseEndedSandboxNamedVolumeWriters :many
-- A writer that ended without a final version (its node was lost, or the
-- backup failed) gives the lease up after a minute; the next writer starts
-- from the newest stored version, or on the same node from its copy. That one
-- has writes no version has when the writer had a VM (a pause clears node_id)
-- or its pause stored no version (ADR-20261228053000 §3).
UPDATE sandbox_named_volumes v SET writer_session_id=NULL, version_requested_at=NULL, updated_at=now(),
  unsaved_writes=v.unsaved_writes OR s.node_id IS NOT NULL OR EXISTS (SELECT 1 FROM sandbox_session_volume_attachments a
    WHERE a.session_id=s.id AND a.volume_id=v.id AND a.pause_version_missing_at IS NOT NULL)
  FROM sandbox_sessions s
 WHERE s.id=v.writer_session_id AND s.closed_at IS NOT NULL AND s.closed_at < now() - interval '1 minute'
RETURNING v.id::text AS id, v.account_id::text AS account_id;

-- name: SupersededSandboxNamedVolumeVersions :many
-- Versions no longer kept (ADR-20261209094558 §2.6): not the newest, not
-- one a live reader attaches, replaced by a later one before the keep window
-- (so a rollback reaches any state the volume had within it), or a periodic one
-- with a later version in the same ten minutes (ADR-20261227150000 §2). A deleted
-- volume keeps none, but a version a pending copy names stays until the
-- copy is stored.
SELECT x.id::text AS version_id, x.volume_id::text AS volume_id, x.account_id::text AS account_id
 FROM sandbox_named_volume_versions x JOIN sandbox_named_volumes v ON v.id=x.volume_id
 WHERE x.state='stored'
   AND (v.deleted_at IS NOT NULL OR (
        x.id IS DISTINCT FROM v.latest_version_id
    AND (EXISTS (SELECT 1 FROM sandbox_named_volume_versions y WHERE y.volume_id=x.volume_id AND y.stored_at IS NOT NULL
                  AND y.created_at > x.created_at AND y.created_at < now() - make_interval(hours => sqlc.arg(keep_hours)::integer))
      OR x.reason='periodic' AND x.created_at < now() - interval '10 minutes'
        AND EXISTS (SELECT 1 FROM sandbox_named_volume_versions y WHERE y.volume_id=x.volume_id AND y.state='stored'
                     AND y.created_at > x.created_at
                     AND date_bin('10 minutes', y.created_at, 'epoch')=date_bin('10 minutes', x.created_at, 'epoch')))
    AND NOT EXISTS (SELECT 1 FROM sandbox_session_volume_attachments a JOIN sandbox_sessions s ON s.id=a.session_id
                     WHERE a.version_id=x.id AND s.closed_at IS NULL)))
   AND NOT EXISTS (SELECT 1 FROM sandbox_named_volumes c WHERE c.copy_from_version_id=x.id AND c.deleted_at IS NULL)
   AND NOT EXISTS (SELECT 1 FROM sandbox_checkpoint_volumes c JOIN sandbox_checkpoints k ON k.id=c.checkpoint_id
                    WHERE c.version_id=x.id AND k.deleted_at IS NULL)
   -- An app asked for it by ID and may deploy with it again. A deleted app
   -- counts here and below while it can be restored.
   AND NOT EXISTS (SELECT 1 FROM app_volume_attachments av JOIN apps p ON p.id=av.app_id
                    WHERE av.version_id=x.id AND (p.deleted_at IS NULL OR p.delete_grace_until > now()))
   -- A deployment that may still boot reads it: one not yet over, or one of
   -- its app's newest superseded ones, which a rollback serves again
   -- (ADR-20261228093500 §2).
   AND NOT EXISTS (SELECT 1 FROM deployment_volume_attachments da
                     JOIN deployments d ON d.id=da.deployment_id JOIN apps p ON p.id=d.app_id
                    WHERE da.version_id=x.id AND d.deleted_at IS NULL AND (p.deleted_at IS NULL OR p.delete_grace_until > now())
                      AND (d.status NOT IN ('superseded', 'failed', 'cancelled')
                        OR d.status='superseded' AND (SELECT count(*) FROM deployments n
                             WHERE n.app_id=d.app_id AND n.scope=d.scope AND n.status='superseded' AND n.deleted_at IS NULL
                               AND (coalesce(n.serving_ended_at, n.created_at), n.id) > (coalesce(d.serving_ended_at, d.created_at), d.id))
                           < sqlc.arg(rollback_deployments)::integer))
   -- A job asked for it by ID, or a run that has not ended has it (§4).
   AND NOT EXISTS (SELECT 1 FROM job_volume_attachments ja JOIN jobs j ON j.id=ja.job_id
                    WHERE ja.version_id=x.id AND j.status<>'deleted')
   AND NOT EXISTS (SELECT 1 FROM job_run_volume_attachments ra JOIN job_runs jr ON jr.id=ra.run_id
                    WHERE ra.version_id=x.id AND jr.aggregate_status IN ('queued', 'running'))
 ORDER BY x.created_at LIMIT sqlc.arg(max_rows)::integer;

-- name: LockSandboxNamedVolumeVersion :exec
-- Waits out a create that attaches or copies the version (it holds the row
-- FOR SHARE), so the next statement sees what it wrote.
SELECT id FROM sandbox_named_volume_versions WHERE id=sqlc.arg(version_id)::text::uuid FOR UPDATE;

-- name: MarkSandboxNamedVolumeVersionDeleted :execrows
-- The sweep's conditions again, after the lock: a version attached, copied
-- or made newest since it was listed stays.
UPDATE sandbox_named_volume_versions x SET state='deleted', deleted_at=now()
  FROM sandbox_named_volumes v
 WHERE x.id=sqlc.arg(version_id)::text::uuid AND v.id=x.volume_id AND x.state='stored'
   AND (v.deleted_at IS NOT NULL OR (
        x.id IS DISTINCT FROM v.latest_version_id
    AND NOT EXISTS (SELECT 1 FROM sandbox_session_volume_attachments a JOIN sandbox_sessions s ON s.id=a.session_id
                     WHERE a.version_id=x.id AND s.closed_at IS NULL)))
   AND NOT EXISTS (SELECT 1 FROM sandbox_named_volumes c WHERE c.copy_from_version_id=x.id AND c.deleted_at IS NULL)
   AND NOT EXISTS (SELECT 1 FROM sandbox_checkpoint_volumes c JOIN sandbox_checkpoints k ON k.id=c.checkpoint_id
                    WHERE c.version_id=x.id AND k.deleted_at IS NULL)
   -- An app asked for it by ID and may deploy with it again. A deleted app
   -- counts here and below while it can be restored.
   AND NOT EXISTS (SELECT 1 FROM app_volume_attachments av JOIN apps p ON p.id=av.app_id
                    WHERE av.version_id=x.id AND (p.deleted_at IS NULL OR p.delete_grace_until > now()))
   -- A deployment that may still boot reads it: one not yet over, or one of
   -- its app's newest superseded ones, which a rollback serves again
   -- (ADR-20261228093500 §2).
   AND NOT EXISTS (SELECT 1 FROM deployment_volume_attachments da
                     JOIN deployments d ON d.id=da.deployment_id JOIN apps p ON p.id=d.app_id
                    WHERE da.version_id=x.id AND d.deleted_at IS NULL AND (p.deleted_at IS NULL OR p.delete_grace_until > now())
                      AND (d.status NOT IN ('superseded', 'failed', 'cancelled')
                        OR d.status='superseded' AND (SELECT count(*) FROM deployments n
                             WHERE n.app_id=d.app_id AND n.scope=d.scope AND n.status='superseded' AND n.deleted_at IS NULL
                               AND (coalesce(n.serving_ended_at, n.created_at), n.id) > (coalesce(d.serving_ended_at, d.created_at), d.id))
                           < sqlc.arg(rollback_deployments)::integer))
   -- A job asked for it by ID, or a run that has not ended has it (§4).
   AND NOT EXISTS (SELECT 1 FROM job_volume_attachments ja JOIN jobs j ON j.id=ja.job_id
                    WHERE ja.version_id=x.id AND j.status<>'deleted')
   AND NOT EXISTS (SELECT 1 FROM job_run_volume_attachments ra JOIN job_runs jr ON jr.id=ra.run_id
                    WHERE ra.version_id=x.id AND jr.aggregate_status IN ('queued', 'running'));

-- name: DeletedSandboxNamedVolumeCopies :many
-- Deleted named volumes whose node still holds the writer's copy.
SELECT v.id::text AS volume_id, v.account_id::text AS account_id, v.node_id::text AS node_id
 FROM sandbox_named_volumes v
 WHERE v.deleted_at IS NOT NULL AND v.node_id IS NOT NULL
 ORDER BY v.deleted_at LIMIT sqlc.arg(max_rows)::integer;

-- name: ClearSandboxNamedVolumeNode :exec
UPDATE sandbox_named_volumes SET node_id=NULL, updated_at=now()
 WHERE id=sqlc.arg(volume_id)::text::uuid AND deleted_at IS NOT NULL;

-- name: SandboxStorageBilledAccounts :many
-- ADR-20261122132055 §8 amendment 2: the accounts with metered sandbox
-- storage in [from, to).
SELECT DISTINCT account_id::text AS account_id FROM sandbox_storage_hours
WHERE hour >= sqlc.arg(from_hour)::timestamptz AND hour < sqlc.arg(to_hour)::timestamptz
ORDER BY account_id;

-- name: SandboxStorageByteHours :one
-- An account's stored byte-hours in [from, to): each metered hour's bytes,
-- summed.
SELECT COALESCE(sum(capture_bytes + volume_bytes + browser_profile_bytes + browser_recording_bytes), 0)::bigint AS byte_hours
FROM sandbox_storage_hours
WHERE account_id = sqlc.arg(account_id)::text::uuid AND hour >= sqlc.arg(from_hour)::timestamptz AND hour < sqlc.arg(to_hour)::timestamptz;

-- name: SandboxStorageUnclosedMonths :many
-- The UTC months before before_hour that hold metered sandbox storage of
-- an account without a closed record for that month, oldest first.
SELECT DISTINCT (date_trunc('month', h.hour AT TIME ZONE 'UTC') AT TIME ZONE 'UTC')::timestamptz AS month
FROM sandbox_storage_hours h
WHERE h.hour < sqlc.arg(before_hour)::timestamptz
  AND NOT EXISTS (
    SELECT 1 FROM sandbox_storage_billing_periods p
    WHERE p.account_id = h.account_id
      AND p.period_start = date_trunc('month', h.hour AT TIME ZONE 'UTC') AT TIME ZONE 'UTC')
ORDER BY month;

-- name: SandboxStorageUndeliveredPeriods :many
-- ADR-20261122132055 §8 amendment 2: closed months from from_period on whose
-- month-close step has not been delivered under this provider and mode.
SELECT p.account_id::text AS account_id, p.period_start, p.stored_byte_hours, p.included_byte_hours,
    p.millicents_per_gib_month, p.storage_millicents, p.finalized_at
FROM sandbox_storage_billing_periods p
WHERE p.period_start >= sqlc.arg(from_period)::timestamptz
  AND NOT EXISTS (
    SELECT 1 FROM sandbox_storage_billing_progress g
    WHERE g.provider = sqlc.arg(provider)::text AND g.mode = sqlc.arg(mode)::text
      AND g.account_id = p.account_id AND g.period_start = p.period_start AND g.closed_at IS NOT NULL)
ORDER BY p.period_start, p.account_id;

-- name: GetSandboxStorageBillingPeriod :one
SELECT stored_byte_hours, included_byte_hours, millicents_per_gib_month, storage_millicents, finalized_at
FROM sandbox_storage_billing_periods
WHERE account_id = sqlc.arg(account_id)::text::uuid AND period_start = sqlc.arg(period_start)::timestamptz;

-- name: InsertSandboxStorageBillingPeriod :exec
-- A closed month is immutable: a second apid replica's insert is a no-op.
INSERT INTO sandbox_storage_billing_periods (account_id, period_start, period_end, stored_byte_hours,
    included_byte_hours, millicents_per_gib_month, storage_millicents)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(period_start)::timestamptz, sqlc.arg(period_end)::timestamptz, sqlc.arg(stored_byte_hours),
    sqlc.arg(included_byte_hours), sqlc.arg(millicents_per_gib_month), sqlc.arg(storage_millicents))
ON CONFLICT (account_id, period_start) DO NOTHING;
-- name: LockAgentEventEndpoint :exec
SELECT pg_advisory_xact_lock(hashtextextended('agent-events:' || sqlc.arg(endpoint_id)::text, 0));

-- name: FindAgentEventWebhook :one
SELECT * FROM agent_event_webhooks WHERE id = sqlc.arg(id)::uuid;

-- name: FindAgentEventWebhookCall :one
SELECT * FROM agent_event_webhooks WHERE endpoint_id = $1 AND thread_id = $2 AND tool_call_id = $3;

-- name: CountAgentEventWebhooks :one
SELECT count(*)::integer FROM agent_event_webhooks WHERE endpoint_id = $1 AND expires_at > $2;

-- name: InsertAgentEventWebhook :one
INSERT INTO agent_event_webhooks (account_id, endpoint_id, thread_id, tool_call_id, source, issued_at,
  issuer_org, issuer_account, issuer_revision, expires_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING *;

-- name: ListAgentEventSubscriptions :many
WITH registrations AS (
 SELECT s.id, s.webhook_id, s.event_type, s.watch_id, s.expires_at, s.cancelled_at,
  ''::text AS source, ''::text AS app_slug, h.account_id, h.endpoint_id, h.thread_id,
  h.issued_at, h.issuer_org, h.issuer_account, h.issuer_revision
 FROM agent_event_subscriptions s JOIN agent_event_webhooks h ON h.id = s.webhook_id
 UNION ALL
 SELECT p.id, NULL::uuid, p.event_type, ''::text, p.expires_at, p.cancelled_at,
  p.source, p.app_slug, p.account_id, p.endpoint_id, p.thread_id,
  p.issued_at, p.issuer_org, p.issuer_account, p.issuer_revision FROM agent_platform_current p
)
SELECT s.id, s.webhook_id, s.event_type, s.watch_id, s.expires_at, s.source, s.app_slug
 FROM registrations s
 WHERE s.account_id = sqlc.arg(account_id)::uuid AND s.endpoint_id = sqlc.arg(endpoint_id)::uuid
 AND s.thread_id = sqlc.arg(thread_id)::text AND s.issued_at > sqlc.arg(revoked_before)::timestamptz
 AND s.issuer_org = sqlc.arg(issuer_org)::text AND s.issuer_account = sqlc.arg(issuer_account)::text
 AND s.issuer_revision = sqlc.arg(issuer_revision)::bigint
 AND s.cancelled_at IS NULL AND s.expires_at > sqlc.arg(now)::timestamptz
 AND s.id > sqlc.arg(after_id)::uuid ORDER BY s.id LIMIT sqlc.arg(max_rows)::integer;

-- name: HookAgentEventSubscriptions :many
SELECT * FROM agent_event_subscriptions WHERE webhook_id = $1 ORDER BY created_at, id;

-- name: FindAgentEventSubscription :one
SELECT h.account_id, h.endpoint_id, h.thread_id, h.issued_at, h.issuer_org, h.issuer_account, h.issuer_revision
 FROM agent_event_subscriptions s JOIN agent_event_webhooks h ON h.id = s.webhook_id
 WHERE s.id = sqlc.arg(id)::uuid
UNION ALL
SELECT p.account_id, p.endpoint_id, p.thread_id, p.issued_at, p.issuer_org, p.issuer_account, p.issuer_revision
 FROM agent_platform_current p WHERE p.id = sqlc.arg(id)::uuid;

-- name: InsertAgentEventSubscription :one
INSERT INTO agent_event_subscriptions (webhook_id, tool_call_id, event_type, watch_id, created_at, expires_at)
VALUES ($1,$2,$3,$4,$5,$6) RETURNING *;

-- name: CancelAgentEventSubscription :exec
WITH cancelled AS (
 UPDATE agent_platform_subscriptions SET cancelled_at = coalesce(cancelled_at,sqlc.arg(now)::timestamptz)
 WHERE id = sqlc.arg(id)::uuid
)
UPDATE agent_event_subscriptions SET cancelled_at = coalesce(cancelled_at,sqlc.arg(now)::timestamptz) WHERE id = sqlc.arg(id)::uuid;

-- name: FindAgentWebhookReceipt :one
SELECT * FROM agent_webhook_receipts WHERE webhook_id = $1 AND event_id = $2;

-- name: CountAgentWebhookReceipts :one
SELECT count(*)::integer FROM agent_webhook_receipts WHERE webhook_id = $1 AND received_at >= $2;

-- name: InsertAgentWebhookReceipt :exec
INSERT INTO agent_webhook_receipts (webhook_id, event_id, subscription_id, received_at, event_body) VALUES ($1,$2,$3,$4,$5);

-- name: MarkAgentWebhookDelivered :exec
UPDATE agent_webhook_receipts SET delivered_at = coalesce(delivered_at,sqlc.arg(now)::timestamptz)
 WHERE webhook_id = sqlc.arg(webhook_id) AND event_id = sqlc.arg(event_id);

-- name: AgentEventHistory :many
SELECT event_body, received_at, delivered_at, event_id, true AS webhook FROM agent_webhook_receipts
 WHERE subscription_id = sqlc.arg(subscription_id)::uuid AND received_at >= sqlc.arg(since)::timestamptz
UNION ALL
SELECT event_body, received_at, delivered_at, event_id, false AS webhook FROM agent_platform_receipts
 WHERE subscription_id = sqlc.arg(subscription_id)::uuid AND received_at >= sqlc.arg(since)::timestamptz
 ORDER BY received_at DESC, event_id DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: SweepAgentWebhookReceipts :exec
DELETE FROM agent_webhook_receipts WHERE (webhook_id, event_id) IN
 (SELECT r.webhook_id, r.event_id FROM agent_webhook_receipts r WHERE r.received_at < $1 ORDER BY r.received_at LIMIT $2);

-- name: SweepAgentWebhooks :exec
DELETE FROM agent_event_webhooks WHERE id IN
 (SELECT h.id FROM agent_event_webhooks h WHERE h.expires_at <= $1 ORDER BY h.expires_at LIMIT $2);

-- name: AgentPlatformTarget :one
-- A workload can only select its inbox app. A key may name another app
-- after API authorization, in the same account and organization.
SELECT a.id, a.slug, a.org_id, e.app_id AS inbox_app_id
 FROM managed_realtime_endpoints e JOIN apps dest ON dest.id = e.app_id AND dest.account_id = e.account_id
 JOIN apps a ON a.account_id = e.account_id AND a.org_id IS NOT DISTINCT FROM dest.org_id
 WHERE e.id = sqlc.arg(endpoint_id) AND e.account_id = sqlc.arg(account_id) AND e.enabled
 AND a.id = coalesce(sqlc.narg(authorized_app_id)::uuid, e.app_id)
 AND (sqlc.arg(slug)::text = '' OR a.slug = sqlc.arg(slug))
 AND a.status <> 'deleted' AND dest.status <> 'deleted';

-- name: AgentPlatformRegistrations :many
SELECT * FROM agent_platform_subscriptions WHERE endpoint_id = $1 AND expires_at > $2
ORDER BY thread_id, tool_call_id;

-- name: InsertAgentPlatformSubscription :one
INSERT INTO agent_platform_subscriptions
(account_id, endpoint_id, inbox_app_id, app_id, org_id, thread_id, tool_call_id, source, event_type,
 issued_at, issuer_org, issuer_account, issuer_revision, expires_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14) RETURNING *;

-- name: ClaimAgentPlatformReceipts :many
-- Lease due receipts without holding any locks across inbox I/O. The next
-- lease recovers a dead worker or an ambiguous publish with the same key.
WITH due AS (
 SELECT r.subscription_id, r.event_id
 FROM agent_platform_receipts r JOIN agent_platform_current s ON s.id = r.subscription_id
 WHERE r.delivered_at IS NULL AND r.next_attempt_at <= sqlc.arg(as_of)::timestamptz
   AND r.received_at > sqlc.arg(cutoff)::timestamptz AND s.cancelled_at IS NULL
   AND s.expires_at > sqlc.arg(as_of)
 ORDER BY r.next_attempt_at, r.subscription_id, r.event_id
 LIMIT sqlc.arg(max_rows)::integer FOR UPDATE OF r SKIP LOCKED
), leased AS (
 UPDATE agent_platform_receipts r SET attempts = r.attempts + 1,
   next_attempt_at = sqlc.arg(as_of)::timestamptz + make_interval(secs => 30 * (1 << least(r.attempts, 5)))
 FROM due d WHERE r.subscription_id = d.subscription_id AND r.event_id = d.event_id
 RETURNING r.subscription_id, r.event_id, r.event_body
)
SELECT s.id, s.account_id, s.endpoint_id, s.thread_id, s.tool_call_id, s.issued_at, s.expires_at,
 s.issuer_org, s.issuer_account, s.issuer_revision, l.event_id, l.event_body
FROM leased l JOIN agent_platform_subscriptions s ON s.id = l.subscription_id;

-- name: MarkAgentPlatformDelivered :exec
UPDATE agent_platform_receipts SET delivered_at = coalesce(delivered_at, sqlc.arg(as_of)::timestamptz)
WHERE subscription_id = sqlc.arg(subscription_id) AND event_id = sqlc.arg(event_id);

-- name: SweepAgentPlatformEvents :exec
WITH cleared AS (
 DELETE FROM agent_platform_receipts WHERE (subscription_id, event_id) IN
 (SELECT r.subscription_id, r.event_id FROM agent_platform_receipts r
  WHERE r.received_at < sqlc.arg(cutoff)::timestamptz ORDER BY r.received_at LIMIT 500)
)
DELETE FROM agent_platform_subscriptions WHERE id IN
 (SELECT s.id FROM agent_platform_subscriptions s WHERE s.expires_at < sqlc.arg(cutoff)
 ORDER BY s.expires_at LIMIT 50);

-- name: LockAgentHandoffs :exec
SELECT pg_advisory_xact_lock(hashtextextended('agent-handoffs:' || sqlc.arg(account_id)::text, 0));

-- name: AgentHandoffRoute :one
-- Opt in by provisioning an ordered agent inbox on the handoffs endpoint.
SELECT s.id AS sender_id, s.slug AS sender_app, s.org_id, a.id AS recipient_id, e.id AS recipient_endpoint
 FROM managed_realtime_endpoints origin JOIN apps s ON s.id = origin.app_id AND s.account_id = origin.account_id
 JOIN apps a ON a.account_id = s.account_id AND a.org_id IS NOT DISTINCT FROM s.org_id AND a.id <> s.id
 JOIN managed_realtime_endpoints e ON e.app_id = a.id AND e.account_id = a.account_id
 WHERE origin.id = sqlc.arg(sender_endpoint) AND origin.account_id = sqlc.arg(account_id) AND origin.enabled
 AND a.slug = sqlc.arg(agent) AND e.enabled AND e.slug = 'handoffs'
 AND a.status <> 'deleted' AND s.status <> 'deleted' AND a.preview_of_slug IS NULL AND s.preview_of_slug IS NULL
 AND NOT EXISTS (SELECT 1 FROM scenario_test_action_policies p WHERE p.app_id IN (a.id, s.id))
 AND (sqlc.arg(allow_paused)::boolean OR EXISTS (
    SELECT 1 FROM managed_realtime_consumer_groups g WHERE g.endpoint_id = e.id
    AND g.channel = 'agent-inbox' AND g.ordering_metadata_key = 'thread_id' AND g.paused_at IS NULL AND NOT g.draining));

-- name: CountAgentHandoffs :one
SELECT count(*)::integer FROM agent_handoffs WHERE account_id = $1 AND created_at > $2;

-- name: InsertAgentHandoff :one
INSERT INTO agent_handoffs (account_id, org_id, sender_app_id, sender_app, sender_endpoint, sender_thread, sender_call,
 sender_issued_at, sender_org, sender_account, sender_revision, recipient_app_id, recipient_app, recipient_endpoint,
 request_body, created_at, expires_at, next_attempt_at, result_schema, required_artifacts,
 recipient_account_id, listing_id, allowance_id, holds, share_topics, skill, price_cents, a2a_remote_id)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,
 CASE WHEN cardinality(sqlc.arg(holds)::text[]) = 0 THEN $16::timestamptz END,
 sqlc.narg(result_schema),sqlc.arg(required_artifacts)::text[],
 sqlc.narg(recipient_account_id),sqlc.narg(listing_id),sqlc.narg(allowance_id),sqlc.arg(holds)::text[],
 sqlc.arg(share_topics)::text[], sqlc.arg(skill), sqlc.arg(price_cents), sqlc.narg(a2a_remote_id))
RETURNING *;

-- name: AgentHandoffByCall :one
SELECT * FROM agent_handoffs WHERE sender_endpoint = $1 AND sender_thread = $2 AND sender_call = $3;

-- name: FindAgentHandoff :one
SELECT * FROM agent_handoffs h WHERE h.id = $1
 AND ((h.account_id = $2 AND h.sender_endpoint = sqlc.arg(endpoint_id)::uuid)
   OR (coalesce(h.recipient_account_id, h.account_id) = $2 AND h.recipient_endpoint = sqlc.arg(endpoint_id) AND cardinality(h.holds) = 0))
 AND (h.finished_at IS NULL OR h.finished_at > sqlc.arg(cutoff)::timestamptz);

-- name: AcceptAgentHandoff :one
UPDATE agent_handoffs SET state = 'accepted', accepted_at = sqlc.arg(as_of)::timestamptz,
 recipient_call = sqlc.arg(call_id), recipient_issued_at = sqlc.arg(issued_at), recipient_org = sqlc.arg(issuer_org),
 recipient_account = sqlc.arg(issuer_account), recipient_revision = sqlc.arg(revision), next_attempt_at = sqlc.arg(as_of)
 WHERE id = sqlc.arg(id) AND state = 'pending' AND expires_at > sqlc.arg(as_of)
 RETURNING *;

-- name: FinishAgentHandoff :one
UPDATE agent_handoffs SET state = sqlc.arg(final_state), result_body = sqlc.narg(result_body),
 finished_at = sqlc.arg(as_of)::timestamptz, next_attempt_at = sqlc.arg(as_of)
 WHERE id = sqlc.arg(id) AND expires_at > sqlc.arg(as_of)
 AND (state = 'accepted' OR (state = 'pending' AND sqlc.arg(final_state)::text IN ('cancelled','declined')))
 RETURNING *;

-- name: SweepAgentHandoffs :exec
-- After a long outage an unprocessed expiry may already be past retention.
-- Delete it directly. Sibling writes in this statement share a snapshot.
WITH due AS (
 SELECT h.id, h.expires_at, h.sender_app, h.recipient_app, h.listing_id FROM agent_handoffs h WHERE h.finished_at IS NULL AND h.expires_at <= sqlc.arg(as_of)::timestamptz
 ORDER BY h.expires_at LIMIT 200 FOR UPDATE SKIP LOCKED
), expired AS (
 UPDATE agent_handoffs h SET state = 'expired', finished_at = h.expires_at, next_attempt_at = sqlc.arg(as_of)
 FROM due d WHERE h.id = d.id AND d.expires_at > sqlc.arg(cutoff)::timestamptz
), mission_expired AS (
 -- ADR-20261218143724: an expiry of a mission thread's handoff joins its timeline.
 -- As in InsertAgentMissionHandoffEvent, another account's own handoffs stay
 -- hidden from the owner.
 INSERT INTO agent_mission_events (mission_id, at, kind, app, thread_id, depth, handoff_id, peer_app, outside)
 SELECT t.mission_id, d.expires_at, 'handoff_expired', d.sender_app, t.thread_id, t.depth, d.id, d.recipient_app,
  t.outside AND d.listing_id IS NULL
 FROM due d JOIN agent_mission_threads t ON t.handoff_id = d.id
 JOIN agent_missions m ON m.id = t.mission_id AND m.state = 'open'
 WHERE d.expires_at > sqlc.arg(cutoff)::timestamptz
), stale AS (
 SELECT h.id FROM agent_handoffs h WHERE h.finished_at <= sqlc.arg(cutoff)::timestamptz
 ORDER BY h.finished_at LIMIT 200 FOR UPDATE SKIP LOCKED
)
DELETE FROM agent_handoffs WHERE id IN (
 SELECT s.id FROM stale s UNION ALL SELECT d.id FROM due d WHERE d.expires_at <= sqlc.arg(cutoff)::timestamptz
);

-- name: ClaimAgentHandoffs :many
-- Tasks to outside A2A agents (outside) are claimed by their own worker. An
-- inbound A2A message is delivered once all its file parts are stored.
WITH due AS (
 SELECT h.id FROM agent_handoffs h WHERE h.next_attempt_at <= sqlc.arg(as_of)::timestamptz
 AND (h.finished_at IS NOT NULL OR h.expires_at > sqlc.arg(as_of))
 AND (h.a2a_remote_id IS NOT NULL) = sqlc.arg(outside)::boolean
 AND NOT (h.a2a_consumer_id IS NOT NULL AND h.finished_at IS NULL AND EXISTS (SELECT 1 FROM agent_artifacts f
   WHERE f.copy_handoff_id = h.id AND f.copy_of IS NULL AND f.copied_at IS NULL AND f.deleted_at IS NULL))
 ORDER BY h.next_attempt_at, h.id LIMIT sqlc.arg(max_rows)::integer FOR UPDATE SKIP LOCKED
)
UPDATE agent_handoffs SET next_attempt_at = sqlc.arg(lease_until)::timestamptz
 WHERE id IN (SELECT due.id FROM due)
 RETURNING *;

-- name: MarkAgentHandoffDelivered :exec
-- A delayed offer acknowledgement must never swallow a later state.
-- Nor an A2A answer not yet delivered to the receiving thread (slice 5b).
-- Anything scheduled during the delivery (another question, an answer)
-- replaced the lease and stays due.
UPDATE agent_handoffs SET next_attempt_at = NULL WHERE id = sqlc.arg(id) AND state = sqlc.arg(state)
 AND next_attempt_at = sqlc.arg(lease)::timestamptz AND a2a_delivered = a2a_answered;

-- name: RetryAgentHandoffDelivery :exec
UPDATE agent_handoffs SET next_attempt_at = sqlc.arg(retry_at)::timestamptz
 WHERE id = sqlc.arg(id) AND next_attempt_at = sqlc.arg(lease)::timestamptz;

-- name: LockHumanInputAccount :exec
SELECT pg_advisory_xact_lock(hashtextextended('agent-human-inputs:' || sqlc.arg(account_id)::text, 0));

-- name: CountHumanInputs :one
SELECT count(*)::integer AS total,
 (count(*) FILTER (WHERE state='pending' AND expires_at > sqlc.arg(as_of)::timestamptz))::integer AS pending
 FROM agent_human_inputs WHERE account_id=sqlc.arg(account_id) AND created_at > sqlc.arg(since)::timestamptz;

-- name: CreateHumanInput :one
INSERT INTO agent_human_inputs (account_id, app_id, org_id, app_slug, endpoint_id, thread_id, tool_call_id, issued_at,
 issuer_org, issuer_account, issuer_revision, definition, created_at, expires_at)
SELECT e.account_id, a.id, a.org_id, a.slug, e.id, sqlc.arg(thread_id), sqlc.arg(call_id), sqlc.arg(issued_at),
 sqlc.arg(issuer_org), sqlc.arg(issuer_account), sqlc.arg(revision), sqlc.arg(definition), sqlc.arg(created_at), sqlc.arg(expires_at)
 FROM managed_realtime_endpoints e JOIN apps a ON a.id=e.app_id AND a.account_id=e.account_id
 WHERE e.id=sqlc.arg(endpoint_id) AND e.account_id=sqlc.arg(account_id) AND e.enabled
 AND a.status <> 'deleted' AND a.preview_of_slug IS NULL
 AND NOT EXISTS (SELECT 1 FROM scenario_test_action_policies p WHERE p.app_id=a.id)
 RETURNING *;

-- name: HumanInputByCall :one
SELECT i.* FROM agent_human_inputs i WHERE i.endpoint_id=$1 AND i.thread_id=$2 AND i.tool_call_id=$3;

-- name: RegisterHumanInput :exec
-- The expiry sweep can run before a slow or retried receipt lands.
UPDATE agent_human_inputs SET registered=true,
 next_attempt_at=CASE WHEN state='expired' THEN closed_at ELSE next_attempt_at END
 WHERE id=$1 AND state IN ('pending','expired') AND NOT registered;

-- name: LiveHumanInput :one
SELECT i.* FROM agent_human_inputs i JOIN agent_live_inputs v ON v.id=i.id
 WHERE i.id=$1 AND i.account_id=$2 AND (i.closed_at IS NULL OR i.closed_at > sqlc.arg(cutoff)::timestamptz);

-- name: PendingHumanInputs :many
SELECT i.* FROM agent_human_inputs i JOIN agent_live_inputs v ON v.id=i.id
 WHERE i.account_id=$1 AND i.state='pending' AND i.registered AND i.expires_at > $2
 ORDER BY i.expires_at,i.id;

-- name: CloseHumanInput :one
UPDATE agent_human_inputs i SET state=sqlc.arg(final_state), answer=sqlc.narg(answer), answered_by=sqlc.narg(answered_by),
 closed_at=sqlc.arg(as_of)::timestamptz, next_attempt_at=sqlc.arg(as_of)
 WHERE i.id=sqlc.arg(id) AND i.account_id=sqlc.arg(account_id) AND i.registered
 AND i.state='pending' AND i.expires_at > sqlc.arg(as_of) AND EXISTS (SELECT 1 FROM agent_live_inputs v WHERE v.id=i.id)
 RETURNING i.*;

-- name: SweepHumanInputs :exec
WITH due AS (
 SELECT i.id,i.expires_at FROM agent_human_inputs i WHERE i.state='pending' AND i.expires_at <= sqlc.arg(as_of)::timestamptz
 ORDER BY i.expires_at LIMIT 200 FOR UPDATE SKIP LOCKED
), expired AS (
 UPDATE agent_human_inputs i SET state='expired', closed_at=i.expires_at,
 next_attempt_at=CASE WHEN i.registered THEN sqlc.arg(as_of)::timestamptz END
 FROM due d WHERE i.id=d.id AND d.expires_at > sqlc.arg(cutoff)::timestamptz
), stale AS (
 SELECT i.id FROM agent_human_inputs i WHERE i.closed_at <= sqlc.arg(cutoff)::timestamptz
 ORDER BY i.closed_at LIMIT 200 FOR UPDATE SKIP LOCKED
)
DELETE FROM agent_human_inputs WHERE id IN (
 SELECT s.id FROM stale s UNION ALL SELECT d.id FROM due d WHERE d.expires_at <= sqlc.arg(cutoff)::timestamptz
);

-- name: ClaimHumanInputs :many
WITH due AS (
 SELECT i.id FROM agent_human_inputs i JOIN agent_live_inputs v ON v.id=i.id
 WHERE i.next_attempt_at <= sqlc.arg(as_of)::timestamptz AND i.closed_at > sqlc.arg(cutoff)::timestamptz
 ORDER BY i.next_attempt_at, i.id LIMIT sqlc.arg(max_rows)::integer FOR UPDATE OF i SKIP LOCKED
)
UPDATE agent_human_inputs SET next_attempt_at=sqlc.arg(as_of)::timestamptz + interval '30 seconds'
 WHERE id IN (SELECT due.id FROM due) RETURNING *;

-- name: MarkHumanInputDelivered :exec
UPDATE agent_human_inputs SET next_attempt_at=NULL WHERE id=$1;

-- ADR-20261214124000. The advisory lock protects a short transaction,
-- never the duration of a lease. Read the database clock after admission.
-- name: SerializeAgentLocks :exec
SELECT pg_advisory_xact_lock(hashtextextended('agent-locks:' || sqlc.arg(account_id)::text, 0));

-- name: AgentLockTime :one
SELECT clock_timestamp()::timestamptz AS as_of;

-- name: AgentLockRoute :one
SELECT r.* FROM agent_lock_routes r WHERE r.endpoint_id=sqlc.arg(endpoint_id) AND r.account_id=sqlc.arg(account_id)
 AND NOT EXISTS (SELECT 1 FROM agent_callback_revocations c WHERE c.endpoint_id=r.endpoint_id
   AND c.thread_id=sqlc.arg(thread_id) AND c.revoked_at >= sqlc.arg(issued_at)::timestamptz);

-- name: AgentLockCall :one
SELECT * FROM agent_lock_calls WHERE endpoint_id=$1 AND thread_id=$2 AND tool_call_id=$3;

-- name: CountAgentLocks :one
SELECT (SELECT count(*)::int FROM agent_resource_locks l WHERE l.account_id=sqlc.arg(account_id)
         AND l.state IN ('held','waiting')) AS active,
       (SELECT count(*)::int FROM agent_lock_calls c WHERE c.account_id=sqlc.arg(account_id)
         AND c.created_at > sqlc.arg(since)::timestamptz) AS calls;

-- name: SaveAgentLockCall :exec
INSERT INTO agent_lock_calls(endpoint_id,thread_id,tool_call_id,account_id,issued_at,request_hash,result,created_at)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8);

-- name: AddAgentLock :one
INSERT INTO agent_resource_locks(account_id,org_id,resource,app_id,app_slug,endpoint_id,thread_id,tool_call_id,
 issued_at,issuer_org,issuer_account,issuer_revision,ttl_seconds,state,created_at,wait_until,granted_at,expires_at)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18) RETURNING *;

-- name: ActiveAgentLocks :many
SELECT l.* FROM agent_resource_locks l
 WHERE l.account_id=sqlc.arg(account_id) AND l.org_id IS NOT DISTINCT FROM sqlc.narg(org_id)::uuid
 AND l.resource=sqlc.arg(resource) AND l.state IN ('held','waiting') ORDER BY l.ticket;

-- name: FindAgentLock :one
SELECT l.* FROM agent_resource_locks l JOIN agent_live_locks v ON v.id=l.id
 WHERE l.id=$1 AND l.account_id=$2 AND (l.closed_at IS NULL OR l.closed_at > sqlc.arg(cutoff)::timestamptz);

-- name: RegisterAgentLock :exec
UPDATE agent_resource_locks SET registered=true WHERE id=$1 AND NOT registered;

-- name: ExtendAgentLock :one
UPDATE agent_resource_locks SET expires_at=$2 WHERE id=$1 AND state='held'
 AND expires_at > clock_timestamp() RETURNING *;

-- name: ReleaseAgentLock :one
UPDATE agent_resource_locks SET state=CASE WHEN state='waiting' THEN 'cancelled' ELSE 'released' END,
 closed_at=sqlc.arg(as_of)::timestamptz,next_attempt_at=sqlc.arg(as_of)
 WHERE id=sqlc.arg(id) AND state IN ('held','waiting') RETURNING *;

-- name: CloseDueAgentLocks :exec
WITH due AS (
 SELECT l.id,NOT EXISTS (SELECT 1 FROM agent_live_locks v WHERE v.id=l.id) AS revoked
 FROM agent_resource_locks l WHERE l.account_id=sqlc.arg(account_id) AND l.state IN ('held','waiting')
)
UPDATE agent_resource_locks l SET
 state=CASE WHEN d.revoked THEN 'revoked' WHEN l.state='held' THEN 'expired' ELSE 'timed_out' END,
 closed_at=sqlc.arg(as_of)::timestamptz,
 next_attempt_at=CASE WHEN NOT d.revoked THEN sqlc.arg(as_of)::timestamptz END
 FROM due d WHERE d.id=l.id AND (d.revoked OR COALESCE(l.expires_at,l.wait_until)<=sqlc.arg(as_of));

-- name: PromoteAgentLocks :exec
-- A second apid cannot jump the queue during receipt delivery. The oldest
-- waiter is eligible only once its subscription has landed in the inbox.
WITH heads AS (
 SELECT DISTINCT ON (l.org_id,l.resource) l.id,l.state,l.registered FROM agent_resource_locks l
 WHERE l.account_id=sqlc.arg(account_id) AND l.state IN ('held','waiting')
 ORDER BY l.org_id,l.resource,l.ticket
)
UPDATE agent_resource_locks l SET state='held',granted_at=sqlc.arg(as_of)::timestamptz,
 expires_at=sqlc.arg(as_of)::timestamptz + l.ttl_seconds * interval '1 second',
 next_attempt_at=sqlc.arg(as_of)
 FROM heads h WHERE l.id=h.id AND h.state='waiting' AND h.registered;

-- name: DueAgentLockAccounts :many
SELECT l.account_id FROM agent_resource_locks l
 WHERE (l.state='held' AND l.expires_at <= now())
    OR (l.state='waiting' AND l.wait_until <= now())
    OR (l.state IN ('waiting','held') AND NOT EXISTS (SELECT 1 FROM agent_live_locks v WHERE v.id=l.id))
    OR (l.state='waiting' AND l.registered AND NOT EXISTS (
        SELECT 1 FROM agent_resource_locks p WHERE p.account_id=l.account_id AND p.org_id IS NOT DISTINCT FROM l.org_id
        AND p.resource=l.resource AND p.state IN ('held','waiting') AND p.ticket<l.ticket))
 GROUP BY l.account_id ORDER BY min(COALESCE(l.expires_at,l.wait_until)),l.account_id LIMIT sqlc.arg(max_rows)::int;

-- name: ClaimAgentLockEvents :many
WITH due AS (
 SELECT l.id FROM agent_resource_locks l JOIN agent_live_locks v ON v.id=l.id
 WHERE l.next_attempt_at <= now() AND l.registered AND (l.state <> 'held' OR l.expires_at>now())
 AND (l.closed_at IS NULL OR l.closed_at>now()-sqlc.arg(retention)::int*interval '1 second')
 ORDER BY l.next_attempt_at,l.ticket LIMIT sqlc.arg(max_rows)::int FOR UPDATE OF l SKIP LOCKED
)
UPDATE agent_resource_locks SET next_attempt_at=now()+interval '30 seconds'
 WHERE id IN (SELECT due.id FROM due) RETURNING *;

-- name: AgentLockEventCurrent :one
SELECT EXISTS (SELECT 1 FROM agent_resource_locks l JOIN agent_live_locks v ON v.id=l.id
 WHERE l.id=$1 AND l.state=$2 AND l.next_attempt_at IS NOT NULL AND (l.state <> 'held' OR l.expires_at>clock_timestamp()));

-- name: AckAgentLockEvent :exec
UPDATE agent_resource_locks SET next_attempt_at=NULL WHERE id=$1 AND state=$2;

-- name: SweepAgentLocks :exec
WITH stale AS (
 SELECT id FROM agent_resource_locks WHERE closed_at <= now()-sqlc.arg(retention)::int*interval '1 second'
 ORDER BY closed_at LIMIT 256 FOR UPDATE SKIP LOCKED
), removed AS (
 DELETE FROM agent_resource_locks WHERE id IN (SELECT id FROM stale)
), calls AS (
 SELECT c.endpoint_id,c.thread_id,c.tool_call_id FROM agent_lock_calls c
 WHERE c.created_at <= now()-sqlc.arg(call_retention)::int*interval '1 second'
 ORDER BY c.created_at LIMIT 512 FOR UPDATE SKIP LOCKED
)
DELETE FROM agent_lock_calls c USING calls d WHERE c.endpoint_id=d.endpoint_id AND c.thread_id=d.thread_id AND c.tool_call_id=d.tool_call_id;

-- ADR-20261214153100. The transfer row and the retention record are
-- committed together under the account's sandbox admission lock.
-- name: CountAgentArtifacts :one
-- Copies sent to another account count against the sharing account
-- (ADR-20261218143724 slice 3d). Copies received and A2A task files
-- (copy_handoff_id) count against nobody here.
SELECT ((SELECT count(*) FROM agent_artifacts f LEFT JOIN sandbox_actions a ON a.id=f.id
 WHERE f.account_id=$1 AND f.copy_handoff_id IS NULL AND f.deleted_at IS NULL AND f.expires_at>now() AND (a.id IS NULL OR a.state<>'done' OR a.exit_code=0))
 + (SELECT count(*) FROM agent_artifacts c WHERE c.copied_by_account=$1 AND c.deleted_at IS NULL AND c.expires_at>now()))::int;

-- name: InsertAgentArtifact :one
INSERT INTO agent_artifacts (id,account_id,org_id,app_id,endpoint_id,thread_id,issuer_org,issuer_account,issuer_revision,name,expires_at,sweep_after)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$11) RETURNING id;

-- name: AgentArtifactTransferByCall :one
SELECT session_id::text AS session_id, kind, args FROM sandbox_actions
 WHERE endpoint_id=$1 AND thread_id=$2 AND tool_call_id=$3;

-- name: LiveObjectImportReservation :one
SELECT EXISTS (SELECT 1 FROM agent_artifacts f
 WHERE f.id=$1 AND f.account_id=$2 AND f.app_id=$3 AND f.org_id IS NOT DISTINCT FROM sqlc.narg(org_id)::uuid
 AND f.deleted_at IS NULL AND f.expires_at>clock_timestamp())::boolean;

-- name: AbandonObjectImportReservation :exec
UPDATE agent_artifacts f SET deleted_at=now(), sweep_after=least(f.sweep_after,now()+interval '1 minute')
 WHERE f.id=sqlc.arg(artifact_id) AND f.deleted_at IS NULL AND NOT EXISTS (SELECT 1 FROM sandbox_actions a WHERE a.id=f.id);

-- name: ListAgentArtifacts :many
WITH visible AS (
 -- The same file may be visible through several jobs. Prefer ownership
 -- and then independent handoff access, keeping one stable grant for import.
 SELECT DISTINCT ON (f.id) f.id,f.name,f.created_at,f.app_slug,f.receipt,r.owned,r.expires_at,r.access_id
 FROM agent_ready_artifacts f JOIN agent_file_access r ON r.id=f.id
 WHERE f.account_id=sqlc.arg(account_id) AND r.endpoint_id=sqlc.arg(endpoint_id)
   AND r.thread_id=sqlc.arg(thread_id) AND r.issuer_org=sqlc.arg(issuer_org)
   AND r.issuer_account=sqlc.arg(issuer_account) AND r.issuer_revision=sqlc.arg(issuer_revision)
   AND (sqlc.arg(read_postgres)::boolean OR NOT EXISTS (SELECT 1 FROM agent_postgres_exports x WHERE x.artifact_id=f.id))
 ORDER BY f.id,r.owned DESC,(r.access_id='') DESC,r.expires_at DESC,r.access_id
)
SELECT v.id,v.name,v.created_at,v.app_slug,v.receipt,v.owned,v.expires_at,v.access_id FROM visible v
WHERE (sqlc.arg(artifact_id)::text='' OR v.id::text=sqlc.arg(artifact_id)::text)
  AND (sqlc.arg(before_id)::text='' OR (v.created_at,v.id) <
    (SELECT b.created_at,b.id FROM visible b WHERE b.id::text=sqlc.arg(before_id)::text))
ORDER BY v.created_at DESC, v.id DESC LIMIT sqlc.arg(page_size)::int;

-- name: AgentArtifactDownload :one
SELECT f.name,f.receipt FROM agent_ready_artifacts f
 WHERE f.account_id=$1 AND f.app_id=$2 AND f.id=$3
   AND (sqlc.arg(read_postgres)::boolean OR NOT EXISTS (SELECT 1 FROM agent_postgres_exports x WHERE x.artifact_id=f.id));

-- name: AgentArtifactHandoff :one
SELECT * FROM agent_handoffs WHERE id=$1 AND account_id=$2 AND state='accepted' AND expires_at>now()
 FOR UPDATE;

-- name: ShareAgentArtifact :one
INSERT INTO agent_artifact_grants (artifact_id,handoff_id,endpoint_id,thread_id,issuer_org,issuer_account,issuer_revision,tool_call_id,ttl_seconds,expires_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
ON CONFLICT (artifact_id,handoff_id) DO UPDATE SET expires_at=agent_artifact_grants.expires_at
 WHERE agent_artifact_grants.tool_call_id=excluded.tool_call_id AND agent_artifact_grants.ttl_seconds=excluded.ttl_seconds
RETURNING expires_at;

-- name: DeleteAgentArtifact :execrows
UPDATE agent_artifacts f SET deleted_at=coalesce(f.deleted_at,now()), sweep_after=least(f.sweep_after,now())
 WHERE f.id=$1 AND f.account_id=$2 AND f.app_id=$3 AND f.endpoint_id=$4 AND f.thread_id=$5
 AND f.issuer_org=$6 AND f.issuer_account=$7 AND f.issuer_revision=$8
 AND (EXISTS (SELECT 1 FROM sandbox_actions a WHERE a.id=f.id AND a.state='done')
   OR EXISTS (SELECT 1 FROM agent_postgres_exports x WHERE x.artifact_id=f.id AND x.receipt IS NOT NULL));

-- name: FindPostgresExport :one
SELECT f.id, f.app_id, f.org_id, f.issuer_org, f.issuer_account, f.issuer_revision, f.expires_at,
 f.deleted_at, f.expires_at>clock_timestamp() AS live, x.request_sha256, x.receipt
 FROM agent_postgres_exports x JOIN agent_artifacts f ON f.id=x.artifact_id
 WHERE x.endpoint_id=$1 AND x.thread_id=$2 AND x.tool_call_id=$3 AND f.account_id=$4;

-- name: InsertPostgresExport :exec
INSERT INTO agent_postgres_exports (artifact_id,endpoint_id,thread_id,tool_call_id,request_sha256)
 VALUES ($1,$2,$3,$4,$5);

-- name: FinishPostgresExport :one
WITH finished AS (
 UPDATE agent_artifacts f SET expires_at=sqlc.arg(new_expiry), sweep_after=sqlc.arg(new_expiry)
 FROM agent_postgres_exports x
 WHERE f.id=sqlc.arg(artifact_id) AND x.artifact_id=f.id AND x.receipt IS NULL
   AND f.deleted_at IS NULL AND f.expires_at>clock_timestamp()
 RETURNING f.id, f.expires_at
)
UPDATE agent_postgres_exports x SET receipt=sqlc.arg(receipt) FROM finished f
 WHERE x.artifact_id=f.id RETURNING f.expires_at;

-- name: CancelPendingPostgresExport :exec
WITH retired AS (
 DELETE FROM agent_postgres_exports x WHERE x.artifact_id=sqlc.arg(artifact_id) AND x.receipt IS NULL RETURNING x.artifact_id
)
UPDATE agent_artifacts f SET deleted_at=coalesce(f.deleted_at,now()), sweep_after=least(f.sweep_after,now()+interval '1 minute')
 FROM retired x WHERE f.id=x.artifact_id;

-- name: ImportAgentDependencyArtifact :one
-- The grant records the name at claim time. Resolve the immutable
-- binding for new imports, even if another queue now uses that name.
SELECT d.artifact_id,d.receipt,d.access_id FROM agent_dependency_artifacts d
 JOIN agent_queue_calls c ON c.id=d.claim_id
 JOIN queue_bindings b ON b.id=c.binding_id
 WHERE d.claim_id=$1 AND d.publication_id=$2 AND b.queue_name=$3 AND d.account_id=$4
 AND d.app_id=$5 AND d.endpoint_id=$6 AND d.thread_id=$7 AND d.issuer_account=$8
 AND d.issuer_org=$9 AND d.issuer_revision=$10
 AND (sqlc.arg(read_postgres)::boolean OR NOT EXISTS (SELECT 1 FROM agent_postgres_exports x WHERE x.artifact_id=d.artifact_id));

-- name: CanTransferAgentArtifact :one
-- Recheck on dispatch. A sandbox may have waited behind a long command.
SELECT EXISTS (
 SELECT 1 FROM sandbox_actions a JOIN agent_lock_routes l ON l.endpoint_id=a.endpoint_id AND l.account_id=a.account_id
 WHERE a.id=sqlc.arg(action_id) AND a.state='running'
 AND NOT EXISTS (SELECT 1 FROM agent_callback_revocations c WHERE c.endpoint_id=a.endpoint_id
  AND c.thread_id=a.thread_id AND c.revoked_at>=a.issued_at)
 AND ((a.kind='artifact_save' AND EXISTS (SELECT 1 FROM agent_artifacts f WHERE f.id=a.id AND f.deleted_at IS NULL
  AND f.expires_at>now() AND f.app_id=l.app_id AND f.org_id IS NOT DISTINCT FROM l.org_id AND f.thread_id=a.thread_id))
 OR (a.kind='artifact_import' AND a.args->>'artifact_access_id'='object-import' AND EXISTS (
  SELECT 1 FROM agent_artifacts f WHERE f.id=a.id AND f.id::text=a.args->>'key'
   AND f.account_id=a.account_id AND f.endpoint_id=a.endpoint_id AND f.thread_id=a.thread_id
   AND f.app_id=l.app_id AND f.org_id IS NOT DISTINCT FROM l.org_id AND f.deleted_at IS NULL AND f.expires_at>now()))
 OR (a.kind='artifact_import' AND EXISTS (
  SELECT 1 FROM agent_ready_artifacts f JOIN agent_file_access r ON r.id=f.id
  WHERE f.account_id=a.account_id AND f.id::text=a.args->>'key' AND r.endpoint_id=a.endpoint_id AND r.thread_id=a.thread_id
   AND r.access_id=coalesce(a.args->>'artifact_access_id','')))
 OR (a.kind='artifact_import' AND a.args->>'artifact_access_id' LIKE 'dependency:%' AND EXISTS (
  SELECT 1 FROM agent_dependency_artifacts d
  WHERE d.claim_id=nullif(split_part(a.args->>'artifact_access_id',':',2),'')::uuid
    AND d.publication_id=nullif(split_part(a.args->>'artifact_access_id',':',3),'')::uuid
    AND d.access_id=a.args->>'artifact_access_id' AND d.artifact_id::text=a.args->>'key'
    AND d.account_id=a.account_id AND d.app_id=l.app_id AND d.endpoint_id=a.endpoint_id AND d.thread_id=a.thread_id)))
)::boolean;

-- name: ClaimAgentArtifactCleanup :many
-- Give an interrupted upload time to stop before cleaning up its object.
WITH due AS (
 SELECT f.id FROM agent_artifacts f WHERE f.sweep_after<=now()
 OR (f.deleted_at IS NULL AND EXISTS (SELECT 1 FROM sandbox_actions a WHERE a.id=f.id
   AND a.state='done' AND (a.exit_code IS DISTINCT FROM 0 OR a.args->>'artifact_access_id'='object-import')
   AND a.finished_at<now()-interval '5 minutes'))
 -- A copy across accounts ends with its handoff (slice 3d).
 OR (f.copy_of IS NOT NULL AND NOT EXISTS (SELECT 1 FROM agent_handoffs h WHERE h.id=f.copy_handoff_id
   AND h.state IN ('accepted','completed') AND h.expires_at>now()))
 -- An A2A task's input file ends with the task record (slice 5b-2).
 OR (f.copy_of IS NULL AND f.copy_handoff_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM agent_handoffs h WHERE h.id=f.copy_handoff_id))
 ORDER BY f.sweep_after,f.id LIMIT 32 FOR UPDATE OF f SKIP LOCKED
)
UPDATE agent_artifacts f SET deleted_at=coalesce(deleted_at,now()),sweep_after=now()+interval '2 minutes'
 WHERE f.id IN (SELECT id FROM due) RETURNING f.id,f.account_id;

-- name: FinishAgentArtifactCleanup :exec
-- Keep the receipt's call binding after an early deletion. The bytes are
-- already gone, and the normal expiry retires the remaining metadata.
WITH retained AS (
 UPDATE agent_artifacts f SET sweep_after=f.expires_at
 WHERE f.id=sqlc.arg(artifact_id) AND f.expires_at>now() AND f.deleted_at IS NOT NULL
   AND EXISTS (SELECT 1 FROM agent_postgres_exports x WHERE x.artifact_id=f.id AND x.receipt IS NOT NULL)
 RETURNING f.id
)
DELETE FROM agent_artifacts f WHERE f.id=sqlc.arg(artifact_id) AND (f.deleted_at IS NOT NULL OR f.expires_at<=now())
 AND NOT EXISTS (SELECT 1 FROM retained r WHERE r.id=f.id);

-- name: FindObjectImportBatchByCall :one
SELECT b.* FROM agent_object_import_batches b
 WHERE b.endpoint_id=$1 AND b.thread_id=$2 AND b.tool_call_id=$3 AND b.account_id=$4;

-- name: InsertObjectImportBatch :exec
INSERT INTO agent_object_import_batches
 (id,account_id,inbox_app_id,org_id,endpoint_id,thread_id,issuer_org,issuer_account,issuer_revision,
  tool_call_id,request_sha256,session_id,expires_at)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,clock_timestamp()+interval '2 minutes');

-- name: CompleteObjectImportBatch :execrows
UPDATE agent_object_import_batches SET items=$2, expires_at=clock_timestamp()+interval '24 hours'
 WHERE id=$1 AND items IS NULL AND expires_at>clock_timestamp();

-- name: AbandonObjectImportBatch :exec
DELETE FROM agent_object_import_batches WHERE id=$1 AND items IS NULL;

-- name: ObjectImportBatchForThread :one
SELECT b.session_id,b.items FROM agent_object_import_batches b
 JOIN agent_lock_routes r ON r.endpoint_id=b.endpoint_id AND r.account_id=b.account_id AND r.app_id=b.inbox_app_id
   AND r.org_id IS NOT DISTINCT FROM b.org_id
 WHERE b.id=sqlc.arg(batch_id) AND b.account_id=sqlc.arg(account_id) AND b.endpoint_id=sqlc.arg(endpoint_id)
   AND b.thread_id=sqlc.arg(thread_id) AND b.issuer_org=sqlc.arg(issuer_org) AND b.issuer_account=sqlc.arg(issuer_account)
   AND b.issuer_revision=sqlc.arg(issuer_revision) AND b.items IS NOT NULL AND b.expires_at>clock_timestamp()
   AND NOT EXISTS (SELECT 1 FROM agent_callback_revocations c WHERE c.endpoint_id=b.endpoint_id
      AND c.thread_id=b.thread_id AND c.revoked_at >= sqlc.arg(issued_at)::timestamptz);

-- name: ObjectImportBatchActions :many
SELECT a.id,a.state,a.exit_code,a.output FROM sandbox_actions a
 WHERE a.id=ANY(sqlc.arg(action_ids)::uuid[]) AND a.session_id=sqlc.arg(session_id) AND a.account_id=sqlc.arg(account_id)
   AND a.endpoint_id=sqlc.arg(endpoint_id) AND a.thread_id=sqlc.arg(thread_id)
   AND a.kind='artifact_import' AND a.args->>'artifact_access_id'='object-import';

-- name: PruneObjectImportBatches :exec
WITH due AS (
 SELECT b.id FROM agent_object_import_batches b WHERE b.expires_at<=now()
 ORDER BY b.expires_at,b.id LIMIT 128 FOR UPDATE SKIP LOCKED
)
DELETE FROM agent_object_import_batches b USING due WHERE b.id=due.id;

-- ADR-20261214191500. AgentLockRoute supplies a live production app and
-- checks the callback cutoff before any memory operation.
-- name: AgentMemoryProject :one
SELECT p.id FROM apps a JOIN projects p ON p.id=a.project_id AND p.org_id=a.org_id AND p.account_id=a.account_id
 WHERE a.id=$1 AND a.account_id=$2 AND a.org_id=$3 AND a.status<>'deleted' AND a.preview_of_slug IS NULL
 FOR SHARE OF a,p;

-- name: ReadAgentMemories :many
SELECT memory_key, version, value, updated_at, expires_at
 FROM agent_memories m
 WHERE m.account_id=sqlc.arg(account_id) AND m.org_id IS NOT DISTINCT FROM sqlc.narg(org_id)::uuid
   AND m.scope=sqlc.arg(scope) AND m.app_id IS NOT DISTINCT FROM sqlc.narg(app_id)::uuid
   AND m.endpoint_id IS NOT DISTINCT FROM sqlc.narg(endpoint_id)::uuid AND m.thread_id=sqlc.arg(thread_id)
   AND m.project_id IS NOT DISTINCT FROM sqlc.narg(project_id)::uuid
   AND (m.expires_at IS NULL OR m.expires_at>sqlc.arg(as_of)::timestamptz)
   AND (sqlc.arg(exact_key)::text='' OR m.memory_key=sqlc.arg(exact_key)::text)
   AND m.memory_key COLLATE "C" > sqlc.arg(after_key)::text
   AND (sqlc.arg(term)::text='' OR strpos(lower(m.memory_key),lower(sqlc.arg(term)::text))>0
        OR strpos(lower(m.value::text),lower(sqlc.arg(term)::text))>0)
 ORDER BY m.memory_key COLLATE "C" LIMIT sqlc.arg(page_size)::int;

-- name: AgentMemoryCall :one
SELECT request_hash,receipt FROM agent_memory_calls
 WHERE account_id=$1 AND endpoint_id=$2 AND thread_id=$3 AND tool_call_id=$4;

-- name: SaveAgentMemoryCall :exec
INSERT INTO agent_memory_calls(account_id,endpoint_id,thread_id,tool_call_id,request_hash,receipt,created_at)
 VALUES ($1,$2,$3,$4,$5,$6,$7);

-- name: AgentMemoryCounts :one
SELECT (SELECT count(*)::int FROM agent_memories m WHERE m.account_id=sqlc.arg(account_id)
        AND (m.expires_at IS NULL OR m.expires_at>sqlc.arg(as_of)::timestamptz)) AS entries,
       (SELECT count(*)::int FROM agent_memory_calls c WHERE c.account_id=sqlc.arg(account_id)
        AND c.created_at>sqlc.arg(since)::timestamptz) AS calls;

-- name: SaveAgentMemory :one
INSERT INTO agent_memories(account_id,org_id,scope,app_id,endpoint_id,thread_id,project_id,memory_key,value,updated_at,expires_at)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
 ON CONFLICT (account_id,org_id,scope,app_id,endpoint_id,thread_id,project_id,memory_key)
 DO UPDATE SET version=gen_random_uuid(), value=excluded.value, updated_at=excluded.updated_at, expires_at=excluded.expires_at
 RETURNING version, value;

-- name: ForgetAgentMemory :execrows
DELETE FROM agent_memories WHERE account_id=$1 AND version=$2;

-- name: SweepExpiredAgentMemories :exec
DELETE FROM agent_memories m WHERE m.version IN (
 SELECT f.version FROM agent_memories f WHERE f.expires_at<=clock_timestamp()
 ORDER BY f.expires_at LIMIT 256 FOR UPDATE SKIP LOCKED);

-- name: SweepAgentMemoryCalls :exec
DELETE FROM agent_memory_calls m WHERE (m.endpoint_id,m.thread_id,m.tool_call_id) IN (
 SELECT c.endpoint_id,c.thread_id,c.tool_call_id FROM agent_memory_calls c WHERE c.created_at<sqlc.arg(cutoff)::timestamptz
 ORDER BY c.created_at LIMIT 256 FOR UPDATE SKIP LOCKED);


-- Hosted computer-use runs on a desktop (ADR-20261215080439).

-- name: InsertSandboxDesktopRun :one
-- apid records a run on a live desktop session of the account, once per
-- Idempotency-Key, while the session has had fewer than max_runs. A second
-- active run fails on sandbox_desktop_runs_active_idx. A session that ended,
-- is not a desktop, or is full inserts nothing.
INSERT INTO sandbox_desktop_runs (session_id, account_id, idempotency_key, goal, integration_id, model, schema,
  max_steps, typed_credentials, view, confirm, start_url, closes_session, recipe, recipe_revision, replay, skip_answer, files_mode, input_files)
SELECT sb.id, sb.account_id, sqlc.arg(idempotency_key)::text, sqlc.arg(goal)::text,
  sqlc.arg(integration_id)::text::uuid, sqlc.arg(model)::text, sqlc.narg(schema)::jsonb,
  sqlc.arg(max_steps)::integer, sqlc.arg(typed_credentials)::jsonb, sqlc.narg(view)::text, sqlc.narg(confirm)::text,
  sqlc.narg(start_url)::text, sqlc.arg(closes_session)::boolean, sqlc.narg(recipe)::text, sqlc.narg(recipe_revision)::integer,
  sqlc.narg(replay)::jsonb, sqlc.arg(skip_answer)::boolean, sqlc.narg(files_mode)::text, sqlc.narg(input_files)::jsonb
 FROM sandbox_sessions sb
 WHERE sb.id = sqlc.arg(session_id)::text::uuid AND sb.account_id = sqlc.arg(account_id)::text::uuid
 AND sb.state NOT IN ('closed', 'expired', 'failed')
 AND (SELECT count(*) FROM sandbox_desktop_runs r WHERE r.session_id = sb.id) < sqlc.arg(max_runs)::integer
ON CONFLICT (session_id, idempotency_key) DO NOTHING
RETURNING id::text AS id, created_at;

-- name: SandboxDesktopRunIDByKey :one
SELECT id::text AS id FROM sandbox_desktop_runs
 WHERE session_id = sqlc.arg(session_id)::text::uuid AND idempotency_key = sqlc.arg(idempotency_key)::text;

-- name: ActiveSandboxDesktopRun :one
-- The session's active run, if any (§1, §6).
SELECT id::text AS id FROM sandbox_desktop_runs
 WHERE session_id = sqlc.arg(session_id)::text::uuid
 AND state IN ('queued', 'thinking', 'acting', 'waiting_for_person');

-- name: CountActiveAccountSandboxDesktopRuns :one
-- The account's active runs across its live sessions (amendment 4), counted
-- under LockAccountAgents. A run of an ended session holds no slot while it
-- waits for outboundd's sweep to fail it.
SELECT count(*)::integer FROM sandbox_desktop_runs r
 JOIN sandbox_sessions sb ON sb.id = r.session_id
 WHERE r.account_id = sqlc.arg(account_id)::text::uuid
 AND r.state IN ('queued', 'thinking', 'acting', 'waiting_for_person')
 AND sb.state NOT IN ('closed', 'expired', 'failed');

-- name: SandboxDesktopRunCount :one
SELECT count(*)::integer FROM sandbox_desktop_runs WHERE session_id = sqlc.arg(session_id)::text::uuid;

-- name: SandboxDesktopRun :one
-- One run of the account's session.
SELECT id::text AS id, session_id::text AS session_id, account_id::text AS account_id, goal,
  integration_id::text AS integration_id, model, schema, max_steps, steps, typed_credentials, state,
  coalesce(view, '')::text AS view, coalesce(confirm, '')::text AS confirm, coalesce(start_url, '')::text AS start_url,
  coalesce(help_reason, '')::text AS help_reason, help_asked_at, answer, data,
  coalesce(error_code, '')::text AS error_code, coalesce(error_detail, '')::text AS error_detail,
  calls, input_tokens, output_tokens, cache_read_tokens, created_at, updated_at, finished_at,
  coalesce(recipe, '')::text AS recipe, coalesce(recipe_revision, 0)::integer AS recipe_revision,
  coalesce(jsonb_array_length(replay), 0)::integer AS recipe_steps, skip_answer,
  coalesce(replay_stop_step, 0)::integer AS replay_stop_step, coalesce(replay_stop_reason, '')::text AS replay_stop_reason,
  files, files_left_out, coalesce(files_error, '')::text AS files_error, files_deleted_at,
  goal_reached, coalesce(goal_problem, '')::text AS goal_problem
 FROM sandbox_desktop_runs
 WHERE id = sqlc.arg(id)::text::uuid AND session_id = sqlc.arg(session_id)::text::uuid
 AND account_id = sqlc.arg(account_id)::text::uuid;

-- name: ListSandboxDesktopRuns :many
-- The account's session's runs, newest first.
SELECT id::text AS id, session_id::text AS session_id, account_id::text AS account_id, goal,
  integration_id::text AS integration_id, model, schema, max_steps, steps, typed_credentials, state,
  coalesce(view, '')::text AS view, coalesce(confirm, '')::text AS confirm, coalesce(start_url, '')::text AS start_url,
  coalesce(help_reason, '')::text AS help_reason, help_asked_at, answer, data,
  coalesce(error_code, '')::text AS error_code, coalesce(error_detail, '')::text AS error_detail,
  calls, input_tokens, output_tokens, cache_read_tokens, created_at, updated_at, finished_at,
  coalesce(recipe, '')::text AS recipe, coalesce(recipe_revision, 0)::integer AS recipe_revision,
  coalesce(jsonb_array_length(replay), 0)::integer AS recipe_steps, skip_answer,
  coalesce(replay_stop_step, 0)::integer AS replay_stop_step, coalesce(replay_stop_reason, '')::text AS replay_stop_reason,
  files, files_left_out, coalesce(files_error, '')::text AS files_error, files_deleted_at,
  goal_reached, coalesce(goal_problem, '')::text AS goal_problem
 FROM sandbox_desktop_runs
 WHERE session_id = sqlc.arg(session_id)::text::uuid AND account_id = sqlc.arg(account_id)::text::uuid
 ORDER BY created_at DESC, id DESC
 LIMIT sqlc.arg(row_limit)::integer;

-- name: SandboxDesktopRunSteps :many
-- A run's steps in order: the model's content and its tool results.
SELECT n, content, results, note, coalesce(ai_request_id, '')::text AS ai_request_id, acted_at
 FROM sandbox_desktop_run_steps WHERE run_id = sqlc.arg(run_id)::text::uuid ORDER BY n;

-- name: CancelSandboxDesktopRun :one
-- apid ends an active run of the account's session (§2).
UPDATE sandbox_desktop_runs SET state = 'cancelled', finished_at = now(), updated_at = now(), claimed_at = NULL
 WHERE id = sqlc.arg(id)::text::uuid AND session_id = sqlc.arg(session_id)::text::uuid
 AND account_id = sqlc.arg(account_id)::text::uuid
 AND state IN ('queued', 'thinking', 'acting', 'waiting_for_person')
RETURNING id::text AS id;

-- name: NotifySandboxDesktopRunChanged :exec
SELECT pg_notify('sandbox_desktop_run_changed', sqlc.arg(session_id)::text);

-- name: ClaimSandboxDesktopRun :one
-- outboundd's worker claims the run that has waited longest for the model:
-- a queued or thinking run nobody holds, or whose holder went quiet for
-- stale_sec (§3).
UPDATE sandbox_desktop_runs r SET state = 'thinking', claimed_at = now(), updated_at = now()
 WHERE r.id = (SELECT p.id FROM sandbox_desktop_runs p
   WHERE p.state IN ('queued', 'thinking') AND p.ending IS NULL
   AND (p.claimed_at IS NULL OR p.claimed_at < now() - make_interval(secs => sqlc.arg(stale_sec)::integer))
   ORDER BY p.updated_at LIMIT 1 FOR UPDATE SKIP LOCKED)
RETURNING r.id::text AS id, r.session_id::text AS session_id, r.account_id::text AS account_id, r.goal,
  r.integration_id::text AS integration_id, r.model, r.schema, r.max_steps, r.steps, r.typed_credentials,
  coalesce(r.view, '')::text AS view, coalesce(r.confirm, '')::text AS confirm,
  coalesce(r.start_url, '')::text AS start_url, r.claimed_at, r.calls, r.input_tokens, r.output_tokens, r.cache_read_tokens,
  r.replay, r.skip_answer, coalesce(r.replay_stop_step, 0)::integer AS replay_stop_step,
  coalesce(r.replay_stop_reason, '')::text AS replay_stop_reason, coalesce(r.files_mode, '')::text AS files_mode,
  r.input_files;

-- name: StopSandboxDesktopRunReplay :execrows
-- ADR-20261226090000 §4: outboundd ends a claimed run's repeat, once: at its
-- last step without a reason, or at the step that no longer fits and why.
UPDATE sandbox_desktop_runs SET replay_stop_step = sqlc.arg(stop_step)::integer,
  replay_stop_reason = sqlc.narg(stop_reason)::text, updated_at = now()
 WHERE id = sqlc.arg(run_id)::text::uuid AND state = 'thinking' AND claimed_at = sqlc.arg(claimed_at)::timestamptz
 AND replay_stop_step IS NULL;

-- name: InsertSandboxBrowserRecipe :one
-- ADR-20261226090000 §1: apid saves a recipe under the account's lock. A
-- name in use inserts nothing.
INSERT INTO sandbox_browser_recipes (account_id, name, goal, start_url, integration_id, model, schema, confirm, inputs, steps, source_run_id)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(name)::text, sqlc.arg(goal)::text, sqlc.arg(start_url)::text,
  sqlc.arg(integration_id)::text::uuid, sqlc.arg(model)::text, sqlc.narg(schema)::jsonb, sqlc.arg(confirm)::text,
  sqlc.arg(inputs)::jsonb, sqlc.arg(steps)::jsonb, sqlc.arg(source_run_id)::text::uuid)
ON CONFLICT (account_id, name) DO NOTHING
RETURNING id::text AS id;

-- name: ReplaceSandboxBrowserRecipe :execrows
-- ...and saves over one when the caller says so, as its next revision.
UPDATE sandbox_browser_recipes SET revision = revision + 1, goal = sqlc.arg(goal)::text, start_url = sqlc.arg(start_url)::text,
  integration_id = sqlc.arg(integration_id)::text::uuid, model = sqlc.arg(model)::text, schema = sqlc.narg(schema)::jsonb,
  confirm = sqlc.arg(confirm)::text, inputs = sqlc.arg(inputs)::jsonb, steps = sqlc.arg(steps)::jsonb,
  source_run_id = sqlc.arg(source_run_id)::text::uuid, updated_at = now()
 WHERE account_id = sqlc.arg(account_id)::text::uuid AND name = sqlc.arg(name)::text;

-- name: CountSandboxBrowserRecipes :one
SELECT count(*)::integer FROM sandbox_browser_recipes WHERE account_id = sqlc.arg(account_id)::text::uuid;

-- name: ListSandboxBrowserRecipes :many
-- The account's recipes by name; with a name, that one.
SELECT id::text AS id, name, revision, goal, start_url, integration_id::text AS integration_id, model, schema, confirm, inputs, steps,
  source_run_id::text AS source_run_id, created_at, updated_at
 FROM sandbox_browser_recipes
 WHERE account_id = sqlc.arg(account_id)::text::uuid AND (sqlc.arg(name)::text = '' OR name = sqlc.arg(name)::text)
 ORDER BY name LIMIT sqlc.arg(row_limit)::integer;

-- name: DeleteSandboxBrowserRecipe :execrows
DELETE FROM sandbox_browser_recipes WHERE account_id = sqlc.arg(account_id)::text::uuid AND name = sqlc.arg(name)::text;

-- name: UpsertBrowserRunSchedule :execrows
-- ADR-20261226110000 §2: apid saves a schedule under the account's lock. A
-- paused one has no next run. A name another kind of schedule has saves
-- nothing (ADR-20261215080439 amendment 10).
INSERT INTO sandbox_browser_run_schedules (account_id, name, kind, cron, timezone, paused, request, key_account_id, key_id, next_at, try_at)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(name)::text, sqlc.arg(kind)::text, sqlc.arg(cron)::text, sqlc.arg(timezone)::text, sqlc.arg(paused)::boolean,
  sqlc.arg(request)::jsonb, NULLIF(sqlc.arg(key_account_id)::text, '')::uuid, NULLIF(sqlc.arg(key_id)::text, '')::uuid,
  sqlc.narg(next_at)::timestamptz, sqlc.narg(next_at)::timestamptz)
ON CONFLICT (account_id, name) DO UPDATE SET cron = EXCLUDED.cron, timezone = EXCLUDED.timezone, paused = EXCLUDED.paused,
  request = EXCLUDED.request, key_account_id = EXCLUDED.key_account_id, key_id = EXCLUDED.key_id, next_at = EXCLUDED.next_at,
  try_at = EXCLUDED.try_at, last_error = '', updated_at = now()
  WHERE sandbox_browser_run_schedules.kind = EXCLUDED.kind;

-- name: CountBrowserRunSchedules :one
-- Of both kinds: they share the plan's cap.
SELECT count(*)::integer FROM sandbox_browser_run_schedules WHERE account_id = sqlc.arg(account_id)::text::uuid;

-- name: ListBrowserRunSchedules :many
-- The account's schedules by name; with a name, that one.
SELECT name, cron, timezone, paused, request, next_at, last_error, created_at, updated_at FROM sandbox_browser_run_schedules
 WHERE account_id = sqlc.arg(account_id)::text::uuid AND kind = sqlc.arg(kind)::text AND (sqlc.arg(name)::text = '' OR name = sqlc.arg(name)::text)
 ORDER BY name LIMIT sqlc.arg(row_limit)::integer;

-- name: DeleteBrowserRunSchedule :execrows
DELETE FROM sandbox_browser_run_schedules WHERE account_id = sqlc.arg(account_id)::text::uuid AND kind = sqlc.arg(kind)::text
 AND name = sqlc.arg(name)::text;

-- name: ClaimBrowserRunSchedule :one
-- Leases the slot that has waited longest. The slot moves only when its batch
-- is recorded or it is skipped, so a worker that dies loses nothing.
WITH due AS (
 SELECT account_id, name FROM sandbox_browser_run_schedules
 WHERE try_at <= now() AND kind = ANY(sqlc.arg(kinds)::text[]) ORDER BY try_at LIMIT 1 FOR UPDATE SKIP LOCKED
)
UPDATE sandbox_browser_run_schedules s SET try_at = now() + make_interval(secs => sqlc.arg(claim_seconds)::integer)
 FROM due WHERE s.account_id = due.account_id AND s.name = due.name
RETURNING s.account_id::text AS account_id, s.name, s.kind, s.cron, s.timezone, s.last_error, s.request, s.next_at,
  COALESCE(s.key_account_id::text, '')::text AS key_account_id, COALESCE(s.key_id::text, '')::text AS key_id,
  EXTRACT(EPOCH FROM now() - s.next_at)::bigint AS late_seconds;

-- name: AdvanceBrowserRunSchedule :execrows
-- Matching the slot keeps a second worker, or one that read the schedule
-- before it was replaced, from starting it again.
UPDATE sandbox_browser_run_schedules
   SET next_at = sqlc.arg(next_at)::timestamptz, try_at = sqlc.arg(next_at)::timestamptz, last_error = sqlc.arg(error)::text
 WHERE account_id = sqlc.arg(account_id)::text::uuid AND name = sqlc.arg(name)::text AND next_at = sqlc.arg(due_at)::timestamptz;

-- name: DelayBrowserRunSchedule :exec
UPDATE sandbox_browser_run_schedules
   SET try_at = now() + make_interval(secs => sqlc.arg(delay_seconds)::integer), last_error = sqlc.arg(error)::text
 WHERE account_id = sqlc.arg(account_id)::text::uuid AND name = sqlc.arg(name)::text AND next_at = sqlc.arg(due_at)::timestamptz;

-- name: PauseBrowserRunSchedule :exec
-- Stops a schedule whose key no longer works; saving it again starts it.
UPDATE sandbox_browser_run_schedules SET paused = true, next_at = NULL, try_at = NULL, last_error = sqlc.arg(error)::text, updated_at = now()
 WHERE account_id = sqlc.arg(account_id)::text::uuid AND name = sqlc.arg(name)::text AND next_at = sqlc.arg(due_at)::timestamptz;

-- name: BrowserRunScheduleBusy :one
-- Whether a run the schedule started is still waiting or active.
SELECT EXISTS (SELECT 1 FROM sandbox_browser_run_batches b
  JOIN sandbox_browser_run_batch_items i ON i.batch_id = b.id
  LEFT JOIN sandbox_desktop_runs r ON r.id = i.run_id
  WHERE b.account_id = sqlc.arg(account_id)::text::uuid AND b.schedule = sqlc.arg(schedule)::text
    AND (i.state = 'waiting' OR r.state IN ('queued', 'thinking', 'acting', 'waiting_for_person')))::boolean AS busy;

-- name: InsertBrowserRunBatchOfSchedule :one
INSERT INTO sandbox_browser_run_batches (account_id, schedule, kind, request, key_account_id, key_id)
SELECT s.account_id, s.name, s.kind, s.request, s.key_account_id, s.key_id FROM sandbox_browser_run_schedules s
 WHERE s.account_id = sqlc.arg(account_id)::text::uuid AND s.name = sqlc.arg(name)::text
RETURNING id::text AS id;

-- name: InsertBrowserRunBatch :one
INSERT INTO sandbox_browser_run_batches (account_id, kind, request, key_account_id, key_id)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(kind)::text, sqlc.arg(request)::jsonb, NULLIF(sqlc.arg(key_account_id)::text, '')::uuid,
  NULLIF(sqlc.arg(key_id)::text, '')::uuid)
RETURNING id::text AS id;

-- name: InsertBrowserRunBatchItems :exec
INSERT INTO sandbox_browser_run_batch_items (batch_id, n, inputs)
SELECT sqlc.arg(batch_id)::text::uuid, item.n::integer, item.inputs
 FROM jsonb_array_elements(sqlc.arg(inputs)::jsonb) WITH ORDINALITY AS item(inputs, n);

-- name: CountWaitingBrowserRunItems :one
-- Of the kinds that are switched on: another's items start nothing.
SELECT count(*)::integer FROM sandbox_browser_run_batches b JOIN sandbox_browser_run_batch_items i ON i.batch_id = b.id
 WHERE b.account_id = sqlc.arg(account_id)::text::uuid AND b.next_at IS NOT NULL AND i.state = 'waiting'
   AND b.kind = ANY(sqlc.arg(kinds)::text[]);

-- name: ClaimBrowserRunBatch :one
-- Leases the batch with items waiting that was looked at longest ago. One of a
-- kind that is switched off is leased only once its wait is over.
WITH due AS (
 SELECT id FROM sandbox_browser_run_batches
 WHERE next_at <= now() AND (kind = ANY(sqlc.arg(kinds)::text[]) OR created_at < now() - make_interval(secs => sqlc.arg(wait_max_seconds)::integer))
 ORDER BY next_at LIMIT 1 FOR UPDATE SKIP LOCKED
)
UPDATE sandbox_browser_run_batches b SET next_at = now() + make_interval(secs => sqlc.arg(claim_seconds)::integer)
 FROM due WHERE b.id = due.id
RETURNING b.id::text AS id, b.account_id::text AS account_id, b.kind, b.request, COALESCE(b.key_account_id::text, '')::text AS key_account_id,
  COALESCE(b.key_id::text, '')::text AS key_id, EXTRACT(EPOCH FROM now() - b.created_at)::bigint AS age_seconds;

-- name: WaitingBrowserRunItems :many
SELECT n, inputs FROM sandbox_browser_run_batch_items
 WHERE batch_id = sqlc.arg(batch_id)::text::uuid AND state = 'waiting' ORDER BY n LIMIT sqlc.arg(row_limit)::integer;

-- name: ReleaseBrowserRunBatch :exec
-- Looks at the batch again after a delay while it has items waiting.
UPDATE sandbox_browser_run_batches b SET next_at = CASE WHEN EXISTS (SELECT 1 FROM sandbox_browser_run_batch_items i
    WHERE i.batch_id = b.id AND i.state = 'waiting') THEN now() + make_interval(secs => sqlc.arg(delay_seconds)::integer) END
 WHERE b.id = sqlc.arg(batch_id)::text::uuid;

-- name: StartBrowserRunItem :execrows
-- Ties an item to its run in the transaction that creates the run, so an item
-- starts once and a cancelled one never.
UPDATE sandbox_browser_run_batch_items SET state = 'started', session_id = sqlc.arg(session_id)::text::uuid, run_id = sqlc.arg(run_id)::text::uuid
 WHERE batch_id = sqlc.arg(batch_id)::text::uuid AND n = sqlc.arg(n)::integer AND state = 'waiting';

-- name: FailBrowserRunItems :exec
-- Fails one waiting item, or with n 0 all of them.
UPDATE sandbox_browser_run_batch_items SET state = 'failed', error_code = sqlc.arg(error_code)::text,
  error_detail = left(sqlc.arg(error_detail)::text, 2000)
 WHERE batch_id = sqlc.arg(batch_id)::text::uuid AND state = 'waiting' AND (sqlc.arg(n)::integer = 0 OR n = sqlc.arg(n)::integer);

-- name: CancelBrowserRunBatch :execrows
UPDATE sandbox_browser_run_batches SET next_at = NULL, cancelled_at = COALESCE(cancelled_at, now())
 WHERE account_id = sqlc.arg(account_id)::text::uuid AND kind = sqlc.arg(kind)::text AND id = sqlc.arg(batch_id)::text::uuid;

-- name: CancelWaitingBrowserRunItems :exec
UPDATE sandbox_browser_run_batch_items SET state = 'cancelled' WHERE batch_id = sqlc.arg(batch_id)::text::uuid AND state = 'waiting';

-- name: ActiveBrowserRunItems :many
SELECT i.session_id::text AS session_id, i.run_id::text AS run_id FROM sandbox_browser_run_batch_items i
 JOIN sandbox_desktop_runs r ON r.id = i.run_id
 WHERE i.batch_id = sqlc.arg(batch_id)::text::uuid AND r.state IN ('queued', 'thinking', 'acting', 'waiting_for_person')
 ORDER BY i.n;

-- name: ListBrowserRunBatches :many
-- The account's batches, newest first, each with its items counted; with an
-- ID, that one; with a schedule, that schedule's.
SELECT b.id::text AS id, b.schedule, b.request, b.created_at, b.cancelled_at, c.waiting, c.active, c.succeeded, c.failed, c.cancelled, c.goal_not_reached
 FROM (SELECT * FROM sandbox_browser_run_batches l WHERE l.account_id = sqlc.arg(account_id)::text::uuid AND l.kind = sqlc.arg(kind)::text
   AND (sqlc.arg(batch_id)::text = '' OR l.id = NULLIF(sqlc.arg(batch_id)::text, '')::uuid)
   AND (sqlc.arg(schedule)::text = '' OR l.schedule = sqlc.arg(schedule)::text)
   ORDER BY l.created_at DESC, l.id LIMIT sqlc.arg(row_limit)::integer) b
 CROSS JOIN LATERAL (SELECT count(*) FILTER (WHERE i.state = 'waiting')::integer AS waiting,
   count(*) FILTER (WHERE r.state IN ('queued', 'thinking', 'acting', 'waiting_for_person'))::integer AS active,
   count(*) FILTER (WHERE r.state = 'succeeded')::integer AS succeeded,
   count(*) FILTER (WHERE i.state = 'failed' OR r.state = 'failed' OR (i.state = 'started' AND r.id IS NULL))::integer AS failed,
   count(*) FILTER (WHERE i.state = 'cancelled' OR r.state = 'cancelled')::integer AS cancelled,
   count(*) FILTER (WHERE r.state = 'succeeded' AND r.goal_reached IS FALSE)::integer AS goal_not_reached
   FROM sandbox_browser_run_batch_items i LEFT JOIN sandbox_desktop_runs r ON r.id = i.run_id WHERE i.batch_id = b.id) c
 ORDER BY b.created_at DESC, b.id;

-- name: ListBrowserRunItems :many
SELECT i.n, i.inputs, COALESCE(r.state, i.state)::text AS state, COALESCE(i.session_id::text, '')::text AS session_id,
  COALESCE(i.run_id::text, '')::text AS run_id, r.answer, r.data, COALESCE(r.error_code, i.error_code)::text AS error_code,
  COALESCE(r.error_detail, i.error_detail)::text AS error_detail, r.finished_at,
  r.goal_reached, COALESCE(r.goal_problem, '')::text AS goal_problem
 FROM sandbox_browser_run_batch_items i LEFT JOIN sandbox_desktop_runs r ON r.id = i.run_id
 WHERE i.batch_id = sqlc.arg(batch_id)::text::uuid AND i.n > sqlc.arg(after)::integer
 ORDER BY i.n LIMIT sqlc.arg(row_limit)::integer;

-- name: PruneBrowserRunBatches :exec
-- Deletes old batches with nothing waiting. Their runs stay.
DELETE FROM sandbox_browser_run_batches WHERE id IN (
 SELECT id FROM sandbox_browser_run_batches WHERE next_at IS NULL AND created_at < now() - make_interval(days => sqlc.arg(keep_days)::integer)
 ORDER BY created_at LIMIT 500);

-- name: InsertSandboxDesktopRunStep :execrows
-- outboundd stores a claimed run's model turn as its next step (§3).
INSERT INTO sandbox_desktop_run_steps (run_id, n, content, note, ai_request_id, input_tokens, output_tokens)
SELECT r.id, r.steps + 1, sqlc.arg(content)::jsonb, sqlc.arg(note)::text, sqlc.narg(ai_request_id)::text,
  sqlc.arg(input_tokens)::bigint, sqlc.arg(output_tokens)::bigint
 FROM sandbox_desktop_runs r
 WHERE r.id = sqlc.arg(run_id)::text::uuid AND r.state = 'thinking' AND r.claimed_at = sqlc.arg(claimed_at)::timestamptz
 AND r.steps = sqlc.arg(steps)::integer AND r.steps < r.max_steps;

-- name: ActSandboxDesktopRun :execrows
-- ...and hands it to agentd, with the turn's usage.
UPDATE sandbox_desktop_runs SET state = 'acting', steps = steps + 1, claimed_at = NULL, updated_at = now(),
  calls = calls + sqlc.arg(calls)::integer, input_tokens = input_tokens + sqlc.arg(input_tokens)::bigint,
  output_tokens = output_tokens + sqlc.arg(output_tokens)::bigint,
  cache_read_tokens = cache_read_tokens + sqlc.arg(cache_read_tokens)::bigint
 WHERE id = sqlc.arg(run_id)::text::uuid AND state = 'thinking' AND claimed_at = sqlc.arg(claimed_at)::timestamptz
 AND steps = sqlc.arg(steps)::integer;

-- name: FinishClaimedSandboxDesktopRun :one
-- outboundd ends a claimed run: its answer, or why it failed, and the last
-- call's usage (§3).
UPDATE sandbox_desktop_runs SET state = sqlc.arg(state)::text, finished_at = now(), updated_at = now(), claimed_at = NULL,
  answer = sqlc.narg(answer)::text, data = sqlc.narg(data)::jsonb, error_code = sqlc.narg(error_code)::text,
  error_detail = sqlc.narg(error_detail)::text,
  goal_reached = sqlc.narg(goal_reached)::boolean, goal_problem = sqlc.narg(goal_problem)::text,
  calls = calls + sqlc.arg(calls)::integer, input_tokens = input_tokens + sqlc.arg(input_tokens)::bigint,
  output_tokens = output_tokens + sqlc.arg(output_tokens)::bigint,
  cache_read_tokens = cache_read_tokens + sqlc.arg(cache_read_tokens)::bigint
 WHERE id = sqlc.arg(run_id)::text::uuid AND state = 'thinking' AND claimed_at = sqlc.arg(claimed_at)::timestamptz
RETURNING session_id::text AS session_id;

-- name: HoldEndingSandboxDesktopRun :one
-- ADR-20261215080439 amendment 8: a claimed run with an output folder, whose
-- desktop is live, goes to agentd with how it ends and the last call's usage.
-- agentd stores the folder's files and ends the run with them.
UPDATE sandbox_desktop_runs r SET state = 'acting', ending = sqlc.arg(ending)::jsonb, updated_at = now(), claimed_at = NULL,
  calls = r.calls + sqlc.arg(calls)::integer, input_tokens = r.input_tokens + sqlc.arg(input_tokens)::bigint,
  output_tokens = r.output_tokens + sqlc.arg(output_tokens)::bigint,
  cache_read_tokens = r.cache_read_tokens + sqlc.arg(cache_read_tokens)::bigint
 FROM sandbox_sessions sb
 WHERE r.id = sqlc.arg(run_id)::text::uuid AND r.state = 'thinking' AND r.claimed_at = sqlc.arg(claimed_at)::timestamptz
 AND r.files_mode IS NOT NULL AND r.steps > 0 AND sb.id = r.session_id AND sb.state IN ('ready', 'frozen')
 AND sb.close_requested_at IS NULL
RETURNING r.session_id::text AS session_id;

-- name: HoldFailingSandboxDesktopRun :one
-- ...and so does a run agentd itself fails, while its desktop is live.
UPDATE sandbox_desktop_runs r SET state = 'acting', ending = sqlc.arg(ending)::jsonb, updated_at = now()
 FROM sandbox_sessions sb
 WHERE r.id = sqlc.arg(run_id)::text::uuid AND r.state IN ('acting', 'waiting_for_person') AND r.ending IS NULL
 AND r.files_mode IS NOT NULL AND sb.id = r.session_id AND sb.state IN ('ready', 'frozen') AND sb.close_requested_at IS NULL
RETURNING r.session_id::text AS session_id;

-- name: EndHeldSandboxDesktopRun :one
-- ...and agentd ends it as ending says, with the files it stored or why it
-- stored none.
UPDATE sandbox_desktop_runs SET state = ending->>'state', finished_at = now(), updated_at = now(),
  answer = ending->>'answer', data = ending->'data', error_code = ending->>'error_code', error_detail = ending->>'error_detail',
  goal_reached = (ending->>'goal_reached')::boolean, goal_problem = ending->>'goal_problem',
  files = sqlc.narg(files)::jsonb, files_left_out = sqlc.arg(files_left_out)::integer, files_error = sqlc.narg(files_error)::text
 WHERE id = sqlc.arg(run_id)::text::uuid AND state = 'acting' AND ending IS NOT NULL
RETURNING session_id::text AS session_id;

-- name: ExpiredSandboxDesktopRunFiles :many
-- Runs whose kept files are past retention_s, for agentd's sweep to delete.
SELECT id::text AS id, files FROM sandbox_desktop_runs
 WHERE files IS NOT NULL AND files_deleted_at IS NULL
 AND finished_at < now() - make_interval(secs => sqlc.arg(retention_s)::integer)
 ORDER BY finished_at LIMIT sqlc.arg(max_rows)::integer;

-- name: MarkSandboxDesktopRunFilesDeleted :exec
UPDATE sandbox_desktop_runs SET files_deleted_at = now() WHERE id = sqlc.arg(run_id)::text::uuid AND files_mode IS NOT NULL;

-- name: SandboxDesktopRunKeepsFiles :one
SELECT EXISTS (SELECT 1 FROM sandbox_desktop_runs WHERE id = sqlc.arg(run_id)::text::uuid AND files IS NOT NULL)::boolean AS keeps;

-- name: KeepSandboxDesktopRunFilesInFolder :exec
-- agentd could not have the browser download into the output folder: the
-- run's next prompts no longer say that it does.
UPDATE sandbox_desktop_runs SET files_mode = 'folder', updated_at = now()
 WHERE id = sqlc.arg(run_id)::text::uuid AND files_mode = 'downloads';

-- name: LostSandboxDesktopRunFiles :many
-- Runs that ended age_s ago without the answer of the collect that was storing
-- their files: it may have stored some that no run lists.
SELECT r.id::text AS run_id, r.account_id::text AS account_id, r.session_id::text AS session_id, a.id::text AS action_id
 FROM sandbox_desktop_runs r
 JOIN sandbox_actions a ON a.session_id = r.session_id AND a.kind = 'desktop_run_files' AND a.args->>'text' = 'collect'
 WHERE r.files_mode IS NOT NULL AND r.files IS NULL AND r.files_deleted_at IS NULL
 AND (r.files_error IS NOT NULL OR r.state = 'cancelled')
 AND r.finished_at < now() - make_interval(secs => sqlc.arg(age_s)::integer)
 ORDER BY r.finished_at LIMIT sqlc.arg(max_rows)::integer;

-- name: SandboxDesktopRunsToAct :many
-- agentd's runs to work for the sessions it holds: acting ones, and ones
-- waiting for a person, with their last step (§4, §5).
SELECT r.id::text AS id, r.session_id::text AS session_id, r.account_id::text AS account_id, r.state, r.steps,
  r.max_steps, coalesce(r.help_reason, '')::text AS help_reason, r.help_asked_at, coalesce(r.view, '')::text AS view, s.content, s.results,
  coalesce(r.files_mode, '')::text AS files_mode, (r.ending IS NOT NULL)::boolean AS ending
 FROM sandbox_desktop_runs r
 JOIN sandbox_desktop_run_steps s ON s.run_id = r.id AND s.n = r.steps
 WHERE r.session_id = ANY(sqlc.arg(session_ids)::text[]::uuid[])
 AND r.state IN ('acting', 'waiting_for_person')
 ORDER BY r.updated_at;

-- name: SaveSandboxDesktopRunResults :execrows
-- agentd stores a step's tool results; with done, every call has one and
-- the run goes back to the model (§4).
WITH step AS (
  UPDATE sandbox_desktop_run_steps s SET results = sqlc.arg(results)::jsonb,
    acted_at = CASE WHEN sqlc.arg(done)::boolean THEN now() ELSE NULL END
   FROM sandbox_desktop_runs r
   WHERE s.run_id = r.id AND s.n = r.steps AND r.id = sqlc.arg(run_id)::text::uuid AND r.steps = sqlc.arg(steps)::integer
   AND r.state IN ('acting', 'waiting_for_person') AND r.ending IS NULL
  RETURNING s.run_id)
UPDATE sandbox_desktop_runs r SET updated_at = now(),
  state = CASE WHEN sqlc.arg(done)::boolean THEN 'thinking' ELSE r.state END,
  help_reason = CASE WHEN sqlc.arg(done)::boolean THEN NULL ELSE r.help_reason END,
  help_asked_at = CASE WHEN sqlc.arg(done)::boolean THEN NULL ELSE r.help_asked_at END
 FROM step WHERE r.id = step.run_id;

-- name: WaitSandboxDesktopRun :execrows
-- agentd parks an acting run until a person hands the desktop back (§5).
UPDATE sandbox_desktop_runs SET state = 'waiting_for_person', help_reason = sqlc.arg(reason)::text,
  help_asked_at = now(), updated_at = now()
 WHERE id = sqlc.arg(run_id)::text::uuid AND state = 'acting' AND steps = sqlc.arg(steps)::integer AND ending IS NULL;

-- name: ResumeSandboxDesktopRun :execrows
-- ...and takes it back once they have (§5.3).
UPDATE sandbox_desktop_runs SET state = 'acting', updated_at = now()
 WHERE id = sqlc.arg(run_id)::text::uuid AND state = 'waiting_for_person' AND steps = sqlc.arg(steps)::integer;

-- name: FailActingSandboxDesktopRun :one
-- agentd ends a run it works: help expired, or a step it cannot run (§5.4).
UPDATE sandbox_desktop_runs SET state = 'failed', finished_at = now(), updated_at = now(),
  error_code = sqlc.arg(error_code)::text, error_detail = sqlc.arg(error_detail)::text
 WHERE id = sqlc.arg(run_id)::text::uuid AND state IN ('acting', 'waiting_for_person') AND ending IS NULL
RETURNING session_id::text AS session_id;

-- name: FailSandboxDesktopRunsOfEndedSessions :many
-- Active runs whose session ended fail (§2). One that was only having its
-- files stored (amendment 8) ends as it was to, without them; so does one an
-- agentd from before that amendment sent back to the model.
UPDATE sandbox_desktop_runs r SET state = coalesce(r.ending->>'state', 'failed'), finished_at = now(), updated_at = now(),
  claimed_at = NULL, answer = r.ending->>'answer', data = r.ending->'data',
  error_code = CASE WHEN r.ending IS NULL THEN 'sandbox_desktop_run_session_ended' ELSE r.ending->>'error_code' END,
  error_detail = CASE WHEN r.ending IS NULL THEN 'the session ended before the run did' ELSE r.ending->>'error_detail' END,
  goal_reached = (r.ending->>'goal_reached')::boolean, goal_problem = r.ending->>'goal_problem',
  files_error = CASE WHEN r.ending IS NOT NULL THEN 'the desktop ended before the files were saved' END
 FROM sandbox_sessions sb
 WHERE sb.id = r.session_id AND (sb.state IN ('closed', 'expired', 'failed') OR (r.ending IS NOT NULL AND r.state = 'thinking'))
 AND r.state IN ('queued', 'thinking', 'acting', 'waiting_for_person')
RETURNING r.id::text AS id, r.session_id::text AS session_id;

-- name: CloseQueuedSessionsOfEndedOneCallRuns :execrows
-- ADR-20261223230500 §6: a session a one-call run opened ends with the run.
-- A queued one has no VM, so it closes here.
UPDATE sandbox_sessions sb SET state = 'closed', outcome_code = 'run_ended',
  outcome_message = 'the run that opened this session ended', closed_at = now(), updated_at = now()
 WHERE sb.state = 'queued' AND EXISTS (SELECT 1 FROM sandbox_desktop_runs r
   WHERE r.session_id = sb.id AND r.closes_session AND r.state IN ('succeeded', 'failed', 'cancelled'));

-- name: RequestSessionsCloseOfEndedOneCallRuns :many
-- ...and a claimed one is asked to close, which its agentd carries out.
-- session_ids narrows the pass to the sessions a replica holds; empty is
-- every live session.
UPDATE sandbox_sessions sb SET close_requested_at = now(), close_reason_code = 'run_ended',
  close_reason_message = 'the run that opened this session ended', updated_at = now()
 WHERE sb.close_requested_at IS NULL AND sb.state IN ('starting', 'ready', 'frozen')
 AND (cardinality(sqlc.arg(session_ids)::text[]) = 0 OR sb.id = ANY(sqlc.arg(session_ids)::text[]::uuid[]))
 AND EXISTS (SELECT 1 FROM sandbox_desktop_runs r
   WHERE r.session_id = sb.id AND r.closes_session AND r.state IN ('succeeded', 'failed', 'cancelled'))
RETURNING sb.id::text AS id;

-- name: ClearSandboxDesktopRunImages :exec
-- An ended run's screenshots leave its steps; the actions keep theirs (§7).
UPDATE sandbox_desktop_run_steps s
 SET results = (SELECT jsonb_agg(e - 'image' ORDER BY t.ord) FROM jsonb_array_elements(s.results) WITH ORDINALITY AS t(e, ord))
 FROM sandbox_desktop_runs r
 WHERE s.run_id = r.id AND r.state IN ('succeeded', 'failed', 'cancelled')
 AND s.results IS NOT NULL AND jsonb_path_exists(s.results, '$[*].image')
 AND r.id = ANY(sqlc.arg(run_ids)::text[]::uuid[]);

-- name: EndedSandboxDesktopRunsWithImages :many
-- Ended runs whose steps still hold screenshots.
SELECT DISTINCT r.id::text AS id FROM sandbox_desktop_runs r
 JOIN sandbox_desktop_run_steps s ON s.run_id = r.id
 WHERE r.state IN ('succeeded', 'failed', 'cancelled') AND s.results IS NOT NULL
 AND jsonb_path_exists(s.results, '$[*].image')
 LIMIT sqlc.arg(row_limit)::integer;

-- name: RecordSandboxSessionEgress :execrows
-- ADR-20261214155209 amendment 5: schedd records a session VM's cumulative
-- transmit counters as vmmd reports them. What the session sent grows by the
-- counter's growth; a counter below the last one, or one from another node,
-- is a new VM's (a resume, a vmmd restart) and counts whole. A reading older
-- than the stored one changes nothing, so a late write cannot pass for a
-- reset. A session that no longer exists records nothing.
INSERT INTO sandbox_session_egress AS e (sandbox_id, account_id, node_id, counter_tx_bytes, counter_internal_tx_bytes,
  tx_bytes, internal_tx_bytes, observed_at)
SELECT s.id, s.account_id, sqlc.arg(node_id)::text, sqlc.arg(tx_bytes)::bigint, sqlc.arg(internal_tx_bytes)::bigint,
  sqlc.arg(tx_bytes)::bigint, LEAST(sqlc.arg(internal_tx_bytes)::bigint, sqlc.arg(tx_bytes)::bigint), sqlc.arg(observed_at)::timestamptz
  FROM sandbox_sessions s WHERE s.id=sqlc.arg(sandbox_id)::text::uuid
ON CONFLICT (sandbox_id) DO UPDATE SET
  tx_bytes = e.tx_bytes + CASE WHEN e.node_id=EXCLUDED.node_id AND EXCLUDED.counter_tx_bytes >= e.counter_tx_bytes
    THEN EXCLUDED.counter_tx_bytes - e.counter_tx_bytes ELSE EXCLUDED.counter_tx_bytes END,
  internal_tx_bytes = e.internal_tx_bytes + CASE WHEN e.node_id=EXCLUDED.node_id AND EXCLUDED.counter_tx_bytes >= e.counter_tx_bytes
    THEN GREATEST(EXCLUDED.counter_internal_tx_bytes - e.counter_internal_tx_bytes, 0) ELSE EXCLUDED.internal_tx_bytes END,
  node_id = EXCLUDED.node_id, counter_tx_bytes = EXCLUDED.counter_tx_bytes,
  counter_internal_tx_bytes = EXCLUDED.counter_internal_tx_bytes, observed_at = EXCLUDED.observed_at
 WHERE e.observed_at < EXCLUDED.observed_at;

-- name: MeterSandboxSessionEgress :one
-- ADR-20261214155209 amendment 5: meters each session's transmitted bytes
-- not yet metered, less those sent to Gregale's own addresses, under the
-- sandbox_running_billing_mode in effect. live adds them to the
-- usage_minutes row of meter_kind 'sandbox' for the minute they were
-- observed, where they count as the account's egress; off and shadow only
-- move the cursor, so bytes sent under one mode are never metered under
-- another.
WITH due AS (
  SELECT e.sandbox_id, e.account_id, date_trunc('minute', e.observed_at) AS minute,
         GREATEST(e.tx_bytes - e.internal_tx_bytes, 0) - e.metered_tx_bytes AS delta_bytes
    FROM sandbox_session_egress e
   WHERE GREATEST(e.tx_bytes - e.internal_tx_bytes, 0) > e.metered_tx_bytes
   ORDER BY e.observed_at
   LIMIT sqlc.arg(batch)::integer
   FOR UPDATE OF e SKIP LOCKED
), cursor AS (
  UPDATE sandbox_session_egress e SET metered_tx_bytes = e.metered_tx_bytes + d.delta_bytes
    FROM due d WHERE e.sandbox_id = d.sandbox_id
  RETURNING e.sandbox_id
), billed AS (
  INSERT INTO usage_minutes AS m (account_id, instance_id, minute, mb_seconds, net_tx_bytes, meter_kind, sandbox_id)
  SELECT account_id, sandbox_id, minute, 0, delta_bytes, 'sandbox', sandbox_id
    FROM due WHERE sqlc.arg(mode)::text = 'live'
  ON CONFLICT (instance_id, minute) DO UPDATE SET net_tx_bytes = m.net_tx_bytes + EXCLUDED.net_tx_bytes
  RETURNING instance_id
)
SELECT (SELECT count(*) FROM cursor)::bigint AS sessions,
       coalesce((SELECT sum(delta_bytes) FROM due), 0)::bigint AS metered_bytes,
       (SELECT count(*) FROM billed)::bigint AS rows_written;

-- name: TryLockSandboxRunningBilling :one
-- ADR-20261214155209 amendment 1: one apid meters at a time, for the
-- transaction.
SELECT pg_try_advisory_xact_lock(hashtext('sandbox_session_billing'))::boolean AS locked;

-- name: MeterSandboxRunningUse :one
-- ADR-20261214155209 amendment 1: meters each session's billable use not yet
-- metered, in whole MB-seconds (the remainder waits for the next pass), under
-- the billing mode in effect: off advances the cursor only, shadow adds it to
-- the account's shadow month, live writes it into the usage_minutes row of
-- meter_kind 'sandbox' for the minute of the frame that reported it, scaled
-- by the conversion factor: use is dated when it was measured, not when the
-- sweep ran, so it counts in its own month. Use measured under one mode is
-- never metered again under another. Sessions with no frame in the last
-- week were metered before (the migration seeded older ones' cursors).
WITH due AS (
  SELECT u.sandbox_id, u.account_id, date_trunc('minute', u.updated_at) AS minute,
         ((u.billable_mb_ms - coalesce(b.metered_mb_ms, 0)) / 1000) * 1000 AS delta_mb_ms
    FROM sandbox_session_usage u
    LEFT JOIN sandbox_session_billing b ON b.sandbox_id = u.sandbox_id
   WHERE u.updated_at > now() - interval '7 days'
     AND u.billable_mb_ms - coalesce(b.metered_mb_ms, 0) >= 1000
   ORDER BY u.updated_at
   LIMIT sqlc.arg(batch)::integer
), cursor AS (
  INSERT INTO sandbox_session_billing AS c (sandbox_id, account_id, metered_mb_ms, shadow_mb_ms, billed_mb_ms, updated_at)
  SELECT sandbox_id, account_id, delta_mb_ms,
         CASE WHEN sqlc.arg(mode)::text = 'shadow' THEN delta_mb_ms ELSE 0 END,
         CASE WHEN sqlc.arg(mode)::text = 'live' THEN delta_mb_ms ELSE 0 END,
         now()
    FROM due
  ON CONFLICT (sandbox_id) DO UPDATE SET metered_mb_ms = c.metered_mb_ms + EXCLUDED.metered_mb_ms,
         shadow_mb_ms = c.shadow_mb_ms + EXCLUDED.shadow_mb_ms,
         billed_mb_ms = c.billed_mb_ms + EXCLUDED.billed_mb_ms, updated_at = now()
  RETURNING sandbox_id
), shadow AS (
  INSERT INTO sandbox_running_shadow_usage AS s (account_id, month, mb_seconds, updated_at)
  SELECT account_id, date_trunc('month', minute AT TIME ZONE 'UTC')::date,
         sum(delta_mb_ms / 1000 * sqlc.arg(conversion)::bigint)::bigint, now()
    FROM due WHERE sqlc.arg(mode)::text = 'shadow'
   GROUP BY 1, 2
  ON CONFLICT (account_id, month) DO UPDATE SET mb_seconds = s.mb_seconds + EXCLUDED.mb_seconds, updated_at = now()
  RETURNING account_id
), billed AS (
  INSERT INTO usage_minutes AS m (account_id, instance_id, minute, mb_seconds, meter_kind, sandbox_id)
  SELECT account_id, sandbox_id, minute,
         delta_mb_ms / 1000 * sqlc.arg(conversion)::bigint, 'sandbox', sandbox_id
    FROM due WHERE sqlc.arg(mode)::text = 'live'
  ON CONFLICT (instance_id, minute) DO UPDATE SET mb_seconds = m.mb_seconds + EXCLUDED.mb_seconds
  RETURNING instance_id
)
SELECT (SELECT count(*) FROM cursor)::bigint AS sessions,
       coalesce((SELECT sum(delta_mb_ms) FROM due), 0)::bigint AS metered_mb_ms;

-- name: MeterAgentRunUse :one
-- ADR-20261214155209 amendment 3: meters each hosted agent run's recorded
-- compute once, in whole MB-seconds, under the billing mode in effect, as
-- MeterSandboxRunningUse does for sessions: off records the run as metered
-- only, shadow adds it to the account's shadow month, live writes a
-- usage_minutes row of meter_kind 'sandbox' for the minute the usage was
-- recorded, keyed by the run's id, so a run draws on the same allowance,
-- overage rate and spend cap as a session. A run has one usage record
-- (RecordAgentRunUsage keeps the first), so it is never metered again
-- under another mode. A run that has not ended waits: when its machine is
-- lost, RestartRun drops the lost attempt's record and the next attempt
-- writes its own (ADR-20261224110000). Records older than a week were
-- metered before (the migration seeded the earlier ones).
WITH due AS (
  SELECT u.run_id, u.account_id, date_trunc('minute', u.recorded_at) AS minute,
         (u.billable_mb_ms / 1000) * 1000 AS delta_mb_ms
    FROM agent_run_usage u
   WHERE u.recorded_at > now() - interval '7 days'
     AND NOT EXISTS (SELECT 1 FROM agent_run_billing b WHERE b.run_id = u.run_id)
     AND NOT EXISTS (SELECT 1 FROM agent_runs r WHERE r.id = u.run_id AND r.state IN ('queued', 'starting', 'running'))
   ORDER BY u.recorded_at
   LIMIT sqlc.arg(batch)::integer
), cursor AS (
  INSERT INTO agent_run_billing (run_id, account_id, mode, metered_mb_ms, billed_mb_ms)
  SELECT run_id, account_id, sqlc.arg(mode)::text, delta_mb_ms,
         CASE WHEN sqlc.arg(mode)::text = 'live' THEN delta_mb_ms ELSE 0 END
    FROM due
  ON CONFLICT (run_id) DO NOTHING
  RETURNING run_id, account_id, metered_mb_ms
), shadow AS (
  INSERT INTO sandbox_running_shadow_usage AS s (account_id, month, mb_seconds, updated_at)
  SELECT d.account_id, date_trunc('month', d.minute AT TIME ZONE 'UTC')::date,
         sum(d.delta_mb_ms / 1000 * sqlc.arg(conversion)::bigint)::bigint, now()
    FROM due d JOIN cursor c ON c.run_id = d.run_id
   WHERE sqlc.arg(mode)::text = 'shadow' AND d.delta_mb_ms > 0
   GROUP BY 1, 2
  ON CONFLICT (account_id, month) DO UPDATE SET mb_seconds = s.mb_seconds + EXCLUDED.mb_seconds, updated_at = now()
  RETURNING account_id
), billed AS (
  INSERT INTO usage_minutes AS m (account_id, instance_id, minute, mb_seconds, meter_kind, sandbox_id)
  SELECT d.account_id, d.run_id, d.minute,
         d.delta_mb_ms / 1000 * sqlc.arg(conversion)::bigint, 'sandbox', d.run_id
    FROM due d JOIN cursor c ON c.run_id = d.run_id
   WHERE sqlc.arg(mode)::text = 'live' AND d.delta_mb_ms > 0
  ON CONFLICT (instance_id, minute) DO UPDATE SET mb_seconds = m.mb_seconds + EXCLUDED.mb_seconds
  RETURNING instance_id
)
SELECT (SELECT count(*) FROM cursor)::bigint AS runs,
       coalesce((SELECT sum(metered_mb_ms) FROM cursor), 0)::bigint AS metered_mb_ms;

-- name: SandboxRunningMonth :one
-- adr: 20261214155209 amendment 1 — one account's month of sandbox running
-- time: billed usage rows (meter_kind 'sandbox'), the sessions they came
-- from, and what shadow mode recorded.
SELECT
    coalesce((SELECT sum(um.mb_seconds) FROM usage_minutes um
              WHERE um.account_id = sqlc.arg(account_id)::uuid AND um.meter_kind = 'sandbox'
                AND um.minute >= sqlc.arg(month_start)::timestamptz
                AND um.minute < sqlc.arg(month_start)::timestamptz + interval '1 month'), 0)::bigint AS billed_mb_seconds,
    (SELECT count(DISTINCT um.sandbox_id) FROM usage_minutes um
     WHERE um.account_id = sqlc.arg(account_id)::uuid AND um.meter_kind = 'sandbox'
       AND um.minute >= sqlc.arg(month_start)::timestamptz
       AND um.minute < sqlc.arg(month_start)::timestamptz + interval '1 month')::bigint AS sessions,
    coalesce((SELECT su.mb_seconds FROM sandbox_running_shadow_usage su
              WHERE su.account_id = sqlc.arg(account_id)::uuid
                AND su.month = (sqlc.arg(month_start)::timestamptz AT TIME ZONE 'UTC')::date), 0)::bigint AS shadow_mb_seconds;

-- name: SandboxRunningUseByLabel :many
-- adr: 20261223210000 §3 — an account's billed sandbox running time in a
-- window, grouped by one label's value, most use first. Every row repeats
-- the window's totals and the number of groups, so a cut list still adds up.
WITH used AS (
  SELECT um.sandbox_id, sum(um.mb_seconds)::bigint AS mb_seconds FROM usage_minutes um
   WHERE um.account_id = sqlc.arg(account_id)::uuid AND um.meter_kind = 'sandbox'
     AND um.minute >= sqlc.arg(from_time)::timestamptz AND um.minute < sqlc.arg(to_time)::timestamptz
   GROUP BY um.sandbox_id
), grouped AS (
  SELECT coalesce(sb.labels ->> sqlc.arg(label_key)::text, '')::text AS label_value,
         (sb.labels ->> sqlc.arg(label_key)::text IS NOT NULL)::boolean AS labelled,
         sum(used.mb_seconds)::bigint AS mb_seconds, count(*)::bigint AS sessions
    FROM used LEFT JOIN sandbox_sessions sb ON sb.id = used.sandbox_id
   GROUP BY 1, 2
)
SELECT g.label_value, g.labelled, g.mb_seconds, g.sessions,
       (sum(g.mb_seconds) OVER ())::bigint AS total_mb_seconds,
       (sum(g.sessions) OVER ())::bigint AS total_sessions,
       (count(*) OVER ())::bigint AS group_count
  FROM grouped g
 ORDER BY g.mb_seconds DESC, g.labelled DESC, g.label_value
 LIMIT sqlc.arg(max_groups)::int;

-- name: SandboxSessionsAmong :many
-- The ids among sqlc.arg(ids) that are the account's sandbox sessions, so
-- usage rows can name them (ADR-20261214155209 amendment 1).
SELECT id FROM sandbox_sessions
WHERE account_id = sqlc.arg(account_id)::uuid AND id = ANY(sqlc.arg(ids)::uuid[]);

-- name: DueSandboxRunningBillingNotices :many
-- adr: 20261214155209 amendment 1 rollout — accounts with sandbox use in
-- the last recent_days days not yet told about live_date.
SELECT DISTINCT u.account_id FROM sandbox_session_usage u
WHERE u.updated_at > now() - make_interval(days => sqlc.arg(recent_days)::int)
  AND NOT EXISTS (SELECT 1 FROM sandbox_running_billing_notices n
                  WHERE n.account_id = u.account_id AND n.live_date = sqlc.arg(live_date)::date)
LIMIT sqlc.arg(batch)::int;

-- name: RecordSandboxRunningBillingNotice :execrows
INSERT INTO sandbox_running_billing_notices (account_id, live_date, mail_id)
VALUES (sqlc.arg(account_id)::uuid, sqlc.arg(live_date)::date, sqlc.arg(mail_id)::uuid)
ON CONFLICT (account_id, live_date) DO NOTHING;

-- ADR-20261218143724 slice 1a: missions.

-- name: AgentMissionRootApp :one
SELECT a.id, a.slug, a.org_id FROM managed_realtime_endpoints e
 JOIN apps a ON a.id = e.app_id AND a.account_id = e.account_id
 WHERE e.id = sqlc.arg(endpoint_id) AND e.account_id = sqlc.arg(account_id) AND e.enabled
 AND a.status <> 'deleted' AND a.preview_of_slug IS NULL;

-- name: CountOpenAgentMissions :one
-- Inbound A2A missions (slice 5d) are bounded by the tasks behind them and
-- finish once idle, so they do not take the account's own missions.
SELECT count(*)::integer FROM agent_missions WHERE account_id = $1 AND state = 'open' AND a2a_consumer_id IS NULL;

-- name: AgentHandoffByID :one
SELECT * FROM agent_handoffs WHERE id = $1;

-- name: AgentA2AContextMission :one
-- The open inbound mission of one caller's A2A context, locked.
SELECT * FROM agent_missions WHERE root_endpoint = sqlc.arg(endpoint_id) AND a2a_consumer_id = sqlc.arg(consumer_id)
 AND a2a_context_id = sqlc.arg(context_id) AND state = 'open'
 FOR NO KEY UPDATE;

-- name: InsertAgentA2AMission :one
INSERT INTO agent_missions (account_id, org_id, root_app_id, root_app, root_endpoint, root_thread, root_call, title,
 max_depth, max_threads, max_handoffs, max_jobs, created_at, deadline_at, budget_cents, a2a_consumer_id, a2a_context_id)
VALUES (sqlc.arg(account_id), sqlc.narg(org_id), sqlc.arg(root_app_id), sqlc.arg(root_app), sqlc.arg(root_endpoint),
 'a2a-' || replace(gen_random_uuid()::text, '-', ''), 'a2a', sqlc.arg(title), sqlc.arg(max_depth), sqlc.arg(max_threads),
 sqlc.arg(max_handoffs), sqlc.arg(max_jobs), sqlc.arg(created_at), sqlc.arg(deadline_at), sqlc.arg(budget_cents),
 sqlc.arg(consumer_id), sqlc.arg(context_id))
RETURNING *;

-- name: IdleAgentA2AMissions :many
-- Open inbound missions with nothing open and nothing finished or started
-- since the cutoff.
SELECT m.id FROM agent_missions m
 WHERE m.state = 'open' AND m.a2a_consumer_id IS NOT NULL AND m.created_at < sqlc.arg(cutoff)::timestamptz
 AND NOT EXISTS (SELECT 1 FROM agent_mission_threads t JOIN agent_handoffs h ON h.id = t.handoff_id
   WHERE t.mission_id = m.id AND ((h.finished_at IS NULL AND h.expires_at > sqlc.arg(as_of)::timestamptz) OR h.finished_at > sqlc.arg(cutoff)))
 AND NOT EXISTS (SELECT 1 FROM agent_mission_threads t JOIN agent_handoffs h ON h.sender_endpoint = t.endpoint_id AND h.sender_thread = t.thread_id
   WHERE t.mission_id = m.id AND h.finished_at IS NULL AND h.expires_at > sqlc.arg(as_of))
 AND NOT EXISTS (SELECT 1 FROM agent_mission_work w WHERE w.mission_id = m.id AND w.created_at > sqlc.arg(cutoff))
 -- Started work still going, or ended since the cutoff: closing the mission
 -- would cancel it. Refs of other shapes match nothing.
 AND NOT EXISTS (
   SELECT 1 FROM agent_mission_work w CROSS JOIN LATERAL (
     SELECT CASE WHEN r.ref ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN r.ref::uuid END AS ref_id
       FROM unnest(w.refs) AS r(ref)) x
    WHERE w.mission_id = m.id AND w.state = 'started' AND CASE w.kind
     WHEN 'job' THEN EXISTS (SELECT 1 FROM invocations i WHERE i.id = x.ref_id AND i.account_id = m.account_id
       AND (i.state IN ('pending', 'dispatching') OR i.completed_at > sqlc.arg(cutoff)))
     WHEN 'run' THEN EXISTS (SELECT 1 FROM agent_runs a WHERE a.id = x.ref_id AND a.account_id = m.account_id
       AND (a.finished_at IS NULL OR a.finished_at > sqlc.arg(cutoff)))
     WHEN 'task' THEN EXISTS (SELECT 1 FROM executions e WHERE e.id = x.ref_id AND e.account_id = m.account_id
       AND (e.finished_at IS NULL OR e.finished_at > sqlc.arg(cutoff)))
     WHEN 'pipeline' THEN EXISTS (SELECT 1 FROM agent_execution_workflows f WHERE f.id = x.ref_id AND f.account_id = m.account_id
       AND (f.finished_at IS NULL OR f.finished_at > sqlc.arg(cutoff)))
     WHEN 'sandbox' THEN EXISTS (SELECT 1 FROM sandbox_sessions s WHERE s.id = x.ref_id AND s.account_id = m.account_id
       AND (s.closed_at IS NULL OR s.closed_at > sqlc.arg(cutoff)))
     ELSE false END)
 -- One mission, to recheck it under its lock.
 AND (sqlc.narg(mission_id)::uuid IS NULL OR m.id = sqlc.narg(mission_id))
 ORDER BY m.created_at LIMIT 32;

-- name: InsertAgentMission :one
INSERT INTO agent_missions (account_id, org_id, root_app_id, root_app, root_endpoint, root_thread, root_call,
 root_org, root_account, title, max_depth, max_threads, max_handoffs, max_jobs, allow_revisits, created_at, deadline_at, budget_cents)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)
RETURNING *;

-- name: InsertAgentMissionThread :exec
INSERT INTO agent_mission_threads (endpoint_id, thread_id, mission_id, app_id, depth, lineage, handoff_id, work_id, joined_at, outside)
VALUES (sqlc.arg(endpoint_id), sqlc.arg(thread_id), sqlc.arg(mission_id), sqlc.arg(app_id), sqlc.arg(depth),
 sqlc.arg(lineage)::uuid[], sqlc.narg(handoff_id), sqlc.narg(work_id), sqlc.arg(joined_at), sqlc.arg(outside))
-- A worker that joined by claiming a job may join again after that mission
-- ended; callers check that it did.
ON CONFLICT (endpoint_id, thread_id) DO UPDATE SET mission_id = EXCLUDED.mission_id, app_id = EXCLUDED.app_id, depth = EXCLUDED.depth,
 lineage = EXCLUDED.lineage, handoff_id = EXCLUDED.handoff_id, work_id = EXCLUDED.work_id, joined_at = EXCLUDED.joined_at,
 outside = EXCLUDED.outside, member_ref = gen_random_uuid()
 WHERE agent_mission_threads.work_id IS NOT NULL;

-- name: InsertAgentMissionEvent :exec
INSERT INTO agent_mission_events (mission_id, at, kind, app, thread_id, depth, handoff_id, peer_app, reason, ref, outside)
VALUES (sqlc.arg(mission_id), sqlc.arg(at), sqlc.arg(kind), sqlc.arg(app), sqlc.arg(thread_id), sqlc.arg(depth),
 sqlc.narg(handoff_id), sqlc.arg(peer_app), sqlc.arg(reason), sqlc.arg(ref), sqlc.arg(outside));

-- name: InsertAgentMissionRefusal :exec
-- A looping agent can retry a refused handoff forever. Stop recording
-- refusals once the mission's timeline is full.
INSERT INTO agent_mission_events (mission_id, at, kind, app, thread_id, depth, peer_app, reason, outside)
SELECT sqlc.arg(mission_id), sqlc.arg(at), 'refused', sqlc.arg(app), sqlc.arg(thread_id), sqlc.arg(depth),
 sqlc.arg(peer_app), sqlc.arg(reason), sqlc.arg(outside)
 WHERE (SELECT count(*) FROM agent_mission_events e WHERE e.mission_id = sqlc.arg(mission_id)) < sqlc.arg(max_events)::integer;

-- name: AgentMissionThread :one
SELECT * FROM agent_mission_threads WHERE endpoint_id = $1 AND thread_id = $2;

-- name: AgentMission :one
SELECT * FROM agent_missions WHERE id = $1;

-- name: LockAgentMission :one
-- NO KEY: a handoff transition holds its handoff row while its timeline
-- entry takes a key-share lock here. FOR UPDATE would deadlock with a close,
-- which takes this lock first and then the handoff rows.
SELECT * FROM agent_missions WHERE id = $1 FOR NO KEY UPDATE;

-- name: AgentMissionCounts :one
-- The root is live while the mission is open. Another thread is live while
-- the handoff that created it is unfinished.
SELECT 1 + (SELECT count(*) FROM agent_mission_threads t JOIN agent_handoffs h ON h.id = t.handoff_id
   WHERE t.mission_id = sqlc.arg(mission_id) AND h.finished_at IS NULL AND h.expires_at > sqlc.arg(as_of)::timestamptz)::integer AS live_threads,
 (SELECT count(*) FROM agent_mission_events e WHERE e.mission_id = sqlc.arg(mission_id) AND e.kind = 'handoff_offered')::integer AS handoffs,
 (SELECT count(*) FROM agent_mission_events e WHERE e.mission_id = sqlc.arg(mission_id) AND e.kind = 'handoff_offered'
   AND e.at > sqlc.arg(recent_since)::timestamptz)::integer AS recent_handoffs;

-- name: CancelAgentMissionHandoffs :many
-- Only handoffs a member sent after it joined belong to the mission.
-- An inbound mission's A2A tasks (slice 5d) are its entry handoffs.
UPDATE agent_handoffs h SET state = 'cancelled', finished_at = sqlc.arg(as_of)::timestamptz, next_attempt_at = sqlc.arg(as_of), holds = '{}'
 FROM agent_mission_threads t
 WHERE t.mission_id = sqlc.arg(mission_id) AND h.finished_at IS NULL AND h.expires_at > sqlc.arg(as_of)
 AND ((h.sender_endpoint = t.endpoint_id AND h.sender_thread = t.thread_id AND h.a2a_consumer_id IS NULL AND h.created_at >= t.joined_at)
   OR (h.id = t.handoff_id AND h.a2a_consumer_id IS NOT NULL))
 RETURNING h.id, h.sender_app, h.recipient_app;

-- name: CloseAgentMission :one
UPDATE agent_missions SET state = sqlc.arg(final_state), finished_at = sqlc.arg(as_of)::timestamptz
 WHERE id = sqlc.arg(id) AND state = 'open'
 RETURNING *;

-- name: DueAgentMissions :many
SELECT id FROM agent_missions WHERE state = 'open' AND deadline_at <= sqlc.arg(as_of)::timestamptz
 ORDER BY deadline_at LIMIT 50 FOR UPDATE SKIP LOCKED;

-- name: DeleteOldAgentMissions :exec
DELETE FROM agent_missions WHERE id IN (
 SELECT m.id FROM agent_missions m WHERE m.finished_at <= sqlc.arg(cutoff)::timestamptz ORDER BY m.finished_at LIMIT 200);

-- name: AgentMissionEvents :many
-- Events of an outside member's own sub-work stay off the owner's timeline.
SELECT * FROM agent_mission_events WHERE mission_id = sqlc.arg(mission_id) AND id > sqlc.arg(after_id) AND NOT outside
 ORDER BY id LIMIT sqlc.arg(max_rows)::integer;

-- name: InsertAgentMissionHandoffEvent :exec
-- Record a handoff transition when the handoff created a mission thread.
-- The handoff to another account is one visible node; handoffs between
-- that account's own threads are hidden from the owner.
INSERT INTO agent_mission_events (mission_id, at, kind, app, thread_id, depth, handoff_id, peer_app, reason, outside)
SELECT t.mission_id, sqlc.arg(at), sqlc.arg(kind), h.sender_app, t.thread_id, t.depth, h.id, h.recipient_app, sqlc.arg(reason),
 t.outside AND h.listing_id IS NULL
 FROM agent_handoffs h JOIN agent_mission_threads t ON t.handoff_id = h.id
 WHERE h.id = sqlc.arg(handoff_id);

-- name: AgentMissionThreadState :one
-- Checked on every tool call of a thread, so one indexed join.
SELECT m.state, m.deadline_at, (t.work_id IS NOT NULL)::boolean AS by_job FROM agent_mission_threads t JOIN agent_missions m ON m.id = t.mission_id
 WHERE t.endpoint_id = sqlc.arg(endpoint_id) AND t.thread_id = sqlc.arg(thread_id);

-- Slice 1b: mission work outside handoffs.

-- name: AgentMissionWorkByCall :one
SELECT * FROM agent_mission_work WHERE endpoint_id = $1 AND thread_id = $2 AND call_id = $3;

-- name: AgentMissionWorkCounts :one
-- A mission task (ADR-20261225073835) is one unit of work.
SELECT (coalesce(sum(w.units) FILTER (WHERE w.state <> 'released'), 0)
  + (SELECT m.tasks FROM agent_missions m WHERE m.id = sqlc.arg(mission_id)))::integer AS units,
 (coalesce(sum(w.units) FILTER (WHERE w.state <> 'released' AND w.created_at > sqlc.arg(recent_since)::timestamptz), 0)
  + (SELECT count(*) FROM agent_mission_tasks t WHERE t.mission_id = sqlc.arg(mission_id) AND t.created_at > sqlc.arg(recent_since)))::integer AS recent_units
 FROM agent_mission_work w WHERE w.mission_id = sqlc.arg(mission_id);

-- name: InsertAgentMissionWork :one
INSERT INTO agent_mission_work (mission_id, kind, endpoint_id, thread_id, call_id, app_id, app, depth, lineage, units, queue,
 issued_at, issuer_org, issuer_account, issuer_revision, created_at, market_call_id, max_millicents)
VALUES (sqlc.arg(mission_id), sqlc.arg(kind), sqlc.arg(endpoint_id), sqlc.arg(thread_id), sqlc.arg(call_id), sqlc.arg(app_id),
 sqlc.arg(app), sqlc.arg(depth), sqlc.arg(lineage)::uuid[], sqlc.arg(units), sqlc.arg(queue), sqlc.arg(issued_at),
 sqlc.arg(issuer_org), sqlc.arg(issuer_account), sqlc.arg(issuer_revision), sqlc.arg(created_at),
 sqlc.narg(market_call_id)::uuid, sqlc.arg(max_millicents))
RETURNING *;

-- name: StartAgentMissionWork :one
-- A sweep may have released the reservation while the call ran. Work that
-- exists is tracked anyway, so an ended mission still cancels it.
UPDATE agent_mission_work SET state = 'started', refs = sqlc.arg(refs)::text[]
 WHERE id = sqlc.arg(id) AND state <> 'started'
 RETURNING *;

-- name: ReserveAgentMissionWorkAgain :one
-- A retry of a call whose earlier attempt created nothing.
UPDATE agent_mission_work SET state = 'reserved', units = sqlc.arg(units), created_at = sqlc.arg(created_at),
 max_millicents = sqlc.arg(max_millicents)
 WHERE id = sqlc.arg(id) AND state = 'released'
 RETURNING *;

-- name: ReleaseAgentMissionWork :exec
UPDATE agent_mission_work SET state = 'released' WHERE id = $1 AND state = 'reserved' AND cardinality(refs) = 0;

-- name: AgentMissionJobByRef :one
-- A claimed job's mission, through the enqueue that created it. The enqueue
-- records the job in its own transaction, so a claim right after it finds
-- the job even while the call is still settling.
SELECT w.* FROM agent_mission_work w JOIN agent_missions m ON m.id = w.mission_id
 WHERE w.kind = 'job' AND w.state <> 'released' AND w.refs @> ARRAY[sqlc.arg(ref)::text]
 AND m.account_id = sqlc.arg(account_id)
 LIMIT 1;

-- name: ClaimAgentMissionCancellations :many
-- Started work of ended missions, leased for 30 seconds per attempt.
WITH due AS (
 SELECT w.id FROM agent_mission_work w JOIN agent_missions m ON m.id = w.mission_id
 WHERE m.state <> 'open' AND w.state = 'started' AND w.cancelled_at IS NULL
 AND (w.cancel_attempt_at IS NULL OR w.cancel_attempt_at <= sqlc.arg(as_of)::timestamptz - interval '30 seconds')
 ORDER BY w.created_at LIMIT sqlc.arg(max_rows)::integer FOR UPDATE OF w SKIP LOCKED
)
UPDATE agent_mission_work w SET cancel_attempt_at = sqlc.arg(as_of)::timestamptz FROM due WHERE w.id = due.id
 RETURNING w.*;

-- name: MarkAgentMissionWorkCancelled :one
UPDATE agent_mission_work SET cancelled_at = sqlc.arg(as_of)::timestamptz
 WHERE id = sqlc.arg(id) AND cancelled_at IS NULL
 RETURNING *;

-- name: ReleaseStaleAgentMissionWork :exec
-- A call that crashed between reserving and starting holds units until a
-- retry settles it. Release reservations an hour old, and every reservation
-- of an ended mission. One that recorded its jobs did start them.
UPDATE agent_mission_work w SET state = CASE WHEN cardinality(w.refs) > 0 THEN 'started' ELSE 'released' END FROM agent_missions m
 WHERE m.id = w.mission_id AND w.state = 'reserved'
 AND (w.created_at <= sqlc.arg(as_of)::timestamptz - interval '1 hour' OR m.state <> 'open');


-- name: ListAgentMissions :many
-- The account owner's missions, newest first. A mission past its deadline reads as expired before the
-- sweep closes it.
SELECT m.* FROM agent_missions m
 WHERE m.account_id = sqlc.arg(account_id)
 AND (sqlc.arg(state_filter)::text = ''
  OR sqlc.arg(state_filter)::text = 'open' AND m.state = 'open' AND m.deadline_at > sqlc.arg(as_of)::timestamptz
  OR sqlc.arg(state_filter)::text = 'expired' AND (m.state = 'expired' OR m.state = 'open' AND m.deadline_at <= sqlc.arg(as_of)::timestamptz)
  OR sqlc.arg(state_filter)::text IN ('finished', 'cancelled') AND m.state = sqlc.arg(state_filter)::text)
 AND (sqlc.narg(before)::uuid IS NULL OR (m.created_at, m.id) < (SELECT b.created_at, b.id FROM agent_missions b
  WHERE b.id = sqlc.narg(before)::uuid AND b.account_id = sqlc.arg(account_id)))
 ORDER BY m.created_at DESC, m.id DESC
 LIMIT sqlc.arg(max_rows)::integer;

-- name: AccountAgentMission :one
SELECT * FROM agent_missions WHERE id = $1 AND account_id = $2;

-- name: LockAccountAgentMission :one
SELECT * FROM agent_missions WHERE id = $1 AND account_id = $2 FOR NO KEY UPDATE;

-- Slice 1c (ADR-20261218143724 §1.1). What a mission's started work used,
-- per agent app and source. Compute sources answer MiB·ms, which the store
-- prices; model sources answer millicents. Model calls a member thread made
-- itself count only when it tagged them with the mission's usage tag.
-- name: AgentMissionSpend :many
WITH w AS (
    SELECT mw.app, mw.kind, CASE WHEN r.ref ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN r.ref::uuid END AS ref_id
      FROM agent_mission_work mw, unnest(mw.refs) AS r(ref)
     WHERE mw.mission_id = sqlc.arg(mission_id) AND mw.state = 'started' AND mw.kind IN ('run','task','pipeline','sandbox')
), runs AS (
    -- A run that fans out has no spend of its own; its members do.
    SELECT w.app, w.ref_id AS run_id FROM w WHERE w.kind = 'run' AND w.ref_id IS NOT NULL
    UNION
    SELECT w.app, m.run_id FROM w JOIN agent_run_fanout_members m ON w.kind = 'run' AND m.fanout_run_id = w.ref_id
)
SELECT s.app::text AS app, s.source::text AS source, COALESCE(sum(s.mb_ms), 0)::bigint AS mb_ms,
       COALESCE(sum(s.millicents), 0)::bigint AS millicents
  FROM (
    SELECT r.app, 'run_model' AS source, 0::bigint AS mb_ms, x.spent_millicents AS millicents
      FROM runs r JOIN agent_run_ai_spend x ON x.run_id = r.run_id AND x.account_id = sqlc.arg(account_id)
    UNION ALL
    SELECT r.app, 'run_compute', u.billable_mb_ms, 0::bigint
      FROM runs r JOIN agent_run_usage u ON u.run_id = r.run_id AND u.account_id = sqlc.arg(account_id)
    UNION ALL
    SELECT w.app, 'sandbox', u.billable_mb_ms, 0::bigint
      FROM w JOIN sandbox_session_usage u ON w.kind = 'sandbox' AND u.sandbox_id = w.ref_id AND u.account_id = sqlc.arg(account_id)
    UNION ALL
    SELECT w.app, 'task', (e.memory_mb + 8)::bigint * e.wall_time_ms, 0::bigint
      FROM w JOIN executions e ON w.kind = 'task' AND e.id = w.ref_id AND e.account_id = sqlc.arg(account_id)
    UNION ALL
    SELECT w.app, 'pipeline', (e.memory_mb + 8)::bigint * e.wall_time_ms, 0::bigint
      FROM w JOIN agent_execution_workflows f ON w.kind = 'pipeline' AND f.id = w.ref_id AND f.account_id = sqlc.arg(account_id)
      JOIN executions e ON e.account_id = f.account_id AND e.workflow_id = f.workflow_id
    UNION ALL
    -- Runs of hosted agents that take tasks (ADR-20261225073835 slice 3).
    SELECT c.participant, 'run_model', 0::bigint, x.spent_millicents
      FROM agent_mission_task_claims c JOIN agent_run_ai_spend x ON x.run_id = c.run_id AND x.account_id = sqlc.arg(account_id)
     WHERE c.mission_id = sqlc.arg(mission_id)
    UNION ALL
    SELECT c.participant, 'run_compute', u.billable_mb_ms, 0::bigint
      FROM agent_mission_task_claims c JOIN agent_run_usage u ON u.run_id = c.run_id AND u.account_id = sqlc.arg(account_id)
     WHERE c.mission_id = sqlc.arg(mission_id)
    UNION ALL
    SELECT '', 'model_tagged', 0::bigint, t.cost_millicents
      FROM outbound_ai_tag_usage_daily t JOIN outbound_integrations i ON i.id = t.integration_id AND i.account_id = sqlc.arg(account_id)
     WHERE t.tag = sqlc.arg(tag)::text AND t.usage_date >= sqlc.arg(since)::date
  ) s
 GROUP BY s.app, s.source
 ORDER BY s.app, s.source;

-- name: DueAgentMissionSpend :many
SELECT id, account_id, created_at FROM agent_missions
 WHERE state = 'open' AND (spend_checked_at IS NULL OR spend_checked_at < sqlc.arg(checked_before))
 ORDER BY spend_checked_at NULLS FIRST
 LIMIT sqlc.arg(max_rows);

-- name: RecordAgentMissionSpend :one
UPDATE agent_missions
   SET spent_millicents = sqlc.arg(spent_millicents), spend_checked_at = sqlc.arg(as_of),
       -- committed adds reserved and charged prices of paid handoffs. A
       -- reservation that ends without a charge makes room again.
       budget_reached_at = CASE WHEN sqlc.arg(committed_millicents)::bigint >= budget_cents * 1000
           THEN coalesce(budget_reached_at, sqlc.arg(as_of)::timestamptz) END
 WHERE id = sqlc.arg(id) AND state = 'open'
RETURNING *;

-- name: SetAgentMissionBudget :one
UPDATE agent_missions
   SET budget_cents = sqlc.arg(budget_cents),
       budget_reached_at = CASE WHEN spent_millicents >= sqlc.arg(budget_cents)::bigint * 1000 THEN budget_reached_at END
 WHERE id = sqlc.arg(id)
RETURNING *;

-- Slice 2 (ADR-20261218143724 §2). A production deployment's card, stored
-- when its build is prepared. A retried prepare rewrites the same row.
-- name: CopyAgentCard :exec
-- A retried deployment serves the card of the deployment it retries.
INSERT INTO agent_cards (deployment_id, app_id, account_id, card, search)
SELECT d.id, c.app_id, c.account_id, c.card, c.search FROM agent_cards c JOIN deployments d ON d.app_id = c.app_id
 WHERE c.deployment_id = sqlc.arg(from_deployment) AND d.id = sqlc.arg(to_deployment)
ON CONFLICT (deployment_id) DO NOTHING;

-- name: SaveAgentCard :execrows
INSERT INTO agent_cards (deployment_id, app_id, account_id, card, search)
SELECT d.id, a.id, a.account_id, sqlc.arg(card)::jsonb, sqlc.arg(search)::text
  FROM deployments d JOIN apps a ON a.id = d.app_id
 WHERE d.id = sqlc.arg(deployment_id) AND a.id = sqlc.arg(app_id) AND a.account_id = sqlc.arg(account_id)
ON CONFLICT (deployment_id) DO UPDATE SET card = EXCLUDED.card, search = EXCLUDED.search;

-- The directory: apps that take handoffs (an enabled handoffs endpoint)
-- and whose live production release declares a card. The live release is
-- the production deployment with the most traffic, so a canary's card
-- shows once it carries the release. org_scoped limits it to one
-- organization, as handoffs are.
-- name: AgentDirectory :many
SELECT a.slug, live.id AS deployment_id, c.card, (a.account_id <> sqlc.arg(account_id)) AS listed,
       coalesce(lst.skills, '{}')::text[] AS listing_skills
  FROM apps a
  JOIN LATERAL (
    SELECT d.id FROM deployments d
     WHERE d.app_id = a.id AND d.deleted_at IS NULL AND d.status = 'live' AND d.traffic_percent > 0
       AND d.scope IN ('', 'default', 'production')
     ORDER BY d.traffic_percent DESC, d.created_at DESC, d.id DESC
     LIMIT 1) live ON true
  JOIN agent_cards c ON c.deployment_id = live.id
  LEFT JOIN LATERAL (
    SELECT l.skills FROM agent_listings l WHERE l.app_id = a.id AND l.revoked_at IS NULL
       AND a.account_id <> sqlc.arg(account_id) AND (l.public OR sqlc.arg(account_id)::uuid = ANY(l.accounts))
     LIMIT 1) lst ON true
 WHERE a.status <> 'deleted' AND a.preview_of_slug IS NULL
   AND ((a.account_id = sqlc.arg(account_id)
         AND (NOT sqlc.arg(org_scoped)::boolean OR a.org_id IS NOT DISTINCT FROM sqlc.narg(org_id)::uuid))
     OR (sqlc.arg(include_listed)::boolean AND lst.skills IS NOT NULL))
   AND a.id IS DISTINCT FROM sqlc.narg(exclude_app)::uuid
   AND (sqlc.arg(slug)::text = '' OR a.slug = sqlc.arg(slug))
   -- Another account's search sees only what its listing offers.
   AND (sqlc.arg(query)::text = '' OR CASE WHEN a.account_id = sqlc.arg(account_id) OR cardinality(lst.skills) = 0
     THEN strpos(c.search, sqlc.arg(query)) > 0
     ELSE strpos(lower(concat_ws(E'\n', c.card->>'name', c.card->>'description', (
       SELECT string_agg(concat_ws(E'\n', k.skill->>'id', k.skill->>'name', k.skill->>'description', (
           SELECT string_agg(g.tag, ' ') FROM jsonb_array_elements_text(coalesce(k.skill->'tags', '[]'::jsonb)) AS g(tag))), E'\n')
         FROM jsonb_array_elements(coalesce(c.card->'skills', '[]'::jsonb)) AS k(skill)
        WHERE k.skill->>'id' = ANY(lst.skills)))), sqlc.arg(query)) > 0 END)
   AND a.slug > sqlc.arg(after)::text
   AND EXISTS (SELECT 1 FROM managed_realtime_endpoints e
                WHERE e.app_id = a.id AND e.account_id = a.account_id AND e.slug = 'handoffs' AND e.enabled)
 ORDER BY a.slug
 LIMIT sqlc.arg(max_rows);

-- The calling thread's app, which scopes the directory to its organization.
-- name: AgentDirectoryCaller :one
SELECT a.id, a.org_id FROM managed_realtime_endpoints e JOIN apps a ON a.id = e.app_id AND a.account_id = e.account_id
 WHERE e.id = sqlc.arg(endpoint_id) AND e.account_id = sqlc.arg(account_id);

-- name: EnsureAgentMissionTopic :one
-- ADR-20261218143724 §4. Run under the mission row lock. A new topic counts
-- against the mission's 32; an existing one keeps its audience.
WITH added AS (
 INSERT INTO agent_mission_topics (mission_id, name, audience, created_at)
 SELECT sqlc.arg(mission_id), sqlc.arg(name), sqlc.arg(audience), sqlc.arg(at)
  WHERE (SELECT m.topics FROM agent_missions m WHERE m.id = sqlc.arg(mission_id)) < sqlc.arg(max_topics)::integer
 ON CONFLICT (mission_id, name) DO NOTHING
 RETURNING mission_id, name, audience, last_seq, created_at
), counted AS (
 UPDATE agent_missions SET topics = topics + 1 WHERE id = sqlc.arg(mission_id) AND EXISTS (SELECT 1 FROM added)
)
SELECT a.mission_id, a.name, a.audience, a.last_seq, a.created_at, true AS created FROM added a
UNION ALL
SELECT t.mission_id, t.name, t.audience, t.last_seq, t.created_at, false AS created FROM agent_mission_topics t
 WHERE t.mission_id = sqlc.arg(mission_id) AND t.name = sqlc.arg(name);

-- name: AgentMissionPostByCall :one
SELECT * FROM agent_mission_posts WHERE endpoint_id = $1 AND thread_id = $2 AND call_id = $3;

-- name: InsertAgentMissionPost :one
WITH seq AS (
 UPDATE agent_missions SET posts = posts + 1 WHERE id = sqlc.arg(mission_id) RETURNING posts
), topic AS (
 UPDATE agent_mission_topics t SET last_seq = (SELECT posts FROM seq)
  WHERE t.mission_id = sqlc.arg(mission_id) AND t.name = sqlc.arg(topic)
), wake AS (
 -- One pending wake-up per subscribed thread; the poster is not woken.
 UPDATE agent_mission_subscriptions s SET due_seq = (SELECT posts FROM seq),
  next_attempt_at = coalesce(s.next_attempt_at, sqlc.arg(at)::timestamptz)
  WHERE s.mission_id = sqlc.arg(mission_id) AND s.topic = sqlc.arg(topic)
  AND NOT (s.endpoint_id = sqlc.arg(endpoint_id) AND s.thread_id = sqlc.arg(thread_id))
)
INSERT INTO agent_mission_posts (mission_id, seq, topic, app, endpoint_id, thread_id, call_id, body, artifacts, created_at)
SELECT sqlc.arg(mission_id), seq.posts, sqlc.arg(topic), coalesce((SELECT a.slug FROM apps a WHERE a.id = sqlc.arg(app_id)::uuid), ''), sqlc.arg(endpoint_id), sqlc.arg(thread_id),
 sqlc.arg(call_id), sqlc.arg(body), sqlc.arg(artifacts)::text[], sqlc.arg(at) FROM seq
RETURNING *;

-- name: AgentMissionPosts :many
-- topics, when set, limits an outside member to the topics shared with it.
SELECT * FROM agent_mission_posts WHERE mission_id = sqlc.arg(mission_id)
 AND (sqlc.arg(topic)::text = '' OR topic = sqlc.arg(topic)) AND seq > sqlc.arg(after_seq)
 AND (sqlc.narg(topics)::text[] IS NULL OR topic = ANY(sqlc.narg(topics)::text[]))
 ORDER BY seq LIMIT sqlc.arg(max_rows)::integer;

-- name: AgentMissionTopics :many
SELECT * FROM agent_mission_topics WHERE mission_id = $1 ORDER BY name;

-- name: UpsertAgentMissionSubscription :one
-- Subscribing again replaces the call the wake-ups answer and the grant
-- that delivers them; the read position is kept.
INSERT INTO agent_mission_subscriptions (mission_id, topic, endpoint_id, thread_id, account_id, issuer_org, issuer_account,
 issuer_revision, issued_at, tool_call_id, notified_seq, due_seq, created_at)
VALUES (sqlc.arg(mission_id), sqlc.arg(topic), sqlc.arg(endpoint_id), sqlc.arg(thread_id), sqlc.arg(account_id), sqlc.arg(issuer_org),
 sqlc.arg(issuer_account), sqlc.arg(issuer_revision), sqlc.arg(issued_at), sqlc.arg(tool_call_id), sqlc.arg(last_seq), sqlc.arg(last_seq), sqlc.arg(at))
ON CONFLICT (mission_id, topic, endpoint_id, thread_id) DO UPDATE SET issuer_org = excluded.issuer_org,
 issuer_account = excluded.issuer_account, issuer_revision = excluded.issuer_revision, issued_at = excluded.issued_at,
 tool_call_id = excluded.tool_call_id
RETURNING *;

-- name: ClaimAgentMissionWakeups :many
-- Lease due wake-ups of open missions. A closed mission's are dropped.
WITH closed AS (
 UPDATE agent_mission_subscriptions s SET next_attempt_at = NULL FROM agent_missions m
  WHERE m.id = s.mission_id AND s.next_attempt_at IS NOT NULL AND m.state <> 'open'
), due AS (
 SELECT s.mission_id, s.topic, s.endpoint_id, s.thread_id FROM agent_mission_subscriptions s
  JOIN agent_missions m ON m.id = s.mission_id AND m.state = 'open'
  WHERE s.next_attempt_at <= sqlc.arg(as_of)::timestamptz
  ORDER BY s.next_attempt_at LIMIT sqlc.arg(max_rows)::integer FOR UPDATE OF s SKIP LOCKED
)
UPDATE agent_mission_subscriptions s SET next_attempt_at = sqlc.arg(as_of)::timestamptz + interval '30 seconds'
 FROM due d WHERE s.mission_id = d.mission_id AND s.topic = d.topic AND s.endpoint_id = d.endpoint_id AND s.thread_id = d.thread_id
 RETURNING s.*;

-- name: MarkAgentMissionWakeup :exec
-- A post that arrived during delivery keeps the wake-up due.
UPDATE agent_mission_subscriptions SET notified_seq = sqlc.arg(seq),
 next_attempt_at = CASE WHEN due_seq > sqlc.arg(seq) THEN sqlc.arg(as_of)::timestamptz END
 WHERE mission_id = sqlc.arg(mission_id) AND topic = sqlc.arg(topic) AND endpoint_id = sqlc.arg(endpoint_id)
 AND thread_id = sqlc.arg(thread_id) AND notified_seq <= sqlc.arg(seq);

-- name: DeleteAgentMissionSubscription :exec
DELETE FROM agent_mission_subscriptions WHERE mission_id = $1 AND topic = $2 AND endpoint_id = $3 AND thread_id = $4;

-- name: InsertAgentListing :one
-- ADR-20261218143724 §3.1. The app must be the receiving account's.
INSERT INTO agent_listings (account_id, app_id, skills, public, accounts, max_concurrent, manual_accept, created_by,
 oauth_issuer, oauth_audience, oauth_jwks_url, mission_budget_cents)
SELECT a.account_id, a.id, sqlc.arg(skills)::text[], sqlc.arg(public), sqlc.arg(accounts)::uuid[], sqlc.arg(max_concurrent),
 sqlc.arg(manual_accept), sqlc.narg(created_by), sqlc.arg(oauth_issuer), sqlc.arg(oauth_audience), sqlc.arg(oauth_jwks_url),
 sqlc.arg(mission_budget_cents)
 FROM apps a WHERE a.account_id = sqlc.arg(account_id) AND a.slug = sqlc.arg(app) AND a.status <> 'deleted' AND a.preview_of_slug IS NULL
RETURNING *;

-- name: ListAgentListings :many
SELECT l.*, a.slug AS app FROM agent_listings l JOIN apps a ON a.id = l.app_id
 WHERE l.account_id = $1 ORDER BY l.created_at DESC, l.id DESC LIMIT 200;

-- name: RevokeAgentListing :one
-- Revoking cancels open offers on their next transition (Handoff rechecks).
UPDATE agent_listings SET revoked_at = coalesce(revoked_at, sqlc.arg(at)::timestamptz)
 WHERE id = sqlc.arg(id) AND account_id = sqlc.arg(account_id)
RETURNING *;

-- name: VisibleAgentListing :one
-- A live listing of another account's agent that this account may use.
SELECT l.*, a.slug AS app FROM agent_listings l JOIN apps a ON a.id = l.app_id
 WHERE a.slug = sqlc.arg(agent) AND l.revoked_at IS NULL AND l.account_id <> sqlc.arg(account_id)
 AND (l.public OR sqlc.arg(account_id)::uuid = ANY(l.accounts)) AND a.status <> 'deleted';

-- name: InsertAgentAllowance :one
INSERT INTO agent_allowances (account_id, org_id, listing_id, approval, created_by, monthly_limit_cents)
VALUES (sqlc.arg(account_id), sqlc.arg(org_id), sqlc.arg(listing_id), sqlc.arg(approval), sqlc.narg(created_by), sqlc.arg(monthly_limit_cents))
RETURNING *;

-- name: UpdateAgentAllowance :one
UPDATE agent_allowances SET monthly_limit_cents = coalesce(sqlc.narg(monthly_limit_cents), monthly_limit_cents),
 approval = coalesce(sqlc.narg(approval), approval)
 WHERE id = sqlc.arg(id) AND org_id = sqlc.arg(org_id) AND revoked_at IS NULL
RETURNING *;

-- name: LockAgentAllowance :one
SELECT * FROM agent_allowances WHERE id = $1 FOR UPDATE;

-- name: AgentLiveSkillPrices :many
-- Skill prices from the card of the app's live production release (the
-- same release the directory serves).
SELECT (s->>'id')::text AS skill, coalesce((s->>'price_cents')::bigint, 0)::bigint AS price_cents
 FROM agent_cards c, jsonb_array_elements(c.card->'skills') s
 WHERE c.deployment_id = (SELECT d.id FROM deployments d
   WHERE d.app_id = sqlc.arg(app_id) AND d.deleted_at IS NULL AND d.status = 'live' AND d.traffic_percent > 0
     AND d.scope IN ('', 'default', 'production')
   ORDER BY d.traffic_percent DESC, d.created_at DESC, d.id DESC LIMIT 1);

-- name: AgentAllowanceSpendCents :one
-- Reserved (open priced handoffs) plus charged this UTC month.
SELECT (coalesce((SELECT sum(h.price_cents) FROM agent_handoffs h WHERE h.allowance_id = sqlc.arg(allowance_id)
   AND h.price_cents > 0 AND h.finished_at IS NULL AND h.expires_at > sqlc.arg(as_of)::timestamptz), 0)
 + coalesce((SELECT sum(c.price_cents) FROM agent_task_charges c WHERE c.allowance_id = sqlc.arg(allowance_id)
   AND c.charged_at >= sqlc.arg(month_start)::timestamptz), 0))::bigint AS cents;

-- name: AgentMissionPriceCents :one
-- Prices of handoffs to other accounts that the mission's own threads sent:
-- reserved while open, charged once completed. An outside A2A agent's
-- estimate (slice 5c) stays counted once that agent took the task, from
-- agent_mission_estimates: the handoff itself is deleted a day after it ends. An outside member's own
-- paid handoffs are its account's, not the mission's.
SELECT (coalesce((SELECT sum(h.price_cents) FROM agent_handoffs h
   JOIN agent_mission_threads t ON t.handoff_id = h.id
   JOIN agent_mission_threads s ON s.endpoint_id = h.sender_endpoint AND s.thread_id = h.sender_thread AND NOT s.outside AND h.a2a_consumer_id IS NULL
   WHERE t.mission_id = sqlc.arg(mission_id) AND h.price_cents > 0
     AND h.finished_at IS NULL AND h.expires_at > sqlc.arg(as_of)::timestamptz
     AND NOT (h.a2a_remote_id IS NOT NULL AND h.accepted_at IS NOT NULL)), 0)
 + coalesce((SELECT sum(e.estimate_cents) FROM agent_mission_estimates e WHERE e.mission_id = sqlc.arg(mission_id)), 0)
 + coalesce((SELECT sum(c.price_cents) FROM agent_task_charges c WHERE c.mission_id = sqlc.arg(mission_id)), 0))::bigint AS cents;

-- name: InsertAgentMissionEstimate :exec
-- Keep an accepted outside task's estimate for the mission's life.
INSERT INTO agent_mission_estimates (handoff_id, mission_id, app, estimate_cents)
SELECT h.id, t.mission_id, h.recipient_app, h.price_cents FROM agent_handoffs h
 JOIN agent_mission_threads t ON t.handoff_id = h.id
 JOIN agent_mission_threads s ON s.endpoint_id = h.sender_endpoint AND s.thread_id = h.sender_thread AND NOT s.outside
 WHERE h.id = sqlc.arg(handoff_id) AND h.a2a_remote_id IS NOT NULL AND h.accepted_at IS NOT NULL AND h.price_cents > 0
ON CONFLICT (handoff_id) DO NOTHING;

-- name: AgentMissionPriceLines :many
-- The owner's cost view: one line per receiving app.
SELECT app, sum(cents)::bigint AS cents FROM (
  SELECT h.recipient_app AS app, h.price_cents AS cents FROM agent_handoffs h
   JOIN agent_mission_threads t ON t.handoff_id = h.id
   JOIN agent_mission_threads s ON s.endpoint_id = h.sender_endpoint AND s.thread_id = h.sender_thread AND NOT s.outside AND h.a2a_consumer_id IS NULL
   WHERE t.mission_id = sqlc.arg(mission_id) AND h.price_cents > 0
     AND h.finished_at IS NULL AND h.expires_at > sqlc.arg(as_of)::timestamptz
     AND NOT (h.a2a_remote_id IS NOT NULL AND h.accepted_at IS NOT NULL)
  UNION ALL
  SELECT e.app, e.estimate_cents FROM agent_mission_estimates e WHERE e.mission_id = sqlc.arg(mission_id)
  UNION ALL
  SELECT a.slug, c.price_cents FROM agent_task_charges c JOIN apps a ON a.id = c.app_id WHERE c.mission_id = sqlc.arg(mission_id)
) x GROUP BY app ORDER BY app;

-- name: EnsureAgentCallerConsumer :one
-- The calling organization is an API consumer of the receiving app, so
-- its charges appear on that consumer's statements.
INSERT INTO api_consumers (account_id, app_id, external_ref, name)
SELECT a.account_id, a.id, 'gregale-org:' || o.id::text, left('Gregale organization ' || o.slug, 128)
 FROM apps a, orgs o WHERE a.id = sqlc.arg(app_id) AND o.id = sqlc.arg(org_id)
-- Production consumers (no environment), matching the unique index.
ON CONFLICT (app_id, (COALESCE(environment_id, '00000000-0000-0000-0000-000000000000'::uuid)), external_ref)
 DO UPDATE SET external_ref = EXCLUDED.external_ref
RETURNING id;

-- name: InsertAgentTaskCharge :exec
INSERT INTO agent_task_charges (handoff_id, account_id, app_id, consumer_id, caller_account_id, caller_org_id, allowance_id,
 mission_id, skill, price_cents, charged_at)
-- An A2A task (slice 5a) is the receiving account's record: the caller is
-- its consumer, and a Gregale caller's account when it has one.
SELECT h.id, coalesce(h.recipient_account_id, h.account_id), h.recipient_app_id, sqlc.arg(consumer_id),
 CASE WHEN h.a2a_consumer_id IS NULL THEN h.account_id ELSE h.a2a_caller_account END,
 CASE WHEN h.a2a_consumer_id IS NULL THEN h.org_id END, h.allowance_id,
 (SELECT t.mission_id FROM agent_mission_threads t
   JOIN agent_mission_threads s ON s.endpoint_id = h.sender_endpoint AND s.thread_id = h.sender_thread AND NOT s.outside AND h.a2a_consumer_id IS NULL
    AND s.mission_id = t.mission_id
   WHERE t.handoff_id = h.id),
 h.skill, h.price_cents, h.finished_at
 FROM agent_handoffs h WHERE h.id = sqlc.arg(handoff_id) AND h.state = 'completed' AND h.price_cents > 0
ON CONFLICT (handoff_id) DO NOTHING;

-- name: ListAgentAllowances :many
SELECT w.*, a.slug AS app FROM agent_allowances w JOIN agent_listings l ON l.id = w.listing_id JOIN apps a ON a.id = l.app_id
 WHERE w.org_id = $1 ORDER BY w.created_at DESC, w.id DESC LIMIT 200;

-- name: RevokeAgentAllowance :one
UPDATE agent_allowances SET revoked_at = coalesce(revoked_at, sqlc.arg(at)::timestamptz)
 WHERE id = sqlc.arg(id) AND org_id = sqlc.arg(org_id)
RETURNING *;

-- name: AgentCrossAccountRoute :one
-- A handoff to another account's agent needs a live listing visible to
-- the calling account and a live allowance of the calling organization.
SELECT s.id AS sender_id, s.slug AS sender_app, s.org_id, a.id AS recipient_id, a.account_id AS recipient_account,
 e.id AS recipient_endpoint, l.id AS listing_id, l.skills, l.max_concurrent, l.manual_accept,
 w.id AS allowance_id, w.approval, w.first_approved_at
 FROM managed_realtime_endpoints origin JOIN apps s ON s.id = origin.app_id AND s.account_id = origin.account_id
 JOIN apps a ON a.slug = sqlc.arg(agent) AND a.account_id <> s.account_id
 JOIN agent_listings l ON l.app_id = a.id AND l.revoked_at IS NULL AND (l.public OR s.account_id = ANY(l.accounts))
 JOIN agent_allowances w ON w.listing_id = l.id AND w.org_id = s.org_id AND w.revoked_at IS NULL
 JOIN managed_realtime_endpoints e ON e.app_id = a.id AND e.account_id = a.account_id
 WHERE origin.id = sqlc.arg(sender_endpoint) AND origin.account_id = sqlc.arg(account_id) AND origin.enabled
 AND e.enabled AND e.slug = 'handoffs'
 AND a.status <> 'deleted' AND s.status <> 'deleted' AND a.preview_of_slug IS NULL AND s.preview_of_slug IS NULL
 AND NOT EXISTS (SELECT 1 FROM scenario_test_action_policies p WHERE p.app_id IN (a.id, s.id))
 AND (sqlc.arg(allow_paused)::boolean OR EXISTS (
    SELECT 1 FROM managed_realtime_consumer_groups g WHERE g.endpoint_id = e.id
    AND g.channel = 'agent-inbox' AND g.ordering_metadata_key = 'thread_id' AND g.paused_at IS NULL AND NOT g.draining));

-- name: CountOpenListingHandoffs :one
SELECT count(*)::integer FROM agent_handoffs
 WHERE listing_id = sqlc.arg(listing_id) AND account_id = sqlc.arg(account_id) AND finished_at IS NULL
 AND expires_at > sqlc.arg(as_of)::timestamptz;

-- name: CancelRevokedAgentHandoff :one
-- The listing or allowance behind an open cross-account handoff is gone.
UPDATE agent_handoffs SET state = 'cancelled', finished_at = sqlc.arg(as_of)::timestamptz, next_attempt_at = sqlc.arg(as_of), holds = '{}'
 WHERE id = sqlc.arg(id) AND finished_at IS NULL AND expires_at > sqlc.arg(as_of)
RETURNING *;

-- name: AgentHandoffHolds :many
-- Offers waiting for a person: the calling organization's ('caller') or
-- the receiving account's ('receiver').
SELECT * FROM agent_handoffs h
 WHERE sqlc.arg(hold)::text = ANY(h.holds) AND h.finished_at IS NULL AND h.expires_at > sqlc.arg(as_of)::timestamptz
 AND ((sqlc.arg(hold) = 'caller' AND h.org_id = sqlc.narg(org_id)::uuid)
   OR (sqlc.arg(hold) = 'receiver' AND NOT 'caller' = ANY(h.holds) AND (h.recipient_account_id = sqlc.narg(recipient_account)::uuid
     OR (h.a2a_consumer_id IS NOT NULL AND h.account_id = sqlc.narg(recipient_account)::uuid))))
 ORDER BY h.created_at, h.id LIMIT 100;

-- name: ReleaseAgentHandoffHold :one
-- Once no hold is left the offer is scheduled for delivery.
UPDATE agent_handoffs h SET holds = array_remove(h.holds, sqlc.arg(hold)::text),
 next_attempt_at = CASE WHEN cardinality(array_remove(h.holds, sqlc.arg(hold)::text)) = 0 THEN sqlc.arg(as_of)::timestamptz END
 WHERE h.id = sqlc.arg(id) AND sqlc.arg(hold) = ANY(h.holds) AND h.finished_at IS NULL AND h.expires_at > sqlc.arg(as_of)
 AND ((sqlc.arg(hold) = 'caller' AND h.org_id = sqlc.narg(org_id)::uuid)
   OR (sqlc.arg(hold) = 'receiver' AND NOT 'caller' = ANY(h.holds) AND (h.recipient_account_id = sqlc.narg(recipient_account)::uuid
     OR (h.a2a_consumer_id IS NOT NULL AND h.account_id = sqlc.narg(recipient_account)::uuid))))
RETURNING *;

-- name: ApproveAgentAllowanceFirst :exec
UPDATE agent_allowances SET first_approved_at = coalesce(first_approved_at, sqlc.arg(at)::timestamptz) WHERE id = $1;

-- name: RefuseAgentHandoffHold :one
-- A person refused a held offer: the caller side cancels, the receiving
-- account declines with a platform reason.
UPDATE agent_handoffs h SET state = sqlc.arg(final_state), result_body = sqlc.narg(result_body), holds = '{}',
 finished_at = sqlc.arg(as_of)::timestamptz, next_attempt_at = sqlc.arg(as_of)
 WHERE h.id = sqlc.arg(id) AND sqlc.arg(hold)::text = ANY(h.holds) AND h.finished_at IS NULL AND h.expires_at > sqlc.arg(as_of)
 AND ((sqlc.arg(hold) = 'caller' AND h.org_id = sqlc.narg(org_id)::uuid)
   OR (sqlc.arg(hold) = 'receiver' AND NOT 'caller' = ANY(h.holds) AND (h.recipient_account_id = sqlc.narg(recipient_account)::uuid
     OR (h.a2a_consumer_id IS NOT NULL AND h.account_id = sqlc.narg(recipient_account)::uuid))))
RETURNING *;

-- name: LockAgentHandoff :one
SELECT * FROM agent_handoffs WHERE id = $1 FOR UPDATE;

-- ADR-20261218143724 slice 3d: files across accounts are copies.

-- name: AgentCrossHandoffForCopy :one
-- An accepted handoff to another account, seen from either side.
SELECT * FROM agent_handoffs WHERE id=sqlc.arg(id) AND recipient_account_id IS NOT NULL
 AND (account_id=sqlc.arg(account_id) OR recipient_account_id=sqlc.arg(account_id))
 AND state='accepted' AND expires_at>now()
FOR UPDATE;

-- name: IsCrossAccountHandoff :one
SELECT EXISTS (SELECT 1 FROM agent_handoffs WHERE id=sqlc.arg(id) AND recipient_account_id IS NOT NULL
 AND (account_id=sqlc.arg(account_id) OR recipient_account_id=sqlc.arg(account_id)));

-- name: InsertAgentArtifactCopy :exec
INSERT INTO agent_artifacts (id,account_id,org_id,app_id,endpoint_id,thread_id,issuer_org,issuer_account,issuer_revision,name,
  expires_at,sweep_after,copy_of,copy_handoff_id,copied_by_account)
VALUES (sqlc.arg(id),sqlc.arg(account_id),sqlc.narg(org_id),sqlc.arg(app_id),sqlc.arg(endpoint_id),sqlc.arg(thread_id),
  sqlc.arg(issuer_org),sqlc.arg(issuer_account),sqlc.arg(issuer_revision),sqlc.arg(name),
  sqlc.arg(expires_at),sqlc.arg(expires_at),sqlc.arg(copy_of),sqlc.arg(copy_handoff_id),sqlc.arg(copied_by_account))
-- A copy that expired before its handoff is renewed and stored again. One
-- the cleanup already took (deleted_at) is not: its bytes may still go.
ON CONFLICT (id) DO UPDATE SET expires_at = EXCLUDED.expires_at, sweep_after = EXCLUDED.sweep_after, copied_at = NULL, copy_receipt = NULL
 WHERE agent_artifacts.deleted_at IS NULL AND agent_artifacts.expires_at <= now() AND agent_artifacts.copy_of = EXCLUDED.copy_of
 AND agent_artifacts.copy_handoff_id = EXCLUDED.copy_handoff_id AND agent_artifacts.copied_by_account = EXCLUDED.copied_by_account;

-- name: AgentArtifactCopyRemoving :one
-- Whether the cleanup is removing this copy; a new one can be made after.
SELECT EXISTS (SELECT 1 FROM agent_artifacts WHERE id = $1 AND copy_of IS NOT NULL AND deleted_at IS NOT NULL);

-- name: AgentArtifactCopy :one
SELECT id,account_id,copy_of,copy_handoff_id,copied_by_account,copied_at,expires_at FROM agent_artifacts
 WHERE id=$1 AND copy_of IS NOT NULL AND deleted_at IS NULL AND expires_at>now();

-- name: FinishAgentArtifactCopy :execrows
UPDATE agent_artifacts SET copied_at=now(), copy_receipt=sqlc.arg(receipt)
 WHERE id=sqlc.arg(id) AND copy_of IS NOT NULL AND copied_at IS NULL AND deleted_at IS NULL AND expires_at>now();

-- name: AgentHandoffCopies :many
-- Ready copies one side of a handoff made for the other.
SELECT copy_of::text AS source_id, id::text AS copy_id FROM agent_artifacts
 WHERE copy_handoff_id=sqlc.arg(handoff_id) AND copied_by_account=sqlc.arg(account_id)
 AND copied_at IS NOT NULL AND deleted_at IS NULL AND expires_at>now();

-- ADR-20261218143724 slice 5a: inbound A2A tasks.

-- name: AgentA2ARoute :one
-- An app takes A2A tasks while it has a live listing and an enabled
-- handoffs inbox that is not paused.
SELECT a.id AS recipient_id, a.account_id AS recipient_account, a.org_id, a.slug AS recipient_app, e.id AS recipient_endpoint,
 l.id AS listing_id, l.skills, l.max_concurrent, l.manual_accept, l.public, l.accounts, l.mission_budget_cents
 FROM apps a JOIN agent_listings l ON l.app_id = a.id AND l.revoked_at IS NULL
 JOIN managed_realtime_endpoints e ON e.app_id = a.id AND e.account_id = a.account_id AND e.enabled AND e.slug = 'handoffs'
 WHERE a.slug = sqlc.arg(app) AND a.status <> 'deleted' AND a.preview_of_slug IS NULL
 AND NOT EXISTS (SELECT 1 FROM scenario_test_action_policies p WHERE p.app_id = a.id)
 AND (sqlc.arg(allow_paused)::boolean OR EXISTS (
    SELECT 1 FROM managed_realtime_consumer_groups g WHERE g.endpoint_id = e.id
    AND g.channel = 'agent-inbox' AND g.ordering_metadata_key = 'thread_id' AND g.paused_at IS NULL AND NOT g.draining));

-- name: EnsureAgentA2AAccountConsumer :one
-- A Gregale account calling over A2A is an API consumer of the app.
INSERT INTO api_consumers (account_id, app_id, external_ref, name)
SELECT a.account_id, a.id, 'gregale-account:' || sqlc.arg(caller_account)::uuid::text, 'Gregale account ' || left(sqlc.arg(caller_account)::uuid::text, 8)
 FROM apps a WHERE a.id = sqlc.arg(app_id)
ON CONFLICT (app_id, (COALESCE(environment_id, '00000000-0000-0000-0000-000000000000'::uuid)), external_ref)
 DO UPDATE SET external_ref = EXCLUDED.external_ref
RETURNING id;

-- name: AgentA2AConsumerActive :one
SELECT EXISTS (SELECT 1 FROM api_consumers c WHERE c.id = sqlc.arg(id) AND c.app_id = sqlc.arg(app_id)
 AND c.status = 'active' AND c.revoked_at IS NULL);

-- name: CountOpenA2ATasks :one
SELECT count(*)::integer FROM agent_handoffs
 WHERE a2a_consumer_id = sqlc.arg(consumer_id) AND listing_id = sqlc.arg(listing_id) AND finished_at IS NULL
 AND expires_at > sqlc.arg(as_of)::timestamptz;

-- name: AgentA2ATask :one
SELECT * FROM agent_handoffs WHERE id = sqlc.arg(id) AND a2a_consumer_id = sqlc.arg(consumer_id)
 AND (finished_at IS NULL OR finished_at > sqlc.arg(cutoff)::timestamptz);

-- name: ListAgentA2ATasks :many
SELECT * FROM agent_handoffs WHERE a2a_consumer_id = sqlc.arg(consumer_id) AND listing_id = ANY(sqlc.arg(listing_ids)::uuid[])
 AND (sqlc.arg(context_id)::text = '' OR a2a_context_id = sqlc.arg(context_id))
 AND (finished_at IS NULL OR finished_at > sqlc.arg(cutoff)::timestamptz)
 AND (sqlc.narg(before_created)::timestamptz IS NULL OR (created_at, id) < (sqlc.narg(before_created)::timestamptz, sqlc.narg(before_id)::uuid))
 ORDER BY created_at DESC, id DESC LIMIT sqlc.arg(page_size);

-- name: AgentA2AListingIDs :many
SELECT l.id FROM agent_listings l JOIN apps a ON a.id = l.app_id WHERE a.slug = sqlc.arg(app);

-- name: CancelAgentA2ATask :one
UPDATE agent_handoffs SET state = 'cancelled', finished_at = sqlc.arg(as_of)::timestamptz, next_attempt_at = sqlc.arg(as_of)
 WHERE id = sqlc.arg(id) AND a2a_consumer_id = sqlc.arg(consumer_id) AND finished_at IS NULL AND expires_at > sqlc.arg(as_of)
RETURNING *;

-- name: InsertAgentA2ATask :one
INSERT INTO agent_handoffs (account_id, org_id, sender_app_id, sender_app, sender_endpoint, sender_thread, sender_call,
 sender_issued_at, recipient_app_id, recipient_app, recipient_endpoint, request_body, created_at, expires_at, next_attempt_at,
 result_schema, listing_id, skill, price_cents, a2a_consumer_id, a2a_caller_account, a2a_context_id, required_artifacts,
 holds, a2a_depth, a2a_ancestors)
VALUES (sqlc.arg(account_id), sqlc.narg(org_id), sqlc.arg(recipient_app_id), 'a2a', sqlc.arg(recipient_endpoint), 'a2a', sqlc.arg(call),
 sqlc.arg(created_at), sqlc.arg(recipient_app_id), sqlc.arg(recipient_app), sqlc.arg(recipient_endpoint), sqlc.arg(request_body),
 sqlc.arg(created_at), sqlc.arg(expires_at),
 -- A held task (slice 5d, manual accept) is delivered once released.
 CASE WHEN cardinality(sqlc.arg(holds)::text[]) = 0 THEN sqlc.arg(created_at)::timestamptz END,
 sqlc.narg(result_schema), sqlc.arg(listing_id), sqlc.arg(skill),
 sqlc.arg(price_cents), sqlc.arg(consumer_id), sqlc.narg(caller_account), sqlc.arg(context_id), sqlc.arg(required_artifacts)::text[],
 sqlc.arg(holds)::text[], sqlc.arg(a2a_depth), sqlc.arg(a2a_ancestors)::uuid[])
RETURNING *;

-- name: AgentA2AAccountConsumer :one
SELECT id FROM api_consumers WHERE app_id = sqlc.arg(app_id) AND environment_id IS NULL
 AND external_ref = 'gregale-account:' || sqlc.arg(caller_account)::uuid::text AND status = 'active' AND revoked_at IS NULL;

-- name: AgentA2ACard :one
-- The live production card of a listed app, for its A2A card.
SELECT live.id AS deployment_id, c.card, l.public, l.accounts, l.skills AS listing_skills, a.account_id, a.id AS app_id,
 l.oauth_issuer, l.oauth_audience, l.oauth_jwks_url
 FROM apps a JOIN agent_listings l ON l.app_id = a.id AND l.revoked_at IS NULL
 JOIN LATERAL (
   SELECT d.id FROM deployments d
    WHERE d.app_id = a.id AND d.deleted_at IS NULL AND d.status = 'live' AND d.traffic_percent > 0
      AND d.scope IN ('', 'default', 'production')
    ORDER BY d.traffic_percent DESC, d.created_at DESC, d.id DESC
    LIMIT 1) live ON true
 JOIN agent_cards c ON c.deployment_id = live.id
 WHERE a.slug = sqlc.arg(app) AND a.status <> 'deleted' AND a.preview_of_slug IS NULL
 AND EXISTS (SELECT 1 FROM managed_realtime_endpoints e
              WHERE e.app_id = a.id AND e.account_id = a.account_id AND e.slug = 'handoffs' AND e.enabled);

-- ADR-20261218143724 slice 5b: input-required on A2A tasks.

-- name: AskAgentA2AInput :one
UPDATE agent_handoffs SET a2a_question = sqlc.arg(question), a2a_turns = a2a_turns + 1
 WHERE id = sqlc.arg(id) AND a2a_consumer_id IS NOT NULL AND state = 'accepted' AND expires_at > sqlc.arg(as_of)::timestamptz
 AND a2a_turns = sqlc.arg(turns) AND a2a_answered = a2a_turns AND a2a_turns < 8
RETURNING *;

-- name: AnswerAgentA2ATask :one
UPDATE agent_handoffs SET a2a_answer = sqlc.arg(answer), a2a_answered = a2a_turns, a2a_answer_message = sqlc.arg(message_id),
 next_attempt_at = sqlc.arg(as_of)::timestamptz
 WHERE id = sqlc.arg(id) AND a2a_consumer_id = sqlc.arg(consumer_id) AND state = 'accepted' AND expires_at > sqlc.arg(as_of)
 AND a2a_turns = sqlc.arg(turns) AND a2a_answered < a2a_turns
RETURNING *;

-- name: AskAgentA2AOutbound :one
-- Slice 5c-2: the outside agent asks the sending thread a question; it is
-- told on its next delivery.
UPDATE agent_handoffs SET a2a_question = sqlc.arg(question), a2a_turns = a2a_turns + 1, a2a_question_key = sqlc.arg(question_key),
 a2a_remote_state = sqlc.arg(remote_state), a2a_poll_at = sqlc.arg(poll_at)::timestamptz, next_attempt_at = sqlc.arg(as_of)::timestamptz
 WHERE id = sqlc.arg(id) AND a2a_remote_id IS NOT NULL AND state = 'accepted' AND expires_at > sqlc.arg(as_of)
 AND a2a_turns = sqlc.arg(turns) AND a2a_answered = a2a_turns AND a2a_delivered = a2a_answered AND a2a_turns < 8
RETURNING *;

-- name: AnswerAgentA2AOutbound :one
-- The sending thread answers; apid sends it to the outside agent on the
-- next delivery.
UPDATE agent_handoffs SET a2a_answer = sqlc.arg(answer), a2a_answered = a2a_turns, next_attempt_at = sqlc.arg(as_of)::timestamptz
 WHERE id = sqlc.arg(id) AND a2a_remote_id IS NOT NULL AND state = 'accepted' AND expires_at > sqlc.arg(as_of)::timestamptz
 AND a2a_turns = sqlc.arg(turns) AND a2a_answered < a2a_turns
RETURNING *;

-- name: MarkAgentA2AAnswerDelivered :exec
UPDATE agent_handoffs SET a2a_delivered = sqlc.arg(turn) WHERE id = sqlc.arg(id) AND a2a_delivered < sqlc.arg(turn) AND a2a_answered >= sqlc.arg(turn);

-- ADR-20261218143724 slice 5b-2: file parts of A2A tasks.

-- name: CountAgentA2AFiles :one
SELECT count(*)::int FROM agent_artifacts WHERE copy_handoff_id = sqlc.arg(handoff_id) AND copy_of IS NULL;

-- name: InsertAgentA2AFile :exec
-- The receiving thread's issuer is pinned at acceptance; the readers view
-- takes it from the task.
INSERT INTO agent_artifacts (id,account_id,org_id,app_id,endpoint_id,thread_id,issuer_org,issuer_account,issuer_revision,name,
  expires_at,sweep_after,copy_handoff_id)
SELECT sqlc.arg(id), h.account_id, h.org_id, h.recipient_app_id, h.recipient_endpoint, 'handoff-' || h.id::text, '', '', 0,
  sqlc.arg(name), sqlc.arg(expires_at), sqlc.arg(expires_at), h.id
FROM agent_handoffs h WHERE h.id = sqlc.arg(handoff_id) AND (h.a2a_consumer_id IS NOT NULL OR h.a2a_remote_id IS NOT NULL)
ON CONFLICT (id) DO NOTHING;

-- name: FinishAgentA2AFile :exec
UPDATE agent_artifacts SET copy_receipt = sqlc.arg(receipt), copied_at = now()
 WHERE id = sqlc.arg(id) AND copy_handoff_id = sqlc.arg(handoff_id) AND copy_of IS NULL AND copied_at IS NULL;

-- name: AgentA2AResultFile :one
SELECT f.account_id, f.name, f.receipt FROM agent_ready_artifacts f
 JOIN agent_handoffs h ON h.id = sqlc.arg(handoff_id) AND f.account_id = h.account_id AND f.app_id = h.recipient_app_id
 WHERE f.id = sqlc.arg(id);

-- name: ListAgentA2AFiles :many
SELECT id, name, copy_receipt FROM agent_artifacts
 WHERE copy_handoff_id = sqlc.arg(handoff_id) AND copy_of IS NULL AND deleted_at IS NULL ORDER BY created_at, id;

-- ADR-20261218143724 slice 5b-3: A2A push notifications.

-- name: CountAgentA2APushConfigs :one
SELECT count(*)::int FROM agent_a2a_push_configs WHERE handoff_id = sqlc.arg(handoff_id) AND config_id <> sqlc.arg(config_id);

-- name: UpsertAgentA2APushConfig :one
-- Replacing a config redelivers the current state to it.
INSERT INTO agent_a2a_push_configs (handoff_id, config_id, consumer_id, url, token, auth_scheme, credentials, created_at, next_attempt_at)
VALUES (sqlc.arg(handoff_id), sqlc.arg(config_id), sqlc.arg(consumer_id), sqlc.arg(url), sqlc.arg(token), sqlc.arg(auth_scheme),
 sqlc.narg(credentials), sqlc.arg(as_of), sqlc.arg(as_of))
ON CONFLICT (handoff_id, config_id) DO UPDATE SET url = excluded.url, token = excluded.token, auth_scheme = excluded.auth_scheme,
 credentials = excluded.credentials, delivered_key = '', attempts = 0, next_attempt_at = excluded.next_attempt_at, last_status = 0
 WHERE agent_a2a_push_configs.consumer_id = excluded.consumer_id
RETURNING *;

-- name: ListAgentA2APushConfigs :many
SELECT * FROM agent_a2a_push_configs WHERE handoff_id = sqlc.arg(handoff_id) ORDER BY created_at, config_id;

-- name: DeleteAgentA2APushConfig :execrows
DELETE FROM agent_a2a_push_configs WHERE handoff_id = sqlc.arg(handoff_id) AND config_id = sqlc.arg(config_id);

-- name: ClaimAgentA2APushes :many
-- A 60 s lease covers one attempt and its timeout.
UPDATE agent_a2a_push_configs p SET next_attempt_at = sqlc.arg(as_of)::timestamptz + interval '60 seconds'
 WHERE (p.handoff_id, p.config_id) IN (SELECT d.handoff_id, d.config_id FROM agent_a2a_push_configs d
  WHERE d.next_attempt_at <= sqlc.arg(as_of) ORDER BY d.next_attempt_at LIMIT sqlc.arg(batch)::int FOR UPDATE SKIP LOCKED)
RETURNING p.*;

-- name: FinishAgentA2APush :exec
UPDATE agent_a2a_push_configs SET delivered_key = sqlc.arg(delivered_key), attempts = sqlc.arg(attempts),
 next_attempt_at = sqlc.narg(next_attempt_at), last_status = sqlc.arg(last_status)
 WHERE handoff_id = sqlc.arg(handoff_id) AND config_id = sqlc.arg(config_id)
 -- A config replaced since this claim is due for its own delivery.
 AND next_attempt_at = sqlc.arg(lease)::timestamptz;

-- ADR-20261218143724 slice 5a-2: callers signed in with the listing's
-- external OAuth issuer. Each token subject is an API consumer of the app.

-- name: AgentA2AOAuthConsumer :one
SELECT c.id, (c.status = 'active' AND c.revoked_at IS NULL)::boolean AS active FROM api_consumers c
 WHERE c.app_id = sqlc.arg(app_id) AND c.environment_id IS NULL AND c.external_ref = sqlc.arg(external_ref);

-- name: CountAgentA2AOAuthConsumers :one
SELECT count(*)::int FROM api_consumers c
 WHERE c.app_id = sqlc.arg(app_id) AND c.external_ref LIKE 'oauth:%' AND c.created_at > sqlc.arg(since);

-- name: InsertAgentA2AOAuthConsumer :one
INSERT INTO api_consumers (account_id, app_id, external_ref, name)
SELECT a.account_id, a.id, sqlc.arg(external_ref), sqlc.arg(name) FROM apps a WHERE a.id = sqlc.arg(app_id)
ON CONFLICT (app_id, (COALESCE(environment_id, '00000000-0000-0000-0000-000000000000'::uuid)), external_ref)
 DO UPDATE SET external_ref = EXCLUDED.external_ref
RETURNING id, (status = 'active' AND revoked_at IS NULL)::boolean AS active;

-- ADR-20261218143724 slice 5c: outside A2A agents an organization allows,
-- and the outbound tasks its agents send them.

-- name: InsertAgentA2ARemote :one
INSERT INTO agent_a2a_remotes (id, account_id, org_id, name, card_url, endpoint_url, card, card_digest, skills, approval,
 estimate_cents, auth_scheme, auth_header, token_url, client_id, scopes, credential, secret_account, secret_group, secret_key, created_by)
VALUES (sqlc.arg(id), sqlc.arg(account_id), sqlc.arg(org_id), sqlc.arg(name), sqlc.arg(card_url), sqlc.arg(endpoint_url), sqlc.arg(card),
 sqlc.arg(card_digest), sqlc.arg(skills)::text[], sqlc.arg(approval), sqlc.arg(estimate_cents), sqlc.arg(auth_scheme),
 sqlc.arg(auth_header), sqlc.arg(token_url), sqlc.arg(client_id), sqlc.arg(scopes), sqlc.narg(credential), sqlc.narg(secret_account), sqlc.arg(secret_group), sqlc.arg(secret_key), sqlc.narg(created_by))
RETURNING *;

-- name: ListAgentA2ARemotes :many
SELECT * FROM agent_a2a_remotes WHERE org_id = $1 ORDER BY created_at DESC, id DESC LIMIT 200;

-- name: AgentA2ARemote :one
SELECT * FROM agent_a2a_remotes WHERE id = $1;

-- name: OrgAgentA2ARemote :one
SELECT * FROM agent_a2a_remotes WHERE id = sqlc.arg(id) AND org_id = sqlc.arg(org_id) AND revoked_at IS NULL;

-- name: UpdateAgentA2ARemote :one
-- A null argument keeps the column. A new card (card_digest) clears a
-- recorded change: the organization re-approved the outside agent.
UPDATE agent_a2a_remotes SET
 approval = coalesce(sqlc.narg(approval), approval),
 estimate_cents = coalesce(sqlc.narg(estimate_cents), estimate_cents),
 card = coalesce(sqlc.narg(card), card),
 card_digest = coalesce(sqlc.narg(card_digest), card_digest),
 endpoint_url = coalesce(sqlc.narg(endpoint_url), endpoint_url),
 skills = coalesce(sqlc.narg(skills)::text[], skills),
 changed_digest = CASE WHEN sqlc.narg(card_digest)::text IS NULL THEN changed_digest ELSE '' END,
 changed_at = CASE WHEN sqlc.narg(card_digest)::text IS NULL THEN changed_at END,
 auth_scheme = CASE WHEN sqlc.arg(set_auth)::boolean THEN sqlc.arg(auth_scheme) ELSE auth_scheme END,
 auth_header = CASE WHEN sqlc.arg(set_auth) THEN sqlc.arg(auth_header) ELSE auth_header END,
 token_url = CASE WHEN sqlc.arg(set_auth) THEN sqlc.arg(token_url) ELSE token_url END,
 client_id = CASE WHEN sqlc.arg(set_auth) THEN sqlc.arg(client_id) ELSE client_id END,
 scopes = CASE WHEN sqlc.arg(set_auth) THEN sqlc.arg(scopes) ELSE scopes END,
 credential = CASE WHEN sqlc.arg(set_auth) THEN sqlc.narg(credential) ELSE credential END,
 secret_account = CASE WHEN sqlc.arg(set_auth) THEN sqlc.narg(secret_account) ELSE secret_account END,
 secret_group = CASE WHEN sqlc.arg(set_auth) THEN sqlc.arg(secret_group) ELSE secret_group END,
 secret_key = CASE WHEN sqlc.arg(set_auth) THEN sqlc.arg(secret_key) ELSE secret_key END
 WHERE id = sqlc.arg(id) AND org_id = sqlc.arg(org_id) AND revoked_at IS NULL
RETURNING *;

-- name: RevokeAgentA2ARemote :one
UPDATE agent_a2a_remotes SET revoked_at = sqlc.arg(at)::timestamptz
 WHERE id = sqlc.arg(id) AND org_id = sqlc.arg(org_id) AND revoked_at IS NULL
RETURNING *;

-- name: ApproveAgentA2ARemoteFirst :exec
UPDATE agent_a2a_remotes SET first_approved_at = coalesce(first_approved_at, sqlc.arg(at)::timestamptz) WHERE id = $1;

-- name: MarkAgentA2ARemoteChanged :exec
-- The outside agent's card no longer has the pinned digest: new tasks are
-- refused until the organization re-approves it.
UPDATE agent_a2a_remotes SET changed_digest = sqlc.arg(digest), changed_at = coalesce(changed_at, sqlc.arg(at)::timestamptz)
 WHERE id = sqlc.arg(id) AND revoked_at IS NULL AND card_digest <> sqlc.arg(digest);

-- name: AgentA2ARemoteRoute :one
-- The sending thread's app and its organization's live allowance for the
-- outside agent called name.
SELECT s.id AS sender_id, s.slug AS sender_app, s.org_id, origin.id AS sender_endpoint, r.id AS remote_id, r.skills,
 r.approval, r.first_approved_at, r.estimate_cents, r.changed_at
 FROM managed_realtime_endpoints origin JOIN apps s ON s.id = origin.app_id AND s.account_id = origin.account_id
 JOIN agent_a2a_remotes r ON r.org_id = s.org_id AND r.name = sqlc.arg(name) AND r.revoked_at IS NULL
 WHERE origin.id = sqlc.arg(sender_endpoint) AND origin.account_id = sqlc.arg(account_id) AND origin.enabled
 AND s.status <> 'deleted' AND s.preview_of_slug IS NULL
 AND NOT EXISTS (SELECT 1 FROM scenario_test_action_policies p WHERE p.app_id = s.id);

-- name: CountOpenAgentA2AOutbound :one
SELECT count(*)::integer FROM agent_handoffs
 WHERE a2a_remote_id = sqlc.arg(remote_id) AND finished_at IS NULL AND expires_at > sqlc.arg(as_of)::timestamptz;

-- name: AcceptAgentA2AOutbound :one
-- The outside agent took the task: recipient_call is its task id.
UPDATE agent_handoffs SET state = 'accepted', accepted_at = sqlc.arg(as_of)::timestamptz, recipient_call = sqlc.arg(task_id),
 recipient_issued_at = sqlc.arg(as_of), a2a_remote_state = sqlc.arg(remote_state), a2a_poll_at = sqlc.arg(poll_at)::timestamptz,
 next_attempt_at = sqlc.arg(as_of)
 WHERE id = sqlc.arg(id) AND a2a_remote_id IS NOT NULL AND state = 'pending' AND expires_at > sqlc.arg(as_of)
RETURNING *;

-- name: FinishAgentA2AOutbound :one
-- The outside task ended. A task that ends in its first answer is
-- accepted and finished at once.
UPDATE agent_handoffs SET state = sqlc.arg(final_state), result_body = sqlc.narg(result_body),
 finished_at = sqlc.arg(as_of)::timestamptz, next_attempt_at = sqlc.arg(as_of),
 a2a_remote_state = sqlc.arg(remote_state), a2a_poll_at = NULL,
 accepted_at = CASE WHEN recipient_call <> '' THEN accepted_at WHEN sqlc.arg(task_id)::text <> '' THEN sqlc.arg(as_of) END,
 recipient_issued_at = CASE WHEN recipient_call <> '' THEN recipient_issued_at WHEN sqlc.arg(task_id) <> '' THEN sqlc.arg(as_of) END,
 recipient_call = CASE WHEN recipient_call <> '' THEN recipient_call ELSE sqlc.arg(task_id) END
 WHERE id = sqlc.arg(id) AND a2a_remote_id IS NOT NULL AND finished_at IS NULL AND expires_at > sqlc.arg(as_of)
RETURNING *;

-- name: SetAgentA2AOutboundPoll :exec
UPDATE agent_handoffs SET a2a_remote_state = sqlc.arg(remote_state), a2a_poll_at = sqlc.arg(poll_at)::timestamptz
 WHERE id = sqlc.arg(id) AND a2a_remote_id IS NOT NULL AND state = 'accepted';

-- name: RetryAgentA2AOutboundPoll :exec
UPDATE agent_handoffs SET a2a_poll_at = sqlc.arg(retry_at)::timestamptz
 WHERE id = sqlc.arg(id) AND a2a_poll_at = sqlc.arg(lease)::timestamptz;

-- name: ClaimAgentA2AOutboundPolls :many
-- Open outbound tasks due for a status check; the lease keeps other apids
-- off them while one asks.
WITH due AS (
 SELECT h.id FROM agent_handoffs h WHERE h.a2a_poll_at <= sqlc.arg(as_of)::timestamptz AND h.state = 'accepted'
 AND h.a2a_remote_id IS NOT NULL AND h.expires_at > sqlc.arg(as_of)
 ORDER BY h.a2a_poll_at, h.id LIMIT sqlc.arg(max_rows)::integer FOR UPDATE SKIP LOCKED
)
UPDATE agent_handoffs SET a2a_poll_at = sqlc.arg(lease_until)::timestamptz
 WHERE id IN (SELECT due.id FROM due)
RETURNING *;

-- name: CountAgentA2ARemotes :one
SELECT count(*)::integer FROM agent_a2a_remotes WHERE org_id = $1 AND revoked_at IS NULL;

-- ADR-20261218143724 slice 1d: calls waiting for a mission budget decision.

-- name: ParkAgentMissionCall :one
-- Park a call (again) on the budget its refusal saw, up to max_parked per
-- mission. A retried call replaces its own row.
INSERT INTO agent_mission_parked_calls (mission_id, account_id, endpoint_id, thread_id, call_id, operation, invocation,
 park_budget_cents, budget_full, parked_at)
SELECT m.id, m.account_id, sqlc.arg(endpoint_id), sqlc.arg(thread_id), sqlc.arg(call_id), sqlc.arg(operation),
 sqlc.arg(invocation), sqlc.arg(park_budget_cents), sqlc.arg(budget_full), sqlc.arg(parked_at)
 FROM agent_missions m WHERE m.id = sqlc.arg(mission_id) AND m.state = 'open'
 AND (SELECT count(*) FROM agent_mission_parked_calls p WHERE p.mission_id = m.id
      AND NOT (p.endpoint_id = sqlc.arg(endpoint_id) AND p.thread_id = sqlc.arg(thread_id) AND p.call_id = sqlc.arg(call_id))) < sqlc.arg(max_parked)::integer
ON CONFLICT (endpoint_id, thread_id, call_id) DO UPDATE SET mission_id = EXCLUDED.mission_id, invocation = EXCLUDED.invocation,
 operation = EXCLUDED.operation, park_budget_cents = EXCLUDED.park_budget_cents, budget_full = EXCLUDED.budget_full, parked_at = EXCLUDED.parked_at,
 lease_until = NULL, lease_token = NULL, attempts = 0
RETURNING id;

-- name: ClaimAgentMissionParkedCalls :many
-- Calls whose mission's budget was raised since they parked, that parked on
-- a full budget which has room again, or whose mission ended, leased for one
-- resume attempt. A price that did not fit waits for a raise, so it does not
-- spin.
UPDATE agent_mission_parked_calls p SET lease_until = sqlc.arg(lease_until)::timestamptz, lease_token = gen_random_uuid(), attempts = p.attempts + 1
 WHERE p.id IN (SELECT c.id FROM agent_mission_parked_calls c JOIN agent_missions m ON m.id = c.mission_id
   WHERE (c.lease_until IS NULL OR c.lease_until < sqlc.arg(as_of)::timestamptz)
   AND (m.state <> 'open' OR m.deadline_at <= sqlc.arg(as_of) OR m.budget_cents > c.park_budget_cents
    OR c.budget_full AND m.budget_reached_at IS NULL)
   ORDER BY c.parked_at LIMIT sqlc.arg(max_rows)::integer FOR UPDATE OF c SKIP LOCKED)
RETURNING p.*;

-- name: DeleteAgentMissionParkedCall :exec
DELETE FROM agent_mission_parked_calls WHERE id = sqlc.arg(id) AND lease_token = sqlc.arg(lease_token);

-- name: CountAgentMissionParkedCalls :one
SELECT count(*)::integer FROM agent_mission_parked_calls WHERE mission_id = $1;

-- name: QueueAgentMissionBudgetNotices :exec
-- Open missions whose budget is reached, or that hold a call waiting on
-- their current budget, get one notice per budget.
INSERT INTO agent_mission_budget_notices (mission_id, budget_cents, account_id, org_id, title, review_url, available_at, created_at)
SELECT m.id, m.budget_cents, m.account_id, m.org_id, m.title, sqlc.arg(review_base)::text || m.id::text,
 sqlc.arg(as_of)::timestamptz, sqlc.arg(as_of)
 FROM agent_missions m
 WHERE m.state = 'open' AND m.deadline_at > sqlc.arg(as_of)
 AND (m.budget_reached_at IS NOT NULL OR EXISTS (SELECT 1 FROM agent_mission_parked_calls p
   WHERE p.mission_id = m.id AND p.park_budget_cents = m.budget_cents))
ON CONFLICT (mission_id, budget_cents) DO NOTHING;

-- name: ClaimAgentMissionBudgetNotices :many
-- Due notices, leased; each carries whether its mission still waits on
-- that budget and how many calls wait.
WITH due AS (
  SELECT n.mission_id, n.budget_cents FROM agent_mission_budget_notices n
   WHERE n.state = 'pending' AND n.available_at <= sqlc.arg(as_of)::timestamptz
   AND (n.lease_until IS NULL OR n.lease_until < sqlc.arg(as_of))
   ORDER BY n.available_at LIMIT sqlc.arg(max_rows)::integer FOR UPDATE SKIP LOCKED)
UPDATE agent_mission_budget_notices n SET lease_until = sqlc.arg(lease_until)::timestamptz
 FROM due WHERE n.mission_id = due.mission_id AND n.budget_cents = due.budget_cents
RETURNING n.mission_id, n.budget_cents, n.account_id, n.org_id, n.title, n.review_url, n.attempts,
 (n.channels_notified_at IS NOT NULL)::boolean AS channels_notified,
 (SELECT m.state = 'open' AND m.deadline_at > sqlc.arg(as_of) AND m.budget_cents = n.budget_cents FROM agent_missions m WHERE m.id = n.mission_id)::boolean AS waiting,
 (SELECT m.spent_millicents FROM agent_missions m WHERE m.id = n.mission_id)::bigint AS spent_millicents,
 (SELECT count(*) FROM agent_mission_parked_calls p WHERE p.mission_id = n.mission_id)::integer AS waiting_calls;

-- name: MarkAgentMissionBudgetNoticeChannels :exec
UPDATE agent_mission_budget_notices SET channels_notified_at = sqlc.arg(at)::timestamptz
 WHERE mission_id = sqlc.arg(mission_id) AND budget_cents = sqlc.arg(budget_cents);

-- name: FinishAgentMissionBudgetNotice :exec
UPDATE agent_mission_budget_notices SET state = sqlc.arg(state), finished_at = sqlc.arg(at)::timestamptz, lease_until = NULL,
 last_error = sqlc.narg(last_error)
 WHERE mission_id = sqlc.arg(mission_id) AND budget_cents = sqlc.arg(budget_cents) AND state = 'pending';

-- name: RetryAgentMissionBudgetNotice :exec
UPDATE agent_mission_budget_notices SET attempts = attempts + 1, available_at = sqlc.arg(available_at)::timestamptz, lease_until = NULL,
 last_error = sqlc.arg(last_error),
 state = CASE WHEN attempts + 1 >= sqlc.arg(max_attempts)::integer THEN 'failed' ELSE state END,
 finished_at = CASE WHEN attempts + 1 >= sqlc.arg(max_attempts)::integer THEN sqlc.arg(available_at) END
 WHERE mission_id = sqlc.arg(mission_id) AND budget_cents = sqlc.arg(budget_cents) AND state = 'pending';

-- name: AgentMissionOwner :one
-- Slice 1d: the account and organization a mission belongs to, for the
-- budget review page, which authorizes the signed-in person against them.
SELECT account_id, org_id FROM agent_missions WHERE id = $1;

-- name: OpenSandboxByLabel :one
-- ADR-20261218233807 amendment 9: the open session a suite trial started,
-- found by the label it was started with, so a worker that stopped before
-- recording the session's ID adopts it instead of starting a second one.
SELECT id::text FROM sandbox_sessions
WHERE account_id = sqlc.arg(account_id)::text::uuid AND closed_at IS NULL AND labels ->> sqlc.arg(label_key)::text = sqlc.arg(label_value)::text
ORDER BY created_at DESC
LIMIT 1;

-- name: LockSandboxTool :one
-- ADR-20261218142233 §2: the account's live tool of that name, locked so a
-- new version takes the next number alone.
SELECT t.id::text AS id FROM sandbox_tools t
 WHERE t.account_id=sqlc.arg(account_id)::text::uuid AND t.name=sqlc.arg(name)::text AND t.deleted_at IS NULL
 FOR UPDATE OF t;

-- name: CountSandboxTools :one
-- An account's live tools (SandboxToolsMax).
SELECT count(*)::bigint FROM sandbox_tools WHERE account_id=sqlc.arg(account_id)::text::uuid AND deleted_at IS NULL;

-- name: InsertSandboxTool :one
INSERT INTO sandbox_tools (account_id, name) VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(name)::text)
RETURNING id::text AS id;

-- name: SandboxToolVersionCounts :one
-- A tool's live versions (SandboxToolVersionsMax), whether one still
-- publishes, and the next number.
SELECT count(*) FILTER (WHERE v.deleted_at IS NULL AND v.state <> 'failed')::bigint AS live,
  count(*) FILTER (WHERE v.state='publishing')::bigint AS publishing,
  (coalesce(max(v.n), 0) + 1)::integer AS next_n
 FROM sandbox_tool_versions v WHERE v.tool_id=sqlc.arg(tool_id)::text::uuid;

-- name: InsertSandboxToolVersion :one
INSERT INTO sandbox_tool_versions (id, tool_id, account_id, n, source_session_id, command, description, input_schema,
  output_schema, examples, timeout_sec, progress, price_millicents)
VALUES (sqlc.arg(id)::text::uuid, sqlc.arg(tool_id)::text::uuid, sqlc.arg(account_id)::text::uuid, sqlc.arg(n)::integer,
  sqlc.arg(source_session_id)::text::uuid, sqlc.arg(command)::text[], sqlc.arg(description)::text,
  sqlc.arg(input_schema)::jsonb, sqlc.narg(output_schema)::jsonb, sqlc.arg(examples)::jsonb, sqlc.arg(timeout_sec)::integer,
  sqlc.arg(progress)::jsonb, sqlc.arg(price_millicents)::bigint)
RETURNING id::text AS id;

-- name: ListSandboxTools :many
-- An account's live tools, newest first; name narrows to one. latest_n is
-- the newest ready version, 0 for none.
SELECT t.id::text AS id, t.name, t.created_at, coalesce(t.spend_cap_millicents, 0)::bigint AS spend_cap_millicents,
  coalesce((SELECT max(v.n) FROM sandbox_tool_versions v WHERE v.tool_id=t.id AND v.state='ready'
    AND v.deleted_at IS NULL), 0)::integer AS latest_n
 FROM sandbox_tools t
 WHERE t.account_id=sqlc.arg(account_id)::text::uuid AND t.deleted_at IS NULL
   AND (sqlc.arg(name)::text = '' OR t.name=sqlc.arg(name)::text)
 ORDER BY t.created_at DESC, t.id DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: ListSandboxToolVersions :many
-- A tool's versions, newest first; n narrows to one (0: all).
SELECT v.id::text AS id, v.tool_id::text AS tool_id, v.account_id::text AS account_id, v.n, v.state, v.step,
  v.source_session_id::text AS source_session_id, v.command, v.description, v.input_schema, v.output_schema,
  v.examples, v.timeout_sec, v.progress, coalesce(v.error_code, '')::text AS error_code,
  coalesce(v.error_message, '')::text AS error_message, v.created_at, v.ready_at, v.price_millicents
 FROM sandbox_tool_versions v
 WHERE v.tool_id=sqlc.arg(tool_id)::text::uuid AND v.deleted_at IS NULL
   AND (sqlc.arg(n)::integer = 0 OR v.n=sqlc.arg(n)::integer)
 ORDER BY v.n DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: SetSandboxToolVersionPrice :one
-- A version's price for later calls; a call keeps the price it was made at.
UPDATE sandbox_tool_versions SET price_millicents=sqlc.arg(price_millicents)::bigint, updated_at=now()
 WHERE tool_id=sqlc.arg(tool_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid
   AND n=sqlc.arg(n)::integer AND deleted_at IS NULL
RETURNING id::text AS id;

-- name: DeleteSandboxTool :one
-- A deleted tool frees its name. Its versions are deleted with it; the
-- worker's cleanup step deletes their checkpoints and closes their
-- sessions.
WITH t AS (
  UPDATE sandbox_tools SET deleted_at=now(), updated_at=now()
   WHERE account_id=sqlc.arg(account_id)::text::uuid AND name=sqlc.arg(name)::text AND deleted_at IS NULL
  RETURNING id
), v AS (
  UPDATE sandbox_tool_versions sv SET deleted_at=now(), updated_at=now(), next_at=now(),
    step=CASE WHEN sv.step='done' AND sv.state='ready' THEN 'cleanup' ELSE sv.step END
   FROM t WHERE sv.tool_id=t.id AND sv.deleted_at IS NULL
  RETURNING sv.id
)
SELECT t.id::text AS id, (SELECT count(*) FROM v)::bigint AS versions FROM t;

-- name: DeleteSandboxToolVersion :one
-- One version goes, as with DeleteSandboxTool, freeing its place under
-- SandboxToolVersionsMax; the tool and its other versions stay.
UPDATE sandbox_tool_versions sv SET deleted_at=now(), updated_at=now(), next_at=now(),
  step=CASE WHEN sv.step='done' AND sv.state='ready' THEN 'cleanup' ELSE sv.step END
 FROM sandbox_tools t
 WHERE t.id=sv.tool_id AND t.account_id=sqlc.arg(account_id)::text::uuid AND t.name=sqlc.arg(name)::text
   AND t.deleted_at IS NULL AND sv.n=sqlc.arg(n)::integer AND sv.deleted_at IS NULL
RETURNING sv.id::text AS id;

-- name: ClaimSandboxToolVersion :one
-- The publish worker leases one version whose pipeline has a step due.
UPDATE sandbox_tool_versions AS v
SET lease_token=sqlc.arg(token)::text, lease_until=now() + make_interval(secs => sqlc.arg(lease_seconds)::int)
FROM (
  SELECT id FROM sandbox_tool_versions
   WHERE step <> 'done' AND next_at <= now() AND (lease_until IS NULL OR lease_until <= now())
   ORDER BY next_at, id
   LIMIT 1 FOR UPDATE SKIP LOCKED
) AS work
WHERE v.id=work.id
RETURNING v.id::text AS id, v.tool_id::text AS tool_id, v.account_id::text AS account_id, v.n, v.state, v.step,
  v.source_session_id::text AS source_session_id, v.command, v.description, v.input_schema, v.output_schema,
  v.examples, v.timeout_sec, v.progress, coalesce(v.error_code, '')::text AS error_code,
  coalesce(v.error_message, '')::text AS error_message, v.created_at, v.ready_at, (v.deleted_at IS NOT NULL)::boolean AS deleted,
  (SELECT t.name FROM sandbox_tools t WHERE t.id=v.tool_id)::text AS tool_name;

-- name: SaveSandboxToolVersion :execrows
-- The worker records a step under its lease and releases it until next_at.
UPDATE sandbox_tool_versions
SET state=sqlc.arg(new_state)::text, step=sqlc.arg(new_step)::text, progress=sqlc.arg(new_progress)::jsonb,
  error_code=NULLIF(sqlc.arg(error_code)::text, ''), error_message=NULLIF(sqlc.arg(error_message)::text, ''),
  ready_at=CASE WHEN sqlc.arg(new_state)::text='ready' THEN coalesce(ready_at, now()) ELSE ready_at END,
  next_at=now() + make_interval(secs => sqlc.arg(delay_seconds)::float8),
  lease_token=CASE WHEN sqlc.arg(release)::boolean THEN NULL ELSE lease_token END,
  lease_until=CASE WHEN sqlc.arg(release)::boolean THEN NULL ELSE lease_until END, updated_at=now()
WHERE id=sqlc.arg(version_id)::text::uuid AND lease_token=sqlc.arg(token)::text AND lease_until > now();

-- name: SetSandboxToolVersionProgress :execrows
-- Publish records the version's source checkpoint once both rows exist.
UPDATE sandbox_tool_versions SET progress=sqlc.arg(progress)::jsonb, updated_at=now()
 WHERE id=sqlc.arg(version_id)::text::uuid;

-- name: CountActiveSandboxToolCalls :one
-- A call's create counts the account's queued and running calls, and those
-- of grantees among them, under its agent lock (SandboxToolCallsActiveMax,
-- SandboxToolGrantCallsActiveMax).
SELECT count(*)::bigint AS total, (count(*) FILTER (WHERE grant_id IS NOT NULL))::bigint AS granted FROM sandbox_tool_calls
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND state IN ('queued','running');

-- name: SandboxToolCallIDByKey :one
-- A create that repeats an Idempotency-Key answers with the call it made.
SELECT id::text AS id FROM sandbox_tool_calls
 WHERE caller_account_id=sqlc.arg(caller_account_id)::text::uuid AND idempotency_key=sqlc.arg(idempotency_key)::text;

-- name: InsertSandboxToolCall :one
-- A call of a ready, live version; no row when the version is no longer
-- either.
INSERT INTO sandbox_tool_calls (account_id, tool_id, version_id, caller_account_id, grant_id, idempotency_key, input,
  price_millicents, reserved_mb_ms)
SELECT v.account_id, v.tool_id, v.id, sqlc.arg(caller_account_id)::text::uuid, NULLIF(sqlc.arg(grant_id)::text, '')::uuid,
  NULLIF(sqlc.arg(idempotency_key)::text, ''), sqlc.arg(input)::jsonb, sqlc.arg(price_millicents)::bigint,
  sqlc.arg(reserved_mb_ms)::bigint
  FROM sandbox_tool_versions v
 WHERE v.id=sqlc.arg(version_id)::text::uuid AND v.account_id=sqlc.arg(account_id)::text::uuid
   AND v.state='ready' AND v.deleted_at IS NULL
RETURNING id::text AS id;

-- name: GetSandboxToolCall :one
-- A call the account made, or one made of its tool (it runs and pays for
-- those), with its tool's name and version number.
SELECT c.id::text AS id, c.account_id::text AS account_id, c.tool_id::text AS tool_id, c.version_id::text AS version_id,
  c.caller_account_id::text AS caller_account_id, coalesce(c.grant_id::text, '')::text AS grant_id,
  t.name::text AS tool_name, v.n, c.state, c.input, c.progress, c.output, c.files, c.exit_code,
  coalesce(c.stderr_tail, '')::text AS stderr_tail, coalesce(c.error_code, '')::text AS error_code,
  coalesce(c.error_message, '')::text AS error_message, coalesce(c.idempotency_key, '')::text AS idempotency_key,
  c.created_at, c.started_at, c.finished_at, c.price_millicents
  FROM sandbox_tool_calls c
  JOIN sandbox_tools t ON t.id=c.tool_id
  JOIN sandbox_tool_versions v ON v.id=c.version_id
 WHERE (c.account_id=sqlc.arg(account_id)::text::uuid OR c.caller_account_id=sqlc.arg(account_id)::text::uuid)
   AND c.id=sqlc.arg(id)::text::uuid;

-- name: ListSandboxToolCalls :many
-- The owner's history of one tool's calls, newest first, by who made them:
-- the grantee as the owner named it, or the owner itself (no grant).
-- before_id is the last call of the page before.
SELECT c.id::text AS id, v.n, c.state, coalesce(g.grantee_kind, '')::text AS grantee_kind,
  coalesce(g.grantee_label, '')::text AS grantee_label, c.exit_code, coalesce(c.error_code, '')::text AS error_code,
  coalesce(c.error_message, '')::text AS error_message, c.created_at, c.started_at, c.finished_at, c.price_millicents
  FROM sandbox_tool_calls c
  JOIN sandbox_tool_versions v ON v.id=c.version_id
  LEFT JOIN sandbox_tool_grants g ON g.id=c.grant_id
 WHERE c.tool_id=sqlc.arg(tool_id)::text::uuid AND c.account_id=sqlc.arg(account_id)::text::uuid
   AND (sqlc.arg(state)::text='' OR c.state=sqlc.arg(state)::text)
   AND (sqlc.arg(caller)::text='' OR g.grantee_label=sqlc.arg(caller)::text)
   AND (NOT sqlc.arg(own)::boolean OR c.grant_id IS NULL)
   AND (sqlc.arg(before_id)::text='' OR (c.created_at, c.id) < (
     SELECT b.created_at, b.id FROM sandbox_tool_calls b
      WHERE b.id=NULLIF(sqlc.arg(before_id)::text, '')::uuid AND b.tool_id=c.tool_id))
 ORDER BY c.created_at DESC, c.id DESC
 LIMIT sqlc.arg(max_rows)::int;

-- name: SandboxToolCallTotals :one
-- What ListSandboxToolCalls covers in every state, added up. charged is
-- what grantees owe: only succeeded calls cost their price.
SELECT count(*)::bigint AS calls, (count(*) FILTER (WHERE c.state='succeeded'))::bigint AS succeeded,
  (count(*) FILTER (WHERE c.state='failed'))::bigint AS failed,
  (count(*) FILTER (WHERE c.state IN ('queued','running')))::bigint AS active,
  coalesce(sum(c.price_millicents) FILTER (WHERE c.state='succeeded'), 0)::bigint AS charged_millicents,
  coalesce(avg(extract(epoch FROM c.finished_at - c.started_at) * 1000) FILTER (WHERE c.state='succeeded'), 0)::bigint AS average_ms
  FROM sandbox_tool_calls c
  LEFT JOIN sandbox_tool_grants g ON g.id=c.grant_id
 WHERE c.tool_id=sqlc.arg(tool_id)::text::uuid AND c.account_id=sqlc.arg(account_id)::text::uuid
   AND (sqlc.arg(caller)::text='' OR g.grantee_label=sqlc.arg(caller)::text)
   AND (NOT sqlc.arg(own)::boolean OR c.grant_id IS NULL);

-- name: SandboxDiskOnlyBooted :one
-- The publish worker checkpoints a clean session only once an agentd that
-- checks disk-only starts saw it boot its disk only (ADR-20261218142233 §5).
SELECT checkpoint_disk_only_booted FROM sandbox_sessions
 WHERE id=sqlc.arg(session_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid;

-- name: RenewSandboxToolCallLease :execrows
-- The call worker keeps its lease while a call's files are archived, which
-- may outlast one step's lease.
UPDATE sandbox_tool_calls SET lease_until=now() + make_interval(secs => sqlc.arg(lease_seconds)::int)
 WHERE id=sqlc.arg(call_id)::text::uuid AND lease_token=sqlc.arg(token)::text AND lease_until > now()
   AND state IN ('queued','running');

-- name: ClaimSandboxToolCall :one
-- The call worker leases one queued or running call with a step due, with
-- what its version runs.
UPDATE sandbox_tool_calls AS c
SET lease_token=sqlc.arg(token)::text, lease_until=now() + make_interval(secs => sqlc.arg(lease_seconds)::int)
FROM (
  SELECT id FROM sandbox_tool_calls
   WHERE state IN ('queued','running') AND next_at <= now() AND (lease_until IS NULL OR lease_until <= now())
   ORDER BY next_at, id
   LIMIT 1 FOR UPDATE SKIP LOCKED
) AS work, sandbox_tool_versions AS v, sandbox_tools AS t
WHERE c.id=work.id AND v.id=c.version_id AND t.id=c.tool_id
RETURNING c.id::text AS id, c.account_id::text AS account_id, c.tool_id::text AS tool_id, c.version_id::text AS version_id,
  t.name::text AS tool_name, v.n, c.state, c.input, c.progress, c.created_at, c.started_at,
  v.command, v.timeout_sec, v.output_schema, coalesce(v.progress->>'ready_checkpoint_id', '')::text AS ready_checkpoint_id,
  (v.deleted_at IS NOT NULL OR t.deleted_at IS NOT NULL)::boolean AS deleted;

-- name: SaveSandboxToolCall :execrows
-- The worker records a call's step under its lease; a final state stamps
-- finished_at. session_id outlives the progress the run clears.
UPDATE sandbox_tool_calls
SET state=sqlc.arg(new_state)::text, progress=sqlc.arg(new_progress)::jsonb,
  session_id=coalesce(session_id, NULLIF(sqlc.arg(new_progress)::jsonb->>'session_id', '')::uuid), output=sqlc.narg(output)::jsonb,
  files=sqlc.narg(files)::jsonb,
  exit_code=sqlc.narg(exit_code)::int, stderr_tail=NULLIF(sqlc.arg(stderr_tail)::text, ''),
  error_code=NULLIF(sqlc.arg(error_code)::text, ''), error_message=NULLIF(sqlc.arg(error_message)::text, ''),
  started_at=CASE WHEN sqlc.arg(new_state)::text <> 'queued' THEN coalesce(started_at, now()) ELSE started_at END,
  finished_at=CASE WHEN sqlc.arg(new_state)::text IN ('succeeded','failed') THEN coalesce(finished_at, now()) ELSE NULL END,
  next_at=now() + make_interval(secs => sqlc.arg(delay_seconds)::float8),
  lease_token=CASE WHEN sqlc.arg(release)::boolean THEN NULL ELSE lease_token END,
  lease_until=CASE WHEN sqlc.arg(release)::boolean THEN NULL ELSE lease_until END, updated_at=now()
WHERE id=sqlc.arg(call_id)::text::uuid AND lease_token=sqlc.arg(token)::text AND lease_until > now();

-- name: PruneSandboxToolCalls :execrows
-- Finished calls past their retention are deleted in bounded batches.
DELETE FROM sandbox_tool_calls
 WHERE id IN (SELECT id FROM sandbox_tool_calls
               WHERE finished_at < now() - make_interval(days => sqlc.arg(retention_days)::int)
               ORDER BY finished_at LIMIT 500);

-- name: CountSandboxToolGrantCalls :one
-- A grantee's call counts the grant's calls of the last day against its
-- calls_per_day, under the owner's agent lock.
SELECT count(*) FROM sandbox_tool_calls
 WHERE grant_id=sqlc.arg(grant_id)::text::uuid AND created_at > now() - interval '1 day';

-- name: CountSandboxToolGrants :one
-- A grant counts the tool's live grants (SandboxToolGrantsMax).
SELECT count(*) FROM sandbox_tool_grants WHERE tool_id=sqlc.arg(tool_id)::text::uuid AND revoked_at IS NULL;

-- name: ReplaceSandboxToolGrant :execrows
-- A grant to a grantee that already has one replaces it, and a grant to an
-- account replaces the pending grant to its email (pending_id).
UPDATE sandbox_tool_grants SET revoked_at=now()
 WHERE tool_id=sqlc.arg(tool_id)::text::uuid AND grantee_kind=sqlc.arg(grantee_kind)::text
   AND (grantee_id=sqlc.arg(grantee_id)::text::uuid OR grantee_id=NULLIF(sqlc.arg(pending_id)::text, '')::uuid) AND revoked_at IS NULL;

-- name: BindSandboxToolGrant :execrows
-- A pending grant to an email becomes the grant of the account that proved
-- the email, on its first use (ADR-20261218142233 §7).
UPDATE sandbox_tool_grants SET grantee_id=sqlc.arg(grantee_id)::text::uuid
 WHERE id=sqlc.arg(id)::text::uuid AND grantee_kind='account' AND grantee_id=sqlc.arg(pending_id)::text::uuid
   AND revoked_at IS NULL;

-- name: InsertSandboxToolGrant :one
INSERT INTO sandbox_tool_grants (tool_id, account_id, grantee_kind, grantee_id, grantee_label, min_version, max_version,
  calls_per_day, expires_at, price_millicents)
VALUES (sqlc.arg(tool_id)::text::uuid, sqlc.arg(account_id)::text::uuid, sqlc.arg(grantee_kind)::text,
  sqlc.arg(grantee_id)::text::uuid, sqlc.arg(grantee_label)::text, sqlc.arg(min_version)::int,
  NULLIF(sqlc.arg(max_version)::int, 0), sqlc.arg(calls_per_day)::int, sqlc.arg(expires_at)::timestamptz,
  NULLIF(sqlc.arg(price_millicents)::bigint, -1))
RETURNING id::text AS id;

-- name: ListSandboxToolGrants :many
-- A tool's live grants, newest first.
SELECT g.id::text AS id, g.tool_id::text AS tool_id, g.account_id::text AS account_id, g.grantee_kind,
  g.grantee_id::text AS grantee_id, g.grantee_label, g.min_version, coalesce(g.max_version, 0)::int AS max_version,
  g.calls_per_day, g.expires_at, g.created_at, t.name::text AS tool_name,
  coalesce(g.price_millicents, -1)::bigint AS price_millicents
  FROM sandbox_tool_grants g JOIN sandbox_tools t ON t.id=g.tool_id
 WHERE g.tool_id=sqlc.arg(tool_id)::text::uuid AND g.revoked_at IS NULL
 ORDER BY g.created_at DESC, g.id;

-- name: RevokeSandboxToolGrant :one
UPDATE sandbox_tool_grants SET revoked_at=now()
 WHERE id=sqlc.arg(id)::text::uuid AND tool_id=sqlc.arg(tool_id)::text::uuid
   AND account_id=sqlc.arg(account_id)::text::uuid AND revoked_at IS NULL
RETURNING id::text AS id;

-- name: GrantedSandboxTools :many
-- The live, unexpired grants of other accounts' live tools to any of
-- grantee_ids (an account and the orgs it belongs to).
SELECT g.id::text AS id, g.tool_id::text AS tool_id, g.account_id::text AS account_id, g.grantee_kind,
  g.grantee_id::text AS grantee_id, g.grantee_label, g.min_version, coalesce(g.max_version, 0)::int AS max_version,
  g.calls_per_day, g.expires_at, g.created_at, t.name::text AS tool_name,
  coalesce(g.price_millicents, -1)::bigint AS price_millicents
  FROM sandbox_tool_grants g JOIN sandbox_tools t ON t.id=g.tool_id AND t.deleted_at IS NULL
 WHERE g.grantee_id = ANY(sqlc.arg(grantee_ids)::uuid[]) AND g.revoked_at IS NULL AND g.expires_at > now()
   AND g.account_id <> sqlc.arg(caller_account_id)::text::uuid
 ORDER BY t.name, g.created_at DESC
 LIMIT 500;

-- name: SandboxCheckpointWarmNodes :many
-- The nodes that most recently started sessions other than session_id from
-- the checkpoint within the window, newest first (ADR-20261218142233 §8).
SELECT w.node_id::text AS node_id FROM (
  SELECT s.node_id, max(s.created_at) AS last FROM sandbox_sessions s
   WHERE s.checkpoint_id = sqlc.arg(checkpoint_id)::text::uuid AND s.id <> sqlc.arg(session_id)::text::uuid
     AND s.node_id IS NOT NULL AND s.created_at > now() - make_interval(secs => sqlc.arg(window_sec)::integer)
   GROUP BY s.node_id) w
 ORDER BY w.last DESC
 LIMIT sqlc.arg(max_nodes)::integer;

-- name: SandboxToolCaptureShape :one
-- The shape a tool version's calls start with, when a capture is a live
-- version's ready checkpoint; no row for any other capture
-- (ADR-20261218142233 §8).
SELECT k.ram_mb, coalesce(k.vcpu, 0)::integer AS vcpu, k.preset, coalesce(k.image_ref, '')::text AS image_ref
  FROM sandbox_checkpoints k JOIN sandbox_tool_versions v ON v.id = k.tool_version_id
 WHERE k.capture_id = sqlc.arg(capture_id)::text::uuid AND k.deleted_at IS NULL
   AND v.deleted_at IS NULL AND v.state <> 'failed' AND v.progress->>'ready_checkpoint_id' = k.id::text
 LIMIT 1;

-- name: SandboxCheckpointIsTool :one
SELECT (tool_version_id IS NOT NULL)::boolean FROM sandbox_checkpoints WHERE id = sqlc.arg(checkpoint_id)::text::uuid;

-- name: SandboxToolCallStateForUpdate :one
-- The call worker locks a call's row to learn the state it leaves.
SELECT state FROM sandbox_tool_calls WHERE id=sqlc.arg(id)::text::uuid FOR UPDATE;

-- name: AddSandboxToolCharge :execrows
-- A priced grantee call that just succeeded adds one charge to its owner's
-- month for the grantee (ADR-20261218142233 §9); the month is the call's.
INSERT INTO sandbox_tool_charges (account_id, grantee_kind, grantee_id, period_start, tool_name, version_n,
  price_millicents, calls, grantee_label)
SELECT c.account_id, g.grantee_kind, g.grantee_id,
  date_trunc('month', c.created_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC', t.name, v.n, c.price_millicents, 1, g.grantee_label
  FROM sandbox_tool_calls c
  JOIN sandbox_tool_grants g ON g.id=c.grant_id
  JOIN sandbox_tools t ON t.id=c.tool_id
  JOIN sandbox_tool_versions v ON v.id=c.version_id
 WHERE c.id=sqlc.arg(call_id)::text::uuid AND c.state='succeeded' AND c.price_millicents > 0
ON CONFLICT (account_id, period_start, grantee_kind, grantee_id, tool_name, version_n, price_millicents)
DO UPDATE SET calls=sandbox_tool_charges.calls + 1, grantee_label=EXCLUDED.grantee_label, updated_at=now();

-- name: SandboxToolCharges :many
-- An owner's charges of the month starting period_start, by grantee.
SELECT grantee_kind, grantee_id::text AS grantee_id, grantee_label, tool_name, version_n, price_millicents, calls
  FROM sandbox_tool_charges
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND period_start=sqlc.arg(period_start)::timestamptz
 ORDER BY grantee_kind, grantee_id, tool_name, version_n, price_millicents;

-- name: CountOpenSandboxToolGrantCalls :one
-- Grantee calls of the owner's made in [period_start, period_end) that may
-- still succeed: the month cannot be finalized until they finish.
SELECT count(*) FROM sandbox_tool_calls
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND grant_id IS NOT NULL AND price_millicents > 0
   AND state IN ('queued','running')
   AND created_at >= sqlc.arg(period_start)::timestamptz AND created_at < sqlc.arg(period_end)::timestamptz;

-- name: InsertSandboxToolStatement :exec
INSERT INTO sandbox_tool_statements (account_id, grantee_kind, grantee_id, grantee_label, period_start, lines, total_millicents)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(grantee_kind)::text, sqlc.arg(grantee_id)::text::uuid,
  sqlc.arg(grantee_label)::text, sqlc.arg(period_start)::timestamptz, sqlc.arg(lines)::jsonb, sqlc.arg(total_millicents)::bigint)
ON CONFLICT (account_id, period_start, grantee_kind, grantee_id) DO NOTHING;

-- name: ListSandboxToolStatements :many
-- An owner's finalized statements, newest month first; period_start
-- narrows to one month (NULL: all, at most 500).
SELECT id::text AS id, account_id::text AS account_id, grantee_kind, grantee_id::text AS grantee_id, grantee_label,
  period_start, currency, lines, total_millicents, coalesce(handoff_invoice_id, '')::text AS handoff_invoice_id, finalized_at
  FROM sandbox_tool_statements
 WHERE account_id=sqlc.arg(account_id)::text::uuid
   AND (sqlc.narg(period_start)::timestamptz IS NULL OR period_start=sqlc.narg(period_start)::timestamptz)
 ORDER BY period_start DESC, grantee_label, id LIMIT 500;

-- name: GetSandboxToolStatement :one
SELECT id::text AS id, account_id::text AS account_id, grantee_kind, grantee_id::text AS grantee_id, grantee_label,
  period_start, currency, lines, total_millicents, coalesce(handoff_invoice_id, '')::text AS handoff_invoice_id, finalized_at
  FROM sandbox_tool_statements
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND id=sqlc.arg(id)::text::uuid;

-- name: HandoffSandboxToolStatement :execrows
-- A statement is handed off to one provider invoice, once.
UPDATE sandbox_tool_statements SET handoff_invoice_id=sqlc.arg(invoice_id)::text
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND id=sqlc.arg(id)::text::uuid
   AND (handoff_invoice_id IS NULL OR handoff_invoice_id=sqlc.arg(invoice_id)::text);

-- name: GetAgentOffer :one
-- The agent's offer, withdrawn or not, at its latest revision or the one
-- named (ADR-20261222164500 §1).
SELECT a.name AS agent_name,o.agent_id::text AS agent_id,o.state,r.revision,r.title,r.description,coalesce(r.agent_version, 0)::integer AS agent_version,
  r.pricing_model,r.price_millicents,r.ai_markup_basis_points,r.compute_millicents_per_gb_hour,r.charge_failed_runs,r.charge_failed_checks,r.model_key,r.input_schema,r.customer_start,r.trial_runs,r.connections,r.files,r.chat,r.chat_pricing,coalesce(r.chat_messages_max, 0)::integer AS chat_messages_max,coalesce(o.managed_version, 0)::integer AS managed_version,o.created_at,r.created_at AS revised_at
 FROM agent_offers o JOIN agents a ON a.id=o.agent_id JOIN agent_offer_revisions r ON r.agent_id=o.agent_id AND r.revision=coalesce(sqlc.narg(revision)::integer, o.latest_revision)
 WHERE o.agent_id=sqlc.arg(agent_id)::text::uuid AND o.account_id=sqlc.arg(account_id)::text::uuid;

-- name: ListAgentOffers :many
SELECT a.name AS agent_name,o.agent_id::text AS agent_id,o.state,r.revision,r.title,r.description,coalesce(r.agent_version, 0)::integer AS agent_version,
  r.pricing_model,r.price_millicents,r.ai_markup_basis_points,r.compute_millicents_per_gb_hour,r.charge_failed_runs,r.charge_failed_checks,r.model_key,r.input_schema,r.customer_start,r.trial_runs,r.connections,r.files,r.chat,r.chat_pricing,coalesce(r.chat_messages_max, 0)::integer AS chat_messages_max,coalesce(o.managed_version, 0)::integer AS managed_version,o.created_at,r.created_at AS revised_at
 FROM agent_offers o JOIN agents a ON a.id=o.agent_id JOIN agent_offer_revisions r ON r.agent_id=o.agent_id AND r.revision=o.latest_revision
 WHERE o.account_id=sqlc.arg(account_id)::text::uuid AND o.state='active' AND a.state='active'
 ORDER BY a.name;

-- name: CountOtherAgentOffers :one
SELECT count(*)::integer FROM agent_offers o JOIN agents a ON a.id=o.agent_id
 WHERE o.account_id=sqlc.arg(account_id)::text::uuid AND o.state='active' AND a.state='active' AND o.agent_id<>sqlc.arg(agent_id)::text::uuid;

-- name: CountOffersAfterDeploy :one
-- How many of the offered agents are offered now, and the offers that stay
-- besides them: one the app's gregale.yaml set goes when its block does.
SELECT (count(*) FILTER (WHERE a.name=ANY(sqlc.arg(offered)::text[])))::integer AS active,
  (count(*) FILTER (WHERE a.name<>ALL(sqlc.arg(offered)::text[])
    AND NOT (o.managed_version IS NOT NULL AND a.app_id IS NOT DISTINCT FROM sqlc.arg(app_id)::text::uuid)))::integer AS others
 FROM agent_offers o JOIN agents a ON a.id=o.agent_id
 WHERE o.account_id=sqlc.arg(account_id)::text::uuid AND o.state='active' AND a.state='active';

-- name: UpsertAgentOffer :one
INSERT INTO agent_offers (agent_id,account_id,managed_version)
 VALUES (sqlc.arg(agent_id)::text::uuid,sqlc.arg(account_id)::text::uuid,sqlc.narg(managed_version)::integer)
 ON CONFLICT (agent_id) DO UPDATE SET latest_revision=agent_offers.latest_revision+1, state='active',
  managed_version=excluded.managed_version, updated_at=now()
 RETURNING latest_revision;

-- name: InsertAgentOfferRevision :exec
INSERT INTO agent_offer_revisions (agent_id,revision,title,description,agent_version,pricing_model,price_millicents,
  ai_markup_basis_points,compute_millicents_per_gb_hour,charge_failed_runs,charge_failed_checks,model_key,input_schema,customer_start,trial_runs,connections,files,chat,chat_pricing,chat_messages_max)
 VALUES (sqlc.arg(agent_id)::text::uuid,sqlc.arg(revision)::integer,sqlc.arg(title)::text,sqlc.arg(description)::text,
  sqlc.narg(agent_version)::integer,sqlc.arg(pricing_model)::text,sqlc.arg(price_millicents)::bigint,
  sqlc.arg(ai_markup_basis_points)::integer,sqlc.arg(compute_millicents_per_gb_hour)::bigint,sqlc.arg(charge_failed_runs)::boolean,sqlc.narg(charge_failed_checks)::boolean,sqlc.arg(model_key)::text,
  sqlc.narg(input_schema)::json,sqlc.arg(customer_start)::boolean,sqlc.arg(trial_runs)::integer,sqlc.narg(connections)::json,sqlc.arg(files)::text,sqlc.arg(chat)::boolean,
  sqlc.arg(chat_pricing)::text,sqlc.narg(chat_messages_max)::integer);

-- name: WithdrawAgentOffer :execrows
UPDATE agent_offers SET state='withdrawn', updated_at=now()
 WHERE agent_id=sqlc.arg(agent_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND state='active';

-- name: TenantBillsOutsideUSD :one
-- Whether a tenant rate card in effect is in another currency than offers.
SELECT EXISTS (SELECT 1 FROM (
  SELECT DISTINCT ON (unit) currency FROM platform_tenant_rate_cards
   WHERE platform_tenant_id=sqlc.arg(tenant_id)::text::uuid AND effective_from<=now()
   ORDER BY unit, effective_from DESC) card WHERE card.currency<>'USD')::boolean;

-- name: VersionModelOrigins :many
-- Where each provider a version names is called, and whether the tenant
-- stored its own key for it (ADR-20261222164500 slice 3).
SELECT named.key::text AS provider, coalesce(i.origin, '')::text AS origin,
  EXISTS (SELECT 1 FROM platform_tenant_model_keys k WHERE k.account_id=v.account_id AND k.tenant_id=sqlc.narg(tenant_id)::text::uuid AND k.provider=named.key)::boolean AS has_key
 FROM agent_versions v CROSS JOIN LATERAL jsonb_each_text(v.model_integrations) named
 LEFT JOIN outbound_integrations i ON i.id=named.value::uuid AND i.account_id=v.account_id
 WHERE v.account_id=sqlc.arg(account_id)::text::uuid AND v.agent_id=sqlc.arg(agent_id)::text::uuid AND v.version=sqlc.arg(version)::integer
 ORDER BY 1;

-- name: PutTenantModelKey :one
INSERT INTO platform_tenant_model_keys (account_id,tenant_id,provider,authorization_sealed)
 VALUES (sqlc.arg(account_id)::text::uuid,sqlc.arg(tenant_id)::text::uuid,sqlc.arg(provider)::text,sqlc.arg(authorization_sealed)::bytea)
 ON CONFLICT (tenant_id,provider) DO UPDATE SET authorization_sealed=EXCLUDED.authorization_sealed, updated_at=now()
 RETURNING provider,created_at,updated_at;

-- name: ListTenantModelKeys :many
-- Never the sealed value: only outboundd reads it.
SELECT provider,created_at,updated_at FROM platform_tenant_model_keys
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND tenant_id=sqlc.arg(tenant_id)::text::uuid ORDER BY provider;

-- name: DeleteTenantModelKey :execrows
DELETE FROM platform_tenant_model_keys
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND tenant_id=sqlc.arg(tenant_id)::text::uuid AND provider=sqlc.arg(provider)::text;

-- name: QueueAgentRunCharge :exec
INSERT INTO agent_run_charge_queue (run_id,max_millicents,trial,conversation_id)
 VALUES (sqlc.arg(run_id)::text::uuid,sqlc.arg(max_millicents)::bigint,sqlc.arg(trial)::boolean,sqlc.narg(conversation_id)::text::uuid);

-- name: AgentConversationPaid :one
-- Whether a message of a conversation that is charged once has paid for it,
-- or will when meterd charges its run. One statement: meterd moves a run from
-- the queue to its charge in one transaction. A run whose delivery failed did
-- its work, as in ListChargeableAgentRuns.
SELECT (EXISTS (SELECT 1 FROM agent_run_charges c WHERE c.conversation_id=sqlc.arg(conversation_id)::text::uuid AND c.reason IN ('succeeded','included','trial'))
  OR EXISTS (SELECT 1 FROM agent_run_charge_queue q JOIN agent_runs r ON r.id=q.run_id WHERE q.conversation_id=sqlc.arg(conversation_id)::text::uuid
    AND (r.state='succeeded' OR (r.state='failed' AND r.outcome_code IN ('delivery_failed','delivery_outcome_unknown')))))::boolean AS paid;

-- name: CountAgentTrialRuns :one
-- The free runs a tenant used of an agent, over all its offers, and the ones
-- not charged yet. A run that did not count gives its place back. One
-- statement: meterd moves a run from the queue to its charge in one
-- transaction. The caller holds the account's admission lock.
SELECT ((SELECT count(*) FROM agent_run_charges c WHERE c.tenant_id=sqlc.arg(tenant_id)::text::uuid AND c.agent_id=sqlc.arg(agent_id)::text::uuid AND c.reason='trial')
  + (SELECT count(*) FROM agent_run_charge_queue q JOIN agent_runs r ON r.id=q.run_id
     WHERE q.trial AND r.tenant_id=sqlc.arg(tenant_id)::text::uuid AND r.agent_id=sqlc.arg(agent_id)::text::uuid))::integer AS used;

-- name: ListLiveTenantConnections :many
-- What a tenant's runs can use now. A pending or lapsed sign-in is not in it.
SELECT provider, scopes FROM tenant_connections
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND platform_tenant_id=sqlc.arg(tenant_id)::text::uuid AND state IN ('active','refreshing');

-- name: GetTenantPlanCurrency :one
SELECT currency FROM platform_tenant_plans WHERE id=sqlc.arg(plan_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid;

-- name: PutTenantPlanAgent :exec
INSERT INTO platform_tenant_plan_agents (plan_id,agent_id,account_id,included_runs_per_month,max_runs_per_day,max_concurrent)
 VALUES (sqlc.arg(plan_id)::text::uuid,sqlc.arg(agent_id)::text::uuid,sqlc.arg(account_id)::text::uuid,sqlc.arg(included_runs_per_month)::bigint,
  sqlc.narg(max_runs_per_day)::integer,sqlc.narg(max_concurrent)::integer)
 ON CONFLICT (plan_id,agent_id) DO UPDATE SET included_runs_per_month=EXCLUDED.included_runs_per_month,
  max_runs_per_day=EXCLUDED.max_runs_per_day, max_concurrent=EXCLUDED.max_concurrent, updated_at=now();

-- name: DeleteTenantPlanAgent :execrows
DELETE FROM platform_tenant_plan_agents
 WHERE plan_id=sqlc.arg(plan_id)::text::uuid AND agent_id=sqlc.arg(agent_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid;

-- name: ListTenantPlanAgents :many
SELECT a.name AS agent_name,p.included_runs_per_month,p.max_runs_per_day,p.max_concurrent,p.updated_at
 FROM platform_tenant_plan_agents p JOIN agents a ON a.id=p.agent_id
 WHERE p.plan_id=sqlc.arg(plan_id)::text::uuid AND p.account_id=sqlc.arg(account_id)::text::uuid AND a.state='active'
 ORDER BY a.name;

-- name: SetSandboxToolSpendCap :execrows
-- spend_cap_millicents 0 removes the cap.
UPDATE sandbox_tools SET spend_cap_millicents=NULLIF(sqlc.arg(spend_cap_millicents)::bigint, 0), updated_at=now()
 WHERE id=sqlc.arg(tool_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND deleted_at IS NULL;

-- name: SandboxToolSpend :one
-- What grantees' calls of a tool used this UTC month: settled, and held for
-- the calls not settled yet (ADR-20261218142233 amendment 4).
SELECT coalesce((SELECT s.billable_mb_ms FROM sandbox_tool_spend s WHERE s.tool_id=t.id
     AND s.period_start=date_trunc('month', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'), 0)::bigint AS settled_mb_ms,
  coalesce((SELECT sum(c.reserved_mb_ms) FROM sandbox_tool_calls c WHERE c.tool_id=t.id AND c.grant_id IS NOT NULL
     AND c.settled_at IS NULL AND c.created_at >= date_trunc('month', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'), 0)::bigint AS held_mb_ms,
  coalesce(t.spend_cap_millicents, 0)::bigint AS spend_cap_millicents
  FROM sandbox_tools t WHERE t.id=sqlc.arg(tool_id)::text::uuid;

-- name: SandboxToolCallReserve :one
-- A grantee's call may use its version's memory for its whole timeout and
-- grace_seconds of start and close.
SELECT v.tool_id::text AS tool_id,
  (coalesce(k.ram_mb, 0)::bigint * (v.timeout_sec + sqlc.arg(grace_seconds)::int) * 1000)::bigint AS reserved_mb_ms
  FROM sandbox_tool_versions v
  LEFT JOIN sandbox_checkpoints k ON k.id=NULLIF(v.progress->>'ready_checkpoint_id', '')::uuid
 WHERE v.id=sqlc.arg(version_id)::text::uuid AND v.account_id=sqlc.arg(account_id)::text::uuid;

-- name: SettleSandboxToolCalls :execrows
-- Finished grantee calls whose session closed move from what was held to
-- what it measured, in the month the call was made. A session's last usage
-- frame normally comes with its close; one that never comes is waited for
-- wait_seconds. A call that never had a session used nothing.
WITH due AS (
  SELECT c.id, c.tool_id, date_trunc('month', c.created_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' AS period_start,
         coalesce(u.billable_mb_ms, 0) AS mb_ms
    FROM sandbox_tool_calls c
    LEFT JOIN sandbox_sessions s ON s.id=c.session_id
    LEFT JOIN sandbox_session_usage u ON u.sandbox_id=c.session_id
   WHERE c.grant_id IS NOT NULL AND c.settled_at IS NULL AND c.state IN ('succeeded','failed')
     AND (s.id IS NULL OR (s.closed_at IS NOT NULL
          AND (coalesce(u.final, false) OR s.closed_at < now() - make_interval(secs => sqlc.arg(wait_seconds)::int))))
   ORDER BY c.created_at LIMIT 500 FOR UPDATE OF c SKIP LOCKED
), settled AS (
  UPDATE sandbox_tool_calls c SET settled_at=now() FROM due WHERE c.id=due.id
)
INSERT INTO sandbox_tool_spend AS t (tool_id, period_start, billable_mb_ms)
SELECT due.tool_id, due.period_start, sum(due.mb_ms)::bigint FROM due GROUP BY due.tool_id, due.period_start
ON CONFLICT (tool_id, period_start) DO UPDATE SET billable_mb_ms=t.billable_mb_ms + EXCLUDED.billable_mb_ms, updated_at=now();

-- name: GetSandboxToolBillingPolicy :one
SELECT block_overdue_after_days FROM sandbox_tool_billing_policies WHERE account_id=sqlc.arg(account_id)::text::uuid;

-- name: PutSandboxToolBillingPolicy :exec
INSERT INTO sandbox_tool_billing_policies (account_id, block_overdue_after_days)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(block_overdue_after_days)::int)
ON CONFLICT (account_id) DO UPDATE SET block_overdue_after_days=EXCLUDED.block_overdue_after_days, updated_at=now();

-- name: DeleteSandboxToolBillingPolicy :execrows
DELETE FROM sandbox_tool_billing_policies WHERE account_id=sqlc.arg(account_id)::text::uuid;

-- name: OverdueSandboxToolStatements :many
-- The oldest unpaid statement invoice of each grantee that the owner's rule
-- refuses calls for; grantee_id narrows to one. A payment status read
-- longer ago than max_age_seconds holds no one, as for API consumers
-- (ADR-20261019180000).
SELECT DISTINCT ON (st.grantee_kind, st.grantee_id) st.id::text AS id, st.grantee_kind, st.grantee_id::text AS grantee_id,
  st.grantee_label, st.period_start, st.total_millicents, e.id::text AS export_id, e.due_at::timestamptz AS due_at
  FROM sandbox_tool_billing_policies p
  JOIN sandbox_tool_statements st ON st.account_id=p.account_id
  JOIN usage_statement_invoice_exports e ON e.account_id=st.account_id AND e.source_kind='sandbox_tool' AND e.statement_id=st.id
 WHERE p.account_id=sqlc.arg(account_id)::text::uuid
   AND (sqlc.arg(grantee_id)::text='' OR (st.grantee_kind=sqlc.arg(grantee_kind)::text
        AND st.grantee_id=NULLIF(sqlc.arg(grantee_id)::text, '')::uuid))
   AND e.status='completed' AND e.payment_status IN ('open','uncollectible') AND coalesce(e.amount_remaining_minor, 1) > 0
   AND e.due_at + make_interval(days => p.block_overdue_after_days) <= now()
   AND e.status_synced_at > now() - make_interval(secs => sqlc.arg(max_age_seconds)::int)
 ORDER BY st.grantee_kind, st.grantee_id, e.due_at, st.id
 LIMIT 500;

-- name: HastenStatementInvoiceSync :exec
-- An invoice that refuses calls has its payment read again within
-- wait_seconds, so paying it lets the grantee back in soon.
UPDATE usage_statement_invoice_exports SET next_status_sync_at=now() + make_interval(secs => sqlc.arg(wait_seconds)::int)
 WHERE id=sqlc.arg(export_id)::text::uuid
   AND next_status_sync_at > now() + make_interval(secs => sqlc.arg(wait_seconds)::int);

-- name: ListSandboxWarmSnapshots :many
-- The warm session snapshots a session may restore, last used first.
SELECT capture_id, slot_id, node_id::text AS node_id, coalesce(account_id::text, '')::text AS account_id, base_key, drive_id,
  drive_key, vcpu, ram_mb, cpu_millicores, network, browser, docker, cpu_platform, storage_key, vmstate_storage_key, fc_version, mem_bytes,
  last_used_at
  FROM sandbox_warm_snapshots WHERE state='ready'
 ORDER BY last_used_at DESC, capture_id LIMIT sqlc.arg(max_rows)::integer;

-- name: RetireOldSandboxWarmSnapshotBuilds :exec
-- A rebuilt template's capture replaces the last build's.
UPDATE sandbox_warm_snapshots SET state='deleting', changed_at=now()
 WHERE slot_id=sqlc.arg(slot_id)::text AND state='ready' AND drive_key<>sqlc.arg(drive_key)::text;

-- name: BeginSandboxWarmSnapshot :execrows
-- Claims a slot for one capture; no row when the slot already has a live one.
INSERT INTO sandbox_warm_snapshots (capture_id, slot_id, state, node_id, account_id, base_key, drive_id, drive_key, vcpu, ram_mb,
  cpu_millicores, network, browser, docker, cpu_platform, storage_key, vmstate_storage_key)
VALUES (sqlc.arg(capture_id)::text, sqlc.arg(slot_id)::text, 'capturing', sqlc.arg(node_id)::text::uuid,
  nullif(sqlc.arg(account_id)::text, '')::uuid, sqlc.arg(base_key)::text, sqlc.arg(drive_id)::text, sqlc.arg(drive_key)::text,
  sqlc.arg(vcpu)::integer, sqlc.arg(ram_mb)::integer, sqlc.arg(cpu_millicores)::integer, sqlc.arg(network)::text,
  sqlc.arg(browser)::boolean, sqlc.arg(docker)::boolean, sqlc.arg(cpu_platform)::text, sqlc.arg(storage_key)::text, sqlc.arg(vmstate_storage_key)::text)
ON CONFLICT (slot_id) WHERE state IN ('capturing', 'ready') DO NOTHING;

-- name: FinishSandboxWarmSnapshot :execrows
UPDATE sandbox_warm_snapshots SET state='ready', fc_version=sqlc.arg(fc_version)::text, mem_bytes=sqlc.arg(mem_bytes)::bigint,
  changed_at=now(), last_used_at=now()
 WHERE capture_id=sqlc.arg(capture_id)::text AND state='capturing';

-- name: RetireSandboxWarmSnapshot :exec
UPDATE sandbox_warm_snapshots SET state='deleting', changed_at=now()
 WHERE capture_id=sqlc.arg(capture_id)::text AND state<>'deleting';

-- name: TouchSandboxWarmSnapshot :exec
UPDATE sandbox_warm_snapshots SET last_used_at=now() WHERE capture_id=sqlc.arg(capture_id)::text AND state='ready';

-- name: RetireAbandonedSandboxWarmSnapshots :exec
-- Captures whose schedd stopped before it could finish or retire them.
UPDATE sandbox_warm_snapshots SET state='deleting', changed_at=now()
 WHERE state='capturing' AND changed_at < now() - sqlc.arg(older_than_sec)::integer * interval '1 second';

-- name: ListRetiredSandboxWarmSnapshots :many
-- Retired captures whose last restores have had time to start.
SELECT capture_id, node_id::text AS node_id, storage_key, vmstate_storage_key
  FROM sandbox_warm_snapshots
 WHERE state='deleting' AND changed_at <= now() - sqlc.arg(grace_sec)::integer * interval '1 second'
 ORDER BY changed_at, capture_id LIMIT sqlc.arg(max_rows)::integer;

-- name: DeleteSandboxWarmSnapshot :exec
DELETE FROM sandbox_warm_snapshots WHERE capture_id=sqlc.arg(capture_id)::text AND state='deleting';

-- Run timelines (ADR-20261222121500).

-- name: AppendAgentRunOutputEvent :execrows
-- Only the replica holding the run's lease records its output. The lock
-- keeps the event ahead of the run's end.
WITH held AS MATERIALIZED (
 SELECT r.id, r.account_id FROM agent_runs r
  WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.account_id=sqlc.arg(account_id)::text::uuid
    AND r.lease_token=sqlc.arg(lease_token)::text AND r.state='running'
  FOR SHARE)
SELECT append_agent_run_event_content(held.id, held.account_id, 'output', sqlc.arg(data)::jsonb, sqlc.arg(max_events)::bigint,
  NULL, false, sqlc.narg(output)::text, sqlc.arg(output_truncated)::boolean, sqlc.arg(run_bytes)::bigint,
  coalesce((sqlc.arg(day_bytes)::bigint[])[array_position(sqlc.arg(plans)::text[], a.plan)], 0))
 FROM held JOIN accounts a ON a.id=held.account_id;

-- name: ListAgentRunEvents :many
SELECT e.seq, e.type, e.data, e.created_at,
  EXISTS (SELECT 1 FROM agent_run_event_contents c WHERE c.run_id=e.run_id AND c.seq=e.seq) AS has_content
  FROM agent_run_events e JOIN agent_run_timelines t ON t.run_id=e.run_id
 WHERE e.run_id=sqlc.arg(run_id)::text::uuid AND t.account_id=sqlc.arg(account_id)::text::uuid
   AND e.seq > sqlc.arg(after_seq)::bigint
 ORDER BY e.seq LIMIT sqlc.arg(max_rows)::integer;

-- name: GetAgentRunEventContent :one
SELECT e.type, c.input, c.input_truncated, c.output, c.output_truncated, c.created_at
  FROM agent_run_event_contents c JOIN agent_run_events e ON e.run_id=c.run_id AND e.seq=c.seq
  JOIN agent_run_timelines t ON t.run_id=c.run_id
 WHERE c.run_id=sqlc.arg(run_id)::text::uuid AND t.account_id=sqlc.arg(account_id)::text::uuid AND c.seq=sqlc.arg(seq)::bigint
   AND c.created_at > now() - make_interval(days=>sqlc.arg(retention_days)::integer);

-- name: PruneAgentRunEventContents :execrows
DELETE FROM agent_run_event_contents WHERE (run_id, seq) IN (
 SELECT c.run_id, c.seq FROM agent_run_event_contents c
  WHERE c.created_at < now() - make_interval(days=>sqlc.arg(retention_days)::integer)
  ORDER BY c.created_at LIMIT sqlc.arg(max_rows)::integer);

-- name: GetAgentRunEventsDropped :one
SELECT dropped, content_dropped FROM agent_run_timelines
 WHERE run_id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid;

-- name: TryLockAgentRunTimelinePrune :one
-- One replica prunes at a time.
SELECT pg_try_advisory_xact_lock(hashtextextended('agent-run-timeline-prune', 0))::boolean;

-- name: PruneAgentRunEvents :execrows
-- A plan without a retention (an account that downgraded) keeps a day, so a
-- reader still sees the run end. Bounded by events: one run may hold
-- thousands.
DELETE FROM agent_run_events WHERE (run_id, seq) IN (
 SELECT e.run_id, e.seq FROM agent_run_timelines t JOIN accounts a ON a.id=t.account_id
   JOIN agent_run_events e ON e.run_id=t.run_id
  WHERE t.finished_at < now() - interval '1 day'
    AND t.finished_at < now() - make_interval(days=>greatest(1,
      coalesce((sqlc.arg(retention_days)::integer[])[array_position(sqlc.arg(plans)::text[], a.plan)], 1)))
  ORDER BY t.finished_at, e.run_id, e.seq LIMIT sqlc.arg(max_rows)::integer);

-- name: PruneAgentRunTimelines :execrows
-- Only timelines with no events left, so the cascade has nothing to delete.
DELETE FROM agent_run_timelines WHERE run_id IN (
 SELECT t.run_id FROM agent_run_timelines t JOIN accounts a ON a.id=t.account_id
  WHERE t.finished_at < now() - interval '1 day'
    AND t.finished_at < now() - make_interval(days=>greatest(1,
      coalesce((sqlc.arg(retention_days)::integer[])[array_position(sqlc.arg(plans)::text[], a.plan)], 1)))
    AND NOT EXISTS (SELECT 1 FROM agent_run_events e WHERE e.run_id=t.run_id)
  ORDER BY t.finished_at LIMIT sqlc.arg(max_rows)::integer);

-- name: GetAgentRunTotals :one
SELECT coalesce(s.spent_millicents, 0)::bigint AS spent_millicents, coalesce(s.calls, 0)::bigint AS model_calls,
  coalesce(r.ai_budget_millicents, 0)::bigint AS budget_millicents, coalesce(c.tool_calls, 0)::integer AS tool_calls,
  coalesce(c.refused_calls, 0)::integer AS refused_calls, r.boot_ms, u.peak_private_mb
  FROM agent_runs r
  LEFT JOIN agent_run_ai_spend s ON s.run_id=r.id
  LEFT JOIN agent_run_capability_summaries c ON c.run_id=r.id
  LEFT JOIN agent_run_usage u ON u.run_id=r.id
 WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.account_id=sqlc.arg(account_id)::text::uuid;

-- name: GetCustomerPlanAgent :one
-- What the plan a tenant has now says of an agent (ADR-20261222164500 §6).
SELECT p.max_runs_per_day, p.max_concurrent FROM platform_tenant_plan_agents p
 WHERE p.agent_id=sqlc.arg(agent_id)::text::uuid AND p.account_id=sqlc.arg(account_id)::text::uuid
  AND p.plan_id=(SELECT s.plan_id FROM platform_tenant_plan_assignments s
    WHERE s.tenant_id=sqlc.arg(tenant_id)::text::uuid AND s.effective_from<=now() ORDER BY s.effective_from DESC, s.created_at DESC LIMIT 1);

-- name: CustomerStartLoad :one
-- What a customer's next start is checked against (ADR-20261222164500 §7).
-- The caller holds the account's admission lock.
SELECT
  (SELECT count(*) FROM agent_runs r WHERE r.tenant_id=sqlc.arg(tenant_id)::text::uuid AND r.offer_revision IS NOT NULL AND r.customer_started
    AND r.queued_at>=date_trunc('day', now(), 'UTC'))::integer AS tenant_today,
  (SELECT count(*) FROM agent_runs r WHERE r.tenant_id=sqlc.arg(tenant_id)::text::uuid AND r.offer_revision IS NOT NULL AND r.customer_started
    AND r.agent_id=sqlc.arg(agent_id)::text::uuid AND r.queued_at>=date_trunc('day', now(), 'UTC'))::integer AS agent_today,
  (SELECT count(*) FROM agent_runs r WHERE r.account_id=sqlc.arg(account_id)::text::uuid AND r.tenant_id=sqlc.arg(tenant_id)::text::uuid AND r.customer_started
    AND r.agent_id=sqlc.arg(agent_id)::text::uuid AND r.state IN ('queued','starting','running','verifying','delivering'))::integer AS agent_unfinished,
  (SELECT count(*) FROM agent_runs r WHERE r.account_id=sqlc.arg(account_id)::text::uuid AND r.customer_started AND r.state='queued')::integer AS account_queued,
  (SELECT count(*) FROM agent_runs r WHERE r.account_id=sqlc.arg(account_id)::text::uuid AND r.customer_started
    AND r.queued_at>=date_trunc('day', now(), 'UTC'))::integer AS account_today,
  (EXISTS (SELECT 1 FROM platform_tenant_overdue_holds h WHERE h.platform_tenant_id=sqlc.arg(tenant_id)::text::uuid)
   OR EXISTS (SELECT 1 FROM platform_tenant_spend_caps c WHERE c.platform_tenant_id=sqlc.arg(tenant_id)::text::uuid
     AND c.capped AND c.month_start=date_trunc('month', now(), 'UTC')))::boolean AS spend_held;

-- name: CustomerStartSpend :one
-- What the runs a tenant started itself cost it this UTC month, and the most
-- the ones not charged yet can still cost. One statement: meterd moves a run
-- from the queue to its charge in one transaction, so none is missed.
SELECT
  coalesce((SELECT sum(c.amount_millicents) FROM agent_run_charges c JOIN agent_runs r ON r.id=c.run_id
    WHERE c.tenant_id=sqlc.arg(tenant_id)::text::uuid AND r.customer_started AND c.finished_at>=date_trunc('month', now(), 'UTC')
      AND NOT EXISTS (SELECT 1 FROM agent_run_charge_waivers w WHERE w.run_id=c.run_id)), 0)::bigint AS charged_millicents,
  coalesce((SELECT sum(q.max_millicents) FROM agent_run_charge_queue q JOIN agent_runs r ON r.id=q.run_id
    WHERE r.tenant_id=sqlc.arg(tenant_id)::text::uuid AND r.customer_started), 0)::bigint AS reserved_millicents;

-- name: CustomerMonthCharges :one
-- Every charge of the tenant this UTC month, whoever started the run.
SELECT count(*)::bigint AS runs, coalesce(sum(c.amount_millicents) FILTER (
    WHERE NOT EXISTS (SELECT 1 FROM agent_run_charge_waivers w WHERE w.run_id=c.run_id)), 0)::bigint AS charged_millicents
 FROM agent_run_charges c WHERE c.tenant_id=sqlc.arg(tenant_id)::text::uuid AND c.finished_at>=date_trunc('month', now(), 'UTC');

-- name: GetAgentCustomerSettings :one
-- The account's own row when tenant_id is null.
SELECT starts_paused, monthly_spend_millicents, updated_at FROM agent_customer_settings
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND tenant_id IS NOT DISTINCT FROM sqlc.narg(tenant_id)::text::uuid;

-- name: PutAgentCustomerSettings :one
INSERT INTO agent_customer_settings (account_id,tenant_id,starts_paused,monthly_spend_millicents)
 VALUES (sqlc.arg(account_id)::text::uuid,sqlc.narg(tenant_id)::text::uuid,sqlc.arg(starts_paused)::boolean,sqlc.narg(monthly_spend_millicents)::bigint)
 ON CONFLICT ON CONSTRAINT agent_customer_settings_key DO UPDATE SET starts_paused=EXCLUDED.starts_paused,
  monthly_spend_millicents=EXCLUDED.monthly_spend_millicents, updated_at=now()
 RETURNING starts_paused, monthly_spend_millicents, updated_at;

-- name: ListCustomerAgents :many
-- The offered agents the tenant's plan lists, and how many of this UTC
-- month's included runs it used.
SELECT a.name AS agent_name, r.title, r.description, coalesce(r.agent_version, 0)::integer AS agent_version,
  r.pricing_model, r.price_millicents, r.ai_markup_basis_points, r.compute_millicents_per_gb_hour, r.charge_failed_runs, r.charge_failed_checks,
  r.model_key, r.input_schema, r.customer_start, r.trial_runs, r.connections, r.files, r.chat, r.chat_pricing, coalesce(r.chat_messages_max, 0)::integer AS chat_messages_max,
  p.included_runs_per_month, p.max_runs_per_day, p.max_concurrent,
  (SELECT count(*) FROM agent_run_charges c WHERE c.tenant_id=sqlc.arg(tenant_id)::text::uuid AND c.agent_id=a.id AND c.reason='included'
    AND c.finished_at>=date_trunc('month', now(), 'UTC'))::bigint AS included_used,
  ((SELECT count(*) FROM agent_run_charges c WHERE c.tenant_id=sqlc.arg(tenant_id)::text::uuid AND c.agent_id=a.id AND c.reason='trial')
   + (SELECT count(*) FROM agent_run_charge_queue q JOIN agent_runs t ON t.id=q.run_id
      WHERE q.trial AND t.tenant_id=sqlc.arg(tenant_id)::text::uuid AND t.agent_id=a.id))::integer AS trial_used
 FROM platform_tenant_plan_agents p JOIN agents a ON a.id=p.agent_id JOIN agent_offers o ON o.agent_id=a.id
  JOIN agent_offer_revisions r ON r.agent_id=o.agent_id AND r.revision=o.latest_revision
 WHERE p.account_id=sqlc.arg(account_id)::text::uuid AND a.state='active' AND o.state='active'
  AND p.plan_id=(SELECT s.plan_id FROM platform_tenant_plan_assignments s
    WHERE s.tenant_id=sqlc.arg(tenant_id)::text::uuid AND s.effective_from<=now() ORDER BY s.effective_from DESC, s.created_at DESC LIMIT 1)
 ORDER BY a.name;

-- name: GetCustomerAgentRun :one
-- A run of a sold agent, as its tenant may see it. Runs of agents that were
-- not offered are the seller's own business and do not exist here.
SELECT r.id::text AS id, a.name AS agent_name, o.title, r.state, r.customer_started, r.dedupe_key, r.inputs, r.outcome_code,
  r.cancel_requested_at, r.queued_at, r.started_at, r.finished_at, c.reason AS charge_reason, c.amount_millicents AS charge_millicents,
  EXISTS (SELECT 1 FROM agent_run_charge_waivers w WHERE w.run_id=r.id)::boolean AS charge_waived,
  coalesce(d.state, '')::text AS dispute_state, coalesce(d.reason, '')::text AS dispute_reason, coalesce(d.reply, '')::text AS dispute_reply,
  d.created_at AS disputed_at, d.decided_at AS dispute_decided_at, coalesce(checks.status, '')::text AS check_status,
  coalesce((SELECT c2.id::text FROM agent_conversation_messages m JOIN agent_conversations c2 ON c2.id=m.conversation_id
    WHERE m.run_id=r.id AND m.role='user' AND c2.customer_started AND c2.deleted_at IS NULL AND c2.expires_at>now()), '')::text AS conversation_id,
  f.files
 FROM agent_runs r JOIN agents a ON a.id=r.agent_id
  LEFT JOIN agent_customer_files f ON f.account_id=r.account_id AND f.tenant_id=r.tenant_id AND f.sha256=r.source_sha256
  JOIN agent_offer_revisions o ON o.agent_id=r.agent_id AND o.revision=r.offer_revision
  LEFT JOIN agent_run_charges c ON c.run_id=r.id
  LEFT JOIN agent_run_charge_disputes d ON d.run_id=r.id
  LEFT JOIN LATERAL (SELECT CASE WHEN bool_or(k.state='failed') THEN 'failed' WHEN bool_or(k.state='unavailable') THEN 'unavailable'
     WHEN bool_and(k.state='passed') THEN 'passed' ELSE '' END AS status
    FROM agent_run_outcome_checks k WHERE k.run_id=r.id AND NOT k.advisory) checks ON true
 WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.tenant_id=sqlc.arg(tenant_id)::text::uuid AND r.account_id=sqlc.arg(account_id)::text::uuid;

-- name: ListCustomerAgentRuns :many
-- Newest first, keyset-paged on (queued_at, id).
SELECT r.id::text AS id, a.name AS agent_name, o.title, r.state, r.customer_started, r.dedupe_key, r.inputs, r.outcome_code,
  r.cancel_requested_at, r.queued_at, r.started_at, r.finished_at, c.reason AS charge_reason, c.amount_millicents AS charge_millicents,
  EXISTS (SELECT 1 FROM agent_run_charge_waivers w WHERE w.run_id=r.id)::boolean AS charge_waived,
  coalesce(d.state, '')::text AS dispute_state, coalesce(d.reason, '')::text AS dispute_reason, coalesce(d.reply, '')::text AS dispute_reply,
  d.created_at AS disputed_at, d.decided_at AS dispute_decided_at, coalesce(checks.status, '')::text AS check_status,
  coalesce((SELECT c2.id::text FROM agent_conversation_messages m JOIN agent_conversations c2 ON c2.id=m.conversation_id
    WHERE m.run_id=r.id AND m.role='user' AND c2.customer_started AND c2.deleted_at IS NULL AND c2.expires_at>now()), '')::text AS conversation_id,
  f.files
 FROM agent_runs r JOIN agents a ON a.id=r.agent_id
  LEFT JOIN agent_customer_files f ON f.account_id=r.account_id AND f.tenant_id=r.tenant_id AND f.sha256=r.source_sha256
  JOIN agent_offer_revisions o ON o.agent_id=r.agent_id AND o.revision=r.offer_revision
  LEFT JOIN agent_run_charges c ON c.run_id=r.id
  LEFT JOIN agent_run_charge_disputes d ON d.run_id=r.id
  LEFT JOIN LATERAL (SELECT CASE WHEN bool_or(k.state='failed') THEN 'failed' WHEN bool_or(k.state='unavailable') THEN 'unavailable'
     WHEN bool_and(k.state='passed') THEN 'passed' ELSE '' END AS status
    FROM agent_run_outcome_checks k WHERE k.run_id=r.id AND NOT k.advisory) checks ON true
 WHERE r.tenant_id=sqlc.arg(tenant_id)::text::uuid AND r.account_id=sqlc.arg(account_id)::text::uuid AND r.offer_revision IS NOT NULL
  AND (sqlc.narg(agent)::text IS NULL OR a.name=sqlc.narg(agent)::text)
  AND (sqlc.narg(before)::text IS NULL OR (r.queued_at, r.id)<(SELECT b.queued_at, b.id FROM agent_runs b
    WHERE b.id=sqlc.narg(before)::text::uuid AND b.tenant_id=sqlc.arg(tenant_id)::text::uuid))
 ORDER BY r.queued_at DESC, r.id DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: GetContinuableAgentRun :one
-- What a follow-up run takes from the run it continues (ADR-20261223080000):
-- its version, tenant, inputs, checkout and delivery target, and whether it
-- ever read untrusted content, which its workspace may repeat.
SELECT r.agent_version, r.state, coalesce(r.tenant_id::text, '')::text AS tenant_id, r.inputs,
  r.checkout_repository, r.checkout_commit, r.checkout_installation_id,
  r.github_repository, r.github_number, r.github_installation_id,
  (r.input_untrusted OR r.github_repository IS NOT NULL OR s.taint_source IS NOT NULL)::boolean AS tainted,
  coalesce(w.status='kept' AND w.expires_at > now(), false)::boolean AS available,
  coalesce(w.has_session, false)::boolean AS has_session
 FROM agent_runs r
 LEFT JOIN agent_run_capability_summaries s ON s.run_id=r.id
 LEFT JOIN agent_run_workspaces w ON w.run_id=r.id
 WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.account_id=sqlc.arg(account_id)::text::uuid
 AND r.agent_id=sqlc.arg(agent_id)::text::uuid;

-- name: LastAgentRunToFollowUp :one
-- The newest finished run about the same GitHub target and commit that a
-- follow-up can continue (ADR-20261225190000). Kept workspaces are few per
-- account, so the search starts from them. Of a fan-out's runs only the
-- winner counts. A mission task's run is no answer to a comment: it did
-- another task, and a team's leaves no changes to deliver.
SELECT r.id::text AS id
 FROM agent_run_workspaces w JOIN agent_runs r ON r.id=w.run_id
 WHERE w.account_id=sqlc.arg(account_id)::text::uuid AND w.status='kept' AND w.expires_at > now()
 AND r.agent_id=sqlc.arg(agent_id)::text::uuid AND r.agent_version=sqlc.arg(agent_version)::integer
 AND r.tenant_id IS NOT DISTINCT FROM sqlc.narg(tenant_id)::text::uuid
 AND lower(r.github_repository)=lower(sqlc.arg(repository)::text) AND r.github_number=sqlc.arg(number)::bigint
 AND r.checkout_commit=sqlc.arg(commit)::text AND r.trigger NOT IN ('dev','test') AND r.finished_at IS NOT NULL
 AND NOT EXISTS (SELECT 1 FROM agent_run_fanout_members m JOIN agent_run_fanouts f ON f.run_id=m.fanout_run_id
   WHERE m.run_id=r.id AND coalesce(f.chosen_run_id, f.winner_run_id) IS DISTINCT FROM r.id)
 AND NOT EXISTS (SELECT 1 FROM agent_mission_task_claims c WHERE c.run_id=r.id)
 ORDER BY r.finished_at DESC, r.id DESC LIMIT 1;

-- name: InsertAgentRunContinuation :exec
INSERT INTO agent_run_continuations (run_id, account_id, from_run_id, from_step)
VALUES (sqlc.arg(run_id)::text::uuid, sqlc.arg(account_id)::text::uuid, sqlc.arg(from_run_id)::text::uuid, sqlc.narg(from_step)::integer);

-- name: GetAgentRunContinuation :one
-- The run a claimed run continues and that run's workspace, whatever its
-- expiry: a workspace a queued run needs is not deleted.
SELECT c.from_run_id::text AS from_run_id, c.account_id::text AS account_id, c.from_step, coalesce(w.storage_key, '')::text AS storage_key, coalesce(w.sha256, '')::text AS sha256,
  coalesce(w.size_bytes, 0)::bigint AS size_bytes, coalesce(w.has_session, false)::boolean AS has_session,
  coalesce(w.checkout_sha256, '')::text AS checkout_sha256, coalesce(w.checkout_bytes, 0)::bigint AS checkout_bytes,
  coalesce(w.image_key, '')::text AS image_key, coalesce(w.image_sha256, '')::text AS image_sha256, coalesce(w.image_bytes, 0)::bigint AS image_bytes,
  (f.state <> 'succeeded')::boolean AS from_unsuccessful
 FROM agent_run_continuations c
 JOIN agent_runs f ON f.id=c.from_run_id
 LEFT JOIN agent_run_workspaces w ON w.run_id=c.from_run_id AND w.account_id=c.account_id AND w.status='kept'
 WHERE c.run_id=sqlc.arg(run_id)::text::uuid;

-- name: ReserveAgentRunWorkspace :execrows
-- Names a workspace's object before it is written, so an upload cut short
-- is still found and deleted. Fenced by the run's lease. A lost attempt may
-- have reserved one already, and not the same when only one of the two saved
-- just its changes; pruning deletes either.
INSERT INTO agent_run_workspaces (run_id, account_id, status, storage_key, expires_at, conversation_id)
SELECT r.id, r.account_id, 'saving', sqlc.arg(storage_key)::text, now() + make_interval(days=>sqlc.arg(retention_days)::integer), m.conversation_id
  FROM agent_runs r LEFT JOIN agent_conversation_messages m ON m.run_id=r.id AND m.role='user'
 WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.account_id=sqlc.arg(account_id)::text::uuid
 AND r.lease_token=sqlc.arg(lease_token)::text AND r.state='running'
ON CONFLICT (run_id) DO UPDATE SET expires_at=excluded.expires_at, storage_key=excluded.storage_key
 WHERE agent_run_workspaces.status='saving';

-- name: KeepAgentRunWorkspace :one
-- Session files alone are not a conversation: a harness that failed to start
-- may leave an empty database. There is one once this attempt called a model
-- (an earlier attempt's calls say nothing about it), or when the run itself
-- resumed one. A conversation's workspace lives as long as the conversation
-- (ADR-20261224213000 §8).
UPDATE agent_run_workspaces SET status='kept',
  expires_at=CASE WHEN conversation_id IS NULL THEN expires_at
    ELSE now()+make_interval(days=>sqlc.arg(conversation_retention_days)::integer) END, sha256=sqlc.arg(sha256)::text, size_bytes=sqlc.arg(size_bytes)::bigint,
  has_session=sqlc.arg(has_session)::boolean AND (
    EXISTS (SELECT 1 FROM agent_run_ai_spend s JOIN agent_runs r ON r.id=s.run_id
      WHERE s.run_id=sqlc.arg(run_id)::text::uuid AND s.calls > 0 AND (r.attempt=1 OR s.updated_at >= r.running_at))
    OR EXISTS (SELECT 1 FROM agent_run_continuations c
      LEFT JOIN agent_run_workspaces f ON f.run_id=c.from_run_id AND c.from_step IS NULL
      LEFT JOIN agent_run_checkpoints k ON k.run_id=c.from_run_id AND k.step=c.from_step
        AND k.attempt=(SELECT max(l.attempt) FROM agent_run_checkpoints l WHERE l.run_id=k.run_id)
      WHERE c.run_id=sqlc.arg(run_id)::text::uuid AND (f.has_session OR k.has_session))),
  checkpoints_stopped=sqlc.narg(checkpoints_stopped)::text,
  checkout_sha256=sqlc.narg(checkout_sha256)::text, checkout_bytes=sqlc.narg(checkout_bytes)::bigint
 WHERE run_id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND status='saving'
RETURNING coalesce(conversation_id::text, '')::text AS conversation_id;

-- name: ReserveAgentRunWorkspaceImage :execrows
-- Names the input image of a workspace that holds only changes before it is
-- written, so that it is deleted with the workspace.
UPDATE agent_run_workspaces SET image_key=sqlc.arg(image_key)::text
 WHERE run_id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND status='kept' AND checkout_sha256 IS NOT NULL;

-- name: KeepAgentRunWorkspaceImage :execrows
UPDATE agent_run_workspaces SET image_sha256=sqlc.arg(sha256)::text, image_bytes=sqlc.arg(size_bytes)::bigint
 WHERE run_id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND image_key IS NOT NULL;

-- name: RefuseAgentRunWorkspace :exec
-- Records why a run left no workspace. A reserved object keeps its key, so
-- pruning still deletes it.
INSERT INTO agent_run_workspaces (run_id, account_id, status, reason, expires_at, checkpoints_stopped)
VALUES (sqlc.arg(run_id)::text::uuid, sqlc.arg(account_id)::text::uuid, 'not_kept', sqlc.arg(reason)::text,
  now() + make_interval(days=>sqlc.arg(retention_days)::integer), sqlc.narg(checkpoints_stopped)::text)
ON CONFLICT (run_id) DO UPDATE SET status='not_kept', reason=excluded.reason, checkpoints_stopped=excluded.checkpoints_stopped WHERE agent_run_workspaces.status='saving';

-- name: ExpireExtraAgentRunWorkspaces :exec
-- Expires the account's oldest kept workspaces past what its plan holds.
-- Of a fan-out's candidates only the winner's files count: a follow-up may
-- continue those. One a person chose is as new as the choice.
UPDATE agent_run_workspaces w SET expires_at=now()
 WHERE w.run_id IN (
  SELECT k.run_id FROM agent_run_workspaces k
   WHERE k.account_id=sqlc.arg(account_id)::text::uuid AND k.status='kept' AND k.expires_at > now()
    AND k.conversation_id IS NULL
    AND NOT EXISTS (SELECT 1 FROM agent_run_fanout_members m JOIN agent_run_fanouts f ON f.run_id=m.fanout_run_id
      WHERE m.run_id=k.run_id AND coalesce(f.chosen_run_id, f.winner_run_id) IS DISTINCT FROM k.run_id)
   ORDER BY greatest(k.created_at, (SELECT f.chosen_at FROM agent_run_fanout_members m JOIN agent_run_fanouts f ON f.run_id=m.fanout_run_id
      WHERE m.run_id=k.run_id)) DESC, k.run_id DESC OFFSET sqlc.arg(kept)::integer);

-- name: ExpireFanoutWorkspaces :exec
-- A decided fan-out needs only the winner's files, and for a while those of the
-- candidates a person may still choose.
UPDATE agent_run_workspaces w SET expires_at=CASE WHEN m.role='candidate' AND r.state='succeeded' AND sqlc.arg(choosable)::boolean
    THEN least(w.expires_at, now()+make_interval(hours=>sqlc.arg(loser_hours)::integer)) ELSE now() END
 FROM agent_run_fanout_members m JOIN agent_run_fanouts f ON f.run_id=m.fanout_run_id JOIN agent_runs r ON r.id=m.run_id
 WHERE m.fanout_run_id=sqlc.arg(fanout_run_id)::text::uuid AND f.winner_run_id IS DISTINCT FROM m.run_id AND w.run_id=m.run_id AND w.expires_at > now();

-- name: ExpireFanoutCheckpoints :exec
UPDATE agent_run_checkpoints c SET expires_at=now()
 FROM agent_run_fanout_members m JOIN agent_run_fanouts f ON f.run_id=m.fanout_run_id
 WHERE m.fanout_run_id=sqlc.arg(fanout_run_id)::text::uuid AND f.winner_run_id IS DISTINCT FROM m.run_id AND c.run_id=m.run_id AND c.expires_at > now();

-- name: KeepChosenFanoutWorkspace :exec
-- Files that expired stay expired: they may be deleted already.
UPDATE agent_run_workspaces w SET expires_at=CASE WHEN w.run_id=sqlc.arg(chosen_run_id)::text::uuid
    THEN greatest(w.expires_at, w.created_at+make_interval(days=>sqlc.arg(retention_days)::integer))
    ELSE least(w.expires_at, now()+make_interval(hours=>sqlc.arg(loser_hours)::integer)) END
 FROM agent_run_fanout_members m
 WHERE m.fanout_run_id=sqlc.arg(fanout_run_id)::text::uuid AND m.role='candidate' AND w.run_id=m.run_id AND w.status='kept' AND w.expires_at > now();

-- name: ExpireLateFanoutWorkspace :exec
-- The same for a candidate that ends after the decision, in the transaction
-- that ends it: its row does not say yet how.
UPDATE agent_run_workspaces w SET expires_at=CASE WHEN m.role='candidate' AND sqlc.arg(succeeded)::boolean AND p.state<>'cancelled'
    THEN least(w.expires_at, now()+make_interval(hours=>sqlc.arg(loser_hours)::integer)) ELSE now() END
 FROM agent_run_fanout_members m JOIN agent_run_fanouts f ON f.run_id=m.fanout_run_id AND f.decided_at IS NOT NULL
  JOIN agent_runs p ON p.id=f.run_id
 WHERE m.run_id=sqlc.arg(run_id)::text::uuid AND w.run_id=m.run_id AND w.expires_at > now();

-- name: ListExpiredAgentRunWorkspaces :many
-- Expired workspaces no unfinished run continues. The five minutes cover an
-- admission that read the workspace just before it expired.
SELECT w.run_id::text AS run_id, w.account_id::text AS account_id, coalesce(w.storage_key, '')::text AS storage_key, coalesce(w.image_key, '')::text AS image_key FROM agent_run_workspaces w
 WHERE w.expires_at < now() - interval '5 minutes'
 AND NOT EXISTS (SELECT 1 FROM agent_run_continuations c JOIN agent_runs r ON r.id=c.run_id
   WHERE c.from_run_id=w.run_id AND r.state IN ('queued','starting','running'))
 ORDER BY w.expires_at LIMIT sqlc.arg(max_rows)::integer;

-- name: DeleteAgentRunWorkspace :exec
DELETE FROM agent_run_workspaces WHERE run_id=sqlc.arg(run_id)::text::uuid;

-- name: ReserveAgentRunCheckpoint :execrows
-- Names a checkpoint's object before it is written (ADR-20261224211500), so
-- an upload cut short is still found and deleted. A run's checkpoints expire
-- together. Session files count as a conversation once a model may have
-- answered: from the second call, or when the run itself resumed one. Each
-- attempt has its own rows and objects, so a lost one that still writes
-- cannot touch those of the next.
INSERT INTO agent_run_checkpoints (run_id, attempt, step, account_id, status, storage_key, sha256, size_bytes, has_session, expires_at, checkout_sha256, checkout_bytes)
SELECT r.id, r.attempt, sqlc.arg(step)::integer, r.account_id, 'saving', sqlc.arg(storage_key)::text, sqlc.arg(sha256)::text, sqlc.arg(size_bytes)::bigint,
  sqlc.arg(has_session)::boolean AND (sqlc.arg(step)::integer > 1 OR EXISTS (SELECT 1 FROM agent_run_continuations c
      LEFT JOIN agent_run_workspaces f ON f.run_id=c.from_run_id AND c.from_step IS NULL
      LEFT JOIN agent_run_checkpoints k ON k.run_id=c.from_run_id AND k.step=c.from_step
        AND k.attempt=(SELECT max(l.attempt) FROM agent_run_checkpoints l WHERE l.run_id=k.run_id)
      WHERE c.run_id=r.id AND (f.has_session OR k.has_session))),
  coalesce((SELECT first.expires_at FROM agent_run_checkpoints first
      WHERE first.run_id=r.id AND first.attempt=r.attempt AND first.step=0 AND sqlc.arg(step)::integer > 0),
    now() + make_interval(days=>sqlc.arg(retention_days)::integer)),
  sqlc.narg(checkout_sha256)::text, sqlc.narg(checkout_bytes)::bigint
  FROM agent_runs r
 WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.account_id=sqlc.arg(account_id)::text::uuid
 AND r.lease_token=sqlc.arg(lease_token)::text AND r.state='running'
ON CONFLICT (run_id, attempt, step) DO NOTHING;

-- name: ExpireAgentRunCheckpoints :exec
-- The next attempt of a lost run takes its own (ADR-20261224110000).
UPDATE agent_run_checkpoints SET expires_at=now()
 WHERE run_id=sqlc.arg(run_id)::text::uuid AND expires_at > now();

-- name: KeepAgentRunCheckpoint :execrows
UPDATE agent_run_checkpoints SET status='kept'
 WHERE run_id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND attempt=sqlc.arg(attempt)::integer AND step=sqlc.arg(step)::integer AND status='saving';

-- name: ExpireExtraAgentRunCheckpoints :exec
-- Expires the checkpoints of all but the account's newest runs that have any.
-- Of a fan-out's candidates those of the winner it picked count: the others'
-- expired with the decision, also when a person chose one of them since.
UPDATE agent_run_checkpoints c SET expires_at=now()
 WHERE c.account_id=sqlc.arg(account_id)::text::uuid AND c.expires_at > now() AND c.run_id IN (
  SELECT k.run_id FROM agent_run_checkpoints k
   WHERE k.account_id=sqlc.arg(account_id)::text::uuid AND k.step=0 AND k.expires_at > now()
    AND NOT EXISTS (SELECT 1 FROM agent_run_fanout_members m JOIN agent_run_fanouts f ON f.run_id=m.fanout_run_id
      WHERE m.run_id=k.run_id AND f.winner_run_id IS DISTINCT FROM k.run_id)
   ORDER BY k.created_at DESC, k.run_id DESC OFFSET sqlc.arg(kept)::integer);

-- name: AgentRunCheckpointAvailable :one
-- Whether a run can go back to a step: every checkpoint its last attempt took
-- up to there is stored.
SELECT (coalesce(bool_and(c.status='kept' AND c.expires_at > now()), false)
  AND coalesce(bool_or(c.step=0), false) AND coalesce(bool_or(c.step=sqlc.arg(step)::integer), false))::boolean AS available
  FROM agent_run_checkpoints c
 WHERE c.run_id=sqlc.arg(run_id)::text::uuid AND c.account_id=sqlc.arg(account_id)::text::uuid AND c.step <= sqlc.arg(step)::integer
 AND c.attempt=(SELECT max(l.attempt) FROM agent_run_checkpoints l WHERE l.run_id=c.run_id);

-- name: ListAgentRunSteps :many
-- The steps a run can be taken back to: those before the first checkpoint
-- that is not stored or has expired.
SELECT c.step, c.expires_at FROM agent_run_checkpoints c
 WHERE c.run_id=sqlc.arg(run_id)::text::uuid AND c.account_id=sqlc.arg(account_id)::text::uuid
 AND c.attempt=(SELECT max(l.attempt) FROM agent_run_checkpoints l WHERE l.run_id=c.run_id)
 AND EXISTS (SELECT 1 FROM agent_run_checkpoints f WHERE f.run_id=c.run_id AND f.attempt=c.attempt AND f.step=0)
 AND NOT EXISTS (SELECT 1 FROM agent_run_checkpoints b
   WHERE b.run_id=c.run_id AND b.attempt=c.attempt AND b.step <= c.step AND (b.status <> 'kept' OR b.expires_at <= now()))
 ORDER BY c.step;

-- name: GetAgentRunCheckpointsStopped :one
SELECT coalesce(max(checkpoints_stopped), '')::text AS stopped FROM agent_run_workspaces
 WHERE run_id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid;

-- name: CountAgentRunToolCallsAfterStep :one
-- The tool calls a run finished after a step's checkpoint began. A model call
-- is noted when it ends, and step_ms says how long before that its checkpoint
-- began: a subagent may finish calls in between. known is false when the
-- timeline cannot tell: it does not have the step's call and time, or left
-- events out. Step 0 is the run's start. An attempt that was lost does not
-- count: the run started again.
SELECT ((at.seq IS NOT NULL OR sqlc.arg(step)::integer = 0) AND t.dropped = 0)::boolean AS known,
  (SELECT count(*) FROM agent_run_events e WHERE e.run_id=t.run_id AND e.type='tool_finished' AND e.seq > a.seq
    AND (sqlc.arg(step)::integer = 0 OR e.seq > at.seq OR e.created_at >= at.began))::bigint AS calls
 FROM agent_run_timelines t
 CROSS JOIN LATERAL (SELECT coalesce(max(l.seq), 0) AS seq FROM agent_run_events l
   WHERE l.run_id=t.run_id AND l.type='state' AND (l.data->>'attempt')::integer > 1) a
 LEFT JOIN LATERAL (SELECT m.seq, m.created_at - (m.data->>'step_ms')::bigint * interval '1 millisecond' AS began
   FROM agent_run_events m
   WHERE m.run_id=t.run_id AND m.type='model_call' AND (m.data->>'step')::bigint = sqlc.arg(step)::integer
    AND m.data ? 'step_ms' AND m.seq > a.seq
   ORDER BY m.seq LIMIT 1) at ON true
 WHERE t.run_id=sqlc.arg(run_id)::text::uuid AND t.account_id=sqlc.arg(account_id)::text::uuid;

-- name: ListAgentRunCheckpointsTo :many
-- The checkpoints of a run's last attempt up to a step, whatever their
-- expiry: those a queued run needs are not deleted.
SELECT step, status, storage_key, sha256, size_bytes, has_session, coalesce(image_key, '')::text AS image_key,
  coalesce(image_sha256, '')::text AS image_sha256, coalesce(image_bytes, 0)::bigint AS image_bytes,
  coalesce(checkout_sha256, '')::text AS checkout_sha256, coalesce(checkout_bytes, 0)::bigint AS checkout_bytes
  FROM agent_run_checkpoints k
 WHERE run_id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND step <= sqlc.arg(step)::integer
 AND k.attempt=(SELECT max(l.attempt) FROM agent_run_checkpoints l WHERE l.run_id=k.run_id)
 ORDER BY step;

-- name: ReserveAgentRunRewindImage :execrows
-- Names a step's input image before it is written, so that it is deleted
-- with its checkpoint.
UPDATE agent_run_checkpoints k SET image_key=sqlc.arg(image_key)::text
 WHERE k.attempt=(SELECT max(l.attempt) FROM agent_run_checkpoints l WHERE l.run_id=k.run_id)
 AND run_id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND step=sqlc.arg(step)::integer AND status='kept';

-- name: KeepAgentRunRewindImage :execrows
UPDATE agent_run_checkpoints k SET image_sha256=sqlc.arg(sha256)::text, image_bytes=sqlc.arg(size_bytes)::bigint
 WHERE k.attempt=(SELECT max(l.attempt) FROM agent_run_checkpoints l WHERE l.run_id=k.run_id)
 AND run_id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND step=sqlc.arg(step)::integer
 AND image_key IS NOT NULL;

-- name: ListExpiredAgentRunCheckpoints :many
-- Expired checkpoints no unfinished run goes back to. The five minutes cover
-- an admission that read them just before they expired. Those a lost attempt
-- left wait for their run to end, so an upload it has not finished is over.
SELECT k.run_id::text AS run_id, k.attempt, k.step, k.storage_key, coalesce(k.image_key, '')::text AS image_key FROM agent_run_checkpoints k
 WHERE k.expires_at < now() - interval '5 minutes'
 AND NOT EXISTS (SELECT 1 FROM agent_run_continuations c JOIN agent_runs r ON r.id=c.run_id
   WHERE c.from_run_id=k.run_id AND c.from_step IS NOT NULL AND r.state IN ('queued','starting','running'))
 AND NOT EXISTS (SELECT 1 FROM agent_runs own WHERE own.id=k.run_id AND own.state IN ('queued','starting','running'))
 ORDER BY k.expires_at LIMIT sqlc.arg(max_rows)::integer;

-- name: DeleteAgentRunCheckpoint :exec
DELETE FROM agent_run_checkpoints WHERE run_id=sqlc.arg(run_id)::text::uuid AND attempt=sqlc.arg(attempt)::integer AND step=sqlc.arg(step)::integer;

-- name: AgentRunAccountPlan :one
SELECT plan FROM accounts WHERE id=sqlc.arg(account_id)::text::uuid;

-- Fan-outs (ADR-20261224162000). A run that fans out stays running, without
-- a lease, until agentd has picked a winner.

-- name: InsertAgentRunFanout :exec
INSERT INTO agent_run_fanouts (run_id, account_id, spec, ai_budget_millicents, workflow_event)
VALUES (sqlc.arg(run_id)::text::uuid, sqlc.arg(account_id)::text::uuid, sqlc.arg(spec)::jsonb, sqlc.narg(ai_budget_millicents)::bigint,
  sqlc.narg(workflow_event)::text);

-- name: StartAgentRunFanout :exec
UPDATE agent_runs SET state='running', started_at=now(), running_at=now(), updated_at=now()
 WHERE id=sqlc.arg(run_id)::text::uuid AND state='queued';

-- name: InsertAgentRunFanoutMember :exec
INSERT INTO agent_run_fanout_members (run_id, fanout_run_id, account_id, role, ordinal)
VALUES (sqlc.arg(run_id)::text::uuid, sqlc.arg(fanout_run_id)::text::uuid, sqlc.arg(account_id)::text::uuid,
  sqlc.arg(role)::text, sqlc.arg(ordinal)::smallint);

-- name: InsertAgentRunOverride :exec
INSERT INTO agent_run_overrides (run_id, account_id, harness_preset, test_command, keep_workspace, models_only)
VALUES (sqlc.arg(run_id)::text::uuid, sqlc.arg(account_id)::text::uuid, sqlc.narg(harness_preset)::text,
  sqlc.narg(test_command)::text, sqlc.arg(keep_workspace)::boolean, sqlc.arg(models_only)::boolean);

-- name: GetAgentRunOverride :one
SELECT coalesce(harness_preset, '')::text AS harness_preset, coalesce(test_command, '')::text AS test_command, keep_workspace, models_only
 FROM agent_run_overrides WHERE run_id=sqlc.arg(run_id)::text::uuid;

-- name: GetAgentRunFanoutMember :one
SELECT fanout_run_id::text AS fanout_run_id, role, ordinal FROM agent_run_fanout_members WHERE run_id=sqlc.arg(run_id)::text::uuid;

-- name: GetAgentRunFanout :one
SELECT spec, coalesce(winner_run_id::text, '')::text AS winner_run_id, coalesce(picked_by, '')::text AS picked_by,
  coalesce(reason, '')::text AS reason, coalesce(chosen_run_id::text, '')::text AS chosen_run_id
 FROM agent_run_fanouts WHERE run_id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid;

-- name: ListOpenAgentRunFanouts :many
SELECT f.run_id::text AS run_id, f.account_id::text AS account_id
 FROM agent_run_fanouts f WHERE f.decided_at IS NULL ORDER BY f.created_at, f.run_id
 LIMIT sqlc.arg(max_rows)::integer OFFSET sqlc.arg(skip)::integer;

-- name: LockOpenAgentRunFanout :one
SELECT f.spec, r.agent_id::text AS agent_id, r.agent_version, a.plan, r.prompt, r.inputs, r.input_untrusted, r.version_fixed,
  coalesce(r.tenant_id::text, '')::text AS tenant_id, r.trigger, (r.cancel_requested_at IS NOT NULL)::boolean AS cancel_requested,
  r.requested_ai_budget_millicents AS ai_budget_millicents,
  -- As for a restart: a workflow step has to wait long enough for a whole run.
  (r.workflow_wait_until IS NOT NULL AND r.workflow_wait_until <= now() + make_interval(secs=>r.timeout_sec))::boolean AS too_late_for_another,
  EXISTS (SELECT 1 FROM agent_run_contexts rc JOIN agent_contexts c ON c.id=rc.context_id
    WHERE rc.run_id=r.id AND c.deleted_at IS NOT NULL)::boolean AS context_deleted
 FROM agent_run_fanouts f JOIN agent_runs r ON r.id=f.run_id JOIN accounts a ON a.id=f.account_id
 WHERE f.run_id=sqlc.arg(run_id)::text::uuid AND f.decided_at IS NULL AND r.state='running'
 FOR UPDATE OF f SKIP LOCKED;

-- name: ListAgentRunFanoutMembers :many
-- A result is only read to score a candidate or to hear the judge, so
-- with_results leaves out the others: they can be large.
SELECT m.run_id::text AS run_id, m.role, m.ordinal, coalesce(m.verdict, '')::text AS verdict, coalesce(m.reason, '')::text AS reason,
  coalesce(v.harness_preset, '')::text AS harness_preset, r.state, r.outcome_code, coalesce(r.outcome_message, '')::text AS outcome_message,
  r.exit_code, r.running_at, r.finished_at,
  (CASE WHEN sqlc.arg(with_results)::boolean AND m.role <> 'test' AND m.verdict IS NULL THEN o.result END)::jsonb AS result,
  coalesce(s.spent_millicents, 0)::bigint AS spent_millicents, coalesce(r.ai_budget_millicents, 0)::bigint AS budget_millicents,
  -- Lapsed ones too: the call of a gateway that died settles later.
  coalesce((SELECT sum(h.reserved_millicents) FROM agent_run_ai_reservations h WHERE h.run_id=m.run_id), 0)::bigint AS held_millicents,
  coalesce(w.status, '')::text AS workspace_status, coalesce(w.reason, '')::text AS workspace_reason
 FROM agent_run_fanout_members m JOIN agent_runs r ON r.id=m.run_id
 LEFT JOIN agent_run_overrides v ON v.run_id=m.run_id
 LEFT JOIN agent_run_outputs o ON o.run_id=m.run_id
 LEFT JOIN agent_run_ai_spend s ON s.run_id=m.run_id
 LEFT JOIN agent_run_workspaces w ON w.run_id=m.run_id
 WHERE m.fanout_run_id=sqlc.arg(fanout_run_id)::text::uuid ORDER BY m.ordinal, m.role;

-- name: PinLaterCandidateContext :exec
-- A later candidate gets the context version an earlier one ran with.
UPDATE agent_run_contexts n SET version_id=e.version_id, pinned_at=now()
 FROM agent_run_fanout_members m, LATERAL (SELECT rc.version_id FROM agent_run_fanout_members b JOIN agent_run_contexts rc ON rc.run_id=b.run_id
   WHERE b.fanout_run_id=m.fanout_run_id AND b.role='candidate' AND b.ordinal < m.ordinal AND rc.version_id IS NOT NULL ORDER BY b.ordinal LIMIT 1) e
 WHERE m.fanout_run_id=sqlc.arg(fanout_run_id)::text::uuid AND m.role='candidate' AND m.ordinal=sqlc.arg(ordinal)::smallint AND n.run_id=m.run_id;

-- name: EnterAgentRunFanoutVerifying :execrows
-- ADR-20261225110748 §2: only the run that fanned out is checked.
UPDATE agent_runs SET state='verifying', exit_code=sqlc.narg(exit_code)::integer, updated_at=now()
 WHERE id=sqlc.arg(run_id)::text::uuid AND state='running' AND lease_token IS NULL;

-- name: JudgeAgentRunFanoutCandidate :exec
UPDATE agent_run_fanout_members SET verdict=sqlc.arg(verdict)::text, reason=sqlc.narg(reason)::text
 WHERE run_id=sqlc.arg(run_id)::text::uuid AND verdict IS NULL;

-- name: DecideAgentRunFanout :execrows
UPDATE agent_run_fanouts SET winner_run_id=sqlc.narg(winner_run_id)::text::uuid, picked_by=sqlc.narg(picked_by)::text,
  reason=sqlc.narg(reason)::text, decided_at=now()
 WHERE run_id=sqlc.arg(run_id)::text::uuid AND decided_at IS NULL;

-- name: ChooseAgentRunFanoutWinner :exec
-- Choosing the winner the fan-out had takes the choice back.
UPDATE agent_run_fanouts SET chosen_run_id=nullif(sqlc.arg(chosen_run_id)::text::uuid, winner_run_id), chosen_at=now()
 WHERE run_id=sqlc.arg(run_id)::text::uuid;

-- name: CopyAgentRunOutputs :execrows
INSERT INTO agent_run_outputs (run_id, account_id, result, files, log_tail, log_truncated)
SELECT sqlc.arg(run_id)::text::uuid, o.account_id, o.result, o.files, o.log_tail, o.log_truncated
 FROM agent_run_outputs o WHERE o.run_id=sqlc.arg(from_run_id)::text::uuid
ON CONFLICT (run_id) DO UPDATE SET result=excluded.result, files=excluded.files, log_tail=excluded.log_tail, log_truncated=excluded.log_truncated;

-- name: EnterAgentRunFanoutDelivering :execrows
UPDATE agent_runs SET state='delivering', exit_code=sqlc.narg(exit_code)::integer, updated_at=now()
 WHERE id=sqlc.arg(run_id)::text::uuid AND state='running' AND lease_token IS NULL;

-- name: FinishAgentRunFanout :execrows
UPDATE agent_runs SET state=sqlc.arg(state)::text, outcome_code=sqlc.narg(outcome_code)::text,
  outcome_message=sqlc.narg(outcome_message)::text, exit_code=sqlc.narg(exit_code)::integer, finished_at=now(), updated_at=now()
 WHERE id=sqlc.arg(run_id)::text::uuid AND state='running' AND lease_token IS NULL;

-- name: GetAgentRunFanoutTotals :one
-- A run that fans out used what its members used.
SELECT count(m.run_id)::bigint AS members, coalesce(sum(s.spent_millicents), 0)::bigint AS spent_millicents, coalesce(sum(s.calls), 0)::bigint AS model_calls,
  coalesce(max(f.ai_budget_millicents), 0)::bigint AS budget_millicents,
  coalesce(sum(c.tool_calls), 0)::integer AS tool_calls, coalesce(sum(c.refused_calls), 0)::integer AS refused_calls
 FROM agent_run_fanouts f
 LEFT JOIN agent_run_fanout_members m ON m.fanout_run_id=f.run_id
 LEFT JOIN agent_run_ai_spend s ON s.run_id=m.run_id
 LEFT JOIN agent_run_capability_summaries c ON c.run_id=m.run_id
 WHERE f.run_id=sqlc.arg(run_id)::text::uuid AND f.account_id=sqlc.arg(account_id)::text::uuid;

-- Failure groups (ADR-20261224201600).

-- name: AgentRunFailureGroups :many
-- The window's latest failed runs, grouped by how they ended and the last
-- tool call that went wrong. Dev and test runs are not the agent's failures,
-- nor are the members of a fan-out: the run they belong to is.
WITH failed AS (
  SELECT r.id, r.agent_version, r.tenant_id, r.state, coalesce(r.outcome_code, '') AS outcome_code, coalesce(r.outcome_message, '') AS outcome_message,
    r.exit_code, r.finished_at, coalesce(t.tool, '') AS tool, coalesce(t.tool_status, '') AS tool_status
   FROM (SELECT * FROM agent_runs x WHERE x.account_id=sqlc.arg(account_id)::text::uuid AND x.agent_id=sqlc.arg(agent_id)::text::uuid
     AND x.queued_at > now()-make_interval(days=>sqlc.arg(days)::integer) AND x.state IN ('failed','timed_out','out_of_memory') AND x.trigger NOT IN ('dev','test')
     AND NOT EXISTS (SELECT 1 FROM agent_run_fanout_members m WHERE m.run_id=x.id)
     ORDER BY x.queued_at DESC, x.id DESC LIMIT sqlc.arg(max_runs)::integer) r
   LEFT JOIN LATERAL (
     SELECT e.data->>'tool' AS tool, CASE e.type WHEN 'tool_refused' THEN 'refused' ELSE e.data->>'status' END AS tool_status
      FROM agent_run_events e WHERE e.run_id=r.id AND (e.type='tool_refused' OR (e.type='tool_finished' AND e.data->>'status' <> 'ok'))
      ORDER BY e.seq DESC LIMIT 1) t ON true
), grouped AS (
  SELECT f.state, f.outcome_code, f.tool, f.tool_status, f.exit_code, count(*) AS runs, count(DISTINCT f.tenant_id) AS tenants,
    min(f.finished_at) AS first_seen, max(f.finished_at) AS last_seen, min(f.agent_version) AS first_version, max(f.agent_version) AS last_version,
    (array_agg(f.outcome_message ORDER BY f.finished_at DESC, f.id))[1] AS message,
    (array_agg(f.id::text ORDER BY f.finished_at DESC, f.id))[1:sqlc.arg(max_samples)::integer] AS run_ids
   FROM failed f GROUP BY f.state, f.outcome_code, f.tool, f.tool_status, f.exit_code
)
SELECT g.state, g.outcome_code::text AS outcome_code, g.tool::text AS tool, g.tool_status::text AS tool_status, g.exit_code, g.runs, g.tenants,
  g.first_seen::timestamptz AS first_seen, g.last_seen::timestamptz AS last_seen, g.first_version::integer AS first_version, g.last_version::integer AS last_version,
  g.message::text AS message, g.run_ids::text[] AS run_ids,
  (SELECT count(*) FROM agent_runs n WHERE n.account_id=sqlc.arg(account_id)::text::uuid AND n.agent_id=sqlc.arg(agent_id)::text::uuid
    AND n.queued_at > g.last_seen AND n.agent_version > g.last_version AND n.finished_at IS NOT NULL AND n.state <> 'cancelled'
    AND n.trigger NOT IN ('dev','test') AND NOT EXISTS (SELECT 1 FROM agent_run_fanout_members m WHERE m.run_id=n.id)) AS runs_since
 FROM grouped g ORDER BY g.runs DESC, g.last_seen DESC, g.state, g.outcome_code, g.tool, g.tool_status, g.exit_code LIMIT sqlc.arg(max_groups)::integer;

-- name: AgentRunFailureCounts :one
SELECT count(*) AS finished, count(*) FILTER (WHERE state <> 'succeeded') AS failed FROM agent_runs r
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND agent_id=sqlc.arg(agent_id)::text::uuid
  AND queued_at > now()-make_interval(days=>sqlc.arg(days)::integer) AND finished_at IS NOT NULL AND state <> 'cancelled' AND trigger NOT IN ('dev','test')
  AND NOT EXISTS (SELECT 1 FROM agent_run_fanout_members m WHERE m.run_id=r.id);

-- name: ListFailureSamples :many
-- The runs an explanation reads, newest first, with what made each untrusted.
SELECT r.id::text AS id, r.agent_version, r.trigger, r.state, coalesce(r.outcome_code, '')::text AS outcome_code,
  coalesce(r.outcome_message, '')::text AS outcome_message, r.finished_at,
  (r.input_untrusted OR r.github_repository IS NOT NULL OR s.taint_source IS NOT NULL)::boolean AS tainted
 FROM agent_runs r LEFT JOIN agent_run_capability_summaries s ON s.run_id=r.id
 WHERE r.account_id=sqlc.arg(account_id)::text::uuid AND r.id::text=ANY(sqlc.arg(run_ids)::text[])
 ORDER BY r.finished_at DESC, r.id;

-- name: ListFailureSampleEvents :many
-- A sample's last events, newest first, with the content still kept.
SELECT e.seq, e.type, e.data, e.created_at, coalesce(c.input, '')::text AS input, coalesce(c.output, '')::text AS output
 FROM agent_run_events e LEFT JOIN agent_run_event_contents c ON c.run_id=e.run_id AND c.seq=e.seq
   AND c.created_at > now() - make_interval(days=>sqlc.arg(retention_days)::integer)
 WHERE e.run_id=sqlc.arg(run_id)::text::uuid ORDER BY e.seq DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: ActiveFailureExplanation :one
SELECT r.id::text AS id FROM agent_run_failure_explanations l JOIN agent_runs r ON r.id=l.run_id
 WHERE l.account_id=sqlc.arg(account_id)::text::uuid AND l.agent_id=sqlc.arg(agent_id)::text::uuid AND l.group_id=sqlc.arg(group_id)::text
  AND r.finished_at IS NULL ORDER BY l.created_at DESC LIMIT 1;

-- name: CountFailureExplanationsToday :one
SELECT count(*)::integer FROM agent_run_failure_explanations
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND created_at >= date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC';

-- name: InsertFailureExplanation :exec
INSERT INTO agent_run_failure_explanations (run_id, account_id, agent_id, group_id, version, untrusted, had_content)
VALUES (sqlc.arg(run_id)::text::uuid, sqlc.arg(account_id)::text::uuid, sqlc.arg(agent_id)::text::uuid, sqlc.arg(group_id)::text,
  sqlc.arg(version)::integer, sqlc.arg(untrusted)::boolean, sqlc.arg(had_content)::boolean);

-- name: ListFailureExplanations :many
SELECT l.run_id::text AS run_id, l.group_id, l.version, l.untrusted, l.had_content, r.state, coalesce(r.outcome_code, '')::text AS outcome_code,
  coalesce(r.outcome_message, '')::text AS outcome_message, r.queued_at, r.running_at, r.finished_at, o.result,
  coalesce((SELECT v.prompt_template FROM agent_versions v WHERE v.agent_id=l.agent_id AND v.version=l.version), '')::text AS prompt_template,
  coalesce((SELECT sum(s.spent_millicents) FROM agent_run_ai_spend s WHERE s.run_id=l.run_id),0)::bigint AS spend_millicents,
  coalesce((SELECT bool_and(e.data->>'outcome'='error') FROM agent_run_events e WHERE e.run_id=l.run_id AND e.type='model_call'),false)::boolean AS model_failed
 FROM agent_run_failure_explanations l JOIN agent_runs r ON r.id=l.run_id LEFT JOIN agent_run_outputs o ON o.run_id=l.run_id
 WHERE l.account_id=sqlc.arg(account_id)::text::uuid AND l.agent_id=sqlc.arg(agent_id)::text::uuid AND l.group_id=sqlc.arg(group_id)::text
 ORDER BY l.created_at DESC, l.run_id DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: ClearFailureExplanationInputs :execrows
-- The samples' content was copied for the run only, so it goes with the run's
-- end and not with the run.
WITH done AS (
  UPDATE agent_run_failure_explanations SET inputs_cleared=true WHERE run_id IN (
    SELECT l.run_id FROM agent_run_failure_explanations l JOIN agent_runs r ON r.id=l.run_id
     WHERE NOT l.inputs_cleared AND r.finished_at IS NOT NULL ORDER BY l.created_at LIMIT sqlc.arg(max_rows)::integer)
  RETURNING run_id)
UPDATE agent_runs r SET inputs='{}' FROM done WHERE r.id=done.run_id;

-- name: ActivePromptFix :one
SELECT id::text AS id FROM agent_prompt_fixes
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND agent_id=sqlc.arg(agent_id)::text::uuid AND finished_at IS NULL;

-- name: CountPromptFixesToday :one
-- A fix that failed before any replay started does not count.
SELECT count(*)::integer FROM agent_prompt_fixes f
 WHERE f.account_id=sqlc.arg(account_id)::text::uuid AND f.created_at >= date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'
   AND (f.state <> 'failed' OR EXISTS (SELECT 1 FROM agent_prompt_fix_replays p WHERE p.fix_id=f.id AND p.replay_run_id IS NOT NULL));

-- name: ReplayableRuns :many
-- ADR-20261227160000 §3: runs that can start again from what they started
-- with, newest first: the named failed ones that a prompt can have caused, or
-- the last successful ones. The members of a fan-out all repeat one input.
SELECT r.id::text AS id FROM agent_runs r
 WHERE r.account_id=sqlc.arg(account_id)::text::uuid AND r.agent_id=sqlc.arg(agent_id)::text::uuid
   AND r.queued_at > now()-make_interval(days=>sqlc.arg(days)::integer) AND r.finished_at IS NOT NULL
   AND r.trigger NOT IN ('dev','test') AND NOT EXISTS (SELECT 1 FROM agent_run_continuations k WHERE k.run_id=r.id)
   AND NOT EXISTS (SELECT 1 FROM agent_run_fanout_members m WHERE m.run_id=r.id)
   AND CASE WHEN sqlc.arg(succeeded)::boolean THEN r.state='succeeded'
       ELSE r.id::text=ANY(sqlc.arg(run_ids)::text[]) AND (r.state IN ('timed_out','out_of_memory')
         OR (r.state='failed' AND r.exit_code IS NOT NULL AND coalesce(r.outcome_code, '')=ANY(sqlc.arg(outcomes)::text[]))) END
 ORDER BY r.queued_at DESC, r.id DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: InsertPromptFix :one
INSERT INTO agent_prompt_fixes (account_id, agent_id, explanation_run_id, group_id, base_version, prompt, untrusted, budget_millicents)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(agent_id)::text::uuid, sqlc.arg(explanation_run_id)::text::uuid, sqlc.arg(group_id)::text,
  sqlc.arg(base_version)::integer, sqlc.arg(prompt)::text, sqlc.arg(untrusted)::boolean, sqlc.arg(budget_millicents)::bigint)
RETURNING id::text;

-- name: InsertPromptFixReplays :exec
INSERT INTO agent_prompt_fix_replays (fix_id, position, past_run_id)
SELECT sqlc.arg(fix_id)::text::uuid, row_number() OVER ()::integer, x::uuid FROM unnest(sqlc.arg(run_ids)::text[]) AS x;

-- name: GetPromptFix :one
SELECT f.id::text AS id, f.account_id::text AS account_id, f.agent_id::text AS agent_id, a.name AS agent,
  coalesce((SELECT p.id::text FROM apps p WHERE p.id=a.app_id AND p.account_id=a.account_id AND p.status<>'deleted'), '')::text AS app_id,
  f.explanation_run_id::text AS explanation_run_id, f.group_id, f.base_version, f.prompt, f.state, f.detail, f.untrusted, f.budget_millicents,
  coalesce(f.pull_request_number, 0)::bigint AS pull_request_number, coalesce(f.pull_request_url, '')::text AS pull_request_url,
  coalesce(f.applied_version, 0)::integer AS applied_version, f.created_at, f.opening_at, f.finished_at
 FROM agent_prompt_fixes f JOIN agents a ON a.id=f.agent_id AND a.account_id=f.account_id
 WHERE f.id=sqlc.arg(id)::text::uuid AND f.account_id=sqlc.arg(account_id)::text::uuid AND f.agent_id=sqlc.arg(agent_id)::text::uuid;

-- name: ListPromptFixReplays :many
SELECT p.position, p.past_run_id::text AS past_run_id, r.state AS past_state, coalesce(p.replay_run_id::text, '')::text AS replay_run_id,
  p.capped, p.verdict, p.detail, p.changes,
  coalesce((SELECT sum(s.spent_millicents) FROM agent_run_ai_spend s WHERE s.run_id=p.replay_run_id),0)::bigint AS spend_millicents
 FROM agent_prompt_fix_replays p JOIN agent_runs r ON r.id=p.past_run_id
 WHERE p.fix_id=sqlc.arg(fix_id)::text::uuid ORDER BY p.position;

-- name: ListPromptFixes :many
SELECT id::text AS id FROM agent_prompt_fixes
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND agent_id=sqlc.arg(agent_id)::text::uuid
 ORDER BY created_at DESC, id DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: ClaimPromptFixes :many
UPDATE agent_prompt_fixes SET due_at=now()+make_interval(secs=>sqlc.arg(lease_seconds)::integer)
 WHERE id IN (SELECT f.id FROM agent_prompt_fixes f WHERE f.finished_at IS NULL AND f.due_at <= now()
   ORDER BY f.due_at LIMIT sqlc.arg(max_rows)::integer FOR UPDATE SKIP LOCKED)
RETURNING id::text AS id, account_id::text AS account_id, agent_id::text AS agent_id;

-- name: LockWaitingPromptFixReplay :one
SELECT p.position FROM agent_prompt_fix_replays p JOIN agent_prompt_fixes f ON f.id=p.fix_id
 WHERE p.fix_id=sqlc.arg(fix_id)::text::uuid AND p.position=sqlc.arg(position)::integer AND p.replay_run_id IS NULL AND p.verdict=''
   AND f.state='testing' FOR UPDATE;

-- name: StartPromptFixReplay :exec
UPDATE agent_prompt_fix_replays SET replay_run_id=sqlc.arg(run_id)::text::uuid, capped=sqlc.arg(capped)::boolean
 WHERE fix_id=sqlc.arg(fix_id)::text::uuid AND position=sqlc.arg(position)::integer;

-- name: JudgePromptFixReplay :exec
UPDATE agent_prompt_fix_replays SET verdict=sqlc.arg(verdict)::text, changes=sqlc.arg(changes)::integer, detail=sqlc.arg(detail)::text
 WHERE fix_id=sqlc.arg(fix_id)::text::uuid AND position=sqlc.arg(position)::integer AND verdict='';

-- name: WaitPromptFix :exec
UPDATE agent_prompt_fixes SET due_at=now()+make_interval(secs=>sqlc.arg(delay_seconds)::integer), detail=sqlc.arg(detail)::text
 WHERE id=sqlc.arg(id)::text::uuid AND finished_at IS NULL;

-- name: OpenPromptFix :exec
UPDATE agent_prompt_fixes SET state='opening', detail='', due_at=now(), opening_at=now() WHERE id=sqlc.arg(id)::text::uuid AND state='testing';

-- name: FinishPromptFix :exec
UPDATE agent_prompt_fixes SET state=sqlc.arg(state)::text, detail=sqlc.arg(detail)::text, finished_at=now(),
  pull_request_number=NULLIF(sqlc.arg(pull_request_number)::bigint, 0), pull_request_url=NULLIF(sqlc.arg(pull_request_url)::text, '')
 WHERE id=sqlc.arg(id)::text::uuid AND finished_at IS NULL;

-- name: LockReadyPromptFix :one
-- The number of the fix's pull request, or 0 for a draft.
SELECT coalesce(pull_request_number, 0)::bigint FROM agent_prompt_fixes WHERE id=sqlc.arg(id)::text::uuid AND state='ready' FOR UPDATE;

-- name: ApplyPromptFix :exec
UPDATE agent_prompt_fixes SET state='applied', applied_version=sqlc.arg(applied_version)::integer WHERE id=sqlc.arg(id)::text::uuid;

-- name: InsertPageLink :one
INSERT INTO agent_page_sessions (account_id,tenant_id,seller_name,scopes,link_sha256,expires_at)
 VALUES (sqlc.arg(account_id)::text::uuid,sqlc.arg(tenant_id)::text::uuid,sqlc.arg(seller_name)::text,sqlc.arg(scopes)::text[],
  sqlc.arg(link_sha256)::text,now()+make_interval(secs=>sqlc.arg(ttl_sec)::integer))
 RETURNING expires_at;

-- name: OpenPageLink :execrows
-- The link becomes the session in one statement, so it works once. With an
-- account, only its own links open; another's stays as it was. With a site, the
-- session is one of the widget on it.
UPDATE agent_page_sessions p SET link_sha256=NULL, session_sha256=sqlc.arg(session_sha256)::text, site=sqlc.narg(site)::text,
  expires_at=now()+make_interval(secs=>sqlc.arg(ttl_sec)::integer)
 FROM platform_tenants t
 WHERE p.link_sha256=sqlc.arg(link_sha256)::text AND p.expires_at>now()
 AND (sqlc.narg(account_id)::text IS NULL OR p.account_id=sqlc.narg(account_id)::text::uuid)
 AND t.id=p.tenant_id AND t.account_id=p.account_id AND t.status='active';

-- name: GetPageSession :one
-- A widget session ends with its site's place on the list, and a visitor's
-- also when the seller stops visitors or moves them to another plan.
SELECT p.id::text AS id,p.account_id::text AS account_id,p.tenant_id::text AS tenant_id,t.name AS tenant_name,p.seller_name,p.scopes,p.expires_at,
  COALESCE(p.site,'')::text AS site,p.visitor,COALESCE(p.conversation_id::text,'')::text AS conversation_id,
  (CASE WHEN p.visitor THEN w.visitor_messages ELSE 0 END)::integer AS visitor_messages
 FROM agent_page_sessions p JOIN platform_tenants t ON t.id=p.tenant_id AND t.account_id=p.account_id
  LEFT JOIN agent_widgets w ON w.account_id=p.account_id AND p.site=ANY(w.sites)
   AND (NOT p.visitor OR (w.visitor_messages>0 AND w.visitor_tenant_id=p.tenant_id))
 WHERE p.session_sha256=sqlc.arg(session_sha256)::text AND p.expires_at>now() AND t.status='active'
 AND (p.site IS NULL OR w.account_id IS NOT NULL);

-- name: DeletePageSession :exec
DELETE FROM agent_page_sessions WHERE session_sha256=sqlc.arg(session_sha256)::text;

-- name: DeleteTenantPageSessions :execrows
DELETE FROM agent_page_sessions WHERE account_id=sqlc.arg(account_id)::text::uuid AND tenant_id=sqlc.arg(tenant_id)::text::uuid;

-- name: DeleteExpiredPageSessions :exec
DELETE FROM agent_page_sessions WHERE id IN (
 SELECT e.id FROM agent_page_sessions e WHERE e.expires_at<=now() ORDER BY e.expires_at LIMIT 100 FOR UPDATE SKIP LOCKED);

-- ADR-20261225073835 slice 1: missions without a hosted root, participants,
-- tasks and their threads. Every write takes the mission row lock first.

-- name: InsertRootlessAgentMission :one
INSERT INTO agent_missions (account_id, org_id, root_app, root_thread, root_call, title, max_depth, max_threads, max_handoffs,
 max_jobs, allow_revisits, created_at, deadline_at, budget_cents, started_by, started_key, started_name)
VALUES (sqlc.arg(account_id), sqlc.narg(org_id), '', '-', '-', sqlc.arg(title), sqlc.arg(max_depth), sqlc.arg(max_threads),
 sqlc.arg(max_handoffs), sqlc.arg(max_jobs), sqlc.arg(allow_revisits), sqlc.arg(created_at), sqlc.arg(deadline_at),
 sqlc.arg(budget_cents), sqlc.arg(started_by), sqlc.narg(started_key), sqlc.arg(started_name))
RETURNING *;

-- name: AgentMissionMemberRole :one
-- A person's live role in a shared organization; no row for anyone else.
SELECT om.role FROM org_memberships om JOIN orgs o ON o.id = om.org_id AND NOT o.personal_org AND NOT o.deleted_pending
 WHERE om.org_id = sqlc.arg(org_id) AND om.account_id = sqlc.arg(account_id) AND om.removed_at IS NULL;

-- name: AgentMissionAccountEmail :one
SELECT email FROM accounts WHERE id = $1;

-- name: ListReadableAgentMissions :many
-- What a caller may read, newest first: a key only the missions it takes
-- part in, a person also their account's and their organizations'.
SELECT m.* FROM agent_missions m
 WHERE (sqlc.arg(owner)::boolean AND m.account_id = sqlc.arg(account_id)
  OR sqlc.arg(person)::boolean AND m.org_id IN (SELECT om.org_id FROM org_memberships om JOIN orgs o ON o.id = om.org_id AND NOT o.personal_org
      AND NOT o.deleted_pending WHERE om.account_id = sqlc.arg(account_id) AND om.removed_at IS NULL)
  OR sqlc.narg(key_principal)::uuid IS NOT NULL AND EXISTS (SELECT 1 FROM agent_mission_participants p
      WHERE p.mission_id = m.id AND p.key_principal = sqlc.narg(key_principal) AND p.kind = 'key' AND p.removed_at IS NULL
      AND (p.account_id = m.account_id OR EXISTS (SELECT 1 FROM api_keys k WHERE k.runs_principal_id = p.key_principal AND k.org_id = m.org_id)
       OR EXISTS (SELECT 1 FROM org_memberships om
      WHERE om.org_id = m.org_id AND om.account_id = p.account_id AND om.removed_at IS NULL AND om.role IN ('owner', 'admin', 'developer')))))
 AND (sqlc.arg(state_filter)::text = ''
  OR sqlc.arg(state_filter)::text = 'open' AND m.state = 'open' AND m.deadline_at > sqlc.arg(as_of)::timestamptz
  OR sqlc.arg(state_filter)::text = 'expired' AND (m.state = 'expired' OR m.state = 'open' AND m.deadline_at <= sqlc.arg(as_of)::timestamptz)
  OR sqlc.arg(state_filter)::text IN ('finished', 'cancelled') AND m.state = sqlc.arg(state_filter)::text)
 AND (sqlc.narg(before)::uuid IS NULL OR (m.created_at, m.id) < (SELECT b.created_at, b.id FROM agent_missions b WHERE b.id = sqlc.narg(before)::uuid))
 ORDER BY m.created_at DESC, m.id DESC
 LIMIT sqlc.arg(max_rows)::integer;

-- name: InsertAgentMissionParticipant :one
INSERT INTO agent_mission_participants (mission_id, name, kind, account_id, key_principal, app_id, added_by, joined_at)
VALUES (sqlc.arg(mission_id), sqlc.arg(name), sqlc.arg(kind), sqlc.arg(account_id), sqlc.narg(key_principal), sqlc.narg(app_id),
 sqlc.arg(added_by), sqlc.arg(joined_at))
RETURNING *;

-- name: AgentMissionParticipants :many
SELECT * FROM agent_mission_participants WHERE mission_id = $1 AND removed_at IS NULL ORDER BY joined_at, name;

-- name: RemoveAgentMissionParticipant :exec
UPDATE agent_mission_participants SET removed_at = sqlc.arg(as_of)::timestamptz WHERE id = sqlc.arg(id) AND removed_at IS NULL;

-- name: AgentMissionInviteKey :one
-- A live key the inviter's account or the mission's organization holds.
SELECT k.id, k.account_id, k.runs_principal_id, coalesce(k.label, '')::text AS label FROM api_keys k
 WHERE k.id = sqlc.arg(id) AND k.status IN ('active', 'grace') AND (k.expires_at IS NULL OR k.expires_at > sqlc.arg(as_of)::timestamptz)
 AND (k.account_id = sqlc.arg(account_id) OR k.org_id = sqlc.narg(org_id));

-- name: AgentMissionKeyBelongs :one
-- Whether a key of another account may still take part: the mission's
-- organization holds it, or the person it belongs to still works there.
-- Removing a member revokes the organization's keys, not their own.
SELECT (EXISTS (SELECT 1 FROM api_keys k WHERE k.runs_principal_id = sqlc.arg(key_principal)::uuid AND k.org_id = sqlc.narg(org_id)::uuid)
 OR EXISTS (SELECT 1 FROM org_memberships om WHERE om.org_id = sqlc.narg(org_id) AND om.account_id = sqlc.arg(account_id)::uuid
  AND om.removed_at IS NULL AND om.role IN ('owner', 'admin', 'developer')))::boolean AS belongs;

-- name: AgentMissionInviteApp :one
-- Only the mission's account pays for its work, so only its apps take part.
SELECT a.id, a.account_id, a.slug FROM apps a
 WHERE a.slug = sqlc.arg(slug) AND a.status <> 'deleted' AND a.preview_of_slug IS NULL
 AND a.account_id = sqlc.arg(account_id);

-- name: InsertAgentMissionTask :one
WITH n AS (UPDATE agent_missions SET tasks = tasks + 1 WHERE id = sqlc.arg(mission_id) RETURNING tasks)
INSERT INTO agent_mission_tasks (mission_id, number, title, brief, labels, needs, assignee_id, result_schema, output_files, state, created_by,
 created_by_name, created_at, updated_at, added_by_task, needs_plans, plan, reviews, approve, max_rounds)
SELECT sqlc.arg(mission_id), n.tasks, sqlc.arg(title), sqlc.arg(brief), sqlc.arg(labels)::text[], sqlc.arg(needs)::integer[],
 sqlc.narg(assignee_id), sqlc.narg(result_schema), sqlc.arg(output_files)::text[], sqlc.arg(state), sqlc.arg(created_by), sqlc.arg(created_by_name),
 sqlc.arg(created_at), sqlc.arg(created_at), sqlc.narg(added_by_task), sqlc.arg(needs_plans)::integer[], sqlc.narg(plan)::jsonb,
 sqlc.narg(reviews), sqlc.narg(approve)::jsonb, sqlc.arg(max_rounds) FROM n
RETURNING *;

-- name: AgentMissionTask :one
SELECT * FROM agent_mission_tasks WHERE mission_id = $1 AND number = $2;

-- name: AgentMissionTasks :many
SELECT * FROM agent_mission_tasks WHERE mission_id = sqlc.arg(mission_id) AND number > sqlc.arg(after)
 AND (sqlc.arg(state_filter)::text = '' OR state = sqlc.arg(state_filter)) AND labels @> sqlc.arg(labels)::text[]
 ORDER BY number LIMIT sqlc.arg(max_rows)::integer;

-- name: AgentMissionTaskCounts :many
SELECT state, count(*)::integer AS tasks FROM agent_mission_tasks WHERE mission_id = $1 GROUP BY state;

-- name: AgentMissionUnmetNeeds :one
-- How many of these tasks are not done, and how many do not exist. A
-- planner in plans counts with every task it added.
SELECT (count(*) FILTER (WHERE t.number IS NOT NULL AND t.state <> 'done')
  + (SELECT count(*) FROM agent_mission_tasks p WHERE p.mission_id = sqlc.arg(mission_id) AND p.state <> 'done'
     AND (p.number = ANY(sqlc.arg(plans)::integer[]) OR p.added_by_task = ANY(sqlc.arg(plans)))))::integer AS open,
 count(*) FILTER (WHERE t.number IS NULL)::integer AS missing
 FROM unnest(sqlc.arg(needs)::integer[]) AS n(number)
 LEFT JOIN agent_mission_tasks t ON t.mission_id = sqlc.arg(mission_id) AND t.number = n.number;

-- name: NextAgentMissionTask :one
-- The oldest ready task a participant may claim: its number when given, or
-- one with every label. The mission row lock keeps two claimers apart.
SELECT * FROM agent_mission_tasks t WHERE t.mission_id = sqlc.arg(mission_id) AND t.state = 'ready'
 AND (sqlc.arg(number)::integer = 0 OR t.number = sqlc.arg(number)) AND t.labels @> sqlc.arg(labels)::text[]
 AND (t.assignee_id IS NULL AND NOT sqlc.arg(assigned_only)::boolean OR t.assignee_id = sqlc.arg(participant_id)::uuid)
 ORDER BY (t.assignee_id IS NULL), t.number LIMIT 1;

-- name: ClaimAgentMissionTask :one
UPDATE agent_mission_tasks SET state = 'claimed', claim_number = claim_number + 1, claimed_by = sqlc.arg(participant_id),
 claim_hash = sqlc.arg(claim_hash), lease_until = sqlc.arg(lease_until), updated_at = sqlc.arg(as_of)::timestamptz
 WHERE mission_id = sqlc.arg(mission_id) AND number = sqlc.arg(number) AND state = 'ready'
 RETURNING *;

-- name: InsertAgentMissionTaskClaim :exec
INSERT INTO agent_mission_task_claims (mission_id, number, claim_number, participant_id, participant, claimed_at)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: RenewAgentMissionTask :one
UPDATE agent_mission_tasks SET lease_until = sqlc.arg(lease_until), updated_at = sqlc.arg(as_of)::timestamptz
 WHERE mission_id = sqlc.arg(mission_id) AND number = sqlc.arg(number) AND state = 'claimed'
 RETURNING *;

-- name: SetAgentMissionTaskState :one
-- Every state but 'claimed'. Leaving a claim drops its token; reopening
-- clears the result and the attempts.
UPDATE agent_mission_tasks SET state = sqlc.arg(state), claimed_by = NULL, claim_hash = NULL, lease_until = NULL,
 attempts = CASE WHEN sqlc.arg(reopen)::boolean THEN 0 ELSE attempts + sqlc.arg(used_attempts)::integer END,
 result = CASE WHEN sqlc.arg(state) = 'done' THEN sqlc.narg(result)::jsonb WHEN sqlc.arg(reopen) THEN NULL ELSE result END,
 finished_at = CASE WHEN sqlc.arg(state) IN ('done', 'failed', 'cancelled') THEN sqlc.arg(as_of)::timestamptz END,
 updated_at = sqlc.arg(as_of)
 WHERE mission_id = sqlc.arg(mission_id) AND number = sqlc.arg(number)
 RETURNING *;

-- name: EndAgentMissionTaskClaim :exec
UPDATE agent_mission_task_claims SET ended_at = sqlc.arg(as_of)::timestamptz, outcome = sqlc.arg(outcome)
 WHERE mission_id = sqlc.arg(mission_id) AND number = sqlc.arg(number) AND claim_number = sqlc.arg(claim_number) AND ended_at IS NULL;

-- name: AgentMissionTaskClaims :many
SELECT * FROM agent_mission_task_claims WHERE mission_id = $1 AND number = $2 ORDER BY claim_number;

-- name: ReportAgentMissionTaskCost :one
-- The claim's total so far, which only grows. added is what this report adds.
WITH before AS (
 SELECT c.reported_millicents FROM agent_mission_task_claims c
  WHERE c.mission_id = sqlc.arg(mission_id) AND c.number = sqlc.arg(number) AND c.claim_number = sqlc.arg(claim_number) FOR UPDATE)
UPDATE agent_mission_task_claims c SET reported_millicents = greatest(coalesce(c.reported_millicents, 0), sqlc.arg(millicents)::bigint)
 FROM before
 WHERE c.mission_id = sqlc.arg(mission_id) AND c.number = sqlc.arg(number) AND c.claim_number = sqlc.arg(claim_number)
 RETURNING (c.reported_millicents - coalesce(before.reported_millicents, 0))::bigint AS added;

-- name: AgentMissionReportedCosts :many
-- Reported cost per participant, and how many ended claims reported none.
SELECT c.participant, coalesce(sum(c.reported_millicents), 0)::bigint AS millicents,
 count(*) FILTER (WHERE c.reported_millicents IS NULL AND c.ended_at IS NOT NULL AND c.run_id IS NULL)::integer AS unreported
 FROM agent_mission_task_claims c WHERE c.mission_id = $1 GROUP BY c.participant ORDER BY c.participant;

-- name: DueAgentMissionTaskClaims :many
-- Missions with a claim to end: its lease ran out, or its holder may no
-- longer take part (a revoked key, a person who left the organization).
SELECT DISTINCT t.mission_id FROM agent_mission_tasks t
 JOIN agent_missions m ON m.id = t.mission_id
 LEFT JOIN agent_mission_participants p ON p.id = t.claimed_by
 WHERE t.state = 'claimed' AND (t.lease_until <= sqlc.arg(as_of)::timestamptz
  OR p.kind = 'key' AND NOT EXISTS (SELECT 1 FROM api_keys k WHERE k.runs_principal_id = p.key_principal
      AND k.status IN ('active', 'grace') AND (k.expires_at IS NULL OR k.expires_at > sqlc.arg(as_of)))
  OR p.kind IN ('person', 'profile', 'key') AND p.account_id <> m.account_id AND NOT EXISTS (SELECT 1 FROM org_memberships om
      WHERE om.org_id = m.org_id AND om.account_id = p.account_id AND om.removed_at IS NULL AND om.role IN ('owner', 'admin', 'developer'))
      AND NOT (p.kind = 'key' AND EXISTS (SELECT 1 FROM api_keys k WHERE k.runs_principal_id = p.key_principal AND k.org_id = m.org_id)))
 LIMIT 100;

-- name: AgentMissionStaleTaskClaims :many
-- One mission's claims to end; lapsed marks a lease that ran out.
SELECT sqlc.embed(t), (t.lease_until <= sqlc.arg(as_of)::timestamptz)::boolean AS lapsed FROM agent_mission_tasks t
 JOIN agent_missions m ON m.id = t.mission_id
 LEFT JOIN agent_mission_participants p ON p.id = t.claimed_by
 WHERE t.mission_id = sqlc.arg(mission_id) AND t.state = 'claimed' AND (t.lease_until <= sqlc.arg(as_of)
  OR p.kind = 'key' AND NOT EXISTS (SELECT 1 FROM api_keys k WHERE k.runs_principal_id = p.key_principal
      AND k.status IN ('active', 'grace') AND (k.expires_at IS NULL OR k.expires_at > sqlc.arg(as_of)))
  OR p.kind IN ('person', 'profile', 'key') AND p.account_id <> m.account_id AND NOT EXISTS (SELECT 1 FROM org_memberships om
      WHERE om.org_id = m.org_id AND om.account_id = p.account_id AND om.removed_at IS NULL AND om.role IN ('owner', 'admin', 'developer'))
      AND NOT (p.kind = 'key' AND EXISTS (SELECT 1 FROM api_keys k WHERE k.runs_principal_id = p.key_principal AND k.org_id = m.org_id)))
 ORDER BY t.number;

-- name: AgentMissionTasksClaimedBy :many
SELECT * FROM agent_mission_tasks WHERE mission_id = sqlc.arg(mission_id) AND state = 'claimed' AND claimed_by = sqlc.arg(participant_id)::uuid ORDER BY number;

-- name: OpenAgentMissionTasks :many
SELECT * FROM agent_mission_tasks WHERE mission_id = $1 AND state IN ('waiting', 'ready', 'claimed', 'blocked') ORDER BY number;

-- name: ReadyAgentMissionDependents :many
-- Waiting tasks that need this one, or the plan it belongs to, and whose
-- every need is now done.
SELECT * FROM agent_mission_tasks t WHERE t.mission_id = sqlc.arg(mission_id) AND t.state = 'waiting'
 AND (sqlc.arg(number)::integer = ANY(t.needs) OR sqlc.arg(number) = ANY(t.needs_plans) OR sqlc.arg(added_by_task)::integer = ANY(t.needs_plans))
 AND NOT EXISTS (SELECT 1 FROM agent_mission_tasks d WHERE d.mission_id = t.mission_id AND d.state <> 'done'
  AND (d.number = ANY(t.needs) OR d.number = ANY(t.needs_plans) OR d.added_by_task = ANY(t.needs_plans)))
 ORDER BY t.number;

-- name: InsertAgentMissionTaskMessage :one
WITH s AS (UPDATE agent_missions SET task_seq = task_seq + 1, task_posts = task_posts + CASE WHEN sqlc.arg(state)::text = '' THEN 1 ELSE 0 END
  WHERE id = sqlc.arg(mission_id) RETURNING task_seq)
INSERT INTO agent_mission_task_messages (mission_id, seq, number, kind, state, author_id, author, author_kind, body, created_at)
SELECT sqlc.arg(mission_id), s.task_seq, sqlc.arg(number), sqlc.arg(kind), sqlc.arg(state), sqlc.narg(author_id), sqlc.arg(author),
 sqlc.arg(author_kind), sqlc.arg(body), sqlc.arg(created_at) FROM s
RETURNING *;

-- name: AgentMissionTaskMessages :many
-- number 0 reads the whole mission's messages.
SELECT * FROM agent_mission_task_messages WHERE mission_id = sqlc.arg(mission_id) AND (sqlc.arg(number)::integer = 0 OR number = sqlc.arg(number))
 AND seq > sqlc.arg(after_seq) ORDER BY seq LIMIT sqlc.arg(max_rows)::integer;

-- name: RedactAgentMissionTaskMessage :one
-- A state change someone gave a text to can be redacted; its state stays.
UPDATE agent_mission_task_messages SET body = '', redacted_at = coalesce(redacted_at, sqlc.arg(as_of)::timestamptz),
 redacted_by = CASE WHEN redacted_at IS NULL THEN sqlc.arg(redacted_by) ELSE redacted_by END
 WHERE mission_id = sqlc.arg(mission_id) AND number = sqlc.arg(number) AND seq = sqlc.arg(seq)
 AND (kind <> 'state' OR author_id IS NOT NULL AND (body <> '' OR redacted_at IS NOT NULL))
 RETURNING *;

-- name: ClearRedactedAgentMissionTaskResult :exec
-- A result is stored on its task too, by the newest message that finished it.
UPDATE agent_mission_tasks t SET result = NULL WHERE t.mission_id = sqlc.arg(mission_id) AND t.number = sqlc.arg(number)
 AND sqlc.arg(seq)::bigint = (SELECT max(x.seq) FROM agent_mission_task_messages x
  WHERE x.mission_id = t.mission_id AND x.number = t.number AND x.state = 'done');

-- name: AgentMissionFeedEvents :many
-- Mission events old enough that no earlier one can still be uncommitted.
SELECT * FROM agent_mission_events WHERE mission_id = sqlc.arg(mission_id) AND id > sqlc.arg(after_id) AND NOT outside
 AND at <= sqlc.arg(settled_before)::timestamptz
 ORDER BY id LIMIT sqlc.arg(max_rows)::integer;

-- name: AddAgentMissionReportedSpend :one
UPDATE agent_missions SET spent_millicents = spent_millicents + sqlc.arg(added)::bigint,
 budget_reached_at = CASE WHEN spent_millicents + sqlc.arg(added) >= budget_cents * 1000 THEN coalesce(budget_reached_at, sqlc.arg(as_of)::timestamptz) ELSE budget_reached_at END
 WHERE id = sqlc.arg(id) AND state = 'open'
 RETURNING *;

-- name: CancelOpenAgentMissionTasks :exec
-- An ended mission cancels its open tasks and ends their claims, with one
-- state message each.
WITH open AS (
 SELECT t.number, t.claim_number, row_number() OVER (ORDER BY t.number) AS n, count(*) OVER () AS total FROM agent_mission_tasks t
  WHERE t.mission_id = sqlc.arg(mission_id) AND t.state IN ('waiting', 'ready', 'claimed', 'blocked')
), ended AS (
 UPDATE agent_mission_task_claims c SET ended_at = sqlc.arg(as_of)::timestamptz, outcome = 'cancelled' FROM open
  WHERE c.mission_id = sqlc.arg(mission_id) AND c.number = open.number AND c.claim_number = open.claim_number AND c.ended_at IS NULL
), cancelled AS (
 UPDATE agent_mission_tasks t SET state = 'cancelled', claimed_by = NULL, claim_hash = NULL, lease_until = NULL,
  finished_at = sqlc.arg(as_of), updated_at = sqlc.arg(as_of) FROM open
  WHERE t.mission_id = sqlc.arg(mission_id) AND t.number = open.number
), bump AS (
 UPDATE agent_missions SET task_seq = task_seq + (SELECT count(*) FROM open) WHERE id = sqlc.arg(mission_id) RETURNING task_seq
)
INSERT INTO agent_mission_task_messages (mission_id, seq, number, kind, state, author, author_kind, body, created_at)
SELECT sqlc.arg(mission_id), bump.task_seq - open.total + open.n, open.number, 'state', 'cancelled', 'gregale', 'platform',
 sqlc.arg(reason)::text, sqlc.arg(as_of) FROM open, bump;

-- name: ClearAgentMissionTaskAssignee :exec
-- Tasks held for a removed participant are open to the others.
UPDATE agent_mission_tasks SET assignee_id = NULL WHERE mission_id = sqlc.arg(mission_id) AND assignee_id = sqlc.arg(participant_id)::uuid;

-- name: AgentMissionOrgForStart :one
-- The shared organization a person may start missions in, by slug.
SELECT o.id FROM orgs o JOIN org_memberships om ON om.org_id = o.id AND om.removed_at IS NULL AND om.role IN ('owner', 'admin', 'developer')
 WHERE o.slug = sqlc.arg(slug) AND om.account_id = sqlc.arg(account_id) AND NOT o.personal_org AND NOT o.deleted_pending;

-- Slice 2 (ADR-20261225073835 §7): hosted threads that follow tasks.
-- name: UpsertAgentMissionTaskSubscription :exec
-- A thread follows a mission's tasks once; subscribing again replaces what
-- it follows, and starts after the newest message.
INSERT INTO agent_mission_task_subscriptions (mission_id, endpoint_id, thread_id, app_id, account_id, issuer_org, issuer_account,
 issuer_revision, issued_at, tool_call_id, states, labels, notified_seq, due_seq, created_at)
VALUES (sqlc.arg(mission_id), sqlc.arg(endpoint_id), sqlc.arg(thread_id), sqlc.arg(app_id), sqlc.arg(account_id), sqlc.arg(issuer_org),
 sqlc.arg(issuer_account), sqlc.arg(issuer_revision), sqlc.arg(issued_at), sqlc.arg(tool_call_id), sqlc.arg(states)::text[],
 sqlc.arg(labels)::text[], sqlc.arg(last_seq), sqlc.arg(last_seq), sqlc.arg(at))
ON CONFLICT (mission_id, endpoint_id, thread_id) DO UPDATE SET app_id = excluded.app_id, account_id = excluded.account_id,
 issuer_org = excluded.issuer_org, issuer_account = excluded.issuer_account, issuer_revision = excluded.issuer_revision,
 issued_at = excluded.issued_at, tool_call_id = excluded.tool_call_id, states = excluded.states, labels = excluded.labels,
 notified_seq = excluded.notified_seq, due_seq = excluded.due_seq, due_task = 0, due_state = '', next_attempt_at = NULL;

-- name: DueAgentMissionTaskSubscriptions :exec
-- A task changed: wake the threads that follow it, except the one that
-- changed it. A ready task assigned to someone else wakes nobody.
UPDATE agent_mission_task_subscriptions s SET due_seq = sqlc.arg(seq), due_task = t.number, due_state = sqlc.arg(state),
 next_attempt_at = coalesce(s.next_attempt_at, sqlc.arg(as_of)::timestamptz)
 FROM agent_mission_tasks t
 WHERE s.mission_id = sqlc.arg(mission_id) AND t.mission_id = s.mission_id AND t.number = sqlc.arg(number)
 AND sqlc.arg(state)::text = ANY(s.states) AND t.labels @> s.labels
 AND NOT (s.endpoint_id = sqlc.narg(endpoint_id)::uuid AND s.thread_id = sqlc.arg(thread_id)::text) IS TRUE
 AND (sqlc.arg(state) <> 'ready' OR t.assignee_id IS NULL OR EXISTS (SELECT 1 FROM agent_mission_participants p
      WHERE p.id = t.assignee_id AND p.app_id = s.app_id AND p.removed_at IS NULL));

-- name: ClaimAgentMissionTaskWakeups :many
-- Lease due wake-ups of open missions. A closed mission's are dropped.
WITH closed AS (
 UPDATE agent_mission_task_subscriptions s SET next_attempt_at = NULL FROM agent_missions m
  WHERE m.id = s.mission_id AND s.next_attempt_at IS NOT NULL AND m.state <> 'open'
), due AS (
 SELECT s.mission_id, s.endpoint_id, s.thread_id FROM agent_mission_task_subscriptions s
  JOIN agent_missions m ON m.id = s.mission_id AND m.state = 'open'
  WHERE s.next_attempt_at <= sqlc.arg(as_of)::timestamptz
  ORDER BY s.next_attempt_at LIMIT sqlc.arg(max_rows)::integer FOR UPDATE OF s SKIP LOCKED
)
UPDATE agent_mission_task_subscriptions s SET next_attempt_at = sqlc.arg(as_of)::timestamptz + interval '30 seconds'
 FROM due d WHERE s.mission_id = d.mission_id AND s.endpoint_id = d.endpoint_id AND s.thread_id = d.thread_id
 RETURNING s.*, EXISTS (SELECT 1 FROM agent_mission_participants p WHERE p.mission_id = s.mission_id AND p.app_id = s.app_id
  AND p.removed_at IS NULL)::boolean AS participates;

-- name: MarkAgentMissionTaskWakeup :exec
-- A change that arrived during delivery keeps the wake-up due.
UPDATE agent_mission_task_subscriptions SET notified_seq = sqlc.arg(seq),
 next_attempt_at = CASE WHEN due_seq > sqlc.arg(seq) THEN sqlc.arg(as_of)::timestamptz END
 WHERE mission_id = sqlc.arg(mission_id) AND endpoint_id = sqlc.arg(endpoint_id) AND thread_id = sqlc.arg(thread_id)
 AND notified_seq <= sqlc.arg(seq);

-- name: DeleteAgentMissionTaskSubscription :exec
DELETE FROM agent_mission_task_subscriptions WHERE mission_id = $1 AND endpoint_id = $2 AND thread_id = $3;

-- Slice 3 (ADR-20261225073835 §5): hosted agent runs as workers.
-- name: UpsertAgentMissionWorker :exec
-- Adding a worker again replaces its settings and starts it again.
INSERT INTO agent_mission_workers (participant_id, mission_id, account_id, agent, labels, max_runs, next_attempt_at, created_at, agent_version, assigned_only)
VALUES (sqlc.arg(participant_id), sqlc.arg(mission_id), sqlc.arg(account_id), sqlc.arg(agent), sqlc.arg(labels)::text[],
 sqlc.arg(max_runs), sqlc.arg(at), sqlc.arg(at), sqlc.arg(agent_version), sqlc.arg(assigned_only))
ON CONFLICT (participant_id) DO UPDATE SET agent = excluded.agent, labels = excluded.labels, max_runs = excluded.max_runs,
 next_attempt_at = excluded.next_attempt_at, stopped_reason = '',
 -- A person who starts a team's worker again gets the agent as it is now.
 agent_version = excluded.agent_version;

-- name: AgentMissionWorkers :many
SELECT * FROM agent_mission_workers WHERE mission_id = $1;

-- name: AgentMissionTeamDeclares :one
-- Whether the team that started a mission has this agent as a member, also
-- one that was removed from the mission.
SELECT EXISTS (SELECT 1 FROM agent_mission_workers WHERE mission_id = sqlc.arg(mission_id) AND agent = sqlc.arg(agent) AND assigned_only)::boolean AS declares;

-- name: AgentMissionWorkerAgent :one
-- An agent the mission's own account has and may run.
SELECT name FROM agents WHERE account_id = sqlc.arg(account_id) AND name = sqlc.arg(name) AND deleted_at IS NULL;

-- name: DueAgentMissionWorkers :many
-- Workers that could take a task now, or have a claim whose run was never
-- started. The attempt time is moved on so other hosts skip them.
WITH due AS (
 SELECT w.participant_id FROM agent_mission_workers w
  JOIN agent_missions m ON m.id = w.mission_id AND m.state = 'open' AND m.deadline_at > sqlc.arg(as_of)::timestamptz
  JOIN agent_mission_participants p ON p.id = w.participant_id AND p.removed_at IS NULL
  WHERE w.stopped_reason = '' AND w.next_attempt_at <= sqlc.arg(as_of)
  AND (EXISTS (SELECT 1 FROM agent_mission_tasks t WHERE t.mission_id = w.mission_id AND t.state = 'claimed' AND t.claimed_by = w.participant_id
        AND EXISTS (SELECT 1 FROM agent_mission_task_claims c WHERE c.mission_id = t.mission_id AND c.number = t.number
         AND c.claim_number = t.claim_number AND c.run_id IS NULL))
   OR m.budget_reached_at IS NULL AND EXISTS (SELECT 1 FROM agent_mission_tasks t WHERE t.mission_id = w.mission_id AND t.state = 'ready'
        AND t.labels @> w.labels AND (t.assignee_id IS NULL AND NOT w.assigned_only OR t.assignee_id = w.participant_id))
    AND (SELECT count(*) FROM agent_mission_tasks t WHERE t.mission_id = w.mission_id AND t.state = 'claimed' AND t.claimed_by = w.participant_id) < w.max_runs)
  ORDER BY w.next_attempt_at LIMIT sqlc.arg(max_rows)::integer FOR UPDATE OF w SKIP LOCKED
)
UPDATE agent_mission_workers w SET next_attempt_at = sqlc.arg(as_of)::timestamptz + make_interval(secs => sqlc.arg(hold_seconds)::double precision)
 FROM due WHERE w.participant_id = due.participant_id
 RETURNING w.*;

-- name: SetAgentMissionWorkerAttempt :exec
UPDATE agent_mission_workers SET next_attempt_at = sqlc.arg(next_attempt_at), stopped_reason = sqlc.arg(stopped_reason)
 WHERE participant_id = sqlc.arg(participant_id);

-- name: AgentMissionClaimsWithoutRun :many
SELECT c.* FROM agent_mission_task_claims c JOIN agent_mission_tasks t ON t.mission_id = c.mission_id AND t.number = c.number AND t.claim_number = c.claim_number
 WHERE c.mission_id = sqlc.arg(mission_id) AND c.participant_id = sqlc.arg(participant_id) AND c.ended_at IS NULL AND c.run_id IS NULL
 AND t.state = 'claimed' ORDER BY c.number;

-- name: LinkAgentMissionTaskRun :execrows
UPDATE agent_mission_task_claims SET run_id = sqlc.arg(run_id), run_budget_millicents = sqlc.arg(budget_millicents), run_open = true
 WHERE mission_id = sqlc.arg(mission_id) AND number = sqlc.arg(number) AND claim_number = sqlc.arg(claim_number)
 AND ended_at IS NULL AND run_id IS NULL;

-- name: OpenAgentMissionTaskRuns :many
-- Runs of claims that may still be running, longest claimed first.
SELECT c.mission_id, c.number, c.claim_number, c.participant_id, r.id AS run_id, r.account_id, r.state,
 coalesce(r.outcome_code, '')::text AS outcome_code, coalesce(r.outcome_message, '')::text AS outcome_message,
 (c.ended_at IS NOT NULL)::boolean AS ended, t.lease_until, coalesce(s.mission_refusal, '')::text AS mission_refusal
 FROM agent_mission_task_claims c JOIN agent_runs r ON r.id = c.run_id
 LEFT JOIN agent_run_ai_spend s ON s.run_id = c.run_id
 JOIN agent_mission_tasks t ON t.mission_id = c.mission_id AND t.number = c.number
 WHERE c.run_open AND (c.ended_at IS NOT NULL OR r.state IN ('succeeded', 'failed', 'timed_out', 'out_of_memory', 'cancelled')
  OR t.lease_until < sqlc.arg(renew_before)::timestamptz)
 ORDER BY c.claimed_at LIMIT sqlc.arg(max_rows)::integer;

-- name: CloseAgentMissionTaskRun :exec
UPDATE agent_mission_task_claims SET run_open = false WHERE run_id = sqlc.arg(run_id)::uuid;

-- name: AgentMissionTaskTaint :one
-- Whether a run that reads the task reads text Gregale can't vouch for: a
-- brief, message, file or needed result by anyone but a person or a hosted
-- run that read nothing untrusted, or inputs of a team that an event started.
SELECT (EXISTS (
  SELECT 1 FROM agent_mission_teams g WHERE g.mission_id = sqlc.arg(mission_id) AND g.untrusted)
 OR EXISTS (
  SELECT 1 FROM agent_mission_tasks t JOIN agent_mission_participants p ON p.id = t.created_by
   WHERE t.mission_id = sqlc.arg(mission_id) AND (t.number = sqlc.arg(number) OR t.number = ANY(sqlc.arg(needs)::integer[]))
   AND p.kind IN ('profile', 'key', 'app'))
 OR EXISTS (
  SELECT 1 FROM agent_mission_task_messages x
   WHERE x.mission_id = sqlc.arg(mission_id) AND x.redacted_at IS NULL AND x.author_kind IN ('profile', 'key', 'app')
   AND (x.number = sqlc.arg(number) OR x.number = ANY(sqlc.arg(needs)) AND x.kind = 'result'))
 OR EXISTS (
  SELECT 1 FROM agent_mission_files f
   WHERE f.mission_id = sqlc.arg(mission_id) AND f.ready_at IS NOT NULL AND f.removed_at IS NULL AND f.author_kind IN ('profile', 'key', 'app')
   AND (f.number = sqlc.arg(number) OR f.number = ANY(sqlc.arg(needs))))
 OR EXISTS (
  SELECT 1 FROM agent_mission_task_claims c JOIN agent_runs r ON r.id = c.run_id
   LEFT JOIN agent_run_capability_summaries s ON s.run_id = r.id
   WHERE c.mission_id = sqlc.arg(mission_id) AND (c.number = sqlc.arg(number) OR c.number = ANY(sqlc.arg(needs)))
   AND (r.input_untrusted OR r.github_repository IS NOT NULL OR s.taint_source IS NOT NULL)))::boolean AS tainted;

-- name: AgentMissionBlockedRun :one
-- The run whose work a claim goes on with: the same worker's claim just
-- before it, if it ended blocked, or done with work a check sent back.
SELECT c.run_id FROM agent_mission_task_claims c
 WHERE c.mission_id = sqlc.arg(mission_id) AND c.number = sqlc.arg(number) AND c.claim_number = sqlc.arg(claim_number)::integer - 1
 AND c.participant_id = sqlc.arg(participant_id) AND c.run_id IS NOT NULL
 AND (c.outcome = 'blocked' OR c.outcome = 'done' AND EXISTS (SELECT 1 FROM agent_mission_tasks k
   WHERE k.mission_id = c.mission_id AND k.reviews = c.number));

-- ADR-20261229103500: teams of an app's gregale.yaml.
-- name: AgentTeamVersionByDigest :one
SELECT version FROM agent_team_versions WHERE app_id = $1 AND name = $2 AND digest = $3;

-- name: InsertAgentTeamVersion :one
INSERT INTO agent_team_versions (app_id, name, version, digest, definition, created_at)
SELECT sqlc.arg(app_id), sqlc.arg(name), coalesce(max(v.version), 0) + 1, sqlc.arg(digest), sqlc.arg(definition)::jsonb, sqlc.arg(created_at)
 FROM agent_team_versions v WHERE v.app_id = sqlc.arg(app_id) AND v.name = sqlc.arg(name)
RETURNING version;

-- name: ReleasedAgentTeams :many
-- The teams of the release that serves an app, with the agent versions that
-- release pins.
SELECT v.name, v.version, v.definition, coalesce(d.agents, '{}'::jsonb)::jsonb AS agents
 FROM deployments d
 CROSS JOIN LATERAL jsonb_each_text(coalesce(d.agent_teams, '{}'::jsonb)) pin(name, version)
 JOIN agent_team_versions v ON v.app_id = d.app_id AND v.name = pin.name AND v.version = pin.version::integer
 WHERE d.id = app_released_deployment(sqlc.arg(app_id)::uuid, 'default') AND (sqlc.arg(name)::text = '' OR v.name = sqlc.arg(name))
 ORDER BY v.name;

-- name: InsertAgentMissionTeam :exec
INSERT INTO agent_mission_teams (mission_id, account_id, app_id, app, name, version, result_task, inputs, idempotency_key, created_at,
 trigger, workflow_run_id, triggered_at, untrusted, github_repository, github_number, checkout_commit)
VALUES (sqlc.arg(mission_id), sqlc.arg(account_id), sqlc.arg(app_id), sqlc.arg(app), sqlc.arg(name), sqlc.arg(version), sqlc.arg(result_task),
 sqlc.narg(inputs)::jsonb, sqlc.narg(idempotency_key), sqlc.arg(created_at),
 sqlc.narg(trigger), sqlc.narg(workflow_run_id), sqlc.narg(triggered_at), sqlc.arg(untrusted), sqlc.narg(github_repository), sqlc.narg(github_number), sqlc.narg(checkout_commit));

-- name: AgentMissionTeamByWorkflowRun :one
SELECT mission_id FROM agent_mission_teams WHERE workflow_run_id = sqlc.arg(workflow_run_id)::uuid;

-- name: OpenAgentMissionTeams :many
-- The open missions of a team, newest first. One past its deadline is over,
-- though the sweep has not closed it yet.
SELECT g.mission_id, g.trigger, g.github_repository, g.github_number FROM agent_missions m JOIN agent_mission_teams g ON g.mission_id = m.id
 WHERE m.account_id = sqlc.arg(account_id) AND m.state = 'open' AND m.deadline_at > sqlc.arg(as_of)
 AND g.app_id = sqlc.arg(app_id) AND g.name = sqlc.arg(name)
 ORDER BY g.created_at DESC, g.mission_id;

-- name: AgentMissionTeamStartedAfter :one
-- Whether a later event of the same pull request already started the team.
SELECT EXISTS (SELECT 1 FROM agent_mission_teams WHERE app_id = sqlc.arg(app_id) AND name = sqlc.arg(name) AND trigger IS NOT NULL
 AND triggered_at > sqlc.arg(triggered_at)::timestamptz
 AND github_repository = sqlc.arg(repository)::text AND github_number = sqlc.arg(number)::bigint)::boolean;

-- name: AgentMissionTeam :one
SELECT * FROM agent_mission_teams WHERE mission_id = $1;

-- name: AgentMissionTeamByKey :one
SELECT * FROM agent_mission_teams WHERE app_id = sqlc.arg(app_id) AND name = sqlc.arg(name) AND idempotency_key = sqlc.arg(idempotency_key)::text;

-- name: AgentMissionTeamDelivery :one
-- What a team delivers, and the run that did its result task: the empty string
-- when a person or an outside agent did it.
SELECT coalesce((SELECT v.definition->'deliver' FROM agent_team_versions v WHERE v.app_id = g.app_id AND v.name = g.name AND v.version = g.version), '[]')::jsonb AS deliver,
 coalesce((SELECT c.run_id::text FROM agent_mission_tasks t JOIN agent_mission_task_claims c
   ON c.mission_id = t.mission_id AND c.number = t.number AND c.claim_number = t.claim_number AND c.outcome = 'done'
   WHERE t.mission_id = g.mission_id AND t.number = g.result_task AND t.state = 'done'), '')::text AS run_id,
 (g.github_repository IS NOT NULL)::boolean AS pull_request, (m.state = 'finished')::boolean AS finished,
 -- The run still has the result that a person took off the task.
 coalesce((SELECT x.redacted_at IS NOT NULL FROM agent_mission_task_messages x WHERE x.mission_id = g.mission_id AND x.number = g.result_task
   AND x.state = 'done' ORDER BY x.seq DESC LIMIT 1), false)::boolean AS redacted
 FROM agent_mission_teams g JOIN agent_missions m ON m.id = g.mission_id WHERE g.mission_id = sqlc.arg(mission_id);

-- name: AgentTeamRunFiles :many
-- The files of a team's run, then of the runs of the same task whose kept
-- workspace it went on in, newest first. A run lists no file it left as it was.
WITH RECURSIVE chain AS (
 SELECT sqlc.arg(run_id)::text::uuid AS run_id, 0 AS depth
 UNION ALL
 SELECT k.from_run_id, chain.depth + 1 FROM chain JOIN agent_run_continuations k ON k.run_id = chain.run_id
  JOIN agent_mission_task_claims c ON c.run_id = k.run_id
  JOIN agent_mission_task_claims f ON f.run_id = k.from_run_id AND f.mission_id = c.mission_id AND f.number = c.number
)
SELECT o.files FROM chain JOIN agent_run_outputs o ON o.run_id = chain.run_id ORDER BY chain.depth;

-- name: AgentMissionTeamFinished :one
-- Whether a team has nothing left to do: every task is done or was called
-- off, and the one with its result is done.
SELECT (EXISTS (SELECT 1 FROM agent_mission_teams m JOIN agent_mission_tasks r ON r.mission_id = m.mission_id AND r.number = m.result_task
   WHERE m.mission_id = sqlc.arg(mission_id) AND r.state = 'done')
 AND NOT EXISTS (SELECT 1 FROM agent_mission_tasks t WHERE t.mission_id = sqlc.arg(mission_id) AND t.state NOT IN ('done', 'cancelled')))::boolean AS finished;

-- name: AgentMissionRelatedTasks :many
-- What a task's reader gets text from besides the tasks it names in needs:
-- the planners and planned tasks it waits for, the planner that added it, and
-- the check that may have sent it back.
SELECT o.number, coalesce(o.number = ANY(t.needs_plans) OR o.added_by_task = ANY(t.needs_plans), false)::boolean AS needed
 FROM agent_mission_tasks t JOIN agent_mission_tasks o ON o.mission_id = t.mission_id AND o.number <> t.number
 WHERE t.mission_id = sqlc.arg(mission_id) AND t.number = sqlc.arg(number)
 AND (o.number = ANY(t.needs_plans) OR o.added_by_task = ANY(t.needs_plans) OR o.number = t.added_by_task OR o.reviews = t.number)
 ORDER BY o.number;

-- name: AgentMissionTaskCheck :one
SELECT * FROM agent_mission_tasks WHERE mission_id = sqlc.arg(mission_id) AND reviews = sqlc.arg(number);

-- name: SetAgentMissionTaskRound :exec
UPDATE agent_mission_tasks SET round = sqlc.arg(round) WHERE mission_id = sqlc.arg(mission_id) AND number = sqlc.arg(number);

-- name: CountAgentMissionTasksAddedBy :one
SELECT count(*)::integer FROM agent_mission_tasks WHERE mission_id = $1 AND added_by_task = $2;

-- name: QueueAgentMissionTeamNotices :exec
-- Open missions of a team that wait for a person, once per cause: a question,
-- a ready task whose agent cannot start or was removed, or a failed or cancelled task that
-- leaves nothing that can go on.
INSERT INTO agent_mission_team_notices (mission_id, seq, reason, number, review_url, available_at, created_at)
SELECT DISTINCT ON (w.mission_id, w.seq) w.mission_id, w.seq, w.reason, w.number, sqlc.arg(page_base)::text || w.mission_id::text,
  sqlc.arg(as_of)::timestamptz, sqlc.arg(as_of)
 FROM (
  SELECT t.mission_id, x.seq, 'question' AS reason, t.number FROM agent_mission_tasks t
   JOIN LATERAL (SELECT max(q.seq) AS seq FROM agent_mission_task_messages q WHERE q.mission_id = t.mission_id AND q.number = t.number AND q.kind = 'question') x ON x.seq IS NOT NULL
   WHERE t.state = 'blocked'
  UNION ALL
  SELECT t.mission_id, x.seq, 'stopped', t.number FROM agent_mission_tasks t
   JOIN agent_mission_workers w ON w.participant_id = t.assignee_id AND w.stopped_reason <> ''
   JOIN LATERAL (SELECT max(q.seq) AS seq FROM agent_mission_task_messages q WHERE q.mission_id = t.mission_id AND q.number = t.number AND q.state = 'ready') x ON x.seq IS NOT NULL
   WHERE t.state = 'ready'
  UNION ALL
  -- The task's agent was removed. A team's own tasks always had one.
  SELECT t.mission_id, x.seq, 'stopped', t.number FROM agent_mission_tasks t
   JOIN agent_mission_teams o ON o.mission_id = t.mission_id AND (t.created_at = o.created_at OR t.added_by_task IS NOT NULL)
   JOIN LATERAL (SELECT max(q.seq) AS seq FROM agent_mission_task_messages q WHERE q.mission_id = t.mission_id AND q.number = t.number AND q.state = 'ready') x ON x.seq IS NOT NULL
   WHERE t.state = 'ready' AND t.assignee_id IS NULL AND NOT EXISTS (SELECT 1 FROM agent_mission_workers w
     JOIN agent_mission_participants p ON p.id = w.participant_id AND p.removed_at IS NULL
     WHERE w.mission_id = t.mission_id AND NOT w.assigned_only AND w.stopped_reason = '' AND t.labels @> w.labels)
  UNION ALL
  SELECT t.mission_id, x.seq, 'stuck', t.number FROM agent_mission_tasks t
   JOIN LATERAL (SELECT q.seq, q.number FROM agent_mission_task_messages q
     JOIN agent_mission_tasks f ON f.mission_id = q.mission_id AND f.number = q.number AND f.state IN ('failed', 'cancelled')
     WHERE q.mission_id = t.mission_id AND q.state IN ('failed', 'cancelled')
     ORDER BY q.seq DESC LIMIT 1) x ON x.number = t.number
   WHERE t.state IN ('failed', 'cancelled') AND NOT EXISTS (SELECT 1 FROM agent_mission_tasks a
     WHERE a.mission_id = t.mission_id AND a.state IN ('ready', 'claimed', 'blocked'))
 ) w
 JOIN agent_mission_teams g ON g.mission_id = w.mission_id
 JOIN agent_missions m ON m.id = w.mission_id AND m.state = 'open' AND m.deadline_at > sqlc.arg(as_of)
ON CONFLICT (mission_id, seq) DO NOTHING;

-- name: ClaimAgentMissionTeamNotices :many
-- Due notices, leased; each says whether its task still waits.
WITH due AS (
  SELECT n.mission_id, n.seq FROM agent_mission_team_notices n
   WHERE n.state = 'pending' AND n.available_at <= sqlc.arg(as_of)::timestamptz AND (n.lease_until IS NULL OR n.lease_until < sqlc.arg(as_of))
   ORDER BY n.available_at LIMIT sqlc.arg(max_rows)::integer FOR UPDATE SKIP LOCKED)
UPDATE agent_mission_team_notices n SET lease_until = sqlc.arg(lease_until)::timestamptz
 FROM due, agent_missions m, agent_mission_teams g, agent_mission_tasks t
 WHERE n.mission_id = due.mission_id AND n.seq = due.seq AND m.id = n.mission_id AND g.mission_id = n.mission_id
 AND t.mission_id = n.mission_id AND t.number = n.number
RETURNING n.mission_id, n.seq, n.reason, n.number, n.review_url, n.attempts, (n.channels_notified_at IS NOT NULL)::boolean AS channels_notified,
 m.account_id, m.org_id, m.title, g.name AS team, t.title AS task_title,
 (m.state = 'open' AND m.deadline_at > sqlc.arg(as_of) AND CASE n.reason WHEN 'question' THEN t.state = 'blocked' WHEN 'stopped' THEN t.state = 'ready'
   ELSE t.state IN ('failed', 'cancelled') END)::boolean AS waiting;

-- name: MarkAgentMissionTeamNoticeChannels :exec
UPDATE agent_mission_team_notices SET channels_notified_at = sqlc.arg(at)::timestamptz WHERE mission_id = sqlc.arg(mission_id) AND seq = sqlc.arg(seq);

-- name: FinishAgentMissionTeamNotice :exec
UPDATE agent_mission_team_notices SET state = sqlc.arg(state), finished_at = sqlc.arg(at)::timestamptz, lease_until = NULL, last_error = sqlc.narg(last_error)
 WHERE mission_id = sqlc.arg(mission_id) AND seq = sqlc.arg(seq) AND state = 'pending';

-- name: RetryAgentMissionTeamNotice :exec
UPDATE agent_mission_team_notices SET attempts = attempts + 1, available_at = sqlc.arg(available_at)::timestamptz, lease_until = NULL,
 last_error = sqlc.arg(last_error),
 state = CASE WHEN attempts + 1 >= sqlc.arg(max_attempts)::integer THEN 'failed' ELSE state END,
 finished_at = CASE WHEN attempts + 1 >= sqlc.arg(max_attempts)::integer THEN sqlc.arg(available_at) END
 WHERE mission_id = sqlc.arg(mission_id) AND seq = sqlc.arg(seq) AND state = 'pending';

-- name: AgentMissionAppState :one
-- An app's place in a mission: its slug, and whether someone removed it.
SELECT a.slug, a.account_id, EXISTS (SELECT 1 FROM agent_mission_participants p WHERE p.mission_id = sqlc.arg(mission_id)
  AND p.app_id = a.id AND p.removed_at IS NOT NULL)::boolean AS removed
 FROM apps a WHERE a.id = sqlc.arg(app_id);

-- name: AgentMissionTaskLatestMessages :many
SELECT * FROM agent_mission_task_messages WHERE mission_id = sqlc.arg(mission_id) AND number = sqlc.arg(number)
 ORDER BY seq DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: ListCustomerSchedules :many
-- A tenant's schedules, oldest first (ADR-20261222164500 amendment 8).
SELECT s.id::text AS id, a.name AS agent_name, r.title, s.cron, s.timezone, s.inputs, s.state, s.paused_reason, s.last_refusal,
  coalesce(s.last_run_id::text, '')::text AS last_run_id, s.due_at, s.created_at
 FROM agent_customer_schedules s JOIN agents a ON a.id=s.agent_id JOIN agent_offers o ON o.agent_id=s.agent_id
  JOIN agent_offer_revisions r ON r.agent_id=o.agent_id AND r.revision=o.latest_revision
 WHERE s.account_id=sqlc.arg(account_id)::text::uuid AND s.tenant_id=sqlc.arg(tenant_id)::text::uuid
  AND (sqlc.narg(id)::text IS NULL OR s.id=sqlc.narg(id)::text::uuid)
 ORDER BY s.created_at, s.id;

-- name: CountCustomerSchedules :one
SELECT count(*)::integer FROM agent_customer_schedules WHERE account_id=sqlc.arg(account_id)::text::uuid AND tenant_id=sqlc.arg(tenant_id)::text::uuid;

-- name: InsertCustomerSchedule :one
INSERT INTO agent_customer_schedules (account_id,tenant_id,agent_id,cron,timezone,inputs,due_at,next_at)
 VALUES (sqlc.arg(account_id)::text::uuid,sqlc.arg(tenant_id)::text::uuid,sqlc.arg(agent_id)::text::uuid,sqlc.arg(cron)::text,
  sqlc.arg(timezone)::text,sqlc.arg(inputs)::jsonb,sqlc.arg(due_at)::timestamptz,sqlc.arg(due_at)::timestamptz)
 RETURNING id::text AS id;

-- name: PauseCustomerSchedule :execrows
UPDATE agent_customer_schedules SET state='paused', paused_reason='customer', lease_until=NULL, updated_at=now()
 WHERE id=sqlc.arg(id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND tenant_id=sqlc.arg(tenant_id)::text::uuid AND state='active';

-- name: ResumeCustomerSchedule :execrows
-- A finished last run is forgotten, or its failure would count again. One that
-- still runs stays, so the next does not overlap it.
UPDATE agent_customer_schedules s SET state='active', paused_reason='', last_refusal='', refusals=0, failures=0, lease_until=NULL,
  last_run_id=(SELECT r.id FROM agent_runs r WHERE r.id=s.last_run_id AND r.finished_at IS NULL),
  due_at=sqlc.arg(due_at)::timestamptz, next_at=sqlc.arg(due_at)::timestamptz, updated_at=now()
 WHERE id=sqlc.arg(id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND tenant_id=sqlc.arg(tenant_id)::text::uuid AND state='paused';

-- name: DeleteCustomerSchedule :execrows
DELETE FROM agent_customer_schedules
 WHERE id=sqlc.arg(id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND tenant_id=sqlc.arg(tenant_id)::text::uuid;

-- name: ClaimDueSchedules :many
-- Leases due schedules. An apid that dies holding one leaves it to the next
-- after the lease; the run's dedupe key names the planned time, so the retry
-- finds the run the first may have started.
UPDATE agent_customer_schedules s SET lease_until=now()+make_interval(secs=>sqlc.arg(lease_sec)::integer)
 FROM agents a
 WHERE a.id=s.agent_id AND s.id IN (SELECT d.id FROM agent_customer_schedules d
   WHERE d.state='active' AND d.next_at<=now() AND (d.lease_until IS NULL OR d.lease_until<now())
   ORDER BY d.next_at LIMIT sqlc.arg(max_rows)::integer FOR UPDATE SKIP LOCKED)
 RETURNING s.id::text AS id, s.account_id::text AS account_id, s.tenant_id::text AS tenant_id, a.name AS agent_name, s.cron, s.timezone, s.inputs,
  s.due_at, s.refusals, s.failures,
  coalesce((SELECT r.state FROM agent_runs r WHERE r.id=s.last_run_id), '')::text AS last_run_state,
  coalesce((SELECT r.outcome_code FROM agent_runs r WHERE r.id=s.last_run_id), '')::text AS last_run_outcome;

-- name: FinishDueSchedule :execrows
-- Nothing when the customer changed the schedule meanwhile.
UPDATE agent_customer_schedules SET state=sqlc.arg(state)::text, paused_reason=sqlc.arg(paused_reason)::text,
  due_at=sqlc.arg(next_due_at)::timestamptz, next_at=sqlc.arg(next_at)::timestamptz, lease_until=NULL,
  last_run_id=coalesce(sqlc.narg(run_id)::text::uuid, last_run_id), last_refusal=sqlc.arg(last_refusal)::text,
  refusals=sqlc.arg(refusals)::integer, failures=sqlc.arg(failures)::integer, updated_at=now()
 WHERE id=sqlc.arg(id)::text::uuid AND state='active' AND due_at=sqlc.arg(due_at)::timestamptz;

-- name: GetCustomerEmail :one
SELECT email, runs, (confirmed_at IS NOT NULL)::boolean AS confirmed, coalesce(stop_token, '')::text AS stop_token FROM agent_customer_emails
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND tenant_id=sqlc.arg(tenant_id)::text::uuid AND email<>'';

-- name: SetCustomerEmailRuns :execrows
-- A change of what to write about needs no new confirmation.
UPDATE agent_customer_emails SET runs=sqlc.arg(runs)::text, updated_at=now()
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND tenant_id=sqlc.arg(tenant_id)::text::uuid AND email=sqlc.arg(email)::text AND confirmed_at IS NOT NULL;

-- name: CustomerEmailConfirmations :one
-- The confirmations sent this UTC day, for the tenant and for the account.
SELECT coalesce(sum(confirms_sent) FILTER (WHERE tenant_id=sqlc.arg(tenant_id)::text::uuid), 0)::integer AS tenant_sent,
  coalesce(sum(confirms_sent), 0)::integer AS account_sent
 FROM agent_customer_emails WHERE account_id=sqlc.arg(account_id)::text::uuid AND count_day=(now() AT TIME ZONE 'UTC')::date;

-- name: PutCustomerEmail :exec
INSERT INTO agent_customer_emails (tenant_id,account_id,email,runs,confirm_sha256,confirm_expires_at,stop_token,count_day,confirms_sent)
 VALUES (sqlc.arg(tenant_id)::text::uuid,sqlc.arg(account_id)::text::uuid,sqlc.arg(email)::text,sqlc.arg(runs)::text,sqlc.arg(confirm_sha256)::text,
  now()+make_interval(secs=>sqlc.arg(ttl_sec)::integer),sqlc.arg(stop_token)::text,(now() AT TIME ZONE 'UTC')::date,1)
 ON CONFLICT (tenant_id) DO UPDATE SET email=EXCLUDED.email, runs=EXCLUDED.runs, confirm_sha256=EXCLUDED.confirm_sha256,
  confirm_expires_at=EXCLUDED.confirm_expires_at, confirmed_at=NULL, stop_token=EXCLUDED.stop_token, updated_at=now(),
  confirms_sent=CASE WHEN agent_customer_emails.count_day=EXCLUDED.count_day THEN agent_customer_emails.confirms_sent+1 ELSE 1 END,
  notices_sent=CASE WHEN agent_customer_emails.count_day=EXCLUDED.count_day THEN agent_customer_emails.notices_sent ELSE 0 END,
  count_day=EXCLUDED.count_day;

-- name: ConfirmCustomerEmail :one
UPDATE agent_customer_emails e SET confirmed_at=now(), confirm_sha256=NULL, confirm_expires_at=NULL, updated_at=now()
 FROM platform_tenants t
 WHERE e.confirm_sha256=sqlc.arg(confirm_sha256)::text AND e.confirm_expires_at>now() AND t.id=e.tenant_id AND t.status='active'
 RETURNING e.account_id::text AS account_id, e.tenant_id::text AS tenant_id, e.email;

-- name: RemoveCustomerEmail :execrows
UPDATE agent_customer_emails SET email='', confirm_sha256=NULL, confirm_expires_at=NULL, confirmed_at=NULL, stop_token=NULL, updated_at=now()
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND tenant_id=sqlc.arg(tenant_id)::text::uuid AND email<>'';

-- name: StopCustomerEmail :one
UPDATE agent_customer_emails SET email='', confirm_sha256=NULL, confirm_expires_at=NULL, confirmed_at=NULL, stop_token=NULL, updated_at=now()
 WHERE stop_token=sqlc.arg(stop_token)::text RETURNING account_id::text AS account_id, tenant_id::text AS tenant_id;

-- name: QueueAgentRunNotice :exec
-- With the run's admission: whether its customer asked to hear about it.
INSERT INTO agent_run_notices (run_id,account_id,tenant_id)
 SELECT sqlc.arg(run_id)::text::uuid, e.account_id, e.tenant_id FROM agent_customer_emails e
 WHERE e.tenant_id=sqlc.arg(tenant_id)::text::uuid AND e.account_id=sqlc.arg(account_id)::text::uuid AND e.confirmed_at IS NOT NULL
  AND (e.runs='all' OR sqlc.arg(scheduled)::boolean);

-- name: ClaimRunNotices :many
-- Finished runs whose customer waits for an email. The attempt itself is the
-- lease: the next one waits longer each time.
UPDATE agent_run_notices n SET attempts=n.attempts+1, next_at=now()+make_interval(mins=>5*(n.attempts+1))
 FROM agent_runs r JOIN agent_offer_revisions o ON o.agent_id=r.agent_id AND o.revision=r.offer_revision, platform_tenants t
 WHERE r.id=n.run_id AND t.id=n.tenant_id AND n.run_id IN (SELECT w.run_id FROM agent_run_notices w JOIN agent_runs f ON f.id=w.run_id
   WHERE w.next_at<=now() AND f.finished_at IS NOT NULL ORDER BY w.next_at LIMIT sqlc.arg(max_rows)::integer FOR UPDATE OF w SKIP LOCKED)
 RETURNING n.run_id::text AS run_id, n.account_id::text AS account_id, n.tenant_id::text AS tenant_id, n.attempts, o.title, r.state,
  coalesce(r.outcome_code, '')::text AS outcome_code, r.finished_at::timestamptz AS finished_at, (t.status='active')::boolean AS tenant_active;

-- name: CountRunNotice :execrows
-- Takes one of the tenant's emails of the UTC day.
UPDATE agent_customer_emails SET notices_sent=CASE WHEN count_day=(now() AT TIME ZONE 'UTC')::date THEN notices_sent+1 ELSE 1 END,
  confirms_sent=CASE WHEN count_day=(now() AT TIME ZONE 'UTC')::date THEN confirms_sent ELSE 0 END, count_day=(now() AT TIME ZONE 'UTC')::date
 WHERE tenant_id=sqlc.arg(tenant_id)::text::uuid AND confirmed_at IS NOT NULL
  AND (count_day<(now() AT TIME ZONE 'UTC')::date OR notices_sent<sqlc.arg(max_per_day)::integer);

-- name: DeleteRunNotice :exec
DELETE FROM agent_run_notices WHERE run_id=sqlc.arg(run_id)::text::uuid;

-- Memory of agent runs (ADR-20261224201500).

-- name: InsertAgentRunMemoryJob :exec
-- Dev and test runs work with made-up input, so they teach the agent nothing.
-- run_id is the run that ended. Of a fan-out the winner teaches, and only once
-- the run that fanned out succeeded: its outcome checks may refuse the work.
INSERT INTO agent_run_memory_jobs (run_id, account_id)
SELECT r.id, r.account_id FROM agent_runs e LEFT JOIN agent_run_fanouts f ON f.run_id=e.id
  JOIN agent_runs r ON r.id=CASE WHEN f.run_id IS NULL THEN e.id ELSE f.winner_run_id END
  JOIN agent_versions v ON v.agent_id=r.agent_id AND v.version=r.agent_version
 WHERE e.id=sqlc.arg(run_id)::text::uuid AND e.state='succeeded' AND r.state='succeeded' AND r.trigger NOT IN ('dev','test')
   AND v.memory IS NOT NULL AND v.record_content
   AND NOT EXISTS (SELECT 1 FROM agent_run_fanout_members m WHERE m.run_id=e.id)
ON CONFLICT (run_id) DO NOTHING;

-- name: InsertAgentRunGrading :exec
-- Queues a succeeded run for grading (ADR-20261222121500 amendment 8): a
-- sample of them, and every run that a running rollout with a score rule
-- compares, graded by the new version's scoring. Dev and test runs work with
-- made-up input.
INSERT INTO agent_run_gradings (run_id, account_id, agent_id, rubric_version)
SELECT r.id, r.account_id, r.agent_id, coalesce(o.to_version, r.agent_version)
 FROM agent_runs r JOIN agent_versions v ON v.agent_id=r.agent_id AND v.version=r.agent_version
  LEFT JOIN agent_rollouts o ON o.agent_id=r.agent_id AND o.state='running' AND o.max_score_drop IS NOT NULL
   AND NOT r.version_fixed AND r.agent_version IN (o.from_version,o.to_version)
 WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.state='succeeded' AND r.trigger NOT IN ('dev','test')
  AND (o.id IS NOT NULL OR (v.scoring IS NOT NULL AND random()*100 < (v.scoring->>'sample')::integer))
ON CONFLICT (run_id) DO NOTHING;

-- name: AgentScoringSpend :one
-- This UTC month of one agent, and today of the whole account, whose plan
-- limits the graded runs of a day.
SELECT coalesce(sum(d.spent_millicents) FILTER (WHERE d.agent_id=sqlc.arg(agent_id)::text::uuid),0)::bigint AS spent_millicents,
  (coalesce(sum(d.graded) FILTER (WHERE d.day=(now() AT TIME ZONE 'utc')::date),0)
   + coalesce((SELECT sum(t.graded) FROM agent_trace_scoring_days t WHERE t.account_id=sqlc.arg(account_id)::text::uuid AND t.day=(now() AT TIME ZONE 'utc')::date),0))::integer AS account_graded_today
 FROM agent_scoring_days d
 WHERE d.account_id=sqlc.arg(account_id)::text::uuid AND d.day>=date_trunc('month', now() AT TIME ZONE 'utc')::date;

-- name: AgentGradingOutcomes :many
-- What became of the runs queued for grading since a time.
SELECT state, coalesce(reason,'')::text AS reason, count(*)::integer AS runs, max(created_at)::timestamptz AS last_at FROM agent_run_gradings
 WHERE agent_id=sqlc.arg(agent_id)::text::uuid AND created_at>=sqlc.arg(since)::timestamptz
 GROUP BY state, reason ORDER BY count(*) DESC, state, reason;

-- name: ListAgentRunMemories :many
SELECT m.id::text AS id, coalesce(m.tenant_id::text, '')::text AS tenant_id, m.body, m.state, m.source_run_id::text AS source_run_id,
  coalesce(m.replaces::text, '')::text AS replaces, coalesce(m.decided_by, '')::text AS decided_by, m.created_at, m.confirmed_at, m.expires_at
 FROM agent_run_memories m
 WHERE m.account_id=sqlc.arg(account_id)::text::uuid AND m.agent_id=sqlc.arg(agent_id)::text::uuid AND m.expires_at > now()
  AND (sqlc.arg(state)::text='' OR m.state=sqlc.arg(state)::text)
  AND (NOT sqlc.arg(by_tenant)::boolean OR m.tenant_id IS NOT DISTINCT FROM sqlc.narg(tenant_id)::text::uuid)
  AND (sqlc.narg(before_created_at)::timestamptz IS NULL
      OR (m.created_at,m.id) < (sqlc.narg(before_created_at)::timestamptz,sqlc.narg(before_id)::text::uuid))
 ORDER BY m.created_at DESC, m.id DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: LockAgentRunMemory :one
SELECT m.id::text AS id, coalesce(m.tenant_id::text, '')::text AS tenant_id, m.body, m.state, m.source_run_id::text AS source_run_id,
  coalesce(m.replaces::text, '')::text AS replaces, coalesce(m.decided_by, '')::text AS decided_by, m.created_at, m.confirmed_at, m.expires_at
 FROM agent_run_memories m
 WHERE m.id=sqlc.arg(id)::text::uuid AND m.account_id=sqlc.arg(account_id)::text::uuid AND m.agent_id=sqlc.arg(agent_id)::text::uuid
  AND m.expires_at > now() FOR UPDATE;

-- name: DecideAgentRunMemory :one
-- A person's word keeps a fact as long as a run confirming it does.
UPDATE agent_run_memories m SET body=sqlc.arg(body)::text, state=sqlc.arg(state)::text, decided_by=sqlc.arg(decided_by)::text, replaces=sqlc.narg(replaces)::text::uuid,
  confirmed_at=CASE WHEN sqlc.arg(state)::text='active' THEN clock_timestamp() ELSE m.confirmed_at END,
  expires_at=CASE WHEN sqlc.arg(state)::text='active' THEN clock_timestamp()+make_interval(days=>sqlc.arg(keep_days)::integer) ELSE m.expires_at END
 WHERE m.id=sqlc.arg(id)::text::uuid
RETURNING m.id::text AS id, coalesce(m.tenant_id::text, '')::text AS tenant_id, m.body, m.state, m.source_run_id::text AS source_run_id,
  coalesce(m.replaces::text, '')::text AS replaces, coalesce(m.decided_by, '')::text AS decided_by, m.created_at, m.confirmed_at, m.expires_at;

-- name: DeleteAgentRunMemory :execrows
DELETE FROM agent_run_memories WHERE id=sqlc.arg(id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND agent_id=sqlc.arg(agent_id)::text::uuid;

-- name: DropAgentRunMemoryJobs :exec
-- Runs whose facts are being forgotten and that no one has read yet.
DELETE FROM agent_run_memory_jobs j USING agent_runs r WHERE r.id=j.run_id
 AND r.account_id=sqlc.arg(account_id)::text::uuid AND r.agent_id=sqlc.arg(agent_id)::text::uuid
 AND (NOT sqlc.arg(by_tenant)::boolean OR r.tenant_id IS NOT DISTINCT FROM sqlc.narg(tenant_id)::text::uuid);

-- name: DeleteAgentRunMemories :execrows
DELETE FROM agent_run_memories WHERE account_id=sqlc.arg(account_id)::text::uuid AND agent_id=sqlc.arg(agent_id)::text::uuid
 AND (NOT sqlc.arg(by_tenant)::boolean OR tenant_id IS NOT DISTINCT FROM sqlc.narg(tenant_id)::text::uuid);

-- name: RecentAgentRunMemories :many
-- The facts a starting run is told. Only active ones of the run's own tenant.
SELECT m.body FROM agent_runs r JOIN agent_run_memories m ON m.agent_id=r.agent_id AND m.account_id=r.account_id
  AND m.tenant_id IS NOT DISTINCT FROM r.tenant_id
 WHERE r.id=sqlc.arg(run_id)::text::uuid AND m.state='active' AND m.expires_at > now()
 ORDER BY m.confirmed_at DESC, m.id LIMIT sqlc.arg(max_rows)::integer;

-- Conversations with hosted agents (ADR-20261224213000). Locks are taken in
-- one order: the account, workspaces, a run, the conversation. Ending a run
-- holds the run, so nothing may hold a conversation and then want its run.

-- name: ExpireOlderConversationWorkspaces :exec
-- Only a conversation's newest workspace is kept.
UPDATE agent_run_workspaces SET expires_at=now()
 WHERE conversation_id=sqlc.arg(conversation_id)::text::uuid AND run_id<>sqlc.arg(run_id)::text::uuid
 AND status='kept' AND expires_at > now();

-- name: ExpireExtraConversationWorkspaces :exec
-- Past the plan's count, the account's longest idle conversations go on from
-- their transcripts.
UPDATE agent_run_workspaces w SET expires_at=now()
 WHERE w.run_id IN (
  SELECT k.run_id FROM agent_run_workspaces k
   WHERE k.account_id=sqlc.arg(account_id)::text::uuid AND k.status='kept' AND k.expires_at > now()
    AND k.conversation_id IS NOT NULL
   ORDER BY k.created_at DESC, k.run_id DESC OFFSET sqlc.arg(kept)::integer);

-- name: ExtendConversationWorkspaces :exec
UPDATE agent_run_workspaces SET expires_at=now()+make_interval(days=>sqlc.arg(retention_days)::integer)
 WHERE conversation_id=sqlc.arg(conversation_id)::text::uuid AND status='kept' AND expires_at > now();

-- name: ExpireOrphanConversationWorkspaces :exec
-- A conversation removed with its content or its account leaves its
-- workspace's object to delete.
UPDATE agent_run_workspaces w SET expires_at=now()
 WHERE w.conversation_id IS NOT NULL AND w.expires_at > now()
 AND NOT EXISTS (SELECT 1 FROM agent_conversations c WHERE c.id=w.conversation_id);

-- name: CountOpenAgentConversations :one
-- Not the ones of visitors without a sign-in: their messages a day bound them.
SELECT count(*)::integer FROM agent_conversations
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND deleted_at IS NULL AND expires_at > now() AND NOT visitor;

-- name: FindDedupedAgentConversation :one
SELECT id::text AS id FROM agent_conversations
 WHERE agent_id=sqlc.arg(agent_id)::text::uuid AND tenant_id IS NOT DISTINCT FROM sqlc.narg(tenant_id)::text::uuid
 AND dedupe_key=sqlc.arg(dedupe_key)::text AND deleted_at IS NULL;

-- name: InsertAgentConversation :one
INSERT INTO agent_conversations (account_id, agent_id, agent_version, tenant_id, dedupe_key, inputs,
  checkout_repository, checkout_commit, checkout_installation_id, input_untrusted, version_fixed, customer_started, customer_files_id, offer_revision, ai_budget_millicents, expires_at)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(agent_id)::text::uuid, sqlc.arg(agent_version)::integer, sqlc.narg(tenant_id)::text::uuid,
  sqlc.narg(dedupe_key)::text, sqlc.arg(inputs)::jsonb, sqlc.narg(checkout_repository)::text, sqlc.narg(checkout_commit)::text,
  sqlc.narg(checkout_installation_id)::bigint, sqlc.arg(input_untrusted)::boolean, sqlc.arg(version_fixed)::boolean,
  sqlc.arg(customer_started)::boolean, sqlc.narg(customer_files_id)::text::uuid, sqlc.narg(offer_revision)::integer,
  sqlc.narg(ai_budget_millicents)::bigint, now()+make_interval(days=>sqlc.arg(retention_days)::integer))
RETURNING id::text AS id;

-- name: GetAgentConversation :one
-- Turns run one at a time, so only the newest message with a run can have
-- one in progress.
SELECT c.id::text AS id, c.agent_id::text AS agent_id, a.name AS agent_name, a.state AS agent_state, c.agent_version,
  coalesce(c.tenant_id::text, '')::text AS tenant_id, c.inputs, c.checkout_repository, c.checkout_commit, c.checkout_installation_id,
  c.input_untrusted, c.version_fixed, c.next_seq, c.created_at, c.last_message_at, c.expires_at,
  coalesce(t.run_id::text, '')::text AS last_run_id, coalesce(t.state, '')::text AS last_run_state,
  (SELECT count(*) FROM agent_conversation_messages q WHERE q.conversation_id=c.id AND q.role='user'
    AND q.run_id IS NULL AND q.error_code IS NULL)::integer AS queued,
  EXISTS (SELECT 1 FROM agent_run_approvals p LEFT JOIN agent_run_approval_decisions pd ON pd.approval_id=p.id
    JOIN agent_runs pr ON pr.id=p.run_id
    WHERE p.run_id=t.run_id AND pr.state='running' AND pr.cancel_requested_at IS NULL AND p.released_at IS NULL
    AND pd.approval_id IS NULL AND p.expires_at > now())::boolean AS waits_approval,
  c.customer_started, coalesce(c.customer_files_id::text, '')::text AS customer_files_id,
  coalesce(c.offer_revision, 0)::integer AS offer_revision,
  coalesce((SELECT v.chat_messages_max FROM agent_offer_revisions v WHERE v.agent_id=c.agent_id AND v.revision=c.offer_revision), 0)::integer AS messages_max,
  (SELECT count(*) FROM agent_conversation_messages q WHERE q.conversation_id=c.id AND q.role='user' AND q.error_code IS NULL)::integer AS messages_sent,
  coalesce((SELECT v.title FROM agent_offers o JOIN agent_offer_revisions v ON v.agent_id=o.agent_id AND v.revision=o.latest_revision WHERE o.agent_id=a.id), a.name)::text AS title,
  coalesce(c.ai_budget_millicents, 0)::bigint AS ai_budget_millicents,
  coalesce((SELECT sum(s.spent_millicents) FROM agent_conversation_messages q JOIN agent_run_ai_spend s ON s.run_id=q.run_id
    WHERE q.conversation_id=c.id AND q.role='user'), 0)::bigint AS ai_spent_millicents,
  coalesce(t.outcome_code='budget_exhausted', false)::boolean AS last_turn_exhausted,
  coalesce(t.ai_budget_millicents, 0)::bigint AS last_turn_budget_millicents,
  coalesce((SELECT s.spent_millicents FROM agent_run_ai_spend s WHERE s.run_id=t.run_id), 0)::bigint AS last_turn_spent_millicents
 FROM agent_conversations c JOIN agents a ON a.id=c.agent_id
 LEFT JOIN LATERAL (SELECT m.run_id, r.state, r.outcome_code, r.ai_budget_millicents FROM agent_conversation_messages m JOIN agent_runs r ON r.id=m.run_id
   WHERE m.conversation_id=c.id AND m.role='user' AND m.run_id IS NOT NULL ORDER BY m.seq DESC LIMIT 1) t ON true
 WHERE c.id=sqlc.arg(conversation_id)::text::uuid AND c.account_id=sqlc.arg(account_id)::text::uuid
 AND c.deleted_at IS NULL AND c.expires_at > now();

-- name: ListAgentConversations :many
-- Newest first, keyset-paged on (created_at, id).
SELECT c.id::text AS id, c.agent_id::text AS agent_id, a.name AS agent_name, a.state AS agent_state, c.agent_version,
  coalesce(c.tenant_id::text, '')::text AS tenant_id, c.inputs, c.checkout_repository, c.checkout_commit, c.checkout_installation_id,
  c.input_untrusted, c.version_fixed, c.next_seq, c.created_at, c.last_message_at, c.expires_at,
  coalesce(t.run_id::text, '')::text AS last_run_id, coalesce(t.state, '')::text AS last_run_state,
  (SELECT count(*) FROM agent_conversation_messages q WHERE q.conversation_id=c.id AND q.role='user'
    AND q.run_id IS NULL AND q.error_code IS NULL)::integer AS queued,
  EXISTS (SELECT 1 FROM agent_run_approvals p LEFT JOIN agent_run_approval_decisions pd ON pd.approval_id=p.id
    JOIN agent_runs pr ON pr.id=p.run_id
    WHERE p.run_id=t.run_id AND pr.state='running' AND pr.cancel_requested_at IS NULL AND p.released_at IS NULL
    AND pd.approval_id IS NULL AND p.expires_at > now())::boolean AS waits_approval,
  c.customer_started, coalesce(c.customer_files_id::text, '')::text AS customer_files_id,
  coalesce(c.offer_revision, 0)::integer AS offer_revision,
  coalesce((SELECT v.chat_messages_max FROM agent_offer_revisions v WHERE v.agent_id=c.agent_id AND v.revision=c.offer_revision), 0)::integer AS messages_max,
  (SELECT count(*) FROM agent_conversation_messages q WHERE q.conversation_id=c.id AND q.role='user' AND q.error_code IS NULL)::integer AS messages_sent,
  coalesce((SELECT v.title FROM agent_offers o JOIN agent_offer_revisions v ON v.agent_id=o.agent_id AND v.revision=o.latest_revision WHERE o.agent_id=a.id), a.name)::text AS title,
  coalesce(c.ai_budget_millicents, 0)::bigint AS ai_budget_millicents,
  coalesce((SELECT sum(s.spent_millicents) FROM agent_conversation_messages q JOIN agent_run_ai_spend s ON s.run_id=q.run_id
    WHERE q.conversation_id=c.id AND q.role='user'), 0)::bigint AS ai_spent_millicents,
  coalesce(t.outcome_code='budget_exhausted', false)::boolean AS last_turn_exhausted,
  coalesce(t.ai_budget_millicents, 0)::bigint AS last_turn_budget_millicents,
  coalesce((SELECT s.spent_millicents FROM agent_run_ai_spend s WHERE s.run_id=t.run_id), 0)::bigint AS last_turn_spent_millicents
 FROM agent_conversations c JOIN agents a ON a.id=c.agent_id
 LEFT JOIN LATERAL (SELECT m.run_id, r.state, r.outcome_code, r.ai_budget_millicents FROM agent_conversation_messages m JOIN agent_runs r ON r.id=m.run_id
   WHERE m.conversation_id=c.id AND m.role='user' AND m.run_id IS NOT NULL ORDER BY m.seq DESC LIMIT 1) t ON true
 WHERE c.account_id=sqlc.arg(account_id)::text::uuid AND c.deleted_at IS NULL AND c.expires_at > now()
 AND (sqlc.narg(agent_id)::text::uuid IS NULL OR c.agent_id=sqlc.narg(agent_id)::text::uuid)
 AND (sqlc.narg(tenant_id)::text::uuid IS NULL OR c.tenant_id=sqlc.narg(tenant_id)::text::uuid)
 AND (NOT sqlc.arg(customer_only)::boolean OR c.customer_started)
 AND (sqlc.narg(before_created_at)::timestamptz IS NULL
      OR (c.created_at,c.id)<(sqlc.narg(before_created_at)::timestamptz,sqlc.narg(before_id)::text::uuid))
 ORDER BY c.created_at DESC, c.id DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: TakeAgentConversationSeq :one
-- The next message's number. Every user message restarts the retention.
UPDATE agent_conversations SET next_seq=next_seq+1, last_message_at=now(),
  expires_at=now()+make_interval(days=>sqlc.arg(retention_days)::integer)
 WHERE id=sqlc.arg(conversation_id)::text::uuid
RETURNING (next_seq-1)::bigint AS seq;

-- name: InsertAgentConversationMessage :exec
INSERT INTO agent_conversation_messages (conversation_id, seq, role, content, dedupe_key, untrusted)
VALUES (sqlc.arg(conversation_id)::text::uuid, sqlc.arg(seq)::bigint, 'user', sqlc.arg(content)::text, sqlc.narg(dedupe_key)::text,
  sqlc.arg(untrusted)::boolean);

-- name: FindDedupedAgentConversationMessage :one
SELECT seq FROM agent_conversation_messages
 WHERE conversation_id=sqlc.arg(conversation_id)::text::uuid AND dedupe_key=sqlc.arg(dedupe_key)::text;

-- name: InsertAgentConversationReply :execrows
-- The reply of a conversation's run, once. A run outside a conversation, or
-- one whose reply is saved already, writes nothing. Only a turn that succeeded
-- asks its question: the one its result names, else the one it asked with
-- gregale_ask_user.
WITH turn AS (
 SELECT u.conversation_id FROM agent_conversation_messages u WHERE u.run_id=sqlc.arg(run_id)::text::uuid AND u.role='user'
  AND NOT EXISTS (SELECT 1 FROM agent_conversation_messages a WHERE a.run_id=u.run_id AND a.role='assistant')
), taken AS (
 UPDATE agent_conversations c SET next_seq=c.next_seq+1 FROM turn WHERE c.id=turn.conversation_id RETURNING c.id, c.next_seq-1 AS seq
)
INSERT INTO agent_conversation_messages (conversation_id, seq, role, content, truncated, run_id, question)
SELECT taken.id, taken.seq, 'assistant', sqlc.arg(content)::text, sqlc.arg(truncated)::boolean, sqlc.arg(run_id)::text::uuid,
  (SELECT coalesce(sqlc.narg(question)::jsonb, (SELECT d.question FROM agent_conversation_drafts d WHERE d.run_id=r.id))
    FROM agent_runs r WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.state IN ('succeeded', 'delivering'))
 FROM taken;

-- name: NotifyAgentRunQueued :exec
-- ADR-20261224213000 amendment 1: wakes agentd to claim a queued run at commit.
SELECT pg_notify('agent_run_queued', '');

-- name: NotifyAgentRunCancelRequested :exec
-- Amendment 2: wakes the agentd that drives the run to stop it at commit.
SELECT pg_notify('agent_run_cancel_requested', sqlc.arg(run_id)::text);

-- name: NotifyAgentConversationChanged :exec
-- Amendment 1: wakes the streams open on a conversation at commit.
SELECT pg_notify('agent_conversation_changed', sqlc.arg(conversation_id)::text);

-- name: NotifyAgentConversationReply :exec
-- The same, for the conversation a run answered.
SELECT pg_notify('agent_conversation_changed', m.conversation_id::text) FROM agent_conversation_messages m
 WHERE m.run_id=sqlc.arg(run_id)::text::uuid AND m.role='assistant';

-- name: InsertAgentConversationToken :one
INSERT INTO agent_conversation_tokens (conversation_id, token_hash, allowed_origins, messages_left, files, expires_at)
VALUES (sqlc.arg(conversation_id)::text::uuid, sqlc.arg(token_hash)::bytea, sqlc.arg(allowed_origins)::text[], sqlc.arg(messages_left)::integer, sqlc.arg(files)::boolean,
  now()+make_interval(secs=>sqlc.arg(ttl_seconds)::double precision))
RETURNING expires_at;

-- name: CountAgentConversationTokens :one
SELECT count(*)::integer FROM agent_conversation_tokens WHERE conversation_id=sqlc.arg(conversation_id)::text::uuid AND expires_at > now();

-- name: GetAgentConversationToken :one
SELECT t.id::text AS id, t.conversation_id::text AS conversation_id, c.account_id::text AS account_id, t.allowed_origins, t.messages_left, t.files, t.expires_at
 FROM agent_conversation_tokens t JOIN agent_conversations c ON c.id=t.conversation_id
 WHERE t.token_hash=sqlc.arg(token_hash)::bytea AND t.expires_at > now() AND c.deleted_at IS NULL AND c.expires_at > now();

-- name: UseAgentConversationToken :execrows
UPDATE agent_conversation_tokens SET messages_left=messages_left-1
 WHERE id=sqlc.arg(token_id)::text::uuid AND conversation_id=sqlc.arg(conversation_id)::text::uuid AND messages_left > 0 AND expires_at > now();

-- name: RevokeAgentConversationTokens :execrows
DELETE FROM agent_conversation_tokens WHERE conversation_id=sqlc.arg(conversation_id)::text::uuid;

-- name: PruneAgentConversationTokens :exec
DELETE FROM agent_conversation_tokens WHERE expires_at < now();

-- name: CountRecentAgentConversationMessages :one
SELECT count(*)::integer FROM agent_conversation_messages
 WHERE conversation_id=sqlc.arg(conversation_id)::text::uuid AND role='user' AND untrusted AND created_at > now() - interval '1 minute';

-- name: DeleteAgentConversationDraft :exec
DELETE FROM agent_conversation_drafts WHERE run_id=sqlc.arg(run_id)::text::uuid;

-- name: AgentConversationLive :one
-- What a client following a conversation waits for: a new message, a turn
-- that changed state, the running turn's draft and the calls it waits to have
-- approved.
SELECT (c.next_seq-1)::bigint AS last_seq, coalesce(t.run_id::text, '')::text AS run_id, coalesce(t.state, '')::text AS run_state,
  (SELECT count(*) FROM agent_conversation_messages q WHERE q.conversation_id=c.id AND q.role='user'
    AND q.run_id IS NULL AND q.error_code IS NULL)::integer AS queued,
  coalesce(d.call_id::text, '')::text AS call_id, coalesce(d.content, '')::text AS draft, coalesce(d.activity, '')::text AS activity,
  coalesce((SELECT string_agg(p.id::text, ',' ORDER BY p.created_at, p.id) FROM agent_run_approvals p LEFT JOIN agent_run_approval_decisions pd ON pd.approval_id=p.id
    JOIN agent_runs pr ON pr.id=p.run_id
    WHERE p.run_id=t.run_id AND pr.state='running' AND pr.cancel_requested_at IS NULL AND p.released_at IS NULL
    AND pd.approval_id IS NULL AND p.expires_at > now()), '')::text AS pending_approvals
 FROM agent_conversations c
 LEFT JOIN LATERAL (SELECT m.run_id, r.state FROM agent_conversation_messages m JOIN agent_runs r ON r.id=m.run_id
   WHERE m.conversation_id=c.id AND m.role='user' AND m.run_id IS NOT NULL ORDER BY m.seq DESC LIMIT 1) t ON true
 LEFT JOIN agent_conversation_drafts d ON d.run_id=t.run_id AND t.state='running'
 WHERE c.id=sqlc.arg(conversation_id)::text::uuid AND c.account_id=sqlc.arg(account_id)::text::uuid
 AND c.deleted_at IS NULL AND c.expires_at > now();

-- name: ListAgentConversationMessages :many
-- reply_to is the message an assistant's reply answers. files are what the
-- user sent, or the output files of the reply's run.
SELECT m.seq, m.role, m.content, m.truncated, coalesce(m.run_id::text, '')::text AS run_id, coalesce(m.error_code, '')::text AS error_code,
  m.created_at, coalesce(r.state, '')::text AS run_state, coalesce(r.outcome_code, '')::text AS outcome_code,
  coalesce(r.outcome_message, '')::text AS outcome_message, coalesce(u.seq, 0)::bigint AS reply_to, m.question,
  coalesce(CASE WHEN m.role='assistant' THEN (SELECT o.files FROM agent_run_outputs o WHERE o.run_id=m.run_id)
    ELSE (SELECT jsonb_agg(jsonb_build_object('name', f.name, 'size', f.bytes, 'sha256', f.sha256, 'key', f.object_key) ORDER BY f.name)
      FROM agent_conversation_files f WHERE f.conversation_id=m.conversation_id AND f.message_seq=m.seq) END, '[]'::jsonb)::jsonb AS files
 FROM agent_conversation_messages m
 LEFT JOIN agent_runs r ON r.id=m.run_id
 LEFT JOIN agent_conversation_messages u ON m.role='assistant' AND u.run_id=m.run_id AND u.role='user'
 WHERE m.conversation_id=sqlc.arg(conversation_id)::text::uuid AND m.seq > sqlc.arg(after_seq)::bigint
 ORDER BY m.seq LIMIT sqlc.arg(max_rows)::integer;

-- name: NextAgentConversationMessage :one
-- The oldest message waiting for its turn. What a file says is untrusted.
SELECT seq, content, (untrusted OR EXISTS (SELECT 1 FROM agent_conversation_files f WHERE f.conversation_id=agent_conversation_messages.conversation_id
  AND f.message_seq=agent_conversation_messages.seq))::boolean AS untrusted FROM agent_conversation_messages
 WHERE conversation_id=sqlc.arg(conversation_id)::text::uuid AND role='user' AND run_id IS NULL AND error_code IS NULL
 ORDER BY seq LIMIT 1;

-- name: StartAgentConversationMessage :execrows
UPDATE agent_conversation_messages SET run_id=sqlc.arg(run_id)::text::uuid
 WHERE conversation_id=sqlc.arg(conversation_id)::text::uuid AND seq=sqlc.arg(seq)::bigint AND run_id IS NULL AND error_code IS NULL;

-- name: SetAgentConversationBudget :exec
UPDATE agent_conversations SET ai_budget_millicents=sqlc.narg(ai_budget_millicents)::bigint WHERE id=sqlc.arg(conversation_id)::text::uuid;

-- Files users send (ADR-20261224213000 amendment 6).

-- name: AgentConversationFileUse :one
SELECT coalesce(sum(bytes), 0)::bigint AS account_bytes,
  coalesce(sum(bytes) FILTER (WHERE conversation_id=sqlc.arg(conversation_id)::text::uuid), 0)::bigint AS conversation_bytes,
  (count(*) FILTER (WHERE conversation_id=sqlc.arg(conversation_id)::text::uuid))::integer AS conversation_files
 FROM agent_conversation_files WHERE account_id=sqlc.arg(account_id)::text::uuid;

-- name: InsertAgentConversationFile :exec
INSERT INTO agent_conversation_files (id, account_id, conversation_id, name, bytes, object_key)
VALUES (sqlc.arg(id)::text::uuid, sqlc.arg(account_id)::text::uuid, sqlc.arg(conversation_id)::text::uuid, sqlc.arg(name)::text,
  sqlc.arg(bytes)::bigint, sqlc.arg(object_key)::text);

-- name: CompleteAgentConversationFile :execrows
UPDATE agent_conversation_files SET sha256=sqlc.arg(sha256)::text WHERE id=sqlc.arg(id)::text::uuid AND sha256 IS NULL;

-- name: DeleteAgentConversationFile :exec
DELETE FROM agent_conversation_files WHERE id=sqlc.arg(id)::text::uuid;

-- name: UnsentAgentConversationFileUse :one
-- What a conversation holds that no message took, and its latest uploads.
SELECT (count(*) FILTER (WHERE message_seq IS NULL AND created_at > now()-make_interval(secs=>sqlc.arg(ttl_seconds)::double precision)))::integer AS files,
  coalesce(sum(bytes) FILTER (WHERE message_seq IS NULL AND created_at > now()-make_interval(secs=>sqlc.arg(ttl_seconds)::double precision)), 0)::bigint AS bytes,
  (count(*) FILTER (WHERE created_at > now()-interval '1 minute'))::integer AS last_minute
 FROM agent_conversation_files WHERE conversation_id=sqlc.arg(conversation_id)::text::uuid;

-- name: UnsentAgentConversationFiles :many
-- The files among ids that a message may still take.
SELECT id::text AS id, name, bytes FROM agent_conversation_files
 WHERE conversation_id=sqlc.arg(conversation_id)::text::uuid AND id=ANY(sqlc.arg(ids)::text[]::uuid[])
 AND message_seq IS NULL AND sha256 IS NOT NULL AND created_at > now()-make_interval(secs=>sqlc.arg(ttl_seconds)::double precision)
 FOR UPDATE;

-- name: AttachAgentConversationFiles :exec
UPDATE agent_conversation_files SET message_seq=sqlc.arg(seq)::bigint
 WHERE conversation_id=sqlc.arg(conversation_id)::text::uuid AND id=ANY(sqlc.arg(ids)::text[]::uuid[]) AND message_seq IS NULL;

-- name: AgentConversationTurnFiles :many
-- What users sent up to a turn's message, newest first. A message that got no
-- turn was never read, so its files are left out.
SELECT f.message_seq::bigint AS seq, (f.message_seq=u.seq)::boolean AS is_current, f.name, f.bytes, f.sha256::text AS sha256, f.object_key
 FROM agent_conversation_messages u JOIN agent_conversation_files f ON f.conversation_id=u.conversation_id AND f.message_seq<=u.seq
 JOIN agent_conversation_messages m ON m.conversation_id=f.conversation_id AND m.seq=f.message_seq AND m.run_id IS NOT NULL
 WHERE u.run_id=sqlc.arg(run_id)::text::uuid AND u.role='user'
 ORDER BY f.message_seq DESC, f.name LIMIT sqlc.arg(max_rows)::integer;

-- name: ListLeftoverAgentConversationFiles :many
-- Files whose conversation is gone, and those no message took. An upload may
-- still be storing one without a digest, so it is left alone for an hour.
SELECT f.id::text AS id, f.object_key FROM agent_conversation_files f
 WHERE (f.sha256 IS NOT NULL AND NOT EXISTS (SELECT 1 FROM agent_conversations c WHERE c.id=f.conversation_id))
  OR (f.sha256 IS NULL AND f.created_at < now()-interval '1 hour')
  OR (f.message_seq IS NULL AND f.created_at < now()-make_interval(secs=>sqlc.arg(ttl_seconds)::double precision)-interval '1 hour')
 ORDER BY f.created_at LIMIT sqlc.arg(max_rows)::integer;

-- name: FailAgentConversationMessage :exec
UPDATE agent_conversation_messages SET error_code=sqlc.arg(error_code)::text
 WHERE conversation_id=sqlc.arg(conversation_id)::text::uuid AND seq=sqlc.arg(seq)::bigint AND run_id IS NULL AND error_code IS NULL;

-- name: FailWaitingAgentConversationMessages :many
UPDATE agent_conversation_messages SET error_code=sqlc.arg(error_code)::text
 WHERE conversation_id=sqlc.arg(conversation_id)::text::uuid AND role='user' AND run_id IS NULL AND error_code IS NULL
 RETURNING seq;

-- name: AgentRunConversationReply :one
-- The saved reply of a conversation's run, unless the conversation was deleted.
SELECT c.id::text AS conversation_id, c.agent_id::text AS agent_id, a.name AS agent_name, coalesce(c.tenant_id::text, '')::text AS tenant_id,
  u.seq AS message_seq, m.seq AS reply_seq
 FROM agent_conversation_messages u JOIN agent_conversation_messages m ON m.run_id=u.run_id AND m.role='assistant'
 JOIN agent_conversations c ON c.id=u.conversation_id JOIN agents a ON a.id=c.agent_id
 WHERE u.run_id=sqlc.arg(run_id)::text::uuid AND u.role='user' AND c.deleted_at IS NULL;

-- name: InsertAgentConversationWebhookDeliveries :exec
-- ADR-20261224213000 amendment 7: source_event_id names the user's message, so
-- a receiver hears of its end once, and removing the conversation finds it.
INSERT INTO app_webhook_deliveries (webhook_id, app_id, account_id, event, payload, source_event_id)
SELECT w.id, NULL, w.account_id, sqlc.arg(event)::text, sqlc.arg(payload)::jsonb,
  md5('agent_conversation:'||sqlc.arg(conversation_id)::text||':'||sqlc.arg(message_seq)::bigint)::uuid FROM app_webhooks w
 WHERE w.account_id=sqlc.arg(account_id)::text::uuid AND w.scope='account' AND w.enabled AND sqlc.arg(event)::text=ANY(w.event_filter)
ON CONFLICT DO NOTHING;

-- name: EraseAgentConversationRunWebhooks :exec
-- The log of webhooks outlives the runs' own records: what was said goes from
-- it too, and from the copy that a dead delivery leaves in the failed events.
-- The events stay, so one that was not sent yet still is.
WITH erased AS (
 UPDATE app_webhook_deliveries d SET payload=(d.payload - ARRAY['result','files','arguments','arguments_summary','detail']) #- '{outcome,message}'
  WHERE d.source_event_id IN (SELECT s.id FROM agent_conversation_messages m CROSS JOIN LATERAL (SELECT m.run_id AS id
    UNION ALL SELECT p.id FROM agent_run_approvals p WHERE p.run_id=m.run_id
    UNION ALL SELECT l.id FROM agent_run_caller_calls l WHERE l.run_id=m.run_id) s
   WHERE m.conversation_id=sqlc.arg(conversation_id)::text::uuid AND m.role='user' AND m.run_id IS NOT NULL)
 RETURNING d.id
)
UPDATE dead_letter_events e SET event_payload=(e.event_payload - ARRAY['result','files','arguments','arguments_summary','detail']) #- '{outcome,message}'
 FROM erased WHERE e.source='webhook_delivery' AND e.source_id=erased.id;

-- name: EraseAgentConversationWebhookDeliveries :exec
-- The conversation's own events, with their copies in the failed events.
WITH erased AS (
 DELETE FROM app_webhook_deliveries d USING agent_conversation_messages m
  WHERE m.conversation_id=sqlc.arg(conversation_id)::text::uuid AND m.role='user'
  AND d.source_event_id=md5('agent_conversation:'||m.conversation_id::text||':'||m.seq)::uuid
 RETURNING d.id
)
DELETE FROM dead_letter_events e USING erased WHERE e.source='webhook_delivery' AND e.source_id=erased.id;

-- name: EraseAgentConversationSentWebhooks :exec
-- For a conversation that expired: events that were not sent yet still are,
-- without what was said.
WITH events AS (
 SELECT d.id, d.status IN ('succeeded','dead') AS ended FROM app_webhook_deliveries d JOIN agent_conversation_messages m
   ON d.source_event_id=md5('agent_conversation:'||m.conversation_id::text||':'||m.seq)::uuid
  WHERE m.conversation_id=sqlc.arg(conversation_id)::text::uuid AND m.role='user' FOR UPDATE OF d
), kept AS (
 UPDATE app_webhook_deliveries d SET payload=jsonb_set(d.payload #- '{message,question}' #- '{message,files}', '{message,content}', '""')
  FROM events WHERE d.id=events.id AND NOT events.ended
), erased AS (
 DELETE FROM app_webhook_deliveries d USING events WHERE d.id=events.id AND events.ended
)
DELETE FROM dead_letter_events e USING events WHERE e.source='webhook_delivery' AND e.source_id=events.id;

-- name: GetExpiredAgentConversation :one
SELECT c.id::text AS id, c.agent_id::text AS agent_id, a.name AS agent_name, coalesce(c.tenant_id::text, '')::text AS tenant_id
 FROM agent_conversations c JOIN agents a ON a.id=c.agent_id
 WHERE c.id=sqlc.arg(conversation_id)::text::uuid AND c.deleted_at IS NULL AND c.expires_at < now();

-- name: AgentConversationWorkspaceRun :one
-- The newest turn whose workspace is kept, for the next turn to continue. A
-- workspace that a turn could not start from is passed over, so the next turn
-- goes on from the transcript. A missing object looks like a lost machine:
-- two turns lost before their VMs booted count as one that could not start.
SELECT m.run_id::text AS run_id, m.seq, w.has_session
 FROM agent_run_workspaces w JOIN agent_conversation_messages m ON m.run_id=w.run_id AND m.role='user'
 WHERE w.conversation_id=sqlc.arg(conversation_id)::text::uuid AND w.status='kept' AND w.expires_at > now()
  AND NOT EXISTS (SELECT 1 FROM agent_run_continuations c JOIN agent_runs r ON r.id=c.run_id
   WHERE c.from_run_id=w.run_id AND r.state='failed' AND r.outcome_code IN ('workspace','workspace_unavailable'))
  AND (SELECT count(*) FROM agent_run_continuations c JOIN agent_runs r ON r.id=c.run_id
   WHERE c.from_run_id=w.run_id AND r.state='failed' AND r.boot_ms IS NULL
    AND r.outcome_code IN ('transport_failed','lease_lost')) < 2
 ORDER BY m.seq DESC LIMIT 1;

-- name: AgentConversationHistory :many
-- The turns that ran after a turn, newest first: each reply, then the
-- message it answers.
SELECT m.role, m.content, m.truncated, m.question
 FROM agent_conversation_messages u JOIN agent_conversation_messages m ON m.run_id=u.run_id
 WHERE u.conversation_id=sqlc.arg(conversation_id)::text::uuid AND u.role='user' AND u.seq > sqlc.arg(after_seq)::bigint
 ORDER BY u.seq DESC, m.role LIMIT sqlc.arg(max_rows)::integer;

-- name: ListWaitingAgentConversations :many
-- Conversations with a message waiting and no turn in progress.
SELECT c.id::text AS id, c.account_id::text AS account_id, min(q.created_at)::timestamptz AS waiting_since
 FROM agent_conversation_messages q JOIN agent_conversations c ON c.id=q.conversation_id
 WHERE q.role='user' AND q.run_id IS NULL AND q.error_code IS NULL AND c.deleted_at IS NULL AND c.expires_at > now()
 AND NOT EXISTS (SELECT 1 FROM agent_conversation_messages m JOIN agent_runs r ON r.id=m.run_id
   WHERE m.conversation_id=c.id AND m.role='user' AND r.state IN ('queued','starting','running','verifying','delivering'))
 GROUP BY c.id, c.account_id
 ORDER BY min(q.created_at), c.id LIMIT sqlc.arg(max_rows)::integer;

-- name: AgentRunConversation :one
SELECT conversation_id::text AS id FROM agent_conversation_messages WHERE run_id=sqlc.arg(run_id)::text::uuid AND role='user';

-- name: MarkAgentConversationDeleted :execrows
UPDATE agent_conversations SET deleted_at=now()
 WHERE id=sqlc.arg(conversation_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND deleted_at IS NULL;

-- name: ListEndedAgentConversations :many
-- Deleted or expired conversations whose last run has ended.
SELECT c.id::text AS id, c.account_id::text AS account_id FROM agent_conversations c
 WHERE (c.expires_at < now() OR c.deleted_at IS NOT NULL)
 AND NOT EXISTS (SELECT 1 FROM agent_conversation_messages m JOIN agent_runs r ON r.id=m.run_id
   WHERE m.conversation_id=c.id AND m.role='user' AND r.state IN ('queued','starting','running','verifying','delivering'))
 ORDER BY c.expires_at LIMIT sqlc.arg(max_rows)::integer;

-- name: AgentConversationOutputFiles :many
SELECT o.files FROM agent_conversation_messages m JOIN agent_run_outputs o ON o.run_id=m.run_id
 WHERE m.conversation_id=sqlc.arg(conversation_id)::text::uuid AND m.role='user' AND o.files <> '[]'::jsonb;

-- name: DropAgentConversationMemoryJobs :exec
-- Only a deleted conversation takes what was learned from it along. After an
-- expired one, facts live as long as any other (ADR-20261224201500 §8).
DELETE FROM agent_run_memory_jobs j USING agent_conversations c, agent_conversation_messages m
 WHERE c.id=sqlc.arg(conversation_id)::text::uuid AND c.deleted_at IS NOT NULL
 AND m.conversation_id=c.id AND m.role='user' AND j.run_id=m.run_id;

-- name: EraseAgentConversationMemories :exec
DELETE FROM agent_run_memories f USING agent_conversations c, agent_conversation_messages m
 WHERE c.id=sqlc.arg(conversation_id)::text::uuid AND c.deleted_at IS NOT NULL
 AND m.conversation_id=c.id AND m.role='user' AND f.agent_id=c.agent_id AND f.source_run_id=m.run_id;

-- name: DropAgentConversationGradings :exec
-- A grading that is running finds no row to end, so it keeps no grades.
DELETE FROM agent_run_gradings g USING agent_conversation_messages m
 WHERE m.conversation_id=sqlc.arg(conversation_id)::text::uuid AND m.role='user' AND g.run_id=m.run_id AND g.state='pending';

-- name: EraseAgentConversationGradeReasons :exec
-- A model's reasons may quote what was said. The grades stay.
UPDATE agent_run_scores s SET comment='' FROM agent_conversation_messages m
 WHERE m.conversation_id=sqlc.arg(conversation_id)::text::uuid AND m.role='user' AND s.run_id=m.run_id AND s.source='auto' AND s.comment<>'';

-- name: EraseAgentConversationRuns :exec
-- The runs stay, without what was said in them: bills refer to them.
UPDATE agent_runs r SET prompt=NULL, inputs='{}', outcome_message=NULL, updated_at=now()
  FROM agent_conversation_messages m WHERE m.conversation_id=sqlc.arg(conversation_id)::text::uuid AND m.role='user' AND r.id=m.run_id;

-- name: EraseAgentConversationOutputs :exec
DELETE FROM agent_run_outputs o USING agent_conversation_messages m
 WHERE m.conversation_id=sqlc.arg(conversation_id)::text::uuid AND m.role='user' AND o.run_id=m.run_id;

-- name: EraseAgentConversationTimelines :exec
-- Deletes the runs' events and recorded content with them.
DELETE FROM agent_run_timelines t USING agent_conversation_messages m
 WHERE m.conversation_id=sqlc.arg(conversation_id)::text::uuid AND m.role='user' AND t.run_id=m.run_id;

-- name: EraseAgentConversationApprovals :exec
UPDATE agent_run_approvals p SET arguments_summary='' FROM agent_conversation_messages m
 WHERE m.conversation_id=sqlc.arg(conversation_id)::text::uuid AND m.role='user' AND p.run_id=m.run_id AND p.arguments_summary<>'';

-- name: EraseAgentConversationDrafts :exec
DELETE FROM agent_conversation_drafts d USING agent_conversation_messages m
 WHERE m.conversation_id=sqlc.arg(conversation_id)::text::uuid AND m.role='user' AND d.run_id=m.run_id;

-- name: DeleteAgentConversation :exec
DELETE FROM agent_conversations WHERE id=sqlc.arg(conversation_id)::text::uuid;

-- name: AgentStatsByVersion :many
-- How an agent's latest finished runs went, by version (ADR-20261222121500
-- amendment 3). failed counts as AgentVersionRunStats does: only runs that say
-- something about the version. Runs that a person cancelled or that Gregale
-- ended are in runs alone. A fan-out is one run that spent what its members
-- did, and fails as AgentVersionRunStats says.
SELECT r.agent_version, count(*)::integer AS runs,
  (count(*) FILTER (WHERE r.state='succeeded'))::integer AS succeeded,
  (count(*) FILTER (WHERE r.state IN ('timed_out','out_of_memory')
     OR r.state='failed' AND (r.exit_code IS NOT NULL AND coalesce(r.outcome_code,'')=ANY(sqlc.arg(judging_outcomes)::text[])
      OR EXISTS (SELECT 1 FROM agent_run_fanout_members m JOIN agent_runs c ON c.id=m.run_id
       WHERE m.fanout_run_id=r.id AND NOT EXISTS (SELECT 1 FROM agent_run_fanouts f WHERE f.run_id=r.id AND f.winner_run_id IS NOT NULL)
        AND m.role='candidate' AND c.state IN ('succeeded','failed','timed_out','out_of_memory')
        AND (c.state<>'failed' OR c.exit_code IS NOT NULL AND coalesce(c.outcome_code,'')=ANY(sqlc.arg(judging_outcomes)::text[]))))))::integer AS failed,
  (count(*) FILTER (WHERE EXISTS (SELECT 1 FROM agent_run_loops l WHERE l.run_id=r.id
      OR l.run_id IN (SELECT m.run_id FROM agent_run_fanout_members m WHERE m.fanout_run_id=r.id))))::integer AS looped,
  coalesce(sum(s.spent_millicents),0)::bigint AS spent_millicents, coalesce(sum(s.calls),0)::bigint AS model_calls,
  coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM r.finished_at-r.started_at)*1000),0)::bigint AS p50_ms,
  coalesce(percentile_cont(0.95) WITHIN GROUP (ORDER BY extract(epoch FROM r.finished_at-r.started_at)*1000),0)::bigint AS p95_ms
 FROM (SELECT id,agent_version,state,exit_code,outcome_code,started_at,finished_at FROM agent_runs v
  WHERE account_id=sqlc.arg(account_id)::text::uuid AND agent_id=sqlc.arg(agent_id)::text::uuid AND finished_at>=sqlc.arg(since)::timestamptz
   AND NOT EXISTS (SELECT 1 FROM agent_run_fanout_members m WHERE m.run_id=v.id)
  ORDER BY finished_at DESC LIMIT sqlc.arg(max_runs)::integer) r
 CROSS JOIN LATERAL (SELECT sum(a.spent_millicents) AS spent_millicents, sum(a.calls) AS calls FROM agent_run_ai_spend a WHERE a.run_id=r.id
   OR a.run_id IN (SELECT m.run_id FROM agent_run_fanout_members m WHERE m.fanout_run_id=r.id)) s
 GROUP BY r.agent_version ORDER BY r.agent_version DESC;

-- name: AgentStatsPresets :many
-- How the candidates of the same runs' fan-outs went, by the preset they ran
-- (ADR-20261224162000 amendment 2). failed counts the tries that say something
-- about the preset: one that Gregale ended, or that never got its test, is in
-- tries alone, and so is one that was stopped or cancelled. The spend and time are
-- of the tries that passed or failed.
SELECT t.preset, count(*)::integer AS tries, count(DISTINCT t.fanout_run_id)::integer AS runs,
  (count(*) FILTER (WHERE t.passed))::integer AS passed, (count(*) FILTER (WHERE t.failed))::integer AS failed,
  (count(*) FILTER (WHERE t.won))::integer AS won,
  coalesce(sum(t.spent_millicents) FILTER (WHERE t.passed OR t.failed),0)::bigint AS spent_millicents,
  coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM t.finished_at-t.started_at)*1000) FILTER (WHERE t.passed OR t.failed),0)::bigint AS p50_ms
 FROM (SELECT coalesce(o.harness_preset, v.harness_preset, '')::text AS preset, m.fanout_run_id, m.verdict IS NOT DISTINCT FROM 'passed' AS passed,
    m.verdict IS NOT DISTINCT FROM 'failed' AND (c.state IN ('timed_out','out_of_memory')
      OR c.state='failed' AND c.exit_code IS NOT NULL AND coalesce(c.outcome_code,'')=ANY(sqlc.arg(judging_outcomes)::text[])
      OR c.state='succeeded' AND CASE WHEN tr.id IS NULL
        THEN coalesce(f.spec->>'test','')='' OR jsonb_array_length(coalesce(f.spec->'checks','[]'::jsonb))>0
        ELSE tr.state IN ('timed_out','out_of_memory')
          OR tr.state='failed' AND tr.exit_code IS NOT NULL AND coalesce(tr.outcome_code,'')=ANY(sqlc.arg(judging_outcomes)::text[]) END) AS failed,
    f.winner_run_id IS NOT DISTINCT FROM m.run_id AS won, coalesce(s.spent_millicents,0) AS spent_millicents, c.started_at, c.finished_at
   FROM (SELECT id,agent_id,agent_version FROM agent_runs p
      WHERE account_id=sqlc.arg(account_id)::text::uuid AND agent_id=sqlc.arg(agent_id)::text::uuid AND finished_at>=sqlc.arg(since)::timestamptz
       AND NOT EXISTS (SELECT 1 FROM agent_run_fanout_members x WHERE x.run_id=p.id)
      ORDER BY finished_at DESC LIMIT sqlc.arg(max_runs)::integer) r
   JOIN agent_run_fanouts f ON f.run_id=r.id
   JOIN agent_run_fanout_members m ON m.fanout_run_id=f.run_id AND m.role='candidate'
   JOIN agent_runs c ON c.id=m.run_id
   JOIN agent_versions v ON v.agent_id=r.agent_id AND v.version=r.agent_version
   LEFT JOIN agent_run_overrides o ON o.run_id=m.run_id
   LEFT JOIN agent_run_ai_spend s ON s.run_id=m.run_id
   LEFT JOIN agent_run_fanout_members tm ON tm.fanout_run_id=m.fanout_run_id AND tm.role='test' AND tm.ordinal=m.ordinal
   LEFT JOIN agent_runs tr ON tr.id=tm.run_id) t
 GROUP BY t.preset ORDER BY count(*) DESC, t.preset;

-- name: AgentStatsScores :many
-- The scores of the same runs, by version and name. A run that several raters
-- scored counts once, with their average.
SELECT t.agent_version, t.name, count(*)::integer AS runs, avg(t.value)::double precision AS average
 FROM (SELECT r.agent_version, s.name, r.id, avg(s.value) AS value
        FROM (SELECT id,agent_version FROM agent_runs v
               WHERE account_id=sqlc.arg(account_id)::text::uuid AND agent_id=sqlc.arg(agent_id)::text::uuid AND finished_at>=sqlc.arg(since)::timestamptz
                AND NOT EXISTS (SELECT 1 FROM agent_run_fanout_members m WHERE m.run_id=v.id)
               ORDER BY finished_at DESC LIMIT sqlc.arg(max_runs)::integer) r
        JOIN agent_run_scores s ON s.run_id=r.id
       GROUP BY r.agent_version, s.name, r.id) t
 GROUP BY t.agent_version, t.name ORDER BY t.agent_version DESC, count(*) DESC, t.name LIMIT sqlc.arg(max_rows)::integer;

-- name: LockAgentRunForScore :one
-- NO KEY UPDATE: two raters of one run count its scores in turn.
SELECT id::text AS id FROM agent_runs WHERE id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid FOR NO KEY UPDATE;

-- name: CountOtherAgentRunScores :one
SELECT count(*)::integer AS n FROM agent_run_scores WHERE run_id=sqlc.arg(run_id)::text::uuid
 AND (name,source,rater)<>(sqlc.arg(name)::text,sqlc.arg(source)::text,sqlc.arg(rater)::text);

-- name: PutAgentRunScore :one
INSERT INTO agent_run_scores (run_id, account_id, name, source, rater, value, comment)
VALUES (sqlc.arg(run_id)::text::uuid, sqlc.arg(account_id)::text::uuid, sqlc.arg(name), sqlc.arg(source), sqlc.arg(rater), sqlc.arg(value), sqlc.arg(comment))
ON CONFLICT (run_id, name, source, rater) DO UPDATE SET value=excluded.value, comment=excluded.comment, updated_at=now()
RETURNING name, source, rater, value, comment, created_at, updated_at;

-- name: ListAgentRunScores :many
SELECT name, source, rater, value, comment, created_at, updated_at FROM agent_run_scores
 WHERE run_id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid
 ORDER BY name, source, rater;

-- name: DeleteAgentRunScore :execrows
-- Without a rater, every score of the name goes, visitors' included. A
-- customer's rating is not the seller's to delete.
DELETE FROM agent_run_scores WHERE run_id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid
 AND source<>'customer' AND name=sqlc.arg(name)::text AND (sqlc.narg(rater)::text IS NULL OR rater=sqlc.narg(rater)::text);

-- name: CountAgentRunScoreTokens :one
SELECT count(*)::integer AS n FROM agent_run_score_tokens WHERE run_id=sqlc.arg(run_id)::text::uuid AND expires_at>now();

-- name: InsertAgentRunScoreToken :one
INSERT INTO agent_run_score_tokens (token_hash, run_id, name, rater, allowed_origins, expires_at)
VALUES (sqlc.arg(token_hash), sqlc.arg(run_id)::text::uuid, sqlc.arg(name), sqlc.arg(rater), sqlc.arg(allowed_origins),
        now()+sqlc.arg(ttl_seconds)::double precision*interval '1 second')
RETURNING expires_at;

-- name: GetAgentRunScoreToken :one
SELECT t.run_id::text AS run_id, r.account_id::text AS account_id, t.name, t.rater, t.allowed_origins, t.expires_at
 FROM agent_run_score_tokens t JOIN agent_runs r ON r.id=t.run_id
 WHERE t.token_hash=sqlc.arg(token_hash)::bytea AND t.expires_at>now();

-- name: DeleteAgentRunScoreTokens :exec
DELETE FROM agent_run_score_tokens WHERE run_id=sqlc.arg(run_id)::text::uuid;

-- name: PruneAgentRunScoreTokens :execrows
DELETE FROM agent_run_score_tokens WHERE token_hash IN (
 SELECT token_hash FROM agent_run_score_tokens WHERE expires_at<now() ORDER BY expires_at LIMIT sqlc.arg(max_rows)::integer);

-- name: ClearAgentRunScoreComments :execrows
-- A comment is kept as long as the plan keeps a run's outputs.
UPDATE agent_run_scores SET comment='' WHERE (run_id, name, source, rater) IN (
 SELECT s.run_id, s.name, s.source, s.rater FROM agent_run_scores s JOIN accounts a ON a.id=s.account_id
  WHERE s.comment<>'' AND s.updated_at < now() - interval '1 day'
    AND s.updated_at < now() - make_interval(days=>greatest(1,
      coalesce((sqlc.arg(retention_days)::integer[])[array_position(sqlc.arg(plans)::text[], a.plan)], 1)))
  ORDER BY s.updated_at LIMIT sqlc.arg(max_rows)::integer);

-- name: AgentStatsTools :many
-- The tools of an agent's latest finished runs, from their timelines. A
-- harness tool failed when a later model call sent back its result marked as
-- an error; a retried call repeats its results, so they count once. A fan-out
-- is one of the runs, with the tools of its members.
WITH latest AS (
  SELECT id FROM agent_runs v
   WHERE account_id=sqlc.arg(account_id)::text::uuid AND agent_id=sqlc.arg(agent_id)::text::uuid AND finished_at>=sqlc.arg(since)::timestamptz
    AND NOT EXISTS (SELECT 1 FROM agent_run_fanout_members m WHERE m.run_id=v.id)
   ORDER BY finished_at DESC LIMIT sqlc.arg(max_runs)::integer
), picked AS (
  SELECT id FROM latest UNION ALL SELECT m.run_id FROM latest JOIN agent_run_fanout_members m ON m.fanout_run_id=latest.id
), ev AS (
  SELECT e.run_id,e.type,e.data FROM picked p CROSS JOIN LATERAL (
    SELECT v.run_id,v.type,v.data FROM agent_run_events v WHERE v.run_id=p.id AND v.type IN ('model_call','tool_finished')
     ORDER BY v.seq LIMIT sqlc.arg(max_events)::integer) e
), called AS (
  SELECT ev.run_id,c.value->>'id' AS id,c.value->>'name' AS name FROM ev, jsonb_path_query(ev.data,'$.tool_calls[*]') AS c(value) WHERE ev.type='model_call'
), failed AS (
  SELECT DISTINCT ev.run_id,c.value->>'id' AS id FROM ev, jsonb_path_query(ev.data,'$.tool_results[*]') AS c(value)
   WHERE ev.type='model_call' AND c.value->>'error'='true'
)
SELECT t.name::text AS name,t.harness::boolean AS harness,t.calls::integer AS calls,t.failed::integer AS failed FROM (
  SELECT called.name,true AS harness,count(*) AS calls,count(failed.id) AS failed
   FROM called LEFT JOIN failed ON failed.run_id=called.run_id AND failed.id=called.id GROUP BY called.name
  UNION ALL
  SELECT ev.data->>'tool',false,count(*),count(*) FILTER (WHERE ev.data->>'status'<>'ok')
   FROM ev WHERE ev.type='tool_finished' GROUP BY 1
) t WHERE t.name IS NOT NULL ORDER BY t.calls DESC,t.name,t.harness LIMIT sqlc.arg(max_rows)::integer;

-- name: CountAgentTraceDestinations :one
SELECT count(*)::integer AS n FROM agent_trace_destinations WHERE account_id=sqlc.arg(account_id)::text::uuid;

-- name: CreateAgentTraceDestination :one
INSERT INTO agent_trace_destinations (id, account_id, name, preset, endpoint, auth, auth_header, secret_group, secret_key, headers, include_content)
VALUES (sqlc.arg(id)::text::uuid, sqlc.arg(account_id)::text::uuid, sqlc.arg(name)::text, sqlc.arg(preset)::text, sqlc.arg(endpoint)::text,
        sqlc.arg(auth)::text, sqlc.arg(auth_header)::text, sqlc.arg(secret_group)::text, sqlc.arg(secret_key)::text,
        sqlc.arg(headers)::jsonb, sqlc.arg(include_content)::boolean)
RETURNING id::text AS id, name, preset, endpoint, auth, auth_header, secret_group, secret_key, headers, include_content, enabled, sent_total, dropped_total, last_success_at, last_error, created_at, updated_at;

-- name: ListAgentTraceDestinations :many
SELECT id::text AS id, name, preset, endpoint, auth, auth_header, secret_group, secret_key, headers, include_content, enabled, sent_total, dropped_total, last_success_at, last_error, created_at, updated_at
  FROM agent_trace_destinations WHERE account_id=sqlc.arg(account_id)::text::uuid ORDER BY name;

-- name: UpdateAgentTraceDestination :one
-- A changed destination is tried at once and starts with a clean error.
UPDATE agent_trace_destinations SET
    enabled=coalesce(sqlc.narg(enabled)::boolean, enabled),
    include_content=coalesce(sqlc.narg(include_content)::boolean, include_content),
    secret_group=coalesce(sqlc.narg(secret_group)::text, secret_group),
    secret_key=coalesce(sqlc.narg(secret_key)::text, secret_key),
    next_attempt_at=now(), failing_since=NULL, last_error='', updated_at=now()
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND name=sqlc.arg(name)::text
RETURNING id::text AS id, name, preset, endpoint, auth, auth_header, secret_group, secret_key, headers, include_content, enabled, sent_total, dropped_total, last_success_at, last_error, created_at, updated_at;

-- name: ClearDisabledAgentTraceExports :exec
-- What waited for a destination its owner turned off is not sent later.
DELETE FROM agent_trace_exports e USING agent_trace_destinations d
 WHERE d.id=e.destination_id AND d.id=sqlc.arg(id)::text::uuid AND NOT d.enabled;

-- name: DeleteAgentTraceDestination :execrows
DELETE FROM agent_trace_destinations WHERE account_id=sqlc.arg(account_id)::text::uuid AND name=sqlc.arg(name)::text;

-- name: ExpireAgentTraceExports :execrows
-- Runs past their retention are dropped and counted, whether or not their
-- destination is being tried.
WITH gone AS (
    DELETE FROM agent_trace_exports WHERE created_at < sqlc.arg(before)::timestamptz RETURNING destination_id
), per AS (SELECT destination_id, count(*) AS n FROM gone GROUP BY destination_id)
UPDATE agent_trace_destinations d SET dropped_total=d.dropped_total+per.n FROM per WHERE per.destination_id=d.id;

-- name: ClaimAgentTraceDestinations :many
-- Due destinations of accounts in good standing that have a run to send,
-- leased to the caller. NO KEY UPDATE lets a run that ends meanwhile queue.
WITH due AS (
    SELECT d.id FROM agent_trace_destinations d
      JOIN accounts a ON a.id=d.account_id AND a.status NOT IN ('suspended','deleted_pending') AND a.abuse_hold_at IS NULL
     WHERE d.enabled AND d.next_attempt_at<=now() AND (d.lease_until IS NULL OR d.lease_until<now())
       AND EXISTS (SELECT 1 FROM agent_trace_exports e WHERE e.destination_id=d.id AND e.ready_at<=now())
     ORDER BY d.next_attempt_at LIMIT sqlc.arg(max_rows)::integer FOR NO KEY UPDATE OF d SKIP LOCKED
)
UPDATE agent_trace_destinations d SET lease_until=now()+sqlc.arg(lease_seconds)::double precision*interval '1 second'
  FROM due, accounts a
 WHERE d.id=due.id AND a.id=d.account_id
RETURNING d.id::text AS id, d.account_id::text AS account_id, a.plan, d.endpoint, d.auth, d.auth_header, d.secret_group, d.secret_key, d.headers,
  d.include_content, d.lease_until, now()::timestamptz AS claimed_at, d.failing_since;

-- name: AgentTraceExports :many
SELECT run_id::text AS run_id FROM agent_trace_exports
 WHERE destination_id=sqlc.arg(destination_id)::text::uuid AND ready_at<=now() ORDER BY ready_at, run_id LIMIT sqlc.arg(max_rows)::integer;

-- name: DeleteAgentTraceExports :exec
DELETE FROM agent_trace_exports WHERE destination_id=sqlc.arg(destination_id)::text::uuid AND run_id=ANY(sqlc.arg(run_ids)::text[]::uuid[]);

-- name: SettleAgentTraceDestination :execrows
-- Only the lease's holder settles; one that outlived it changes nothing, and
-- its runs are sent again. A destination edited meanwhile keeps its earlier
-- next_attempt_at, so the edit is tried at once.
UPDATE agent_trace_destinations SET lease_until=NULL,
    next_attempt_at=CASE WHEN updated_at>sqlc.arg(claimed_at)::timestamptz THEN next_attempt_at
                         ELSE now()+sqlc.arg(retry_seconds)::double precision*interval '1 second' END,
    sent_total=sent_total+sqlc.arg(sent)::bigint, dropped_total=dropped_total+sqlc.arg(dropped)::bigint,
    last_success_at=CASE WHEN sqlc.arg(sent)::bigint>0 THEN now() ELSE last_success_at END,
    failing_since=CASE WHEN sqlc.arg(last_error)::text='' THEN NULL ELSE coalesce(failing_since, now()) END,
    last_error=CASE WHEN updated_at>sqlc.arg(claimed_at)::timestamptz THEN last_error ELSE sqlc.arg(last_error)::text END
 WHERE id=sqlc.arg(id)::text::uuid AND lease_until=sqlc.arg(lease_until)::timestamptz;

-- name: AgentRunEventContents :many
-- A run's recorded content, for an export of the whole run.
SELECT c.seq, c.input, c.output
  FROM agent_run_event_contents c JOIN agent_runs r ON r.id=c.run_id
 WHERE c.run_id=sqlc.arg(run_id)::text::uuid AND r.account_id=sqlc.arg(account_id)::text::uuid AND c.seq<=sqlc.arg(max_seq)::bigint
   AND c.created_at>now()-sqlc.arg(retention_days)::integer*interval '1 day'
 ORDER BY c.seq;

-- name: DeferAgentTraceExports :exec
-- A run that could not be sent lets the ones behind it go first.
UPDATE agent_trace_exports SET ready_at=now()+sqlc.arg(retry_seconds)::double precision*interval '1 second'
 WHERE destination_id=sqlc.arg(destination_id)::text::uuid AND run_id=ANY(sqlc.arg(run_ids)::text[]::uuid[]);

-- name: CountSandboxTelemetryDestinations :one
SELECT count(*)::integer AS n FROM sandbox_telemetry_destinations WHERE account_id=sqlc.arg(account_id)::text::uuid;

-- name: CreateSandboxTelemetryDestination :one
INSERT INTO sandbox_telemetry_destinations (id, account_id, name, endpoint, header_names, headers_sealed, signals)
VALUES (sqlc.arg(id)::text::uuid, sqlc.arg(account_id)::text::uuid, sqlc.arg(name)::text, sqlc.arg(endpoint)::text,
        sqlc.arg(header_names)::text[], sqlc.narg(headers_sealed)::bytea, sqlc.arg(signals)::text[])
RETURNING id::text AS id, name, endpoint, header_names, signals, enabled, dropped_total, failing_since, last_success_at, last_error, created_at, updated_at;

-- name: ListSandboxTelemetryDestinations :many
SELECT id::text AS id, name, endpoint, header_names, signals, enabled, dropped_total, failing_since, last_success_at, last_error, created_at, updated_at
  FROM sandbox_telemetry_destinations WHERE account_id=sqlc.arg(account_id)::text::uuid ORDER BY name;

-- name: UpdateSandboxTelemetryDestination :one
-- A changed destination is tried at once and starts with a clean error, so
-- the next minute says whether the change works.
UPDATE sandbox_telemetry_destinations SET
    endpoint=coalesce(sqlc.narg(endpoint)::text, endpoint),
    signals=coalesce(sqlc.narg(signals)::text[], signals),
    enabled=coalesce(sqlc.narg(enabled)::boolean, enabled),
    header_names=CASE WHEN sqlc.arg(set_headers)::boolean THEN sqlc.arg(header_names)::text[] ELSE header_names END,
    headers_sealed=CASE WHEN sqlc.arg(set_headers)::boolean THEN sqlc.narg(headers_sealed)::bytea ELSE headers_sealed END,
    next_attempt_at=now(), failing_since=NULL, last_error='', updated_at=now()
 WHERE id=sqlc.arg(id)::text::uuid
RETURNING id::text AS id, name, endpoint, header_names, signals, enabled, dropped_total, failing_since, last_success_at, last_error, created_at, updated_at;

-- name: ClearUnwantedSandboxTelemetry :exec
-- What waited for a destination its owner turned off, or for a signal it no
-- longer takes, is not sent later.
DELETE FROM sandbox_telemetry_outbox o USING sandbox_telemetry_destinations d
 WHERE d.id=o.destination_id AND d.id=sqlc.arg(id)::text::uuid
   AND (NOT d.enabled OR (o.kind='metric' AND NOT 'metrics'=ANY(d.signals)) OR (o.kind='event' AND NOT 'logs'=ANY(d.signals)));

-- name: DeleteSandboxTelemetryDestination :execrows
DELETE FROM sandbox_telemetry_destinations WHERE account_id=sqlc.arg(account_id)::text::uuid AND name=sqlc.arg(name)::text;

-- name: RecordSandboxTelemetryReading :execrows
-- One row per enabled destination of the session's account that takes
-- metrics; none for an account without one (ADR-20261226103000 §2).
INSERT INTO sandbox_telemetry_outbox (destination_id, kind, payload, observed_at)
SELECT d.id, 'metric', sqlc.arg(reading)::jsonb || jsonb_build_object('sandbox_id', s.id::text, 'kind', s.kind, 'preset', s.preset, 'labels', s.labels),
       sqlc.arg(observed_at)::timestamptz
  FROM sandbox_sessions s
  JOIN sandbox_telemetry_destinations d ON d.account_id=s.account_id AND d.enabled AND 'metrics'=ANY(d.signals)
 WHERE s.id=sqlc.arg(session_id)::text::uuid AND s.lease_token=sqlc.arg(lease_token)::text
   FOR KEY SHARE OF d SKIP LOCKED;

-- name: ExpireSandboxTelemetry :execrows
-- Rows past their retention are dropped and counted, whether or not their
-- destination is being tried; a start still counts as one. Every writer locks
-- the destination before its rows, so none deadlocks with another; one that
-- is locked now is left for the next pass.
WITH held AS MATERIALIZED (
    SELECT id FROM sandbox_telemetry_destinations
     WHERE id IN (SELECT destination_id FROM sandbox_telemetry_outbox WHERE created_at < sqlc.arg(before)::timestamptz)
       FOR NO KEY UPDATE SKIP LOCKED
), gone AS (
    DELETE FROM sandbox_telemetry_outbox o USING held
     WHERE o.destination_id=held.id AND o.created_at < sqlc.arg(before)::timestamptz RETURNING o.destination_id, o.kind
), per AS (
    SELECT destination_id, count(*) FILTER (WHERE kind<>'start') AS dropped, count(*) FILTER (WHERE kind='start') AS started
      FROM gone GROUP BY destination_id
)
UPDATE sandbox_telemetry_destinations d SET dropped_total=d.dropped_total+per.dropped, started_total=d.started_total+per.started
  FROM per WHERE per.destination_id=d.id;

-- name: ClaimSandboxTelemetryDestinations :many
-- Due destinations of accounts in good standing, leased to the caller, with
-- the sandboxes each account runs now. Destinations that keep failing are
-- claimed apart, so their timeouts never delay the others. NO KEY UPDATE lets
-- a session's change queue its event meanwhile.
WITH due AS (
    SELECT d.id FROM sandbox_telemetry_destinations d
      JOIN accounts a ON a.id=d.account_id AND a.status NOT IN ('suspended','deleted_pending') AND a.abuse_hold_at IS NULL
     WHERE d.enabled AND d.next_attempt_at<=now() AND (d.lease_until IS NULL OR d.lease_until<now())
       AND (d.failing_since IS NOT NULL)=sqlc.arg(failing)::boolean
     ORDER BY d.next_attempt_at LIMIT sqlc.arg(max_rows)::integer FOR NO KEY UPDATE OF d SKIP LOCKED
)
UPDATE sandbox_telemetry_destinations d SET lease_until=now()+sqlc.arg(lease_seconds)::double precision*interval '1 second'
  FROM due, accounts a
 WHERE d.id=due.id AND a.id=d.account_id
RETURNING d.id::text AS id, a.plan, d.endpoint, d.headers_sealed, d.signals, d.created_at, d.lease_until, now()::timestamptz AS claimed_at, d.failing_since,
  (SELECT count(*) FROM sandbox_sessions s WHERE s.account_id=d.account_id AND s.state IN ('ready','frozen'))::bigint AS running;

-- name: CountSandboxTelemetryStarts :one
-- Moves the queued starts into the destination's total, once, and returns it.
WITH held AS MATERIALIZED (
    SELECT id FROM sandbox_telemetry_destinations WHERE id=sqlc.arg(id)::text::uuid FOR NO KEY UPDATE
), gone AS (
    DELETE FROM sandbox_telemetry_outbox o USING held WHERE o.destination_id=held.id AND o.kind='start' RETURNING 1
)
UPDATE sandbox_telemetry_destinations d SET started_total=d.started_total+(SELECT count(*) FROM gone)
  FROM held WHERE d.id=held.id RETURNING d.started_total;

-- name: SandboxTelemetryRows :many
SELECT id, kind, payload, observed_at FROM sandbox_telemetry_outbox
 WHERE destination_id=sqlc.arg(destination_id)::text::uuid AND kind=sqlc.arg(kind)::text ORDER BY id LIMIT sqlc.arg(max_rows)::integer;

-- name: AckSandboxTelemetryDestination :one
-- Counts what a request dropped while the lease is the caller's, and says
-- whether the destination is still as it was claimed.
UPDATE sandbox_telemetry_destinations SET dropped_total=dropped_total+sqlc.arg(dropped)::bigint
 WHERE id=sqlc.arg(id)::text::uuid AND lease_until=sqlc.arg(lease_until)::timestamptz
RETURNING (enabled AND updated_at<=sqlc.arg(claimed_at)::timestamptz)::boolean AS unchanged;

-- name: DeleteSandboxTelemetryRows :exec
DELETE FROM sandbox_telemetry_outbox WHERE destination_id=sqlc.arg(destination_id)::text::uuid AND id=ANY(sqlc.arg(ids)::bigint[]);

-- name: SettleSandboxTelemetryDestination :execrows
-- Only the lease's holder settles. A destination edited meanwhile keeps its earlier
-- next_attempt_at, so the edit is tried at once.
UPDATE sandbox_telemetry_destinations SET lease_until=NULL,
    next_attempt_at=CASE WHEN updated_at>sqlc.arg(claimed_at)::timestamptz THEN next_attempt_at
                         ELSE now()+sqlc.arg(retry_seconds)::double precision*interval '1 second' END,
    last_success_at=CASE WHEN sqlc.arg(succeeded)::boolean THEN now() ELSE last_success_at END,
    failing_since=CASE WHEN sqlc.arg(succeeded)::boolean OR updated_at>sqlc.arg(claimed_at)::timestamptz THEN NULL ELSE coalesce(failing_since, now()) END,
    last_error=CASE WHEN updated_at>sqlc.arg(claimed_at)::timestamptz THEN last_error ELSE sqlc.arg(last_error)::text END
 WHERE id=sqlc.arg(id)::text::uuid AND lease_until=sqlc.arg(lease_until)::timestamptz;

-- What customers send, hold and hear (ADR-20261222164500 amendment 9).

-- name: CustomerFileUse :one
-- The bytes a tenant and its seller's customers have stored.
SELECT coalesce(sum(bytes) FILTER (WHERE tenant_id=sqlc.arg(tenant_id)::text::uuid), 0)::bigint AS tenant_bytes, coalesce(sum(bytes), 0)::bigint AS account_bytes
 FROM agent_customer_files WHERE account_id=sqlc.arg(account_id)::text::uuid AND (ready_at IS NOT NULL OR expires_at>now());

-- name: InsertCustomerFiles :one
INSERT INTO agent_customer_files (account_id, tenant_id, sha256, bytes, files, expires_at)
 VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(tenant_id)::text::uuid, sqlc.arg(sha256)::text, sqlc.arg(bytes)::bigint, sqlc.arg(files)::jsonb,
  now()+make_interval(secs=>sqlc.arg(ttl_sec)::integer))
 RETURNING id::text AS id, expires_at;

-- name: CompleteCustomerFiles :execrows
UPDATE agent_customer_files SET ready_at=now() WHERE id=sqlc.arg(id)::text::uuid;

-- name: AbandonCustomerFiles :exec
UPDATE agent_customer_files SET expires_at=now() WHERE id=sqlc.arg(id)::text::uuid AND ready_at IS NULL;

-- name: UseCustomerFiles :one
-- Keeps the files at least another while, so the sweep never meets a run
-- that is being admitted.
UPDATE agent_customer_files SET expires_at=greatest(expires_at, now()+make_interval(secs=>sqlc.arg(ttl_sec)::integer))
 WHERE id=sqlc.arg(id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND tenant_id=sqlc.arg(tenant_id)::text::uuid AND ready_at IS NOT NULL
 RETURNING sha256, bytes;

-- name: ExpiredCustomerFiles :one
-- The longest expired upload that no unfinished run and no open conversation
-- needs.
SELECT f.id::text AS id, f.account_id::text AS account_id, f.sha256 FROM agent_customer_files f
 WHERE f.expires_at<now()
  AND NOT EXISTS (SELECT 1 FROM agent_runs r WHERE r.account_id=f.account_id AND r.source_sha256=f.sha256 AND r.finished_at IS NULL)
  AND NOT EXISTS (SELECT 1 FROM agent_conversations c WHERE c.customer_files_id=f.id AND c.deleted_at IS NULL AND c.expires_at>now())
 ORDER BY f.expires_at LIMIT 1 FOR UPDATE OF f SKIP LOCKED;

-- name: DeleteCustomerFiles :exec
DELETE FROM agent_customer_files WHERE id=sqlc.arg(id)::text::uuid;

-- name: CountCustomerConversations :one
-- Open conversations customers hold: the tenant's and all of the account's.
SELECT (count(*) FILTER (WHERE tenant_id=sqlc.arg(tenant_id)::text::uuid))::integer AS tenant_open, count(*)::integer AS account_open
 FROM agent_conversations WHERE account_id=sqlc.arg(account_id)::text::uuid AND customer_started AND deleted_at IS NULL AND expires_at>now() AND NOT visitor;

-- name: AgentRunCustomer :one
-- What a customer hears of its run of an offered agent.
SELECT r.tenant_id::text AS tenant_id, o.title, r.state, coalesce(r.outcome_code, '')::text AS outcome_code, r.customer_started,
  coalesce(r.dedupe_key, '')::text AS dedupe_key,
  coalesce((SELECT m.conversation_id::text FROM agent_conversation_messages m JOIN agent_conversations c ON c.id=m.conversation_id
    WHERE m.run_id=r.id AND m.role='user' AND c.customer_started), '')::text AS conversation_id
 FROM agent_runs r JOIN agent_offer_revisions o ON o.agent_id=r.agent_id AND o.revision=r.offer_revision
 WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.tenant_id IS NOT NULL;

-- name: InsertTenantWebhookDeliveries :exec
-- One pending delivery per enabled receiver of the tenant's that names the event.
INSERT INTO app_webhook_deliveries (webhook_id, app_id, account_id, event, payload, source_event_id)
SELECT w.id, NULL, w.account_id, sqlc.arg(event)::text, sqlc.arg(payload)::jsonb, sqlc.narg(source_event_id)::text::uuid FROM app_webhooks w
 WHERE w.account_id=sqlc.arg(account_id)::text::uuid AND w.scope='platform_tenant' AND w.platform_tenant_id=sqlc.arg(tenant_id)::text::uuid
  AND w.enabled AND sqlc.arg(event)::text=ANY(w.event_filter);

-- name: InsertAccountWebhookDeliveries :exec
INSERT INTO app_webhook_deliveries (webhook_id, app_id, account_id, event, payload, source_event_id)
SELECT w.id, NULL, w.account_id, sqlc.arg(event)::text, sqlc.arg(payload)::jsonb, sqlc.narg(source_event_id)::text::uuid FROM app_webhooks w
 WHERE w.account_id=sqlc.arg(account_id)::text::uuid AND w.scope='account' AND w.enabled AND sqlc.arg(event)::text=ANY(w.event_filter);

-- name: RecordCustomerLimitEvent :execrows
-- One row the first time a tenant meets a limit in its period.
INSERT INTO agent_customer_limit_events (account_id, tenant_id, limit_name, agent, period_start)
 VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(tenant_id)::text::uuid, sqlc.arg(limit_name)::text, sqlc.arg(agent)::text, sqlc.arg(period_start)::date)
 ON CONFLICT DO NOTHING;

-- name: PruneCustomerLimitEvents :exec
DELETE FROM agent_customer_limit_events WHERE period_start<(now()-interval '62 days')::date;

-- name: ListStaleManagedOffers :many
-- Agents whose app released another offer than the one customers see: the
-- offer block of the released version, or none where there was one. An agent
-- its app no longer releases has none.
SELECT a.account_id::text AS account_id, a.name, coalesce(v.version, 0)::integer AS version, v.offer
 FROM agents a LEFT JOIN agent_versions v ON v.agent_id=a.id AND v.version=(app_released_agents(a.app_id,'default')->>a.name)::integer
  LEFT JOIN agent_offers o ON o.agent_id=a.id
 WHERE a.state='active' AND a.app_id IS NOT NULL
  AND (EXISTS (SELECT 1 FROM agent_versions w WHERE w.agent_id=a.id AND w.offer IS NOT NULL) OR o.managed_version IS NOT NULL)
  AND CASE WHEN v.offer IS NULL THEN o.managed_version IS NOT NULL AND o.state='active'
   ELSE o.agent_id IS NULL OR o.state<>'active' OR o.managed_version IS DISTINCT FROM v.version END
 ORDER BY a.id LIMIT sqlc.arg(max_rows)::integer OFFSET sqlc.arg(skip)::integer;

-- name: SetAgentOfferManagedVersion :exec
UPDATE agent_offers SET managed_version=sqlc.narg(managed_version)::integer, updated_at=now() WHERE agent_id=sqlc.arg(agent_id)::text::uuid;

-- name: AgentMissionFiles :many
-- The files on these tasks, or on every task of the mission.
SELECT * FROM agent_mission_files WHERE mission_id = sqlc.arg(mission_id)::uuid AND ready_at IS NOT NULL AND removed_at IS NULL
 AND (sqlc.arg(all_tasks)::boolean OR number = ANY(sqlc.arg(numbers)::integer[]))
 ORDER BY number, name;

-- name: AgentMissionFileUse :one
-- What is stored or being uploaded: files on one task, and bytes of the
-- mission and of its account.
SELECT count(*) FILTER (WHERE mission_id = sqlc.arg(mission_id)::uuid AND number = sqlc.arg(number))::integer AS task_files,
 coalesce(sum(bytes) FILTER (WHERE mission_id = sqlc.arg(mission_id)::uuid), 0)::bigint AS mission_bytes,
 coalesce(sum(bytes), 0)::bigint AS account_bytes
 FROM agent_mission_files WHERE account_id = sqlc.arg(account_id) AND removed_at IS NULL;

-- name: InsertAgentMissionFile :one
INSERT INTO agent_mission_files (account_id, mission_id, number, name, bytes, sha256, author_id, author, author_kind, created_at)
VALUES (sqlc.arg(account_id), sqlc.arg(mission_id)::uuid, sqlc.arg(number), sqlc.arg(name), sqlc.arg(bytes), sqlc.arg(sha256), sqlc.arg(author_id),
 sqlc.arg(author), sqlc.arg(author_kind), sqlc.arg(created_at))
RETURNING *;

-- name: PendingAgentMissionFile :one
SELECT * FROM agent_mission_files WHERE id = sqlc.arg(id) AND mission_id = sqlc.arg(mission_id)::uuid AND number = sqlc.arg(number)
 AND author_id = sqlc.arg(author_id) AND ready_at IS NULL AND removed_at IS NULL FOR UPDATE;

-- name: CompleteAgentMissionFile :one
UPDATE agent_mission_files SET ready_at = sqlc.arg(as_of)::timestamptz WHERE id = sqlc.arg(id) RETURNING *;

-- name: RemoveAgentMissionFile :exec
UPDATE agent_mission_files SET removed_at = sqlc.arg(as_of)::timestamptz WHERE id = sqlc.arg(id) AND removed_at IS NULL;

-- name: AbandonAgentMissionFile :exec
UPDATE agent_mission_files SET removed_at = sqlc.arg(as_of)::timestamptz WHERE id = sqlc.arg(id) AND ready_at IS NULL AND removed_at IS NULL;

-- name: UnusedAgentMissionFile :one
-- One file whose bytes can go: removed, of a deleted mission, or of an
-- upload that never finished.
SELECT id, account_id FROM agent_mission_files
 WHERE mission_id IS NULL OR removed_at IS NOT NULL OR ready_at IS NULL AND created_at < sqlc.arg(started_before)::timestamptz
 ORDER BY created_at LIMIT 1 FOR UPDATE SKIP LOCKED;

-- name: DeleteAgentMissionFile :exec
DELETE FROM agent_mission_files WHERE id = $1;

-- name: AgentMissionFeedEnd :one
-- The newest event a feed may show now.
SELECT coalesce(max(id), 0)::bigint AS id FROM agent_mission_events WHERE mission_id = sqlc.arg(mission_id) AND at <= sqlc.arg(settled_before)::timestamptz AND NOT outside;

-- name: AgentMissionOpenQuestions :many
-- The question each blocked task waits on.
SELECT DISTINCT ON (x.number) x.* FROM agent_mission_task_messages x
 JOIN agent_mission_tasks t ON t.mission_id = x.mission_id AND t.number = x.number AND t.state = 'blocked'
 WHERE x.mission_id = sqlc.arg(mission_id) AND x.kind = 'question'
 ORDER BY x.number, x.seq DESC;

-- name: AgentMissionLatestMessages :many
SELECT * FROM agent_mission_task_messages WHERE mission_id = sqlc.arg(mission_id) ORDER BY seq DESC LIMIT sqlc.arg(max_rows)::integer;

-- ADR-20261227203000: a seller's public page, the customers who sign up on
-- it, and what they may spend.

-- name: LockAccountSignups :exec
-- Serializes one seller's sign-up emails and new customers, so their limits
-- hold. It is not the admission lock: strangers must not slow down runs.
SELECT pg_advisory_xact_lock(hashtextextended('agent-signups:' || sqlc.arg(account_id)::text, 0));

-- name: GetAgentPublicPage :one
SELECT account_id::text AS account_id, slug, COALESCE(signup_plan_id::text,'')::text AS signup_plan_id, signups_per_day, COALESCE(auth_app,'')::text AS auth_app, show_ratings, updated_at
 FROM agent_public_pages
 WHERE (sqlc.narg(account_id)::text IS NOT NULL AND account_id=sqlc.narg(account_id)::text::uuid)
 OR (sqlc.narg(slug)::text IS NOT NULL AND slug=sqlc.narg(slug)::text);

-- name: PutAgentPublicPage :execrows
INSERT INTO agent_public_pages (account_id,slug,signup_plan_id,signups_per_day,auth_app,show_ratings)
 SELECT p.account_id,sqlc.arg(slug)::text,p.id,sqlc.arg(signups_per_day)::integer,sqlc.narg(auth_app)::text,sqlc.arg(show_ratings)::boolean FROM platform_tenant_plans p
 WHERE p.id=sqlc.arg(signup_plan_id)::text::uuid AND p.account_id=sqlc.arg(account_id)::text::uuid
 ON CONFLICT (account_id) DO UPDATE SET slug=EXCLUDED.slug,signup_plan_id=EXCLUDED.signup_plan_id,
  signups_per_day=EXCLUDED.signups_per_day,auth_app=EXCLUDED.auth_app,show_ratings=EXCLUDED.show_ratings,updated_at=now();

-- name: CloseAgentPublicPage :exec
-- The slug stays: customers who signed up still sign in there.
UPDATE agent_public_pages SET signup_plan_id=NULL,updated_at=now()
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND signup_plan_id IS NOT NULL;

-- name: GetAgentCustomerLogin :one
SELECT l.tenant_id::text AS tenant_id,(t.status='active')::boolean AS active
 FROM agent_customer_logins l JOIN platform_tenants t ON t.id=l.tenant_id AND t.account_id=l.account_id
 WHERE l.account_id=sqlc.arg(account_id)::text::uuid AND l.subject_sha256=sqlc.arg(subject_sha256)::text;

-- name: CountAgentSignupsToday :one
SELECT count(DISTINCT tenant_id)::integer FROM agent_customer_logins
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND created_at>=date_trunc('day',now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC';

-- name: AgentMailboxHasCustomer :one
SELECT EXISTS (SELECT 1 FROM agent_customer_logins WHERE account_id=sqlc.arg(account_id)::text::uuid AND mailbox_sha256=sqlc.arg(mailbox_sha256)::text);

-- name: CountAgentSignupLinks :one
-- usable: the address has an emailed link it can still use.
SELECT count(*) FILTER (WHERE mailbox_sha256=sqlc.arg(mailbox_sha256)::text)::integer AS mailbox,
  count(*) FILTER (WHERE subject_sha256=sqlc.arg(subject_sha256)::text AND used_at IS NULL AND expires_at>now())::integer AS usable,
  count(*) FILTER (WHERE new_customer)::integer AS new_customers
 FROM agent_signup_links WHERE account_id=sqlc.arg(account_id)::text::uuid AND emailed AND created_at>now()-interval '1 day';

-- name: InsertAgentSignupLink :one
INSERT INTO agent_signup_links (account_id,email,subject_sha256,mailbox_sha256,new_customer,emailed,link_sha256,expires_at)
 VALUES (sqlc.arg(account_id)::text::uuid,sqlc.arg(email)::text,sqlc.arg(subject_sha256)::text,sqlc.arg(mailbox_sha256)::text,sqlc.arg(new_customer)::boolean,sqlc.arg(emailed)::boolean,
  sqlc.arg(link_sha256)::text,now()+make_interval(secs=>sqlc.arg(ttl_sec)::integer))
 RETURNING expires_at;

-- name: DeleteOldAgentSignupLinks :exec
DELETE FROM agent_signup_links WHERE id IN (
 SELECT e.id FROM agent_signup_links e WHERE e.created_at<=now()-interval '1 day' ORDER BY e.created_at LIMIT 100 FOR UPDATE SKIP LOCKED);

-- name: GetAgentSignupLink :one
SELECT account_id::text AS account_id,email,subject_sha256,mailbox_sha256 FROM agent_signup_links
 WHERE link_sha256=sqlc.arg(link_sha256)::text AND used_at IS NULL AND expires_at>now();

-- name: UseAgentSignupLink :execrows
UPDATE agent_signup_links SET used_at=now() WHERE link_sha256=sqlc.arg(link_sha256)::text AND used_at IS NULL AND expires_at>now();

-- name: InsertAgentCustomerLogin :exec
INSERT INTO agent_customer_logins (account_id,subject_sha256,mailbox_sha256,tenant_id)
 VALUES (sqlc.arg(account_id)::text::uuid,sqlc.arg(subject_sha256)::text,sqlc.arg(mailbox_sha256)::text,sqlc.arg(tenant_id)::text::uuid);

-- name: StartAgentCustomerTrial :exec
INSERT INTO agent_customer_standing (tenant_id,account_id) VALUES (sqlc.arg(tenant_id)::text::uuid,sqlc.arg(account_id)::text::uuid)
 ON CONFLICT (tenant_id) DO NOTHING;

-- name: GetAgentCustomerStanding :one
SELECT state FROM agent_customer_standing WHERE tenant_id=sqlc.arg(tenant_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid;

-- name: SetAgentCustomerStanding :execrows
-- Only a customer who signed up has a standing.
UPDATE agent_customer_standing SET state=sqlc.arg(state)::text,updated_at=now()
 WHERE tenant_id=sqlc.arg(tenant_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid;

-- name: GetAgentCustomerCard :one
-- The Stripe customer a tenant's card is or will be saved to. Statements bill
-- the one in external_ref, so that one wins. own_ref: the seller put its own
-- reference there, which a card must not replace.
SELECT s.state,t.name,(t.external_ref !~ '^(agent-signup:|cus_[A-Za-z0-9]{1,250}$)')::boolean AS own_ref,COALESCE(CASE WHEN t.external_ref ~ '^cus_[A-Za-z0-9]{1,250}$' THEN t.external_ref ELSE s.stripe_customer END,'')::text AS stripe_customer
 FROM agent_customer_standing s JOIN platform_tenants t ON t.id=s.tenant_id AND t.account_id=s.account_id
 WHERE s.tenant_id=sqlc.arg(tenant_id)::text::uuid AND s.account_id=sqlc.arg(account_id)::text::uuid;

-- name: SetAgentStripeCustomer :execrows
-- The new customer has no card yet, so a card saved to the last one no longer
-- opens paid runs.
UPDATE agent_customer_standing SET stripe_customer=sqlc.arg(stripe_customer)::text,state=CASE WHEN state='card' THEN 'trial' ELSE state END,updated_at=now()
 WHERE tenant_id=sqlc.arg(tenant_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid;

-- name: SetAgentCustomerCard :execrows
-- A card does not lift the seller's own hold.
UPDATE agent_customer_standing SET state='card',updated_at=now()
 WHERE tenant_id=sqlc.arg(tenant_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND state<>'held';

-- name: UnbillTenantInStripe :exec
-- Statements stop billing a Stripe customer that is gone.
UPDATE platform_tenants SET external_ref='agent-signup:' || id::text,updated_at=now()
 WHERE id=sqlc.arg(tenant_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND external_ref ~ '^cus_[A-Za-z0-9]{1,250}$';

-- name: BillTenantInStripe :execrows
-- Never replaces the seller's own reference.
UPDATE platform_tenants SET external_ref=sqlc.arg(stripe_customer)::text,updated_at=now()
 WHERE id=sqlc.arg(tenant_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND status='active'
 AND external_ref ~ '^(agent-signup:|cus_[A-Za-z0-9]{1,250}$)';

-- name: ListPublicAgents :many
-- What strangers see of the plan's agents. The input schema, the markup and
-- the seller's own names stay out.
SELECT a.name AS agent_name, r.title, r.description, coalesce(r.agent_version, 0)::integer AS agent_version,
  r.pricing_model, r.price_millicents, r.ai_markup_basis_points, r.compute_millicents_per_gb_hour, r.charge_failed_runs, r.charge_failed_checks,
  r.model_key, r.trial_runs, r.connections, r.files, r.chat, r.chat_pricing, coalesce(r.chat_messages_max, 0)::integer AS chat_messages_max
 FROM platform_tenant_plan_agents p JOIN agents a ON a.id=p.agent_id JOIN agent_offers o ON o.agent_id=a.id
  JOIN agent_offer_revisions r ON r.agent_id=o.agent_id AND r.revision=o.latest_revision
 WHERE p.account_id=sqlc.arg(account_id)::text::uuid AND p.plan_id=sqlc.arg(plan_id)::text::uuid
  AND a.state='active' AND o.state='active' AND r.customer_start
 ORDER BY a.name;

-- name: ListAgentSignups :many
-- The customers who signed up, newest first.
SELECT t.id::text AS tenant_id,t.name,t.status,s.state AS standing,s.created_at
 FROM agent_customer_standing s JOIN platform_tenants t ON t.id=s.tenant_id AND t.account_id=s.account_id
 WHERE s.account_id=sqlc.arg(account_id)::text::uuid AND (sqlc.narg(standing)::text IS NULL OR s.state=sqlc.narg(standing)::text)
 AND EXISTS (SELECT 1 FROM agent_customer_logins l WHERE l.account_id=s.account_id AND l.tenant_id=s.tenant_id)
 ORDER BY s.created_at DESC,s.tenant_id DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: InsertPageSession :exec
INSERT INTO agent_page_sessions (account_id,tenant_id,seller_name,scopes,session_sha256,site,expires_at)
 VALUES (sqlc.arg(account_id)::text::uuid,sqlc.arg(tenant_id)::text::uuid,sqlc.arg(seller_name)::text,sqlc.arg(scopes)::text[],
  sqlc.arg(session_sha256)::text,sqlc.narg(site)::text,now()+make_interval(secs=>sqlc.arg(ttl_sec)::integer));

-- ADR-20261231165000: the widget on the seller's sites.

-- name: GetAgentWidget :one
SELECT w.account_id::text AS account_id,w.widget_key,w.sites,w.visitor_messages,w.visitor_messages_per_day,
  COALESCE(w.visitor_tenant_id::text,'')::text AS visitor_tenant_id,w.updated_at,COALESCE(t.status<>'active',false)::boolean AS visitors_suspended
 FROM agent_widgets w LEFT JOIN platform_tenants t ON t.id=w.visitor_tenant_id AND t.account_id=w.account_id
 WHERE (sqlc.narg(account_id)::text IS NOT NULL AND w.account_id=sqlc.narg(account_id)::text::uuid)
 OR (sqlc.narg(widget_key)::text IS NOT NULL AND w.widget_key=sqlc.narg(widget_key)::text);

-- name: PutAgentWidget :exec
-- The key stays when the settings change.
INSERT INTO agent_widgets (account_id,widget_key,sites,visitor_messages,visitor_messages_per_day,visitor_tenant_id)
 VALUES (sqlc.arg(account_id)::text::uuid,sqlc.arg(widget_key)::text,sqlc.arg(sites)::text[],sqlc.arg(visitor_messages)::integer,
  sqlc.arg(visitor_messages_per_day)::integer,sqlc.narg(visitor_tenant_id)::text::uuid)
 ON CONFLICT (account_id) DO UPDATE SET sites=EXCLUDED.sites,visitor_messages=EXCLUDED.visitor_messages,visitor_messages_per_day=EXCLUDED.visitor_messages_per_day,
  visitor_tenant_id=COALESCE(EXCLUDED.visitor_tenant_id,agent_widgets.visitor_tenant_id),updated_at=now();

-- name: CloseAgentWidget :exec
UPDATE agent_widgets SET sites='{}',visitor_messages=0,updated_at=now() WHERE account_id=sqlc.arg(account_id)::text::uuid;

-- name: HoldAgentVisitors :exec
-- The visitors' tenant gets free runs only, like a customer the seller holds.
INSERT INTO agent_customer_standing (tenant_id,account_id,state) VALUES (sqlc.arg(tenant_id)::text::uuid,sqlc.arg(account_id)::text::uuid,'held')
 ON CONFLICT (tenant_id) DO NOTHING;

-- name: GetAgentVisitorLimits :one
-- What visitors without a sign-in may send, if the tenant is theirs. They stop
-- with the page's sign-ups.
SELECT (CASE WHEN p.signup_plan_id IS NULL THEN 0 ELSE w.visitor_messages END)::integer AS messages,w.visitor_messages_per_day
 FROM agent_widgets w LEFT JOIN agent_public_pages p ON p.account_id=w.account_id
 WHERE w.account_id=sqlc.arg(account_id)::text::uuid AND w.visitor_tenant_id=sqlc.arg(tenant_id)::text::uuid;

-- name: ListVisitorAgents :many
-- The plan's agents that talk and need nothing from a customer.
SELECT a.name AS agent_name, coalesce(r.agent_version, 0)::integer AS agent_version
 FROM platform_tenant_plan_agents p JOIN agents a ON a.id=p.agent_id JOIN agent_offers o ON o.agent_id=a.id
  JOIN agent_offer_revisions r ON r.agent_id=o.agent_id AND r.revision=o.latest_revision
 WHERE p.account_id=sqlc.arg(account_id)::text::uuid AND p.plan_id=sqlc.arg(plan_id)::text::uuid
  AND a.state='active' AND o.state='active' AND r.customer_start AND r.chat AND r.files<>'required' AND r.model_key<>'customer'
  AND coalesce(r.connections::jsonb, '[]'::jsonb) IN ('[]'::jsonb,'null'::jsonb) AND coalesce(r.input_schema::jsonb->'required', '[]'::jsonb) IN ('[]'::jsonb,'null'::jsonb)
 ORDER BY a.name;

-- name: InsertVisitorSession :execrows
INSERT INTO agent_page_sessions (account_id,tenant_id,seller_name,scopes,session_sha256,site,visitor,expires_at)
 SELECT w.account_id,w.visitor_tenant_id,'',sqlc.arg(scopes)::text[],sqlc.arg(session_sha256)::text,sqlc.arg(site)::text,true,now()+make_interval(secs=>sqlc.arg(ttl_sec)::integer)
 FROM agent_widgets w WHERE w.account_id=sqlc.arg(account_id)::text::uuid AND w.visitor_messages>0 AND sqlc.arg(site)::text=ANY(w.sites);

-- name: SetVisitorConversation :execrows
-- A visitor's session gets one conversation, once.
WITH given AS (
 UPDATE agent_page_sessions SET conversation_id=sqlc.arg(conversation_id)::text::uuid
  WHERE id=sqlc.arg(session_id)::text::uuid AND tenant_id=sqlc.arg(tenant_id)::text::uuid AND visitor AND conversation_id IS NULL
 RETURNING conversation_id)
UPDATE agent_conversations c SET visitor=true FROM given WHERE c.id=given.conversation_id;

-- name: ListDeploymentVolumes :many
-- The volume versions a deployment's VMs attach, in their drive order
-- (ADR-20261228093500 §2).
SELECT volume_id::text AS volume_id, version_id::text AS version_id, mount_path
 FROM deployment_volume_attachments WHERE deployment_id=sqlc.arg(deployment_id)::text::uuid ORDER BY position;

-- name: LockAppForVolumes :one
-- An app whose volumes change; two changes at once run one after the other.
SELECT id::text AS id FROM apps WHERE id=sqlc.arg(app_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid
  AND deleted_at IS NULL FOR UPDATE;

-- name: ListAppVolumes :many
-- The volumes an app attaches (ADR-20261228093500 §1), the newest version of
-- each, and the version its newest live production deployment reads.
SELECT a.volume_id::text AS volume_id, v.name, a.mount_path, coalesce(a.version_id::text, '')::text AS version_id,
  coalesce(v.latest_version_id::text, '')::text AS latest_version_id,
  coalesce((SELECT da.version_id::text FROM deployment_volume_attachments da JOIN deployments d ON d.id=da.deployment_id
             WHERE d.app_id=a.app_id AND da.volume_id=a.volume_id AND d.status='live' AND d.deleted_at IS NULL
               AND d.scope IN ('default', 'production')
             ORDER BY d.created_at DESC, d.id DESC LIMIT 1), '')::text AS deployed_version_id
 FROM app_volume_attachments a JOIN sandbox_named_volumes v ON v.id=a.volume_id
 WHERE a.app_id=sqlc.arg(app_id)::text::uuid ORDER BY a.position;

-- name: DeleteAppVolumes :exec
DELETE FROM app_volume_attachments WHERE app_id=sqlc.arg(app_id)::text::uuid;

-- name: InsertAppVolume :exec
INSERT INTO app_volume_attachments (app_id, volume_id, account_id, version_id, mount_path, position)
 VALUES (sqlc.arg(app_id)::text::uuid, sqlc.arg(volume_id)::text::uuid, sqlc.arg(account_id)::text::uuid,
  nullif(sqlc.arg(version_id)::text, '')::uuid, sqlc.arg(mount_path)::text, sqlc.arg(position)::smallint);

-- name: LockJobForVolumes :one
SELECT id::text FROM jobs WHERE id=sqlc.arg(job_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND status<>'deleted' FOR UPDATE;

-- name: ListJobVolumes :many
-- The volumes a job attaches (ADR-20261228093500 §4).
SELECT a.job_id::text AS job_id, a.volume_id::text AS volume_id, v.name, a.mode, a.mount_path, coalesce(a.version_id::text, '')::text AS version_id
 FROM job_volume_attachments a JOIN sandbox_named_volumes v ON v.id=a.volume_id
 WHERE a.job_id=ANY(sqlc.arg(job_ids)::text[]::uuid[]) ORDER BY a.job_id, a.position;

-- name: DeleteJobVolumes :exec
DELETE FROM job_volume_attachments WHERE job_id=sqlc.arg(job_id)::text::uuid;

-- name: InsertJobVolume :exec
INSERT INTO job_volume_attachments (job_id, volume_id, account_id, mode, version_id, mount_path, position)
 VALUES (sqlc.arg(job_id)::text::uuid, sqlc.arg(volume_id)::text::uuid, sqlc.arg(account_id)::text::uuid, sqlc.arg(mode)::text,
  nullif(sqlc.arg(version_id)::text, '')::uuid, sqlc.arg(mount_path)::text, sqlc.arg(position)::smallint);

-- name: ListJobRunVolumes :many
-- What a run attaches. stored: the version it reads is still there, which a
-- run that ended and was opened again cannot count on.
SELECT a.volume_id::text AS volume_id, coalesce(v.name, '')::text AS name, a.mode, a.mount_path, coalesce(v.size_gb, 0)::integer AS size_gb,
  coalesce(a.version_id::text, '')::text AS version_id, coalesce(a.published_version_id::text, '')::text AS published_version_id,
  (a.version_id IS NULL OR EXISTS (SELECT 1 FROM sandbox_named_volume_versions x WHERE x.id=a.version_id AND x.state='stored'))::boolean AS stored
 FROM job_run_volume_attachments a LEFT JOIN sandbox_named_volumes v ON v.id=a.volume_id
 WHERE a.run_id=sqlc.arg(run_id)::text::uuid ORDER BY a.position;

-- name: LockJobRunForVolumeWrite :one
-- Locked before the volume, as the run's end updates them. No row: the run
-- ended.
SELECT account_id::text AS account_id, tasks FROM job_runs
 WHERE id=sqlc.arg(run_id)::text::uuid AND aggregate_status IN ('queued', 'running') FOR SHARE;

-- name: TakeJobRunVolumeWriter :execrows
-- The writer lease, for the run: its attempts keep it until the run ends.
UPDATE sandbox_named_volumes SET writer_job_run_id=sqlc.arg(run_id)::text::uuid, updated_at=now()
 WHERE id=sqlc.arg(volume_id)::text::uuid AND writer_session_id IS NULL
   AND (writer_job_run_id IS NULL OR writer_job_run_id=sqlc.arg(run_id)::text::uuid);

-- name: SetJobRunVolumeBase :exec
-- The version the run's next attempt writes over.
UPDATE job_run_volume_attachments SET version_id=nullif(sqlc.arg(version_id)::text, '')::uuid, publishing_instance_id=NULL, output_manifest=NULL
 WHERE run_id=sqlc.arg(run_id)::text::uuid AND volume_id=sqlc.arg(volume_id)::text::uuid AND mode='rw';

-- name: BeginJobVolumePublish :one
-- The attempt succeeded and its output is being stored: a scheduler that
-- restarts goes on from here, and the task's lease lasts as long as the
-- upload may. No row: another attempt has the task.
WITH task AS (
  UPDATE job_tasks SET lease_expires_at=greatest(lease_expires_at, now() + make_interval(secs => sqlc.arg(lease_seconds)::double precision))
   WHERE run_id=sqlc.arg(run_id)::text::uuid AND instance_id=sqlc.arg(instance_id)::text::uuid
     AND lease_token=sqlc.arg(lease_token)::text AND status='claimed'
  RETURNING run_id
)
UPDATE job_run_volume_attachments a SET publishing_instance_id=sqlc.arg(instance_id)::text::uuid,
  output_manifest=coalesce(sqlc.narg(output_manifest)::jsonb, a.output_manifest)
 FROM task WHERE a.run_id=task.run_id AND a.mode='rw'
RETURNING a.volume_id::text AS volume_id, a.account_id::text AS account_id, a.output_manifest;

-- name: RecordJobVolumeVersion :execrows
-- The attempt's output is the volume's newest version. Only the attempt that
-- holds the task records one, and only while its run has the writer lease.
WITH held AS (
  SELECT v.id, v.account_id, a.run_id FROM job_run_volume_attachments a JOIN sandbox_named_volumes v ON v.id=a.volume_id
    JOIN job_tasks t ON t.run_id=a.run_id AND t.instance_id=a.publishing_instance_id AND t.status='claimed'
   WHERE a.run_id=sqlc.arg(run_id)::text::uuid AND a.mode='rw' AND a.publishing_instance_id=sqlc.arg(instance_id)::text::uuid
     AND t.lease_token=sqlc.arg(lease_token)::text AND v.writer_job_run_id=a.run_id AND v.deleted_at IS NULL
), version AS (
  INSERT INTO sandbox_named_volume_versions (id, volume_id, account_id, job_run_id, node_id, reason, state, size_bytes,
    data_chunks, uploaded_bytes, stored_at)
  SELECT sqlc.arg(version_id)::text::uuid, h.id, h.account_id, h.run_id, sqlc.arg(node_id)::text, 'end', 'stored',
    sqlc.arg(size_bytes)::bigint, sqlc.arg(data_chunks)::integer, sqlc.arg(uploaded_bytes)::bigint, now()
   FROM held h
  ON CONFLICT (id) DO NOTHING
  RETURNING id, volume_id
), published AS (
  UPDATE job_run_volume_attachments a SET published_version_id=x.id FROM version x
   WHERE a.run_id=sqlc.arg(run_id)::text::uuid AND a.volume_id=x.volume_id
)
UPDATE sandbox_named_volumes v SET latest_version_id=x.id, unsaved_writes=false, updated_at=now() FROM version x WHERE v.id=x.volume_id;

-- name: PublishingJobAttempts :many
-- Attempts whose output is being stored, which a scheduler that restarted
-- goes on with.
SELECT a.run_id::text AS run_id, a.account_id::text AS account_id, t.task_index, t.instance_id::text AS instance_id, t.lease_token::text AS lease_token
 FROM job_run_volume_attachments a JOIN job_tasks t ON t.run_id=a.run_id AND t.instance_id=a.publishing_instance_id
 WHERE a.publishing_instance_id IS NOT NULL AND t.status='claimed' AND t.lease_token IS NOT NULL AND t.lease_expires_at > now()
 ORDER BY a.created_at LIMIT sqlc.arg(max_rows)::integer;

-- name: CountJobsOfSandboxNamedVolume :one
-- Jobs that attach the volume, or have a run that does and has not ended.
SELECT count(*)::bigint FROM (
 SELECT a.job_id FROM job_volume_attachments a JOIN jobs j ON j.id=a.job_id
  WHERE a.volume_id=sqlc.arg(volume_id)::text::uuid AND j.status<>'deleted'
 UNION
 SELECT r.job_id FROM job_run_volume_attachments a JOIN job_runs r ON r.id=a.run_id
  WHERE a.volume_id=sqlc.arg(volume_id)::text::uuid AND r.aggregate_status IN ('queued', 'running')
) x;

-- name: UseAgentTraceAccount :one
-- Locks the account's row for one export, and starts a new month's counters.
INSERT INTO agent_trace_accounts AS t (account_id, usage_month)
VALUES (sqlc.arg(account_id)::text::uuid, date_trunc('month', now() AT TIME ZONE 'UTC')::date)
ON CONFLICT (account_id) DO UPDATE SET usage_month=excluded.usage_month,
  spans=CASE WHEN t.usage_month=excluded.usage_month THEN t.spans ELSE 0 END,
  refused_spans=CASE WHEN t.usage_month=excluded.usage_month THEN t.refused_spans ELSE 0 END,
  content_bytes=CASE WHEN t.usage_month=excluded.usage_month THEN t.content_bytes ELSE 0 END
RETURNING record_content, spans, refused_spans, content_bytes;

-- name: GetAgentTraceAccount :one
SELECT record_content,
  (CASE WHEN usage_month=date_trunc('month', now() AT TIME ZONE 'UTC')::date THEN spans ELSE 0 END)::bigint AS spans,
  (CASE WHEN usage_month=date_trunc('month', now() AT TIME ZONE 'UTC')::date THEN refused_spans ELSE 0 END)::bigint AS refused_spans,
  (CASE WHEN usage_month=date_trunc('month', now() AT TIME ZONE 'UTC')::date THEN content_bytes ELSE 0 END)::bigint AS content_bytes
 FROM agent_trace_accounts WHERE account_id=sqlc.arg(account_id)::text::uuid;

-- name: SetAgentTraceContent :exec
INSERT INTO agent_trace_accounts (account_id, usage_month, record_content)
VALUES (sqlc.arg(account_id)::text::uuid, date_trunc('month', now() AT TIME ZONE 'UTC')::date, sqlc.arg(record_content))
ON CONFLICT (account_id) DO UPDATE SET record_content=excluded.record_content;

-- name: AddAgentTraceUsage :exec
UPDATE agent_trace_accounts SET spans=spans+sqlc.arg(spans)::bigint, refused_spans=refused_spans+sqlc.arg(refused_spans)::bigint,
  content_bytes=content_bytes+sqlc.arg(content_bytes)::bigint
 WHERE account_id=sqlc.arg(account_id)::text::uuid;

-- name: AgentTraceSpanCounts :many
SELECT trace_id::text AS trace_id, spans FROM agent_traces
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND trace_id=ANY(sqlc.arg(trace_ids)::text[]::uuid[]);

-- name: InsertAgentTrace :exec
INSERT INTO agent_traces (account_id, trace_id, started_at, ended_at)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(trace_id)::text::uuid, sqlc.arg(started_at), sqlc.arg(ended_at))
ON CONFLICT (account_id, trace_id) DO NOTHING;

-- name: InsertAgentTraceSpans :many
-- An exporter sends a batch again when it saw no answer, so a span that is
-- there already is left as it is and not returned.
INSERT INTO agent_trace_spans (account_id, trace_id, span_id, parent_id, name, kind, agent, provider, model, tool, failed, error_type,
  started_at, ended_at, input_tokens, output_tokens, cached_tokens, cost_micros)
SELECT sqlc.arg(account_id)::text::uuid, s.trace_id, s.span_id, s.parent_id, s.name, s.kind, s.agent, s.provider, s.model, s.tool, s.failed, s.error_type,
  s.started_at, s.ended_at, s.input_tokens, s.output_tokens, s.cached_tokens, s.cost_micros
 FROM jsonb_to_recordset(sqlc.arg(spans)::jsonb) AS s(trace_id uuid, span_id text, parent_id text, name text, kind text, agent text, provider text,
   model text, tool text, failed boolean, error_type text, started_at timestamptz, ended_at timestamptz, input_tokens bigint, output_tokens bigint, cached_tokens bigint, cost_micros bigint)
ON CONFLICT (account_id, trace_id, span_id) DO NOTHING
RETURNING trace_id::text AS trace_id, span_id;

-- name: InsertAgentTraceSpanContent :exec
INSERT INTO agent_trace_span_contents (account_id, trace_id, span_id, input, input_truncated, output, output_truncated, error, loop_key)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(trace_id)::text::uuid, sqlc.arg(span_id), sqlc.arg(input), sqlc.arg(input_truncated),
  sqlc.arg(output), sqlc.arg(output_truncated), sqlc.arg(error), sqlc.arg(loop_key));

-- name: AddToAgentTrace :exec
-- A trace's spans come in any order and in many exports. The first agent,
-- name and conversation that is known stays, unless the root span names one.
UPDATE agent_traces SET
  agent=CASE WHEN sqlc.arg(agent)::text<>'' AND (agent='' OR sqlc.arg(root)::boolean) THEN sqlc.arg(agent)::text ELSE agent END,
  name=CASE WHEN sqlc.arg(name)::text<>'' AND (name='' OR sqlc.arg(root)::boolean) THEN sqlc.arg(name)::text ELSE name END,
  service=CASE WHEN service='' THEN sqlc.arg(service)::text ELSE service END,
  conversation=CASE WHEN conversation='' THEN sqlc.arg(conversation)::text ELSE conversation END,
  failed=failed OR sqlc.arg(failed)::boolean,
  started_at=least(started_at, sqlc.arg(started_at)::timestamptz), ended_at=greatest(ended_at, sqlc.arg(ended_at)::timestamptz),
  spans=spans+sqlc.arg(spans)::integer, model_calls=model_calls+sqlc.arg(model_calls)::integer, tool_calls=tool_calls+sqlc.arg(tool_calls)::integer,
  errors=errors+sqlc.arg(errors)::integer, input_tokens=input_tokens+sqlc.arg(input_tokens)::bigint, output_tokens=output_tokens+sqlc.arg(output_tokens)::bigint,
  cost_micros=cost_micros+sqlc.arg(cost_micros)::bigint, unpriced_calls=unpriced_calls+sqlc.arg(unpriced_calls)::integer, settle_at=least(settle_at, now()+sqlc.arg(quiet_seconds)::integer*interval '1 second'), root_seen=root_seen OR sqlc.arg(root)::boolean, updated_at=now(),
  failed_at=CASE WHEN failed_at IS NULL AND sqlc.arg(failed)::boolean THEN now() ELSE failed_at END
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND trace_id=sqlc.arg(trace_id)::text::uuid;

-- name: ListAgentTraces :many
SELECT trace_id::text AS trace_id, (CASE WHEN agent<>'' THEN agent ELSE service END)::text AS agent, name, conversation, failed, started_at, ended_at, spans, model_calls, tool_calls, errors, input_tokens, output_tokens,
  cost_micros, unpriced_calls, coalesce(loop_tool,'')::text AS loop_tool, coalesce(loop_repeats,0)::integer AS loop_repeats, coalesce(loop_calls,0)::integer AS loop_calls
 FROM agent_traces t
 WHERE account_id=sqlc.arg(account_id)::text::uuid
   AND (sqlc.arg(agent)::text='' OR CASE WHEN agent<>'' THEN agent ELSE service END=sqlc.arg(agent)::text)
   AND (sqlc.arg(conversation)::text='' OR conversation=sqlc.arg(conversation)::text)
   AND (sqlc.narg(failed)::boolean IS NULL OR failed=sqlc.narg(failed)::boolean)
   AND (sqlc.narg(looped)::boolean IS NULL OR (loop_tool IS NOT NULL)=sqlc.narg(looped)::boolean)
   AND cost_micros>=sqlc.arg(min_cost_micros)::bigint
   AND ended_at-started_at>=sqlc.arg(min_duration_ms)::bigint*interval '1 millisecond'
   AND (sqlc.narg(since)::timestamptz IS NULL OR created_at>=sqlc.narg(since)::timestamptz)
   AND (sqlc.narg(until)::timestamptz IS NULL OR created_at<sqlc.narg(until)::timestamptz)
   AND (sqlc.narg(score_below)::double precision IS NULL OR EXISTS (SELECT 1 FROM agent_trace_scores sc WHERE sc.account_id=t.account_id AND sc.trace_id=t.trace_id
     AND sc.value<sqlc.narg(score_below)::double precision AND (sqlc.arg(score_name)::text='' OR sc.name=sqlc.arg(score_name)::text)))
   AND (sqlc.arg(tool)::text='' AND sqlc.arg(model)::text='' OR EXISTS (SELECT 1 FROM agent_trace_spans sp WHERE sp.account_id=t.account_id AND sp.trace_id=t.trace_id
     AND (sqlc.arg(tool)::text='' OR sp.tool=sqlc.arg(tool)::text) AND (sqlc.arg(model)::text='' OR sp.model=sqlc.arg(model)::text)))
   -- text_pattern is an escaped LIKE pattern. Text is kept for a few days only.
   AND (sqlc.arg(text_pattern)::text='' OR EXISTS (SELECT 1 FROM agent_trace_span_contents c WHERE c.account_id=t.account_id AND c.trace_id=t.trace_id
     AND c.created_at>now()-make_interval(days=>sqlc.arg(retention_days)::integer)
     AND (c.input ILIKE sqlc.arg(text_pattern)::text OR c.output ILIKE sqlc.arg(text_pattern)::text OR c.error ILIKE sqlc.arg(text_pattern)::text)))
   AND (sqlc.arg(before)::text='' OR (created_at, trace_id) <
     (SELECT b.created_at, b.trace_id FROM agent_traces b WHERE b.account_id=t.account_id AND b.trace_id=NULLIF(sqlc.arg(before)::text,'')::uuid))
 ORDER BY created_at DESC, trace_id DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: GetAgentTrace :one
SELECT trace_id::text AS trace_id, (CASE WHEN agent<>'' THEN agent ELSE service END)::text AS agent, name, conversation, failed, started_at, ended_at, spans, model_calls, tool_calls, errors, input_tokens, output_tokens,
  cost_micros, unpriced_calls, coalesce(loop_tool,'')::text AS loop_tool, coalesce(loop_repeats,0)::integer AS loop_repeats, coalesce(loop_calls,0)::integer AS loop_calls
 FROM agent_traces WHERE account_id=sqlc.arg(account_id)::text::uuid AND trace_id=sqlc.arg(trace_id)::text::uuid;

-- name: ListAgentTraceSpans :many
SELECT s.span_id, s.parent_id, s.name, s.kind, s.agent, s.provider, s.model, s.tool, s.failed, s.error_type, s.started_at, s.ended_at,
  s.input_tokens, s.output_tokens, s.cached_tokens, s.cost_micros,
  EXISTS (SELECT 1 FROM agent_trace_span_contents c WHERE c.account_id=s.account_id AND c.trace_id=s.trace_id AND c.span_id=s.span_id
    AND c.created_at > now()-make_interval(days=>sqlc.arg(retention_days)::integer)) AS has_content
 FROM agent_trace_spans s WHERE s.account_id=sqlc.arg(account_id)::text::uuid AND s.trace_id=sqlc.arg(trace_id)::text::uuid
 ORDER BY s.started_at, s.ended_at DESC, s.span_id;

-- name: GetAgentTraceSpanContent :one
SELECT input, input_truncated, output, output_truncated, error, created_at FROM agent_trace_span_contents
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND trace_id=sqlc.arg(trace_id)::text::uuid AND span_id=sqlc.arg(span_id)
   AND created_at > now()-make_interval(days=>sqlc.arg(retention_days)::integer);

-- name: DeleteAgentTrace :execrows
DELETE FROM agent_traces WHERE account_id=sqlc.arg(account_id)::text::uuid AND trace_id=sqlc.arg(trace_id)::text::uuid;

-- name: AgentTraceStats :many
SELECT agent, count(*)::integer AS traces, (count(*) FILTER (WHERE failed))::integer AS failed,
  sum(model_calls)::bigint AS model_calls, sum(tool_calls)::bigint AS tool_calls, sum(errors)::bigint AS errors,
  sum(input_tokens)::bigint AS input_tokens, sum(output_tokens)::bigint AS output_tokens,
  sum(cost_micros)::bigint AS cost_micros, sum(unpriced_calls)::bigint AS unpriced_calls, (count(*) FILTER (WHERE looped))::integer AS loops,
  coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM ended_at-started_at)*1000), 0)::bigint AS p50_ms,
  coalesce(percentile_cont(0.95) WITHIN GROUP (ORDER BY extract(epoch FROM ended_at-started_at)*1000), 0)::bigint AS p95_ms
 FROM (SELECT (CASE WHEN x.agent<>'' THEN x.agent ELSE x.service END)::text AS agent, x.failed, x.model_calls, x.tool_calls, x.errors, x.input_tokens, x.output_tokens, x.cost_micros, x.unpriced_calls, x.loop_tool IS NOT NULL AS looped, x.started_at, x.ended_at
        FROM agent_traces x WHERE account_id=sqlc.arg(account_id)::text::uuid AND created_at>=sqlc.arg(since)::timestamptz
         AND (sqlc.arg(agent)::text='' OR CASE WHEN x.agent<>'' THEN x.agent ELSE x.service END=sqlc.arg(agent)::text)
        ORDER BY created_at DESC LIMIT sqlc.arg(max_traces)::integer) t
 GROUP BY agent ORDER BY count(*) DESC, agent LIMIT sqlc.arg(max_rows)::integer;

-- name: PruneAgentTraceSpanContents :execrows
DELETE FROM agent_trace_span_contents WHERE (account_id, trace_id, span_id) IN (
 SELECT c.account_id, c.trace_id, c.span_id FROM agent_trace_span_contents c
  WHERE c.created_at < now()-make_interval(days=>sqlc.arg(retention_days)::integer)
  ORDER BY c.created_at LIMIT sqlc.arg(max_rows)::integer);

-- name: PruneAgentTraces :execrows
-- As PruneAgentRunEvents: a plan without a retention keeps a day.
DELETE FROM agent_traces WHERE (account_id, trace_id) IN (
 SELECT t.account_id, t.trace_id FROM agent_traces t JOIN accounts a ON a.id=t.account_id
  WHERE t.created_at < now()-interval '1 day'
    AND t.created_at < now()-make_interval(days=>greatest(1,
      coalesce((sqlc.arg(retention_days)::integer[])[array_position(sqlc.arg(plans)::text[], a.plan)], 1)))
  ORDER BY t.created_at LIMIT sqlc.arg(max_rows)::integer);

-- ADR-20261228160000: a customer's rating is a score of its run, from the
-- source 'customer', which nothing else writes.

-- name: LockCustomerRunForRating :one
SELECT (finished_at IS NOT NULL)::boolean AS finished FROM agent_runs
 WHERE id=sqlc.arg(run_id)::text::uuid AND tenant_id=sqlc.arg(tenant_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid
  AND offer_revision IS NOT NULL FOR NO KEY UPDATE;

-- name: GetCustomerRating :one
SELECT (value>=0.5)::boolean AS positive, comment, updated_at FROM agent_run_scores
 WHERE run_id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND source='customer' AND rater=sqlc.arg(tenant_id)::text;

-- name: DeleteCustomerRating :exec
DELETE FROM agent_run_scores
 WHERE run_id=sqlc.arg(run_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND source='customer' AND rater=sqlc.arg(tenant_id)::text;

-- name: SummarizeCustomerRatings :many
-- One vote for each customer that was charged for the agent: its newest
-- rating. A waived charge still counts, or waiving would remove a rating.
-- A deleted agent's name can be used again, so only the active one counts.
SELECT a.name AS agent_name, count(*)::integer AS customers, count(*) FILTER (WHERE v.value>=0.5)::integer AS positive
 FROM (SELECT DISTINCT ON (r.agent_id, r.tenant_id) r.agent_id, r.tenant_id, s.value
   FROM agent_run_scores s JOIN agent_runs r ON r.id=s.run_id JOIN agents n ON n.id=r.agent_id AND n.state='active'
   WHERE s.account_id=sqlc.arg(account_id)::text::uuid AND s.source='customer'
    AND s.updated_at>now()-make_interval(days=>sqlc.arg(window_days)::integer)
    AND (sqlc.narg(agent)::text IS NULL OR n.name=sqlc.narg(agent)::text)
   ORDER BY r.agent_id, r.tenant_id, s.updated_at DESC, r.id) v
  JOIN agents a ON a.id=v.agent_id
 WHERE EXISTS (SELECT 1 FROM agent_run_charges c WHERE c.tenant_id=v.tenant_id AND c.agent_id=v.agent_id AND c.amount_millicents>0)
 GROUP BY a.name;

-- name: ListCustomerRatings :many
SELECT r.id::text AS run_id, r.agent_version, t.id::text AS tenant_id, t.name AS tenant_name, (s.value>=0.5)::boolean AS positive, s.comment, s.updated_at
 FROM agent_run_scores s JOIN agent_runs r ON r.id=s.run_id JOIN agents a ON a.id=r.agent_id AND a.state='active' JOIN platform_tenants t ON t.id=r.tenant_id
 WHERE s.account_id=sqlc.arg(account_id)::text::uuid AND s.source='customer' AND a.name=sqlc.arg(agent)::text
 ORDER BY s.updated_at DESC, r.id DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: PutSandboxNetworkPolicy :one
-- ADR-20261230143000 §1: creates or replaces a named network policy. The
-- revision rises only when the rules change, so saving the same policy again
-- touches no session.
INSERT INTO sandbox_network_policies AS p (account_id, name, allow_rules, deny_rules, enforcement)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(name)::text, sqlc.arg(allow_rules)::text[], sqlc.arg(deny_rules)::text[], sqlc.arg(enforcement)::text)
ON CONFLICT (account_id, name) DO UPDATE SET allow_rules=EXCLUDED.allow_rules, deny_rules=EXCLUDED.deny_rules, enforcement=EXCLUDED.enforcement,
  revision=p.revision + CASE WHEN (p.allow_rules, p.deny_rules, p.enforcement) IS DISTINCT FROM (EXCLUDED.allow_rules, EXCLUDED.deny_rules, EXCLUDED.enforcement) THEN 1 ELSE 0 END,
  updated_at=now()
RETURNING p.id::text AS id;

-- name: CountOtherSandboxNetworkPolicies :one
-- The account's named network policies besides name, and whether name exists.
SELECT count(*) FILTER (WHERE name <> sqlc.arg(name)::text)::bigint AS others,
       (count(*) FILTER (WHERE name = sqlc.arg(name)::text) > 0)::boolean AS present
  FROM sandbox_network_policies WHERE account_id=sqlc.arg(account_id)::text::uuid;

-- name: ListSandboxNetworkPolicies :many
-- An account's named network policies, or the one called name. active counts
-- the sessions using one that have not ended; pending those of them that do
-- not run its current rules yet.
SELECT p.id::text AS id, p.name, p.allow_rules, p.deny_rules, p.enforcement, p.revision, p.created_at, p.updated_at,
  coalesce(u.active, 0)::bigint AS active, coalesce(u.pending, 0)::bigint AS pending
  FROM sandbox_network_policies p
  LEFT JOIN (SELECT s.network_policy_id AS policy_id, count(*) AS active,
      count(*) FILTER (WHERE s.network_policy_revision < np.revision
        OR (s.state IN ('ready','frozen','pausing') AND s.network_applied_revision < s.network_revision)) AS pending
      FROM sandbox_sessions s JOIN sandbox_network_policies np ON np.id=s.network_policy_id
     WHERE s.account_id=sqlc.arg(account_id)::text::uuid AND s.state NOT IN ('closed','failed','expired')
     GROUP BY s.network_policy_id) u ON u.policy_id=p.id
 WHERE p.account_id=sqlc.arg(account_id)::text::uuid
   AND (sqlc.narg(name)::text IS NULL OR p.name=sqlc.narg(name)::text)
 ORDER BY p.name;

-- name: GetSandboxNetworkPolicy :one
-- The rules admission and network updates compute a session's policy from.
SELECT id::text AS id, name, allow_rules, deny_rules, enforcement, revision
  FROM sandbox_network_policies WHERE account_id=sqlc.arg(account_id)::text::uuid AND name=sqlc.arg(name)::text;

-- name: SandboxNetworkPolicyExists :one
-- Admission and network updates re-read the policy under the account's lock,
-- which delete also takes, so a live session never names a deleted one.
SELECT EXISTS (SELECT 1 FROM sandbox_network_policies
  WHERE id=sqlc.arg(id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid)::boolean AS present;

-- name: DeleteSandboxNetworkPolicy :execrows
-- A policy stays while a session not yet ended uses it, or a checkpoint kept
-- of any session on it: starts from the checkpoint run under the policy.
DELETE FROM sandbox_network_policies p
 WHERE p.account_id=sqlc.arg(account_id)::text::uuid AND p.name=sqlc.arg(name)::text
   AND NOT EXISTS (SELECT 1 FROM sandbox_sessions s WHERE s.account_id=p.account_id AND s.network_policy_id=p.id
                    AND (s.state NOT IN ('closed','failed','expired')
                      OR EXISTS (SELECT 1 FROM sandbox_checkpoints k WHERE k.source_session_id=s.id AND k.deleted_at IS NULL AND k.state <> 'failed')));

-- name: SetNewSandboxPolicyRules :execrows
-- ADR-20261230143000 §3: sessions just started from another's memory take
-- their policy's current rules when those copied from the source are older.
UPDATE sandbox_sessions SET network_policy_revision=sqlc.arg(policy_revision)::bigint,
  egress_allow=sqlc.narg(egress_allow)::text[], egress_deny=sqlc.narg(egress_deny)::text[],
  egress_report_allow=sqlc.narg(egress_report_allow)::text[], egress_report_deny=sqlc.narg(egress_report_deny)::text[]
 WHERE id = ANY(sqlc.arg(session_ids)::text[]::uuid[]) AND network_policy_id=sqlc.arg(policy_id)::text::uuid
   AND network_policy_revision < sqlc.arg(policy_revision)::bigint;

-- name: ListSandboxesBehindNetworkPolicy :many
-- ADR-20261230143000 §3: sessions whose rules were computed from an older
-- revision of their policy, in id order after after_id.
SELECT s.id::text AS id, s.account_id::text AS account_id
  FROM sandbox_network_policies p
  JOIN sandbox_sessions s ON s.account_id=p.account_id AND s.network_policy_id=p.id
 WHERE s.state IN ('queued','starting','ready','frozen','pausing','paused','resuming')
   AND s.network_policy_revision < p.revision AND s.id > sqlc.arg(after_id)::text::uuid
 ORDER BY s.id LIMIT sqlc.arg(max_rows)::integer;

-- name: MarkSandboxNetworkPolicyRevision :execrows
-- A policy change that leaves a session's rules as they are: only the
-- policy revision moves, and the VM is not asked to apply anything.
UPDATE sandbox_sessions SET network_policy_revision=sqlc.arg(policy_revision)::bigint, updated_at=now()
 WHERE id=sqlc.arg(session_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid
   AND network_revision=sqlc.arg(expected_revision)::bigint AND network_policy_id=sqlc.arg(policy_id)::text::uuid;

-- name: AgentTraceScoreStats :many
-- Average scores of the traces that AgentTraceStats sums. A trace with several
-- raters of a name counts once, with their average.
SELECT agent, name, count(*)::integer AS traces, avg(value)::double precision AS average FROM (
  SELECT t.agent, s.trace_id, s.name, avg(s.value) AS value
   FROM (SELECT x.trace_id, (CASE WHEN x.agent<>'' THEN x.agent ELSE x.service END)::text AS agent FROM agent_traces x
          WHERE x.account_id=sqlc.arg(account_id)::text::uuid AND x.created_at>=sqlc.arg(since)::timestamptz
           AND (sqlc.arg(agent)::text='' OR CASE WHEN x.agent<>'' THEN x.agent ELSE x.service END=sqlc.arg(agent)::text)
          ORDER BY x.created_at DESC LIMIT sqlc.arg(max_traces)::integer) t
   JOIN agent_trace_scores s ON s.account_id=sqlc.arg(account_id)::text::uuid AND s.trace_id=t.trace_id
  GROUP BY t.agent, s.trace_id, s.name) v
 GROUP BY agent, name ORDER BY agent, name LIMIT sqlc.arg(max_rows)::integer;

-- name: LockAgentTrace :one
-- Serializes writes of a trace's scores, so their count is exact.
SELECT 1::integer AS found FROM agent_traces WHERE account_id=sqlc.arg(account_id)::text::uuid AND trace_id=sqlc.arg(trace_id)::text::uuid FOR UPDATE;

-- name: CountOtherAgentTraceScores :one
SELECT count(*)::integer AS n FROM agent_trace_scores WHERE account_id=sqlc.arg(account_id)::text::uuid AND trace_id=sqlc.arg(trace_id)::text::uuid
 AND (name,source,rater)<>(sqlc.arg(name)::text,sqlc.arg(source)::text,sqlc.arg(rater)::text);

-- name: PutAgentTraceScore :one
INSERT INTO agent_trace_scores (account_id, trace_id, name, source, rater, value, comment)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(trace_id)::text::uuid, sqlc.arg(name), sqlc.arg(source), sqlc.arg(rater), sqlc.arg(value), sqlc.arg(comment))
ON CONFLICT (account_id, trace_id, name, source, rater) DO UPDATE SET value=excluded.value, comment=excluded.comment, updated_at=now()
RETURNING name, source, rater, value, comment, created_at, updated_at;

-- name: ListAgentTraceScores :many
SELECT name, source, rater, value, comment, created_at, updated_at FROM agent_trace_scores
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND trace_id=sqlc.arg(trace_id)::text::uuid
 ORDER BY name, source, rater;

-- name: DeleteAgentTraceScore :execrows
DELETE FROM agent_trace_scores WHERE account_id=sqlc.arg(account_id)::text::uuid AND trace_id=sqlc.arg(trace_id)::text::uuid
 AND name=sqlc.arg(name)::text AND (sqlc.narg(rater)::text IS NULL OR rater=sqlc.narg(rater)::text);

-- name: NextAgentTraceToSettle :one
-- The trace that is due for the longest. It is over when no step came for
-- quiet_seconds after its root step, which an agent sends last, or none came
-- for idle_seconds.
SELECT account_id::text AS account_id, trace_id::text AS trace_id,
  (updated_at<=now()-sqlc.arg(quiet_seconds)::integer*interval '1 second' AND (root_seen OR updated_at<=now()-sqlc.arg(idle_seconds)::integer*interval '1 second'))::boolean AS over
 FROM agent_traces WHERE settle_at<=now()
 ORDER BY settle_at LIMIT 1 FOR UPDATE SKIP LOCKED;

-- name: DeferAgentTrace :exec
-- A trace that could not be settled lets the others go first.
UPDATE agent_traces SET settle_at=now()+sqlc.arg(retry_seconds)::integer*interval '1 second'
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND trace_id=sqlc.arg(trace_id)::text::uuid AND settle_at IS NOT NULL;

-- name: AgentTraceToolCalls :many
-- A trace's tool calls by start, to find loops in. One without a loop_key
-- cannot be told from another: it is distinct, and so never part of a loop.
SELECT s.tool, coalesce(nullif(c.loop_key,''), s.span_id)::text AS loop_key
 FROM agent_trace_spans s LEFT JOIN agent_trace_span_contents c ON c.account_id=s.account_id AND c.trace_id=s.trace_id AND c.span_id=s.span_id
 WHERE s.account_id=sqlc.arg(account_id)::text::uuid AND s.trace_id=sqlc.arg(trace_id)::text::uuid AND s.kind='tool' AND s.tool<>''
 ORDER BY s.started_at, s.span_id;

-- name: SettleAgentTrace :exec
-- A trace that is not over is looked at again: one that still grows after
-- quiet_seconds, one that only waits for its root step once it is idle.
UPDATE agent_traces SET settle_at=CASE WHEN sqlc.arg(over)::boolean THEN NULL
    WHEN updated_at<=now()-sqlc.arg(quiet_seconds)::integer*interval '1 second' THEN updated_at+sqlc.arg(idle_seconds)::integer*interval '1 second'
    ELSE now()+sqlc.arg(quiet_seconds)::integer*interval '1 second' END,
  loop_tool=sqlc.narg(loop_tool)::text, loop_repeats=sqlc.narg(loop_repeats)::integer, loop_calls=sqlc.narg(loop_calls)::integer,
  loop_at=CASE WHEN sqlc.narg(loop_tool)::text IS NULL THEN NULL ELSE coalesce(loop_at, now()) END
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND trace_id=sqlc.arg(trace_id)::text::uuid;

-- name: InsertAgentTraceGrading :exec
-- Queues a sample of an agent's succeeded traces, and only while the account
-- records text: without it there is nothing to grade. The trace's ID decides,
-- so a trace that settles again is not drawn again.
INSERT INTO agent_trace_gradings (account_id, trace_id, agent)
SELECT t.account_id, t.trace_id, g.agent
 FROM agent_traces t JOIN agent_trace_accounts a ON a.account_id=t.account_id AND a.record_content
  JOIN agent_trace_scoring g ON g.account_id=t.account_id AND g.agent=(CASE WHEN t.agent<>'' THEN t.agent ELSE t.service END)
 WHERE t.account_id=sqlc.arg(account_id)::text::uuid AND t.trace_id=sqlc.arg(trace_id)::text::uuid AND NOT t.failed
  AND abs(hashtext(t.trace_id::text)::bigint)%100 < (g.scoring->>'sample')::integer
  AND EXISTS (SELECT 1 FROM agent_trace_span_contents c WHERE c.account_id=t.account_id AND c.trace_id=t.trace_id)
ON CONFLICT (account_id, trace_id) DO NOTHING;

-- name: LockAgentTraceScoring :exec
SELECT pg_advisory_xact_lock(hashtextextended('agent_trace_scoring:' || sqlc.arg(account_id)::text, 0));

-- name: CountOtherAgentTraceScoring :one
SELECT count(*)::integer AS n FROM agent_trace_scoring WHERE account_id=sqlc.arg(account_id)::text::uuid AND agent<>sqlc.arg(agent)::text;

-- name: PutAgentTraceScoring :exec
INSERT INTO agent_trace_scoring (account_id, agent, integration_id, scoring)
VALUES (sqlc.arg(account_id)::text::uuid, sqlc.arg(agent), sqlc.arg(integration_id)::text::uuid, sqlc.arg(scoring)::jsonb)
ON CONFLICT (account_id, agent) DO UPDATE SET integration_id=excluded.integration_id, scoring=excluded.scoring, updated_at=now(),
  rubric_at=CASE WHEN agent_trace_scoring.scoring->'model'=excluded.scoring->'model' AND agent_trace_scoring.scoring->'criteria'=excluded.scoring->'criteria'
    THEN agent_trace_scoring.rubric_at ELSE now() END;

-- name: DeleteAgentTraceScoring :execrows
DELETE FROM agent_trace_scoring WHERE account_id=sqlc.arg(account_id)::text::uuid AND agent=sqlc.arg(agent)::text;

-- name: DropAgentTraceGradings :exec
-- A grading that is running finds no row to end, so it keeps no grades.
DELETE FROM agent_trace_gradings WHERE account_id=sqlc.arg(account_id)::text::uuid AND agent=sqlc.arg(agent)::text AND state='pending';

-- name: ListAgentTraceScoring :many
SELECT g.agent, g.integration_id::text AS integration_id, coalesce(i.name,'')::text AS integration, g.scoring, g.updated_at, g.rubric_at,
  coalesce((SELECT sum(d.spent_millicents) FROM agent_trace_scoring_days d WHERE d.account_id=g.account_id AND d.agent=g.agent
    AND d.day>=date_trunc('month', now() AT TIME ZONE 'utc')::date),0)::bigint AS spent_millicents
 FROM agent_trace_scoring g LEFT JOIN outbound_integrations i ON i.id=g.integration_id AND i.account_id=g.account_id
 WHERE g.account_id=sqlc.arg(account_id)::text::uuid ORDER BY g.agent;

-- name: AgentTraceGradingOutcomes :many
SELECT agent, state, coalesce(reason,'')::text AS reason, count(*)::integer AS traces, max(created_at)::timestamptz AS last_at FROM agent_trace_gradings
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND created_at>=sqlc.arg(since)::timestamptz
 GROUP BY agent, state, reason ORDER BY agent, count(*) DESC, state, reason;

-- name: AgentGradedToday :one
-- Hosted runs and outside traces share the plan's limit of a day.
SELECT (coalesce((SELECT sum(d.graded) FROM agent_scoring_days d WHERE d.account_id=sqlc.arg(account_id)::text::uuid AND d.day=(now() AT TIME ZONE 'utc')::date),0)
  + coalesce((SELECT sum(t.graded) FROM agent_trace_scoring_days t WHERE t.account_id=sqlc.arg(account_id)::text::uuid AND t.day=(now() AT TIME ZONE 'utc')::date),0))::integer AS graded;

-- name: SetSearchTimeout :exec
-- Bounds the statements of this transaction.
SELECT set_config('statement_timeout', sqlc.arg(timeout)::text, true);

-- name: AgentStatsByDay :many
-- The runs that AgentStatsByVersion counts, by the UTC day they finished
-- (ADR-20261222121500 amendment 9).
SELECT (r.finished_at AT TIME ZONE 'UTC')::date AS day, count(*)::integer AS runs,
  (count(*) FILTER (WHERE r.state='succeeded'))::integer AS succeeded,
  (count(*) FILTER (WHERE r.state IN ('timed_out','out_of_memory')
     OR r.state='failed' AND (r.exit_code IS NOT NULL AND coalesce(r.outcome_code,'')=ANY(sqlc.arg(judging_outcomes)::text[])
      OR EXISTS (SELECT 1 FROM agent_run_fanout_members m JOIN agent_runs c ON c.id=m.run_id
       WHERE m.fanout_run_id=r.id AND NOT EXISTS (SELECT 1 FROM agent_run_fanouts f WHERE f.run_id=r.id AND f.winner_run_id IS NOT NULL)
        AND m.role='candidate' AND c.state IN ('succeeded','failed','timed_out','out_of_memory')
        AND (c.state<>'failed' OR c.exit_code IS NOT NULL AND coalesce(c.outcome_code,'')=ANY(sqlc.arg(judging_outcomes)::text[]))))))::integer AS failed,
  (count(*) FILTER (WHERE EXISTS (SELECT 1 FROM agent_run_loops l WHERE l.run_id IN (SELECT r.id UNION ALL SELECT m.run_id FROM agent_run_fanout_members m WHERE m.fanout_run_id=r.id))))::integer AS looped,
  coalesce(sum(s.spent_millicents),0)::bigint AS spent_millicents, coalesce(sum(s.calls),0)::bigint AS model_calls,
  coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM r.finished_at-r.started_at)*1000),0)::bigint AS p50_ms,
  coalesce(percentile_cont(0.95) WITHIN GROUP (ORDER BY extract(epoch FROM r.finished_at-r.started_at)*1000),0)::bigint AS p95_ms
 FROM (SELECT id,agent_version,state,exit_code,outcome_code,started_at,finished_at FROM agent_runs v
  WHERE account_id=sqlc.arg(account_id)::text::uuid AND agent_id=sqlc.arg(agent_id)::text::uuid AND finished_at>=sqlc.arg(since)::timestamptz
   AND NOT EXISTS (SELECT 1 FROM agent_run_fanout_members m WHERE m.run_id=v.id)
  ORDER BY finished_at DESC LIMIT sqlc.arg(max_runs)::integer) r
 CROSS JOIN LATERAL (SELECT sum(a.spent_millicents) AS spent_millicents, sum(a.calls) AS calls FROM agent_run_ai_spend a WHERE a.run_id IN (SELECT r.id UNION ALL SELECT m.run_id FROM agent_run_fanout_members m WHERE m.fanout_run_id=r.id)) s
 GROUP BY 1 ORDER BY 1;

-- name: AgentStatsScoresByDay :many
SELECT t.day, t.name, count(*)::integer AS runs, avg(t.value)::double precision AS average
 FROM (SELECT (r.finished_at AT TIME ZONE 'UTC')::date AS day, s.name, r.id, avg(s.value) AS value
        FROM (SELECT id,finished_at FROM agent_runs v
               WHERE account_id=sqlc.arg(account_id)::text::uuid AND agent_id=sqlc.arg(agent_id)::text::uuid AND finished_at>=sqlc.arg(since)::timestamptz
                AND NOT EXISTS (SELECT 1 FROM agent_run_fanout_members m WHERE m.run_id=v.id)
               ORDER BY finished_at DESC LIMIT sqlc.arg(max_runs)::integer) r
        JOIN agent_run_scores s ON s.run_id=r.id
       GROUP BY r.finished_at, s.name, r.id) t
 GROUP BY t.day, t.name ORDER BY t.day, count(*) DESC, t.name;

-- name: AgentTraceStatsByDay :many
-- One outside agent's traces by the UTC day they were first seen.
SELECT (created_at AT TIME ZONE 'UTC')::date AS day, count(*)::integer AS traces, (count(*) FILTER (WHERE failed))::integer AS failed,
  (count(*) FILTER (WHERE loop_tool IS NOT NULL))::integer AS loops, sum(cost_micros)::bigint AS cost_micros, sum(model_calls)::bigint AS model_calls,
  coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM ended_at-started_at)*1000), 0)::bigint AS p50_ms,
  coalesce(percentile_cont(0.95) WITHIN GROUP (ORDER BY extract(epoch FROM ended_at-started_at)*1000), 0)::bigint AS p95_ms
 FROM (SELECT created_at, failed, loop_tool, cost_micros, model_calls, started_at, ended_at FROM agent_traces x
        WHERE account_id=sqlc.arg(account_id)::text::uuid AND created_at>=sqlc.arg(since)::timestamptz
          AND CASE WHEN x.agent<>'' THEN x.agent ELSE x.service END=sqlc.arg(agent)::text
        ORDER BY created_at DESC LIMIT sqlc.arg(max_traces)::integer) t
 GROUP BY 1 ORDER BY 1;

-- name: AgentTraceScoresByDay :many
SELECT day, name, count(*)::integer AS traces, avg(value)::double precision AS average FROM (
  SELECT (t.created_at AT TIME ZONE 'UTC')::date AS day, s.name, s.trace_id, avg(s.value) AS value
   FROM (SELECT x.trace_id, x.created_at FROM agent_traces x
          WHERE x.account_id=sqlc.arg(account_id)::text::uuid AND x.created_at>=sqlc.arg(since)::timestamptz
            AND CASE WHEN x.agent<>'' THEN x.agent ELSE x.service END=sqlc.arg(agent)::text
          ORDER BY x.created_at DESC LIMIT sqlc.arg(max_traces)::integer) t
   JOIN agent_trace_scores s ON s.account_id=sqlc.arg(account_id)::text::uuid AND s.trace_id=t.trace_id
  GROUP BY t.created_at, s.name, s.trace_id) v
 GROUP BY day, name ORDER BY day, count(*) DESC, name;

-- name: GetGradingIntegration :many
-- The account's enabled AI integration with this ID or name.
SELECT id::text AS id FROM outbound_integrations
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND enabled AND owner_kind='customer' AND coalesce(ai_provider,'')<>''
   AND (id::text=lower(sqlc.arg(name_or_id)::text) OR name=sqlc.arg(name_or_id)::text) LIMIT 2;

-- name: AgentGradeAgreement :many
-- How near the model's grades are to what people gave the same runs under the
-- same name (ADR-20261222121500 amendment 10). Only the grades of the model
-- and criteria of rubric_version count. The pairs furthest apart come with
-- their criterion's totals.
WITH graded AS (
  SELECT g.run_id FROM agent_run_gradings g
    JOIN agent_versions v ON v.agent_id=g.agent_id AND v.version=g.rubric_version
    JOIN agent_versions n ON n.agent_id=g.agent_id AND n.version=sqlc.arg(rubric_version)::integer
   WHERE g.account_id=sqlc.arg(account_id)::text::uuid AND g.agent_id=sqlc.arg(agent_id)::text::uuid AND g.state='done' AND g.created_at>=sqlc.arg(since)::timestamptz
     AND v.scoring->'model'=n.scoring->'model' AND v.scoring->'criteria'=n.scoring->'criteria'
   ORDER BY g.created_at DESC LIMIT sqlc.arg(max_runs)::integer
), pairs AS (
  SELECT s.run_id, s.name, avg(s.value) FILTER (WHERE s.source='auto') AS model, avg(s.value) FILTER (WHERE s.source<>'auto') AS people
    FROM agent_run_scores s JOIN graded g ON g.run_id=s.run_id
   GROUP BY s.run_id, s.name HAVING bool_or(s.source='auto') AND bool_or(s.source<>'auto')
), ranked AS (
  SELECT run_id, name, model, people, row_number() OVER (PARTITION BY name ORDER BY abs(model-people) DESC, run_id) AS place,
    count(*) OVER w AS both_count, count(*) FILTER (WHERE abs(model-people)<=sqlc.arg(near)::double precision+1e-9) OVER w AS near_count,
    avg(model) OVER w AS model_average, avg(people) OVER w AS people_average, avg(abs(model-people)) OVER w AS difference
    FROM pairs WINDOW w AS (PARTITION BY name)
)
SELECT name, both_count::integer AS both_count, near_count::integer AS near_count, model_average::double precision AS model_average,
  people_average::double precision AS people_average, difference::double precision AS difference,
  run_id::text AS id, model::double precision AS model, people::double precision AS people
 FROM ranked WHERE place<=sqlc.arg(max_furthest)::integer ORDER BY name, place;

-- name: AgentGradesUnchecked :many
-- The latest graded runs that nobody scored on what the model graded.
SELECT g.run_id::text AS id FROM agent_run_gradings g
 WHERE g.account_id=sqlc.arg(account_id)::text::uuid AND g.agent_id=sqlc.arg(agent_id)::text::uuid AND g.state='done' AND g.created_at>=sqlc.arg(since)::timestamptz
   AND NOT EXISTS (SELECT 1 FROM agent_run_scores m JOIN agent_run_scores p ON p.run_id=m.run_id AND p.name=m.name AND p.source<>'auto'
     WHERE m.run_id=g.run_id AND m.source='auto')
 ORDER BY g.created_at DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: AgentTraceGradeAgreement :many
-- AgentGradeAgreement for the traces of an outside agent, whose criteria are
-- those of today since rubric_at.
WITH graded AS (
  SELECT g.trace_id FROM agent_trace_gradings g
   WHERE g.account_id=sqlc.arg(account_id)::text::uuid AND g.agent=sqlc.arg(agent)::text AND g.state='done'
     AND g.claimed_at>=sqlc.arg(rubric_at)::timestamptz AND g.created_at>=sqlc.arg(since)::timestamptz
   ORDER BY g.created_at DESC LIMIT sqlc.arg(max_traces)::integer
), pairs AS (
  SELECT s.trace_id, s.name, avg(s.value) FILTER (WHERE s.source='auto') AS model, avg(s.value) FILTER (WHERE s.source<>'auto') AS people
    FROM agent_trace_scores s JOIN graded g ON g.trace_id=s.trace_id
   WHERE s.account_id=sqlc.arg(account_id)::text::uuid
   GROUP BY s.trace_id, s.name HAVING bool_or(s.source='auto') AND bool_or(s.source<>'auto')
), ranked AS (
  SELECT trace_id, name, model, people, row_number() OVER (PARTITION BY name ORDER BY abs(model-people) DESC, trace_id) AS place,
    count(*) OVER w AS both_count, count(*) FILTER (WHERE abs(model-people)<=sqlc.arg(near)::double precision+1e-9) OVER w AS near_count,
    avg(model) OVER w AS model_average, avg(people) OVER w AS people_average, avg(abs(model-people)) OVER w AS difference
    FROM pairs WINDOW w AS (PARTITION BY name)
)
SELECT name, both_count::integer AS both_count, near_count::integer AS near_count, model_average::double precision AS model_average,
  people_average::double precision AS people_average, difference::double precision AS difference,
  replace(trace_id::text,'-','')::text AS id, model::double precision AS model, people::double precision AS people
 FROM ranked WHERE place<=sqlc.arg(max_furthest)::integer ORDER BY name, place;

-- name: AgentTraceGradesUnchecked :many
SELECT replace(g.trace_id::text,'-','')::text AS id FROM agent_trace_gradings g
 WHERE g.account_id=sqlc.arg(account_id)::text::uuid AND g.agent=sqlc.arg(agent)::text AND g.state='done' AND g.created_at>=sqlc.arg(since)::timestamptz
   AND NOT EXISTS (SELECT 1 FROM agent_trace_scores m JOIN agent_trace_scores p ON p.account_id=m.account_id AND p.trace_id=m.trace_id AND p.name=m.name AND p.source<>'auto'
     WHERE m.account_id=g.account_id AND m.trace_id=g.trace_id AND m.source='auto')
 ORDER BY g.created_at DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: AgentTestSuggestions :many
-- Runs that went badly and could each be a test case (ADR-20261223120000
-- §13): one that failed by its own doing, got a low score or kept
-- repeating itself. Runs that started from the same inputs are one. Those a
-- test case cannot start, because they had more than inputs and a checkout,
-- are one row that only counts them. Inputs that a test already ran with are
-- left out.
WITH latest AS (
  SELECT v.* FROM agent_runs v
   WHERE v.account_id=sqlc.arg(account_id)::text::uuid AND v.agent_id=sqlc.arg(agent_id)::text::uuid AND v.finished_at>=sqlc.arg(since)::timestamptz
     AND v.trigger NOT IN ('dev','test') AND NOT EXISTS (SELECT 1 FROM agent_run_fanout_members m WHERE m.run_id=v.id)
   ORDER BY v.finished_at DESC LIMIT sqlc.arg(max_runs)::integer
), judged AS (
  SELECT r.id, r.agent_version, r.state, coalesce(r.outcome_code,'')::text AS outcome_code, r.finished_at, r.inputs,
    (r.state IN ('timed_out','out_of_memory') OR r.state='failed' AND r.exit_code IS NOT NULL AND coalesce(r.outcome_code,'')=ANY(sqlc.arg(judging_outcomes)::text[])) AS failed,
    l.tool AS loop_tool, low.name AS score_name, low.value AS score_value,
    (coalesce(r.prompt,'')='' AND (r.github_number IS NULL OR coalesce(lower(r.checkout_repository)=lower(r.github_repository), false))
      AND NOT EXISTS (SELECT 1 FROM agent_run_continuations c WHERE c.run_id=r.id)
      AND NOT EXISTS (SELECT 1 FROM agent_run_contexts c WHERE c.run_id=r.id)
      AND NOT EXISTS (SELECT 1 FROM agent_run_issues i WHERE i.run_id=r.id)
      AND NOT EXISTS (SELECT 1 FROM agent_conversation_messages c WHERE c.run_id=r.id)) AS testable,
    md5(r.inputs::text||'|'||lower(coalesce(r.checkout_repository,''))||'|'||coalesce(r.github_number,0)::text) AS same
   FROM latest r
   LEFT JOIN LATERAL (SELECT o.tool FROM agent_run_loops o WHERE o.run_id=r.id ORDER BY o.repeats DESC, o.tool LIMIT 1) l ON true
   LEFT JOIN LATERAL (SELECT s.name, avg(s.value) AS value FROM agent_run_scores s WHERE s.run_id=r.id GROUP BY s.name
     HAVING avg(s.value)<sqlc.arg(score_below)::double precision ORDER BY avg(s.value), s.name LIMIT 1) low ON true
), tested AS (
  SELECT DISTINCT md5(t.inputs::text||'|'||lower(coalesce(t.checkout_repository,''))||'|'||coalesce(t.github_number,0)::text) AS same
   FROM (SELECT v.inputs, v.checkout_repository, v.github_number FROM agent_runs v
          WHERE v.account_id=sqlc.arg(account_id)::text::uuid AND v.agent_id=sqlc.arg(agent_id)::text::uuid AND v.trigger='test'
          ORDER BY v.queued_at DESC LIMIT sqlc.arg(max_runs)::integer) t
), ranked AS (
  SELECT j.*, count(*) OVER w AS similar_runs, row_number() OVER (PARTITION BY CASE WHEN j.testable THEN j.same ELSE '' END ORDER BY j.finished_at DESC, j.id) AS place
   FROM judged j
  WHERE (j.failed OR j.loop_tool IS NOT NULL OR j.score_name IS NOT NULL) AND NOT (j.testable AND EXISTS (SELECT 1 FROM tested t WHERE t.same=j.same))
  WINDOW w AS (PARTITION BY CASE WHEN j.testable THEN j.same ELSE '' END)
)
SELECT id::text AS id, agent_version, state, outcome_code, finished_at, failed::boolean AS failed, coalesce(loop_tool,'')::text AS loop_tool,
  coalesce(score_name,'')::text AS score_name, coalesce(score_value,0)::double precision AS score_value, testable::boolean AS testable,
  similar_runs::integer AS similar_runs, left(inputs::text, sqlc.arg(preview_chars)::integer)::text AS inputs_preview
 FROM ranked WHERE place=1 ORDER BY testable, similar_runs DESC, finished_at DESC, id LIMIT sqlc.arg(max_rows)::integer;
