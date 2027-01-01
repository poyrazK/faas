-- name: InsertUploading :exec
INSERT INTO build_cache_entries (id, account_id, tool, cache_key, state, size_bytes, task_duration_ms, tag)
VALUES (sqlc.arg(id)::text::uuid, sqlc.arg(account_id)::text::uuid, sqlc.arg(tool), sqlc.arg(cache_key), 'uploading',
  sqlc.arg(size_bytes), sqlc.arg(task_duration_ms), sqlc.arg(tag));

-- name: EnsureAccount :exec
INSERT INTO build_cache_accounts (account_id) VALUES (sqlc.arg(account_id)::text::uuid) ON CONFLICT DO NOTHING;

-- name: LockAccount :one
SELECT live_bytes, live_entries FROM build_cache_accounts WHERE account_id = sqlc.arg(account_id)::text::uuid FOR UPDATE;

-- name: SetAccountTotals :exec
UPDATE build_cache_accounts SET live_bytes = sqlc.arg(live_bytes), live_entries = sqlc.arg(live_entries)
 WHERE account_id = sqlc.arg(account_id)::text::uuid;

-- name: ReplaceLive :many
UPDATE build_cache_entries SET state = 'deleted', deleted_at = now()
 WHERE account_id = sqlc.arg(account_id)::text::uuid AND tool = sqlc.arg(tool) AND cache_key = sqlc.arg(cache_key) AND state = 'live'
RETURNING size_bytes;

-- name: PublishUpload :one
UPDATE build_cache_entries SET state = 'live', last_used_at = now()
 WHERE id = sqlc.arg(id)::text::uuid AND account_id = sqlc.arg(account_id)::text::uuid AND state = 'uploading'
RETURNING size_bytes;

-- name: DiscardUpload :exec
UPDATE build_cache_entries SET state = 'deleted', deleted_at = now()
 WHERE id = sqlc.arg(id)::text::uuid AND state = 'uploading';

-- name: FindLive :one
SELECT id::text AS id, size_bytes, task_duration_ms, tag, last_used_at FROM build_cache_entries
 WHERE account_id = sqlc.arg(account_id)::text::uuid AND tool = sqlc.arg(tool) AND cache_key = sqlc.arg(cache_key) AND state = 'live';

-- name: DeleteLive :many
UPDATE build_cache_entries SET state = 'deleted', deleted_at = now()
 WHERE id = sqlc.arg(id)::text::uuid AND account_id = sqlc.arg(account_id)::text::uuid AND state = 'live'
RETURNING size_bytes;

-- name: TouchLive :exec
UPDATE build_cache_entries SET last_used_at = now() WHERE id = sqlc.arg(id)::text::uuid AND state = 'live';

-- name: DeleteIdle :many
UPDATE build_cache_entries SET state = 'deleted', deleted_at = now()
 WHERE id IN (SELECT e.id FROM build_cache_entries e WHERE e.account_id = sqlc.arg(account_id)::text::uuid AND e.state = 'live'
   AND e.last_used_at < now() - make_interval(secs => sqlc.arg(idle_seconds)::double precision)
   ORDER BY e.last_used_at, e.id LIMIT sqlc.arg(batch)::integer)
RETURNING size_bytes;

-- name: DeleteOldest :many
-- The least recently used entries that together free at least need_bytes: each
-- row whose predecessors free less than that.
UPDATE build_cache_entries SET state = 'deleted', deleted_at = now()
 WHERE id IN (SELECT o.id FROM (
   SELECT w.id, sum(w.size_bytes) OVER (ORDER BY w.last_used_at, w.id) - w.size_bytes AS freed_before
   FROM (SELECT e.id, e.size_bytes, e.last_used_at FROM build_cache_entries e
     WHERE e.account_id = sqlc.arg(account_id)::text::uuid AND e.state = 'live' ORDER BY e.last_used_at, e.id LIMIT sqlc.arg(batch)::integer) w) o
   WHERE o.freed_before < sqlc.arg(need_bytes)::bigint)
RETURNING size_bytes;

-- name: ListAccounts :many
SELECT b.account_id::text AS account_id, coalesce(a.plan, '')::text AS plan FROM build_cache_accounts b
 LEFT JOIN accounts a ON a.id = b.account_id
 WHERE b.account_id > sqlc.arg(after)::text::uuid ORDER BY b.account_id LIMIT sqlc.arg(batch)::integer;

-- name: ForgetAccount :exec
WITH gone AS (
  DELETE FROM build_cache_accounts b WHERE b.account_id = sqlc.arg(account_id)::text::uuid AND b.live_entries = 0
    AND NOT EXISTS (SELECT 1 FROM accounts a WHERE a.id = b.account_id)
  RETURNING b.account_id
)
DELETE FROM build_cache_daily d USING gone WHERE d.account_id = gone.account_id;

-- name: AbandonUploads :execrows
UPDATE build_cache_entries SET state = 'deleted', deleted_at = now()
 WHERE state = 'uploading' AND created_at < now() - make_interval(secs => sqlc.arg(older_seconds)::double precision);

-- name: ListDeleted :many
SELECT id::text AS id, account_id::text AS account_id FROM build_cache_entries
 WHERE state = 'deleted' AND deleted_at < now() - make_interval(secs => sqlc.arg(grace_seconds)::double precision)
 ORDER BY deleted_at LIMIT sqlc.arg(batch)::integer;

-- name: RemoveDeleted :exec
DELETE FROM build_cache_entries WHERE id = sqlc.arg(id)::text::uuid AND state = 'deleted';

-- name: AddDaily :exec
INSERT INTO build_cache_daily (account_id, day, hits, misses, uploads, downloaded_bytes, uploaded_bytes, saved_ms)
VALUES (sqlc.arg(account_id)::text::uuid, (now() AT TIME ZONE 'utc')::date, sqlc.arg(hits), sqlc.arg(misses), sqlc.arg(uploads),
  sqlc.arg(downloaded_bytes), sqlc.arg(uploaded_bytes), sqlc.arg(saved_ms))
ON CONFLICT (account_id, day) DO UPDATE SET hits = build_cache_daily.hits + EXCLUDED.hits, misses = build_cache_daily.misses + EXCLUDED.misses,
  uploads = build_cache_daily.uploads + EXCLUDED.uploads, downloaded_bytes = build_cache_daily.downloaded_bytes + EXCLUDED.downloaded_bytes,
  uploaded_bytes = build_cache_daily.uploaded_bytes + EXCLUDED.uploaded_bytes, saved_ms = build_cache_daily.saved_ms + EXCLUDED.saved_ms;

-- name: PruneDaily :exec
DELETE FROM build_cache_daily WHERE day < (now() AT TIME ZONE 'utc')::date - sqlc.arg(days)::integer;

-- name: AccountTotals :one
SELECT live_bytes, live_entries FROM build_cache_accounts WHERE account_id = sqlc.arg(account_id)::text::uuid;

-- name: SumDaily :one
SELECT coalesce(sum(hits), 0)::bigint AS hits, coalesce(sum(misses), 0)::bigint AS misses, coalesce(sum(uploads), 0)::bigint AS uploads,
  coalesce(sum(downloaded_bytes), 0)::bigint AS downloaded_bytes, coalesce(sum(uploaded_bytes), 0)::bigint AS uploaded_bytes,
  coalesce(sum(saved_ms), 0)::bigint AS saved_ms
FROM build_cache_daily WHERE account_id = sqlc.arg(account_id)::text::uuid AND day > (now() AT TIME ZONE 'utc')::date - sqlc.arg(days)::integer;
