// adr: 20261225170000 — sandbox images in code: the Dockerfile a template
// renders, its content name (the same in the Python client), and that a
// session builds it once and then reuses it.

import assert from 'node:assert/strict';
import { mkdir, mkdtemp, rm, symlink, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { gunzipSync } from 'node:zlib';
import { InvalidArgumentError, Template } from '../src/index.js';
import { ensureTemplate } from '../src/template.js';

const API = 'https://api.gregale.test';

type Call = { method: string; path: string; body?: Uint8Array | string };

function fake(answer: (c: Call) => { status: number; body?: unknown }) {
  const calls: Call[] = [];
  const fetch = async (input: string | URL | Request, init: RequestInit = {}): Promise<Response> => {
    const c: Call = { method: init.method ?? 'GET', path: new URL(String(input)).pathname, body: init.body as Uint8Array | string | undefined };
    calls.push(c);
    const a = answer(c);
    return new Response(a.status === 204 ? null : JSON.stringify(a.body ?? {}), { status: a.status });
  };
  return { calls, opts: { apiKey: 'key-1', apiBase: API, fetch: fetch as typeof globalThis.fetch, pollMs: 1 } };
}

async function context(): Promise<string> {
  const dir = await mkdtemp(join(tmpdir(), 'template-'));
  await mkdir(join(dir, 'app/node_modules'), { recursive: true });
  await writeFile(join(dir, 'app/run.py'), 'print("hi")\n', { mode: 0o644 });
  await writeFile(join(dir, 'app/.env'), 'TOKEN=secret\n');
  await writeFile(join(dir, 'app/node_modules/x.js'), '');
  await symlink('/etc/passwd', join(dir, 'app/link'));
  return dir;
}

const image = (dir: string) =>
  Template({ fileContextPath: dir })
    .fromPythonImage('3.13')
    .setEnvs({ GREETING: 'a "b" $c' })
    .setUser('app')
    .aptInstall('ffmpeg')
    .pipInstall(['pandas==2.3.0', "it's"])
    .copy('app', '/srv/app')
    .setStartCmd('python /srv/app/run.py', 'true');

test('a template renders its steps, users and files', async (t) => {
  const dir = await context();
  t.after(() => rm(dir, { recursive: true }));
  const got = await image(dir).render();
  assert.equal(
    got.dockerfile,
    [
      'FROM python:3.13-slim',
      'ENV GREETING="a \\"b\\" \\$c"',
      'USER root',
      'RUN ["/bin/sh","-c","apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends ffmpeg && rm -rf /var/lib/apt/lists/*"]',
      'USER app',
      'RUN ["/bin/sh","-c","pip install --no-cache-dir pandas==2.3.0 \'it\'\\\\\'\'s\'"]',
      'COPY ["context/app","/srv/app"]',
      '',
    ].join('\n'),
  );
  assert.deepEqual(got.files.map((f) => f.path), ['context/app/run.py']);
  // tests/test_template.py pins the same name.
  assert.equal(got.name, 'img-d6b06aa8ab672cda725cee9f');
  assert.notEqual((await image(dir).runCmd('true').render()).name, got.name);
});

test('a template is built once, then reused', async (t) => {
  const dir = await context();
  t.after(() => rm(dir, { recursive: true }));
  let polls = 0;
  let built = false;
  const f = fake((c) => {
    if (c.method === 'PUT') return { status: 201, body: { app: 'sbt-1' } };
    if (c.method === 'POST' && c.path === '/v1/apps/sbt-1/deployments') {
      built = true;
      return { status: 202, body: { id: 'dep-1' } };
    }
    if (!built) return { status: 404, body: { code: 'sandbox_template_not_found' } };
    const status = ++polls > 1 ? 'live' : 'building';
    return { status: 200, body: { ready: status === 'live', build: { id: 'dep-1', status } } };
  });
  const name = await ensureTemplate(image(dir), f.opts);
  assert.match(name, /^img-[0-9a-f]{24}$/);
  const upload = Buffer.from(f.calls.find((c) => c.method === 'POST')!.body as Uint8Array);
  const start = upload.indexOf('application/gzip\r\n\r\n') + 20;
  const tar = gunzipSync(upload.subarray(start, upload.lastIndexOf('\r\n--gregale-')));
  assert.equal(tar.subarray(0, 10).toString(), 'Dockerfile');
  assert.ok(tar.includes('print("hi")') && !tar.includes('TOKEN=secret'));
  assert.equal(tar.length % 512, 0);
  assert.equal(await ensureTemplate(image(dir), f.opts), name);
  assert.equal(f.calls.filter((c) => c.method === 'POST').length, 1);
});

test('a failed build says why', async () => {
  const f = fake((c) => {
    if (c.method === 'PUT') return { status: 200, body: { app: 'sbt-1' } };
    if (c.method === 'POST') return { status: 202, body: { id: 'dep-2' } };
    return { status: 200, body: { ready: true, build: { id: 'dep-2', status: 'failed', error: 'no such package' } } };
  });
  await assert.rejects(Template.build(Template().aptInstall('nope'), 'mine', f.opts), /no such package/);
});

test('copy refuses paths outside the context and patterns', () => {
  assert.throws(() => Template().copy('../x', '/x'), InvalidArgumentError);
  assert.throws(() => Template().copy('/etc/passwd', '/x'), InvalidArgumentError);
  assert.throws(() => Template().copy('*.py', '/x'), InvalidArgumentError);
  assert.throws(() => Template().fromImage('a\nRUN id'), InvalidArgumentError);
});
