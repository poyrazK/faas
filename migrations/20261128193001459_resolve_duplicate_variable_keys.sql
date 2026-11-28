-- filename: 20261128193001459_resolve_duplicate_variable_keys.sql
--
-- ADR-20261128195037 §1.3: a key holds one kind per scope. Before this rule
-- the same key could be both a plain variable (app_envs) and a sealed secret
-- (app_secrets), and the sealed value silently won at runtime. Keep the
-- sealed row, which is the value instances already receive, and delete the
-- shadowed plain one. Runtime environments do not change, and the previous
-- release behaves the same against the result.
--
-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
-- +goose StatementBegin
DO $resolve$
DECLARE
  batch tid[];
BEGIN
  LOOP
    PERFORM set_config('lock_timeout', '5s', true);
    SELECT array_agg(d.ctid) INTO batch
      FROM (SELECT e.ctid
              FROM app_envs e
             WHERE EXISTS (SELECT 1 FROM app_secrets s
                            WHERE s.app_id = e.app_id AND s.scope = e.scope AND s.key = e.key)
             LIMIT 1000) d;
    EXIT WHEN batch IS NULL;
    DELETE FROM app_envs WHERE ctid = ANY (batch);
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
