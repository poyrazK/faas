import { execFile } from 'node:child_process';
import { appendFile } from 'node:fs/promises';
import { setTimeout as sleep } from 'node:timers/promises';
import { fileURLToPath } from 'node:url';
import { parseArgs, promisify } from 'node:util';
import { readReleaseRecord, receiptRecordTarget } from './context.mjs';
import { PromotionHandoffError, readReceiptHandoff, validatePromotionTarget } from './handoff.mjs';

const exec = promisify(execFile);
const receiver = fileURLToPath(new URL('./receiver.mjs', import.meta.url));
const shaPattern = /^[0-9a-f]{40}$/;
const maxWaitSeconds = 180;
const labels = {
  retry: 'Ready to retry the original promotion',
  wait: 'Waiting for backup evidence',
  replan: 'Review a fresh promotion plan',
  renew_approval: 'Renew the promotion approval',
  waiting: 'Waiting for the linked recovery or webhook',
  blocked: 'The linked recovery context is blocked',
  error: 'The recovery check could not complete',
};

function errorReport(code, target = {}) {
  return { schema_version: 1, ...target, outcome: 'error', code };
}

function decisionReport(evidence, target) {
  const handoff = evidence.promotion_handoff;
  if (handoff.action === 'retry' && !(Date.parse(handoff.retry_until) > Date.now())) {
    return errorReport('handoff_expired', target);
  }
  return { schema_version: 1, ...evidence, ...target, outcome: handoff.action, code: handoff.code };
}

function handoffError(error) {
  try {
    const output = JSON.parse(error.stdout || '{}');
    if (output.outcome === 'delivery_not_found') return 'delivery_not_found';
    const diagnostic = JSON.parse(error.stderr?.trim().split('\n').at(-1) ?? '{}');
    if (typeof diagnostic.code === 'string' && /^[a-z0-9_]{1,100}$/.test(diagnostic.code)) {
      return diagnostic.code;
    }
  } catch {
    // A child process can fail before printing a structured diagnostic.
  }
  return 'handoff_request_failed';
}

async function releaseContext(path) {
  try {
    const { stdout } = await exec(process.execPath, [receiver, 'context', path], { timeout: 40_000, maxBuffer: 4 * 1024 * 1024 });
    return JSON.parse(stdout);
  } catch (error) {
    if (error.stdout) {
      try {
        const report = JSON.parse(error.stdout);
        if (report.schema_version === 1 && ['waiting', 'blocked', 'error'].includes(report.outcome)) return report;
      } catch {
        // Fall back to safe child diagnostics if no context report was produced.
      }
    }
    return errorReport(handoffError(error));
  }
}

function pollingLimit(budgetDeadline, pollUntil) {
  const budget = budgetDeadline - performance.now();
  const window = pollUntil - Date.now();
  return budget <= window
    ? { ms: budget, reason: 'wait_budget_exhausted' }
    : { ms: window, reason: 'poll_window_closed' };
}

async function waitForReceipt(read, waitSeconds, target) {
  const started = performance.now();
  const budgetDeadline = started + waitSeconds * 1000;
  let pollUntil = Infinity;
  let reads = 0;
  let latest;
  const finish = (reason) => ({
    ...(latest ?? errorReport(reason, target)),
    polling: {
      budget_seconds: waitSeconds, reads, elapsed_ms: Math.round(performance.now() - started), stop_reason: reason,
    },
  });

  for (;;) {
    const limit = pollingLimit(budgetDeadline, pollUntil);
    if (limit.ms < 1) return finish(limit.reason);
    const signal = AbortSignal.timeout(Math.floor(limit.ms));
    reads++;
    const report = await read(signal);
    const remaining = pollingLimit(budgetDeadline, pollUntil);
    if (signal.aborted || remaining.ms <= 0) return finish(signal.aborted ? limit.reason : remaining.reason);
    latest = report;
    if (report.outcome !== 'wait') return finish('decision_returned');

    const handoff = report.promotion_handoff;
    const seconds = handoff.poll_after_seconds;
    pollUntil = Date.parse(handoff.poll_until);
    if (!Number.isSafeInteger(seconds) || seconds <= 0 || !Number.isFinite(pollUntil)) {
      return finish('polling_unavailable');
    }
    const delay = seconds * 1000;
    const next = pollingLimit(budgetDeadline, pollUntil);
    if (delay >= next.ms) return finish(next.reason);
    await sleep(delay);
  }
}

async function receiptCheck(path, waitSeconds) {
  const source = { evidence_source: 'receipt' };
  let record;
  try {
    record = await readReleaseRecord(path);
  } catch {
    return errorReport('invalid_release_record', source);
  }
  const target = { ...source, ...receiptRecordTarget(record) };
  if (process.env.GITHUB_SHA !== undefined && process.env.GITHUB_SHA !== target.commit_sha) {
    return errorReport('reviewed_commit_mismatch', target);
  }
  const scope = { project: process.env.GREG_PROJECT, projectId: process.env.GREG_PROJECT_ID };
  if (!scope.project || !scope.projectId || !process.env.GREG_MCP_URL || !process.env.GREG_MCP_ACCESS_TOKEN) {
    return errorReport('missing_receipt_configuration', target);
  }

  const read = async (signal) => {
    try {
      const handoff = await readReceiptHandoff(process.env.GREG_MCP_URL, scope, record, signal);
      return decisionReport({ ...handoff, project: scope.project, checked_at: new Date().toISOString() }, target);
    } catch (error) {
      return errorReport(error instanceof PromotionHandoffError ? error.code : 'handoff_request_failed', target);
    }
  };
  return waitSeconds === 0 ? await read() : await waitForReceipt(read, waitSeconds, target);
}

async function check() {
  let target;
  try {
    const { values: options, positionals } = parseArgs({ allowPositionals: true, options: {
      'evidence-source': { type: 'string' },
      'wait-seconds': { type: 'string' },
      'release-record': { type: 'string' },
      'commit-sha': { type: 'string' },
      'promotion-plan-id': { type: 'string' },
      'environment-id': { type: 'string' },
    } });
    const { 'evidence-source': source = 'webhook', 'wait-seconds': wait, ...values } = options;
    if (source === 'receipt') {
      if (positionals.length || Object.keys(values).length !== 1 || !values['release-record']) {
        return errorReport('invalid_ci_inputs', { evidence_source: source });
      }
      const waitSeconds = Number(wait ?? '0');
      if ((wait !== undefined && !/^\d+$/.test(wait)) || !Number.isSafeInteger(waitSeconds) || waitSeconds > maxWaitSeconds) {
        return errorReport('invalid_wait_seconds', { evidence_source: source });
      }
      return await receiptCheck(values['release-record'], waitSeconds);
    }
    if (source !== 'webhook') return errorReport('invalid_evidence_source');
    if (wait !== undefined) return errorReport('invalid_ci_inputs');
    let [deliveryId] = positionals;
    let commit = values['commit-sha'];
    let promotionPlan = values['promotion-plan-id'];
    let environment = values['environment-id'];
    let context;
    if (values['release-record'] !== undefined) {
      if (positionals.length || Object.keys(values).length !== 1) return errorReport('invalid_ci_inputs');
      context = await releaseContext(values['release-record']);
      if (context.outcome !== 'ready') return { ...context, commit_sha: context.reviewed_commit_sha };
      ({ delivery_id: deliveryId, reviewed_commit_sha: commit, promotion_plan_id: promotionPlan, environment_id: environment } = context);
    }
    validatePromotionTarget(promotionPlan, environment);
    if ((!context && positionals.length !== 1) || !deliveryId || !shaPattern.test(commit)) {
      return errorReport('invalid_ci_inputs');
    }
    target = { commit_sha: commit, promotion_plan_id: promotionPlan, environment_id: environment };
    if (process.env.GITHUB_SHA !== undefined && process.env.GITHUB_SHA !== commit) {
      return errorReport('reviewed_commit_mismatch', target);
    }

    const { stdout } = await exec(process.execPath, [
      receiver, 'handoff', deliveryId, '--promotion-plan-id', promotionPlan, '--environment-id', environment,
    ], { timeout: 40_000, maxBuffer: 4 * 1024 * 1024 });
    const evidence = JSON.parse(stdout);
    const handoff = evidence.promotion_handoff;
    if (evidence.delivery_id !== deliveryId || evidence.destination?.environment_id !== environment ||
        handoff?.plan_id !== promotionPlan || handoff.environment_id !== environment ||
        !['retry', 'wait', 'replan', 'renew_approval'].includes(handoff.action) ||
        (context && (evidence.project_id !== context.project_id || evidence.plan_id !== context.schedule_plan_id ||
          evidence.database_id !== context.database_id || evidence.operation_id !== context.operation_id))) {
      return errorReport('invalid_handoff_response', target);
    }
    return decisionReport(evidence, target);
  } catch (error) {
    return target ? errorReport(handoffError(error), target) : errorReport('invalid_ci_inputs');
  }
}

function literal(value) {
  // Render only identifier and timestamp characters from the JSON evidence.
  return typeof value === 'string' && /^[A-Za-z0-9_.:+-]{1,256}$/.test(value)
    ? `\`${value}\``
    : '`unavailable`';
}

function summary(report) {
  const lines = [
    '### Gregale PostgreSQL recovery',
    '',
    `**${labels[report.outcome]}** (${literal(report.code)})`,
    '',
  ];
  if (report.evidence_source) lines.push(`- Evidence ${literal(report.evidence_source)}`);
  if (report.commit_sha) lines.push(`- Reviewed commit ${literal(report.commit_sha)}`);
  if (report.promotion_plan_id) lines.push(`- Original promotion plan ${literal(report.promotion_plan_id)}`);
  if (report.recovery_status) lines.push(`- Linked recovery ${literal(report.operation_id)} is ${literal(report.recovery_status)}`);
  if (report.webhook) lines.push(`- Webhook status ${literal(report.webhook.status)}`);
  const destination = report.destination;
  if (destination) {
    lines.push(`- Destination ${literal(destination.environment)} (${literal(destination.environment_id)})`);
    lines.push(`- Backup status ${literal(destination.status)}`);
    for (const blocker of destination.blockers) {
      lines.push(`- Database ${literal(blocker.database_id)} is ${literal(blocker.status)} (${literal(blocker.code)})`);
    }
  } else if (report.environment_id) {
    lines.push(`- Destination ${literal(report.environment_id)}`);
  }
  if (report.checked_at) lines.push(`- Checked at ${literal(report.checked_at)}`);
  const handoff = report.promotion_handoff;
  if (handoff?.retry_until) lines.push(`- Retry before ${literal(handoff.retry_until)}`);
  if (handoff?.tool) lines.push(`- Next tool ${literal(handoff.tool)}`);
  if (handoff?.poll_until && Number.isSafeInteger(handoff.poll_after_seconds) && handoff.poll_after_seconds > 0) {
    lines.push(`- Poll every ${handoff.poll_after_seconds} seconds until ${literal(handoff.poll_until)}`);
  }
  if (report.polling) {
    lines.push(`- Read attempts ${report.polling.reads} in ${report.polling.elapsed_ms} ms (${literal(report.polling.stop_reason)})`);
  }
  return lines.join('\n') + '\n';
}

let report = await check();
if (process.env.GITHUB_STEP_SUMMARY) {
  try {
    await appendFile(process.env.GITHUB_STEP_SUMMARY, summary(report), 'utf8');
  } catch {
    report = errorReport('summary_write_failed', { evidence_source: report.evidence_source });
  }
}
console.log(JSON.stringify(report));
process.exitCode = report.outcome === 'retry' ? 0 : report.outcome === 'error' ? 2 : 1;
