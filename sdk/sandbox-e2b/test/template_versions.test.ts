// adr: 20270102090000 §1 — tags name a template's builds: what a tagged
// build, an untagged one and a roll back each leave the plain name starting.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { InvalidArgumentError, NotFoundError, Template } from '../src/index.js';

const ROOT = '/v1/sandbox-templates/web';
const buildId = (n: number) => `0b0e6a1c-2f6a-4c8e-9d43-${String(n).padStart(12, '0')}`;

/** One template, with the API's tag rules; a build is live at once. */
function setup() {
  const builds: string[] = [];
  const tags = new Map<string, string>();
  const log: string[] = [];
  const info = () => ({
    name: 'web', app: 'sbt-1', ready: builds.length > 0,
    ...(builds.length ? { build: { id: builds.at(-1), status: 'live' } } : {}),
    ...(tags.size ? { tags: [...tags].sort().map(([tag, build_id]) => ({ tag, build_id, updated_at: '2027-01-02T00:00:00Z' })) } : {}),
  });
  const answer = async (input: string | URL | Request, init: RequestInit = {}): Promise<Response> => {
    const { pathname: path } = new URL(String(input));
    const method = init.method ?? 'GET';
    if (method === 'POST') {
      builds.push(buildId(builds.length + 1));
      log.push('build');
      return Response.json({ id: builds.at(-1) }, { status: 202 });
    }
    if (path === `${ROOT}/builds`) return Response.json({ items: [...builds].reverse().map((id) => ({ id, available: true, tags: [] })) });
    if (path === ROOT) return method === 'GET' && !builds.length ? Response.json({ code: 'sandbox_template_not_found' }, { status: 404 }) : Response.json(info());
    const tag = path.slice(`${ROOT}/tags/`.length);
    log.push(`${method} ${tag}`);
    if (method === 'DELETE') return tags.delete(tag) ? new Response(null, { status: 204 }) : Response.json({ code: 'sandbox_template_version_not_found' }, { status: 404 });
    const build = JSON.parse(String(init.body)).build_id ?? builds.at(-1);
    tags.set(tag, build);
    return Response.json({ tag, build_id: build, updated_at: '2027-01-02T00:00:00Z' });
  };
  const opts = { apiKey: 'key-1', apiBase: 'https://api.gregale.test', fetch: answer as typeof fetch, pollMs: 1 };
  return { log, tags, opts, starts: (v = 'default') => tags.get(v) ?? (v === 'default' ? builds.at(-1) : undefined) };
}

const image = () => Template().fromImage('alpine');

test('a tagged build leaves what the plain name starts; an untagged one is it', async () => {
  const s = setup();
  await Template.build(image(), 'web', s.opts);
  assert.deepEqual(s.log, ['build']);
  const info = await Template.build(image(), 'web:v2', { ...s.opts, tags: ['next'] });
  // The plain name was kept before the build could go live.
  assert.deepEqual(s.log.slice(1), ['PUT default', 'build', 'PUT v2', 'PUT next']);
  assert.deepEqual([s.starts(), s.starts('v2'), s.starts('next')], [buildId(1), buildId(2), buildId(2)]);
  assert.deepEqual(info.tags?.map((t) => t.tag), ['default', 'next', 'v2']);
  await Template.build(image(), 'web', s.opts);
  assert.equal(s.starts(), buildId(3));
  assert.equal(s.tags.has('default'), false);
  assert.deepEqual((await Template.listBuilds('web', s.opts)).map((b) => b.id), [buildId(3), buildId(2), buildId(1)]);
});

test('tags are assigned, removed and read', async () => {
  const s = setup();
  await Template.build(image(), 'web:v1', s.opts);
  assert.deepEqual(s.log, ['build', 'PUT v1']);
  await Template.build(image(), 'web', s.opts);
  assert.deepEqual(await Template.assignTags('web:v1', 'default', s.opts), { buildId: buildId(1), tags: ['default'] });
  assert.equal(s.starts(), buildId(1));
  assert.equal((await Template.assignTags('web', ['prod', 'stable'], s.opts)).buildId, buildId(1));
  assert.equal((await Template.assignTags(`web:${buildId(2)}`, 'prod', s.opts)).buildId, buildId(2));
  assert.deepEqual((await Template.getTags('web', s.opts)).map((t) => [t.tag, t.buildId]),
    [['default', buildId(1)], ['prod', buildId(2)], ['stable', buildId(1)], ['v1', buildId(1)]]);
  await Template.removeTags('web', ['prod', 'gone'], s.opts);
  assert.equal(s.tags.has('prod'), false);
  await assert.rejects(Template.assignTags('web:v9', 'prod', s.opts), NotFoundError);
  for (const tag of ['a b', '', '.x', buildId(1)]) await assert.rejects(Template.assignTags('web', tag, s.opts), InvalidArgumentError);
});
