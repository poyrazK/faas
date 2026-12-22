-- filename: 20261222073732170_agent_a2a_tasks.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 5a: an inbound A2A task is a handoff offered by
-- an API consumer of the receiving app, under the app's live listing. The
-- caller is either a Gregale account (a2a_caller_account; its consumer is
-- 'gregale-account:<id>') or the app's own consumer key. The record is the
-- receiving account's: account_id is the receiver, the sender columns name
-- the receiving app and its handoffs endpoint (they reference apps and
-- endpoints), with sender_thread 'a2a' and sender_call '<consumer>:<A2A
-- messageId>', so a retried SendMessage is the same task through the
-- existing unique key. agent_handoffs_check1 (sender app <> recipient app;
-- agent_handoffs_check is the expiry window)
-- is replaced by agent_handoffs_distinct_apps_check, which exempts A2A
-- tasks. 20261222073732180 validates both checks, drops the old one and
-- builds the list index.
--
-- Slice 5c (outbound): agent_a2a_remotes is a calling organization's
-- allowance for an outside A2A agent, found by card URL. It pins the card
-- (card_digest is the SHA-256 of its canonical JSON) and holds the
-- credential to send, sealed, with a per-task cost estimate the mission
-- budget reserves. An outbound task is a handoff of the sending thread
-- with a2a_remote_id set; its recipient columns name the sending app and
-- endpoint (they reference apps and endpoints), recipient_app is
-- 'a2a:<name>' and recipient_call, once the outside agent answers, is its
-- task id. a2a_remote_state is the outside task's last A2A state and
-- a2a_poll_at when apid next asks for it.
-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS agent_a2a_remotes (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    org_id uuid NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
    name text NOT NULL CHECK (name ~ '^[a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?$'),
    card_url text NOT NULL CHECK (char_length(card_url) BETWEEN 9 AND 2048 AND card_url ~ '^https?://'),
    endpoint_url text NOT NULL CHECK (char_length(endpoint_url) BETWEEN 9 AND 2048 AND endpoint_url ~ '^https?://'),
    card jsonb NOT NULL CHECK (octet_length(card::text) <= 65536),
    card_digest text NOT NULL CHECK (card_digest ~ '^[0-9a-f]{64}$'),
    skills text[] NOT NULL DEFAULT '{}' CHECK (cardinality(skills) <= 64),
    approval text NOT NULL DEFAULT 'first' CHECK (approval IN ('first','always','never')),
    first_approved_at timestamptz,
    estimate_cents bigint NOT NULL CHECK (estimate_cents BETWEEN 0 AND 100000),
    auth_scheme text NOT NULL CHECK (auth_scheme IN ('none','api_key','bearer','oauth_client_credentials')),
    auth_header text NOT NULL DEFAULT '' CHECK (char_length(auth_header) <= 128),
    token_url text NOT NULL DEFAULT '' CHECK (char_length(token_url) <= 2048),
    client_id text NOT NULL DEFAULT '' CHECK (char_length(client_id) <= 512),
    scopes text NOT NULL DEFAULT '' CHECK (char_length(scopes) <= 1024),
    credential bytea CHECK (octet_length(credential) <= 8192),
    -- Slice 5c-2: or a secret group value of the organization, opened by
    -- secretd for each call (secret_account is the group's owner).
    secret_account uuid,
    secret_group text NOT NULL DEFAULT '' CHECK (secret_group = '' OR secret_group ~ '^[a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?$'),
    secret_key text NOT NULL DEFAULT '' CHECK (char_length(secret_key) <= 256),
    changed_digest text NOT NULL DEFAULT '' CHECK (changed_digest = '' OR changed_digest ~ '^[0-9a-f]{64}$'),
    changed_at timestamptz,
    created_by uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    revoked_at timestamptz,
    CHECK ((auth_scheme = 'none') = (credential IS NULL AND secret_group = '')),
    CHECK (credential IS NULL OR secret_group = ''),
    CHECK ((secret_group = '') = (secret_key = '') AND (secret_group = '') = (secret_account IS NULL)),
    CHECK ((auth_scheme = 'api_key') = (auth_header <> '')),
    CHECK ((auth_scheme = 'oauth_client_credentials') = (token_url <> '' AND client_id <> '')),
    CHECK ((changed_at IS NULL) = (changed_digest = ''))
);
CREATE UNIQUE INDEX IF NOT EXISTS agent_a2a_remotes_live_idx ON agent_a2a_remotes (org_id, name) WHERE revoked_at IS NULL;
-- +goose StatementBegin
ALTER TABLE agent_handoffs
    ADD COLUMN IF NOT EXISTS a2a_consumer_id uuid,
    ADD COLUMN IF NOT EXISTS a2a_caller_account uuid,
    ADD COLUMN IF NOT EXISTS a2a_context_id text NOT NULL DEFAULT '',
    -- Slice 5b: the receiving agent's questions to the caller
    -- (input-required). a2a_turns counts questions, a2a_answered answers,
    -- a2a_delivered answers delivered to the receiving thread. The latest
    -- question and answer are sealed like the request.
    ADD COLUMN IF NOT EXISTS a2a_question bytea,
    ADD COLUMN IF NOT EXISTS a2a_answer bytea,
    ADD COLUMN IF NOT EXISTS a2a_answer_message text NOT NULL DEFAULT '',
    -- Slice 5c-2: on an outbound task, the outside agent's questions to the
    -- sending thread; a2a_question_key is the latest question's message id
    -- (or a hash of its text), so a question already answered is not asked
    -- again while the outside agent catches up.
    ADD COLUMN IF NOT EXISTS a2a_question_key text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS a2a_turns integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS a2a_answered integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS a2a_delivered integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS a2a_remote_id uuid,
    ADD COLUMN IF NOT EXISTS a2a_remote_state text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS a2a_poll_at timestamptz;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_handoffs'::regclass AND conname = 'agent_handoffs_a2a_remote_fkey') THEN
    ALTER TABLE agent_handoffs ADD CONSTRAINT agent_handoffs_a2a_remote_fkey FOREIGN KEY (a2a_remote_id)
        REFERENCES agent_a2a_remotes(id) ON DELETE CASCADE NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_handoffs'::regclass AND conname = 'agent_handoffs_a2a_remote_check') THEN
    ALTER TABLE agent_handoffs ADD CONSTRAINT agent_handoffs_a2a_remote_check CHECK (
      (a2a_remote_id IS NULL AND a2a_remote_state = '' AND a2a_poll_at IS NULL AND NOT starts_with(recipient_app, 'a2a:')
        AND (cardinality(holds) = 0 OR recipient_account_id IS NOT NULL OR (a2a_consumer_id IS NOT NULL AND holds <@ ARRAY['receiver']::text[])))
      OR (a2a_remote_id IS NOT NULL AND a2a_consumer_id IS NULL AND holds <@ ARRAY['caller']::text[] AND listing_id IS NULL AND allowance_id IS NULL
        AND recipient_account_id IS NULL AND sender_app_id = recipient_app_id AND sender_endpoint = recipient_endpoint
        AND starts_with(recipient_app, 'a2a:') AND char_length(a2a_remote_state) <= 64)) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_handoffs'::regclass AND conname = 'agent_handoffs_a2a_check') THEN
    ALTER TABLE agent_handoffs ADD CONSTRAINT agent_handoffs_a2a_check CHECK (
      (a2a_consumer_id IS NULL AND a2a_caller_account IS NULL AND a2a_context_id = ''
        AND (listing_id IS NULL) = (allowance_id IS NULL))
      OR (a2a_consumer_id IS NOT NULL AND listing_id IS NOT NULL AND allowance_id IS NULL AND recipient_account_id IS NULL
        AND holds <@ ARRAY['receiver']::text[] AND sender_thread = 'a2a' AND sender_app_id = recipient_app_id
        AND sender_endpoint = recipient_endpoint AND starts_with(sender_call, a2a_consumer_id::text || ':')
        AND char_length(a2a_context_id) BETWEEN 1 AND 128)) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_handoffs'::regclass AND conname = 'agent_handoffs_a2a_input_check') THEN
    ALTER TABLE agent_handoffs ADD CONSTRAINT agent_handoffs_a2a_input_check CHECK (
      a2a_delivered BETWEEN 0 AND a2a_answered AND a2a_answered <= a2a_turns AND a2a_turns <= a2a_answered + 1 AND a2a_turns <= 8
      AND (a2a_turns = 0 OR a2a_consumer_id IS NOT NULL OR a2a_remote_id IS NOT NULL)
      AND char_length(a2a_question_key) <= 400
      AND (a2a_question IS NULL) = (a2a_turns = 0) AND (a2a_answer IS NULL) = (a2a_answered = 0)
      AND (a2a_question IS NULL OR octet_length(a2a_question) <= 2304) AND (a2a_answer IS NULL OR octet_length(a2a_answer) <= 2304)
      AND char_length(a2a_answer_message) <= 400) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_handoffs'::regclass AND conname = 'agent_handoffs_distinct_apps_check') THEN
    ALTER TABLE agent_handoffs ADD CONSTRAINT agent_handoffs_distinct_apps_check
        CHECK (sender_app_id <> recipient_app_id OR a2a_consumer_id IS NOT NULL OR a2a_remote_id IS NOT NULL) NOT VALID;
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DELETE FROM agent_handoffs WHERE a2a_consumer_id IS NOT NULL OR a2a_remote_id IS NOT NULL;
-- +goose StatementBegin
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_handoffs'::regclass AND conname = 'agent_handoffs_check1') THEN
    ALTER TABLE agent_handoffs ADD CONSTRAINT agent_handoffs_check1 CHECK (sender_app_id <> recipient_app_id);
  END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE agent_handoffs
    DROP CONSTRAINT IF EXISTS agent_handoffs_a2a_check,
    DROP CONSTRAINT IF EXISTS agent_handoffs_distinct_apps_check,
    DROP CONSTRAINT IF EXISTS agent_handoffs_a2a_input_check,
    DROP CONSTRAINT IF EXISTS agent_handoffs_a2a_remote_check,
    DROP CONSTRAINT IF EXISTS agent_handoffs_a2a_remote_fkey,
    DROP COLUMN IF EXISTS a2a_poll_at,
    DROP COLUMN IF EXISTS a2a_remote_state,
    DROP COLUMN IF EXISTS a2a_remote_id,
    DROP COLUMN IF EXISTS a2a_delivered,
    DROP COLUMN IF EXISTS a2a_answered,
    DROP COLUMN IF EXISTS a2a_turns,
    DROP COLUMN IF EXISTS a2a_question_key,
    DROP COLUMN IF EXISTS a2a_answer_message,
    DROP COLUMN IF EXISTS a2a_answer,
    DROP COLUMN IF EXISTS a2a_question,
    DROP COLUMN IF EXISTS a2a_context_id,
    DROP COLUMN IF EXISTS a2a_caller_account,
    DROP COLUMN IF EXISTS a2a_consumer_id;
DROP TABLE IF EXISTS agent_a2a_remotes;
