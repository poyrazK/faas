import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import {
  cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { gzipSync } from 'node:zlib';

const producer = '.github/actions/postgres-restore-drill-verify';
const consumer = '.github/actions/postgres-restore-drill-check';
const cliHelper = '.github/actions/deploy/src/cli.sh';
const database = '51942b2f-7d08-4d07-ac6e-b973fe20dfae';
const revision = '60f67df8-8b56-4e98-aae6-d3675b459e07';
const request = 'e5c950ab-eb61-4a49-8ea9-2c5b35aa4f61';
const run = '24a9fb36-5a01-486d-b559-71bf7da9d697';
const receiptPath = 'evidence dir/receipt.json';
const verifyKey = 'fp_live_fixture_verify_secret';
const readKey = 'fp_live_fixture_read_secret';
const verifyScript = producer + '/src/verify.mjs';
const fakeCLI = readFileSync(new URL('./fixtures/postgres_restore_drill_verify_fake_gregale.cjs', import.meta.url));

function fixture(t) {
  const base = mkdtempSync(join(realpathSync(tmpdir()), 'postgres-drill-producer-test-'));
  t.after(() => rmSync(base, { recursive: true, force: true }));
  const remote = join(base, 'remote.json');
  const readRemote = () => JSON.parse(readFileSync(remote));
  writeFileSync(remote, JSON.stringify({ database, revision, request, run, calls: 0, admitted: 0, requests: [], lookups: [] }));
  const release = join(base, 'release bundle');
  for (const file of [producer, consumer, cliHelper]) {
    cpSync(new URL('../../' + file, import.meta.url), join(release, file), { recursive: true });
  }
  const bin = join(release, '.github/actions/deploy/bin');
  mkdirSync(bin, { recursive: true });
  writeFileSync(join(bin, 'gregale.gz'), gzipSync(fakeCLI));
  const digest = createHash('sha256').update(fakeCLI).digest('hex');
  writeFileSync(join(release, 'SHA256SUMS'), digest + '  gregale\n');

  function runner(attempt, changePolicy = policy => policy, changePlan = plan => plan) {
    const temp = mkdtempSync(join(base, 'runner-'));
    const workspace = join(temp, 'checkout');
    mkdirSync(workspace);
    writeFileSync(join(workspace, 'plan.json'), JSON.stringify(changePlan({
      schema_version: 1, organization: 'acme', databases: [{ database_id: database, schedule_revision: revision, status: 'ready' }],
    })));
    writeFileSync(join(workspace, 'policy.json'), JSON.stringify(changePolicy({
      schema_version: 1, databases: [{ database_id: database, verification_receipt: receiptPath, max_age: '24h' }],
    })));
    const output = join(temp, 'outputs');
    const summary = join(temp, 'summary');
    writeFileSync(summary, '');
    const baseEnv = {
      ...process.env, RUNNER_TEMP: temp, GITHUB_WORKSPACE: workspace, GITHUB_OUTPUT: output, GITHUB_STEP_SUMMARY: summary,
      GITHUB_RUN_ID: '12345', GITHUB_RUN_ATTEMPT: String(attempt), GITHUB_SHA: 'a'.repeat(40), GITHUB_REPOSITORY: 'acme/shop',
      INPUT_ORGANIZATION: 'acme', INPUT_MAX_NEW_DRILLS: '1', INPUT_PLAN: 'plan.json', INPUT_POLICY: 'policy.json',
      GREGALE_TOKEN: 'ambient-key', FAAS_TOKEN: 'ambient-legacy-key', GREGALE_API_URL: 'https://unused.example.test',
      FIXTURE_REMOTE: remote, FIXTURE_VERIFY_KEY: verifyKey, FIXTURE_READ_KEY: readKey,
    };
    return (action, args, overrides = {}) => {
      writeFileSync(output, '');
      const result = spawnSync(process.execPath, [join(release, action), ...args], {
        env: { ...baseEnv, ...overrides }, cwd: workspace, encoding: 'utf8', timeout: 15_000,
      });
      assert.equal(result.error, undefined);
      const outputText = readFileSync(output, 'utf8');
      const outputs = Object.fromEntries(outputText.trim().split('\n').filter(Boolean).map(line => line.split(/=(.*)/s, 2)));
      const markdown = readFileSync(summary, 'utf8');
      const reportText = outputs['report-file'] && readFileSync(outputs['report-file'], 'utf8');
      for (const stream of [result.stdout, result.stderr, markdown, reportText ?? '', outputText]) {
        for (const secret of [verifyKey, readKey, 'ambient-key', 'ambient-legacy-key']) assert.ok(!stream.includes(secret));
      }
      return { exit: result.status, outputs, markdown, report: reportText ? JSON.parse(reportText) : null, stderr: result.stderr };
    };
  }
  return { runner, readRemote };
}

function firstAttempt(runProducer) {
  const prepared = runProducer(verifyScript, ['prepare']);
  assert.equal(prepared.exit, 0, prepared.stderr);
  assert.equal(prepared.outputs['previous-checkpoint'], '');
  const attempt = runProducer(verifyScript, ['verify'], {
    GREG_VERIFY_DIRECTORY: prepared.outputs['work-directory'], INPUT_API_KEY: verifyKey,
  });
  assert.equal(attempt.exit, 1, attempt.stderr);
  assert.equal(attempt.report.status, 'blocked');
  assert.equal(attempt.report.databases[0].code, 'fixture_admission_response_lost');
  assert.equal(attempt.report.databases[0].resumable, true);
  assert.ok(!attempt.report.databases[0].passed);
  const checkpoint = attempt.outputs['checkpoint-directory'];
  assert.ok(existsSync(join(checkpoint, 'checkpoint.json')));
  return checkpoint;
}

test('the release gate accepts only a single verification artifact ID', () => {
  const workflow = readFileSync(new URL('../../examples/postgres-restore-drill-gate/github-actions.yml', import.meta.url), 'utf8');
  const steps = workflow.split(/^      - /m);
  const validation = steps.findIndex(step => step.startsWith('name: Validate the verification artifact ID'));
  const download = steps.findIndex(step => step.includes('artifact-ids:'));
  assert.ok(validation >= 0 && validation < download);
  const script = steps[validation].split(/^        run: \|\n/m)[1];
  assert.ok(script);
  for (const [artifactID, expectedStatus] of [['', 0], ['1234567890123456789', 0], ['12,34', 1], [' 12', 1], ['12\n34', 1]]) {
    const result = spawnSync('bash', ['-c', script], {
      env: { ...process.env, VERIFICATION_ARTIFACT_ID: artifactID }, encoding: 'utf8',
    });
    assert.equal(result.error, undefined);
    assert.equal(result.status, expectedStatus, JSON.stringify(artifactID));
    if (expectedStatus) assert.match(result.stdout, /must be a single decimal artifact ID/);
  }
});

test('a fresh runner resumes the lost admission and the release gate consumes its receipts', t => {
  const { runner, readRemote } = fixture(t);
  const checkpoint = firstAttempt(runner(1));
  assert.equal(readRemote().admitted, 1);
  const retry = runner(2);
  const prepared = retry(verifyScript, ['prepare']);
  assert.equal(prepared.exit, 0, prepared.stderr);
  assert.equal(prepared.outputs['previous-checkpoint'], prepared.outputs['checkpoint-name'].replace(/-2$/, '-1'));
  const directory = prepared.outputs['work-directory'];
  cpSync(checkpoint, join(directory, 'previous'), { recursive: true });

  const resumed = retry(verifyScript, ['verify'], {
    GREG_VERIFY_DIRECTORY: directory, GREG_CHECKPOINT_DOWNLOAD: 'success', INPUT_API_KEY: verifyKey,
  });
  assert.equal(resumed.exit, 0, resumed.stderr);
  assert.equal(resumed.report.admissions_attempted, 0);
  assert.equal(resumed.report.databases[0].run_origin, 'resumed');
  assert.equal(resumed.report.databases[0].receipt_path, receiptPath);
  assert.match(resumed.markdown, /restore_drill_schedule_verified.*resumed/);

  const gateWorkflow = readFileSync(new URL('../../examples/postgres-restore-drill-gate/github-actions.yml', import.meta.url), 'utf8');
  const downloadStep = gateWorkflow.split(/^      - /m).find(step => step.includes('artifact-ids:'));
  assert.match(downloadStep ?? '', /^          merge-multiple: true$/m);
  const downloaded = join(directory, 'recovery-evidence');
  cpSync(join(resumed.outputs['checkpoint-directory'], 'evidence'), downloaded, { recursive: true });
  const gate = runner(2);
  const gated = gate(consumer + '/src/check.mjs', [], {
    INPUT_POLICY: join(downloaded, 'recovery-gate.json'), INPUT_API_KEY: readKey,
  });
  assert.equal(gated.exit, 0, gated.stderr);
  assert.equal(gated.report.code, 'restore_drill_policy_passed');
  assert.deepEqual(readRemote().requests, [request]);
  assert.equal(readRemote().admitted, 1);
});

for (const [input, expectedCode] of [
  ['FIXTURE_TERMINAL_FAILURE', 'restore_drill_verify_run_failed'],
  ['FIXTURE_LATEST_FAILED', 'restore_drill_failed'],
]) {
  test(`a terminal verdict (${expectedCode}) directs the operator to a new reviewed workflow run`, t => {
    const { runner, readRemote } = fixture(t);
    let checkpoint;
    for (const attempt of [1, 2]) {
      const runProducer = runner(attempt);
      const prepared = runProducer(verifyScript, ['prepare']);
      assert.equal(prepared.exit, 0, prepared.stderr);
      const directory = prepared.outputs['work-directory'];
      if (checkpoint) cpSync(checkpoint, join(directory, 'previous'), { recursive: true });
      const failed = runProducer(verifyScript, ['verify'], {
        GREG_VERIFY_DIRECTORY: directory, GREG_CHECKPOINT_DOWNLOAD: checkpoint ? 'success' : '',
        INPUT_API_KEY: verifyKey, [input]: 'true',
      });
      assert.equal(failed.exit, 1, failed.stderr);
      assert.equal(failed.report.databases[0].code, expectedCode);
      assert.equal(failed.report.admissions_attempted, attempt === 1 ? 1 : 0);
      assert.equal(failed.report.databases[0].resumable, undefined);
      assert.match(failed.report.next_action, /start a new workflow run with the reviewed plan and policy/);
      assert.doesNotMatch(failed.report.next_action, /rerun this job/i);
      checkpoint = failed.outputs['checkpoint-directory'];
    }
    assert.deepEqual(readRemote().requests, [request]);
    assert.equal(readRemote().admitted, 1);
  });
}

test('a completed stale drill directs the operator to a new workflow and does not spend an admission on retry', t => {
  const { runner, readRemote } = fixture(t);
  let checkpoint;
  for (const attempt of [1, 2]) {
    const runProducer = runner(attempt);
    const prepared = runProducer(verifyScript, ['prepare']);
    assert.equal(prepared.exit, 0, prepared.stderr);
    const directory = prepared.outputs['work-directory'];
    if (checkpoint) cpSync(checkpoint, join(directory, 'previous'), { recursive: true });
    const stale = runProducer(verifyScript, ['verify'], {
      GREG_VERIFY_DIRECTORY: directory, GREG_CHECKPOINT_DOWNLOAD: checkpoint ? 'success' : '',
      INPUT_API_KEY: verifyKey, FIXTURE_TERMINAL_STALE: 'true',
    });
    assert.equal(stale.exit, 1, stale.stderr);
    assert.equal(stale.report.admissions_attempted, attempt === 1 ? 1 : 0);
    assert.equal(stale.report.databases[0].code, 'restore_drill_evidence_stale');
    assert.equal(stale.report.databases[0].request_id, request);
    assert.equal(stale.report.databases[0].resumable, undefined);
    assert.match(stale.report.next_action, /start a new workflow run with the reviewed plan and policy/i);
    assert.doesNotMatch(stale.report.next_action, /rerun this job/i);
    checkpoint = stale.outputs['checkpoint-directory'];
  }
  assert.deepEqual(readRemote().requests, [request]);
  assert.equal(readRemote().admitted, 1);
});

test('artifact names distinguish reviews, explicit keys and attempts', t => {
  const { runner } = fixture(t);
  const defaultReview = runner(1)(verifyScript, ['prepare']);
  const differentReview = runner(1, policy => {
    policy.databases[0].max_age = '48h';
    return policy;
  })(verifyScript, ['prepare']);
  const production = { INPUT_ARTIFACT_KEY: 'production' };
  const first = runner(1)(verifyScript, ['prepare'], production);
  const second = runner(1)(verifyScript, ['prepare'], { INPUT_ARTIFACT_KEY: 'staging' });
  const retry = runner(2)(verifyScript, ['prepare'], production);
  for (const prepared of [defaultReview, differentReview, first, second, retry]) assert.equal(prepared.exit, 0, prepared.stderr);
  assert.equal(retry.outputs['previous-checkpoint'], first.outputs['checkpoint-name']);
  assert.notEqual(defaultReview.outputs['checkpoint-name'], differentReview.outputs['checkpoint-name']);
  assert.notEqual(first.outputs['checkpoint-name'], defaultReview.outputs['checkpoint-name']);
  assert.notEqual(first.outputs['checkpoint-name'], second.outputs['checkpoint-name']);
  assert.notEqual(first.outputs['evidence-name'], second.outputs['evidence-name']);
  assert.notEqual(first.outputs['evidence-name'], retry.outputs['evidence-name']);
});

test('a retry blocks before admission if the plan, policy, or checkpoint differs', t => {
  const { runner, readRemote } = fixture(t);
  const checkpoint = firstAttempt(runner(1));
  for (const scenario of ['policy', 'plan', 'missing-receipt', 'wrong-commit', 'missing-manifest']) {
    const retry = runner(2,
      policy => scenario === 'policy' ? { ...policy, changed: true } : policy,
      plan => scenario === 'plan' ? { ...plan, databases: [{ ...plan.databases[0], schedule_revision: request }] } : plan);
    const overrides = scenario === 'wrong-commit' ? { GITHUB_SHA: 'b'.repeat(40) } : {};
    const prepared = retry(verifyScript, ['prepare'], overrides);
    assert.equal(prepared.exit, 0, prepared.stderr);
    const directory = prepared.outputs['work-directory'];
    if (scenario !== 'missing-manifest') cpSync(checkpoint, join(directory, 'previous'), { recursive: true });
    if (scenario === 'missing-receipt') rmSync(join(directory, 'previous', 'evidence', receiptPath));
    const blocked = retry(verifyScript, ['verify'], {
      ...overrides, GREG_VERIFY_DIRECTORY: directory, INPUT_API_KEY: verifyKey,
      GREG_CHECKPOINT_DOWNLOAD: 'success',
    });
    assert.equal(blocked.exit, 1, scenario);
    assert.equal(blocked.report.code, 'restore_drill_checkpoint_mismatch');
    assert.equal(blocked.outputs['checkpoint-directory'], '');
    assert.equal(readRemote().calls, 1);
  }
});

test('a fresh runner recovers a drill without its checkpoint and passes the release gate', t => {
  const { runner, readRemote } = fixture(t);
  rmSync(firstAttempt(runner(1)), { recursive: true });
  const retry = runner(2);
  const parallel = { INPUT_CONCURRENCY: '2' };
  const prepared = retry(verifyScript, ['prepare'], parallel);
  assert.equal(prepared.exit, 0, prepared.stderr);
  const recovered = retry(verifyScript, ['verify'], {
    ...parallel, GREG_VERIFY_DIRECTORY: prepared.outputs['work-directory'], GREG_CHECKPOINT_DOWNLOAD: 'failure', INPUT_API_KEY: verifyKey,
  });
  assert.equal(recovered.exit, 0, recovered.stderr);
  assert.equal(recovered.report.recovery_only, true);
  assert.equal(recovered.report.admissions_attempted, 0);
  assert.equal(recovered.report.databases[0].run_origin, 'recovered');
  assert.equal(recovered.report.databases[0].run_id, run);
  const gate = retry(consumer + '/src/check.mjs', [], {
    INPUT_POLICY: join(recovered.outputs['checkpoint-directory'], 'evidence', 'recovery-gate.json'), INPUT_API_KEY: readKey,
  });
  assert.equal(gate.exit, 0, gate.stderr);
  assert.equal(gate.report.code, 'restore_drill_policy_passed');
  const remote = readRemote();
  assert.deepEqual(remote.lookups, [remote.key]);
  assert.deepEqual(remote.requests, [request]);
  assert.equal(remote.admitted, 1);
});

test('later retries remain read-only when a recovery checkpoint exists but a drill is missing', t => {
  const { runner, readRemote } = fixture(t);
  let checkpoint;
  for (const attempt of [2, 3]) {
    const retry = runner(attempt);
    const prepared = retry(verifyScript, ['prepare']);
    assert.equal(prepared.exit, 0, prepared.stderr);
    const directory = prepared.outputs['work-directory'];
    if (checkpoint) cpSync(checkpoint, join(directory, 'previous'), { recursive: true });
    const recovered = retry(verifyScript, ['verify'], {
      GREG_VERIFY_DIRECTORY: directory, GREG_CHECKPOINT_DOWNLOAD: checkpoint ? 'success' : 'failure', INPUT_API_KEY: verifyKey,
    });
    assert.equal(recovered.exit, 1, recovered.stderr);
    assert.equal(recovered.report.recovery_only, true);
    assert.equal(recovered.report.admissions_attempted, 0);
    assert.equal(recovered.report.databases[0].code, 'restore_drill_recovery_run_missing');
    checkpoint = recovered.outputs['checkpoint-directory'];
    assert.ok(existsSync(join(checkpoint, 'checkpoint.json')));
    assert.ok(!existsSync(join(checkpoint, 'evidence', 'recovery-gate.json')));
  }
  const remote = readRemote();
  assert.deepEqual(remote.lookups, [remote.lookups[0], remote.lookups[0]]);
  assert.deepEqual(remote.requests, []);
});

test('dry run reports projected admissions on any attempt and creates no evidence artifacts', t => {
  const { runner, readRemote } = fixture(t);
  for (const [runLimit, status] of [['1', 'ready'], ['0', 'blocked']]) {
    const preview = runner(2);
    const overrides = { INPUT_DRY_RUN: 'true', INPUT_MAX_NEW_DRILLS: runLimit };
    const prepared = preview(verifyScript, ['prepare'], overrides);
    assert.equal(prepared.exit, 0, prepared.stderr);
    assert.equal(prepared.outputs['previous-checkpoint'], '');
    const directory = prepared.outputs['work-directory'];
    const result = preview(verifyScript, ['verify'], {
      ...overrides, GREG_VERIFY_DIRECTORY: directory, GREG_CHECKPOINT_DOWNLOAD: 'failure', INPUT_API_KEY: readKey,
    });
    assert.equal(result.exit, status === 'ready' ? 0 : 1, result.stderr);
    assert.equal(result.outputs.status, status);
    assert.equal(result.report.dry_run, true);
    assert.equal(result.report.admissions_attempted, 0);
    assert.equal(result.report.admissions_needed, 1);
    assert.equal(result.report.databases[0].decision, 'start');
    assert.equal(result.report.databases[0].within_admission_limit, status === 'ready');
    assert.match(result.markdown, /Projected admission requests \*\*1\*\*/);
    assert.match(result.markdown, /\*\*start\*\*/);
    assert.equal(result.outputs['checkpoint-directory'], '');
    assert.ok(!existsSync(join(directory, 'evidence', receiptPath)));
    assert.ok(!existsSync(join(directory, 'checkpoint')));
  }
  assert.equal(readRemote().preflights, 2);
  assert.equal(readRemote().admitted, 0);
});

test('dry run rejects a report that claims it submitted admissions', t => {
  const { runner } = fixture(t);
  const preview = runner(1);
  const overrides = { INPUT_DRY_RUN: 'true', FIXTURE_BAD_PREFLIGHT: 'true' };
  const prepared = preview(verifyScript, ['prepare'], overrides);
  const result = preview(verifyScript, ['verify'], {
    ...overrides, GREG_VERIFY_DIRECTORY: prepared.outputs['work-directory'], INPUT_API_KEY: readKey,
  });
  assert.equal(result.exit, 1, result.stderr);
  assert.equal(result.report.code, 'invalid_restore_drill_preflight_report');
  assert.equal(result.outputs['checkpoint-directory'], '');
});

test('prepare rejects unsafe or conflicting receipt paths before giving the CLI a credential', t => {
  const { runner, readRemote } = fixture(t);
  for (const path of ['../escape.json', '/tmp/escape.json', 'recovery-gate.json']) {
    const prepare = runner(1, policy => ({
      ...policy, databases: [{ ...policy.databases[0], verification_receipt: path }],
    }));
    const result = prepare(verifyScript, ['prepare']);
    assert.equal(result.exit, 1);
    assert.match(result.stderr, /invalid_restore_drill_inputs/);
    assert.equal(result.outputs['work-directory'], undefined);
  }
  assert.equal(readRemote().calls, 0);
});

test('prepare rejects concurrency outside the supported range', t => {
  const { runner, readRemote } = fixture(t);
  const run = runner(1);
  for (const value of ['0', '9', '2.5']) {
    const prepared = run(verifyScript, ['prepare'], { INPUT_CONCURRENCY: value });
    assert.equal(prepared.exit, 1);
    assert.match(prepared.stderr, /invalid_restore_drill_inputs/);
    assert.equal(prepared.outputs['work-directory'], undefined);
  }
  assert.equal(readRemote().calls, 0);
});
