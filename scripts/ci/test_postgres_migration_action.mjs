import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { cpSync, mkdtempSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { after, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { gzipSync } from 'node:zlib';

const root = fileURLToPath(new URL('../../', import.meta.url));
const actionPath = '.github/actions/postgres-migration-check';
const temp = mkdtempSync(join(tmpdir(), 'postgres-migration-action-'));
const release = join(temp, 'downloaded action');
const consumer = join(temp, 'consumer checkout');
const deploy = join(release, '.github/actions/deploy');
const sums = join(release, 'SHA256SUMS');
const output = join(temp, 'outputs');
const summary = join(temp, 'summary');
const eventPath = join(temp, 'event.json');
const calls = join(temp, 'calls');
const app = 'checkout';
const base = 'a'.repeat(40);
const head = 'b'.repeat(40);
const other = 'c'.repeat(40);
const number = 42;
const token = 'fp_live_fixture_migration_secret';
const runID = '3226f622-5923-4b47-b5f6-b1a645274070';
const repo = { id: 12345, full_name: 'acme/shop' };
const pair = { app, base_sha: base, head_sha: head };
const hosted = { ...pair, pr: number, status: 'passed', run: { ...pair, run_id: runID } };
const ready = { ...pair, status: 'ready', new_migrations: 1, findings: [],
  traffic_setup: { status: 'enabled' } };
const pass = { ...hosted, readiness: { passed: true, status: 'passed', code: 'rehearsal_passed' } };
const event = {
  number,
  pull_request: { number, draft: false, state: 'open', base: { sha: base, repo }, head: { sha: head, repo } },
};

mkdirSync(consumer, { recursive: true });
mkdirSync(join(deploy, 'bin'), { recursive: true });
mkdirSync(join(deploy, 'src'), { recursive: true });
cpSync(join(root, actionPath), join(release, actionPath), { recursive: true });
cpSync(join(root, '.github/actions/deploy/src/cli.sh'), join(deploy, 'src/cli.sh'));
const fixture = readFileSync(join(root, 'scripts/ci/fixtures/postgres_migration_fake_gregale.cjs'));
const packed = gzipSync(fixture);
const packedDigest = createHash('sha256').update(packed).digest('hex');
const checksum = createHash('sha256').update(fixture).digest('hex') + '  gregale\n';
writeFileSync(join(deploy, 'bin/gregale.gz'), packed);
writeFileSync(sums, checksum);
after(() => rmSync(temp, { recursive: true, force: true }));

function run(phase, fixtureResponse, overrides = {}, payload = event, expectedCalls = [phase === 'gate' ? 'status' : phase]) {
  writeFileSync(eventPath, JSON.stringify(payload));
  for (const path of [output, summary, calls]) writeFileSync(path, '');
  const result = spawnSync(process.execPath, [join(release, actionPath, 'src/check.mjs'), phase], {
    cwd: consumer,
    env: {
      ...process.env,
      INPUT_APP: app, INPUT_ROOT: 'apps/checkout', INPUT_REQUIRE_TRAFFIC_PASS: 'false',
      INPUT_API_KEY: token, INPUT_TIMEOUT: '7m30s',
      GITHUB_OUTPUT: output, GITHUB_STEP_SUMMARY: summary, GITHUB_EVENT_NAME: 'pull_request',
      GITHUB_REPOSITORY_ID: String(repo.id), GITHUB_EVENT_PATH: eventPath,
      GITHUB_WORKSPACE: consumer, GITHUB_SHA: other, RUNNER_TEMP: temp,
      ACTION_FIXTURE_RESPONSE: JSON.stringify(fixtureResponse), ACTION_FIXTURE_TOKEN: token, ACTION_FIXTURE_CALLS: calls,
      GREGALE_TOKEN: 'runner-credential', FAAS_TOKEN: 'legacy-runner-credential',
      GREGALE_API_URL: 'https://runner.example.test',
      ...overrides,
    },
    encoding: 'utf8',
  });
  const text = readFileSync(output, 'utf8');
  const markdown = readFileSync(summary, 'utf8');
  const values = text.trimEnd().split('\n').map((line) => line.split(/=(.*)/s, 2));
  assert.deepEqual(values.map(([key]) => key), ['status', 'code', 'next_action', 'run_id', 'replay_args', 'fix_suggestions'], result.stderr);
  const fields = Object.fromEntries(values);
  assert.deepEqual(readFileSync(calls, 'utf8').trim().split('\n').filter(Boolean), expectedCalls);
  assert.ok(fields.next_action, text);
  for (const stream of [text, markdown, result.stdout, result.stderr]) {
    assert.ok(!stream.includes(token) && !stream.includes('runner-credential'));
  }
  return { exit: result.status, ...fields, summary: markdown };
}

test('preflight reads the event pair without access to runner or Action credentials', () => {
  const result = run('preflight', { stdout: ready });
  assert.equal(result.status, 'ready');
  assert.equal(result.exit, 0);
  assert.equal(result.summary, '');
});

test('a setup-only PR skips successfully, but missing enrollment or invalid setup blocks', () => {
  const noMigrations = { ...ready, status: 'skipped', new_migrations: 0,
    findings: [{ code: 'no_new_migrations' }],
    traffic_setup: { status: 'pending_base_merge', next_action: 'Merge the traffic setup.' } };
  const skipped = run('preflight', { stdout: noMigrations }, { INPUT_REQUIRE_TRAFFIC_PASS: 'true', INPUT_API_KEY: '' });
  assert.equal(skipped.exit, 0);
  assert.equal(skipped.status, 'skipped');
  assert.equal(skipped.code, 'no_new_migrations');
  assert.equal(skipped.next_action, 'Merge the traffic setup.');
  for (const stdout of [
    { ...noMigrations, findings: [{ code: 'repository_not_opted_in', next_action: 'Enroll the app.' }] },
    { ...noMigrations, traffic_setup: { status: 'invalid', code: 'invalid_migration_traffic_workload',
      next_action: 'Fix the traffic setup.', path: 'apps/checkout/<script>.json' } },
    { ...ready, traffic_setup: { status: 'disabled', code: 'traffic_workload_missing', next_action: 'Configure traffic.' } },
  ]) {
    const result = run('preflight', { stdout }, { INPUT_REQUIRE_TRAFFIC_PASS: 'true' });
    assert.equal(result.exit, 1);
    assert.equal(result.status, 'blocked');
    assert.ok(!result.summary.includes('<script>'));
  }
});

test('reports missing Git objects and rejects a successful report for another pair', () => {
  const localFailure = run('preflight', { exit: 1, stdout: { app, status: 'blocked',
    findings: [{ code: 'local_ref_unavailable', next_action: 'Fetch the missing commit.' }] } });
  assert.equal(localFailure.code, 'local_ref_unavailable');
  assert.equal(localFailure.exit, 1);
  const mismatch = run('preflight', { stdout: { ...ready, head_sha: other } });
  assert.equal(mismatch.code, 'invalid_preflight_report');
  assert.equal(mismatch.exit, 1);
});

test('rejects unsupported, fork, and draft events before running the CLI', () => {
  assert.equal(run('preflight', {}, { GITHUB_EVENT_NAME: 'pull_request_target' }, event, []).code, 'pull_request_event_required');
  const fork = structuredClone(event);
  fork.pull_request.head.repo.id++;
  assert.equal(run('preflight', {}, {}, fork, []).code, 'repository_not_eligible');
  const draft = structuredClone(event);
  draft.pull_request.draft = true;
  assert.equal(run('preflight', {}, {}, draft, []).code, 'pull_request_inactive');
  assert.equal(run('gate', {}, { INPUT_API_KEY: '' }, event, []).code, 'postgres_read_credential_required');
});

test('passes only the requested gate and emits its exact run ID', () => {
  for (const traffic of [false, true]) {
    const code = traffic ? 'traffic_budget_passed' : 'rehearsal_passed';
    const stdout = { ...pass, readiness: { ...pass.readiness, code } };
    const result = run('gate', { stdout }, { INPUT_REQUIRE_TRAFFIC_PASS: String(traffic) });
    assert.equal(result.exit, 0);
    assert.equal(result.status, 'passed');
    assert.equal(result.code, code);
    assert.equal(result.run_id, runID);
    assert.ok(result.summary.includes(base) && result.summary.includes(head));
  }
  assert.equal(run('gate', { stdout: pass }, { INPUT_REQUIRE_TRAFFIC_PASS: 'true' }).exit, 1);
  assert.equal(run('gate', { stdout: { ...pass, run: { ...pass.run, head_sha: other } } }).run_id, '');
});

test('reports traffic failures without trusting a top-level passing rehearsal', () => {
  const trafficBudget = { status: 'failed', code: 'traffic_lock_timeout', operation: 'write', limit_ms: 500,
    path: 'apps/checkout/migrations/002.sql', next_action: `Review the locking behavior.\nstatus=passed ${token}` };
  const result = run('gate', { exit: 1, stdout: { ...hosted, app_root: "apps/jane's & checkout",
    run: { ...hosted.run, status: 'passed', tested_postgres_major: 17 }, traffic_budget: trafficBudget,
    readiness: { passed: false, status: 'failed', code: trafficBudget.code } } }, { INPUT_REQUIRE_TRAFFIC_PASS: 'true' });
  assert.equal(result.exit, 1);
  assert.equal(result.status, 'failed');
  assert.equal(result.code, 'traffic_lock_timeout');
  assert.equal(result.run_id, runID);
  assert.match(result.summary, /002\.sql/);
  assert.match(result.summary, /500 ms lock timeout/);
  assert.match(result.next_action, /\[redacted\]/);
  assert.deepEqual(JSON.parse(result.replay_args), ['postgres', 'migration', 'replay', '--root', "apps/jane's & checkout",
    '--base-ref', base, '--head-ref', head, '--major', '17', '--json', '--require-traffic-pass']);
  assert.ok(result.summary.includes(`--root 'apps/jane'"'"'s &amp; checkout'`));
});

test('shows per-file coverage and pins replay when a later file blocks writes', () => {
  const first = { path: 'apps/checkout/migrations/002.sql', status: 'passed', code: 'traffic_budget_passed' };
  const second = { path: 'apps/checkout/migrations/<later>.sql', status: 'failed', code: 'traffic_lock_timeout' };
  const budget = { ...second, operation: 'write', limit_ms: 500, next_action: 'Review the locking behavior.' };
  const coverage = { mode: 'all_flagged', probe_limit: 4, files: [first, { ...second, budget }] };
  const preflightResult = run('preflight', { stdout: { ...ready, traffic_coverage: {
    ...coverage, files: coverage.files.map(({ path }) => ({ path, status: 'scheduled', code: 'traffic_probe_scheduled' })),
  } } });
  assert.match(preflightResult.summary, /002\.sql<\/code> · scheduled/);
  const strict = { ...hosted, app_root: 'apps/checkout', run: { ...hosted.run, status: 'passed', tested_postgres_major: 16 },
    traffic_setup: { status: 'enabled', coverage: 'all_flagged' },
    traffic_coverage: coverage, traffic_budget: budget, readiness: { passed: false, status: 'failed', code: budget.code } };
  const options = { INPUT_REQUIRE_TRAFFIC_PASS: 'true' };
  const result = run('gate', { exit: 1, stdout: strict }, options);
  assert.equal(result.exit, 1);
  assert.equal(result.code, 'traffic_lock_timeout');
  assert.match(result.summary, /002\.sql<\/code> · passed/);
  assert.match(result.summary, /&lt;later&gt;\.sql<\/code> · failed/);
  assert.ok(JSON.parse(result.replay_args).includes('--require-traffic-pass'));
  const missing = run('gate', { stdout: { ...strict, traffic_coverage: undefined,
    readiness: { passed: true, status: 'passed', code: 'traffic_budget_passed' } } }, options);
  assert.equal(missing.exit, 1);
  assert.equal(missing.status, 'insufficient_evidence');
});

test('suggests SQL replay only for matching failed evidence with a known root and major', () => {
  const evidence = { ...hosted, status: 'failed', app_root: '.',
    run: { ...hosted.run, status: 'failed', step: 'candidate_migrations', code: 'sql_failed', tested_postgres_major: 16 },
    readiness: { passed: false, status: 'failed', code: 'sql_failed' } };
  const verified = run('gate', { exit: 1, stdout: evidence });
  assert.deepEqual(JSON.parse(verified.replay_args), ['postgres', 'migration', 'replay', '--root', '.',
    '--base-ref', base, '--head-ref', head, '--major', '16', '--json']);
  for (const variant of [
    { ...evidence, run: { ...evidence.run, tested_postgres_major: undefined } },
    { ...evidence, run: { ...evidence.run, step: 'prepare' } },
    { ...evidence, run: { ...evidence.run, head_sha: other } },
    { ...evidence, app_root: undefined },
    { ...evidence, app_root: '../checkout' },
  ]) {
    const result = run('gate', { exit: 1, stdout: variant });
    assert.equal(result.replay_args, '');
    assert.ok(!result.summary.includes('Replay locally'));
  }
});

test('does not pass a moved pair, a hosted skip, or a timeout', () => {
  for (const [stdout, exit, status, code, expectedRun] of [
    [{ ...hosted, base_sha: other, run: { ...hosted.run, base_sha: other },
      readiness: { passed: false, status: 'stale', code: 'commit_pair_changed' } }, 1, 'stale', 'commit_pair_changed', ''],
    [{ ...hosted, readiness: { passed: false, status: 'skipped', code: 'no_new_migrations' } }, 1, 'blocked', 'no_new_migrations', runID],
    [{ app, pr: number, readiness: { passed: false, status: 'unverified', code: 'rehearsal_status_unobserved' },
      wait: { status: 'timed_out', code: 'rehearsal_wait_timeout' } }, 3, 'timed_out', 'rehearsal_wait_timeout', ''],
  ]) {
    const result = run('gate', { stdout, exit });
    assert.equal(result.exit, 1);
    assert.equal(result.status, status);
    assert.equal(result.code, code);
    assert.equal(result.run_id, expectedRun);
  }
});

test('keeps only the typed code from API errors and rejects an altered cached binary', () => {
  const result = run('gate', { exit: 2, stderr: `Progress...\n${JSON.stringify({ code: 'insufficient_scope', detail: token })}` });
  assert.equal(result.status, 'error');
  assert.equal(result.code, 'insufficient_scope');
  const cached = join(temp, `gregale-cli-${packedDigest.slice(0, 16)}`, 'gregale');
  try {
    writeFileSync(cached, 'altered cached binary');
    assert.equal(run('preflight', {}, {}, event, []).code, 'bundled_cli_unavailable');
  } finally {
    rmSync(cached, { force: true });
  }
});

test('publishes commit-pinned fix metadata only for a matching measured index advisory', () => {
  const file = 'apps/checkout/migrations/042.sql';
  const preview = ['postgres', 'migration', 'suggest', '--root', 'apps/checkout', '--base-ref', base,
    '--head-ref', head, '--file', file, '--json'];
  const verify = [...preview, '--verify', '--major', '16'];
  const budget = { path: file, status: 'failed', code: 'traffic_lock_timeout', operation: 'write',
    limit_ms: 500, next_action: 'Review the migration.' };
  const hint = { path: file, line: 4, finding_code: 'index_build_blocks_writes', code: 'review_concurrent_index',
    preview_args: preview, verify_args: verify };
  const report = { ...hosted, app_root: 'apps/checkout',
    run: { ...hosted.run, status: 'passed', tested_postgres_major: 16 },
    readiness: { passed: false, status: 'failed', code: budget.code }, traffic_budget: budget, fix_suggestions: [hint] };
  const options = { INPUT_REQUIRE_TRAFFIC_PASS: 'true' };
  const result = run('gate', { exit: 1, stdout: report }, options);
  assert.deepEqual(JSON.parse(result.fix_suggestions), [{ ...hint,
    prerequisites: ['nontransactional_runner', 'ordinary_nonpartitioned_table', 'base_traffic_workload'] }]);
  assert.match(result.summary, /042\.sql<\/code> line 4/);
  assert.match(result.summary, /postgres migration suggest/);
  for (const stdout of [
    { ...report, run: { ...report.run, head_sha: other } },
    { ...report, traffic_budget: { ...budget, path: 'apps/checkout/migrations/123.sql' } },
    { ...report, fix_suggestions: [{ ...hint, verify_args: [...verify, '--unexpected'] }] },
  ]) {
    assert.equal(run('gate', { exit: 1, stdout }, options).fix_suggestions, '[]');
  }
});

test('blocks on the named case and hands off an exact case-specific replay', () => {
  const names = ['checkout', 'inventory-sync'];
  const file = 'apps/checkout/migrations/042.sql';
  const passBudget = { status: 'passed', code: 'traffic_budget_passed' };
  const failBudget = { status: 'failed', code: 'traffic_lock_timeout', operation: 'write', limit_ms: 500,
    path: file, next_action: 'Review the migration locking behavior.' };
  const cases = [{ name: names[0], path: file, status: 'passed', budget: passBudget },
    { name: names[1], path: file, status: 'failed', budget: failBudget }];
  const baseReport = { ...hosted, app_root: 'apps/checkout',
    run: { ...hosted.run, status: 'passed', tested_postgres_major: 16 },
    traffic_setup: { status: 'enabled', workloads: names } };
  const options = { INPUT_REQUIRE_TRAFFIC_PASS: 'true' };
  const report = { ...baseReport, traffic_workloads: cases, traffic_budget: { ...failBudget, workload: names[1] },
    readiness: { passed: false, status: 'failed', code: failBudget.code } };
  const result = run('gate', { exit: 1, stdout: report }, options);
  assert.equal(result.status, 'failed');
  assert.equal(result.code, 'traffic_lock_timeout');
  assert.match(result.summary, /Workload <code>checkout<\/code> · passed/);
  assert.match(result.summary, /Workload <code>inventory-sync<\/code> · failed/);
  assert.deepEqual(JSON.parse(result.replay_args), ['postgres', 'migration', 'replay', '--root', 'apps/checkout',
    '--base-ref', base, '--head-ref', head, '--major', '16', '--json', '--require-traffic-pass', '--workload', 'inventory-sync']);
  const missing = run('gate', { stdout: { ...baseReport, traffic_workloads: cases.slice(0, 1),
    readiness: { passed: true, status: 'passed', code: passBudget.code } } }, options);
  assert.equal(missing.exit, 1);
  assert.equal(missing.status, 'insufficient_evidence');
  const schedule = run('preflight', { stdout: { ...ready, traffic_workloads: names.map((name) => ({ name, path: file, status: 'scheduled' })) } }, options);
  assert.match(schedule.summary, /Workload <code>inventory-sync<\/code> · scheduled/);
});

test('reports staged column guidance without publishing migration SQL', () => {
  const file = 'apps/checkout/migrations/042.sql';
  const preview = ['postgres', 'migration', 'suggest', '--root', 'apps/checkout', '--base-ref', base,
    '--head-ref', head, '--file', file, '--json'];
  const verify = [...preview, '--verify', '--major', '16'];
  const finding = { path: file, line: 2, code: 'column_type_change_may_rewrite' };
  const stages = ['expand', 'dual_write', 'backfill', 'validate', 'switch_reads', 'retire']
    .map((id) => ({ id, action: 'Review the stage', checks: ['Run both release checks'], sql: 'PRIVATE SQL' }));
  const hint = { path: file, line: 2, code: 'review_staged_column_type_change', finding_code: finding.code,
    preview_args: preview, verify_args: verify, stages };
  const report = { ...hosted, app_root: 'apps/checkout',
    run: { ...hosted.run, status: 'passed', tested_postgres_major: 16 },
    readiness: { passed: true, code: 'rehearsal_passed', status: 'passed' },
    lock_risks: [finding], fix_suggestions: [hint] };
  const result = run('gate', { stdout: report });
  assert.equal(result.status, 'passed');
  assert.match(result.summary, /Review a staged column widening plan/);
  assert.match(result.summary, /<code>backfill<\/code>/);
  assert.doesNotMatch(result.summary + result.fix_suggestions, /PRIVATE SQL/);
  const [fix] = JSON.parse(result.fix_suggestions);
  assert.deepEqual(fix.verify_args, verify);
  assert.equal(fix.blockers[0].code, 'column_widening_local_review_required');
  assert.deepEqual(fix.stages.map(({ id }) => id), stages.map(({ id }) => id));
  const unrelated = run('gate', { stdout: { ...report, lock_risks: [] } });
  assert.equal(unrelated.fix_suggestions, '[]');
});

const writerFile = "apps/jane's & checkout/migrations/003.sql";
const writerRoot = "apps/jane's & checkout";
const writerRunID = '9926f622-5923-4b47-b5f6-b1a645274070';
const writerRequired = { INPUT_REQUIRE_WRITER_PASS: 'true', INPUT_WRITER_MIGRATION: writerFile };
const writerPassing = {
  ...hosted, app_root: writerRoot, run: { ...hosted.run, status: 'passed', tested_postgres_major: 16 },
  writer_compatibility: {
    status: 'passed', code: 'writer_cases_passed', path: writerFile,
    fixture_path: writerRoot + '/rehearsal/writers/003.json', run_id: writerRunID, postgres_major: 16,
    cases: [{ name: 'checkout', status: 'passed', code: 'writer_case_passed', rows_affected: 1 }],
  },
  readiness: { passed: true, status: 'passed', code: 'writer_cases_passed' },
};

test('writer gate requires one explicit file and confirms the exact hosted case evidence', () => {
  assert.equal(run('preflight', {}, { ...writerRequired, INPUT_WRITER_MIGRATION: '' }, event, []).code, 'invalid_writer_migration');
  assert.equal(run('gate', {}, { ...writerRequired, INPUT_WRITER_MIGRATION: '../migrations/003.sql' }, event, []).code, 'invalid_writer_migration');
  assert.equal(run('gate', {}, { ...writerRequired, INPUT_REQUIRE_WRITER_PASS: 'false' }, event, []).code, 'invalid_writer_migration');
  assert.equal(run('gate', {}, { ...writerRequired, INPUT_REQUIRE_WRITER_PASS: 'yes' }, event, []).code, 'invalid_writer_mode');
  const result = run('gate', { stdout: writerPassing }, writerRequired);
  assert.equal(result.exit, 0);
  assert.equal(result.code, 'writer_cases_passed');
  assert.ok(result.summary.includes(writerRunID));
  assert.ok(result.summary.includes('checkout</code> · passed'));
  for (const badWriter of [
    null,
    { ...writerPassing.writer_compatibility, path: writerRoot + '/migrations/004.sql' },
    { ...writerPassing.writer_compatibility, run_id: runID },
    { ...writerPassing.writer_compatibility, cases: [] },
    { ...writerPassing.writer_compatibility, cases: [{ name: 'checkout', status: 'passed', code: 'writer_case_passed', rows_affected: 0 }] },
  ]) {
    const invalid = run('gate', { stdout: { ...writerPassing, writer_compatibility: badWriter } }, writerRequired);
    assert.equal(invalid.exit, 1);
    assert.equal(invalid.code, 'writer_rehearsal_evidence_invalid');
  }
  assert.equal(run('gate', { stdout: writerPassing }, { ...writerRequired, INPUT_REQUIRE_TRAFFIC_PASS: 'true' }).code, 'traffic_budget_unavailable');
  assert.equal(run('gate', { stdout: { ...writerPassing, traffic_budget: { status: 'passed', code: 'traffic_budget_passed' } } },
    { ...writerRequired, INPUT_REQUIRE_TRAFFIC_PASS: 'true' }).exit, 0);
  const stale = run('gate', { stdout: { ...writerPassing, run: { ...writerPassing.run, head_sha: other } } }, writerRequired);
  assert.equal(stale.exit, 1);
  assert.equal(stale.replay_args, '');
  assert.ok(!stale.summary.includes(writerRunID));
});

test('writer gate reports a failed case and reproduces only the exact pinned command', () => {
  const args = ['postgres', 'migration', 'suggest', '--root', writerRoot, '--base-ref', base, '--head-ref', head,
    '--file', writerFile, '--verify', '--major', '16', '--writer-case', 'legacy-writer', '--json'];
  const failed = {
    ...writerPassing, readiness: { passed: false, status: 'failed', code: 'writer_cases_failed' },
    writer_compatibility: {
      ...writerPassing.writer_compatibility, status: 'failed', code: 'writer_cases_failed',
      cases: [{ name: 'legacy-writer', status: 'failed', code: 'writer_parity_mismatch', check: 'parity', verify_args: args }],
    },
  };
  const result = run('gate', { exit: 1, stdout: failed }, writerRequired);
  assert.equal(result.exit, 1);
  assert.equal(result.code, 'writer_cases_failed');
  assert.deepEqual(JSON.parse(result.replay_args), args);
  assert.match(result.summary, /legacy-writer<\/code> · failed.*writer_parity_mismatch.*parity/);
  assert.ok(result.summary.includes('gregale postgres migration suggest'));
  assert.ok(result.summary.includes("apps/jane'\"'\"'s &amp; checkout"));
  failed.writer_compatibility.cases[0].verify_args = [...args, token];
  assert.equal(run('gate', { exit: 1, stdout: failed }, writerRequired).replay_args, '');
  failed.writer_compatibility.cases[0].code = 'writer_' + token;
  const redacted = run('gate', { exit: 1, stdout: failed }, writerRequired);
  assert.equal(redacted.replay_args, '');
  assert.ok(!redacted.summary.includes('legacy-writer'));
  const pending = { ...writerPassing, wait: { code: 'rehearsal_wait_timeout' },
    readiness: { passed: false, status: 'pending', code: 'writer_rehearsal_running' },
    writer_compatibility: { ...writerPassing.writer_compatibility, status: 'pending', code: 'writer_rehearsal_running', cases: [] } };
  const timed = run('gate', { exit: 3, stdout: pending }, writerRequired);
  assert.equal(timed.status, 'timed_out');
  assert.match(timed.next_action, /writer rehearsal is still pending/);
  assert.equal(timed.replay_args, '');
});
