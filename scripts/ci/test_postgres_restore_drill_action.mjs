import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { cpSync, mkdtempSync, mkdirSync, readFileSync, realpathSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { gzipSync } from 'node:zlib';

const actionPath = '.github/actions/postgres-restore-drill-check';
const cliHelper = '.github/actions/deploy/src/cli.sh';
const database = '51942b2f-7d08-4d07-ac6e-b973fe20dfae';
const otherDatabase = '49121775-3a37-445a-9558-63484f0c9852';
const revision = '60f67df8-8b56-4e98-aae6-d3675b459e07';
const changed = '62ad476e-d73e-4bb7-955a-78ebe8061122';
const runID = 'e5c950ab-eb61-4a49-8ea9-2c5b35aa4f61';
const key = 'fp_live_fixture_restore_drill_secret';

const fresh = {
  source_database_id: database, passed: true, status: 'passed', code: 'restore_drill_fresh',
  require_scheduled_checks: true, expected_schedule_revision: revision, observed_schedule_revision: revision,
  max_age_seconds: 172800, check_age_seconds: 3600, latest_attempt: { run_id: runID },
  detail: key, run_now_command_args: ['private receipt data'],
};

const fakeCLI = [
  '#!/usr/bin/env node',
  'const fs = require("node:fs");',
  'const env = process.env;',
  'fs.writeFileSync(env.FIXTURE_CALL, JSON.stringify({ args: process.argv.slice(2),',
  '  usingActionKey: env.GREGALE_TOKEN === env.FIXTURE_KEY, unsafeEnv: Boolean(env.FAAS_TOKEN || env.INPUT_API_KEY),',
  '  api: env.GREGALE_API_URL, cwd: process.cwd() }));',
  'const { stdout, stderr, exit } = JSON.parse(env.FIXTURE_RESPONSE);',
  'if (stdout) console.log(typeof stdout === "string" ? stdout : JSON.stringify(stdout));',
  'if (stderr) console.error(typeof stderr === "string" ? stderr : JSON.stringify(stderr));',
  'process.exitCode = exit ?? 0;',
].join('\n') + '\n';

function run(t, response, { inputs = {}, checksum = true, called = true } = {}) {
  const temp = mkdtempSync(join(realpathSync(tmpdir()), 'postgres-restore-drill-action-'));
  t.after(() => rmSync(temp, { recursive: true, force: true }));
  const release = join(temp, 'release bundle');
  const consumer = join(temp, 'consumer checkout');
  const bin = join(release, '.github/actions/deploy/bin');
  const action = join(release, actionPath);
  const outputs = join(temp, 'outputs');
  const summary = join(temp, 'summary');
  const call = join(temp, 'call');
  const receipt = join(consumer, 'evidence dir', 'verification.json');

  mkdirSync(join(consumer, 'evidence dir'), { recursive: true });
  mkdirSync(bin, { recursive: true });
  const source = new URL('../../', import.meta.url);
  cpSync(new URL(actionPath, source), action, { recursive: true });
  cpSync(new URL(cliHelper, source), join(release, cliHelper));
  writeFileSync(join(bin, 'gregale.gz'), gzipSync(fakeCLI));
  const digest = checksum ? createHash('sha256').update(fakeCLI).digest('hex') : '0'.repeat(64);
  writeFileSync(join(release, 'SHA256SUMS'), digest + '  gregale\n');
  writeFileSync(receipt, JSON.stringify({ private: 'private receipt data' }));
  for (const file of [outputs, summary, call]) writeFileSync(file, '');

  const result = spawnSync(process.execPath, [join(action, 'src/check.mjs')], {
    cwd: temp,
    env: {
      ...process.env, FIXTURE_CALL: call, FIXTURE_RESPONSE: JSON.stringify(response), FIXTURE_KEY: key,
      INPUT_DATABASE: database, INPUT_ORGANIZATION: 'acme', INPUT_MAX_AGE: '48h',
      INPUT_VERIFICATION_RECEIPT: 'evidence dir/verification.json', INPUT_API_KEY: key, INPUT_POLICY: '',
      RUNNER_TEMP: temp, GITHUB_WORKSPACE: consumer, GITHUB_OUTPUT: outputs, GITHUB_STEP_SUMMARY: summary,
      GREGALE_TOKEN: 'ambient-key', FAAS_TOKEN: 'ambient-legacy-key', GREGALE_API_URL: 'https://unused.example.test',
      ...inputs,
    },
    encoding: 'utf8',
  });
  assert.equal(result.error, undefined);
  const output = readFileSync(outputs, 'utf8');
  const fields = Object.fromEntries(output.trimEnd().split('\n').map(line => line.split(/=(.*)/s, 2)));
  assert.deepEqual(Object.keys(fields), ['status', 'code', 'report-file', 'report-id'], result.stderr);
  assert.match(fields['report-id'], /^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$/);
  const reportPath = fields['report-file'];
  assert.ok(reportPath.startsWith(temp + '/gregale-postgres-restore-drill-'));
  assert.equal(statSync(reportPath).mode & 0o777, 0o600);
  const reportText = readFileSync(reportPath, 'utf8');
  const report = JSON.parse(reportText);
  assert.equal(report.schema_version, 1);
  assert.equal(report.status, fields.status);
  assert.equal(report.code, fields.code);
  assert.equal(report.passed, result.status === 0);
  assert.ok(report.next_action);
  const markdown = readFileSync(summary, 'utf8');
  for (const text of [output, markdown, reportText, result.stdout, result.stderr]) {
    for (const privateText of [key, 'ambient-key', 'ambient-legacy-key', 'private receipt data']) {
      assert.ok(!text.includes(privateText), 'Action returned private content');
    }
  }
  const callText = readFileSync(call, 'utf8');
  if (called) {
    const invocation = JSON.parse(callText);
    const args = ['--non-interactive', '--json'];
    const org = inputs.INPUT_ORGANIZATION ?? 'acme';
    if (org) args.push('--org', org);
    args.push('postgres', 'drill', 'check');
    if (inputs.INPUT_POLICY) {
      args.push('--policy=' + join(consumer, inputs.INPUT_POLICY));
    } else {
      args.push(database, '--max-age=48h', '--verification-receipt=' + receipt);
    }
    assert.deepEqual(invocation.args, args);
    assert.equal(invocation.usingActionKey, true);
    assert.equal(invocation.unsafeEnv, false);
    assert.equal(invocation.api, 'https://api.gregale.dev');
    assert.equal(invocation.cwd, consumer);
  } else {
    assert.equal(callText, '');
  }
  return { exit: result.status, report, markdown, reportID: fields['report-id'] };
}

test('gates checking the same evidence publish distinct report IDs', t => {
  const first = run(t, { stdout: fresh });
  const second = run(t, { stdout: fresh });
  assert.equal(first.exit, 0);
  assert.equal(second.exit, 0);
  assert.notEqual(first.reportID, second.reportID);
});

test('uses the checksummed release bundle and publishes a live pass', t => {
  const { exit, report, markdown } = run(t, { stdout: fresh });
  assert.equal(exit, 0);
  assert.equal(report.status, 'passed');
  assert.equal(report.database_id, database);
  assert.equal(report.organization, 'acme');
  assert.equal(report.check_age_seconds, 3600);
  assert.equal(report.latest_run_id, runID);
  assert.match(markdown, new RegExp('Reviewed revision .*' + revision));
  assert.match(markdown, new RegExp('Live revision .*' + revision));
  assert.match(markdown, /Evidence age 3600 seconds/);
});

test('supports a personal database without an organization', t => {
  const { exit, report } = run(t, { stdout: fresh }, { inputs: { INPUT_ORGANIZATION: '' } });
  assert.equal(exit, 0);
  assert.equal(report.organization, undefined);
});

test('blocks stale evidence, schedule drift, and unavailable evidence', t => {
  for (const [status, code, current] of [
    ['stale', 'restore_drill_evidence_stale', revision],
    ['blocked', 'restore_drill_schedule_revision_changed', changed],
    ['unavailable', 'restore_drill_evidence_unavailable', ''],
  ]) {
    const stdout = { ...fresh, status, code, passed: false, observed_schedule_revision: current };
    if (status === 'stale') stdout.check_age_seconds = 180000;
    else delete stdout.check_age_seconds;
    const { exit, report, markdown } = run(t, { exit: 1, stdout });
    assert.equal(exit, 1);
    assert.equal(report.status, status);
    assert.equal(report.code, code);
    assert.match(markdown, new RegExp('Live revision .*' + (current || 'none returned')));
  }
});

test('preserves receipt, target, and API problem codes without copying details', t => {
  for (const [status, code, exit] of [
    [400, 'restore_drill_verification_receipt_invalid', 1],
    [400, 'restore_drill_verification_receipt_target_mismatch', 1],
    [503, 'temporary_failure', 3],
  ]) {
    const result = run(t, { exit, stderr: { status, code, detail: key } });
    assert.equal(result.exit, 1);
    assert.equal(result.report.status, 'error');
    assert.equal(result.report.code, code);
  }
});

test('fails closed on a malformed verdict or a pass inconsistent with the live response', t => {
  for (const response of [
    { stdout: 'malformed output', stderr: key },
    { stdout: { ...fresh, source_database_id: changed } },
    { stdout: { ...fresh, source_database_id: { toLowerCase: false } } },
    { stdout: { ...fresh, observed_schedule_revision: changed } },
    { stdout: { ...fresh, check_age_seconds: fresh.max_age_seconds + 1 } },
    { stdout: { ...fresh, code: 'restore_drill_fresh\nstatus=passed' } },
    { stdout: fresh, exit: 1 },
  ]) {
    const { exit, report } = run(t, response);
    assert.equal(exit, 1);
    assert.equal(report.code, 'invalid_restore_drill_report');
  }
});

test('rejects missing inputs and avoids any fallback to an ambient token', t => {
  const unsigned = run(t, {}, { inputs: { INPUT_API_KEY: '' }, called: false });
  assert.equal(unsigned.exit, 1);
  assert.equal(unsigned.report.code, 'postgres_read_credential_required');
  const missingAge = run(t, {}, { inputs: { INPUT_MAX_AGE: '' }, called: false });
  assert.equal(missingAge.exit, 1);
  assert.equal(missingAge.report.code, 'invalid_restore_drill_inputs');
});

test('does not run a bundled CLI that fails checksum verification', t => {
  const unverified = run(t, {}, { checksum: false, called: false });
  assert.equal(unverified.exit, 1);
  assert.equal(unverified.report.code, 'bundled_cli_unavailable');
});

const policyInputs = {
  INPUT_POLICY: 'evidence dir/recovery-gate.json',
  INPUT_DATABASE: '', INPUT_MAX_AGE: '', INPUT_VERIFICATION_RECEIPT: '',
};
const passingDatabase = {
  database_id: database, status: 'passed', code: 'restore_drill_fresh', passed: true,
  max_age_seconds: 86400, check_age_seconds: 3600, latest_run_id: runID,
  expected_schedule_revision: revision, observed_schedule_revision: revision,
};
const staleDatabase = {
  ...passingDatabase, database_id: otherDatabase, status: 'stale', code: 'restore_drill_evidence_stale', passed: false,
  max_age_seconds: 259200, check_age_seconds: 259201,
  follow_up_command_args: ['gregale', '--org', 'acme', 'postgres', 'recovery', 'status', otherDatabase, '--json'],
  detail: key,
};
const policyVerdict = {
  schema_version: 1, organization: 'acme', status: 'blocked', code: 'restore_drill_policy_blocked', passed: false,
  databases: [passingDatabase, staleDatabase],
};

test('policy mode passes only when every database passed', t => {
  const stdout = { ...policyVerdict, status: 'passed', code: 'restore_drill_policy_passed', passed: true,
    databases: [passingDatabase, { ...passingDatabase, database_id: otherDatabase }] };
  const { exit, report, markdown } = run(t, { stdout }, { inputs: policyInputs });
  assert.equal(exit, 0);
  assert.equal(report.code, 'restore_drill_policy_passed');
  assert.deepEqual(report.databases.map(item => item.database_id), [database, otherDatabase]);
  assert.match(markdown, /2 of 2 databases passed/);
});

test('a failing policy retains each database result and its read-only follow-up', t => {
  const { exit, report, markdown } = run(t, { stdout: policyVerdict, exit: 1 }, { inputs: policyInputs });
  assert.equal(exit, 1);
  assert.equal(report.status, 'blocked');
  assert.equal(report.code, 'restore_drill_policy_blocked');
  assert.deepEqual(report.databases.map(item => item.code), ['restore_drill_fresh', 'restore_drill_evidence_stale']);
  assert.deepEqual(report.databases[1].follow_up_command_args, staleDatabase.follow_up_command_args);
  assert.match(markdown, /1 of 2 databases passed/);
  assert.match(markdown, /restore_drill_evidence_stale.*evidence age 259201s/);
});

test('policy mode rejects conflicting inputs and inconsistent reports', t => {
  const invalid = run(t, {}, { inputs: { ...policyInputs, INPUT_DATABASE: database }, called: false });
  assert.equal(invalid.report.code, 'invalid_restore_drill_inputs');
  for (const stdout of [
    { ...policyVerdict, organization: 'elsewhere' },
    { ...policyVerdict, databases: [passingDatabase, { ...staleDatabase, database_id: database,
      follow_up_command_args: ['gregale', '--org', 'acme', 'postgres', 'recovery', 'status', database, '--json'] }] },
    { ...policyVerdict, databases: [passingDatabase, { ...staleDatabase, follow_up_command_args: ['gregale', 'delete', key] }] },
    { ...policyVerdict, databases: [passingDatabase] },
  ]) {
    const { exit, report } = run(t, { stdout, exit: 1 }, { inputs: policyInputs });
    assert.equal(exit, 1);
    assert.equal(report.code, 'invalid_restore_drill_report');
  }
});

test('reports changed policy coverage as a blocked release with a review step', t => {
  for (const code of ['restore_drill_policy_database_coverage_changed', 'restore_drill_policy_bindings_changed']) {
    const { exit, report, markdown } = run(t, { exit: 1, stderr: { status: 400, code, detail: key } }, { inputs: policyInputs });
    assert.equal(exit, 1);
    assert.equal(report.code, code);
    assert.match(markdown, /Rerun the policy planner and review/);
  }
});
