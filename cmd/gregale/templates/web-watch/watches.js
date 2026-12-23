import { change, normalize, observe } from './compare.js';
import { transaction } from './database.js';
import { deliver, WatchError } from './fetch.js';

const fields = `id, spec, paused, CASE WHEN NOT paused THEN next_check END AS next_check,
  last_check, last_error, baseline IS NOT NULL AS initialized`;

function found(row) {
  if (!row) throw new WatchError('Watch not found');
  return row;
}

export async function create(db, input, config) {
  const spec = normalize(input, config);
  // Keep the canonical subscription inside PostgreSQL's btree entry limit,
  // including URLs that grew during percent encoding.
  if (Buffer.byteLength(JSON.stringify(spec)) > 2300) throw new WatchError('Shorten the URL or query');
  const origin = new URL(spec.kind === 'url' ? spec.url : config.searchURL).origin;
  return transaction(db, async () => {
    await db.query('SELECT pg_advisory_xact_lock(70238419)');
    const existing = await db.query(`SELECT ` + fields + ` FROM web_watches WHERE spec = $1`, [spec]);
    if (existing.rows.length) return existing.rows[0];
    const { rows } = await db.query('SELECT count(*) AS total FROM web_watches');
    if (Number(rows[0].total) >= 32) throw new WatchError('Limit of 32 watches reached');
    const inserted = await db.query(
      'INSERT INTO web_watches(spec, origin) VALUES ($1, $2) RETURNING ' + fields, [spec, origin]);
    return inserted.rows[0];
  });
}

export async function list(db) {
  const { rows } = await db.query('SELECT ' + fields + ' FROM web_watches ORDER BY id');
  return { watches: rows };
}

export async function pause(db, { id, paused }) {
  const { rows } = await db.query(`UPDATE web_watches SET paused = $2,
    next_check = CASE WHEN paused AND NOT $2 THEN now() ELSE next_check END,
    lease = CASE WHEN $2 THEN NULL ELSE lease END,
    lease_until = CASE WHEN $2 THEN NULL ELSE lease_until END
    WHERE id = $1 RETURNING ` + fields, [id, paused]);
  return found(rows[0]);
}

export async function remove(db, { id }) {
  const { rows } = await db.query('DELETE FROM web_watches WHERE id = $1 RETURNING id', [id]);
  return { deleted: found(rows[0]).id };
}

export async function history(db, { id, limit }) {
  const watch = await db.query('SELECT ' + fields + ' FROM web_watches WHERE id = $1', [id]);
  found(watch.rows[0]);
  const { rows } = await db.query(`SELECT id, occurred_at, details, delivery, attempts
    FROM web_watch_changes WHERE watch_id = $1 ORDER BY occurred_at DESC, id LIMIT $2`, [id, limit]);
  return { watch: watch.rows[0], untrusted_web_content: true, changes: rows };
}

// Serialize only the claim, never a network operation. One check per origin
// per minute, up to four different origins in parallel per cron invocation.
async function claim(db) {
  return transaction(db, async () => {
    await db.query('SELECT pg_advisory_xact_lock(70238420)');
    const { rows } = await db.query(`WITH due AS (
      SELECT DISTINCT ON (origin) id, origin, next_check FROM web_watches w
      WHERE NOT paused AND next_check <= now() AND NOT EXISTS (
        SELECT 1 FROM web_watches sibling WHERE sibling.origin = w.origin
        AND (sibling.last_check > now() - interval '1 minute' OR sibling.lease_until > now())
      ) ORDER BY origin, next_check, id
    )
    UPDATE web_watches SET lease = gen_random_uuid(), lease_until = now() + interval '1 minute'
    WHERE id IN (SELECT id FROM due ORDER BY next_check, id LIMIT 4) AND NOT paused
    RETURNING id, spec, baseline, lease`);
    return rows;
  });
}

async function check(watch, config, send) {
  let after, error;
  try {
    after = await observe(watch.spec, config, AbortSignal.timeout(10000), send);
  } catch (err) {
    // Never persist raw provider responses, URLs from network errors or keys.
    error = err instanceof WatchError ? err.message : 'Fetch or parsing failed';
  }
  return { watch, after, error };
}

async function record(db, { watch, after, error }, config) {
  const details = after && change(watch.baseline, after);
  const status = config.webhookURL ? 'pending' : 'history_only';
  // Fence late workers by lease. No successful update means no notification.
  await db.query(`WITH updated AS (
    UPDATE web_watches SET lease = NULL, lease_until = NULL, last_check = now(),
      last_error = $3, baseline = COALESCE($4::jsonb, baseline),
      next_check = date_trunc('minute', lease_until) + make_interval(mins => $5 - 1)
    WHERE id = $1 AND lease = $2 AND NOT paused RETURNING id
  )
  INSERT INTO web_watch_changes (watch_id, details, delivery)
    SELECT id, $6::jsonb, $7 FROM updated WHERE $6::jsonb IS NOT NULL`,
  [watch.id, watch.lease, error ?? null, after ?? null, watch.spec.interval_minutes, details ?? null, status]);
}

async function notify(db, config, send) {
  // A process may have exited during the last attempt.
  await db.query(`UPDATE web_watch_changes SET delivery = 'failed'
    WHERE delivery = 'pending' AND attempts >= 6 AND retry_at <= now()`);
  const { rows } = await db.query(`UPDATE web_watch_changes SET attempts = attempts + 1,
    retry_at = now() + make_interval(mins => (1 << attempts))
    WHERE id IN (
      SELECT c.id FROM web_watch_changes c JOIN web_watches w ON c.watch_id = w.id
      WHERE c.delivery = 'pending' AND c.attempts < 6 AND c.retry_at <= now() AND NOT w.paused
      ORDER BY c.retry_at, c.id LIMIT 4 FOR UPDATE OF c SKIP LOCKED
    ) RETURNING id, watch_id, occurred_at, attempts`);
  const results = await Promise.all(rows.map(async ({ attempts, ...event }) => {
    let status = 'delivered';
    try {
      await deliver({ type: 'watch.changed', ...event }, config, AbortSignal.timeout(5000), send);
    } catch {
      status = attempts >= 6 ? 'failed' : 'pending';
    }
    return [event.id, status, attempts];
  }));
  for (const result of results) {
    await db.query(`UPDATE web_watch_changes SET delivery = $2 WHERE id = $1 AND attempts = $3`, result);
  }
}

// One bounded batch fits a Gregale cron request. Expired leases and pending
// deliveries become eligible again after a worker exits unexpectedly.
export async function tick(db, config, send) {
  const watches = await claim(db);
  const results = await Promise.all(watches.map(watch => check(watch, config, send)));
  for (const result of results) await record(db, result, config);
  if (config.webhookURL) await notify(db, config, send);
  else await db.query("UPDATE web_watch_changes SET delivery = 'history_only' WHERE delivery = 'pending'");
  await db.query(`DELETE FROM web_watch_changes WHERE id IN (
    SELECT id FROM (SELECT id, row_number() OVER
      (PARTITION BY watch_id ORDER BY occurred_at DESC, id) AS n
      FROM web_watch_changes WHERE delivery <> 'pending') ranked WHERE n > 50
  )`);
  return { checked: watches.length };
}
