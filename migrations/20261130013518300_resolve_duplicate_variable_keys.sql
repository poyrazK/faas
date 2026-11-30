-- filename: 20261130013518300_resolve_duplicate_variable_keys.sql
--
-- ADR-20261128195037 §1.3: a key holds one kind per scope. Before this rule
-- the same key could be both a plain variable (app_envs) and a sealed secret
-- (app_secrets), and the sealed value silently won at runtime. Keep the
-- sealed row, which is the value instances already receive, and delete the
-- shadowed plain one. Runtime environments do not change, and the previous
-- release behaves the same against the result. Each changed scope gets a
-- config revision without the deleted keys, so the latest revision matches
-- the live configuration and guarded writes (expected_revision) keep working.
--
-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
-- +goose StatementBegin
DO $resolve$
DECLARE
  target record;
BEGIN
  LOOP
    PERFORM set_config('lock_timeout', '5s', true);
    SELECT e.app_id, e.scope, array_agg(e.key) AS keys INTO target
      FROM app_envs e
     WHERE EXISTS (SELECT 1 FROM app_secrets s
                    WHERE s.app_id = e.app_id AND s.scope = e.scope AND s.key = e.key)
     GROUP BY e.app_id, e.scope
     LIMIT 1;
    IF NOT FOUND THEN
      EXIT;
    END IF;
    -- A scope holds far fewer keys than one batch; any left over are
    -- picked up by the next pass of the loop.
    DELETE FROM app_envs
     WHERE ctid IN (SELECT e.ctid FROM app_envs e
                     WHERE e.app_id = target.app_id AND e.scope = target.scope AND e.key = ANY (target.keys)
                     LIMIT 1000);
    INSERT INTO app_config_revisions (id, account_id, app_id, scope, revision, source, config_key, actor, variables, secrets)
    SELECT gen_random_uuid(), r.account_id, r.app_id, r.scope, r.revision + 1, 'env.batch', '',
           'migration:one-kind-per-key', r.variables - target.keys, r.secrets
      FROM app_config_revisions r
     WHERE r.app_id = target.app_id AND r.scope = target.scope
     ORDER BY r.revision DESC
     LIMIT 1
    ON CONFLICT (app_id, scope, revision) DO NOTHING;
    COMMIT;
  END LOOP;
END
$resolve$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- The deleted plain values were never delivered (the sealed value won), and
-- they are not recoverable here; nothing to undo.
SELECT 1;
-- +goose StatementEnd
