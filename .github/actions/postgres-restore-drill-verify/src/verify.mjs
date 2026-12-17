import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import {
  appendFileSync, closeSync, constants, fstatSync, mkdirSync, mkdtempSync,
  openSync, readFileSync, realpathSync, writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, isAbsolute, join, posix, relative, resolve, sep } from 'node:path';
import { fileURLToPath } from 'node:url';

const env = process.env;
const policyFile = 'recovery-gate.json';
const manifestFile = 'checkpoint.json';
const jsonLimit = 256 * 1024;
const receiptLimit = 64 * 1024;
const statuses = new Set(['passed', 'blocked', 'failed', 'interrupted']);
const origins = new Set(['reused', 'joined', 'started', 'resumed', 'recovered']);
const preflightDecisions = new Set(['reuse', 'wait', 'start', 'replay', 'review', 'unavailable']);

class VerificationError extends Error {
  constructor(code) {
    super(code);
    this.code = code;
  }
}

const fail = code => { throw new VerificationError(code); };
const digest = bytes => createHash('sha256').update(bytes).digest('hex');
const validCode = value => typeof value === 'string' && /^[a-z0-9_]{1,100}$/.test(value);
const validUUID = value => typeof value === 'string' && /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/.test(value) &&
  value !== '00000000-0000-0000-0000-000000000000';
const validDigest = value => typeof value === 'string' && /^[0-9a-f]{64}$/.test(value);

function jsonObject(data) {
  try {
    const value = JSON.parse(data);
    return value && typeof value === 'object' && !Array.isArray(value) ? value : null;
  } catch {
    return null;
  }
}

function readRegularFile(root, name, limit, optional = false) {
  const path = resolve(root, name);
  const local = relative(root, path);
  if (!local || local === '..' || local.startsWith('..' + sep) || isAbsolute(local)) {
    throw new Error('Path leaves input directory');
  }
  let fd;
  try {
    if (realpathSync(path) !== path) throw new Error('Symbolic link in input path');
    fd = openSync(path, constants.O_RDONLY | constants.O_NOFOLLOW | constants.O_NONBLOCK);
  } catch (error) {
    if (optional && error.code === 'ENOENT') return null;
    throw error;
  }
  try {
    const stat = fstatSync(fd);
    if (!stat.isFile() || stat.size > limit) throw new Error('Expected a bounded regular file');
    const data = readFileSync(fd);
    if (data.length > limit) throw new Error('File exceeded its limit');
    return data;
  } finally {
    closeSync(fd);
  }
}

function writePrivateFile(root, path, contents) {
  const file = join(root, path);
  mkdirSync(dirname(file), { recursive: true, mode: 0o700 });
  writeFileSync(file, contents, { mode: 0o600, flag: 'wx' });
}

function output(fields) {
  appendFileSync(env.GITHUB_OUTPUT, Object.entries(fields).map(([name, value]) => name + '=' + value + '\n').join(''));
}

function workflowContext() {
  const run = env.GITHUB_RUN_ID ?? '';
  const rawAttempt = env.GITHUB_RUN_ATTEMPT ?? '';
  const attempt = Number(rawAttempt);
  const commit = env.GITHUB_SHA ?? '';
  const repository = env.GITHUB_REPOSITORY ?? '';
  const organization = env.INPUT_ORGANIZATION ?? '';
  const rawLimit = env.INPUT_MAX_NEW_DRILLS ?? '';
  const maxNewDrills = Number(rawLimit);
  const artifactKey = env.INPUT_ARTIFACT_KEY ?? '';
  const rawConcurrency = env.INPUT_CONCURRENCY ?? '1';
  const concurrency = Number(rawConcurrency);
  const rawDryRun = env.INPUT_DRY_RUN || 'false';
  if (!/^[1-9][0-9]*$/.test(run) || !/^[1-9][0-9]*$/.test(rawAttempt) || !Number.isSafeInteger(attempt) ||
      !/^[a-f0-9]{40}$/.test(commit) || !/^[\w.-]+\/[\w.-]+$/.test(repository) ||
      (organization && !/^[a-z0-9][a-z0-9-]{1,30}[a-z0-9]$/.test(organization)) ||
      !/^[0-9]+$/.test(rawLimit) || !Number.isSafeInteger(maxNewDrills) || maxNewDrills > 32 ||
      (artifactKey && !/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,79}$/.test(artifactKey)) ||
      !/^[1-8]$/.test(rawConcurrency) ||
      (rawDryRun !== 'true' && rawDryRun !== 'false')) {
    fail('invalid_restore_drill_inputs');
  }
  return { run, attempt, commit, repository, organization, maxNewDrills, artifactKey, concurrency, dryRun: rawDryRun === 'true' };
}

function portableReceiptPath(filename) {
  if (typeof filename !== 'string' || !filename.trim() || /[\\\x00-\x1f]/.test(filename) || posix.isAbsolute(filename)) {
    fail('invalid_restore_drill_inputs');
  }
  const path = posix.normalize(filename);
  if (path === '.' || path === '..' || path.startsWith('../') || path.endsWith('/')) {
    fail('invalid_restore_drill_inputs');
  }
  return path;
}

function readReview(root, planPath, policyPath, context) {
  const planBytes = readRegularFile(root, planPath, jsonLimit);
  const policyBytes = readRegularFile(root, policyPath, receiptLimit);
  const plan = jsonObject(planBytes);
  const policy = jsonObject(policyBytes);
  if (plan?.schema_version !== 1 || policy?.schema_version !== 1 || (plan.organization ?? '') !== context.organization ||
      !Array.isArray(plan.databases) || !Array.isArray(policy.databases) ||
      policy.databases.length < 1 || policy.databases.length > 32 || plan.databases.length !== policy.databases.length) {
    fail('invalid_restore_drill_inputs');
  }
  const rows = new Map(plan.databases.map(row => [row?.database_id, row]));
  const paths = new Set([policyFile]);
  const databases = new Set();
  const targets = policy.databases.map(target => {
    const id = target?.database_id;
    const row = rows.get(id);
    if (!validUUID(id) || databases.has(id) || !row ||
        (row.status === 'ready' && !validUUID(row.schedule_revision))) fail('invalid_restore_drill_inputs');
    const path = portableReceiptPath(target.verification_receipt);
    if ([...paths].some(file => path === file || path.startsWith(file + '/') || file.startsWith(path + '/'))) {
      fail('invalid_restore_drill_inputs');
    }
    paths.add(path);
    databases.add(id);
    return { id, path, revision: row.schedule_revision };
  });
  return {
    planBytes, policyBytes, targets,
    identity: {
      schema_version: 1,
      repository: context.repository, run_id: context.run, commit_sha: context.commit, organization: context.organization,
      plan_sha256: digest(planBytes), policy_sha256: digest(policyBytes),
    },
  };
}

function prepare() {
  const context = workflowContext();
  const workspace = realpathSync(env.GITHUB_WORKSPACE ?? process.cwd());
  const review = readReview(workspace, env.INPUT_PLAN ?? '', env.INPUT_POLICY ?? '', context);
  const directory = realpathSync(mkdtempSync(join(env.RUNNER_TEMP || tmpdir(), 'gregale-postgres-restore-verify-')));
  writePrivateFile(directory, 'plan.json', review.planBytes);
  writePrivateFile(directory, 'evidence/' + policyFile, review.policyBytes);
  const artifactSuffix = digest(JSON.stringify([review.identity, context.artifactKey]));
  const checkpointName = attempt => 'postgres-drill-checkpoint-' + artifactSuffix + '-' + attempt;
  output({
    'work-directory': directory,
    'checkpoint-name': context.dryRun ? '' : checkpointName(context.attempt),
    'previous-checkpoint': context.attempt === 1 || context.dryRun ? '' : checkpointName(context.attempt - 1),
    'evidence-name': context.dryRun ? '' : 'postgres-drill-verification-' + artifactSuffix + '-' + context.attempt,
  });
}

function readReceipt(root, path, target, organization) {
  const bytes = readRegularFile(root, path, receiptLimit, true);
  if (!bytes) return null;
  const receipt = jsonObject(bytes);
  if (receipt?.schema_version !== 1 || receipt.source_database_id !== target.id ||
      (receipt.organization ?? '') !== organization || !validUUID(receipt.schedule_revision) ||
      receipt.schedule_revision !== target.revision || !statuses.has(receipt.status) ||
      typeof receipt.passed !== 'boolean' || receipt.passed !== (receipt.status === 'passed') || receipt.receipt_write_failed === true) {
    throw new Error('Receipt differs from the reviewed target');
  }
  return { bytes, passed: receipt.passed };
}

function restorePreviousCheckpoints(directory, review, context) {
  if (context.attempt === 1) return false;
  if (env.GREG_CHECKPOINT_DOWNLOAD !== 'success') return true;
  try {
    const manifest = jsonObject(readRegularFile(directory, 'previous/' + manifestFile, jsonLimit));
    if (!manifest || manifest.run_attempt !== context.attempt - 1 || manifest.artifact_key !== context.artifactKey ||
        !Object.entries(review.identity).every(([name, value]) => manifest[name] === value) ||
        (manifest.recovery_only !== undefined && typeof manifest.recovery_only !== 'boolean') ||
        !Array.isArray(manifest.receipts) || manifest.receipts.length > review.targets.length) {
      throw new Error('Checkpoint does not match review');
    }
    const recorded = new Map();
    const ids = new Set(review.targets.map(target => target.id));
    for (const entry of manifest.receipts) {
      if (!ids.has(entry?.database_id) || recorded.has(entry.database_id) || !validDigest(entry.sha256)) {
        throw new Error('Unexpected checkpoint manifest entry');
      }
      recorded.set(entry.database_id, entry.sha256);
    }
    for (const target of review.targets) {
      const saved = readReceipt(directory, 'previous/evidence/' + target.path, target, context.organization);
      if (recorded.get(target.id) !== (saved ? digest(saved.bytes) : undefined)) {
        throw new Error('Checkpoint manifest and receipt differ');
      }
      if (saved) writePrivateFile(directory, 'evidence/' + target.path, saved.bytes);
    }
    return manifest.recovery_only === true;
  } catch {
    fail('restore_drill_checkpoint_mismatch');
  }
}

function failure(code, nextAction) {
  return { passed: false, status: 'error', code, next_action: nextAction };
}

function batchReport(result, directory, review, context) {
  const value = jsonObject(result.stdout);
  const passed = result.status === 0;
  const status = passed ? 'passed' : 'blocked';
  const code = passed ? 'restore_drill_policy_verified' : 'restore_drill_policy_verification_incomplete';
  if ((result.status !== 0 && result.status !== 1) || value?.schema_version !== 1 ||
      (value.organization ?? '') !== context.organization || value.passed !== passed || value.status !== status ||
      value.code !== code || value.max_new_drills !== context.maxNewDrills || !Number.isInteger(value.admissions_attempted) ||
      value.admissions_attempted < 0 || value.admissions_attempted > context.maxNewDrills ||
      !Array.isArray(value.databases) || value.databases.length !== review.targets.length) return null;

  const databases = [];
  for (const [index, target] of review.targets.entries()) {
    const row = value.databases[index];
    if (row?.database_id !== target.id || row.receipt_path !== join(directory, 'evidence', target.path) ||
        !statuses.has(row.status) || !validCode(row.code) || typeof row.passed !== 'boolean' || row.passed !== (row.status === 'passed') ||
        (row.passed && row.schedule_revision !== target.revision)) return null;
    databases.push({
      database_id: target.id, status: row.status, code: row.code, passed: row.passed,
      receipt_path: target.path,
      schedule_revision: validUUID(row.schedule_revision) ? row.schedule_revision : undefined,
      run_origin: origins.has(row.run_origin) ? row.run_origin : undefined,
      run_id: validUUID(row.run_id) ? row.run_id : undefined,
      request_id: validUUID(row.request_id) ? row.request_id : undefined,
      resumable: row.resumable === true || undefined,
    });
  }
  if (databases.every(row => row.passed) !== passed) return null;
  let nextAction = 'Review the database verdicts and rerun this job to resume saved requests.';
  if (passed) nextAction = 'The release gate can check these receipts.';
  else if (databases.some(row => row.code === 'restore_drill_verify_run_failed' ||
    (row.code === 'restore_drill_failed' && row.request_id && !row.resumable))) {
    nextAction = 'Resolve the failed drill, then start a new workflow run with the reviewed plan and policy if fresh evidence is still missing.';
    if (databases.some(row => row.resumable)) nextAction = 'Rerun this job to resume any pending requests. ' + nextAction;
  } else if (context.recoveryOnly) {
    nextAction = 'Read-only recovery submitted zero admissions. Retry unavailable reads or start a new reviewed workflow run if fresh evidence is still missing.';
  } else if (databases.some(row => row.code === 'restore_drill_evidence_stale' && row.request_id && !row.resumable)) {
    nextAction = 'A completed drill is stale. Start a new workflow run with the reviewed plan and policy to request fresh evidence.';
    if (databases.some(row => row.resumable)) nextAction = 'Rerun this job to resume any pending requests. ' + nextAction;
  }
  return {
    status, code, passed, admissions_attempted: value.admissions_attempted, max_new_drills: context.maxNewDrills, databases,
    next_action: nextAction,
  };
}

function preflightReport(result, directory, review, context) {
  const value = jsonObject(result.stdout);
  if ((result.status !== 0 && result.status !== 1) || value?.schema_version !== 1 || value.dry_run !== true ||
      (value.organization ?? '') !== context.organization || value.max_new_drills !== context.maxNewDrills ||
      value.admissions_attempted !== 0 || !Array.isArray(value.databases) || value.databases.length !== review.targets.length) return null;

  const databases = [];
  let admissionsNeeded = 0;
  let hasBlocker = false;
  for (const [index, target] of review.targets.entries()) {
    const row = value.databases[index];
    if (row?.database_id !== target.id || row.receipt_path !== join(directory, 'evidence', target.path) ||
        !preflightDecisions.has(row.decision) || !validCode(row.code) || row.schedule_revision !== (target.revision || undefined)) return null;
    const needsAdmission = row.decision === 'start' || row.decision === 'replay';
    const withinLimit = needsAdmission ? ++admissionsNeeded <= context.maxNewDrills : undefined;
    if (row.within_admission_limit !== withinLimit) return null;
    hasBlocker ||= row.decision === 'review' || row.decision === 'unavailable';
    databases.push({
      database_id: target.id, decision: row.decision, code: row.code, receipt_path: target.path,
      schedule_revision: validUUID(row.schedule_revision) ? row.schedule_revision : undefined,
      observed_schedule_revision: validUUID(row.observed_schedule_revision) ? row.observed_schedule_revision : undefined,
      evidence_code: validCode(row.evidence_code) ? row.evidence_code : undefined,
      run_id: validUUID(row.run_id) ? row.run_id : undefined, within_admission_limit: withinLimit,
    });
  }
  const overLimit = admissionsNeeded > context.maxNewDrills;
  const ready = !hasBlocker && !overLimit;
  const status = ready ? 'ready' : 'blocked';
  const code = hasBlocker ? 'restore_drill_policy_preflight_blocked' :
    overLimit ? 'restore_drill_policy_preflight_admission_limit_exceeded' : 'restore_drill_policy_preflight_ready';
  if ((result.status === 0) !== ready || value.status !== status || value.code !== code || value.admissions_needed !== admissionsNeeded) return null;
  return {
    status, code, admissions_needed: admissionsNeeded, admissions_attempted: 0, max_new_drills: context.maxNewDrills, databases,
    next_action: ready ? 'Run verification to generate receipts for the release gate.' :
      'Review the database decisions and the admission limit before running verification.',
  };
}

function invokeCLI(directory, review, context) {
  const apiKey = env.INPUT_API_KEY?.trim();
  if (!apiKey) return failure('postgres_verification_credential_required', 'Supply a Gregale key with access to the reviewed databases.');
  const child = { ...env };
  for (const name of ['INPUT_API_KEY', 'GREGALE_TOKEN', 'FAAS_TOKEN', 'BASH_ENV']) delete child[name];
  const deploy = fileURLToPath(new URL('../../deploy/', import.meta.url));
  const verified = spawnSync('bash', ['-euo', 'pipefail', '-c', 'source "$1/src/cli.sh" && gregale_verified_cli "$1"',
    'verify-gregale', deploy], { env: child, encoding: 'utf8', timeout: 60_000 });
  const cli = verified.stdout?.trim();
  if (verified.status !== 0 || !cli) return failure('bundled_cli_unavailable', 'Pin a Gregale release bundle with a checksummed CLI.');

  const args = ['--non-interactive', '--json'];
  if (context.organization) args.push('--org', context.organization);
  args.push('postgres', 'drill', 'policy', 'verify', '--plan', join(directory, 'plan.json'),
    '--policy', join(directory, 'evidence', policyFile), '--max-new-drills', String(context.maxNewDrills),
    '--request-key', digest(JSON.stringify(review.identity)));
  if (context.recoveryOnly) args.push('--recover');
  if (context.dryRun) args.push('--dry-run');
  if (context.concurrency > 1) args.push('--concurrency', String(context.concurrency));
  const result = spawnSync(cli, args, {
    cwd: directory, env: { ...child, GREGALE_TOKEN: apiKey, GREGALE_API_URL: 'https://api.gregale.dev' },
    encoding: 'utf8', maxBuffer: jsonLimit,
  });
  const report = context.dryRun ? preflightReport(result, directory, review, context) : batchReport(result, directory, review, context);
  if (report) return report;
  const problem = result.status > 0 && !result.stdout?.trim() ? jsonObject(result.stderr) : null;
  if (problem && Number.isInteger(problem.status) && problem.status >= 400 && problem.status <= 599 && validCode(problem.code)) {
    return failure(problem.code, 'Review the policy, credential, and current destination before retrying.');
  }
  if (context.dryRun) return failure('invalid_restore_drill_preflight_report', 'Pin a Gregale release bundle that supports restore drill preflight.');
  return failure('invalid_restore_drill_verification_report', 'Check the pinned CLI and review the saved checkpoints before retrying.');
}

function saveCheckpointManifest(directory, review, context, result) {
  const receipts = [];
  let allPassed = true;
  for (const target of review.targets) {
    const saved = readReceipt(directory, 'evidence/' + target.path, target, context.organization);
    if (saved) {
      writePrivateFile(directory, 'checkpoint/evidence/' + target.path, saved.bytes);
      receipts.push({ database_id: target.id, sha256: digest(saved.bytes) });
    }
    allPassed &&= saved?.passed === true;
  }
  writePrivateFile(directory, 'checkpoint/' + manifestFile, JSON.stringify({
    ...review.identity, artifact_key: context.artifactKey, run_attempt: context.attempt, recovery_only: context.recoveryOnly, receipts,
  }, null, 2) + '\n');
  if (result.passed && !allPassed) {
    return failure('restore_drill_receipts_incomplete', 'Rerun verification to produce all passing receipts before starting the gate.');
  }
  if (result.passed) writePrivateFile(directory, 'checkpoint/evidence/' + policyFile, review.policyBytes);
  return result;
}

function publish(directory, result, checkpointReady) {
  const checkpoint = checkpointReady ? join(directory, 'checkpoint') : '';
  const relativeReport = checkpointReady ? 'checkpoint/report.json' : 'report.json';
  const report = { schema_version: 1, ...result };
  writePrivateFile(directory, relativeReport, JSON.stringify(report, null, 2) + '\n');
  output({
    status: report.status, code: report.code, 'report-file': join(directory, relativeReport), 'checkpoint-directory': checkpoint,
  });
  if (env.GITHUB_STEP_SUMMARY) {
    const operation = report.dry_run ? 'preflight' : 'verification';
    const lines = ['### Gregale PostgreSQL restore drill ' + operation, '',
      'Status **' + report.status + '** (' + report.code + ')', ''];
    if (report.dry_run && Number.isInteger(report.admissions_needed)) {
      lines.push('Projected admission requests **' + report.admissions_needed + '** of **' + report.max_new_drills + '** allowed. Submitted **0**.', '');
    }
    for (const row of report.databases ?? []) {
      lines.push('- ' + row.database_id + ' **' + (row.decision ?? row.status) + '** (' + row.code + ')' +
        (row.within_admission_limit === false ? ', beyond admission limit' : '') +
        (row.run_origin ? ', ' + row.run_origin : '') + (row.resumable ? ', resumable' : ''));
    }
    lines.push('', report.next_action, '');
    appendFileSync(env.GITHUB_STEP_SUMMARY, lines.join('\n'));
  }
  const success = report.dry_run ? report.status === 'ready' : report.passed;
  if (!success) console.error('::error::PostgreSQL restore drill ' + report.status + ' (' + report.code + '). ' + report.next_action);
  process.exitCode = success ? 0 : 1;
}

function verify() {
  const directory = realpathSync(env.GREG_VERIFY_DIRECTORY);
  let result;
  let checkpointReady = false;
  let recoveryOnly = false;
  let dryRun = false;
  try {
    const context = workflowContext();
    dryRun = context.dryRun;
    const review = readReview(directory, 'plan.json', 'evidence/' + policyFile, context);
    if (dryRun) {
      result = invokeCLI(directory, review, context);
    } else {
      recoveryOnly = restorePreviousCheckpoints(directory, review, context);
      context.recoveryOnly = recoveryOnly;
      if (recoveryOnly) context.maxNewDrills = 0;
      result = invokeCLI(directory, review, context);
      result = saveCheckpointManifest(directory, review, context, result);
      checkpointReady = true;
    }
  } catch (error) {
    const code = error instanceof VerificationError ? error.code :
      dryRun ? 'restore_drill_preflight_unavailable' : 'restore_drill_checkpoint_unavailable';
    result = failure(code, dryRun ? 'Review the plan, policy, and preflight inputs before retrying.' :
      'Recover the previous checkpoint for this exact workflow run and reviewed inputs before retrying.');
  }
  publish(directory, dryRun ? { ...result, dry_run: true } : { ...result, recovery_only: recoveryOnly }, checkpointReady);
}

try {
  if (process.argv[2] === 'prepare') prepare();
  else verify();
} catch (error) {
  const code = error instanceof VerificationError ? error.code : 'invalid_restore_drill_inputs';
  console.error('::error::Could not prepare PostgreSQL restore drill verification (' + code + ').');
  process.exitCode = 1;
}
