import { spawnSync } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { appendFileSync, mkdtempSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const env = process.env;
const database = env.INPUT_DATABASE ?? '';
const organization = env.INPUT_ORGANIZATION ?? '';
const maxAge = env.INPUT_MAX_AGE ?? '';
const receipt = env.INPUT_VERIFICATION_RECEIPT ?? '';
const policy = env.INPUT_POLICY ?? '';
const policyMode = policy !== '';
const apiKey = env.INPUT_API_KEY ?? '';
const validOrganization = /^[a-z0-9][a-z0-9-]{1,30}[a-z0-9]$/.test(organization);

const liveStatuses = new Set(['passed', 'blocked', 'failed', 'missing', 'pending', 'stale', 'unavailable']);
const guidance = new Map([
  ['restore_drill_fresh', 'The release can proceed.'],
  ['restore_drill_schedule_revision_changed', 'Review the current schedule and save a new passing verification receipt.'],
  ['restore_drill_evidence_missing', 'Verify the reviewed schedule to obtain current passing evidence.'],
  ['restore_drill_evidence_stale', 'Refresh evidence for the reviewed schedule and rerun the gate.'],
  ['restore_drill_pending', 'Inspect the current drill run and rerun the gate after it finishes.'],
  ['restore_drill_failed', 'Inspect the latest drill run and resolve its failed row checks.'],
  ['restore_drill_evidence_unavailable', 'Check recovery status for this database and rerun when evidence is available.'],
  ['restore_drill_verification_receipt_invalid', 'Download a completed passing receipt from the trusted verification job.'],
  ['restore_drill_verification_receipt_target_mismatch', 'Use the receipt for this exact database and organization.'],
  ['restore_drill_policy_invalid', 'Check the database UUIDs, receipt paths and freshness limits in the reviewed policy file.'],
  ['restore_drill_policy_environment_changed', 'Select the reviewed organization and environment, or rerun the policy planner to review the destination.'],
  ['restore_drill_policy_database_coverage_changed', 'Rerun the policy planner and review the databases added to or removed from the destination.'],
  ['restore_drill_policy_bindings_changed', 'Rerun the policy planner and review the current database bindings.'],
  ['restore_drill_policy_inventory_incomplete', 'Confirm the workflow credential can read the entire destination inventory, then rerun the gate.'],
]);

function validUUID(value) {
  return typeof value === 'string' && /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/.test(value) &&
    value !== '00000000-0000-0000-0000-000000000000';
}

function validCode(value) {
  return typeof value === 'string' && /^[a-z0-9_]{1,100}$/.test(value);
}

function validSeconds(value) {
  return Number.isFinite(value) && value >= 0;
}

function jsonObject(text) {
  try {
    const value = JSON.parse(text);
    return value && typeof value === 'object' && !Array.isArray(value) ? value : null;
  } catch {
    return null;
  }
}

function failure(code, nextAction) {
  return { status: 'error', code, passed: false, next_action: nextAction };
}

function childEnvironment() {
  const child = { ...env };
  for (const name of ['INPUT_API_KEY', 'GREGALE_TOKEN', 'FAAS_TOKEN', 'BASH_ENV']) {
    delete child[name];
  }
  return child;
}

function liveReport(value, exit) {
  if (!value || (exit !== 0 && exit !== 1) ||
      typeof value.source_database_id !== 'string' || value.source_database_id.toLowerCase() !== database ||
      value.require_scheduled_checks !== true || value.passed !== (exit === 0) || !validLiveVerdict(value)) {
    return null;
  }
  return {
    status: value.status, code: value.code, passed: value.passed,
    next_action: guidance.get(value.code) ?? 'Inspect recovery status and the current drill evidence for this database.',
    expected_schedule_revision: value.expected_schedule_revision,
    observed_schedule_revision: value.observed_schedule_revision,
    max_age_seconds: value.max_age_seconds,
    check_age_seconds: validSeconds(value.check_age_seconds) ? value.check_age_seconds : undefined,
    latest_run_id: validUUID(value.latest_attempt?.run_id) ? value.latest_attempt.run_id : undefined,
  };
}

function validLiveVerdict(value) {
  return liveStatuses.has(value.status) && validCode(value.code) && typeof value.passed === 'boolean' &&
    value.passed === (value.status === 'passed') && validUUID(value.expected_schedule_revision) &&
    (value.observed_schedule_revision === '' || validUUID(value.observed_schedule_revision)) &&
    validSeconds(value.max_age_seconds) && value.max_age_seconds > 0 &&
    (!value.passed || (value.code === 'restore_drill_fresh' &&
      value.observed_schedule_revision === value.expected_schedule_revision &&
      validSeconds(value.check_age_seconds) && value.check_age_seconds <= value.max_age_seconds));
}

function policyDatabase(value) {
  if (!value || !validUUID(value.database_id) || !validCode(value.code) ||
      !validSeconds(value.max_age_seconds) || value.max_age_seconds === 0) {
    return null;
  }
  if (value.status === 'error' ? value.passed !== false : !validLiveVerdict(value)) return null;
  const followUp = organization ? ['gregale', '--org', organization] : ['gregale'];
  followUp.push('postgres', 'recovery', 'status', value.database_id, '--json');
  if (!value.passed && (!Array.isArray(value.follow_up_command_args) ||
      value.follow_up_command_args.length !== followUp.length ||
      !followUp.every((arg, i) => value.follow_up_command_args[i] === arg))) {
    return null;
  }
  return {
    database_id: value.database_id, status: value.status, code: value.code, passed: value.passed,
    max_age_seconds: value.max_age_seconds,
    expected_schedule_revision: validUUID(value.expected_schedule_revision) ? value.expected_schedule_revision : undefined,
    observed_schedule_revision: value.observed_schedule_revision === '' || validUUID(value.observed_schedule_revision)
      ? value.observed_schedule_revision : undefined,
    check_age_seconds: validSeconds(value.check_age_seconds) ? value.check_age_seconds : undefined,
    latest_run_id: validUUID(value.latest_run_id) ? value.latest_run_id : undefined,
    follow_up_command_args: value.passed ? undefined : followUp,
  };
}

function policyReport(value, exit) {
  if (!value || (exit !== 0 && exit !== 1) || value.schema_version !== 1 ||
      (value.organization ?? '') !== organization || !Array.isArray(value.databases) ||
      value.databases.length < 1 || value.databases.length > 32) {
    return null;
  }
  const passed = exit === 0;
  const status = passed ? 'passed' : 'blocked';
  const code = passed ? 'restore_drill_policy_passed' : 'restore_drill_policy_blocked';
  const databases = value.databases.map(policyDatabase);
  if (value.passed !== passed || value.status !== status || value.code !== code || databases.some(item => !item) ||
      new Set(databases.map(item => item.database_id)).size !== databases.length ||
      databases.every(item => item.passed) !== passed) {
    return null;
  }
  return { status, code, passed, databases,
    next_action: passed ? 'The release can proceed.' : 'Inspect the database verdicts and follow-up commands in the report.' };
}

function check() {
  if (policyMode && (!policy.trim() || database || maxAge || receipt)) {
    return failure('invalid_restore_drill_inputs', 'Use the policy input by itself or supply database, verification-receipt, and max-age.');
  }
  if ((organization && !validOrganization) || (!policyMode && (!validUUID(database) || !maxAge.trim() || !receipt.trim()))) {
    return failure('invalid_restore_drill_inputs', 'Provide a database UUID, receipt path, and maximum age such as 48h. Use an organization slug when applicable.');
  }
  if (!apiKey.trim()) {
    return failure('postgres_read_credential_required', 'Provide a Gregale API key with postgres:read and access to the requested databases.');
  }
  const deploy = fileURLToPath(new URL('../../deploy/', import.meta.url));
  const child = childEnvironment();
  const verified = spawnSync('bash', ['-euo', 'pipefail', '-c',
    'source "$1/src/cli.sh" && gregale_verified_cli "$1"', 'verify-gregale', deploy],
    { env: child, encoding: 'utf8', timeout: 60_000 });
  const cli = verified.stdout?.trim();
  if (verified.status !== 0 || !cli) {
    return failure('bundled_cli_unavailable', 'Pin the Action to a Gregale release bundle with a checksummed CLI for this runner.');
  }

  const workspace = env.GITHUB_WORKSPACE ?? process.cwd();
  const args = ['--non-interactive', '--json'];
  if (organization) args.push('--org', organization);
  args.push('postgres', 'drill', 'check');
  if (policyMode) {
    args.push('--policy=' + resolve(workspace, policy));
  } else {
    args.push(database, '--max-age=' + maxAge, '--verification-receipt=' + resolve(workspace, receipt));
  }
  // Use the named Action credential and the hosted API, independent of runner CLI settings.
  const result = spawnSync(cli, args, {
    cwd: workspace,
    env: { ...child, GREGALE_TOKEN: apiKey.trim(), GREGALE_API_URL: 'https://api.gregale.dev' },
    encoding: 'utf8', timeout: policyMode ? 300_000 : 120_000, maxBuffer: 256 * 1024,
  });
  if (result.error?.code === 'ETIMEDOUT') {
    return failure('restore_drill_check_timed_out', 'Rerun the check when the Gregale API responds.');
  }
  if (result.error) {
    return failure('restore_drill_check_failed', 'Check runner compatibility with the bundled Gregale CLI.');
  }
  const value = jsonObject(result.stdout);
  const report = policyMode ? policyReport(value, result.status) : liveReport(value, result.status);
  if (report) return report;
  const problem = result.status > 0 && !result.stdout?.trim() ? jsonObject(result.stderr) : null;
  if (problem && Number.isInteger(problem.status) && problem.status >= 400 && problem.status <= 599 && validCode(problem.code)) {
    return failure(problem.code, guidance.get(problem.code) ??
      'Check the read credential, workflow inputs, and Gregale API availability.');
  }
  return failure('invalid_restore_drill_report', 'Check that the pinned Gregale CLI supports the requested drill check mode.');
}

function publish(result) {
  const directory = mkdtempSync(join(env.RUNNER_TEMP || tmpdir(), 'gregale-postgres-restore-drill-'));
  const file = join(directory, 'report.json');
  const report = {
    schema_version: 1,
    database_id: !policyMode && validUUID(database) ? database : undefined,
    organization: validOrganization ? organization : undefined,
    ...result,
  };
  writeFileSync(file, JSON.stringify(report, null, 2) + '\n', { mode: 0o600 });
  appendFileSync(env.GITHUB_OUTPUT, 'status=' + report.status + '\ncode=' + report.code +
    '\nreport-file=' + file + '\nreport-id=' + randomUUID() + '\n');
  if (env.GITHUB_STEP_SUMMARY) {
    const lines = ['### Gregale PostgreSQL restore drill', '',
      'Status **' + report.status + '** (`' + report.code + '`)'];
    if (report.database_id) lines.push('Database ID `' + report.database_id + '`');
    if (report.expected_schedule_revision) {
      lines.push('Reviewed revision `' + report.expected_schedule_revision + '`',
        'Live revision `' + (report.observed_schedule_revision || 'none returned') + '`',
        'Maximum age ' + report.max_age_seconds + ' seconds');
    }
    if (report.check_age_seconds !== undefined) lines.push('Evidence age ' + report.check_age_seconds + ' seconds');
    if (report.latest_run_id) lines.push('Latest run `' + report.latest_run_id + '`');
    if (report.databases) {
      const count = report.databases.filter(item => item.passed).length;
      lines.push('', count + ' of ' + report.databases.length + ' databases passed', '');
      for (const item of report.databases) {
        const age = item.check_age_seconds === undefined ? '' : ', evidence age ' + item.check_age_seconds + 's';
        const revision = item.expected_schedule_revision
          ? ', reviewed `' + item.expected_schedule_revision + '`, live `' + (item.observed_schedule_revision || 'none returned') + '`'
          : '';
        lines.push('- `' + item.database_id + '` **' + item.status + '** (`' + item.code + '`)' + revision + age);
      }
    }
    lines.push('', report.next_action, '');
    appendFileSync(env.GITHUB_STEP_SUMMARY, lines.join('\n'));
  }
  if (!report.passed) console.error('::error::PostgreSQL restore drill gate ' + report.status + ' (' + report.code + '). ' + report.next_action);
}

const result = check();
publish(result);
process.exitCode = result.passed ? 0 : 1;
