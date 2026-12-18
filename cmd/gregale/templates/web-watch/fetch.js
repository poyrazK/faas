import { lookup } from 'node:dns/promises';
import http from 'node:http';
import https from 'node:https';
import { isIP } from 'node:net';
import { createHmac } from 'node:crypto';
import ipaddr from 'ipaddr.js';
import robotsParser from 'robots-parser';

const agent = 'GregaleWebWatch';
const maxBody = 1024 * 1024;
export class WatchError extends Error {}

function isPublic(address) {
  const ip = ipaddr.parse(address);
  if (ip.range() !== 'unicast') return false;
  return ip.kind() === 'ipv4' || ip.match(ipaddr.parse('2000::'), 3);
}

export function publicURL(raw, httpsOnly = false) {
  let url;
  try { url = new URL(raw); } catch { throw new WatchError('Invalid URL'); }
  const host = url.hostname.replace(/^\[|\]$/g, '');
  if ((url.protocol !== 'https:' && (httpsOnly || url.protocol !== 'http:')) ||
      url.username || url.password || url.port || !host ||
      /(^|\.)(localhost|internal|local)\.?$/i.test(host) || (isIP(host) && !isPublic(host))) {
    throw new WatchError('Use a public URL on a standard port without credentials');
  }
  url.hash = '';
  return url;
}

// Check the whole DNS answer and give Node only the checked address. Literal
// IPs skip Node's lookup hook, so publicURL must also check them on every hop.
export async function resolvePublic(host, resolve = lookup) {
  const records = await resolve(host, { all: true, verbatim: true });
  if (!records.length || records.some(r => !isPublic(r.address))) {
    throw new WatchError('Destination is not public');
  }
  return records[0];
}

export function request(url, { signal, headers, body } = {}) {
  const target = publicURL(url);
  const client = target.protocol === 'https:' ? https : http;
  return new Promise((resolve, reject) => {
    const req = client.request(target, {
      method: body ? 'POST' : 'GET', agent: false, signal,
      headers: { 'user-agent': agent + '/1.0', 'accept-encoding': 'identity', ...headers },
      autoSelectFamily: false,
      lookup(host, options, done) {
        resolvePublic(host).then(r => done(null, r.address, r.family), done);
      },
    }, async res => {
      try {
        const chunks = [];
        let size = 0;
        for await (const chunk of res) {
          size += chunk.length;
          if (size > maxBody) throw new WatchError('Response exceeds 1 MiB');
          chunks.push(chunk);
        }
        if (res.headers['content-encoding'] && res.headers['content-encoding'] !== 'identity') {
          throw new WatchError('Unsupported response encoding');
        }
        resolve({ status: res.statusCode, headers: res.headers, text: Buffer.concat(chunks).toString('utf8') });
      } catch (err) { reject(err); }
    });
    req.on('error', reject);
    req.end(body);
  });
}

function checkStatus(response) {
  if (response.status !== 200) throw new WatchError('HTTP ' + response.status);
}

export async function fetchPage(raw, signal, send = request) {
  let url = publicURL(raw);
  const policies = new Map();
  for (let hop = 0; hop <= 3; hop++) {
    if (!policies.has(url.origin)) {
      const robots = new URL('/robots.txt', url);
      const response = await send(robots, { signal });
      if (![404, 410].includes(response.status)) checkStatus(response);
      policies.set(url.origin, robotsParser(robots.href, response.status === 200 ? response.text : ''));
    }
    const policy = policies.get(url.origin);
    if (policy.isAllowed(url.href, agent) === false || policy.getCrawlDelay(agent) > 0) {
      throw new WatchError('Site robots policy prevents this check');
    }
    const response = await send(url, { signal });
    if ([301, 302, 303, 307, 308].includes(response.status) && response.headers.location) {
      url = publicURL(new URL(response.headers.location, url), url.protocol === 'https:');
      continue;
    }
    checkStatus(response);
    const mime = response.headers['content-type']?.split(';')[0].trim().toLowerCase();
    if (!['text/html', 'text/plain', 'application/xhtml+xml', 'application/json'].includes(mime)) {
      throw new WatchError('Expected HTML, text or JSON');
    }
    return { html: mime === 'text/html' || mime === 'application/xhtml+xml', text: response.text };
  }
  throw new WatchError('Too many redirects');
}

// The operator selects one JSON search provider. No result links are fetched.
// Provider credentials are sent to that endpoint only, never to a redirect.
export async function search(query, config, signal, send = request) {
  if (!config.searchURL) throw new WatchError('Configure WATCH_SEARCH_URL first');
  const url = publicURL(config.searchURL, true);
  url.searchParams.set('q', query);
  url.searchParams.set('format', 'json');
  const headers = { accept: 'application/json' };
  if (config.searchToken) headers.authorization = 'Bearer ' + config.searchToken;
  const response = await send(url, { signal, headers });
  checkStatus(response);
  const results = JSON.parse(response.text).results;
  if (!Array.isArray(results)) throw new WatchError('Invalid search results');
  const links = results.map(result => publicURL(result.url).href);
  return [...new Set(links)].sort();
}

export async function deliver(event, config, signal, send = request) {
  const url = publicURL(config.webhookURL, true);
  const body = JSON.stringify(event);
  const signature = createHmac('sha256', config.webhookSecret).update(body).digest('hex');
  const headers = { 'content-type': 'application/json', 'x-watch-signature': 'sha256=' + signature };
  const { status } = await send(url, { body, headers, signal });
  if (status < 200 || status >= 300) throw new WatchError('Webhook rejected delivery');
}
