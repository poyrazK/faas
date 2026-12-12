import { readFile } from 'node:fs/promises';
import { validatePromotionTarget } from './handoff.mjs';

function isId(value) {
  return typeof value === 'string' && /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/.test(value) &&
    value !== '00000000-0000-0000-0000-000000000000';
}

export async function readReleaseRecord(path) {
  const record = JSON.parse(await readFile(path, 'utf8'));
  if (record?.schema_version !== 1 ||
      ![record.project_id, record.schedule_plan_id, record.database_id, record.operation_id].every(isId) ||
      typeof record.reviewed_commit_sha !== 'string' || !/^[0-9a-f]{40}$/.test(record.reviewed_commit_sha)) {
    throw new Error('invalid_release_record');
  }
  validatePromotionTarget(record.promotion_plan_id, record.environment_id);
  const { project_id, schedule_plan_id, database_id, operation_id, promotion_plan_id, environment_id, reviewed_commit_sha } = record;
  return { project_id, schedule_plan_id, database_id, operation_id, promotion_plan_id, environment_id, reviewed_commit_sha };
}

export function receiptRecordTarget(record) {
  return {
    commit_sha: record.reviewed_commit_sha,
    project_id: record.project_id,
    plan_id: record.schedule_plan_id,
    database_id: record.database_id,
    operation_id: record.operation_id,
    promotion_plan_id: record.promotion_plan_id,
    environment_id: record.environment_id,
  };
}

export async function resolveReleaseContext(db, client, scope, path) {
  let target;
  try {
    target = await readReleaseRecord(path);
  } catch {
    return { schema_version: 1, outcome: 'error', code: 'invalid_release_record' };
  }
  const report = { schema_version: 1, ...target };
  if (target.project_id !== scope.projectId) return { ...report, outcome: 'error', code: 'project_mismatch' };
  if (process.env.GITHUB_SHA !== undefined && process.env.GITHUB_SHA !== target.reviewed_commit_sha) {
    return { ...report, outcome: 'error', code: 'reviewed_commit_mismatch' };
  }

  const args = { slug: scope.project, planId: target.schedule_plan_id, database: target.database_id };
  let receipt;
  try {
    receipt = scope.organization
      ? await client.projects.getOrgProjectBackupScheduleRecoveryStatus({ ...args, organization: scope.organization })
      : await client.projects.getProjectBackupScheduleRecoveryStatus(args);
  } catch (error) {
    return { ...report, outcome: 'error', code: 'recovery_status_request_failed',
      http_status: Number.isInteger(error?.status) ? error.status : undefined };
  }
  const recovery = receipt?.recovery;
  if (receipt?.project !== scope.project || receipt.project_id !== target.project_id ||
      receipt.plan_id !== target.schedule_plan_id || receipt.database_id !== target.database_id ||
      recovery?.operation_id !== target.operation_id) {
    return { ...report, outcome: 'error', code: 'recovery_receipt_mismatch' };
  }
  if (!Array.isArray(receipt.environments) ||
      !receipt.environments.some((environment) => environment.environment_id === target.environment_id)) {
    return { ...report, outcome: 'error', code: 'promotion_destination_mismatch' };
  }

  const details = { ...report, checked_at: new Date().toISOString(), recovery_status: recovery.status };
  if (recovery.status === 'in_progress') return { ...details, outcome: 'waiting', code: 'recovery_in_progress' };
  if (recovery.status === 'failed') {
    return { ...details, outcome: 'blocked', code: 'recovery_failed', recovery_error_code: recovery.error_code };
  }
  if (recovery.status !== 'verified') return { ...details, outcome: 'error', code: 'invalid_recovery_status' };

  const delivery = recovery.webhook_delivery;
  if (!delivery) return { ...details, outcome: 'blocked', code: 'recovery_webhook_missing' };
  const deliveryId = delivery.delivery_id;
  const webhook = { status: delivery.status, delivery_id: deliveryId, attempt: delivery.attempt };
  if (deliveryId !== undefined && !isId(deliveryId)) {
    return { ...details, outcome: 'error', code: 'invalid_webhook_delivery_id' };
  }
  const job = deliveryId && db.prepare('SELECT event FROM recovery_jobs WHERE delivery_id = ?').get(deliveryId);
  if (job) {
    const event = JSON.parse(job.event);
    if (event.projectId !== target.project_id || event.planId !== target.schedule_plan_id ||
        event.databaseId !== target.database_id || event.operationId !== target.operation_id || event.status !== recovery.status) {
      return { ...details, webhook, outcome: 'error', code: 'delivery_event_mismatch' };
    }
    return { ...details, webhook, outcome: 'ready', code: 'verified_delivery_found', delivery_id: deliveryId };
  }

  switch (delivery.status) {
    case 'waiting':
    case 'queued':
    case 'pending':
    case 'in_flight':
      return { ...details, webhook, outcome: 'waiting', code: 'awaiting_verified_delivery' };
    case 'failed':
      return { ...details, webhook, outcome: 'waiting', code: 'webhook_retry_pending' };
    case 'succeeded':
      return { ...details, webhook, outcome: 'blocked', code: 'verified_delivery_missing' };
    case 'dead':
    case 'skipped':
    case 'unavailable':
      return { ...details, webhook, outcome: 'blocked', code: `webhook_${delivery.status}` };
    default:
      return { ...details, outcome: 'error', code: 'invalid_webhook_status' };
  }
}
