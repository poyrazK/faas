import { execFile } from 'node:child_process';
import { promisify } from 'node:util';

const exec = promisify(execFile);
const recoveryTool = 'gregale_get_project_postgres_backup_schedule_recovery';
const applyTool = 'gregale_apply_environment_promotion';
const uuidPattern = /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/;

export class PromotionHandoffError extends Error {
  constructor(code) {
    super(code);
    this.code = code;
  }
}

export function validatePromotionTarget(planId, environmentId) {
  if (typeof planId !== 'string' || !/^[0-9a-f]{64}$/.test(planId) ||
      typeof environmentId !== 'string' || !uuidPattern.test(environmentId) ||
      environmentId === '00000000-0000-0000-0000-000000000000') {
    throw new PromotionHandoffError('invalid_promotion_target');
  }
}

function isCode(value) {
  return typeof value === 'string' && /^[a-z0-9_]{1,100}$/.test(value);
}

function parseToolResult(stdout) {
  try {
    return JSON.parse(stdout)?.result;
  } catch {
    return undefined;
  }
}

async function callRecoveryTool(endpoint, args, signal) {
  // The existing MCP client handles protocol negotiation and keeps the token in the environment.
  let stdout;
  try {
    ({ stdout } = await exec('gregale', [
      'mcp', 'call', '--url', endpoint, '--token-env', 'GREG_MCP_ACCESS_TOKEN',
      '--tool', recoveryTool, '--arguments', JSON.stringify(args), '--timeout', '30s', '--json',
    ], { timeout: 35_000, signal, maxBuffer: 4 * 1024 * 1024 }));
  } catch (error) {
    const result = parseToolResult(error.stdout);
    if (result?.isError === true && isCode(result.structuredContent?.code)) {
      throw new PromotionHandoffError(result.structuredContent.code);
    }
    throw new PromotionHandoffError(error.code === 'ENOENT' ? 'gregale_cli_not_found' : 'handoff_request_failed');
  }
  const result = parseToolResult(stdout);
  if (result?.isError || !result?.structuredContent) throw new PromotionHandoffError('invalid_handoff_response');
  return result.structuredContent;
}

function matchesArgs(actual, expected) {
  return actual && Object.keys(actual).length === Object.keys(expected).length &&
    Object.entries(expected).every(([key, value]) => actual[key] === value);
}

function checkedHandoff(handoff, args, recoveryStatus, destinationStatus) {
  if (handoff?.plan_id !== args.promotion_plan_id || handoff.environment_id !== args.promotion_environment_id || !isCode(handoff.code) ||
      !['retry', 'wait', 'replan', 'renew_approval'].includes(handoff.action)) {
    throw new PromotionHandoffError('invalid_handoff_response');
  }
  const result = { plan_id: handoff.plan_id, environment_id: handoff.environment_id, action: handoff.action, code: handoff.code };
  if (handoff.action === 'retry') {
    const retryArgs = { plan_id: args.promotion_plan_id };
    const retryUntil = Date.parse(handoff.retry_until);
    if (recoveryStatus !== 'verified' || !['ready', 'not_applicable'].includes(destinationStatus) ||
        handoff.tool !== applyTool || !matchesArgs(handoff.arguments, retryArgs) || !Number.isFinite(retryUntil)) {
      throw new PromotionHandoffError('invalid_handoff_response');
    }
    if (retryUntil <= Date.now()) throw new PromotionHandoffError('handoff_expired');
    return { ...result, tool: handoff.tool, arguments: retryArgs, retry_until: handoff.retry_until,
      fresh_until: handoff.fresh_until };
  }
  if (handoff.action === 'wait' && handoff.tool) {
    if (handoff.tool !== recoveryTool || !matchesArgs(handoff.arguments, args)) {
      throw new PromotionHandoffError('invalid_handoff_response');
    }
    return { ...result, tool: handoff.tool, arguments: args, poll_after_seconds: handoff.poll_after_seconds,
      poll_until: handoff.poll_until };
  }
  return result;
}

async function readHandoff(endpoint, scope, expected, planId, environmentId, signal) {
  if (expected.projectId !== scope.projectId) throw new PromotionHandoffError('scope_mismatch');
  const args = {
    project: scope.project,
    plan_id: expected.planId,
    database: expected.databaseId,
    promotion_plan_id: planId,
    promotion_environment_id: environmentId,
  };
  const receipt = await callRecoveryTool(endpoint, args, signal);
  const status = receipt?.recovery?.status;
  if (receipt?.project !== scope.project || receipt.project_id !== expected.projectId || receipt.plan_id !== expected.planId ||
      receipt.database_id !== expected.databaseId || receipt.recovery?.operation_id !== expected.operationId ||
      !['in_progress', 'verified', 'failed'].includes(status) || (expected.status !== undefined && status !== expected.status)) {
    throw new PromotionHandoffError('receipt_mismatch');
  }
  const rows = receipt.promotion_recheck?.environments;
  const destination = Array.isArray(rows) && rows.find((row) => row.environment_id === environmentId);
  if (!destination) throw new PromotionHandoffError('promotion_destination_mismatch');

  const blockers = (destination.backup_check?.databases ?? [])
    .map((row) => row.backup_check)
    .filter((check) => check?.passed === false)
    .map(({ database_id, status, code }) => ({ database_id, status, code }));
  return {
    recovery_status: status,
    destination: {
      environment: destination.environment, environment_id: environmentId,
      status: destination.status, code: destination.reason_code, blockers,
    },
    promotion_handoff: checkedHandoff(receipt.promotion_handoff, args, status, destination.status),
  };
}

export async function readPromotionHandoff(endpoint, scope, event, planId, environmentId) {
  if (!['verified', 'failed'].includes(event.status)) throw new PromotionHandoffError('receipt_mismatch');
  return readHandoff(endpoint, scope, event, planId, environmentId);
}

export async function readReceiptHandoff(endpoint, scope, record, signal) {
  return readHandoff(endpoint, scope, {
    projectId: record.project_id,
    planId: record.schedule_plan_id,
    databaseId: record.database_id,
    operationId: record.operation_id,
  }, record.promotion_plan_id, record.environment_id, signal);
}
