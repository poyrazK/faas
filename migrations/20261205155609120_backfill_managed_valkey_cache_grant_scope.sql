-- filename: 20261205155609120_backfill_managed_valkey_cache_grant_scope.sql
-- migration-compat: expand
-- Gives existing cache bindings the environment they were made for
-- (ADR-20261116192126 amendment 5). 20261205155609100 gave every binding the
-- default (production) scope, but a Compose import into another environment
-- granted its cache and wrote the variable in that environment's scope; with
-- the default scope the service proxy would refuse that environment its own
-- cache (code review 2026-12-05). A binding whose variable exists only in one
-- non-default scope, and not in the default scope, takes that scope. Bindings
-- are few (at most a plan's caches times its apps per account), so one batch
-- covers them.

-- +goose Up
SET LOCAL lock_timeout = '5s';
WITH vars AS (
  SELECT app_id, key, scope FROM app_secrets
  UNION
  SELECT app_id, key, scope FROM app_envs
), batch AS (
  SELECT g.cache_app_id, g.app_id, min(v.scope) AS scope
    FROM (SELECT cache_app_id, app_id, env_key FROM managed_valkey_cache_grants
           WHERE scope = 'default' AND env_key <> '' LIMIT 10000) g
    JOIN vars v ON v.app_id = g.app_id AND v.key = g.env_key
   GROUP BY g.cache_app_id, g.app_id
  HAVING count(DISTINCT v.scope) = 1 AND min(v.scope) <> 'default'
)
UPDATE managed_valkey_cache_grants AS t
   SET scope = batch.scope
  FROM batch
 WHERE t.cache_app_id = batch.cache_app_id AND t.app_id = batch.app_id;

-- +goose Down
SELECT 1;
