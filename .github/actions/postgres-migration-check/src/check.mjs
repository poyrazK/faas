import { spawnSync } from 'node:child_process';
import { appendFileSync, readFileSync } from 'node:fs';
import { posix } from 'node:path';
import { fileURLToPath } from 'node:url';

const issue = (status, code, nextAction, fields = {}) => ({ status, code, nextAction, ...fields });
const sha = /^[0-9a-f]{40}$/;
const codePattern = /^[a-z0-9_]{1,100}$/;
const runID = /^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/;
const env = process.env;
const app = env.INPUT_APP;
const mode = env.INPUT_REQUIRE_TRAFFIC_PASS ?? 'false';
const writerMode = env.INPUT_REQUIRE_WRITER_PASS ?? 'false';
const writerMigration = env.INPUT_WRITER_MIGRATION ?? '';
const validCode = (value) => typeof value === 'string' && codePattern.test(value);

class CheckBlocked extends Error {
  constructor(code, nextAction) {
    super(code);
    this.decision = issue('blocked', code, nextAction);
  }
}

function readPullRequest() {
  if (env.GITHUB_EVENT_NAME !== 'pull_request') {
    throw new CheckBlocked('pull_request_event_required', 'Run this Action in a pull_request workflow.');
  }
  let event;
  try {
    event = JSON.parse(readFileSync(env.GITHUB_EVENT_PATH, 'utf8'));
  } catch {
    throw new CheckBlocked('invalid_pull_request_event', 'Rerun the check with a GitHub pull request event payload.');
  }
  const pr = event?.pull_request;
  const number = event?.number;
  const base = pr?.base?.sha;
  const head = pr?.head?.sha;
  if (!Number.isSafeInteger(number) || number < 1 || pr?.number !== number ||
      typeof base !== 'string' || !sha.test(base) || /^0+$/.test(base) ||
      typeof head !== 'string' || !sha.test(head) || /^0+$/.test(head)) {
    throw new CheckBlocked('invalid_pull_request_event', 'Use a pull request event with both full commit SHAs.');
  }
  const repositoryID = env.GITHUB_REPOSITORY_ID;
  if (!/^[1-9][0-9]*$/.test(repositoryID ?? '') ||
      String(pr.base?.repo?.id) !== repositoryID || String(pr.head?.repo?.id) !== repositoryID) {
    throw new CheckBlocked('repository_not_eligible', 'Use a pull request whose base and head belong to the app’s linked repository.');
  }
  if (pr.draft === true || pr.state !== 'open') {
    throw new CheckBlocked('pull_request_inactive', 'Open the pull request and mark it ready for review, then rerun the check.');
  }
  return { number, base, head };
}

function childEnv() {
  const child = { ...env };
  for (const name of ['INPUT_API_KEY', 'GREGALE_TOKEN', 'FAAS_TOKEN', 'BASH_ENV']) {
    delete child[name];
  }
  return child;
}

function installCLI() {
  const verifier = fileURLToPath(new URL('./verified-cli.sh', import.meta.url));
  const deploy = fileURLToPath(new URL('../../deploy/', import.meta.url));
  const verified = spawnSync('bash', [verifier, deploy], { env: childEnv(), encoding: 'utf8' });
  if (verified.status !== 0 || !verified.stdout?.trim()) {
    throw new CheckBlocked('bundled_cli_unavailable', 'Pin the Action to a Gregale release bundle with a checksummed CLI for this runner.');
  }
  return verified.stdout.trim();
}

function invoke(cli, args, token) {
  const child = childEnv();
  if (token) {
    child.GREGALE_TOKEN = token;
    child.GREGALE_API_URL = 'https://api.gregale.dev';
  }
  return spawnSync(cli, ['--non-interactive', '--json', 'postgres', 'migration', ...args], {
    cwd: env.GITHUB_WORKSPACE, env: child, encoding: 'utf8',
  });
}

function jsonObject(text) {
  try {
    const value = JSON.parse(text);
    return value && typeof value === 'object' && !Array.isArray(value) ? value : null;
  } catch {
    return null;
  }
}

function preflight(cli, pr) {
  const result = invoke(cli, ['preflight', '--app', app, '--root', env.INPUT_ROOT ?? '.',
    '--base-ref', pr.base, '--head-ref', pr.head]);
  const report = jsonObject(result.stdout);
  if (!report || report.app !== app || !Array.isArray(report.findings)) {
    return issue('error', 'invalid_preflight_report', 'Check that the pinned CLI supports migration preflight.');
  }
  const finding = report.findings[0];
  // A local validation failure may precede resolution of one or both refs.
  if (result.status === 1 && report.status === 'blocked' && validCode(finding?.code)) {
    return issue('blocked', finding.code, finding.next_action, { path: finding.path });
  }
  if (result.status !== 0 || report.base_sha !== pr.base || report.head_sha !== pr.head) {
    return issue('error', 'invalid_preflight_report', 'Check out both event commits and rerun preflight with the pinned CLI.');
  }
  const setup = report.traffic_setup;
  if (setup?.status === 'invalid' && validCode(setup.code)) {
    return issue('blocked', setup.code, setup.next_action, { path: setup.path });
  }
  if (report.status === 'skipped' && finding?.code === 'no_new_migrations') {
    const action = setup?.status === 'pending_base_merge' ? setup.next_action : 'No hosted rehearsal is required for this change.';
    return issue('skipped', finding.code, action);
  }
  if (report.status === 'skipped' && finding?.code === 'repository_not_opted_in') {
    return issue('blocked', finding.code, finding.next_action, { path: finding.path });
  }
  if (report.status !== 'ready' || !Number.isSafeInteger(report.new_migrations) || report.new_migrations < 1) {
    return issue('error', 'invalid_preflight_report', 'Read the local preflight for these commits and check the bundled CLI version.');
  }
  if (mode === 'true' && setup?.status !== 'enabled') {
    const code = validCode(setup?.code) ? setup.code : 'traffic_workload_required';
    return issue('blocked', code, setup?.next_action ?? 'Merge a valid traffic workload into the linked production branch.', { path: setup?.path });
  }
  return issue('ready', 'rehearsal_preflight_passed', 'Wait for the hosted rehearsal.',
    { coverage: trafficCoverage(report.traffic_coverage, true), workloads: trafficWorkloads(report.traffic_workloads, true) });
}

function hosted(cli, pr, token) {
  const flags = [];
  if (mode === 'true') flags.push('--require-traffic-pass');
  if (writerMode === 'true') flags.push('--require-writer-pass', '--writer-migration', writerMigration);
  if (!flags.length) flags.push('--require-pass');
  const result = invoke(cli, ['status', '--app', app, '--pr', String(pr.number),
    '--base-sha', pr.base, '--head-sha', pr.head, ...flags, '--wait', '--timeout', env.INPUT_TIMEOUT ?? '5m'], token);
  const report = jsonObject(result.stdout);
  const readiness = report?.readiness;
  const pairMatches = report?.base_sha === pr.base && report?.head_sha === pr.head;
  const run = report?.run;
  const matchingRun = pairMatches && run?.base_sha === pr.base && run?.head_sha === pr.head && runID.test(run?.run_id ?? '');
  const completed = matchingRun && ['passed', 'failed'].includes(report.status) && run.status === report.status;
  const fields = { run: matchingRun ? run.run_id : '', coverage: completed ? trafficCoverage(report.traffic_coverage) : null,
    workloads: completed ? trafficWorkloads(report.traffic_workloads) : [],
    fixes: completed ? fixSuggestions(report, pr) : [],
    writer: writerMode === 'true' && completed && report.app === app && report.pr === pr.number ? writerEvidence(report, pr) : null };
  if (report?.app === app && report?.pr === pr.number && typeof readiness?.passed === 'boolean') {
    if (result.status === 3 && report.wait?.code === 'rehearsal_wait_timeout') {
      const action = fields.writer?.status === 'pending'
        ? 'The staged writer rehearsal is still pending. Rerun this job for the same commits.'
        : 'Check the hosted rehearsal and rerun this job for the same commits.';
      return issue('timed_out', report.wait.code, action, fields);
    }
    if (result.status === 130 && report.wait?.code === 'rehearsal_wait_interrupted') {
      return issue('interrupted', report.wait.code, 'Rerun the job if the pull request still has these commits.', fields);
    }
    const expectedPass = writerMode === 'true' ? 'writer_cases_passed' : mode === 'true' ? 'traffic_budget_passed' : 'rehearsal_passed';
    const required = report.traffic_setup?.workloads;
    const namedPolicy = Array.isArray(required) && required.length > 0;
    if (mode === 'true' && matchingRun && readiness.passed && namedPolicy &&
        (required.length !== fields.workloads.length || required.some((name, i) => {
          const workload = fields.workloads[i];
          return name !== workload.name || workload.status !== 'passed' || workload.budget?.code !== 'traffic_budget_passed' ||
            (report.traffic_setup.coverage === 'all_flagged' &&
              (!workload.coverage?.files.length || workload.coverage.analysis || workload.coverage.files.some((file) => file.status !== 'passed')));
        }))) {
      return issue('insufficient_evidence', 'traffic_budget_unavailable', 'Use a current rehearsal with passing evidence for every required workload.', fields);
    }
    if (mode === 'true' && matchingRun && readiness.passed && !namedPolicy && report.traffic_setup?.coverage === 'all_flagged' &&
        (!fields.coverage?.files.length || fields.coverage.analysis || fields.coverage.files.some((file) => file.status !== 'passed'))) {
      return issue('insufficient_evidence', 'traffic_budget_unavailable', 'Use a current Gregale rehearsal with per-file evidence for these commits.', fields);
    }
    if (result.status === 0 && readiness.passed && readiness.status === 'passed' &&
        readiness.code === expectedPass && matchingRun) {
      if (writerMode === 'true' && (!completed || report.status !== 'passed' || !fields.writer ||
          fields.writer.status !== 'passed' || fields.writer.code !== expectedPass ||
          !fields.writer.run || !fields.writer.cases.length || fields.writer.cases.some((item) => item.status !== 'passed'))) {
        return issue('insufficient_evidence', 'writer_rehearsal_evidence_invalid', 'Use current writer evidence for the selected migration and commit pair.', fields);
      }
      if (writerMode === 'true' && mode === 'true' &&
          (report.traffic_budget?.code !== 'traffic_budget_passed' || report.traffic_budget?.status !== 'passed')) {
        return issue('insufficient_evidence', 'traffic_budget_unavailable', 'Use current passing evidence for both required gates.', fields);
      }
      return issue('passed', expectedPass, 'Continue with the verified rehearsal.', fields);
    }
    if (result.status === 1 && !readiness.passed && validCode(readiness.code) && !readiness.code.includes(token) &&
        ['failed', 'blocked', 'stale', 'expired', 'inactive', 'skipped', 'unverified', 'insufficient_evidence'].includes(readiness.status)) {
      const budget = report.traffic_budget;
      if (pairMatches && budget?.code === readiness.code && budget.status === readiness.status) {
        const workload = fields.workloads.find((item) => item.name === budget.workload && item.status === 'failed' &&
          item.budget?.code === budget.code && item.budget?.path === budget.path);
        const replay = matchingRun && mode === 'true' && report.status === 'passed' && run.status === 'passed' && readiness.status === 'failed' &&
          ['traffic_lock_timeout', 'traffic_latency_budget_exceeded'].includes(readiness.code) &&
          (!budget.workload || workload)
          ? replayArguments(report, pr, true, workload?.name) : null;
        return issue(readiness.status, readiness.code, budget.next_action, {
          ...fields, path: budget.path, detail: budgetDetail(budget), replay,
        });
      }
      if (writerMode === 'true' && matchingRun && readiness.code.startsWith('writer_')) {
        const replay = readiness.code === 'writer_cases_failed'
          ? fields.writer?.cases.find((item) => item.status === 'failed' && item.verifyArgs)?.verifyArgs : null;
        return issue(readiness.status, readiness.code, writerNextAction(readiness.code), { ...fields, path: writerMigration, replay });
      }
      const nextAction = readiness.status === 'stale'
        ? 'Rerun the workflow for the current base and head commits.'
        : 'Read the hosted migration status and smoke results, then resolve the reported blocker.';
      // A hosted skip after local preflight found a migration still fails CI.
      const replay = matchingRun && readiness.status === 'failed' && report.status === 'failed' && run.status === 'failed' && replayableSQLFailure(run)
        ? replayArguments(report, pr, false) : null;
      return issue(readiness.status === 'skipped' ? 'blocked' : readiness.status, readiness.code, nextAction, { ...fields, replay });
    }
  }
  if (!report && result.status && result.stderr) {
    // CLI request errors are emitted as JSON on stderr. Never publish raw diagnostics.
    const problem = result.stderr.split('\n').map(jsonObject).findLast((record) => validCode(record?.code));
    if (problem && !problem.code.includes(token)) {
      return issue('error', problem.code, 'Check the scoped postgres:read credential, app access, and hosted rehearsal status.');
    }
  }
  return issue('error', 'invalid_hosted_report', 'Check the pinned CLI, app, and hosted wait inputs, then rerun the check.');
}

function validWriterMigration(file) {
  const secret = env.INPUT_API_KEY?.trim();
  return typeof file === 'string' && file.length <= 1024 && file.endsWith('.sql') &&
    !(secret && file.includes(secret)) && !/[\\\u0000-\u001f\u007f-\u009f\u2028\u2029]/.test(file) &&
    !posix.isAbsolute(file) && !file.startsWith('../') && posix.normalize(file) === file &&
    posix.basename(posix.dirname(file)) === 'migrations';
}

function writerEvidence(report, pr) {
  const writer = report.writer_compatibility;
  const secret = env.INPUT_API_KEY?.trim();
  const safeCode = (value) => validCode(value) && !(secret && value.includes(secret));
  if (writer?.path !== writerMigration || !validWriterMigration(writer.path) || !safeCode(writer.code) ||
      !['not_configured', 'pending', 'blocked', 'passed', 'failed', 'incomplete'].includes(writer.status)) return null;
  const run = runID.test(writer.run_id ?? '') && writer.run_id !== report.run.run_id ? writer.run_id : '';
  const route = replayArguments(report, pr, false);
  const root = route?.[4];
  const major = writer.postgres_major;
  const validIdentity = run && root && posix.dirname(writer.path) === posix.join(root, 'migrations') &&
    writer.fixture_path === posix.join(root, 'rehearsal/writers', posix.basename(writer.path, '.sql') + '.json') &&
    major === report.run.tested_postgres_major;
  const seen = new Set();
  const cases = writer.cases ?? [];
  if (!Array.isArray(cases) || cases.length > 8 || cases.some((item) => {
    if (!validWorkloadName(item?.name) || seen.has(item.name) || !safeCode(item.code) ||
      !['passed', 'failed', 'unavailable', 'not_run'].includes(item.status) ||
      (item.check && !['write', 'parity', 'legacy_read'].includes(item.check))) return true;
    seen.add(item.name);
    return false;
  })) return null;
  if (writer.status === 'passed' && (!validIdentity || cases.some((item) =>
    item.code !== 'writer_case_passed' || !Number.isSafeInteger(item.rows_affected) || item.rows_affected < 1 || item.check))) return null;
  return { run, status: writer.status, code: writer.code, path: writer.path, cases: cases.map((item) => {
    const args = ['postgres', 'migration', 'suggest', '--root', root, '--base-ref', pr.base,
      '--head-ref', pr.head, '--file', writer.path, '--verify', '--major', String(major), '--writer-case', item.name, '--json'];
    return { name: item.name, status: item.status, code: item.code, check: item.check,
      verifyArgs: validIdentity && item.status === 'failed' && JSON.stringify(item.verify_args) === JSON.stringify(args) ? args : null };
  }) };
}

function writerNextAction(code) {
  switch (code) {
    case 'writer_cases_not_configured': return 'Commit a writer fixture for the selected migration and rerun the PR check.';
    case 'writer_migration_mismatch': return 'Select the migration covered by the hosted writer rehearsal.';
    case 'writer_cases_failed': return 'Review the failed writer case and rerun it locally against these commits.';
    default: return 'Review hosted writer compatibility for the selected migration and exact commits.';
  }
}

function replayableSQLFailure(run) {
  if (['base_smoke', 'candidate_smoke'].includes(run.step)) return run.code === 'runtime_incompatible';
  return ['base_migrations', 'fixtures', 'candidate_migrations'].includes(run.step) &&
    ['sql_failed', 'statement_timed_out', 'migration_transaction_open'].includes(run.code);
}

function replayArguments(report, pr, requireTraffic, workload) {
  const major = report.run.tested_postgres_major;
  const root = report.app_root;
  const secret = env.INPUT_API_KEY?.trim();
  if (!Number.isInteger(major) || major < 15 || major > 18 ||
      typeof root !== 'string' || !root || root.length > 1024 || (secret && root.includes(secret)) ||
      /[\\\u0000-\u001f\u007f-\u009f\u2028\u2029]/.test(root) ||
      posix.isAbsolute(root) || root === '..' || root.startsWith('../') || posix.normalize(root) !== root) return null;
  const args = ['postgres', 'migration', 'replay', '--root', root, '--base-ref', pr.base,
    '--head-ref', pr.head, '--major', String(major), '--json'];
  if (requireTraffic) args.push('--require-traffic-pass');
  if (workload) args.push('--workload', workload);
  return args;
}

function fixSuggestions(report, pr) {
  const replay = replayArguments(report, pr, false);
  if (!replay || report.status !== 'passed' || !Array.isArray(report.fix_suggestions) || report.fix_suggestions.length > 50) return [];
  const observed = new Map();
  const addTimeout = (budget, workload = '') => {
    if (budget?.status === 'failed' && budget.code === 'traffic_lock_timeout' && !observed.has(budget.path)) {
      observed.set(budget.path, workload);
    }
  };
  addTimeout(report.traffic_budget, report.traffic_budget?.workload);
  for (const file of trafficCoverage(report.traffic_coverage)?.files ?? []) {
    if (file.path === file.budget?.path) addTimeout(file.budget);
  }
  for (const item of trafficWorkloads(report.traffic_workloads)) {
    addTimeout(item.budget, item.name);
    for (const file of item.coverage?.files ?? []) {
      if (file.path === file.budget?.path) addTimeout(file.budget, item.name);
    }
  }
  const root = report.app_root;
  const major = String(report.run.tested_postgres_major);
  const secret = env.INPUT_API_KEY?.trim();
  const seen = new Set();
  return report.fix_suggestions.flatMap((hint) => {
    const file = hint?.path;
    const plan = hint?.code === 'review_staged_column_type_change' && hint.finding_code === 'column_type_change_may_rewrite';
    const index = hint?.code === 'review_concurrent_index' && hint.finding_code === 'index_build_blocks_writes';
    if ((!plan && !index) || typeof file !== 'string' || !file.endsWith('.sql') || file.length > 1024 ||
        /[\\\u0000-\u001f\u007f-\u009f\u2028\u2029]/.test(file) || (secret && file.includes(secret)) ||
        posix.normalize(file) !== file || posix.dirname(file) !== posix.join(root, 'migrations')) return [];
    if (index && !observed.has(file) ||
        plan && (!Array.isArray(report.lock_risks) || !report.lock_risks.some((risk) => risk?.path === file && risk.code === hint.finding_code))) return [];
    const stages = plan ? stagedFixSteps(hint.stages) : null;
    const key = hint.code + '/' + file;
    if (seen.has(key) || (plan && !stages)) return [];
    const preview = ['postgres', 'migration', 'suggest', '--root', root, '--base-ref', pr.base,
      '--head-ref', pr.head, '--file', file, '--json'];
    const workload = index ? observed.get(file) : '';
    if ((hint.workload ?? '') !== workload || (workload && !validWorkloadName(workload))) return [];
    if (workload) preview.push('--workload', workload);
    const verify = [...preview, '--verify', '--major', major];
    if (JSON.stringify(hint.preview_args) !== JSON.stringify(preview) ||
        JSON.stringify(hint.verify_args) !== JSON.stringify(verify)) return [];
    seen.add(key);
    return [{
      code: hint.code, finding_code: hint.finding_code, path: file,
      ...(workload ? { workload } : {}),
      ...(Number.isSafeInteger(hint.line) && hint.line > 0 ? { line: hint.line } : {}),
      prerequisites: plan ? ['nullable_nonkey_integer_column', 'single_column_primary_key', 'base_traffic_workload']
        : ['nontransactional_runner', 'ordinary_nonpartitioned_table', 'base_traffic_workload'],
      ...(plan ? { stages, blockers: [{ code: 'column_widening_local_review_required',
        next_action: 'Run the preview against the pinned commits to check the statement and committed table definition.' }] } : {}),
      preview_args: preview, verify_args: verify,
    }];
  });
}

function stagedFixSteps(value) {
  const expected = ['expand', 'dual_write', 'backfill', 'validate', 'switch_reads', 'retire'];
  if (!Array.isArray(value) || value.length !== expected.length ||
      value.some((step, i) => step?.id !== expected[i] || typeof step.action !== 'string')) return null;
  const strings = (items) => Array.isArray(items) ? items.slice(0, 4).map((item) => singleLine(item, 300)).filter(Boolean) : [];
  return value.map(({ id, action, checks, application_changes }) => ({
    id, action: singleLine(action, 300), checks: strings(checks), application_changes: strings(application_changes),
  }));
}

function shellWord(value) {
  return /^[a-zA-Z0-9_./=-]+$/.test(value) ? value : "'" + value.replaceAll("'", "'\"'\"'") + "'";
}

function trafficCoverage(value, preview = false) {
  if (value?.mode !== 'all_flagged' || !Number.isSafeInteger(value.probe_limit) ||
      value.probe_limit < 1 || value.probe_limit > 50 || !Array.isArray(value.files) || value.files.length > 50) return null;
  const statuses = preview ? ['scheduled', 'unmeasured'] : ['passed', 'failed', 'unmeasured'];
  if (value.files.some((file) => !statuses.includes(file?.status) || !validCode(file.code) ||
      typeof file.path !== 'string' || !file.path.endsWith('.sql') || file.path.length > 1024)) return null;
  const analysis = value.analysis_code ?? '';
  if (analysis !== '' && !['traffic_analysis_truncated', 'traffic_analysis_unavailable'].includes(analysis)) return null;
  return { limit: value.probe_limit, analysis, files: value.files };
}

function validWorkloadName(name) {
  const secret = env.INPUT_API_KEY?.trim();
  return typeof name === 'string' && /^[a-z][a-z0-9-]{0,31}$/.test(name) && (!secret || !name.includes(secret));
}

function trafficWorkloads(value, preview = false) {
  if (!Array.isArray(value) || value.length > 2) return [];
  const statuses = preview ? ['scheduled', 'unmeasured'] : ['passed', 'failed', 'unmeasured'];
  const names = new Set();
  const results = [];
  for (const item of value) {
    if (!validWorkloadName(item?.name) || names.has(item.name) || !statuses.includes(item.status)) return [];
    names.add(item.name);
    results.push({ name: item.name, status: item.status, path: item.path, budget: item.budget,
      coverage: trafficCoverage(item.traffic_coverage, preview) });
  }
  return results;
}

function budgetDetail(budget) {
  const { operation, limit_ms: limit, observed_ms: observed } = budget;
  if ((operation !== 'read' && operation !== 'write') || !Number.isSafeInteger(limit) || limit < 0) return '';
  if (budget.code === 'traffic_lock_timeout') {
    return `The migration blocked the synthetic ${operation} until its ${limit} ms lock timeout.`;
  }
  if (budget.code === 'traffic_latency_budget_exceeded' && Number.isSafeInteger(observed) && observed > limit) {
    return `The synthetic ${operation} took ${observed} ms longer than its baseline (limit ${limit} ms).`;
  }
  return '';
}

function singleLine(value, limit) {
  const text = typeof value === 'string' ? value.replace(/[\u0000-\u001f\u007f-\u009f\u2028\u2029]/g, ' ').trim() : '';
  const secret = env.INPUT_API_KEY?.trim();
  return (secret ? text.replaceAll(secret, '[redacted]') : text).slice(0, limit);
}

function writeResult(result, pr) {
  const nextAction = singleLine(result.nextAction, 500) || 'Read the migration check details and rerun if needed.';
  const run = result.run ?? '';
  const replay = result.replay ? JSON.stringify(result.replay) : '';
  const fixes = JSON.stringify(result.fixes ?? []);
  appendFileSync(env.GITHUB_OUTPUT, `status=${result.status}\ncode=${result.code}\nnext_action=${nextAction}\nrun_id=${run}\nreplay_args=${replay}\nfix_suggestions=${fixes}\n`);
  if ((result.status === 'ready' && !result.coverage && !result.workloads?.length) || !env.GITHUB_STEP_SUMMARY) return;
  const escape = (value) => value.replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('>', '&gt;');
  const lines = ['### Gregale PostgreSQL migration check', '',
    `- Result <code>${result.status}</code> (<code>${result.code}</code>)`];
  if (pr) {
    lines.push(`- Pull request #${pr.number}`, `- Base <code>${pr.base}</code>`, `- Head <code>${pr.head}</code>`);
  }
  const file = singleLine(result.path, 1024);
  if (file) lines.push(`- File <code>${escape(file)}</code>`);
  if (run) lines.push(`- Rehearsal <code>${run}</code>`);
  if (result.detail) lines.push('', result.detail);
  if (result.coverage) {
    const { files, limit, analysis } = result.coverage;
    lines.push('', `Traffic coverage across flagged migration files (up to ${limit} probes).`);
    if (analysis) lines.push('', `Analysis <code>${analysis}</code>`);
    if (!files.length) lines.push('', 'No eligible migration files.');
    for (const file of files) {
      const detail = file.budget?.code === file.code ? budgetDetail(file.budget) : '';
      lines.push(`- <code>${escape(singleLine(file.path, 1024))}</code> · ${file.status} (<code>${escape(singleLine(file.code, 100))}</code>) ${detail}`.trimEnd());
    }
  }
  for (const workload of result.workloads ?? []) {
    const path = singleLine(workload.budget?.path || workload.path, 1024);
    const code = singleLine(workload.budget?.code, 100);
    lines.push('', `Workload <code>${workload.name}</code> · ${workload.status}${code ? ` (<code>${escape(code)}</code>)` : ''}${path ? ` · <code>${escape(path)}</code>` : ''}`);
    for (const file of workload.coverage?.files ?? []) {
      lines.push(`- <code>${escape(singleLine(file.path, 1024))}</code> · ${file.status} (<code>${escape(singleLine(file.code, 100))}</code>)`);
    }
  }
  if (result.writer) {
    const writer = result.writer;
    lines.push('', `Staged writer compatibility · ${writer.status} (<code>${writer.code}</code>) · <code>${escape(singleLine(writer.path, 1024))}</code>`);
    if (writer.run) lines.push(`- Writer rehearsal <code>${writer.run}</code>`);
    for (const item of writer.cases) {
      lines.push(`- <code>${item.name}</code> · ${item.status} (<code>${item.code}</code>)${item.check ? ` · <code>${item.check}</code>` : ''}`);
    }
  }
  if (result.replay) {
    const command = ['gregale', ...result.replay.map(shellWord)].join(' ');
    lines.push('', 'Replay locally from a checkout containing both commits.', '', `<pre><code>${escape(command)}</code></pre>`);
  }
  if (result.fixes?.length) {
    for (const fix of result.fixes) {
      if (fix.stages) {
        lines.push('', 'Review a staged column widening plan.');
        for (const stage of fix.stages) {
          lines.push(`- <code>${stage.id}</code> · ${escape(stage.action)}`);
        }
      } else {
        lines.push('', 'Review a concurrent index build. Confirm the runner executes this migration outside a transaction block before supplying the runner mode.');
      }
      const command = ['gregale', ...fix.preview_args.map(shellWord)].join(' ');
      lines.push('', `File <code>${escape(fix.path)}</code>${fix.line ? ` line ${fix.line}` : ''} (<code>${fix.finding_code}</code>)`,
        '', `<pre><code>${escape(command)}</code></pre>`);
    }
  }
  lines.push('', `<p>${escape(nextAction)}</p>`, '');
  appendFileSync(env.GITHUB_STEP_SUMMARY, lines.join('\n') + '\n');
}

let pr;
let result;
try {
  pr = readPullRequest();
  if (!/^[a-z0-9][a-z0-9-]{1,38}[a-z0-9]$/.test(app ?? '') || app.startsWith('tag-')) {
    throw new CheckBlocked('invalid_app', 'Set app to the Gregale slug that owns the hosted rehearsal.');
  }
  if (mode !== 'true' && mode !== 'false') {
    throw new CheckBlocked('invalid_traffic_mode', 'Set require-traffic-pass to true or false.');
  }
  if (writerMode !== 'true' && writerMode !== 'false') {
    throw new CheckBlocked('invalid_writer_mode', 'Set require-writer-pass to true or false.');
  }
  if (writerMode === 'true' ? !validWriterMigration(writerMigration) : writerMigration !== '') {
    throw new CheckBlocked('invalid_writer_migration', 'Use require-writer-pass with writer-migration set to a repository-relative migrations/*.sql file.');
  }
  if (process.argv[2] === 'preflight') {
    result = preflight(installCLI(), pr);
  } else {
    const token = env.INPUT_API_KEY?.trim();
    if (!token) {
      throw new CheckBlocked('postgres_read_credential_required', 'Supply a Gregale API key with postgres:read and access to the app.');
    }
    result = hosted(installCLI(), pr, token);
  }
} catch (error) {
  result = error instanceof CheckBlocked
    ? error.decision
    : issue('error', 'migration_check_error', 'Check the Action inputs and release bundle, then rerun the job.');
}
writeResult(result, pr);
if (!['ready', 'skipped', 'passed'].includes(result.status)) {
  console.error(`Gregale PostgreSQL migration check: ${result.status} (${result.code}). See the job summary.`);
  process.exitCode = 1;
}
