#!/usr/bin/env node
const assert = require('node:assert/strict');
const { appendFileSync, readFileSync, realpathSync } = require('node:fs');

const env = process.env;
const fixture = JSON.parse(env.ACTION_FIXTURE_RESPONSE);
const event = JSON.parse(readFileSync(env.GITHUB_EVENT_PATH, 'utf8'));
const { base, head } = event.pull_request;
const phase = process.argv[6];
appendFileSync(env.ACTION_FIXTURE_CALLS, phase + '\n');
assert.equal(process.cwd(), realpathSync(env.GITHUB_WORKSPACE));
assert.equal(env.INPUT_API_KEY, undefined);
assert.equal(env.FAAS_TOKEN, undefined);
if (phase === 'preflight') {
  assert.equal(env.GREGALE_TOKEN, undefined);
  assert.deepEqual(process.argv.slice(2), ['--non-interactive', '--json', 'postgres', 'migration',
    'preflight', '--app', env.INPUT_APP, '--root', env.INPUT_ROOT ?? '.',
    '--base-ref', base.sha, '--head-ref', head.sha]);
} else {
  assert.equal(env.GREGALE_TOKEN, env.ACTION_FIXTURE_TOKEN);
  assert.equal(env.GREGALE_API_URL, 'https://api.gregale.dev');
  const flags = [];
  if (env.INPUT_REQUIRE_TRAFFIC_PASS === 'true') flags.push('--require-traffic-pass');
  if (env.INPUT_REQUIRE_WRITER_PASS === 'true') flags.push('--require-writer-pass', '--writer-migration', env.INPUT_WRITER_MIGRATION);
  if (!flags.length) flags.push('--require-pass');
  assert.deepEqual(process.argv.slice(2), ['--non-interactive', '--json', 'postgres', 'migration',
    'status', '--app', env.INPUT_APP, '--pr', String(event.number), '--base-sha', base.sha, '--head-sha', head.sha,
    ...flags, '--wait', '--timeout', env.INPUT_TIMEOUT ?? '5m']);
}
if (fixture.stdout) console.log(JSON.stringify(fixture.stdout));
if (fixture.stderr) console.error(fixture.stderr);
process.exitCode = fixture.exit ?? 0;
