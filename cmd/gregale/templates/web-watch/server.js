import { createServer } from 'node:http';
import { timingSafeEqual } from 'node:crypto';
import { pathToFileURL } from 'node:url';
import { toNodeHandler } from '@modelcontextprotocol/node';
import { createMcpHandler } from '@modelcontextprotocol/server';
import { database } from './database.js';
import { publicURL } from './fetch.js';
import { tools } from './tools.js';
import { tick } from './watches.js';

export function app(withDB, config, send) {
  if (!config.token || config.token.trim().length < 32) throw Error('Set a random WATCH_TOKEN of at least 32 characters');
  if (config.searchURL) publicURL(config.searchURL, true);
  if (config.webhookURL || config.webhookSecret) {
    if (!config.webhookURL || !(config.webhookSecret?.length >= 32)) {
      throw Error('Set WATCH_WEBHOOK_URL and a WATCH_WEBHOOK_SECRET of at least 32 characters together');
    }
    publicURL(config.webhookURL, true);
  }
  const expected = Buffer.from('Bearer ' + config.token);
  const handler = createMcpHandler(() => tools(withDB, config), {
    legacy: 'stateless', maxRequestBodySize: 65536,
  });
  const handleMCP = toNodeHandler(handler, { maxRequestBodySize: 65536 });
  const listener = createServer(async (req, res) => {
    const reply = (code, data = {}) => res.writeHead(code, { 'content-type': 'application/json' }).end(JSON.stringify(data));
    if (req.method === 'GET' && req.url === '/healthz') return reply(200, { ok: true });
    if (req.headers.origin !== undefined) return reply(403);
    if (!['/mcp', '/tick'].includes(req.url)) return reply(404);
    if (req.method !== 'POST') return reply(405);
    // Gregale strips client-supplied X-Faas-* headers at ingress. Locally
    // require the bearer even for ticks. Cron can never invoke MCP tools.
    const cron = req.url === '/tick' && config.hosted && req.headers['x-faas-invocation-source'] === 'cron';
    const provided = Buffer.from(req.headers.authorization ?? '');
    if (!cron && (provided.length !== expected.length || !timingSafeEqual(provided, expected))) {
      res.setHeader('WWW-Authenticate', 'Bearer');
      return reply(401);
    }
    try {
      if (req.url === '/tick') return reply(200, await withDB(db => tick(db, config, send)));
      await handleMCP(req, res);
    } catch {
      if (!res.headersSent) return reply(503, { error: 'Web Watch unavailable' });
      res.end();
    }
  });
  listener.once('close', () => void handler.close());
  return listener;
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const env = process.env;
  const hosted = Boolean(env.FAAS_APP_ID);
  try {
    if (env.MIGRATION_DATABASE_URL) throw Error('Migration credentials must be release-only');
    const listener = app(database(env.DATABASE_URL), {
      token: env.WATCH_TOKEN, hosted,
      searchURL: env.WATCH_SEARCH_URL, searchToken: env.WATCH_SEARCH_TOKEN,
      webhookURL: env.WATCH_WEBHOOK_URL, webhookSecret: env.WATCH_WEBHOOK_SECRET,
    });
    listener.listen(Number(env.PORT || 8080), hosted ? '0.0.0.0' : '127.0.0.1');
    process.once('SIGTERM', () => listener.close());
  } catch {
    console.error('Check DATABASE_URL, WATCH_TOKEN and the optional search and webhook settings.');
    process.exitCode = 1;
  }
}
