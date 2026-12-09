import { createServer } from 'node:http';
import { DatabaseSync } from 'node:sqlite';
import { parseArgs } from 'node:util';
import {
  checkPostgresRecoveryWebhook,
  createClient,
  PostgresRecoveryWebhookError,
  verifyPostgresRecoveryWebhook,
  WebhookVerificationError,
} from '@gregale/sdk-node/preview';
import { PromotionHandoffError, readPromotionHandoff, validatePromotionTarget } from './handoff.mjs';
import { resolveReleaseContext } from './context.mjs';

const maxBodyBytes = 64 * 1024;
const usage = 'Usage: node receiver.mjs serve | work [DELIVERY_ID] | context RELEASE_RECORD.json | handoff DELIVERY_ID --promotion-plan-id PLAN_ID --environment-id ENVIRONMENT_ID';

function requiredEnv(name) {
  const value = process.env[name];
  if (!value) throw new Error(`Set ${name}`);
  return value;
}

function apiClient() {
  return createClient(requiredEnv('GREG_API_BASE_URL'), { token: requiredEnv('GREG_API_TOKEN') });
}

function reply(response, status, body, headers = {}) {
  response.writeHead(status, { 'Content-Type': 'application/json', ...headers });
  response.end(JSON.stringify(body));
}

function serve(db, scope) {
  const secret = requiredEnv('GREG_WEBHOOK_SECRET');
  const enqueue = db.prepare(`
    INSERT INTO recovery_jobs (delivery_id, event) VALUES (?, ?)
    ON CONFLICT (delivery_id) DO NOTHING
  `);
  const server = createServer(async (request, response) => {
    if (request.method !== 'POST' || request.url !== '/gregale') {
      reply(response, 404, { code: 'not_found' });
      return;
    }
    try {
      let length = 0;
      const chunks = [];
      for await (const chunk of request.iterator({ destroyOnReturn: false })) {
        length += chunk.length;
        if (length > maxBodyBytes) {
          reply(response, 413, { code: 'body_too_large' }, { Connection: 'close' });
          return;
        }
        chunks.push(chunk);
      }
      const { deliveryId, event } = verifyPostgresRecoveryWebhook(secret, request.headersDistinct, Buffer.concat(chunks), scope);
      // The unique key and the queued job commit in the same SQLite write.
      const { changes } = enqueue.run(deliveryId, JSON.stringify(event));
      const duplicate = changes === 0;
      reply(response, duplicate ? 200 : 202, { delivery_id: deliveryId, duplicate });
    } catch (error) {
      if (error instanceof WebhookVerificationError) {
        reply(response, 401, { code: error.code });
      } else if (error instanceof PostgresRecoveryWebhookError) {
        reply(response, 400, { code: error.code });
      } else {
        reply(response, 503, { code: 'receiver_unavailable' });
      }
    }
  });
  const port = Number(process.env.PORT ?? 8080);
  server.listen(port, () => console.error(`Listening on port ${server.address().port}`));
}

async function work(db, scope, deliveryId) {
  const find = db.prepare('SELECT delivery_id, event, result FROM recovery_jobs WHERE delivery_id = ?');
  const next = db.prepare('SELECT delivery_id, event, result FROM recovery_jobs WHERE result IS NULL ORDER BY attempts, rowid LIMIT 1');
  const job = deliveryId === undefined ? next.get() : find.get(deliveryId);
  if (!job) return { outcome: deliveryId === undefined ? 'idle' : 'delivery_not_found' };
  if (job.result !== null) return JSON.parse(job.result);

  const client = apiClient();
  db.prepare('UPDATE recovery_jobs SET attempts = attempts + 1 WHERE delivery_id = ? AND result IS NULL').run(job.delivery_id);
  const event = JSON.parse(job.event);
  const decision = await checkPostgresRecoveryWebhook(client, scope, event);
  const result = {
    delivery_id: job.delivery_id,
    project: scope.project,
    project_id: event.projectId,
    event_id: event.eventId,
    plan_id: event.planId,
    database_id: event.databaseId,
    operation_id: event.operationId,
    checked_at: new Date().toISOString(),
    outcome: decision.outcome,
    reason: decision.outcome === 'gate_blocked' ? decision.reason : decision.receipt.recovery.error_code,
  };
  // Concurrent workers can repeat the read. One worker records the decision.
  db.prepare('UPDATE recovery_jobs SET result = ? WHERE delivery_id = ? AND result IS NULL')
    .run(JSON.stringify(result), job.delivery_id);
  return JSON.parse(find.get(job.delivery_id).result);
}

async function handoff(db, scope, deliveryId, planId, environmentId) {
  const job = db.prepare('SELECT event FROM recovery_jobs WHERE delivery_id = ?').get(deliveryId);
  if (!job) return { outcome: 'delivery_not_found' };
  requiredEnv('GREG_MCP_ACCESS_TOKEN');
  const event = JSON.parse(job.event);
  const result = await readPromotionHandoff(requiredEnv('GREG_MCP_URL'), scope, event, planId, environmentId);
  return {
    delivery_id: deliveryId,
    project: scope.project,
    project_id: event.projectId,
    plan_id: event.planId,
    database_id: event.databaseId,
    operation_id: event.operationId,
    checked_at: new Date().toISOString(),
    ...result,
  };
}

async function main() {
  const [command = 'serve', input, ...extra] = process.argv.slice(2);
  let promotion;
  if (command === 'handoff' && input && !input.startsWith('--')) {
    try {
      promotion = parseArgs({ args: extra, options: {
        'promotion-plan-id': { type: 'string' },
        'environment-id': { type: 'string' },
      } }).values;
    } catch {
      throw new Error(usage);
    }
    validatePromotionTarget(promotion['promotion-plan-id'], promotion['environment-id']);
  } else if (!['serve', 'work', 'context'].includes(command) || extra.length > 0 ||
      (command === 'serve' && input !== undefined) || (command === 'context' && !input)) {
    throw new Error(usage);
  }
  const scope = {
    project: requiredEnv('GREG_PROJECT'),
    projectId: requiredEnv('GREG_PROJECT_ID'),
    organization: process.env.GREG_ORGANIZATION || undefined,
  };
  process.umask(0o077);
  const db = new DatabaseSync(requiredEnv('GREG_RECEIVER_DB'));
  db.exec(`
    PRAGMA busy_timeout = 5000;
    PRAGMA journal_mode = WAL;
    PRAGMA synchronous = FULL;
    CREATE TABLE IF NOT EXISTS recovery_jobs (
      delivery_id TEXT NOT NULL PRIMARY KEY,
      event TEXT NOT NULL,
      attempts INTEGER NOT NULL DEFAULT 0,
      result TEXT
    );
  `);
  if (command === 'serve') {
    serve(db, scope);
    return;
  }
  try {
    if (command === 'context') {
      const result = await resolveReleaseContext(db, apiClient(), scope, input);
      console.log(JSON.stringify(result));
      process.exitCode = result.outcome === 'ready' ? 0 : result.outcome === 'error' ? 2 : 1;
      return;
    }
    const result = promotion
      ? await handoff(db, scope, input, promotion['promotion-plan-id'], promotion['environment-id'])
      : await work(db, scope, input);
    console.log(JSON.stringify(result));
    if (result.outcome === 'delivery_not_found') process.exitCode = 1;
  } finally {
    db.close();
  }
}

main().catch((error) => {
  // The API error may carry a response body. Print only safe diagnostics.
  console.error(JSON.stringify({
    code: error instanceof PostgresRecoveryWebhookError || error instanceof PromotionHandoffError ? error.code : 'receiver_error',
    http_status: Number.isInteger(error?.status) ? error.status : undefined,
    configuration: /^Set GREG_[A-Z_]+$/.test(error?.message) ? error.message : undefined,
    usage: error?.message === usage ? usage : undefined,
  }));
  process.exitCode = 1;
});
