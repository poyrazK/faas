// The HTTP/1.1 transport the client uses where the runtime's fetch would
// make a session's calls wait for each other (Node 26, undici 8).

import assert from 'node:assert/strict';
import { createServer, type IncomingMessage, type Server, type ServerResponse } from 'node:http';
import type { AddressInfo } from 'node:net';
import { existsSync, readFileSync } from 'node:fs';
import { test } from 'node:test';
import { defaultFetch, fetchSerializesPosts, http1Fetch, http1FetchWithin } from '../src/http1.js';

async function serve(handler: (req: IncomingMessage, res: ServerResponse, body: string) => void): Promise<{ base: string; server: Server }> {
  const server = createServer((req, res) => {
    let body = '';
    req.on('data', (chunk) => (body += chunk));
    req.on('end', () => handler(req, res, body));
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  return { base: `http://127.0.0.1:${(server.address() as AddressInfo).port}`, server };
}

function close(server: Server): void {
  server.closeAllConnections();
  server.close();
}

test('the transport is chosen by the runtime', () => {
  assert.equal(fetchSerializesPosts({ node: '26.5.0', undici: '8.7.0' }), true);
  assert.equal(fetchSerializesPosts({ node: '24.24.0', undici: '7.30.4' }), false);
  assert.equal(fetchSerializesPosts({ node: '22.24.0', undici: '6.29.2' }), false);
  // Not Node: Bun names a Node version and no undici; a browser has neither.
  assert.equal(fetchSerializesPosts({ node: '24.3.0', bun: '1.3.0' }), false);
  assert.equal(fetchSerializesPosts({}), false);
});

test('a request carries its method, headers and body, and the answer its status and headers', async () => {
  const { base, server } = await serve((req, res, body) => {
    if (req.url === '/none') {
      res.writeHead(204).end();
      return;
    }
    res.writeHead(req.url === '/refused' ? 409 : 200, { 'content-type': 'application/json', 'x-seen': `${req.method} ${req.headers.authorization} ${req.headers['content-length']}` });
    res.end(JSON.stringify({ got: body }));
  });
  try {
    const res = await http1Fetch(`${base}/exec?x=1`, { method: 'POST', headers: { Authorization: 'Bearer t', 'Content-Type': 'application/json' }, body: '{"cmd":["é"]}' });
    assert.equal(res.status, 200);
    assert.equal(res.headers.get('x-seen'), 'POST Bearer t 14');
    assert.deepEqual(await res.json(), { got: '{"cmd":["é"]}' });
    const bytes = await http1Fetch(`${base}/files`, { method: 'PUT', body: new Uint8Array([104, 105]) });
    assert.deepEqual(await bytes.json(), { got: 'hi' });
    const refused = await http1Fetch(`${base}/refused`);
    assert.equal(refused.ok, false);
    assert.equal(refused.status, 409);
    await refused.text();
    const none = await http1Fetch(`${base}/none`, { method: 'DELETE' });
    assert.equal(none.status, 204);
    assert.equal(none.body, null);
  } finally {
    close(server);
  }
});

test('a short call does not wait for a long one, and a stream arrives as it is written', async () => {
  const { base, server } = await serve((req, res) => {
    if (req.url === '/slow') {
      setTimeout(() => res.end('slow'), 600);
    } else if (req.url === '/stream') {
      res.writeHead(200, { 'content-type': 'text/event-stream' });
      res.write('event: ready\n\n');
      setTimeout(() => res.end('event: end\n\n'), 400);
    } else {
      res.end('fast');
    }
  });
  try {
    const began = Date.now();
    const slow = http1Fetch(`${base}/slow`, { method: 'POST', body: '{}' }).then((r) => r.text());
    const stream = await http1Fetch(`${base}/stream`);
    const reader = stream.body!.getReader();
    const first = new TextDecoder().decode((await reader.read()).value);
    const fast = await (await http1Fetch(`${base}/fast`, { method: 'POST', body: '{}' })).text();
    const fastAt = Date.now() - began;
    assert.equal(first, 'event: ready\n\n');
    assert.equal(fast, 'fast');
    assert.ok(fastAt < 550, `the short call took ${fastAt} ms beside a 600 ms call and an open stream`);
    assert.equal(await slow, 'slow');
    await reader.cancel();
  } finally {
    close(server);
  }
});

test('an aborted call rejects with the signal reason, before the answer and while reading it', async () => {
  const { base, server } = await serve((req, res) => {
    if (req.url === '/hang') return;
    res.writeHead(200);
    res.write('part');
  });
  try {
    await assert.rejects(http1Fetch(`${base}/hang`, { signal: AbortSignal.timeout(100) }), { name: 'TimeoutError' });
    const gone = new AbortController();
    gone.abort();
    await assert.rejects(http1Fetch(`${base}/hang`, { signal: gone.signal }), { name: 'AbortError' });
    const mid = new AbortController();
    const res = await http1Fetch(`${base}/partial`, { signal: mid.signal });
    const reader = res.body!.getReader();
    assert.equal(new TextDecoder().decode((await reader.read()).value), 'part');
    mid.abort();
    await assert.rejects(reader.read());
    await assert.rejects(http1Fetch('http://127.0.0.1:1/'), { name: 'TypeError' });
  } finally {
    close(server);
  }
});

const NODE_26 = { node: '26.5.0', undici: '8.7.0' };

test('a replaced global fetch is called, not gone around', async () => {
  const { base, server } = await serve((_req, res) => res.end('network'));
  const runtime = globalThis.fetch;
  try {
    // On a runtime that serializes calls the client takes the HTTP/1.1 path.
    assert.equal(await (await defaultFetch(NODE_26)(`${base}/`)).text(), 'network');
    // A stub or wrapper installed later is what the client calls, on every runtime.
    const seen: string[] = [];
    globalThis.fetch = (async (input: Parameters<typeof fetch>[0]) => {
      seen.push(String(input));
      return new Response('stubbed');
    }) as typeof fetch;
    assert.equal(await (await defaultFetch(NODE_26)(`${base}/a`)).text(), 'stubbed');
    assert.equal(await (await defaultFetch({ node: '22.24.0', undici: '6.29.2' })(`${base}/b`)).text(), 'stubbed');
    assert.deepEqual(seen, [`${base}/a`, `${base}/b`]);
  } finally {
    globalThis.fetch = runtime;
    close(server);
  }
});

test('a call that gets no response headers in time fails, and a started stream is not cut', async () => {
  const { base, server } = await serve((req, res) => {
    if (req.url === '/hang') return;
    res.writeHead(200);
    res.write('part');
    setTimeout(() => res.end('rest'), 300);
  });
  try {
    await assert.rejects(http1FetchWithin(100, `${base}/hang`), { name: 'TypeError', message: 'fetch failed' });
    assert.equal(await (await http1FetchWithin(100, `${base}/slow-body`)).text(), 'partrest');
  } finally {
    close(server);
  }
});

test('a signal shared by many calls keeps no listener once a call has ended', async () => {
  const { base, server } = await serve((_req, res) => res.end('ok'));
  const shared = new AbortController();
  let listening = 0;
  const add = shared.signal.addEventListener.bind(shared.signal);
  const remove = shared.signal.removeEventListener.bind(shared.signal);
  shared.signal.addEventListener = ((...args: Parameters<typeof add>) => {
    listening++;
    add(...args);
  }) as typeof add;
  shared.signal.removeEventListener = ((...args: Parameters<typeof remove>) => {
    listening--;
    remove(...args);
  }) as typeof remove;
  try {
    for (let i = 0; i < 5; i++) assert.equal(await (await http1Fetch(`${base}/`, { signal: shared.signal })).text(), 'ok');
    await new Promise((resolve) => setTimeout(resolve, 50));
    assert.equal(listening, 0);
  } finally {
    close(server);
  }
});

// @gregale/agents-sandbox stands alone, so it carries its own copy of the
// transport. The two must not drift.
test('the agents-sandbox copy of the transport is the same file', { skip: !existsSync('../agents-sandbox/src/http1.ts') }, () => {
  assert.equal(readFileSync('../agents-sandbox/src/http1.ts', 'utf8'), readFileSync('src/http1.ts', 'utf8'));
});
