import { appendFileSync, readFileSync, writeFileSync } from 'node:fs';
import { readReleaseRecord, receiptRecordTarget } from '../../../../examples/postgres-recovery-webhook/context.mjs';

const [path, status, recordPath] = process.argv.slice(2);
const exitCodes = new Map([['retry', '0'], ['wait', '1'], ['replan', '1'], ['renew_approval', '1'], ['error', '2']]);

function githubRun() {
  const { GITHUB_REPOSITORY: repository, GITHUB_REPOSITORY_ID: repository_id,
    GITHUB_WORKFLOW_REF: workflow_ref, GITHUB_RUN_ID: run_id,
    GITHUB_RUN_ATTEMPT: run_attempt, GITHUB_SHA: commit_sha } = process.env;
  const id = /^[1-9][0-9]{0,19}$/;
  if (!/^[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+$/.test(repository ?? '') ||
      !workflow_ref?.startsWith(`${repository}/.github/workflows/`) || workflow_ref.length > 1024 ||
      /[\x00-\x20\x7f]/.test(workflow_ref) || ![repository_id, run_id, run_attempt].every(value => id.test(value ?? '')) ||
      !/^[0-9a-f]{40}$/.test(commit_sha ?? '')) {
    return undefined;
  }
  return { repository, repository_id, workflow_ref, run_id, run_attempt, commit_sha };
}

try {
  let report = JSON.parse(readFileSync(path, 'utf8'));
  if (report.schema_version !== 1 || report.evidence_source !== 'receipt' || exitCodes.get(report.outcome) !== status ||
      typeof report.code !== 'string' || !/^[a-z0-9_]{1,100}$/.test(report.code)) {
    throw new Error('invalid recovery report');
  }
  const retryUntil = report.outcome === 'retry' ? report.promotion_handoff?.retry_until : '';
  if (report.outcome === 'retry' && (typeof retryUntil !== 'string' ||
      !/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/.test(retryUntil) ||
      !Number.isFinite(Date.parse(retryUntil)))) {
    throw new Error('invalid retry deadline');
  }
  if (report.outcome === 'error' && recordPath) {
    try {
      report = { ...receiptRecordTarget(await readReleaseRecord(recordPath)), ...report };
    } catch {
      // Invalid input still gets a run diagnostic without recovery coordinates.
    }
  }
  report.github = githubRun();
  writeFileSync(path, JSON.stringify(report) + '\n');
  appendFileSync(process.env.GITHUB_OUTPUT, [
    `outcome=${report.outcome}`, `code=${report.code}`, `retry-until=${retryUntil}`, `report-file=${path}`, '',
  ].join('\n'));
} catch {
  process.exitCode = 1;
}
