-- Compile-time projection of migration 20270101210534100 and of the columns
-- read from accounts. It never runs against a database.
CREATE TABLE accounts (id uuid PRIMARY KEY, plan text NOT NULL);
CREATE TABLE build_cache_entries (
 id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 tool text NOT NULL,
 cache_key text NOT NULL,
 state text NOT NULL,
 size_bytes bigint NOT NULL,
 task_duration_ms bigint NOT NULL DEFAULT 0,
 tag text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 last_used_at timestamptz NOT NULL DEFAULT now(),
 deleted_at timestamptz
);
CREATE TABLE build_cache_accounts (
 account_id uuid PRIMARY KEY,
 live_bytes bigint NOT NULL DEFAULT 0,
 live_entries bigint NOT NULL DEFAULT 0
);
CREATE TABLE build_cache_daily (
 account_id uuid NOT NULL,
 day date NOT NULL,
 hits bigint NOT NULL DEFAULT 0,
 misses bigint NOT NULL DEFAULT 0,
 uploads bigint NOT NULL DEFAULT 0,
 downloaded_bytes bigint NOT NULL DEFAULT 0,
 uploaded_bytes bigint NOT NULL DEFAULT 0,
 saved_ms bigint NOT NULL DEFAULT 0,
 PRIMARY KEY (account_id, day)
);
