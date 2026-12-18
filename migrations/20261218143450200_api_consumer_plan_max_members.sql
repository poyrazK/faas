-- filename: 20261218143450200_api_consumer_plan_max_members.sql
-- migration-compat: expand
-- ADR-20261209184216 §2: the seats a consumer plan allows. 1 is today's
-- single-user consumer; api.ConsumerTeamMembersMax (100) is the ceiling.
-- The CHECK is validated by 20261218143450300.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE api_consumer_plans ADD COLUMN IF NOT EXISTS max_members integer NOT NULL DEFAULT 1;
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='api_consumer_plans'::regclass
        AND conname='api_consumer_plans_max_members_chk') THEN
        ALTER TABLE api_consumer_plans ADD CONSTRAINT api_consumer_plans_max_members_chk
            CHECK (max_members BETWEEN 1 AND 100) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE api_consumer_plans DROP CONSTRAINT IF EXISTS api_consumer_plans_max_members_chk;
ALTER TABLE api_consumer_plans DROP COLUMN IF EXISTS max_members;
