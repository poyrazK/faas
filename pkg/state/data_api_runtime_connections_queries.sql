-- name: RecordDataAPIRuntimeConnections :execrows
WITH target AS (
 SELECT b.id AS binding_id,b.account_id,b.database_id,i.id AS instance_id,i.deployment_id,i.node_id,i.wake_id,
  d.backend_fingerprint,d.data_resource_id,b.provider_identity_id
 FROM managed_postgres_bindings b
 JOIN managed_postgres_databases d ON d.id=b.database_id AND d.account_id=b.account_id
 JOIN apps a ON a.id=b.app_id AND a.account_id=b.account_id
 JOIN accounts acct ON acct.id=a.account_id
 JOIN instances i ON i.app_id=a.id AND i.id=sqlc.arg(instance_id)::text::uuid
 JOIN deployments dep ON dep.id=i.deployment_id AND dep.app_id=a.id
 JOIN compute_nodes n ON n.id=i.node_id
 WHERE b.id=sqlc.arg(binding_id)::text::uuid AND b.account_id=sqlc.arg(account_id)::text::uuid
  AND b.app_id=sqlc.arg(app_id)::text::uuid AND b.access='data_api' AND b.state='ready'
  AND b.environment_key='DATABASE_URL' AND b.scope=coalesce(nullif(dep.scope,''),'default')
  AND b.credential_generation=sqlc.arg(credential_generation)::bigint AND b.provider_identity_id=sqlc.arg(role)::text
  AND d.data_resource_id<>'' AND d.state='ready' AND d.desired_generation=d.observed_generation AND d.desired_generation=sqlc.arg(database_generation)::bigint
  AND encode(sha256(convert_to(d.backend_fingerprint || ':' || d.data_resource_id,'UTF8')),'hex')=sqlc.arg(database_identity)::text
  AND d.clone_resource_role='target' AND d.environment_clone_operation_id IS NULL
  AND NOT EXISTS(SELECT 1 FROM project_environment_clone_postgres_copy_targets c WHERE c.target_database_id=d.id AND c.state<>'retired')
  AND acct.status='active' AND a.status<>'deleted'
  AND i.state='running' AND i.kind='wake' AND i.mode='normal'
  AND i.started_at IS NOT NULL AND i.started_at<=sqlc.arg(observed_at)::timestamptz
  AND n.last_heartbeat_at<=sqlc.arg(now)::timestamptz
  AND n.last_heartbeat_at>sqlc.arg(now)::timestamptz-make_interval(secs=>sqlc.arg(heartbeat_seconds)::integer)
 FOR SHARE OF b,d,a,acct,i,dep,n
)
INSERT INTO data_api_runtime_connection_observations AS o
 (binding_id,instance_id,account_id,database_id,deployment_id,node_id,wake_id,backend_fingerprint,data_resource_id,
  database_generation,credential_generation,provider_identity_id,state,runtime_model,engine_connections,refresh_connections,observed_at,expires_at)
SELECT binding_id,instance_id,account_id,database_id,deployment_id,node_id,wake_id,backend_fingerprint,data_resource_id,
 sqlc.arg(database_generation),sqlc.arg(credential_generation),provider_identity_id,sqlc.arg(state)::text,
 sqlc.arg(runtime_model)::text,sqlc.arg(engine_connections)::integer,sqlc.arg(refresh_connections)::integer,
 sqlc.arg(observed_at),sqlc.arg(expires_at)::timestamptz FROM target
ON CONFLICT(binding_id,instance_id) DO UPDATE SET
 account_id=excluded.account_id,database_id=excluded.database_id,deployment_id=excluded.deployment_id,node_id=excluded.node_id,
 wake_id=excluded.wake_id,backend_fingerprint=excluded.backend_fingerprint,data_resource_id=excluded.data_resource_id,
 database_generation=excluded.database_generation,credential_generation=excluded.credential_generation,provider_identity_id=excluded.provider_identity_id,
 state=excluded.state,runtime_model=excluded.runtime_model,engine_connections=excluded.engine_connections,refresh_connections=excluded.refresh_connections,
 observed_at=excluded.observed_at,expires_at=excluded.expires_at
WHERE o.observed_at<excluded.observed_at;

-- name: ReadDataAPIPoolEvidence :one
WITH target AS (
 SELECT b.id,b.account_id,b.app_id,b.scope,b.database_id,b.credential_generation,b.provider_identity_id,
  d.backend_fingerprint,d.data_resource_id,d.observed_generation,
  (b.state='ready' AND b.rotation_previous_generation IS NULL AND d.state='ready'
   AND d.desired_generation=d.observed_generation AND NOT EXISTS (
    SELECT 1 FROM managed_postgres_bindings other
    WHERE other.app_id=b.app_id AND other.account_id=b.account_id AND other.scope=b.scope
     AND other.database_id=b.database_id AND other.id<>b.id AND other.state<>'deleted'
     AND other.access NOT IN ('session','migration')
   )) AS binding_ready
 FROM managed_postgres_bindings b
 JOIN managed_postgres_databases d ON d.id=b.database_id AND d.account_id=b.account_id
 JOIN apps a ON a.id=b.app_id AND a.account_id=b.account_id
 WHERE b.id=sqlc.arg(binding_id)::text::uuid AND b.account_id=sqlc.arg(account_id)::text::uuid
  AND b.app_id=sqlc.arg(app_id)::text::uuid AND b.scope=sqlc.arg(scope)::text
  AND a.status<>'deleted' AND b.access='data_api' AND b.state<>'deleted' AND b.environment_key='DATABASE_URL'
  AND d.clone_resource_role='target' AND d.environment_clone_operation_id IS NULL
  AND NOT EXISTS(SELECT 1 FROM project_environment_clone_postgres_copy_targets c WHERE c.target_database_id=d.id AND c.state<>'retired')
  AND ((b.scope='default' AND sqlc.arg(environment_id)::text='') OR EXISTS (
   SELECT 1 FROM project_environments e WHERE e.project_id=a.project_id AND e.slug=b.scope AND e.id::text=sqlc.arg(environment_id)::text))
), serving AS (
 SELECT dep.id FROM target t JOIN deployments dep ON dep.app_id=t.app_id AND coalesce(nullif(dep.scope,''),'default')=t.scope
 WHERE dep.status='live' AND dep.traffic_percent>0 LIMIT 2
), config AS (
 SELECT greatest(
  (SELECT max(r.created_at) FROM app_config_revisions r WHERE r.account_id=t.account_id AND r.app_id=t.app_id
   AND r.scope IN ('default',t.scope) AND (r.config_key='DATA_API_POOL' OR (r.config_key='' AND r.source<>'baseline'))),
  (SELECT max(s.updated_at) FROM app_secrets s WHERE s.account_id=t.account_id AND s.app_id=t.app_id AND s.scope IN ('default',t.scope) AND s.key='DATA_API_POOL'),
  (SELECT max(e.updated_at) FROM app_envs e WHERE e.account_id=t.account_id AND e.app_id=t.app_id AND e.scope IN ('default',t.scope) AND e.key='DATA_API_POOL')
 ) AS changed_at,
 EXISTS(SELECT 1 FROM app_environment_secret_refs r WHERE r.account_id=t.account_id AND r.app_id=t.app_id
  AND r.scope IN ('default',t.scope) AND r.key='DATA_API_POOL') AS uses_secret_ref
 FROM target t
), replicas AS (
 SELECT i.started_at,o.observed_at,o.expires_at,o.engine_connections+o.refresh_connections AS pool_max,
  n.last_heartbeat_at+make_interval(secs=>sqlc.arg(heartbeat_seconds)::integer) AS node_expires_at
 FROM target t JOIN instances i ON i.app_id=t.app_id
 JOIN deployments dep ON dep.id=i.deployment_id AND dep.app_id=t.app_id AND coalesce(nullif(dep.scope,''),'default')=t.scope
 LEFT JOIN compute_nodes n ON n.id=i.node_id
 LEFT JOIN data_api_runtime_connection_observations o ON o.binding_id=t.id AND o.instance_id=i.id
  AND o.account_id=t.account_id AND o.database_id=t.database_id AND o.deployment_id=i.deployment_id
  AND o.node_id=i.node_id AND o.wake_id=i.wake_id AND o.database_generation=t.observed_generation
  AND o.backend_fingerprint=t.backend_fingerprint AND o.data_resource_id=t.data_resource_id
  AND o.credential_generation=t.credential_generation AND o.provider_identity_id=t.provider_identity_id
  AND i.state='running' AND i.deployment_id=(SELECT id FROM serving LIMIT 1)
  AND o.state='observed' AND o.runtime_model='postgrest-14.3-pools-v1'
  AND o.observed_at>=i.started_at AND o.observed_at<=statement_timestamp() AND o.expires_at>statement_timestamp()
  AND n.last_heartbeat_at<=statement_timestamp()
  AND n.last_heartbeat_at>statement_timestamp()-make_interval(secs=>sqlc.arg(heartbeat_seconds)::integer)
 WHERE i.kind='wake' AND i.mode='normal' AND i.state NOT IN ('stopped','failed')
)
SELECT t.database_id::text AS database_id,t.binding_ready,
 (SELECT count(*) FROM serving) AS serving_count,
 coalesce((SELECT id::text FROM serving LIMIT 1),'')::text AS deployment_id,
 (c.uses_secret_ref OR EXISTS(SELECT 1 FROM replicas r WHERE r.started_at<=c.changed_at)) AS config_unverified,
 (SELECT count(*) FROM replicas) AS replicas,
 (SELECT count(pool_max) FROM replicas) AS observed_replicas,
 coalesce((SELECT min(pool_max) FROM replicas),0)::integer AS min_pool,
 coalesce((SELECT max(pool_max) FROM replicas),0)::integer AS max_pool,
 (SELECT min(observed_at) FROM replicas)::timestamptz AS observed_at,
 (SELECT min(least(expires_at,node_expires_at)) FILTER(WHERE pool_max IS NOT NULL) FROM replicas)::timestamptz AS expires_at
FROM target t CROSS JOIN config c;
