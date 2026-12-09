import type { BackupSchedulePromotionRecheck } from './generated/models/BackupSchedulePromotionRecheck.js';
import type { ProjectBackupScheduleRecoveryStatus } from './generated/models/ProjectBackupScheduleRecoveryStatus.js';
import type { GregaleClient } from './isolated-client-preview.js';
import { verifyWebhook, type VerifiedWebhook, type VerifyWebhookOptions, type WebhookHeaders } from './webhook.js';

export const POSTGRES_RECOVERY_FINISHED_EVENT = 'postgres.backup.schedule_recovery.finished';

export interface PostgresRecoveryWebhookScope {
  readonly project: string;
  readonly projectId: string;
  /** Organization slug for an organization-owned project. */
  readonly organization?: string;
}

/** Coordinates from the signed linked recovery completion. */
export interface PostgresRecoveryWebhookEvent {
  readonly eventId: string;
  readonly planId: string;
  readonly projectId: string;
  readonly databaseId: string;
  readonly operationId: string;
  readonly status: 'verified' | 'failed';
  readonly errorCode?: string;
  readonly finishedAt: string;
  readonly statusPath: string;
}

export interface VerifiedPostgresRecoveryWebhook extends VerifiedWebhook {
  readonly event: PostgresRecoveryWebhookEvent;
}

export type PostgresRecoveryWebhookErrorCode = 'invalid_event' | 'scope_mismatch' | 'receipt_mismatch';

export class PostgresRecoveryWebhookError extends Error {
  constructor(readonly code: PostgresRecoveryWebhookErrorCode) {
    super(`postgres recovery webhook: ${code}`);
    this.name = 'PostgresRecoveryWebhookError';
  }
}

export type PostgresRecoveryWebhookDecision = {
  receipt: ProjectBackupScheduleRecoveryStatus;
} & (
  | { outcome: 'verified'; promotionRecheck: BackupSchedulePromotionRecheck & { status: 'ready' } }
  | { outcome: 'gate_blocked'; reason: 'blocked' | 'incomplete' | 'missing_promotion_recheck' }
  | { outcome: 'recovery_failed' }
);

function isRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

function isCanonicalId(value: unknown): value is string {
  return typeof value === 'string' && /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/.test(value) &&
    value !== '00000000-0000-0000-0000-000000000000';
}

function assertRecoveryScope(scope: PostgresRecoveryWebhookScope, event: PostgresRecoveryWebhookEvent): void {
  const projectRoot = scope.organization ? `/v1/orgs/${encodeURIComponent(scope.organization)}/projects` : '/v1/projects';
  const expectedPath = `${projectRoot}/${encodeURIComponent(scope.project)}/backup-schedule-changes/${event.planId}/recovery-status?database=${event.databaseId}`;
  if (!isCanonicalId(event.planId) || !isCanonicalId(event.databaseId) || !isCanonicalId(event.operationId) ||
      !isCanonicalId(scope.projectId) || event.projectId !== scope.projectId || event.statusPath !== expectedPath ||
      (event.status !== 'verified' && event.status !== 'failed')) {
    throw new PostgresRecoveryWebhookError('scope_mismatch');
  }
}

/**
 * Verify the exact request bytes before decoding a JSON or structured CloudEvents delivery.
 * Persist the returned event with deliveryId as a unique key before acknowledging delivery.
 */
export function verifyPostgresRecoveryWebhook(
  secret: string | Uint8Array,
  headers: WebhookHeaders,
  body: Uint8Array,
  scope: PostgresRecoveryWebhookScope,
  options?: VerifyWebhookOptions,
): VerifiedPostgresRecoveryWebhook {
  const verified = verifyWebhook(secret, headers, body, options);
  let envelope: unknown;
  try {
    envelope = JSON.parse(new TextDecoder('utf-8', { fatal: true }).decode(body));
  } catch {
    throw new PostgresRecoveryWebhookError('invalid_event');
  }
  if (!isRecord(envelope) || envelope.id !== verified.deliveryId) {
    throw new PostgresRecoveryWebhookError('invalid_event');
  }

  let payload: unknown;
  if (envelope.specversion === '1.0' && envelope.type === POSTGRES_RECOVERY_FINISHED_EVENT) {
    payload = envelope.data;
  } else if (envelope.rule === 'app.webhook' && envelope.rule_name === POSTGRES_RECOVERY_FINISHED_EVENT &&
      isRecord(envelope.payload) && envelope.payload.event === POSTGRES_RECOVERY_FINISHED_EVENT &&
      envelope.payload.delivery_id === verified.deliveryId) {
    payload = envelope.payload.data;
  }
  if (!isRecord(payload)) throw new PostgresRecoveryWebhookError('invalid_event');

  const { event_id, plan_id, project_id, database_id, operation_id, status, error_code, finished_at, status_path } = payload;
  if (!isCanonicalId(event_id) || !isCanonicalId(plan_id) || !isCanonicalId(project_id) ||
      !isCanonicalId(database_id) || !isCanonicalId(operation_id) || (status !== 'verified' && status !== 'failed') ||
      (error_code !== undefined && (status !== 'failed' || typeof error_code !== 'string')) ||
      typeof finished_at !== 'string' || !Number.isFinite(Date.parse(finished_at)) || typeof status_path !== 'string') {
    throw new PostgresRecoveryWebhookError('invalid_event');
  }

  const event: PostgresRecoveryWebhookEvent = {
    eventId: event_id, planId: plan_id, projectId: project_id, databaseId: database_id, operationId: operation_id,
    status, ...(error_code === undefined ? {} : { errorCode: error_code }), finishedAt: finished_at, statusPath: status_path,
  };
  assertRecoveryScope(scope, event);
  return { ...verified, event };
}

/**
 * Read the exact linked recovery using an authenticated preview client. Pass the
 * event saved by the verifier. A verified decision requires current ready backup
 * evidence and can be used to request a fresh promotion retry handoff.
 */
export async function checkPostgresRecoveryWebhook(
  client: Pick<GregaleClient, 'projects'>,
  scope: PostgresRecoveryWebhookScope,
  event: PostgresRecoveryWebhookEvent,
): Promise<PostgresRecoveryWebhookDecision> {
  assertRecoveryScope(scope, event);
  const args = {
    slug: scope.project, planId: event.planId, database: event.databaseId, checkPromotion: event.status === 'verified',
  };
  const receipt = scope.organization
    ? await client.projects.getOrgProjectBackupScheduleRecoveryStatus({ ...args, organization: scope.organization })
    : await client.projects.getProjectBackupScheduleRecoveryStatus(args);

  if (receipt?.project !== scope.project || receipt.project_id !== event.projectId || receipt.plan_id !== event.planId ||
      receipt.database_id !== event.databaseId || receipt.recovery?.operation_id !== event.operationId ||
      receipt.recovery.status !== event.status) {
    throw new PostgresRecoveryWebhookError('receipt_mismatch');
  }
  if (event.status === 'failed') return { outcome: 'recovery_failed', receipt };

  const recheck = receipt.promotion_recheck;
  switch (recheck?.status) {
    case 'ready': return { outcome: 'verified', receipt, promotionRecheck: { ...recheck, status: 'ready' } };
    case 'blocked':
    case 'incomplete': return { outcome: 'gate_blocked', receipt, reason: recheck.status };
    default: return { outcome: 'gate_blocked', receipt, reason: 'missing_promotion_recheck' };
  }
}
