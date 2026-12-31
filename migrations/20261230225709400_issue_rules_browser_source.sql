-- filename: 20261230225709400_issue_rules_browser_source.sql
-- migration-compat: expand
-- +goose NO TRANSACTION
-- ADR-20261230093736: ownership and split rules can match browser errors. Each
-- wider CHECK is added NOT VALID under a new name and validated before the old
-- one goes. Every step commits on its own and is guarded, so a rerun converges.

-- +goose Up
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'app_issue_ownership_rules'::regclass AND conname = 'app_issue_ownership_rules_source_kind_v2_check') THEN
  ALTER TABLE app_issue_ownership_rules ADD CONSTRAINT app_issue_ownership_rules_source_kind_v2_check CHECK (source_kind IS NULL OR source_kind IN ('exception','http','runtime','worker','browser')) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE app_issue_ownership_rules VALIDATE CONSTRAINT app_issue_ownership_rules_source_kind_v2_check;
ALTER TABLE app_issue_ownership_rules DROP CONSTRAINT IF EXISTS app_issue_ownership_rules_source_kind_check;
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'issue_split_rules'::regclass AND conname = 'issue_split_rules_source_kind_v2_check') THEN
  ALTER TABLE issue_split_rules ADD CONSTRAINT issue_split_rules_source_kind_v2_check CHECK (source_kind IN ('','exception','http','runtime','worker','browser')) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE issue_split_rules VALIDATE CONSTRAINT issue_split_rules_source_kind_v2_check;
ALTER TABLE issue_split_rules DROP CONSTRAINT IF EXISTS issue_split_rules_source_kind_check;
RESET lock_timeout;

-- +goose Down
-- The wider CHECKs stay: rules that use them may exist.
SELECT 1;
