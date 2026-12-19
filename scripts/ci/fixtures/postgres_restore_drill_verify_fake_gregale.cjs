#!/usr/bin/env node
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const env = process.env;
const args = process.argv.slice(2);
assert.equal(env.GREGALE_API_URL, 'https://api.gregale.dev');
assert.equal(env.FAAS_TOKEN, undefined);
assert.equal(env.INPUT_API_KEY, undefined);
const remote = JSON.parse(fs.readFileSync(env.FIXTURE_REMOTE, 'utf8'));
const { database, revision, request, run } = remote;

function writeJSON(file, value) {
  fs.writeFileSync(file, JSON.stringify(value));
}

function verify() {
  assert.deepEqual(args.slice(0, 8), ['--non-interactive', '--json', '--org', 'acme', 'postgres', 'drill', 'policy', 'verify']);
  const dryRun = args.includes('--dry-run');
  const recoveryOnly = args.includes('--recover');
  const concurrency = args.indexOf('--concurrency');
  const requestedConcurrency = env.INPUT_CONCURRENCY ?? '1';
  if (requestedConcurrency === '1') assert.equal(concurrency, -1);
  else {
    assert.ok(concurrency >= 0);
    assert.equal(args[concurrency + 1], requestedConcurrency);
  }
  const limit = Number(args[args.indexOf('--max-new-drills') + 1]);
  const key = args[args.indexOf('--request-key') + 1];
  assert.match(key, /^[a-f0-9]{64}$/);
  const policyPath = args[args.indexOf('--policy') + 1];
  const plan = JSON.parse(fs.readFileSync(args[args.indexOf('--plan') + 1], 'utf8'));
  const policy = JSON.parse(fs.readFileSync(policyPath, 'utf8'));
  assert.equal(plan.databases[0].schedule_revision, revision);
  assert.equal(policy.databases[0].database_id, database);
  const file = path.resolve(path.dirname(policyPath), policy.databases[0].verification_receipt);
  if (dryRun) {
    assert.equal(env.GREGALE_TOKEN, env.FIXTURE_READ_KEY);
    assert.equal(recoveryOnly, false);
    assert.equal(fs.existsSync(file), false);
    remote.preflights = (remote.preflights ?? 0) + 1;
    writeJSON(env.FIXTURE_REMOTE, remote);
    const ready = limit >= 1;
    console.log(JSON.stringify({
      schema_version: 1, organization: 'acme', dry_run: true, status: ready ? 'ready' : 'blocked',
      code: ready ? 'restore_drill_policy_preflight_ready' : 'restore_drill_policy_preflight_admission_limit_exceeded',
      max_new_drills: limit, admissions_attempted: env.FIXTURE_BAD_PREFLIGHT === 'true' ? 1 : 0, admissions_needed: 1,
      databases: [{
        database_id: database, schedule_revision: revision, receipt_path: file, decision: 'start',
        code: 'restore_drill_preflight_start_required', within_admission_limit: ready, detail: env.FIXTURE_READ_KEY,
      }],
    }));
    process.exitCode = ready ? 0 : 1;
    return;
  }
  assert.equal(env.GREGALE_TOKEN, env.FIXTURE_VERIFY_KEY);
  assert.equal(limit, recoveryOnly ? 0 : 1);
  const saved = fs.existsSync(file) ? JSON.parse(fs.readFileSync(file, 'utf8')) : null;
  const terminalStale = env.FIXTURE_TERMINAL_STALE === 'true';
  const latestFailed = env.FIXTURE_LATEST_FAILED === 'true';
  const admissionNeeded = !recoveryOnly && !saved;
  remote.calls++;
  if (recoveryOnly) {
    remote.lookups.push(key);
  } else {
    assert.ok(remote.calls === 1 || saved, 'an admission-enabled retry must receive its checkpoint');
    if (!saved) {
      remote.key = key;
      remote.admitted++;
    } else {
      assert.equal(saved.request_id, request);
      assert.equal(key, remote.key);
    }
    if (admissionNeeded) remote.requests.push(saved?.request_id ?? request);
  }
  const terminalFailure = env.FIXTURE_TERMINAL_FAILURE === 'true';
  const passed = !terminalFailure && !terminalStale && !latestFailed &&
    (recoveryOnly ? remote.key === key && remote.admitted === 1 : Boolean(saved));
  const status = terminalFailure ? 'failed' : passed ? 'passed' : recoveryOnly || terminalStale || latestFailed ? 'blocked' : 'interrupted';
  const code = terminalFailure ? 'restore_drill_verify_run_failed' : terminalStale ? 'restore_drill_evidence_stale' :
    latestFailed ? 'restore_drill_failed' : passed ? 'restore_drill_schedule_verified' :
    recoveryOnly ? 'restore_drill_recovery_run_missing' : 'fixture_admission_response_lost';
  if (passed) remote.completed = true;
  writeJSON(env.FIXTURE_REMOTE, remote);
  if (!recoveryOnly || passed) {
    fs.mkdirSync(path.dirname(file), { recursive: true });
    writeJSON(file, {
      schema_version: 1, source_database_id: database, schedule_revision: revision, organization: 'acme',
      request_id: request, run_id: run, status, passed,
    });
  }
  const row = {
    database_id: database, schedule_revision: revision, receipt_path: file, status, passed, code,
    request_id: request, run_id: run, run_origin: recoveryOnly ? 'recovered' : saved ? 'resumed' : 'started',
    resumable: !terminalFailure && !terminalStale && !latestFailed && !passed,
    detail: env.FIXTURE_VERIFY_KEY,
  };
  console.log(JSON.stringify({
    schema_version: 1, organization: 'acme', passed,
    status: passed ? 'passed' : 'blocked', code: passed ? 'restore_drill_policy_verified' : 'restore_drill_policy_verification_incomplete',
    admissions_attempted: admissionNeeded ? 1 : 0, max_new_drills: recoveryOnly ? 0 : 1, databases: [row],
  }));
  process.exitCode = passed ? 0 : 1;
}

function check() {
  assert.equal(env.GREGALE_TOKEN, env.FIXTURE_READ_KEY);
  assert.deepEqual(args.slice(0, 7), ['--non-interactive', '--json', '--org', 'acme', 'postgres', 'drill', 'check']);
  const file = args.at(-1).slice('--policy='.length);
  const policy = JSON.parse(fs.readFileSync(file, 'utf8'));
  const saved = JSON.parse(fs.readFileSync(path.join(path.dirname(file), policy.databases[0].verification_receipt), 'utf8'));
  assert.equal(saved.request_id, request);
  assert.equal(saved.schedule_revision, revision);
  assert.equal(saved.passed, true);
  assert.equal(remote.completed, true);
  assert.equal(remote.admitted, 1);
  console.log(JSON.stringify({
    schema_version: 1, organization: 'acme', status: 'passed', code: 'restore_drill_policy_passed', passed: true,
    databases: [{
      database_id: database, status: 'passed', code: 'restore_drill_fresh', passed: true,
      max_age_seconds: 86400, check_age_seconds: 3600,
      expected_schedule_revision: revision, observed_schedule_revision: revision, latest_run_id: saved.run_id,
    }],
  }));
}

if (args[6] === 'policy') verify();
else check();
